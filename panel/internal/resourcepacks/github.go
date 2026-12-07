package resourcepacks

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
)

const (
	githubAPIBase   = "https://api.github.com"
	maxArchiveBytes = int64(512 << 20)
	maxExtractBytes = int64(2 << 30)
	maxExtractFiles = 20000
)

// downloadRepository 通过 GitHub zipball 接口取仓库快照，避免依赖本机 git。
// 返回落盘的临时压缩包路径，调用方负责清理。
func downloadRepository(
	ctx context.Context, client *http.Client, repository, branch, token, target string,
) (string, error) {
	endpoint := githubAPIBase + "/repos/" + repository + "/zipball"
	if branch = strings.TrimSpace(branch); branch != "" {
		endpoint += "/" + url.PathEscape(branch)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", err
	}
	request.Header.Set("Accept", "application/vnd.github+json")
	request.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	request.Header.Set("User-Agent", "PrismPanel")
	if token = strings.TrimSpace(token); token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	response, err := client.Do(request)
	if err != nil {
		return "", fmt.Errorf("请求 GitHub 仓库失败: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		detail, _ := io.ReadAll(io.LimitReader(response.Body, 512))
		message := strings.TrimSpace(string(detail))
		if message == "" {
			message = response.Status
		}
		return "", fmt.Errorf("GitHub 返回 %d: %s", response.StatusCode, truncate(message, 300))
	}
	file, err := os.Create(target)
	if err != nil {
		return "", err
	}
	written, copyErr := io.Copy(file, io.LimitReader(response.Body, maxArchiveBytes+1))
	closeErr := file.Close()
	if copyErr != nil {
		os.Remove(target)
		return "", fmt.Errorf("下载仓库压缩包失败: %w", copyErr)
	}
	if closeErr != nil {
		os.Remove(target)
		return "", closeErr
	}
	if written > maxArchiveBytes {
		os.Remove(target)
		return "", fmt.Errorf("仓库压缩包超过上限 %s", humanSize(maxArchiveBytes))
	}
	if written == 0 {
		os.Remove(target)
		return "", errors.New("仓库压缩包为空")
	}
	return target, nil
}

// extractArchive 解开 zipball，剥掉 GitHub 自动套的那层 <owner>-<repo>-<sha>/ 目录。
// 返回解压后的仓库根目录，以及从目录名里解析出的短 commit。
func extractArchive(archivePath, destination string) (string, string, error) {
	reader, err := zip.OpenReader(archivePath)
	if err != nil {
		return "", "", fmt.Errorf("打开仓库压缩包失败: %w", err)
	}
	defer reader.Close()

	prefix := commonPrefix(reader.File)
	if prefix == "" {
		return "", "", errors.New("仓库压缩包结构异常：缺少顶层目录")
	}
	commit := ""
	if parts := strings.Split(strings.TrimSuffix(prefix, "/"), "-"); len(parts) >= 3 {
		commit = parts[len(parts)-1]
	}

	if err := os.MkdirAll(destination, 0o750); err != nil {
		return "", "", err
	}
	var totalBytes int64
	files := 0
	for _, entry := range reader.File {
		relative := strings.TrimPrefix(entry.Name, prefix)
		relative = strings.TrimPrefix(relative, "/")
		if relative == "" {
			continue
		}
		target, err := safeJoin(destination, relative)
		if err != nil {
			return "", "", err
		}
		if entry.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o750); err != nil {
				return "", "", err
			}
			continue
		}
		files++
		if files > maxExtractFiles {
			return "", "", fmt.Errorf("仓库文件数超过上限 %d", maxExtractFiles)
		}
		totalBytes += int64(entry.UncompressedSize64)
		if totalBytes > maxExtractBytes {
			return "", "", fmt.Errorf("仓库解压后超过上限 %s", humanSize(maxExtractBytes))
		}
		if err := extractFile(entry, target); err != nil {
			return "", "", err
		}
	}
	return filepath.Join(destination, strings.TrimSuffix(prefix, "/")), commit, nil
}

func extractFile(entry *zip.File, target string) error {
	if err := os.MkdirAll(filepath.Dir(target), 0o750); err != nil {
		return err
	}
	source, err := entry.Open()
	if err != nil {
		return err
	}
	defer source.Close()
	// 保留可执行位，其余走默认权限，避免压缩包里的权限位污染目标机器。
	mode := os.FileMode(0o640)
	if entry.Mode().Perm()&0o111 != 0 {
		mode = 0o750
	}
	output, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(output, io.LimitReader(source, maxExtractBytes+1)); err != nil {
		output.Close()
		return err
	}
	return output.Close()
}

// commonPrefix 找出所有条目共同的顶层目录，用于剥掉 zipball 的包装层。
func commonPrefix(files []*zip.File) string {
	prefix := ""
	for _, entry := range files {
		name := strings.TrimPrefix(entry.Name, "./")
		if name == "" {
			continue
		}
		index := strings.Index(name, "/")
		if index < 0 {
			// 顶层直接有文件，说明没有包装目录。
			return ""
		}
		current := name[:index+1]
		if prefix == "" {
			prefix = current
			continue
		}
		if current != prefix {
			return ""
		}
	}
	return prefix
}

// safeJoin 阻止 Zip Slip：任何越界到 destination 之外的路径都直接拒绝。
func safeJoin(root, relative string) (string, error) {
	cleaned := path.Clean("/" + strings.ReplaceAll(relative, "\\", "/"))
	if strings.Contains(relative, "..") {
		return "", fmt.Errorf("仓库压缩包包含非法路径: %s", relative)
	}
	target := filepath.Join(root, filepath.FromSlash(strings.TrimPrefix(cleaned, "/")))
	absoluteRoot, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	absoluteTarget, err := filepath.Abs(target)
	if err != nil {
		return "", err
	}
	if absoluteTarget != absoluteRoot && !strings.HasPrefix(absoluteTarget, absoluteRoot+string(os.PathSeparator)) {
		return "", fmt.Errorf("仓库压缩包路径越界: %s", relative)
	}
	return absoluteTarget, nil
}

func truncate(value string, limit int) string {
	if len(value) <= limit {
		return value
	}
	return value[:limit] + "…"
}

func humanSize(bytes int64) string {
	const unit = 1024
	if bytes < unit {
		return fmt.Sprintf("%d B", bytes)
	}
	value := float64(bytes)
	units := []string{"KiB", "MiB", "GiB", "TiB"}
	for _, suffix := range units {
		value /= unit
		if value < unit {
			return fmt.Sprintf("%.1f %s", value, suffix)
		}
	}
	return fmt.Sprintf("%.1f PiB", value/unit)
}
