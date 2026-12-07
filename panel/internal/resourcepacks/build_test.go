package resourcepacks

import (
	"archive/zip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestNormalizeRepository(t *testing.T) {
	cases := map[string]string{
		"owner/repo":                              "owner/repo",
		"  owner/repo  ":                          "owner/repo",
		"https://github.com/owner/repo":           "owner/repo",
		"https://github.com/owner/repo.git":       "owner/repo",
		"git@github.com:owner/repo.git":           "owner/repo",
		"github.com/owner/repo/":                  "owner/repo",
		"https://github.com/owner/repo/tree/main": "owner/repo/tree/main",
	}
	for input, expected := range cases {
		if actual := normalizeRepository(input); actual != expected {
			t.Fatalf("normalizeRepository(%q) = %q, want %q", input, actual, expected)
		}
	}
	if validRepository("owner/repo/tree/main") {
		t.Fatal("owner/repo/tree/main should not be a valid repository slug")
	}
	if !validRepository("owner/repo") {
		t.Fatal("owner/repo should be valid")
	}
}

func TestManifestKind(t *testing.T) {
	if kind, _ := manifestKind(manifestWithModules("data")); kind != PackBehavior {
		t.Fatalf("data module kind = %q", kind)
	}
	if kind, _ := manifestKind(manifestWithModules("resources")); kind != PackResource {
		t.Fatalf("resources module kind = %q", kind)
	}
	if _, reason := manifestKind(manifestWithModules("data", "resources")); reason == "" {
		t.Fatal("mixed modules should be skipped with a reason")
	}
	if _, reason := manifestKind(manifestWithModules("script")); reason == "" {
		t.Fatal("unknown modules should be skipped with a reason")
	}
}

func TestBuildProducesReviewAndServerPackages(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root)

	packs, skipped, err := collectPacks(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(packs) != 3 {
		t.Fatalf("collected %d packs, want 3: %#v", len(packs), packs)
	}
	if len(skipped) != 0 {
		t.Fatalf("unexpected skipped packs: %#v", skipped)
	}

	behavior := findPack(t, packs, "BehaviorPackA")
	if behavior.Kind != PackBehavior {
		t.Fatalf("BehaviorPackA kind = %q", behavior.Kind)
	}
	resource := findPack(t, packs, "ResourcePackA")
	if resource.Kind != PackResource {
		t.Fatalf("ResourcePackA kind = %q", resource.Kind)
	}
	optional := findPack(t, packs, "OptionalPack")
	if !optional.Optional {
		t.Fatal("OptionalPack should be flagged optional when its module uuid is listed")
	}
	if resource.Optional {
		t.Fatal("ResourcePackA should not be optional")
	}

	staging := filepath.Join(root, ".build")
	artifactDir := filepath.Join(root, ".artifacts")
	review, err := buildReviewPackage(root, staging, artifactDir, packs)
	if err != nil {
		t.Fatal(err)
	}
	server, err := buildServerPackage(root, staging, artifactDir, packs)
	if err != nil {
		t.Fatal(err)
	}
	if review.Name != reviewArtifactName || server.Name != serverArtifactName {
		t.Fatalf("unexpected artifact names: %q, %q", review.Name, server.Name)
	}
	if review.Size == 0 || server.Size == 0 {
		t.Fatal("artifacts should not be empty")
	}
	if len(review.SHA256) != 64 || len(server.SHA256) != 64 {
		t.Fatal("artifacts should carry sha256 digests")
	}

	reviewEntries := zipEntryNames(t, review.Path)
	for _, expected := range []string{
		"behavior_packs/BehaviorPackA/manifest.json",
		"behavior_packs/BehaviorPackA/scripts/modMain.py",
		"resource_packs/ResourcePackA/manifest.json",
		"resource_packs/OptionalPack/manifest.json",
		"level.dat",
		"db/CURRENT",
	} {
		if !slices.Contains(reviewEntries, expected) {
			t.Fatalf("review.zip missing %q, got %v", expected, reviewEntries)
		}
	}
	for _, entry := range reviewEntries {
		if strings.HasSuffix(strings.ToLower(entry), ".zip") || strings.HasSuffix(strings.ToLower(entry), ".mcp") {
			t.Fatalf("review.zip should not contain intermediate archives: %q", entry)
		}
		if strings.HasPrefix(entry, "review/") {
			t.Fatalf("review.zip should not wrap entries in a review/ folder: %q", entry)
		}
	}

	serverEntries := zipEntryNames(t, server.Path)
	for _, expected := range []string{
		"BehaviorPacks/BehaviorPackA.zip",
		"ResourcePacks/ResourcePackA.mcpack",
		"ResourcePacks/OptionalPack.mcpack",
	} {
		if !slices.Contains(serverEntries, expected) {
			t.Fatalf("server.zip missing %q, got %v", expected, serverEntries)
		}
	}
	for _, entry := range serverEntries {
		if strings.HasPrefix(entry, "server/") {
			t.Fatalf("server.zip should not wrap entries in a server/ folder: %q", entry)
		}
	}

	behaviorEntries := zipEntryNames(t, extractFileFromZip(t, server.Path, "BehaviorPacks/BehaviorPackA.zip", root))
	if slices.Contains(behaviorEntries, "scripts/modMain.py") {
		t.Fatalf("script directory should have been replaced by .mcp: %v", behaviorEntries)
	}
	if !slices.Contains(behaviorEntries, "scripts.mcp") {
		t.Fatalf("expected the .mcp replacement, got %v", behaviorEntries)
	}
}

