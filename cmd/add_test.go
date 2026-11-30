package cmd

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fatih/color"
	"github.com/joelhelbling/glovebox/internal/profile"
	"github.com/spf13/cobra"
)

func TestResolveModIDBareNames(t *testing.T) {
	t.Run("resolves bare OS-specific mod", func(t *testing.T) {
		id, m, err := resolveModID("vim", "ubuntu")
		if err != nil {
			t.Fatalf("resolveModID(vim, ubuntu) error = %v", err)
		}
		if id != "editors/vim-ubuntu" {
			t.Errorf("got id %q, want %q", id, "editors/vim-ubuntu")
		}
		if m == nil || m.Name != "vim-ubuntu" {
			t.Errorf("unexpected mod: %+v", m)
		}
	})

	t.Run("resolves bare OS-agnostic mod", func(t *testing.T) {
		id, m, err := resolveModID("claude-code", "ubuntu")
		if err != nil {
			t.Fatalf("resolveModID(claude-code, ubuntu) error = %v", err)
		}
		if id != "ai/claude-code" {
			t.Errorf("got id %q, want %q", id, "ai/claude-code")
		}
		if m == nil || m.Name != "claude-code" {
			t.Errorf("unexpected mod: %+v", m)
		}
	})

	t.Run("reports unavailable OS variant cleanly for bare name", func(t *testing.T) {
		_, _, err := resolveModID("homebrew", "alpine")
		if err == nil {
			t.Fatal("expected error for homebrew on alpine")
		}
		if !strings.Contains(err.Error(), "not available for 'alpine'") {
			t.Errorf("expected unavailable-for-alpine error, got: %v", err)
		}
	})

	t.Run("reports ambiguity when bare name matches multiple categories", func(t *testing.T) {
		tmpDir := t.TempDir()
		origWd, err := os.Getwd()
		if err != nil {
			t.Fatalf("Getwd() error: %v", err)
		}
		if err := os.Chdir(tmpDir); err != nil {
			t.Fatalf("Chdir() error: %v", err)
		}
		t.Cleanup(func() { _ = os.Chdir(origWd) })

		// Create a custom/vim mod in project-local mods to collide with editors/vim-ubuntu
		customModPath := filepath.Join(tmpDir, ".glovebox", "mods", "custom", "vim.yaml")
		if err := os.MkdirAll(filepath.Dir(customModPath), 0755); err != nil {
			t.Fatalf("MkdirAll() error: %v", err)
		}
		if err := os.WriteFile(customModPath, []byte("name: vim\ncategory: custom\ndescription: custom vim\n"), 0644); err != nil {
			t.Fatalf("WriteFile() error: %v", err)
		}

		_, _, err = resolveModID("vim", "ubuntu")
		if err == nil {
			t.Fatal("expected ambiguity error for vim")
		}
		if !strings.Contains(err.Error(), "ambiguous") || !strings.Contains(err.Error(), "custom/vim") || !strings.Contains(err.Error(), "editors/vim") {
			t.Errorf("expected ambiguity error mentioning both candidates, got: %v", err)
		}
	})
}

