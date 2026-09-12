package daemon

// 兼容性测试：panel → daemon 的文件请求必须把路径同时放进 URL query 与
// ASCII 安全的 X-Prism-Path header。
//
// 背景（2026-09 线上「文件管理上传文件失败」）：面板只发 ?path= query，而只识别
// X-Prism-Path 的旧版 daemon 会读到空路径（daemon 侧归一成 "."），与票据绑定的真实
// 路径不一致 → 除列目录外的文件操作全部返回「临时凭证不允许当前文件操作」。
// 这里锁定两个方向：
//   - ASCII 路径必须补发 header（旧 daemon 可用，新 daemon 以 query 为准）；
//   - 非 ASCII 路径不得写 header（Go 客户端写非 Latin-1 头值会直接报错）。

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

type capturedFileRequest struct {
	method        string
	queryPath     string
	headerPath    string
	resourceID    string
	authorization string
}

func captureFileRequest(t *testing.T, path string) capturedFileRequest {
	t.Helper()
	var captured capturedFileRequest
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		captured = capturedFileRequest{
			method:        request.Method,
			queryPath:     request.URL.Query().Get("path"),
			headerPath:    request.Header.Get(filePathHeader),
			resourceID:    request.Header.Get("X-Prism-Resource-ID"),
			authorization: request.Header.Get("Authorization"),
		}
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`{"success":true}`))
	}))
	defer server.Close()

	client := NewClient(server.URL, "node-token", nilLogger())
	headers := make(http.Header)
	headers.Set("Authorization", "Bearer ticket-1")
	headers.Set("X-Prism-Resource-ID", "instance-1")
	query := make(url.Values)
	query.Set("path", path)
	response, err := client.FileRequest(
		context.Background(), "upload", http.MethodPost, headers, query, strings.NewReader("body"), 4,
	)
	if err != nil {
		t.Fatalf("FileRequest: %v", err)
	}
	defer response.Body.Close()
	if _, err := io.Copy(io.Discard, response.Body); err != nil {
		t.Fatalf("read response: %v", err)
	}
	return captured
}

func TestFileRequestSendsLegacyPathHeaderForASCIIPath(t *testing.T) {
	captured := captureFileRequest(t, "Log5.txt")
	if captured.method != http.MethodPost {
		t.Fatalf("method = %q, want POST", captured.method)
	}
	if captured.queryPath != "Log5.txt" {
		t.Fatalf("query path = %q, want Log5.txt", captured.queryPath)
	}
	if captured.headerPath != "Log5.txt" {
		t.Fatalf("legacy %s header = %q, want Log5.txt", filePathHeader, captured.headerPath)
	}
	if captured.resourceID != "instance-1" {
		t.Fatalf("resource id header = %q, want instance-1", captured.resourceID)
	}
	if captured.authorization != "Bearer ticket-1" {
		t.Fatalf("authorization header = %q, want Bearer ticket-1", captured.authorization)
	}
}

func TestFileRequestOmitsLegacyPathHeaderForNonASCIIPath(t *testing.T) {
	const path = "测试/配置.txt"
	captured := captureFileRequest(t, path)
	if captured.queryPath != path {
		t.Fatalf("query path = %q, want %q", captured.queryPath, path)
	}
	if captured.headerPath != "" {
		t.Fatalf("non-ASCII path must not be sent as a header, got %q", captured.headerPath)
	}
}

func TestIsASCIIHeaderValue(t *testing.T) {
	cases := map[string]bool{
		// 空串不含任何越界字节，判定为 true（"是否为空"由调用方单独判断，
		// 见 applyLegacyPathHeader 的 path == "" 提前返回）。
		"":                 true,
		"Log5.txt":         true,
		"mods/example.jar": true,
		"测试.txt":           false,
		"line\nbreak":      false,
		"tab\tvalue":       false,
		"del\x7f":          false,
	}
	for value, want := range cases {
		if got := isASCIIHeaderValue(value); got != want {
			t.Fatalf("isASCIIHeaderValue(%q) = %t, want %t", value, got, want)
		}
	}
}
