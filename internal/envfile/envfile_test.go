package envfile

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	t.Run("valid entries, comments, blank lines, quotes, and literal values", func(t *testing.T) {
		input := strings.Join([]string{
			"# Comment line",
			"   # Indented comment",
			"",
			"   ",
			"PLAIN=abc123",
			"DOUBLE=\"hello world\"",
			"SINGLE='hello world'",
			"NO_INTERP=\"$HOME ${USER} $(whoami) `id`\"",
			"NO_INTERP_SINGLE='$HOME $(whoami)'",
			"WITH_EQUALS=base64==token=1",
			"WITH_HASH=pass#word#123",
			"EMPTY=",
			"EMPTY_QUOTED=\"\"",
			"CRLF_KEY=crlf_val\r",
			"DUP=first",
			"DUP=second",
			"  SPACED_KEY =  trimmed_val  ",
			"UNMATCHED_QUOTE=\"kept",
		}, "\n")

		entries, err := Parse(strings.NewReader(input))
		if err != nil {
			t.Fatalf("Parse() unexpected error: %v", err)
		}

		want := []struct {
			key string
			val string
		}{
			{"PLAIN", "abc123"},
			{"DOUBLE", "hello world"},
			{"SINGLE", "hello world"},
			{"NO_INTERP", "$HOME ${USER} $(whoami) `id`"},
			{"NO_INTERP_SINGLE", "$HOME $(whoami)"},
			{"WITH_EQUALS", "base64==token=1"},
			{"WITH_HASH", "pass#word#123"},
			{"EMPTY", ""},
			{"EMPTY_QUOTED", ""},
			{"CRLF_KEY", "crlf_val"},
			{"DUP", "first"},
			{"DUP", "second"},
			{"SPACED_KEY", "trimmed_val"},
			{"UNMATCHED_QUOTE", "\"kept"},
		}

		if len(entries) != len(want) {
			t.Fatalf("got %d entries, want %d", len(entries), len(want))
		}
		for i, w := range want {
			if entries[i].Key != w.key || entries[i].Value != w.val {
				t.Errorf("entry[%d] = (%q, %q), want (%q, %q)", i, entries[i].Key, entries[i].Value, w.key, w.val)
			}
		}
	})

	t.Run("malformed lines return errors without leaking secret values", func(t *testing.T) {
		secret := "SUPER_SECRET_TOKEN_VALUE_999"
		cases := []struct {
			name  string
			input string
		}{
			{name: "missing equals", input: secret + "\n"},
			{name: "empty key", input: "=" + secret + "\n"},
			{name: "invalid key", input: "123BAD=" + secret + "\n"},
			{name: "hyphen in key", input: "BAD-KEY=" + secret + "\n"},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				_, err := Parse(strings.NewReader(tc.input))
				if err == nil {
					t.Fatal("expected parse error, got nil")
				}
				if strings.Contains(err.Error(), secret) {
					t.Errorf("error leaked secret value: %v", err)
				}
			})
		}
	})

	t.Run("String and GoString never expose values", func(t *testing.T) {
		secret := "TOP_SECRET_VALUE_42"
		e := Entry{Key: "API_KEY", Value: secret, Line: 1}
		v := ResolvedVar{Name: "API_KEY", Value: secret, Source: SourceProject}

		for _, rendered := range []string{
			fmt.Sprintf("%s", e),
			fmt.Sprintf("%#v", e),
			fmt.Sprintf("%s", v),
			fmt.Sprintf("%#v", v),
		} {
			if strings.Contains(rendered, secret) {
				t.Errorf("formatted output leaked secret: %q", rendered)
			}
		}
		if got := v.String(); got != "API_KEY (project file)" {
			t.Errorf("ResolvedVar.String() = %q, want %q", got, "API_KEY (project file)")
		}
	})
}

func TestParseFlag(t *testing.T) {
	e, err := ParseFlag("OPENROUTER_API_KEY=sk-or=123")
	if err != nil {
		t.Fatalf("ParseFlag() error: %v", err)
	}
	if e.Key != "OPENROUTER_API_KEY" || e.Value != "sk-or=123" {
		t.Errorf("got (%q, %q), want (OPENROUTER_API_KEY, sk-or=123)", e.Key, e.Value)
	}

	secret := "FLAG_SECRET_VALUE_777"
	for _, raw := range []string{"NO_EQUALS", "=" + secret, "1BAD=" + secret} {
		_, err := ParseFlag(raw)
		if err == nil {
			t.Errorf("ParseFlag(%q): expected error", raw)
			continue
		}
		if strings.Contains(err.Error(), secret) {
			t.Errorf("ParseFlag(%q) error leaked secret: %v", raw, err)
		}
	}
}

