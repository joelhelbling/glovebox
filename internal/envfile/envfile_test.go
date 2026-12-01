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
	t.Run("valid entries, comments, blank lines, quotes, BOM, export, and literal values", func(t *testing.T) {
		longToken := strings.Repeat("a", 100*1024)
		input := "\uFEFF" + strings.Join([]string{
			"# Comment line",
			"   # Indented comment",
			"",
			"   ",
			"PLAIN=abc123",
			"export EXPORTED=exp_val",
			"export\tTAB_EXPORT=\"tab val\"",
			"DOUBLE=\"hello world\"",
			"SINGLE='hello world'",
			"NO_INTERP=\"$HOME ${USER} $(whoami) `id`\"",
			"NO_INTERP_SINGLE='$HOME $(whoami)'",
			"WITH_EQUALS=base64==token=1",
			"WITH_HASH=pass#word#123",
			"TRAILING_HASH=value # not stripped",
			"EMPTY_QUOTED=\"\"",
			"EMPTY_SINGLE=''",
			"QUOTED_EQ=\"=\"",
			"LEADING_EQ==value",
			"CRLF_KEY=crlf_val\r",
			"DUP=first",
			"DUP=second",
			"  SPACED_KEY =  trimmed_val  ",
			"LONG_TOKEN=" + longToken,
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
			{"EXPORTED", "exp_val"},
			{"TAB_EXPORT", "tab val"},
			{"DOUBLE", "hello world"},
			{"SINGLE", "hello world"},
			{"NO_INTERP", "$HOME ${USER} $(whoami) `id`"},
			{"NO_INTERP_SINGLE", "$HOME $(whoami)"},
			{"WITH_EQUALS", "base64==token=1"},
			{"WITH_HASH", "pass#word#123"},
			{"TRAILING_HASH", "value # not stripped"},
			{"EMPTY_QUOTED", ""},
			{"EMPTY_SINGLE", ""},
			{"QUOTED_EQ", "="},
			{"LEADING_EQ", "=value"},
			{"CRLF_KEY", "crlf_val"},
			{"DUP", "first"},
			{"DUP", "second"},
			{"SPACED_KEY", "trimmed_val"},
			{"LONG_TOKEN", longToken},
		}

		if len(entries) != len(want) {
			t.Fatalf("got %d entries, want %d", len(entries), len(want))
		}
		for i, w := range want {
			if entries[i].Key != w.key || entries[i].Value != w.val {
				t.Errorf("entry[%d] = (%q, len=%d), want (%q, len=%d)", i, entries[i].Key, len(entries[i].Value), w.key, len(w.val))
			}
		}
	})

	t.Run("malformed lines, bare base64 tokens, and multi-line values fail without echoing any part of line", func(t *testing.T) {
		cases := []struct {
			name    string
			input   string
			secrets []string
		}{
			{
				name:    "missing equals",
				input:   "SUPER_SECRET_TOKEN_VALUE_999\n",
				secrets: []string{"SUPER_SECRET_TOKEN_VALUE_999"},
			},
			{
				name:    "empty key",
				input:   "=SUPER_SECRET_TOKEN_VALUE_999\n",
				secrets: []string{"SUPER_SECRET_TOKEN_VALUE_999"},
			},
			{
				name:    "invalid key with slash and equals",
				input:   "sk-abc/def=SUPER_SECRET_999\n",
				secrets: []string{"sk-abc/def", "SUPER_SECRET_999"},
			},
			{
				name:    "bearer token with space and equals",
				input:   "Bearer secret_tok_abc=123\n",
				secrets: []string{"Bearer", "secret_tok_abc", "123"},
			},
			{
				name:    "bare base64 token ending in single equals",
				input:   "c2VjcmV0dG9rZW52YWx1ZTE=\n",
				secrets: []string{"c2VjcmV0dG9rZW52YWx1ZTE"},
			},
			{
				name:    "bare base64 token ending in double equals",
				input:   "c2VjcmV0dG9rZW52YWx1ZQ==\n",
				secrets: []string{"c2VjcmV0dG9rZW52YWx1ZQ"},
			},
			{
				name:    "unquoted empty value rejected",
				input:   "KEY=\n",
				secrets: []string{},
			},
			{
				name:    "2-line PEM-like quoted value",
				input:   "PEM_KEY=\"-----BEGIN PRIVATE KEY-----\nMIIEvQIBADANBgkqhkiG==\n-----END PRIVATE KEY-----\"\n",
				secrets: []string{"BEGIN PRIVATE KEY", "MIIEvQIBADANBgkqhkiG"},
			},
			{
				name:    "unterminated opening quote",
				input:   "API_KEY=\"unterminated_secret_val\n",
				secrets: []string{"unterminated_secret_val"},
			},
			{
				name:    "quoted value with trailing comment rejected with clear error",
				input:   "API_KEY=\"secret_val\" # trailing comment\n",
				secrets: []string{"secret_val", "trailing comment"},
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				_, err := Parse(strings.NewReader(tc.input))
				if err == nil {
					t.Fatal("expected parse error, got nil")
				}
				for _, s := range tc.secrets {
					if strings.Contains(err.Error(), s) {
						t.Errorf("error leaked %q: %v", s, err)
					}
				}
				if strings.Contains(tc.name, "trailing comment") && !strings.Contains(err.Error(), "unexpected text after closing quote") {
					t.Errorf("expected 'unexpected text after closing quote', got: %v", err)
				}
			})
		}
	})

	t.Run("reserved glovebox variable name is rejected", func(t *testing.T) {
		if _, err := Parse(strings.NewReader("MISE_TRUSTED_CONFIG_PATHS=/foo\n")); err == nil {
			t.Fatal("expected error for reserved MISE_TRUSTED_CONFIG_PATHS")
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
	for _, raw := range []string{"sk-pasted-secret-" + secret, "=" + secret, "1BAD=" + secret, "BAD-KEY=" + secret} {
		_, err := ParseFlag(raw)
		if err == nil {
			t.Errorf("ParseFlag(%q): expected error", raw)
			continue
		}
		if strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), "sk-pasted-secret") || strings.Contains(err.Error(), "1BAD") {
			t.Errorf("ParseFlag(%q) error leaked input: %v", raw, err)
		}
	}
	if _, err := ParseFlag("MISE_TRUSTED_CONFIG_PATHS=/foo"); err == nil {
		t.Error("ParseFlag should reject reserved MISE_TRUSTED_CONFIG_PATHS")
	}
	if _, err := ParseFlag("KEY=line1\n" + secret); err == nil {
		t.Error("ParseFlag should reject newline in value")
	} else if strings.Contains(err.Error(), secret) {
		t.Errorf("ParseFlag newline error leaked secret: %v", err)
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

	// Verify explicit quoted empty KEY="" in env file overrides non-empty host passthrough with ""
	emptyEnvPath := filepath.Join(t.TempDir(), "empty-override.env")
	if err := os.WriteFile(emptyEnvPath, []byte("HOST_ONLY=\"\"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	resEmpty, err := Resolve(ResolveOptions{
		GlobalEnvPath:    emptyEnvPath,
		PassthroughNames: []string{"HOST_ONLY", "MISE_TRUSTED_CONFIG_PATHS"},
		LookupEnv: func(k string) (string, bool) {
			if k == "HOST_ONLY" {
				return "host-secret", true
			}
			if k == "MISE_TRUSTED_CONFIG_PATHS" {
				return "/custom", true
			}
			return "", false
		},
	})
	if err != nil {
		t.Fatalf("Resolve(empty override) error: %v", err)
	}
	if val, ok := resEmpty.Values["HOST_ONLY"]; !ok || val != "" {
		t.Errorf("expected KEY= in env file to override host passthrough with empty string, got (%q, %v)", val, ok)
	}
	if resEmpty.Sources["HOST_ONLY"] != SourceGlobal {
		t.Errorf("expected SourceGlobal for empty override, got %q", resEmpty.Sources["HOST_ONLY"])
	}
	if _, ok := resEmpty.Values["MISE_TRUSTED_CONFIG_PATHS"]; ok {
		t.Error("reserved MISE_TRUSTED_CONFIG_PATHS must be ignored from passthrough_env")
	}

	// Verify invalid passthrough_env names are skipped and warned without echoing
	resInvalidPT, err := Resolve(ResolveOptions{
		GlobalEnvPath:    filepath.Join(tmpHome, ".glovebox", "does-not-exist"),
		PassthroughNames: []string{"VALID_KEY", "BAD NAME", "#COMMENT", "123BAD"},
		CheckWarnings:    true,
		LookupEnv: func(k string) (string, bool) {
			return "val-" + k, true
		},
	})
	if err != nil {
		t.Fatalf("Resolve(invalid passthrough) error: %v", err)
	}
	if len(resInvalidPT.Values) != 1 || resInvalidPT.Values["VALID_KEY"] != "val-VALID_KEY" {
		t.Errorf("expected only VALID_KEY, got: %v", resInvalidPT.Values)
	}
	if len(resInvalidPT.Warnings) != 3 {
		t.Errorf("expected 3 warnings for invalid passthrough_env names, got %d: %v", len(resInvalidPT.Warnings), resInvalidPT.Warnings)
	}
	for _, w := range resInvalidPT.Warnings {
		if strings.Contains(w, "BAD NAME") || strings.Contains(w, "#COMMENT") || strings.Contains(w, "123BAD") {
			t.Errorf("warning should not echo invalid entry: %q", w)
		}
	}

	// Verify DisplayPath is used in ParseFile errors
	badEnvPath := filepath.Join(tmpHome, ".glovebox", "bad.env")
	if err := os.WriteFile(badEnvPath, []byte("not-valid-line\n"), 0600); err != nil {
		t.Fatal(err)
	}
	_, parseErr := Resolve(ResolveOptions{
		GlobalEnvPath: badEnvPath,
		DisplayPath: func(p string) string {
			return strings.Replace(p, tmpHome, "~", 1)
		},
	})
	if parseErr == nil || !strings.HasPrefix(parseErr.Error(), "~/.glovebox/bad.env: line 1:") {
		t.Errorf("expected collapsed path in parse error, got: %v", parseErr)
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