func TestRunAddMultiArgAndBaseFlag(t *testing.T) {
	origAddBase := addBase
	t.Cleanup(func() { addBase = origAddBase })

	origWd, err := os.Getwd()
	if err != nil {
		t.Fatalf("Getwd() error: %v", err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWd) })

	t.Run("multi-arg adds all mods and fails atomically on invalid arg", func(t *testing.T) {
		tmpHome := t.TempDir()
		t.Setenv("HOME", tmpHome)
		projectDir := t.TempDir()
		if err := os.Chdir(projectDir); err != nil {
			t.Fatalf("Chdir() error: %v", err)
		}

		gp := profile.NewProfile()
		gp.Mods = []string{"os/ubuntu"}
		globalPath, _ := profile.GlobalPath()
		if err := gp.SaveTo(globalPath); err != nil {
			t.Fatalf("SaveTo(global) error: %v", err)
		}

		pp := profile.NewProfile()
		pp.Mods = []string{}
		if err := pp.SaveTo(profile.ProjectPath(projectDir)); err != nil {
			t.Fatalf("SaveTo(project) error: %v", err)
		}

		addBase = false
		// Second arg is invalid: first arg must NOT be saved
		if err := runAdd(addCmd, []string{"vim", "nonexistent-mod-xyz"}); err == nil {
			t.Fatal("expected error when one arg is invalid")
		}
		reloaded, _ := profile.LoadProject(projectDir)
		if len(reloaded.Mods) != 0 {
			t.Errorf("expected project profile to remain unchanged on failure, got %v", reloaded.Mods)
		}

		// Valid multi-arg with bare names
		if err := runAdd(addCmd, []string{"vim", "claude-code"}); err != nil {
			t.Fatalf("runAdd(vim, claude-code) error = %v", err)
		}
		reloaded, _ = profile.LoadProject(projectDir)
		if !reloaded.HasMod("editors/vim-ubuntu") || !reloaded.HasMod("ai/claude-code") {
			t.Errorf("expected both mods in project profile, got %v", reloaded.Mods)
		}
	})

	t.Run("--base adds to global profile even when project profile exists", func(t *testing.T) {
		tmpHome := t.TempDir()
		t.Setenv("HOME", tmpHome)
		projectDir := t.TempDir()
		if err := os.Chdir(projectDir); err != nil {
			t.Fatalf("Chdir() error: %v", err)
		}

		gp := profile.NewProfile()
		gp.Mods = []string{"os/ubuntu"}
		globalPath, _ := profile.GlobalPath()
		if err := gp.SaveTo(globalPath); err != nil {
			t.Fatalf("SaveTo(global) error: %v", err)
		}

		pp := profile.NewProfile()
		pp.Mods = []string{}
		if err := pp.SaveTo(profile.ProjectPath(projectDir)); err != nil {
			t.Fatalf("SaveTo(project) error: %v", err)
		}

		addBase = true
		if err := runAdd(addCmd, []string{"zsh"}); err != nil {
			t.Fatalf("runAdd(--base zsh) error = %v", err)
		}

		reloadedGlobal, _ := profile.LoadGlobal()
		if !reloadedGlobal.HasMod("shells/zsh-ubuntu") {
			t.Errorf("expected shells/zsh-ubuntu in global profile, got %v", reloadedGlobal.Mods)
		}
		reloadedProject, _ := profile.LoadProject(projectDir)
		if len(reloadedProject.Mods) != 0 {
			t.Errorf("expected project profile unchanged, got %v", reloadedProject.Mods)
		}
	})
}

func TestCompleteAvailableMods(t *testing.T) {
	cands, dir := completeAvailableMods(addCmd, []string{"editors/vim"}, "")
	if dir != cobra.ShellCompDirectiveNoFileComp {
		t.Errorf("expected ShellCompDirectiveNoFileComp, got %v", dir)
	}
	foundClaude := false
	for _, c := range cands {
		if c == "editors/vim" || c == "editors/vim-ubuntu" {
			t.Errorf("expected %q to be excluded or consolidated", c)
		}
		if c == "ai/claude-code" {
			foundClaude = true
		}
	}
	if !foundClaude {
		t.Error("expected ai/claude-code in completion candidates")
	}

	// Bare prefix completion should include unambiguous bare names
	bareCands, _ := completeAvailableMods(addCmd, nil, "vi")
	foundBareVim := false
	for _, c := range bareCands {
		if c == "vim" {
			foundBareVim = true
		}
	}
	if !foundBareVim {
		t.Errorf("expected bare 'vim' in candidates when completing 'vi', got %v", bareCands)
	}
}

func captureStdout(t *testing.T, fn func() error) (string, error) {
	t.Helper()
	origStdout := os.Stdout
	origColorOutput := color.Output
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe() error: %v", err)
	}
	os.Stdout = w
	color.Output = w
	defer func() {
		os.Stdout = origStdout
		color.Output = origColorOutput
	}()

	fnErr := fn()
	_ = w.Close()
	os.Stdout = origStdout
	color.Output = origColorOutput

	outBytes, readErr := io.ReadAll(r)
	if readErr != nil {
		t.Fatalf("io.ReadAll() error: %v", readErr)
	}
	return string(outBytes), fnErr
}

