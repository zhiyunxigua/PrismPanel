package fileopen

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestUploadUsesRetryableChunks(t *testing.T) {
	payload := []byte("payload")
	localPath := filepath.Join(t.TempDir(), "config.bin")
	if err := os.WriteFile(localPath, payload, 0o600); err != nil {
		t.Fatal(err)
	}

	var offsets []string
	var finals []string
	var headerPaths []string
	var queryPaths []string
	var uploaded []byte
	failFirst := true
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/api/v1/files/authorize":
			var input map[string]any
			if err := json.NewDecoder(request.Body).Decode(&input); err != nil {
				t.Error(err)
			}
			if input["chunked"] != true || input["expected_version"] != "base-version" {
				t.Errorf("unexpected authorization: %#v", input)
			}
			writeTestJSON(writer, http.StatusOK, map[string]any{"success": true, "data": map[string]any{
				"mode": "proxy", "endpoint": "/upload", "ticket": "ticket",
				"resource_type": "instance", "resource_id": "server-a", "path": "config.bin", "chunk_size": 3,
			}})
		case "/upload":
			offset := request.Header.Get("X-Prism-Upload-Offset")
			offsets = append(offsets, offset)
			finals = append(finals, request.Header.Get("X-Prism-Upload-Final"))
			headerPaths = append(headerPaths, request.Header.Get(filePathHeader))
			queryPaths = append(queryPaths, request.URL.Query().Get("path"))
			chunk, err := io.ReadAll(request.Body)
			if err != nil {
				t.Error(err)
			}
			if failFirst {
				failFirst = false
				writeTestJSON(writer, http.StatusInternalServerError, map[string]any{"success": false, "error": map[string]any{"code": "TEMPORARY", "message": "retry"}})
				return
			}
			uploaded = append(uploaded, chunk...)
			writeTestJSON(writer, http.StatusOK, map[string]any{"success": true, "data": map[string]any{}})
		default:
			http.NotFound(writer, request)
		}
	}))
	defer server.Close()

	service := New(t.TempDir(), nil)
	task := &watchTask{
		input:   Input{NodeID: "node-a", ResourceType: "instance", ResourceID: "server-a", Path: "config.bin", Name: "config.bin", Size: int64(len(payload))},
		runtime: Runtime{APIBaseURL: server.URL, ProxySession: "session"}, localPath: localPath, baseVersion: "base-version",
	}
	if err := service.upload(context.Background(), task); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(offsets, []string{"0", "0", "3", "6"}) {
		t.Fatalf("unexpected chunk offsets: %#v", offsets)
	}
	if !reflect.DeepEqual(finals, []string{"false", "false", "false", "true"}) {
		t.Fatalf("unexpected final markers: %#v", finals)
	}
	if !reflect.DeepEqual(uploaded, payload) {
		t.Fatalf("unexpected uploaded payload: %q", uploaded)
	}
	digest := sha256.Sum256(payload)
	if task.baseVersion != hex.EncodeToString(digest[:]) {
		t.Fatalf("base version was not updated: %s", task.baseVersion)
	}
	// 路径必须同时走 query 与 ASCII 安全的 X-Prism-Path header（旧版 daemon 只读后者，
	// 读不到就把路径归一成 "." → 回传失败报「临时凭证不允许当前文件操作」）。
	for index := range offsets {
		if queryPaths[index] != "config.bin" {
			t.Fatalf("query path = %q, want config.bin", queryPaths[index])
		}
		if headerPaths[index] != "config.bin" {
			t.Fatalf("legacy %s header = %q, want config.bin", filePathHeader, headerPaths[index])
		}
	}
}

// TestUploadOmitsLegacyPathHeaderForNonASCIIPath 非 ASCII 路径不得写入 header
// （Go 客户端会拒绝非 Latin-1 头值），只能依赖支持 ?path= query 的新版 daemon。
func TestUploadOmitsLegacyPathHeaderForNonASCIIPath(t *testing.T) {
	payload := []byte("payload")
	localPath := filepath.Join(t.TempDir(), "config.txt")
	if err := os.WriteFile(localPath, payload, 0o600); err != nil {
		t.Fatal(err)
	}

	const remotePath = "测试/配置.txt"
	var headerPath string
	var queryPath string
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/api/v1/files/authorize":
			writeTestJSON(writer, http.StatusOK, map[string]any{"success": true, "data": map[string]any{
				"mode": "proxy", "endpoint": "/upload", "ticket": "ticket",
				"resource_type": "instance", "resource_id": "server-a", "path": remotePath, "chunk_size": 3,
			}})
		case "/upload":
			headerPath = request.Header.Get(filePathHeader)
			queryPath = request.URL.Query().Get("path")
			writeTestJSON(writer, http.StatusOK, map[string]any{"success": true, "data": map[string]any{}})
		default:
			http.NotFound(writer, request)
		}
	}))
	defer server.Close()

	service := New(t.TempDir(), nil)
	task := &watchTask{
		input:   Input{NodeID: "node-a", ResourceType: "instance", ResourceID: "server-a", Path: remotePath, Name: "config.txt", Size: int64(len(payload))},
		runtime: Runtime{APIBaseURL: server.URL, ProxySession: "session"}, localPath: localPath, baseVersion: "base-version",
	}
	if err := service.upload(context.Background(), task); err != nil {
		t.Fatal(err)
	}
	if queryPath != remotePath {
		t.Fatalf("query path = %q, want %q", queryPath, remotePath)
	}
	if headerPath != "" {
		t.Fatalf("non-ASCII path must not be sent as a header, got %q", headerPath)
	}
}

func writeTestJSON(writer http.ResponseWriter, status int, value any) {
	writer.Header().Set("Content-Type", "application/json")
	writer.WriteHeader(status)
	_ = json.NewEncoder(writer).Encode(value)
}