func TestResolvePrecedenceAndScoping(t *testing.T) {
	tmpHome := t.TempDir()
	globalEnvPath := filepath.Join(tmpHome, ".glovebox", "env")
	if err := os.MkdirAll(filepath.Dir(globalEnvPath), 0755); err != nil {
		t.Fatal(err)
	}
	globalContent := strings.Join([]string{
		"SHARED_ALL=from-global",
		"GLOBAL_AND_PROJ=from-global",
		"GLOBAL_AND_HOST=from-global",
		"GLOBAL_ONLY=global-secret",
	}, "\n") + "\n"
	if err := os.WriteFile(globalEnvPath, []byte(globalContent), 0600); err != nil {
		t.Fatal(err)
	}

	projectA := filepath.Join(t.TempDir(), "proj-a")
	projAEnvPath := ProjectPath(projectA)
	if err := os.MkdirAll(filepath.Dir(projAEnvPath), 0755); err != nil {
		t.Fatal(err)
	}
	projAContent := strings.Join([]string{
		"SHARED_ALL=from-project",
		"GLOBAL_AND_PROJ=from-project",
		"PROJECT_ONLY=project-secret",
	}, "\n") + "\n"
	if err := os.WriteFile(projAEnvPath, []byte(projAContent), 0600); err != nil {
		t.Fatal(err)
	}

	projectB := filepath.Join(t.TempDir(), "proj-b")
	if err := os.MkdirAll(projectB, 0755); err != nil {
		t.Fatal(err)
	}

	hostEnv := map[string]string{
		"SHARED_ALL":      "from-host",
		"GLOBAL_AND_HOST": "from-host",
		"HOST_ONLY":       "host-secret",
		"UNSET_ON_HOST":   "",
	}
	lookup := func(k string) (string, bool) {
		v, ok := hostEnv[k]
		return v, ok
	}

	resA, err := Resolve(ResolveOptions{
		ProjectDir:       projectA,
		GlobalEnvPath:    globalEnvPath,
		PassthroughNames: []string{"SHARED_ALL", "GLOBAL_AND_HOST", "HOST_ONLY", "UNSET_ON_HOST"},
		CLIOverrides:     []Entry{{Key: "SHARED_ALL", Value: "from-cli"}, {Key: "CLI_ONLY", Value: "cli-secret"}},
		LookupEnv:        lookup,
		CheckWarnings:    true,
	})
	if err != nil {
		t.Fatalf("Resolve(projA) error: %v", err)
	}

	wantValues := map[string]string{
		"CLI_ONLY":        "cli-secret",
		"GLOBAL_AND_HOST": "from-global",
		"GLOBAL_AND_PROJ": "from-project",
		"GLOBAL_ONLY":     "global-secret",
		"HOST_ONLY":       "host-secret",
		"PROJECT_ONLY":    "project-secret",
		"SHARED_ALL":      "from-cli",
	}
	wantSources := map[string]Source{
		"CLI_ONLY":        SourceCLI,
		"GLOBAL_AND_HOST": SourceGlobal,
		"GLOBAL_AND_PROJ": SourceProject,
		"GLOBAL_ONLY":     SourceGlobal,
		"HOST_ONLY":       SourceHost,
		"PROJECT_ONLY":    SourceProject,
		"SHARED_ALL":      SourceCLI,
	}

	if !reflect.DeepEqual(resA.Values, wantValues) {
		t.Errorf("resA.Values = %v, want %v", resA.Values, wantValues)
	}
	if !reflect.DeepEqual(resA.Sources, wantSources) {
		t.Errorf("resA.Sources = %v, want %v", resA.Sources, wantSources)
	}
	if len(resA.Warnings) != 0 {
		t.Errorf("expected no warnings for 0600 files outside git repo, got %v", resA.Warnings)
	}

	// Verify banner entries contain names and sources, never values
	banner := strings.Join(resA.BannerEntries(), ", ")
	for _, secret := range wantValues {
		if strings.Contains(banner, secret) {
			t.Errorf("BannerEntries leaked secret %q: %q", secret, banner)
		}
	}
	if !strings.Contains(banner, "GLOBAL_AND_PROJ (project file)") ||
		!strings.Contains(banner, "GLOBAL_ONLY (global file)") ||
		!strings.Contains(banner, "HOST_ONLY (host)") ||
		!strings.Contains(banner, "SHARED_ALL (-e flag)") {
		t.Errorf("unexpected BannerEntries: %q", banner)
	}

	// Verify project scoping: projectB gets global file, NOT projectA's keys
	resB, err := Resolve(ResolveOptions{
		ProjectDir:    projectB,
		GlobalEnvPath: globalEnvPath,
		LookupEnv:     func(string) (string, bool) { return "", false },
	})
	if err != nil {
		t.Fatalf("Resolve(projB) error: %v", err)
	}
	if _, ok := resB.Values["PROJECT_ONLY"]; ok {
		t.Error("projectA secret leaked into projectB")
	}
	if resB.Values["GLOBAL_ONLY"] != "global-secret" {
		t.Errorf("projectB missing global secret, got %v", resB.Values)
	}
	if resB.Values["GLOBAL_AND_PROJ"] != "from-global" {
		t.Errorf("projectB GLOBAL_AND_PROJ = %q, want from-global", resB.Values["GLOBAL_AND_PROJ"])
	}
}

