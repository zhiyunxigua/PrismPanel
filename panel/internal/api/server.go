package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"PrismPanel/internal/auth"
	"PrismPanel/internal/buildinfo"
	"PrismPanel/internal/config"
	"PrismPanel/internal/daemon"
	panelmetrics "PrismPanel/internal/metrics"
	"PrismPanel/internal/netgames"
	panelnodes "PrismPanel/internal/nodes"
	"PrismPanel/internal/playerdata"
	panelplugins "PrismPanel/internal/plugins"
	"PrismPanel/internal/resourcepacks"
	"PrismPanel/internal/schedule"
	"PrismPanel/internal/store"
	"PrismPanel/internal/winappupdates"
)

type Server struct {
	config        config.Config
	connections   *daemon.Manager
	auth          *auth.Service
	store         *store.Store
	nodes         *panelnodes.Service
	metrics       *panelmetrics.Store
	plugins       *panelplugins.Repository
	winApp        *winappupdates.Repository
	netGames      *netgames.Service
	scheduler     *schedule.Service
	playerData    *playerdata.Client
	resourcePacks *resourcepacks.Service
	fileProxies   *fileProxyStore
	http          *http.Server
	logger        *slog.Logger
	proxySyncMu   sync.Mutex
	operatorMu    sync.Mutex
	lobbyMu       sync.Mutex
	lobbyCache    map[string][]string
	fileSyncMu    sync.RWMutex
	fileSync      map[string]*fileSyncTask
}

type response struct {
	Success   bool   `json:"success"`
	Data      any    `json:"data,omitempty"`
	Error     any    `json:"error,omitempty"`
	RequestID string `json:"request_id,omitempty"`
}

func NewServer(
	cfg config.Config,
	authService *auth.Service,
	repository *store.Store,
	nodeService *panelnodes.Service,
	connectionManager *daemon.Manager,
	metricStore *panelmetrics.Store,
	pluginRepository *panelplugins.Repository,
	winAppRepository *winappupdates.Repository,
	netGameService *netgames.Service,
	scheduler *schedule.Service,
	resourcePackService *resourcepacks.Service,
	logger *slog.Logger,
) *Server {
	server := &Server{
		config: cfg, auth: authService, store: repository, connections: connectionManager,
		nodes: nodeService, metrics: metricStore, plugins: pluginRepository, winApp: winAppRepository, netGames: netGameService,
		scheduler: scheduler, playerData: playerdata.NewClient(cfg.PlayerData.BaseURL, cfg.PlayerData.Token), fileProxies: newFileProxyStore(), logger: logger,
		resourcePacks: resourcePackService,
		fileSync:      make(map[string]*fileSyncTask),
		lobbyCache:    make(map[string][]string),
	}
	connectionManager.AddStatusCallback(func(_ string, status daemon.RuntimeStatus) {
		if status.State == "ONLINE" {
			go server.reconcileAllProxies(context.Background())
			go server.reconcileLobbyCatalog(context.Background())
			go server.reconcileOperators(context.Background())
		}
	})
	go server.reconcileAllProxies(context.Background())
	go server.reconcileLobbyCatalog(context.Background())
	go server.reconcileOperators(context.Background())
	go func() {
		// Daemon-initiated starts and restarts do not notify the panel, so refresh
		// proxy backends periodically; stopped lobbies must leave the join list.
		ticker := time.NewTicker(60 * time.Second)
		defer ticker.Stop()
		for now := range ticker.C {
			server.pruneFileSyncs(now)
			server.reconcileAllProxies(context.Background())
		}
	}()
	server.http = &http.Server{
		Addr:                         net.JoinHostPort(cfg.Server.Listen, fmt.Sprintf("%d", cfg.Server.Port)),
		Handler:                      server.routes(),
		DisableGeneralOptionsHandler: true,
		ReadHeaderTimeout:            10 * time.Second,
		IdleTimeout:                  75 * time.Second,
	}
	return server
}

