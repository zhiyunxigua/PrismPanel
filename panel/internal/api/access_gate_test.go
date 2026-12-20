package api

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"PrismPanel/internal/auth"
	"PrismPanel/internal/config"
)

func guestRouter(t *testing.T) http.Handler {
	t.Helper()
	cfg := config.Default()
	dir := t.TempDir()
	cfg.Frontend.Directory = dir
	if err := os.Mkdir(filepath.Join(dir, "assets"), 0750); err != nil {
		t.Fatal(err)
	}
	manifest := `{
		"index.html":{"file":"assets/index.js","css":["assets/style.css"],"dynamicImports":["business"]},
		"src/views/LoginView.vue":{"file":"assets/login.js","imports":["shared","index.html"]},
		"shared":{"file":"assets/shared.js","imports":["index.html"]},
		"business":{"file":"assets/private.js"}
	}`
	for name, body := range map[string]string{
		"asset-manifest.json": manifest, "index.html": "login page", "assets/index.js": "entry",
		"assets/login.js": "login", "assets/style.css": "style", "assets/shared.js": "shared", "assets/private.js": "private",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	s := &Server{config: cfg, auth: &auth.Service{}, logger: slog.Default()}
	return s.routes()
}

func TestGuest404BeforeRouting(t *testing.T) {
	router := guestRouter(t)
	for _, credential := range []string{"guest", "expired-cookie", "invalid-key"} {
		var baseline http.Header
		for _, tc := range []struct{ method, path string }{
			{"GET", "/api/v1/missing"}, {"GET", "/api/v1/dashboard"}, {"POST", "/api/v1/users"},
			{"HEAD", "/api/v1/health"}, {"OPTIONS", "/api/v1/audit"}, {"GET", "/api/v1/auth/session"},
			{"DELETE", "/api/v1/servers/example"}, {"GET", "/api/v1/ws/console"},
			{"GET", "/api/v1/permissions"}, {"GET", "/api/v1/playerdata/profile"},
			{"GET", "/api/v1/winapp/update"}, {"HEAD", "/api/v1/winapp/releases/1.0.0/download"},
			{"GET", "/api/v1/instances"}, {"GET", "/api//v1/nodes"}, {"GET", "/api/v1/auth/login"},
			{"POST", "/api/v1/auth/status"}, {"GET", "/api/v1/auth/status/"}, {"GET", "/asset-manifest.json"},
			{"GET", "/assets/private.js"}, {"GET", "/missing"}, {"POST", "/"},
		} {
			req := httptest.NewRequest(tc.method, tc.path, nil)
			if credential == "expired-cookie" {
				req.AddCookie(&http.Cookie{Name: "prism_session", Value: "bad"})
			}
			if credential == "invalid-key" {
				req.Header.Set("X-API-Key", "bad")
			}
			if tc.method == "POST" {
				req.Header.Set("Origin", "https://other.invalid")
			}
			if tc.path == "/api/v1/ws/console" {
				req.Header.Set("Upgrade", "websocket")
				req.Header.Set("Connection", "Upgrade")
			}
			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)
			if w.Code != 404 || w.Body.String() != "404 page not found\n" {
				t.Fatalf("%s %s %s returned %d %q", credential, tc.method, tc.path, w.Code, w.Body.String())
			}
			headers := w.Header().Clone()
			headers.Del("X-Request-ID")
			if baseline == nil {
				baseline = headers
			}
			if !reflect.DeepEqual(baseline, headers) {
				t.Fatalf("different response headers on %s", tc.path)
			}
		}
	}
}

func TestLoginBootstrapAllowlist(t *testing.T) {
	router := guestRouter(t)
	for _, name := range []string{"/", "/index.html", "/assets/index.js", "/assets/style.css", "/assets/login.js", "/assets/shared.js"} {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest("GET", name, nil))
		if w.Code != 200 {
			t.Fatalf("login resource %s returned %d", name, w.Code)
		}
	}
	if !guestRequest(httptest.NewRequest("GET", "/api/v1/auth/status", nil), nil) {
		t.Fatal("status must be available before login")
	}
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest("POST", "/api/v1/auth/login", strings.NewReader("invalid-json")))
	if w.Code != 400 {
		t.Fatalf("login status=%d", w.Code)
	}
	req := httptest.NewRequest("POST", "/api/v1/auth/login", nil)
	req.Header.Set("Origin", "https://other.invalid")
	w = httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != 403 {
		t.Fatal("login lost origin validation")
	}
}
