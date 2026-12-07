package resourcepacks

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

const (
	buildStatusQueued    = "queued"
	buildStatusRunning   = "running"
	buildStatusSucceeded = "succeeded"
	buildStatusFailed    = "failed"

	buildsFileName = "builds.json"
	maxBuildsKept  = 10
)

// Artifact 是一次构建产物的元信息。
type Artifact struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
	Path   string `json:"-"`
}

// Build 是一次构建的完整记录。
type Build struct {
	ID         string     `json:"id"`
	Status     string     `json:"status"`
	Stage      string     `json:"stage"`
	Repository string     `json:"repository"`
	Branch     string     `json:"branch"`
	Commit     string     `json:"commit,omitempty"`
	StartedAt  time.Time  `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
	DurationMS int64      `json:"duration_ms"`
	Packs      []Pack     `json:"packs"`
	Skipped    []Skip     `json:"skipped"`
	Artifacts  []Artifact `json:"artifacts"`
	Error      string     `json:"error,omitempty"`
	Log        []string   `json:"log"`
}

type Service struct {
	settings   *settingsStore
	root       string
	logger     *slog.Logger
	client     *http.Client
	buildMu    sync.Mutex
	recordMu   sync.Mutex
	settingsMu sync.Mutex
	current    Settings
	builds     map[string]*Build
	order      []string
	running    bool
}

func NewService(directory string, masterKey []byte, logger *slog.Logger) (*Service, error) {
	store, err := newSettingsStore(directory, masterKey)
	if err != nil {
		return nil, err
	}
	settings, err := store.load()
	if err != nil {
		return nil, err
	}
	if logger == nil {
		logger = slog.Default()
	}
	service := &Service{
		settings: store,
		root:     directory,
		logger:   logger,
		current:  settings,
		client:   &http.Client{Timeout: 10 * time.Minute},
		builds:   make(map[string]*Build),
	}
	if err := service.loadBuilds(); err != nil {
		logger.Warn("load resource pack builds", "error", err)
	}
	return service, nil
}

func (s *Service) Settings() SettingsView {
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	return s.current.View()
}

// SaveSettings 合并入参：空的令牌/密码表示保持原值，避免前端回显密钥。
func (s *Service) SaveSettings(input SettingsInput) (SettingsView, error) {
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()

	next := s.current
	next.GitHubRepository = normalizeRepository(input.GitHubRepository)
	next.GitHubBranch = input.GitHubBranch
	next.NetEaseEmail = input.NetEaseEmail
	next.ReviewItemID = input.ReviewItemID
	next.EncryptItemID = input.EncryptItemID
	if token := input.GitHubToken; token != "" {
		next.GitHubToken = token
	}
	if password := input.NetEasePassword; password != "" {
		next.NetEasePassword = password
	}
	next = next.Normalize()
	if next.GitHubRepository != "" && !validRepository(next.GitHubRepository) {
		return SettingsView{}, errors.New("GitHub 仓库地址格式应为 owner/name")
	}
	next.UpdatedAt = time.Now().UTC()
	if err := s.settings.save(next); err != nil {
		return SettingsView{}, err
	}
	s.current = next
	return next.View(), nil
}

// Builds 返回最近的构建记录，按开始时间倒序。
func (s *Service) Builds() []Build {
	s.recordMu.Lock()
	defer s.recordMu.Unlock()
	items := make([]Build, 0, len(s.order))
	for _, id := range s.order {
		if build, exists := s.builds[id]; exists {
			items = append(items, *build)
		}
	}
	return items
}

func (s *Service) Build(id string) (Build, bool) {
	s.recordMu.Lock()
	defer s.recordMu.Unlock()
	build, exists := s.builds[id]
	if !exists {
		return Build{}, false
	}
	return *build, true
}

// ArtifactPath 返回指定构建产物的本地路径，名称必须与记录一致。
func (s *Service) ArtifactPath(buildID, name string) (string, bool) {
	build, exists := s.Build(buildID)
	if !exists {
		return "", false
	}
	for _, artifact := range build.Artifacts {
		if artifact.Name == name {
			return artifact.Path, true
		}
	}
	return "", false
}

// StartBuild 异步触发一次构建，立即返回排队中的记录。
func (s *Service) StartBuild() (Build, error) {
	s.settingsMu.Lock()
	settings := s.current
	s.settingsMu.Unlock()
	if settings.GitHubRepository == "" {
		return Build{}, ErrRepositoryNotConfigured
	}
	if !validRepository(settings.GitHubRepository) {
		return Build{}, errors.New("GitHub 仓库地址格式应为 owner/name")
	}

	s.buildMu.Lock()
	if s.running {
		s.buildMu.Unlock()
		return Build{}, errors.New("已有构建正在进行，请稍后再试")
	}
	s.running = true
	s.buildMu.Unlock()

	id := randomID()
	build := &Build{
		ID:         id,
		Status:     buildStatusQueued,
		Stage:      "queued",
		Repository: settings.GitHubRepository,
		Branch:     settings.GitHubBranch,
		StartedAt:  time.Now().UTC(),
		Packs:      []Pack{},
		Skipped:    []Skip{},
		Artifacts:  []Artifact{},
		Log:        []string{},
	}
	s.recordMu.Lock()
	s.builds[id] = build
	s.order = append([]string{id}, s.order...)
	s.trimLocked()
	s.persistLocked()
	snapshot := *build
	s.recordMu.Unlock()

	go s.run(id, settings)
	return snapshot, nil
}

func (s *Service) run(id string, settings Settings) {
	defer func() {
		s.buildMu.Lock()
		s.running = false
		s.buildMu.Unlock()
	}()
	started := time.Now()
	workDir := filepath.Join(s.root, "work", id)
	artifactDir := filepath.Join(s.root, "artifacts", id)
	defer os.RemoveAll(workDir)

	fail := func(stage string, err error) {
		s.update(id, func(build *Build) {
			build.Status = buildStatusFailed
			build.Stage = stage
			build.Error = err.Error()
			finished := time.Now().UTC()
			build.FinishedAt = &finished
			build.DurationMS = time.Since(started).Milliseconds()
			build.Log = append(build.Log, err.Error())
		})
		s.logger.Warn("resource pack build failed", "build_id", id, "stage", stage, "error", err)
	}

	if err := os.MkdirAll(workDir, 0o750); err != nil {
		fail("prepare", err)
		return
	}

	s.update(id, func(build *Build) {
		build.Status = buildStatusRunning
		build.Stage = "fetching"
		build.Log = append(build.Log, "开始下载仓库 "+settings.GitHubRepository+"@"+settings.GitHubBranch)
	})
	archivePath := filepath.Join(workDir, "repository.zip")
	if _, err := downloadRepository(context.Background(), s.client, settings.GitHubRepository, settings.GitHubBranch, settings.GitHubToken, archivePath); err != nil {
		fail("fetching", err)
		return
	}
	repoRoot, commit, err := extractArchive(archivePath, filepath.Join(workDir, "source"))
	if err != nil {
		fail("fetching", err)
		return
	}
	s.update(id, func(build *Build) {
		build.Commit = commit
		build.Stage = "collecting"
		build.Log = append(build.Log, "仓库已解压，commit "+commit)
	})

	packs, skipped, err := collectPacks(repoRoot)
	if err != nil {
		fail("collecting", err)
		return
	}
	if len(packs) == 0 {
		fail("collecting", errors.New("仓库里没有找到任何带 manifest.json 的资源包"))
		return
	}
	s.update(id, func(build *Build) {
		build.Packs = packs
		build.Skipped = skipped
		build.Stage = "packaging"
		build.Log = append(build.Log, fmt.Sprintf("识别到 %d 个包（行为包 %d，资源包 %d）", len(packs), countKind(packs, PackBehavior), countKind(packs, PackResource)))
	})

	reviewArtifact, err := buildReviewPackage(repoRoot, workDir, artifactDir, packs)
	if err != nil {
		fail("packaging", err)
		return
	}
	serverArtifact, err := buildServerPackage(repoRoot, workDir, artifactDir, packs)
	if err != nil {
		fail("packaging", err)
		return
	}

	s.update(id, func(build *Build) {
		build.Status = buildStatusSucceeded
		build.Stage = "done"
		build.Artifacts = []Artifact{reviewArtifact, serverArtifact}
		finished := time.Now().UTC()
		build.FinishedAt = &finished
		build.DurationMS = time.Since(started).Milliseconds()
		build.Log = append(build.Log,
			"审核包 "+reviewArtifact.Name+"  "+humanSize(reviewArtifact.Size),
			"服务器包 "+serverArtifact.Name+"  "+humanSize(serverArtifact.Size),
		)
	})
	s.logger.Info("resource pack build finished", "build_id", id, "packs", len(packs))
	s.cleanupArtifacts()
}

func (s *Service) update(id string, mutate func(build *Build)) {
	s.recordMu.Lock()
	defer s.recordMu.Unlock()
	build, exists := s.builds[id]
	if !exists {
		return
	}
	next := *build
	next.Packs = append([]Pack(nil), build.Packs...)
	next.Skipped = append([]Skip(nil), build.Skipped...)
	next.Artifacts = append([]Artifact(nil), build.Artifacts...)
	next.Log = append([]string(nil), build.Log...)
	mutate(&next)
	s.builds[id] = &next
	s.persistLocked()
}

func (s *Service) trimLocked() {
	if len(s.order) <= maxBuildsKept {
		return
	}
	removed := s.order[maxBuildsKept:]
	s.order = s.order[:maxBuildsKept]
	for _, id := range removed {
		delete(s.builds, id)
		_ = os.RemoveAll(filepath.Join(s.root, "artifacts", id))
	}
}

// cleanupArtifacts 只保留最近若干次构建的产物目录。
func (s *Service) cleanupArtifacts() {
	s.recordMu.Lock()
	kept := map[string]struct{}{}
	for _, id := range s.order {
		kept[id] = struct{}{}
	}
	s.recordMu.Unlock()
	entries, err := os.ReadDir(filepath.Join(s.root, "artifacts"))
	if err != nil {
		return
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		if _, exists := kept[entry.Name()]; exists {
			continue
		}
		_ = os.RemoveAll(filepath.Join(s.root, "artifacts", entry.Name()))
	}
}

func (s *Service) persistLocked() {
	items := make([]Build, 0, len(s.order))
	for _, id := range s.order {
		if build, exists := s.builds[id]; exists {
			items = append(items, *build)
		}
	}
	payload, err := json.MarshalIndent(items, "", "  ")
	if err != nil {
		return
	}
	_ = os.MkdirAll(s.root, 0o750)
	_ = atomicWriteFile(filepath.Join(s.root, buildsFileName), append(payload, '\n'), 0o600)
}

func (s *Service) loadBuilds() error {
	contents, err := os.ReadFile(filepath.Join(s.root, buildsFileName))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var items []Build
	if err := json.Unmarshal(contents, &items); err != nil {
		return err
	}
	s.recordMu.Lock()
	defer s.recordMu.Unlock()
	sort.Slice(items, func(left, right int) bool {
		return items[left].StartedAt.After(items[right].StartedAt)
	})
	for index := range items {
		build := items[index]
		s.builds[build.ID] = &build
		s.order = append(s.order, build.ID)
	}
	s.trimLocked()
	return nil
}

func countKind(packs []Pack, kind PackKind) int {
	total := 0
	for _, pack := range packs {
		if pack.Kind == kind {
			total++
		}
	}
	return total
}

func randomID() string {
	buffer := make([]byte, 12)
	if _, err := rand.Read(buffer); err != nil {
		return fmt.Sprintf("build-%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(buffer)
}