func TestAlpineOSVariantPreference(t *testing.T) {
	origAddBase := addBase
	t.Cleanup(func() { addBase = origAddBase })

	origWd, err := os.Getwd()
	if err != nil {
		t.Fatalf("Getwd() error: %v", err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWd) })

	t.Run("alpine prefers ai/claude-code-alpine for bare add/cat and keeps explicit ai/claude-code for mod cat", func(t *testing.T) {
		tmpHome := t.TempDir()
		t.Setenv("HOME", tmpHome)
		workDir := t.TempDir()
		if err := os.Chdir(workDir); err != nil {
			t.Fatalf("Chdir() error: %v", err)
		}

		gp := profile.NewProfile()
		gp.Mods = []string{"os/alpine"}
		globalPath, _ := profile.GlobalPath()
		if err := gp.SaveTo(globalPath); err != nil {
			t.Fatalf("SaveTo(global) error: %v", err)
		}

		// Bare add resolves to alpine variant
		addBase = true
		if err := runAdd(addCmd, []string{"claude-code"}); err != nil {
			t.Fatalf("runAdd(claude-code) error = %v", err)
		}
		reloaded, _ := profile.LoadGlobal()
		if !reloaded.HasMod("ai/claude-code-alpine") {
			t.Errorf("expected ai/claude-code-alpine in profile, got %v", reloaded.Mods)
		}

		// Prefixed resolveModID prefers alpine variant
		id, _, err := resolveModID("ai/claude-code", "alpine")
		if err != nil {
			t.Fatalf("resolveModID(ai/claude-code, alpine) error = %v", err)
		}
		if id != "ai/claude-code-alpine" {
			t.Errorf("resolveModID(ai/claude-code, alpine) = %q, want %q", id, "ai/claude-code-alpine")
		}

		// Bare mod cat resolves to alpine variant
		bareCatOut, err := captureStdout(t, func() error {
			return runModCat(modCatCmd, []string{"claude-code"})
		})
		if err != nil {
			t.Fatalf("runModCat(claude-code) error = %v", err)
		}
		if !strings.Contains(bareCatOut, "name: claude-code-alpine") {
			t.Errorf("expected bare mod cat to output claude-code-alpine, got:\n%s", bareCatOut)
		}

		// Explicit full ID mod cat returns the exact generic ai/claude-code.yaml
		explicitCatOut, err := captureStdout(t, func() error {
			return runModCat(modCatCmd, []string{"ai/claude-code"})
		})
		if err != nil {
			t.Fatalf("runModCat(ai/claude-code) error = %v", err)
		}
		if !strings.Contains(explicitCatOut, "name: claude-code\n") {
			t.Errorf("expected explicit mod cat ai/claude-code to output generic claude-code, got:\n%s", explicitCatOut)
		}

		// Prefixed mod ID without generic file (editors/vim) resolves to alpine variant
		vimCatOut, err := captureStdout(t, func() error {
			return runModCat(modCatCmd, []string{"editors/vim"})
		})
		if err != nil {
			t.Fatalf("runModCat(editors/vim) error = %v", err)
		}
		if !strings.Contains(vimCatOut, "name: vim-alpine") {
			t.Errorf("expected mod cat editors/vim to output vim-alpine, got:\n%s", vimCatOut)
		}
	})

	t.Run("ubuntu resolves to ai/claude-code and still allows explicit alpine mod cat", func(t *testing.T) {
		tmpHome := t.TempDir()
		t.Setenv("HOME", tmpHome)
		workDir := t.TempDir()
		if err := os.Chdir(workDir); err != nil {
			t.Fatalf("Chdir() error: %v", err)
		}

		gp := profile.NewProfile()
		gp.Mods = []string{"os/ubuntu"}
		globalPath, _ := profile.GlobalPath()
		if err := gp.SaveTo(globalPath); err != nil {
			t.Fatalf("SaveTo(global) error: %v", err)
		}

		addBase = true
		if err := runAdd(addCmd, []string{"claude-code"}); err != nil {
			t.Fatalf("runAdd(claude-code) error = %v", err)
		}
		reloaded, _ := profile.LoadGlobal()
		if !reloaded.HasMod("ai/claude-code") {
			t.Errorf("expected ai/claude-code in profile, got %v", reloaded.Mods)
		}

		catOut, err := captureStdout(t, func() error {
			return runModCat(modCatCmd, []string{"claude-code"})
		})
		if err != nil {
			t.Fatalf("runModCat(claude-code) error = %v", err)
		}
		if !strings.Contains(catOut, "name: claude-code\n") {
			t.Errorf("expected bare mod cat on ubuntu to output generic claude-code, got:\n%s", catOut)
		}

		explicitOut, err := captureStdout(t, func() error {
			return runModCat(modCatCmd, []string{"ai/claude-code-alpine"})
		})
		if err != nil {
			t.Fatalf("runModCat(ai/claude-code-alpine) error = %v", err)
		}
		if !strings.Contains(explicitOut, "name: claude-code-alpine") {
			t.Errorf("expected explicit mod cat ai/claude-code-alpine to output alpine variant, got:\n%s", explicitOut)
		}
	})

	t.Run("warns when adding OS variant alongside existing generic mod", func(t *testing.T) {
		tmpHome := t.TempDir()
		t.Setenv("HOME", tmpHome)
		workDir := t.TempDir()
		if err := os.Chdir(workDir); err != nil {
			t.Fatalf("Chdir() error: %v", err)
		}

		gp := profile.NewProfile()
		gp.Mods = []string{"os/alpine", "ai/claude-code"}
		globalPath, _ := profile.GlobalPath()
		if err := gp.SaveTo(globalPath); err != nil {
			t.Fatalf("SaveTo(global) error: %v", err)
		}

		addBase = true
		out, err := captureStdout(t, func() error {
			return runAdd(addCmd, []string{"claude-code"})
		})
		if err != nil {
			t.Fatalf("runAdd(claude-code) error = %v", err)
		}
		wantWarn := "Profile already contains generic 'ai/claude-code' alongside 'ai/claude-code-alpine' (consider 'glovebox remove ai/claude-code')."
		if !strings.Contains(out, wantWarn) {
			t.Errorf("expected warning %q, got:\n%s", wantWarn, out)
		}
	})
}

