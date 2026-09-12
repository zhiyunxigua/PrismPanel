package api

// 2026-09 线上「文件管理上传文件失败」回归测试。
//
// 现象：上传文件返回 403「临时凭证不允许当前文件操作」，读取/编辑同样失败，
// 只有列目录正常。根因是 daemon 读到的请求路径为空（被归一成 "."），与票据绑定的
// 真实文件路径不一致；而当时 scope/resource_type/resource_id/method/path 五项校验
// 合并成了一条文案，无法判断究竟哪一项不一致，排查因此绕了很多圈。
//
// 本文件锁定两件事：
//  1. 校验失败时必须指出具体不一致的字段（含双方取值），一次即可定位；
//  2. 只带 X-Prism-Path header（不带 ?path= query）的请求仍能上传成功——这是面板
//     为兼容「只识别该 header 的旧版 daemon」而保留的通道（见 panel/internal/daemon）。

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// createUploadTicketPanelStyle 复刻 panel/internal/api/file_handlers.go 的
// handleFileAuthorize 对 file.upload 的 ticket.create 载荷（含 size；路径只出现在
// JSON body 里，请求侧才通过 query/header 传入）。
func createUploadTicketPanelStyle(t *testing.T, server *Server, path string, size int64) string {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"scope": "file.upload", "resource_type": "instance", "resource_id": "files-test",
		"path": path, "paths": []string{}, "size": size, "method": http.MethodPost,
		"operation_id": "op-upload", "ttl_seconds": 120,
	})
	if err != nil {
		t.Fatal(err)
	}
	issued, err := server.createTicket(raw)
	if err != nil {
		t.Fatalf("create file.upload ticket: %v", err)
	}
	token, _ := issued.(map[string]any)["ticket"].(string)
	if token == "" {
		t.Fatalf("ticket response missing token: %#v", issued)
	}
	return token
}

func postUploadRequest(t *testing.T, server *Server, token, targetURL, body string, extra map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, targetURL, strings.NewReader(body))
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set(resourceTypeHeader, "instance")
	request.Header.Set(resourceIDHeader, "files-test")
	request.Header.Set("X-Prism-Overwrite", "false")
	request.Header.Set("Content-Type", "application/octet-stream")
	for name, value := range extra {
		request.Header.Set(name, value)
	}
	recorder := httptest.NewRecorder()
	server.handleFiles(recorder, request)
	return recorder
}

// TestFileUploadQueryPathSucceeds 锁定面板现协议：路径走 ?path= query（不带 header）。
func TestFileUploadQueryPathSucceeds(t *testing.T) {
	server, workspace := newFilesTestServer(t)
	const content = "hello upload"
	token := createUploadTicketPanelStyle(t, server, "Log5.txt", int64(len(content)))

	recorder := postUploadRequest(t, server, token,
		"http://daemon/api/v1/files/upload?path="+url.QueryEscape("Log5.txt"), content, nil)
	if recorder.Code != http.StatusOK {
		t.Fatalf("query-path upload status = %d, want 200 (body: %s)", recorder.Code, recorder.Body.String())
	}
	written, err := os.ReadFile(filepath.Join(workspace, "Log5.txt"))
	if err != nil {
		t.Fatalf("uploaded file missing: %v", err)
	}
	if string(written) != content {
		t.Fatalf("uploaded content = %q, want %q", string(written), content)
	}
}

// TestFileUploadWithoutPathReportsPathMismatch 复现事故形态：daemon 读不到请求路径
// （旧版 daemon 只读 X-Prism-Path header 时就是这个样子）→ 必须明确指出是 path 不一致，
// 而不是笼统的一句「临时凭证不允许当前文件操作」。
func TestFileUploadWithoutPathReportsPathMismatch(t *testing.T) {
	server, _ := newFilesTestServer(t)
	token := createUploadTicketPanelStyle(t, server, "Log5.txt", 12)

	recorder := postUploadRequest(t, server, token, "http://daemon/api/v1/files/upload", "hello upload", nil)
	if recorder.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403 (body: %s)", recorder.Code, recorder.Body.String())
	}
	body := recorder.Body.String()
	for _, want := range []string{"临时凭证不允许当前文件操作", "path 不一致", "Log5.txt", "请求未携带 path"} {
		if !strings.Contains(body, want) {
			t.Fatalf("error body %s does not mention %q", body, want)
		}
	}
}

// TestFileUploadLegacyHeaderPathSucceeds 锁定兼容通道：路径只在 X-Prism-Path header 里
// （旧版客户端/旧面板风格）也必须上传成功。
func TestFileUploadLegacyHeaderPathSucceeds(t *testing.T) {
	server, workspace := newFilesTestServer(t)
	const content = "legacy header upload"
	token := createUploadTicketPanelStyle(t, server, "Log5.txt", int64(len(content)))

	recorder := postUploadRequest(t, server, token, "http://daemon/api/v1/files/upload", content,
		map[string]string{filePathHeader: "Log5.txt"})
	if recorder.Code != http.StatusOK {
		t.Fatalf("header-path upload status = %d, want 200 (body: %s)", recorder.Code, recorder.Body.String())
	}
	written, err := os.ReadFile(filepath.Join(workspace, "Log5.txt"))
	if err != nil {
		t.Fatalf("uploaded file missing: %v", err)
	}
	if string(written) != content {
		t.Fatalf("uploaded content = %q, want %q", string(written), content)
	}
}

// TestFileTicketScopeMismatchReportsScope 校验失败文案必须点名不一致的字段：
// 用 file.list 票据去上传，应指出 scope 不一致并给出双方取值。
func TestFileTicketScopeMismatchReportsScope(t *testing.T) {
	server, _ := newFilesTestServer(t)
	token := createFileTicket(t, server, "file.list", ".", []string{}, http.MethodPost)

	recorder := postUploadRequest(t, server, token,
		"http://daemon/api/v1/files/upload?path="+url.QueryEscape("Log5.txt"), "hello upload", nil)
	if recorder.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403 (body: %s)", recorder.Code, recorder.Body.String())
	}
	body := recorder.Body.String()
	for _, want := range []string{"临时凭证不允许当前文件操作", "scope 不一致", "file.list", "file.upload"} {
		if !strings.Contains(body, want) {
			t.Fatalf("error body %s does not mention %q", body, want)
		}
	}
}