func (server *Server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/auth/status", server.handleAuthStatus)
	mux.HandleFunc("/api/v1/auth/login", server.handleLogin)
	mux.HandleFunc("/api/v1/auth/logout", server.requireAuth(server.handleLogout))
	mux.HandleFunc("/api/v1/auth/session", server.requireAuth(server.handleSession))
	mux.HandleFunc("/api/v1/auth/client-ip", server.requireAuth(server.handleClientIP))
	mux.HandleFunc("/api/v1/features", server.requireAuth(server.handleFeatures))
	mux.HandleFunc("/api/v1/auth/password", server.requireAuth(server.handlePassword))
	mux.HandleFunc("/api/v1/users", server.requireAuth(server.handleUsers))
	mux.HandleFunc("/api/v1/users/", server.requireAuth(server.handleUser))
	mux.HandleFunc("/api/v1/user-groups", server.requireAuth(server.handleUserGroups))
	mux.HandleFunc("/api/v1/user-groups/", server.requireAuth(server.handleUserGroup))
	mux.HandleFunc("/api/v1/permissions", server.requireSuperAdmin(server.handlePermissions))
	mux.HandleFunc("/api/v1/audit", server.requirePermission("audit.view", server.handleAudit))
	mux.HandleFunc("/api/v1/audit/actions", server.requirePermission("audit.view", server.handleAuditActions))
	mux.HandleFunc("/api/v1/alerts", server.requireAuth(server.handleAlerts))
	mux.HandleFunc("/api/v1/alerts/", server.requireAuth(server.handleAlert))
	mux.HandleFunc("/api/v1/health", server.requireAuth(server.handleHealth))
	mux.HandleFunc("/api/v1/dashboard", server.requireAuth(server.handleDashboard))
	mux.HandleFunc("/api/v1/nodes", server.requireAuth(server.handleNodes))
	mux.HandleFunc("/api/v1/nodes/", server.requireAuth(server.handleNode))
	mux.HandleFunc("/api/v1/servers", server.requireAuth(server.handleServers))
	mux.HandleFunc("/api/v1/servers/", server.requireAuth(server.handleServer))
	mux.HandleFunc("/api/v1/instances/", server.requireAuth(server.handleInstance))
	mux.HandleFunc("/api/v1/scheduled-tasks", server.requireAuth(server.handleScheduledTasks))
	mux.HandleFunc("/api/v1/scheduled-tasks/", server.requireAuth(server.handleScheduledTask))
	mux.HandleFunc("/api/v1/task-runs", server.requireAuth(server.handleTaskRuns))
	mux.HandleFunc("/api/v1/task-runs/", server.requireAuth(server.handleTaskRun))
	mux.HandleFunc("/api/v1/deployments/", server.requireAuth(server.handleDeployment))
	mux.HandleFunc("/api/v1/plugins", server.requireAuth(server.handlePlugins))
	mux.HandleFunc("/api/v1/plugins/", server.requireAuth(server.handlePluginArtifact))
	mux.HandleFunc("/api/v1/plugins/rescan", server.requireAuth(server.handlePluginRescan))
	mux.HandleFunc("/api/v1/proxy-sync-rules", server.requireAuth(server.handleProxySyncRules))
	mux.HandleFunc("/api/v1/plugin-deploy-preferences", server.requireAuth(server.handlePluginDeployPreferences))
	mux.HandleFunc("/api/v1/net-games/settings", server.requireSuperAdmin(server.handleNetGameSettings))
	mux.HandleFunc("/api/v1/net-games/account", server.requireSuperAdmin(server.handleNetGameAccount))
	mux.HandleFunc("/api/v1/net-games/account/verify", server.requireSuperAdmin(server.handleNetGameAccountVerify))
	mux.HandleFunc("/api/v1/net-games/collect", server.requireSuperAdmin(server.handleNetGameCollect))
	mux.HandleFunc("/api/v1/net-games/collector-status", server.requireSuperAdmin(server.handleNetGameCollectorStatus))
	mux.HandleFunc("/api/v1/net-games/catalog", server.requirePermission("dashboard.view", server.handleNetGameCatalog))
	mux.HandleFunc("/api/v1/net-games/series", server.requirePermission("dashboard.view", server.handleNetGameSeries))
	mux.HandleFunc("/api/v1/net-games/", server.requirePermission("dashboard.view", server.handleNetGame))
	mux.HandleFunc("/api/v1/user/preferences/net-games", server.requirePermission("dashboard.view", server.handleNetGamePreference))
	mux.HandleFunc("/api/v1/players/transfer", server.requireAuth(server.handlePlayerTransfer))
	mux.HandleFunc("/api/v1/playerdata/profile", server.requirePermission("player.view", server.handlePlayerDataProfile))
	mux.HandleFunc("/api/v1/playerdata/players/", server.requirePermission("player.view", server.handlePlayerDataPlayer))
	mux.HandleFunc("/api/v1/playerdata/orders/notify-ship", server.requirePermission("playerdata.ship", server.handlePlayerDataNotifyShip))
	mux.HandleFunc("/api/v1/mail/send", server.requirePermission("mail.send", server.handleMailSend))
	mux.HandleFunc("/api/v1/tickets", server.requireAuth(server.handleTickets))
	mux.HandleFunc("/api/v1/tickets/", server.requireAuth(server.handleTicket))
	mux.HandleFunc("/api/v1/ticket-grants", server.requireAuth(server.handleTicketGrants))
	mux.HandleFunc("/api/v1/ticket-grants/", server.requireAuth(server.handleTicketGrants))
	mux.HandleFunc("/api/v1/player-bindings", server.requireAuth(server.handlePlayerBindings))
	mux.HandleFunc("/api/v1/operators", server.requireSuperAdmin(server.handleOperators))
	mux.HandleFunc("/api/v1/operators/", server.requireSuperAdmin(server.handleOperator))
	mux.HandleFunc("/api/v1/winapp/update", server.requireAuth(server.handleWinAppUpdate))
	mux.HandleFunc("/api/v1/winapp/releases", server.requireSuperAdmin(server.handleWinAppReleases))
	mux.HandleFunc("/api/v1/winapp/releases/", server.requireAuth(server.handleWinAppReleaseDownload))
	mux.HandleFunc("/api/v1/firewall/nodes", server.requireAuth(server.handleFirewall))
	mux.HandleFunc("/api/v1/firewall/nodes/", server.requireAuth(server.handleFirewall))
	mux.HandleFunc("/api/v1/resource-packs/settings", server.requireAuth(server.handleResourcePacks))
	mux.HandleFunc("/api/v1/resource-packs/builds", server.requireAuth(server.handleResourcePacks))
	mux.HandleFunc("/api/v1/resource-packs/builds/", server.requireAuth(server.handleResourcePacks))
	mux.HandleFunc("/api/v1/files/authorize", server.requireAuth(server.handleFileAuthorize))
	mux.HandleFunc("/api/v1/files/export", server.requireAuth(server.handleFileExport))
	mux.HandleFunc("/api/v1/files/proxy/", server.requireAuth(server.handleFileProxy))
	mux.HandleFunc("/api/v1/file-syncs", server.requireAuth(server.handleFileSyncs))
	mux.HandleFunc("/api/v1/file-syncs/", server.requireAuth(server.handleFileSync))
	mux.HandleFunc("/api/v1/ws/console", server.requireAuth(server.handleConsoleProxy))
	mux.Handle("/", frontendHandler(server.config.Frontend.Directory))
	return server.withRequestID(server.accessGate(server.checkOrigin(mux)))
}

