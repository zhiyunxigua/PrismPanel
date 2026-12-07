package resourcepacks

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const (
	reviewBehaviorDir = "behavior_packs"
	reviewResourceDir = "resource_packs"
	serverBehaviorDir = "BehaviorPacks"
	serverResourceDir = "ResourcePacks"

	reviewArtifactName = "review.zip"
	serverArtifactName = "server.zip"

	packSuffixBehavior = ".zip"
	packSuffixResource = ".mcpack"
)

// reviewTemplateItems 是审核包需要随包携带的存档模板，与本地脚本保持一致。
var reviewTemplateItems = []string{"db", "level.dat", "level.dat_old", "level.old_dat", "levelname.txt"}

// removableSuffixes 是复制进输出目录时需要顺手清掉的本地中间产物。
var removableSuffixes = map[string]struct{}{".zip": {}, ".mcp": {}}

// buildReviewPackage 生成审核用包：目录形态的行为包/资源包 + 存档模板。
func buildReviewPackage(repoRoot, stagingRoot, outDir string, packs []Pack) (Artifact, error) {
	reviewRoot := filepath.Join(stagingRoot, "review")
	if err := os.MkdirAll(reviewRoot, 0o750); err != nil {
		return Artifact{}, err
	}
	for _, pack := range packs {
		targetDir := reviewBehaviorDir
		if pack.Kind == PackResource {
			targetDir = reviewResourceDir
		}
		destination := filepath.Join(reviewRoot, targetDir, pack.Name)
		if err := copyTree(pack.Dir, destination); err != nil {
			return Artifact{}, fmt.Errorf("复制 %s 失败: %w", pack.Name, err)
		}
	}
	templateRoot := filepath.Join(repoRoot, templateDir)
	for _, item := range reviewTemplateItems {
		source := filepath.Join(templateRoot, item)
		info, err := os.Stat(source)
		if err != nil {
			continue
		}
		destination := filepath.Join(reviewRoot, item)
		if info.IsDir() {
			if err := copyTree(source, destination); err != nil {
				return Artifact{}, fmt.Errorf("复制存档模板 %s 失败: %w", item, err)
			}
			continue
		}
		if err := copyFile(source, destination); err != nil {
			return Artifact{}, fmt.Errorf("复制存档模板 %s 失败: %w", item, err)
		}
	}
	return zipArtifact(reviewRoot, outDir, reviewArtifactName)
}

// buildServerPackage 生成服务器用包：每个包单独压成 .mcpack/.zip 后统一打包。
func buildServerPackage(repoRoot, stagingRoot, outDir string, packs []Pack) (Artifact, error) {
	serverRoot := filepath.Join(stagingRoot, "server")
	if err := os.MkdirAll(serverRoot, 0o750); err != nil {
		return Artifact{}, err
	}
	mcpRoot := filepath.Join(repoRoot, templateDir, "mcp")
	for _, pack := range packs {
		targetDir := serverBehaviorDir
		if pack.Kind == PackResource {
			targetDir = serverResourceDir
		}
		destination := filepath.Join(serverRoot, targetDir, pack.Name)
		if err := copyTree(pack.Dir, destination); err != nil {
			return Artifact{}, fmt.Errorf("复制 %s 失败: %w", pack.Name, err)
		}
		suffix := packSuffixResource
		if pack.Kind == PackBehavior {
			replaced, err := replaceScriptDirs(destination, mcpRoot)
			if err != nil {
				return Artifact{}, fmt.Errorf("替换 %s 的脚本目录失败: %w", pack.Name, err)
			}
			if replaced {
				suffix = packSuffixBehavior
			}
		}
		archivePath := filepath.Join(serverRoot, targetDir, pack.Name+suffix)
		if err := zipDirectoryContents(destination, archivePath); err != nil {
			return Artifact{}, fmt.Errorf("压缩 %s 失败: %w", pack.Name, err)
		}
		if err := os.RemoveAll(destination); err != nil {
			return Artifact{}, err
		}
	}
	return zipArtifact(serverRoot, outDir, serverArtifactName)
}

