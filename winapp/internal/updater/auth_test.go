package updater

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"PrismPanel-winapp/internal/proxy"
)

func TestUpdateUsesPanelSession(t *testing.T) {
	dir := t.TempDir()
	for _, env := range []string{"LocalAppData", "XDG_CACHE_HOME", "HOME"} {
		t.Setenv(env, dir)
	}
	const sample = "MZ-test-only"
	const download = "/api/v1/winapp/releases/1.0.1/download"
	panel := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(proxy.ClientSessionHeader) != "" {
			t.Error("local session header escaped the proxy")
		}
		if r.URL.Path == "/api/v1/auth/login" {
			http.SetCookie(w, &http.Cookie{Name: "test", Value: "valid", Path: "/"})
			return
		}
		if cookie, err := r.Cookie("test"); err != nil || cookie.Value != "valid" {
			http.NotFound(w, r)
			return
		}
		if r.URL.Path == download {
			io.WriteString(w, sample)
			return
		}
		io.WriteString(w, `{"success":true,"data":{"current_version":"1.0.0"}}`)
	}))
	defer panel.Close()
	target, _ := url.Parse(panel.URL)
	p, err := proxy.New(proxy.Config{Target: target})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Start(); err != nil {
		t.Fatal(err)
	}
	defer p.Close(context.Background())
	session, err := p.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Check(context.Background(), p.URL(), session, "1.0.0"); err == nil {
		t.Fatal("anonymous check succeeded")
	}
	req, _ := http.NewRequest("POST", p.URL()+"/api/v1/auth/login", nil)
	req.Header.Set(proxy.ClientSessionHeader, session)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if _, err := Check(context.Background(), p.URL(), session, "1.0.0"); err != nil {
		t.Fatal(err)
	}
	release := Release{Version: "1.0.1", Platform: "windows", Arch: "amd64", DownloadURL: download, Size: int64(len(sample)), SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(sample)))}
	if _, err := Download(context.Background(), p.URL(), session, release); err != nil {
		t.Fatal(err)
	}
	if _, err := localProxyURL("https://example.test", session); err == nil {
		t.Fatal("accepted non-local session destination")
	}
}
