package check

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestScanContentDetectionAndMasking(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, ".env")

	openai := "sk-proj-AbCdEfGhIjKlMnOpQrStUvWx"
	github := "ghp_A1b2C3d4E5f6G7h8I9j0K1l2M3n4O5p6Q7r8"
	aws := "AKIAABCDEFGHIJKLMNOP"
	generic := "Zx9Qw8Er7Ty6Ui5Op4As3Df2Gh1Jk0Lm"
	content := strings.Join([]string{
		"OPENAI_API_KEY=" + openai,
		"GITHUB_TOKEN=" + github,
		"aws_access_key_id=" + aws,
		"MY_SERVICE_TOKEN=" + generic,
		"API_KEY=your_api_key_placeholder_value_1234567890",
		"SERVICE_TOKEN=" + generic + " # devdoctor:ignore",
		"-----BEGIN OPENSSH PRIVATE KEY-----",
		"b3BlbnNzaC1rZXktdjEAAAAABG5vbmUAAAAEbm9uZQAAAAAAAAABAAAAMwAAAAtzc2gtZW",
		"-----END OPENSSH PRIVATE KEY-----",
	}, "\n") + "\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	issues := scanContent(home, path, []byte(content), 0o600, false)
	if len(issues) != 5 {
		t.Fatalf("got %d issues, want 5: %+v", len(issues), issues)
	}
	wantRules := []string{"openai-key", "github-token", "aws-access-key", "generic-secret", "private-key"}
	for i, want := range wantRules {
		if issues[i].Rule != want {
			t.Errorf("issue %d rule = %q, want %q (msg=%q)", i, issues[i].Rule, want, issues[i].Message)
		}
		if issues[i].Check != CheckSecrets {
			t.Errorf("issue %d check = %q", i, issues[i].Check)
		}
		if issues[i].Line <= 0 {
			t.Errorf("issue %d has no line number", i)
		}
		if issues[i].Hint == "" {
			t.Errorf("issue %d has no hint", i)
		}
	}

	// Secrets must never be echoed in full.
	for _, raw := range []string{openai, github, aws, generic} {
		for _, issue := range issues {
			if strings.Contains(issue.Message, raw) || strings.Contains(issue.Hint, raw) {
				t.Errorf("raw secret %q leaked in issue: %+v", raw, issue)
			}
		}
	}
	foundMask := false
	for _, issue := range issues {
		if strings.Contains(issue.Message, "••••") {
			foundMask = true
		}
	}
	if !foundMask {
		t.Error("expected masked previews in messages")
	}
	// The ignored line and placeholder must not be reported.
	for _, issue := range issues {
		if issue.Line == 5 {
			t.Errorf("placeholder line was reported: %+v", issue)
		}
		if issue.Line == 6 {
			t.Errorf("devdoctor:ignore line was reported: %+v", issue)
		}
	}
}

func TestScanContentDuplicateOnSameLineReportedOnce(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, ".npmrc")
	// Deliberately fails the shape of the placeholder checks: repeated chars
	// would be filtered, so use a realistic high-confidence token.
	token := "ghp_A1b2C3d4E5f6G7h8I9j0K1l2M3n4O5p6Q7r8"
	line := "token=" + token + " fallback=" + token + "\n"
	issues := scanContent(home, path, []byte(line), 0o600, false)
	count := 0
	for _, issue := range issues {
		if issue.Rule == "github-token" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("same token reported %d times, want 1: %+v", count, issues)
	}
}

func TestScanContentPOSIXPermissionWarning(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, ".netrc")
	// Placeholder-looking values are filtered; use a real-shaped generic value.
	content := "MY_SERVICE_TOKEN=Zx9Qw8Er7Ty6Ui5Op4As3Df2Gh1Jk0Lm\n"
	issues := scanContent(home, path, []byte(content), 0o644, true)
	foundPerm := false
	for _, issue := range issues {
		if strings.Contains(issue.Message, "readable by other users") {
			foundPerm = true
			if issue.Fix != "chmod 600 ~/.netrc" {
				t.Errorf("permission fix = %q", issue.Fix)
			}
		}
	}
	if !foundPerm {
		t.Fatalf("expected a permission warning, got %+v", issues)
	}
	// Windows (non-POSIX) must not emit permission findings.
	for _, issue := range scanContent(home, path, []byte(content), 0o644, false) {
		if strings.Contains(issue.Message, "readable by other users") {
			t.Fatalf("permission warning emitted for non-POSIX: %+v", issue)
		}
	}
}

func TestMaskSecret(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"abcdefghijklmnop", "abcd••••op"},
		{"short", "sh••••rt"},
		{"abc", "•••"},
	}
	for _, c := range cases {
		got := maskSecret(c.in)
		if got != c.want {
			t.Errorf("maskSecret(%q) = %q, want %q", c.in, got, c.want)
		}
		if strings.Contains(got, c.in) && len(c.in) > 4 {
			t.Errorf("maskSecret(%q) revealed the full value", c.in)
		}
	}
}

func TestPlaceholderFiltering(t *testing.T) {
	placeholders := []string{
		"your_api_key_here_1234567890",
		"REPLACE_WITH_REAL_TOKEN_123",
		"changeme1234567890abcdef",
		"aaaaaaaaaaaaaaaaaaaaaaaa",
		"000000000000000000000000",
	}
	for _, p := range placeholders {
		if !isPlaceholderSecret(p) {
			t.Errorf("isPlaceholderSecret(%q) = false, want true", p)
		}
	}
	real := []string{
		"Zx9Qw8Er7Ty6Ui5Op4As3Df2Gh1Jk0Lm",
		"A1b2C3d4E5f6G7h8I9j0K1l2M3n4O5p6Q7r8",
	}
	for _, r := range real {
		if isPlaceholderSecret(r) {
			t.Errorf("isPlaceholderSecret(%q) = true, want false", r)
		}
	}
}

func TestLooksRandomSecret(t *testing.T) {
	cases := []struct {
		value string
		want  bool
	}{
		{"Zx9Qw8Er7Ty6Ui5Op4As3Df2Gh1Jk0Lm", true},
		{"/usr/local/share/some/very/long/path", false},
		{"C:\\Users\\someone\\Documents\\project", false},
		{"https://example.com/some/long/path/without/secret", false},
		{"https://user:password123@example.com/path", true},
		{"https://example.com/path/that/ends/with/slash/", false},
		{"onlylowercaseletterswithoutdigits", false},
	}
	for _, c := range cases {
		if got := looksRandomSecret(c.value); got != c.want {
			t.Errorf("looksRandomSecret(%q) = %v, want %v", c.value, got, c.want)
		}
	}
}

func TestCollectSecretFilesHonorsLimit(t *testing.T) {
	home := t.TempDir()
	for i := 0; i < 8; i++ {
		name := filepath.Join(home, ".env."+string(rune('a'+i)))
		if err := os.WriteFile(name, []byte("A=1\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	files, _, capped := collectSecretFiles(Options{MaxSecretFiles: 3, Roots: []string{home}}, probeEnv{home: home})
	if len(files) != 3 {
		t.Fatalf("got %d files, want 3", len(files))
	}
	if !capped {
		t.Fatal("expected capped=true when the limit is reached")
	}
}
