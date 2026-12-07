package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"

	"PrismPanel/internal/resourcepacks"
)

func (s *Server) handleResourcePacks(writer http.ResponseWriter, request *http.Request) {
	path := strings.Trim(strings.TrimPrefix(request.URL.Path, "/api/v1/resource-packs/"), "/")
	switch {
	case path == "settings":
		s.handleResourcePackSettings(writer, request)
	case path == "builds":
		s.handleResourcePackBuilds(writer, request)
	case strings.HasPrefix(path, "builds/"):
		s.handleResourcePackBuild(writer, request, strings.TrimPrefix(path, "builds/"))
	default:
		http.NotFound(writer, request)
	}
}

func (s *Server) handleResourcePackSettings(writer http.ResponseWriter, request *http.Request) {
	switch request.Method {
	case http.MethodGet:
		if err := s.authorize(request, "resourcepack.view"); err != nil {
			writeRequestError(writer, err)
			return
		}
		writeSuccess(writer, map[string]any{"settings": s.resourcePacks.Settings()})
	case http.MethodPut:
		if err := s.authorize(request, "resourcepack.manage"); err != nil {
			writeRequestError(writer, err)
			return
		}
		var input resourcepacks.SettingsInput
		body, err := readBody(request)
		if err == nil {
			err = json.Unmarshal(body, &input)
		}
		if err != nil {
			err = apiError("INVALID_REQUEST", "资源包配置格式无效")
		}
		var view resourcepacks.SettingsView
		if err == nil {
			view, err = s.resourcePacks.SaveSettings(input)
		}
		s.record(request, "resourcepacks.settings.update", "", map[string]any{
			"github_repository": view.GitHubRepository, "netease_email": view.NetEaseEmail,
		}, err)
		if err != nil {
			writeRequestError(writer, err)
			return
		}
		writeSuccess(writer, map[string]any{"settings": view})
	default:
		methodNotAllowed(writer, "GET, PUT")
	}
}

func (s *Server) handleResourcePackBuilds(writer http.ResponseWriter, request *http.Request) {
	switch request.Method {
	case http.MethodGet:
		if err := s.authorize(request, "resourcepack.view"); err != nil {
			writeRequestError(writer, err)
			return
		}
		items := s.resourcePacks.Builds()
		writeSuccess(writer, map[string]any{"items": items, "total": len(items)})
	case http.MethodPost:
		if err := s.authorize(request, "resourcepack.manage"); err != nil {
			writeRequestError(writer, err)
			return
		}
		build, err := s.resourcePacks.StartBuild()
		s.record(request, "resourcepacks.build.start", build.ID, map[string]any{
			"repository": build.Repository, "branch": build.Branch,
		}, err)
		if err != nil {
			writeRequestError(writer, err)
			return
		}
		writeJSON(writer, http.StatusAccepted, response{Success: true, Data: build})
	default:
		methodNotAllowed(writer, "GET, POST")
	}
}

// handleResourcePackBuild 处理 builds/{id} 与 builds/{id}/artifacts/{name}。
func (s *Server) handleResourcePackBuild(writer http.ResponseWriter, request *http.Request, rest string) {
	if request.Method != http.MethodGet {
		methodNotAllowed(writer, "GET")
		return
	}
	if err := s.authorize(request, "resourcepack.view"); err != nil {
		writeRequestError(writer, err)
		return
	}
	parts := strings.Split(rest, "/")
	buildID := strings.TrimSpace(parts[0])
	if buildID == "" {
		http.NotFound(writer, request)
		return
	}
	if len(parts) == 1 {
		build, exists := s.resourcePacks.Build(buildID)
		if !exists {
			writeRequestError(writer, apiError("NOT_FOUND", "构建记录不存在"))
			return
		}
		writeSuccess(writer, build)
		return
	}
	if len(parts) == 3 && parts[1] == "artifacts" {
		s.downloadResourcePackArtifact(writer, request, buildID, strings.TrimSpace(parts[2]))
		return
	}
	http.NotFound(writer, request)
}

func (s *Server) downloadResourcePackArtifact(writer http.ResponseWriter, request *http.Request, buildID, name string) {
	path, exists := s.resourcePacks.ArtifactPath(buildID, name)
	if !exists {
		writeRequestError(writer, apiError("NOT_FOUND", "构建产物不存在"))
		return
	}
	file, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			writeRequestError(writer, apiError("NOT_FOUND", "构建产物已被清理"))
			return
		}
		writeRequestError(writer, err)
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		writeRequestError(writer, err)
		return
	}
	s.record(request, "resourcepacks.artifact.download", buildID, map[string]any{"artifact": name}, nil)
	writer.Header().Set("Content-Type", "application/zip")
	writer.Header().Set("Content-Length", strconv.FormatInt(info.Size(), 10))
	writer.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	if _, err := io.Copy(writer, file); err != nil {
		s.logger.Warn("write resource pack artifact", "build_id", buildID, "artifact", name, "error", err)
	}
}