func TestCheckPermissions(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "env")
	if err := os.WriteFile(path, []byte("KEY=secret\n"), 0600); err != nil {
		t.Fatal(err)
	}

	if w := CheckPermissions(path, "~/.glovebox/env"); w != "" {
		t.Errorf("0600 should not warn, got %q", w)
	}

	if err := os.Chmod(path, 0400); err != nil {
		t.Fatal(err)
	}
	if w := CheckPermissions(path, "~/.glovebox/env"); w != "" {
		t.Errorf("0400 should not warn, got %q", w)
	}

	for _, mode := range []os.FileMode{0644, 0640, 0604} {
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
		w := CheckPermissions(path, "~/.glovebox/env")
		if w == "" || !strings.Contains(w, "chmod 600") {
			t.Errorf("mode %04o: expected warning suggesting chmod 600, got %q", mode, w)
		}
		if strings.Contains(w, "secret") {
			t.Errorf("permission warning leaked secret: %q", w)
		}
	}
}

func initGitRepo(t *testing.T, dir string) {
	t.Helper()
	cmd := exec.Command("git", "init", "-q", dir)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init failed: %v (%s)", err, string(out))
	}
}

func TestCheckGitSafetyAndEnsureGitignore(t *testing.T) {
	t.Run("outside git repo produces no warning and EnsureGitignore is a no-op", func(t *testing.T) {
		dir := t.TempDir()
		envPath := ProjectPath(dir)
		if err := os.MkdirAll(filepath.Dir(envPath), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(envPath, []byte("API_KEY=secret123\n"), 0600); err != nil {
			t.Fatal(err)
		}

		if w := CheckGitSafety(dir, envPath, ".glovebox/env"); w != "" {
			t.Errorf("expected no git warning outside git repo, got %q", w)
		}
		added, err := EnsureGitignore(dir)
		if err != nil || added {
			t.Errorf("EnsureGitignore outside git repo = (%v, %v), want (false, nil)", added, err)
		}
		if _, err := os.Stat(filepath.Join(dir, ".gitignore")); !os.IsNotExist(err) {
			t.Error("must not create .gitignore outside a git repository")
		}
	})

	t.Run("unignored project env file warns, EnsureGitignore fixes it, tracked file still warns", func(t *testing.T) {
		dir := t.TempDir()
		initGitRepo(t, dir)

		envPath := ProjectPath(dir)
		if err := os.MkdirAll(filepath.Dir(envPath), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(envPath, []byte("API_KEY=secret_git_val\n"), 0600); err != nil {
			t.Fatal(err)
		}

		// Not ignored -> warns
		w := CheckGitSafety(dir, envPath, ".glovebox/env")
		if !strings.Contains(w, "not ignored by git") {
			t.Fatalf("expected not-ignored warning, got %q", w)
		}
		if strings.Contains(w, "secret_git_val") {
			t.Errorf("warning leaked secret: %q", w)
		}

		// EnsureGitignore adds .glovebox/env and clears warning
		added, err := EnsureGitignore(dir)
		if err != nil || !added {
			t.Fatalf("EnsureGitignore() = (%v, %v), want (true, nil)", added, err)
		}
		if w := CheckGitSafety(dir, envPath, ".glovebox/env"); w != "" {
			t.Errorf("expected no warning after EnsureGitignore, got %q", w)
		}

		// Calling EnsureGitignore a second time is idempotent
		added2, err := EnsureGitignore(dir)
		if err != nil || added2 {
			t.Errorf("second EnsureGitignore() = (%v, %v), want (false, nil)", added2, err)
		}

		// Force-adding to git index -> warns that file is tracked by git even though in .gitignore
		addCmd := exec.Command("git", "-C", dir, "add", "-f", ".glovebox/env")
		if out, err := addCmd.CombinedOutput(); err != nil {
			t.Fatalf("git add -f failed: %v (%s)", err, string(out))
		}
		wTracked := CheckGitSafety(dir, envPath, ".glovebox/env")
		if !strings.Contains(wTracked, "tracked by git") {
			t.Errorf("expected tracked-by-git warning, got %q", wTracked)
		}
		if strings.Contains(wTracked, "secret_git_val") {
			t.Errorf("tracked warning leaked secret: %q", wTracked)
		}
	})
}
