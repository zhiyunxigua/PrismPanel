package resourcepacks

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// ErrRepositoryNotConfigured 表示还没有在面板里填写 GitHub 仓库地址。
var ErrRepositoryNotConfigured = errors.New("尚未配置 GitHub 仓库地址")

const (
	manifestFileName = "manifest.json"
	optionalFileName = "optional_resource_packs.json"
	templateDir      = ".py2mcp"
)

// PackKind 区分行为包与资源包，对应 manifest 的 modules[].type。
type PackKind string

const (
	PackBehavior PackKind = "behavior"
	PackResource PackKind = "resource"
)

type Pack struct {
	Name        string   `json:"name"`
	ModDir      string   `json:"mod_dir"`
	Kind        PackKind `json:"kind"`
	UUID        string   `json:"uuid"`
	ModuleUUIDs []string `json:"module_uuids,omitempty"`
	Version     string   `json:"version"`
	Optional    bool     `json:"optional"`
	Files       int      `json:"files"`
	Dir         string   `json:"-"`
}

type Skip struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

type packManifest struct {
	Header struct {
		UUID    string `json:"uuid"`
		Name    string `json:"name"`
		Version []int  `json:"version"`
	} `json:"header"`
	Modules []struct {
		Type string `json:"type"`
		UUID string `json:"uuid"`
	} `json:"modules"`
}

// collectPacks 按约定扫描仓库：root/<mod>/<pack>/manifest.json。
func collectPacks(root string) ([]Pack, []Skip, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, nil, err
	}
	optional := readOptionalUUIDs(root)
	packs := make([]Pack, 0, 16)
	skipped := make([]Skip, 0, 4)
	used := make(map[string]struct{})

	modDirs := make([]string, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() || isHidden(entry.Name()) {
			continue
		}
		modDirs = append(modDirs, entry.Name())
	}
	sort.Strings(modDirs)

	for _, modDir := range modDirs {
		modPath := filepath.Join(root, modDir)
		children, err := os.ReadDir(modPath)
		if err != nil {
			return nil, nil, err
		}
		names := make([]string, 0, len(children))
		for _, child := range children {
			if !child.IsDir() || isHidden(child.Name()) {
				continue
			}
			names = append(names, child.Name())
		}
		sort.Strings(names)

		for _, name := range names {
			packDir := filepath.Join(modPath, name)
			manifestPath := filepath.Join(packDir, manifestFileName)
			info, err := os.Stat(manifestPath)
			if err != nil || info.IsDir() {
				continue
			}
			pack, skipReason, err := inspectPack(modPath, packDir, manifestPath)
			if err != nil {
				skipped = append(skipped, Skip{Path: modDir + "/" + name, Reason: err.Error()})
				continue
			}
			if skipReason != "" {
				skipped = append(skipped, Skip{Path: modDir + "/" + name, Reason: skipReason})
				continue
			}
			pack.Name = uniqueName(pack.Name, used)
			pack.Optional = matchesOptional(optional, pack)
			packs = append(packs, pack)
		}
	}
	return packs, skipped, nil
}

func inspectPack(modPath, packDir, manifestPath string) (Pack, string, error) {
	contents, err := os.ReadFile(manifestPath)
	if err != nil {
		return Pack{}, "", err
	}
	var manifest packManifest
	if err := json.Unmarshal(contents, &manifest); err != nil {
		return Pack{}, "manifest.json 解析失败", nil
	}
	kind, reason := manifestKind(manifest)
	if kind == "" {
		return Pack{}, reason, nil
	}
	files, err := countFiles(packDir)
	if err != nil {
		return Pack{}, "", err
	}
	return Pack{
		Name:        filepath.Base(packDir),
		ModDir:      filepath.Base(modPath),
		Kind:        kind,
		UUID:        strings.ToLower(strings.TrimSpace(manifest.Header.UUID)),
		ModuleUUIDs: moduleUUIDsOf(manifest),
		Version:     formatVersion(manifest.Header.Version),
		Files:       files,
		Dir:         packDir,
	}, "", nil
}

func moduleUUIDsOf(manifest packManifest) []string {
	result := make([]string, 0, len(manifest.Modules))
	for _, module := range manifest.Modules {
		if uuid := strings.ToLower(strings.TrimSpace(module.UUID)); uuid != "" {
			result = append(result, uuid)
		}
	}
	return result
}

// manifestKind 只看 modules[].type：只有 data 是行为包，只有 resources 是资源包。
func manifestKind(manifest packManifest) (PackKind, string) {
	hasData, hasResources := false, false
	for _, module := range manifest.Modules {
		switch strings.ToLower(strings.TrimSpace(module.Type)) {
		case "data":
			hasData = true
		case "resources":
			hasResources = true
		}
	}
	switch {
	case hasData && hasResources:
		return "", "manifest 同时包含 data 和 resources 模块，无法归类"
	case hasData:
		return PackBehavior, ""
	case hasResources:
		return PackResource, ""
	default:
		return "", "manifest 没有可识别的 data/resources 模块"
	}
}

// matchesOptional 同时认 header.uuid 和 modules[].uuid，
// 避免列表里填了模块 UUID 却匹配不上（两种写法在平台侧都常见）。
func matchesOptional(optional map[string]struct{}, pack Pack) bool {
	if len(optional) == 0 {
		return false
	}
	if _, exists := optional[pack.UUID]; exists {
		return true
	}
	for _, uuid := range pack.ModuleUUIDs {
		if _, exists := optional[uuid]; exists {
			return true
		}
	}
	return false
}

// readOptionalUUIDs 读取仓库根目录的可选资源包列表，兼容 {"uuids":[]} 与裸数组两种写法。
func readOptionalUUIDs(root string) map[string]struct{} {
	result := make(map[string]struct{})
	contents, err := os.ReadFile(filepath.Join(root, optionalFileName))
	if err != nil {
		return result
	}
	var wrapper struct {
		UUIDs []string `json:"uuids"`
	}
	if err := json.Unmarshal(contents, &wrapper); err == nil && len(wrapper.UUIDs) > 0 {
		for _, uuid := range wrapper.UUIDs {
			addUUID(result, uuid)
		}
		return result
	}
	var list []string
	if err := json.Unmarshal(contents, &list); err == nil {
		for _, uuid := range list {
			addUUID(result, uuid)
		}
	}
	return result
}

func addUUID(set map[string]struct{}, value string) {
	uuid := strings.ToLower(strings.TrimSpace(value))
	if uuid != "" {
		set[uuid] = struct{}{}
	}
}

func uniqueName(base string, used map[string]struct{}) string {
	if _, exists := used[base]; !exists {
		used[base] = struct{}{}
		return base
	}
	for index := 1; ; index++ {
		candidate := base + "_" + strconv.Itoa(index)
		if _, exists := used[candidate]; !exists {
			used[candidate] = struct{}{}
			return candidate
		}
	}
}

func formatVersion(version []int) string {
	if len(version) == 0 {
		return ""
	}
	parts := make([]string, len(version))
	for index, value := range version {
		parts[index] = strconv.Itoa(value)
	}
	return strings.Join(parts, ".")
}

func countFiles(root string) (int, error) {
	total := 0
	err := filepath.WalkDir(root, func(_ string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !entry.IsDir() {
			total++
		}
		return nil
	})
	return total, err
}

func isHidden(name string) bool {
	return strings.HasPrefix(name, ".")
}