func manifestWithModules(types ...string) packManifest {
	var manifest packManifest
	for _, kind := range types {
		manifest.Modules = append(manifest.Modules, struct {
			Type string `json:"type"`
			UUID string `json:"uuid"`
		}{Type: kind})
	}
	return manifest
}

func findPack(t *testing.T, packs []Pack, name string) Pack {
	t.Helper()
	for _, pack := range packs {
		if pack.Name == name {
			return pack
		}
	}
	t.Fatalf("pack %q not found in %#v", name, packs)
	return Pack{}
}

func writeFixture(t *testing.T, root string) {
	t.Helper()
	write := func(relative, contents string) {
		t.Helper()
		path := filepath.Join(root, filepath.FromSlash(relative))
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(contents), 0o640); err != nil {
			t.Fatal(err)
		}
	}
	write("ModA/BehaviorPackA/manifest.json", `{"format_version":2,"header":{"name":"BehaviorPackA","uuid":"11111111-1111-1111-1111-111111111111","version":[0,0,1]},"modules":[{"type":"data","uuid":"aaaa1111-1111-1111-1111-111111111111","version":[0,0,1]}]}`)
	write("ModA/BehaviorPackA/scripts/modMain.py", "print('hello')\n")
	write("ModA/BehaviorPackA/leftover.zip", "should be stripped")
	write("ModA/ResourcePackA/manifest.json", `{"format_version":2,"header":{"name":"ResourcePackA","uuid":"22222222-2222-2222-2222-222222222222","version":[0,0,1]},"modules":[{"type":"resources","uuid":"bbbb2222-2222-2222-2222-222222222222","version":[0,0,1]}]}`)
	write("ModA/ResourcePackA/textures/icon.png", "png")
	write("OptResX/OptionalPack/manifest.json", `{"format_version":2,"header":{"name":"OptionalPack","uuid":"33333333-3333-3333-3333-333333333333","version":[1,0,0]},"modules":[{"type":"resources","uuid":"cccc3333-3333-3333-3333-333333333333","version":[1,0,0]}]}`)
	write("MaterialPacks/readme.md", "no manifest here, should be ignored")
	write("optional_resource_packs.json", `{"uuids":["cccc3333-3333-3333-3333-333333333333"]}`)
	write(".py2mcp/level.dat", "level")
	write(".py2mcp/db/CURRENT", "current")
	write(".py2mcp/mcp/scripts.mcp", "mcp-payload")
}

func zipEntryNames(t *testing.T, path string) []string {
	t.Helper()
	reader, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	names := make([]string, 0, len(reader.File))
	for _, entry := range reader.File {
		names = append(names, entry.Name)
	}
	return names
}

// extractFileFromZip 把外层 zip 里的某个条目落盘，便于再解开内层包检查内容。
func extractFileFromZip(t *testing.T, archivePath, entryName, destination string) string {
	t.Helper()
	reader, err := zip.OpenReader(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	for _, entry := range reader.File {
		if entry.Name != entryName {
			continue
		}
		source, err := entry.Open()
		if err != nil {
			t.Fatal(err)
		}
		defer source.Close()
		target := filepath.Join(destination, "extracted-"+strings.ReplaceAll(entryName, "/", "_"))
		output, err := os.Create(target)
		if err != nil {
			t.Fatal(err)
		}
		defer output.Close()
		if _, err := output.ReadFrom(source); err != nil {
			t.Fatal(err)
		}
		return target
	}
	t.Fatalf("entry %q not found in %s", entryName, archivePath)
	return ""
}