func (s *Server) ListenAndServe() error {
	return s.http.ListenAndServe()
}

func (s *Server) Shutdown(ctx context.Context) error {
	return s.http.Shutdown(ctx)
}

func (s *Server) handleHealth(writer http.ResponseWriter, _ *http.Request) {
	writeSuccess(writer, map[string]any{"panel": "ok", "version": buildinfo.Version})
}

func frontendHandler(directory string) http.Handler {
	if info, err := os.Stat(directory); err != nil || !info.IsDir() {
		return http.NotFoundHandler()
	}
	root := filepath.Clean(directory)
	files := http.FileServer(http.Dir(root))
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path == "/" || request.URL.Path == "/index.html" {
			// FileServer redirects /index.html to ./ by default. Serve the same
			// entry document for both explicit login paths.
			entry := request.Clone(request.Context())
			entry.URL.Path = "/"
			entry.URL.RawPath = ""
			http.ServeFile(writer, entry, filepath.Join(root, "index.html"))
			return
		}
		if !strings.HasPrefix(request.URL.Path, "/assets/") {
			http.NotFound(writer, request)
			return
		}
		cleanPath := strings.TrimPrefix(path.Clean("/"+request.URL.Path), "/")
		target := filepath.Join(root, filepath.FromSlash(cleanPath))
		if info, err := os.Stat(target); err == nil && !info.IsDir() {
			files.ServeHTTP(writer, request)
			return
		}
		http.NotFound(writer, request)
	})
}

func writeSuccess(writer http.ResponseWriter, data any) {
	writeJSON(writer, http.StatusOK, response{Success: true, Data: data})
}

func writeError(writer http.ResponseWriter, err error) {
	writeRequestError(writer, err)
}

func writeJSON(writer http.ResponseWriter, status int, value any) {
	if payload, ok := value.(response); ok {
		payload.RequestID = writer.Header().Get("X-Request-ID")
		value = payload
	}
	writer.Header().Set("Content-Type", "application/json; charset=utf-8")
	writer.WriteHeader(status)
	_ = json.NewEncoder(writer).Encode(value)
}

func readBody(request *http.Request) (json.RawMessage, error) {
	defer request.Body.Close()
	contents, err := io.ReadAll(io.LimitReader(request.Body, 1024*1024+1))
	if err != nil {
		return nil, &daemon.APIError{Code: "INVALID_REQUEST", Message: "请求体读取失败"}
	}
	if len(contents) > 1024*1024 {
		return nil, &daemon.APIError{Code: "INVALID_REQUEST", Message: "请求体超过 1 MiB 限制"}
	}
	if !json.Valid(contents) {
		return nil, &daemon.APIError{Code: "INVALID_REQUEST", Message: "请求体不是有效 JSON"}
	}
	return contents, nil
}
