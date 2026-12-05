package cmd

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"go/build"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/ahmedelgabri/ccpeek/internal/agent"
	"github.com/ahmedelgabri/ccpeek/internal/canon"
	"github.com/ahmedelgabri/ccpeek/internal/db"
	"github.com/ahmedelgabri/ccpeek/internal/ingest"
	"github.com/ahmedelgabri/ccpeek/internal/pricing"
)

// Repository-wide rules that used to live only in docs. Each test is the
// rule now.

const repoRoot = "../.."

// TestIndexingNeverWritesToAgentData: ccpeek reads agent directories and
// never changes them: no file created, removed, rewritten or touched,
// including SQLite side files (-wal, -shm, -journal) an adapter opening a
// database read-write would leave behind.
func TestIndexingNeverWritesToAgentData(t *testing.T) {
	ctx := context.Background()
	agents := filepath.Join(t.TempDir(), "agents")
	if err := os.CopyFS(agents, os.DirFS(filepath.Join(repoRoot, "testdata", "agents"))); err != nil {
		t.Fatal(err)
	}
	before := snapshotTree(t, agents)
	store, err := db.Open(ctx, filepath.Join(t.TempDir(), "archive.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	table, err := pricing.Embedded()
	if err != nil {
		t.Fatal(err)
	}
	roots := map[canon.AgentSlug][]string{}
	for _, a := range launchAdapters() {
		roots[a.Slug()] = []string{filepath.Join(agents, string(a.Slug()))}
	}
	_, err = ingest.New(store, table, launchAdapters()...).Run(ctx, ingest.Options{
		ConfigRoots: roots, Getenv: func(string) string { return "" }, Home: "/nonexistent-home",
	})
	if err != nil {
		t.Fatal(err)
	}
	var agentsIndexed int
	if err := store.DB().QueryRow(`SELECT COUNT(DISTINCT agent_id) FROM sessions`).Scan(&agentsIndexed); err != nil {
		t.Fatal(err)
	}
	if agentsIndexed != len(launchAdapters()) {
		t.Fatalf("%d of %d agents indexed sessions from the fixtures; the check would not cover every adapter", agentsIndexed, len(launchAdapters()))
	}
	after := snapshotTree(t, agents)
	for path, sum := range before {
		if after[path] != sum {
			t.Errorf("%s changed: %s -> %s", path, sum, after[path])
		}
	}
	for path := range after {
		if _, ok := before[path]; !ok {
			t.Errorf("%s was created", path)
		}
	}
}

// snapshotTree maps every path under root to its content hash and
// modification time.
func snapshotTree(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		if d.IsDir() {
			out[rel+"/"] = "dir"
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		out[rel] = hex.EncodeToString(sum[:8]) + " " + info.ModTime().String()
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// TestAdaptersOnlyTranslate: an adapter turns an agent's files into canon
// types and nothing else; storage, indexing and queries live elsewhere.
// Importing them from an adapter would let agent-specific code write the
// archive directly.
func TestAdaptersOnlyTranslate(t *testing.T) {
	const module = "github.com/ahmedelgabri/ccpeek/"
	forbidden := []string{"internal/db", "internal/ingest", "internal/query", "internal/ops", "internal/api", "internal/cmd", "internal/secrets", "internal/tui"}
	dirs, err := filepath.Glob(filepath.Join(repoRoot, "internal", "adapters", "*"))
	if err != nil || len(dirs) == 0 {
		t.Fatalf("no adapters found: %v", err)
	}
	for _, dir := range dirs {
		seen := map[string]bool{}
		var walk func(pkgDir, from string)
		walk = func(pkgDir, from string) {
			pkg, err := build.ImportDir(pkgDir, 0)
			if err != nil {
				return // not a package (testdata, docs)
			}
			for _, imp := range pkg.Imports {
				rel, ok := strings.CutPrefix(imp, module)
				if !ok || seen[rel] {
					continue
				}
				seen[rel] = true
				for _, f := range forbidden {
					if rel == f || strings.HasPrefix(rel, f+"/") {
						t.Errorf("%s imports %s (via %s)", filepath.Base(dir), rel, from)
					}
				}
				walk(filepath.Join(repoRoot, rel), rel)
			}
		}
		walk(dir, filepath.Base(dir))
	}
}

// TestE2EServersPinEveryAgentRoot: the e2e servers must read only the
// fixture corpus. An adapter added without pinning its root in both
// server configs would index the developer's real history into the test
// archive.
func TestE2EServersPinEveryAgentRoot(t *testing.T) {
	for _, file := range []string{"playwright-go.config.ts", "tests/e2e-go/live.spec.ts"} {
		data, err := os.ReadFile(filepath.Join(repoRoot, file))
		if err != nil {
			t.Fatal(err)
		}
		text := string(data)
		for _, a := range launchAdapters() {
			if pinsRoot(text, a) {
				continue
			}
			t.Errorf("%s does not pin the %s root (one of %v, or --claude-dir for Claude)", file, a.Slug(), a.RootSpec().EnvVars)
		}
	}
}

func pinsRoot(text string, a agent.Adapter) bool {
	if a.Slug() == "claude-code" && strings.Contains(text, "--claude-dir") {
		return true
	}
	for _, env := range a.RootSpec().EnvVars {
		if strings.Contains(text, env+":") {
			return true
		}
	}
	return false
}

// TestReadmeGoVersionMatchesGoMod: the build-from-source instructions
// must ask for the Go version the module needs.
func TestReadmeGoVersionMatchesGoMod(t *testing.T) {
	mod, err := os.ReadFile(filepath.Join(repoRoot, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?m)^go (\d+\.\d+)`).FindSubmatch(mod)
	if m == nil {
		t.Fatal("go.mod has no go directive")
	}
	readme, err := os.ReadFile(filepath.Join(repoRoot, "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	mentions := regexp.MustCompile(`Go (\d+\.\d+)\+`).FindAllSubmatch(readme, -1)
	if len(mentions) == 0 {
		t.Fatal("README states no Go version")
	}
	for _, got := range mentions {
		if string(got[1]) != string(m[1]) {
			t.Errorf("README asks for Go %s+, go.mod needs %s", got[1], m[1])
		}
	}
}

func TestTestsCannotReachTheNetwork(t *testing.T) {
	if _, err := http.Get("https://example.com/"); err == nil || !strings.Contains(err.Error(), "must not reach the network") {
		t.Fatalf("a request to the internet was not refused: %v", err)
	}
}
