package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"

	"PrismPanel/internal/auth"
	"PrismPanel/internal/store"
)

// Authenticate before ServeMux performs matching, redirects or method checks.
// The only public API operations are the ones required to bootstrap a login.
func (s *Server) accessGate(next http.Handler) http.Handler {
	assets := loginAssets(s.config.Frontend.Directory)
	if len(assets) == 0 && s.logger != nil {
		s.logger.Warn("login assets unavailable; rebuild and deploy the frontend including asset-manifest.json", "directory", s.config.Frontend.Directory)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "same-origin")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Cache-Control", "private, no-store")
		if guestRequest(r, assets) {
			next.ServeHTTP(w, r)
			return
		}

		session, err := s.authenticateRequest(w, r)
		if err != nil || session.User.ID == "" {
			if err != nil && !errors.Is(err, auth.ErrUnauthenticated) && s.logger != nil {
				s.logger.Error("authenticate request", "request_id", requestID(r), "error", err)
			}
			http.NotFound(w, r)
			return
		}
		ctx := context.WithValue(r.Context(), sessionContextKey{}, session)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func (s *Server) authenticateRequest(w http.ResponseWriter, r *http.Request) (store.Session, error) {
	if cookie, err := r.Cookie(s.config.Auth.CookieName); err == nil && cookie.Value != "" {
		session, err := s.auth.Authenticate(r.Context(), cookie.Value)
		if !errors.Is(err, auth.ErrUnauthenticated) {
			return session, err
		}
		s.clearSessionCookie(w)
	}
	if key := strings.TrimSpace(r.Header.Get("X-API-Key")); key != "" {
		return s.auth.AuthenticateAPIKey(r.Context(), key)
	}
	return store.Session{}, auth.ErrUnauthenticated
}

func guestRequest(r *http.Request, assets map[string]bool) bool {
	p := r.URL.EscapedPath()
	switch r.Method {
	case http.MethodPost:
		return p == "/api/v1/auth/login"
	case http.MethodGet:
		if p == "/api/v1/auth/status" {
			return true
		}
		fallthrough
	case http.MethodHead:
		return p == "/" || p == "/index.html" || assets[p]
	}
	return false
}

// Follow only static imports. Lazy business views and the manifest itself
// stay private. A missing manifest must not open the whole assets tree.
func loginAssets(directory string) map[string]bool {
	type chunk struct {
		File    string   `json:"file"`
		Imports []string `json:"imports"`
		CSS     []string `json:"css"`
		Assets  []string `json:"assets"`
	}
	var manifest map[string]chunk
	data, err := os.ReadFile(filepath.Join(directory, "asset-manifest.json"))
	if err != nil || json.Unmarshal(data, &manifest) != nil {
		return nil
	}
	files := make(map[string]bool)
	add := func(file string) {
		if strings.HasPrefix(file, "assets/") && path.Clean(file) == file && !strings.Contains(file, "\\") {
			files["/"+file] = true
		}
	}
	var visit func(string)
	visit = func(key string) {
		item, ok := manifest[key]
		if !ok {
			return
		}
		delete(manifest, key)
		add(item.File)
		for _, file := range item.CSS {
			add(file)
		}
		for _, file := range item.Assets {
			add(file)
		}
		for _, dep := range item.Imports {
			visit(dep)
		}
	}
	visit("index.html")
	visit("src/views/LoginView.vue")
	return files
}