// replaceScriptDirs 用 .py2mcp/mcp 下的 .mcp 文件替换包含 modMain.py 的脚本目录。
func replaceScriptDirs(packDir, mcpRoot string) (bool, error) {
	entries, err := os.ReadDir(packDir)
	if err != nil {
		return false, err
	}
	replaced := false
	for _, entry := range entries {
		if !entry.IsDir() || isHidden(entry.Name()) {
			continue
		}
		scriptDir := filepath.Join(packDir, entry.Name())
		marker := filepath.Join(scriptDir, "modMain.py")
		if info, err := os.Stat(marker); err != nil || info.IsDir() {
			continue
		}
		source := filepath.Join(mcpRoot, entry.Name()+".mcp")
		info, err := os.Stat(source)
		if err != nil || info.IsDir() {
			continue
		}
		if err := os.RemoveAll(scriptDir); err != nil {
			return false, err
		}
		if err := copyFile(source, filepath.Join(packDir, entry.Name()+".mcp")); err != nil {
			return false, err
		}
		replaced = true
	}
	return replaced, nil
}

func zipArtifact(sourceRoot, outDir, name string) (Artifact, error) {
	if err := os.MkdirAll(outDir, 0o750); err != nil {
		return Artifact{}, err
	}
	target := filepath.Join(outDir, name)
	if err := zipDirectoryContents(sourceRoot, target); err != nil {
		return Artifact{}, err
	}
	return describeArtifact(target, name)
}

func describeArtifact(path, name string) (Artifact, error) {
	file, err := os.Open(path)
	if err != nil {
		return Artifact{}, err
	}
	defer file.Close()
	hash := sha256.New()
	size, err := io.Copy(hash, file)
	if err != nil {
		return Artifact{}, err
	}
	return Artifact{
		Name: name, Size: size, SHA256: hex.EncodeToString(hash.Sum(nil)), Path: path,
	}, nil
}

// zipDirectoryContents 把目录内容压成 zip，条目相对目录本身（没有外层包装）。
func zipDirectoryContents(sourceRoot, targetPath string) error {
	if err := os.MkdirAll(filepath.Dir(targetPath), 0o750); err != nil {
		return err
	}
	file, err := os.Create(targetPath)
	if err != nil {
		return err
	}
	archive := zip.NewWriter(file)
	writeErr := writeZipEntries(archive, sourceRoot)
	closeArchiveErr := archive.Close()
	closeFileErr := file.Close()
	if writeErr != nil {
		os.Remove(targetPath)
		return writeErr
	}
	if closeArchiveErr != nil {
		return closeArchiveErr
	}
	return closeFileErr
}

func writeZipEntries(archive *zip.Writer, sourceRoot string) error {
	return filepath.WalkDir(sourceRoot, func(current string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		relative, err := filepath.Rel(sourceRoot, current)
		if err != nil {
			return err
		}
		if relative == "." {
			return nil
		}
		name := filepath.ToSlash(relative)
		if entry.IsDir() {
			_, err := archive.Create(name + "/")
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		header, err := zip.FileInfoHeader(info)
		if err != nil {
			return err
		}
		header.Name = name
		header.Method = zip.Deflate
		writer, err := archive.CreateHeader(header)
		if err != nil {
			return err
		}
		source, err := os.Open(current)
		if err != nil {
			return err
		}
		defer source.Close()
		_, err = io.Copy(writer, source)
		return err
	})
}

// copyTree 递归复制目录，跳过 .zip/.mcp 这类中间产物。
func copyTree(sourceRoot, targetRoot string) error {
	return filepath.WalkDir(sourceRoot, func(current string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		relative, err := filepath.Rel(sourceRoot, current)
		if err != nil {
			return err
		}
		target := filepath.Join(targetRoot, relative)
		if entry.IsDir() {
			return os.MkdirAll(target, 0o750)
		}
		if _, skip := removableSuffixes[strings.ToLower(filepath.Ext(entry.Name()))]; skip {
			return nil
		}
		return copyFile(current, target)
	})
}

func copyFile(source, target string) error {
	if err := os.MkdirAll(filepath.Dir(target), 0o750); err != nil {
		return err
	}
	input, err := os.Open(source)
	if err != nil {
		return err
	}
	defer input.Close()
	output, err := os.Create(target)
	if err != nil {
		return err
	}
	if _, err := io.Copy(output, input); err != nil {
		output.Close()
		return err
	}
	return output.Close()
}

func sortedPackNames(packs []Pack) []string {
	names := make([]string, len(packs))
	for index, pack := range packs {
		names[index] = pack.Name
	}
	sort.Strings(names)
	return names
}
