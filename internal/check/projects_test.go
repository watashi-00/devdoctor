package check

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestResolveProjectRootsRequiresExplicitRoots(t *testing.T) {
	home := t.TempDir()
	// Look-alike project folders under home must not be picked up implicitly.
	for _, name := range []string{"Projects", "src", "code", "repos"} {
		if err := os.MkdirAll(filepath.Join(home, name, "app", ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if roots := resolveProjectRoots(Options{}, home); len(roots) != 0 {
		t.Fatalf("roots = %v, want none without --roots", roots)
	}

	root := filepath.Join(home, "work")
	sub := filepath.Join(root, "team")
	for _, dir := range []string{filepath.Join(root, "one", ".git"), filepath.Join(sub, "two", ".git")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	roots := resolveProjectRoots(Options{Roots: []string{root, sub, root, "~/does-not-exist"}}, home)
	if len(roots) != 1 || roots[0] != root {
		t.Fatalf("roots = %v, want just the explicitly given parent %q", roots, root)
	}
}

func TestRunProjectsSkipsWithoutRoots(t *testing.T) {
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, "Projects", "app", ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	res := runProjects(context.Background(), Options{MaxProjects: 10, Timeout: time.Second}, probeEnv{home: home}, nil)
	if res.Status != StatusSkip {
		t.Fatalf("status = %s, want skip", res.Status)
	}
	if !strings.Contains(res.Message, "--roots") {
		t.Fatalf("message = %q, want a hint to pass --roots", res.Message)
	}
	if len(res.Issues) != 0 {
		t.Fatalf("projects check should not inspect anything without roots: %+v", res.Issues)
	}
}

func TestCollectSecretFilesScansProjectsOnlyWithRoots(t *testing.T) {
	home := t.TempDir()
	projects := filepath.Join(home, "Projects")
	envFile := filepath.Join(projects, "app", ".env")
	if err := os.MkdirAll(filepath.Dir(envFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(envFile, []byte("TOKEN=abcd1234efgh5678ijkl9012mnop3456\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".bashrc"), []byte("export PATH=$PATH\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	files, roots, _ := collectSecretFiles(Options{MaxSecretFiles: 50}, probeEnv{home: home})
	if len(roots) != 0 {
		t.Fatalf("roots = %v, want none without --roots", roots)
	}
	for _, f := range files {
		if pathKey(f) == pathKey(envFile) {
			t.Fatalf("project env file %q was scanned without --roots (files: %v)", envFile, files)
		}
	}

	files, roots, _ = collectSecretFiles(Options{MaxSecretFiles: 50, Roots: []string{projects}}, probeEnv{home: home})
	if len(roots) != 1 || roots[0] != projects {
		t.Fatalf("roots = %v, want [%s]", roots, projects)
	}
	found := false
	for _, f := range files {
		if pathKey(f) == pathKey(envFile) {
			found = true
		}
	}
	if !found {
		t.Fatalf("project env file %q not scanned with --roots (files: %v)", envFile, files)
	}
}