func TestCompleteAddModsExcludesInstalled(t *testing.T) {
	origAddBase := addBase
	t.Cleanup(func() { addBase = origAddBase })

	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)

	gp := profile.NewProfile()
	gp.Mods = []string{"os/ubuntu", "editors/vim-ubuntu", "ai/claude-code"}
	globalPath, _ := profile.GlobalPath()
	if err := gp.SaveTo(globalPath); err != nil {
		t.Fatalf("SaveTo(global) error: %v", err)
	}

	addBase = true
	cands, dir := completeAddMods(addCmd, nil, "")
	if dir != cobra.ShellCompDirectiveNoFileComp {
		t.Errorf("expected ShellCompDirectiveNoFileComp, got %v", dir)
	}
	for _, c := range cands {
		if c == "editors/vim" || c == "ai/claude-code" || c == "os/ubuntu" {
			t.Errorf("expected installed mod %q to be excluded from completeAddMods", c)
		}
	}

	// Bare completion should also exclude installed mods
	bareCands, _ := completeAddMods(addCmd, nil, "vi")
	for _, c := range bareCands {
		if c == "vim" {
			t.Errorf("expected installed bare mod 'vim' to be excluded from completeAddMods")
		}
	}

	// completeAvailableMods (used by mod cat) must still include installed mods
	allCands, _ := completeAvailableMods(modCatCmd, nil, "")
	foundVim := false
	for _, c := range allCands {
		if c == "editors/vim" {
			foundVim = true
		}
	}
	if !foundVim {
		t.Error("expected completeAvailableMods to still include installed mod 'editors/vim'")
	}
}

func TestAddSuggestedEnvHintMentionsEnvFilesAndSkipsConfigured(t *testing.T) {
	origAddBase := addBase
	t.Cleanup(func() { addBase = origAddBase })

	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)

	gp := profile.NewProfile()
	gp.Mods = []string{"os/ubuntu"}
	globalPath, _ := profile.GlobalPath()
	if err := gp.SaveTo(globalPath); err != nil {
		t.Fatal(err)
	}

	// Put OPENAI_API_KEY in ~/.glovebox/env; leave ANTHROPIC_API_KEY unconfigured
	secretVal := "SECRET_OPENAI_VALUE_NOT_PRINTED"
	globalEnvPath := filepath.Join(tmpHome, ".glovebox", "env")
	if err := os.WriteFile(globalEnvPath, []byte("OPENAI_API_KEY="+secretVal+"\n"), 0600); err != nil {
		t.Fatal(err)
	}

	addBase = true
	out, err := captureStdout(t, func() error {
		return runAdd(addCmd, []string{"ai/claude-code", "ai/opencode"})
	})
	if err != nil {
		t.Fatalf("runAdd() error: %v", err)
	}

	if strings.Contains(out, secretVal) {
		t.Errorf("add output leaked secret value:\n%s", out)
	}
	if !strings.Contains(out, "~/.glovebox/env") {
		t.Errorf("expected suggested_env hint to mention ~/.glovebox/env, got:\n%s", out)
	}
	if !strings.Contains(out, "ANTHROPIC_API_KEY") {
		t.Errorf("expected hint for unconfigured ANTHROPIC_API_KEY, got:\n%s", out)
	}
	if strings.Contains(out, "OPENAI_API_KEY") {
		t.Errorf("did not expect hint for OPENAI_API_KEY already in ~/.glovebox/env, got:\n%s", out)
	}
}
