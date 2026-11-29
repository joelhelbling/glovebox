package cmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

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

func TestAlpineOSVariantPreference(t *testing.T) {
	origAddBase := addBase
	t.Cleanup(func() { addBase = origAddBase })

	origWd, err := os.Getwd()
	if err != nil {
		t.Fatalf("Getwd() error: %v", err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWd) })

	t.Run("alpine prefers ai/claude-code-alpine for bare, prefixed, and mod cat", func(t *testing.T) {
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

		// Bare add
		addBase = true
		if err := runAdd(addCmd, []string{"claude-code"}); err != nil {
			t.Fatalf("runAdd(claude-code) error = %v", err)
		}
		reloaded, _ := profile.LoadGlobal()
		if !reloaded.HasMod("ai/claude-code-alpine") {
			t.Errorf("expected ai/claude-code-alpine in profile, got %v", reloaded.Mods)
		}

		// Prefixed resolveModID
		id, _, err := resolveModID("ai/claude-code", "alpine")
		if err != nil {
			t.Fatalf("resolveModID(ai/claude-code, alpine) error = %v", err)
		}
		if id != "ai/claude-code-alpine" {
			t.Errorf("resolveModID(ai/claude-code, alpine) = %q, want %q", id, "ai/claude-code-alpine")
		}

		// mod cat resolution
		catID, err := resolveModCatID("claude-code")
		if err != nil {
			t.Fatalf("resolveModCatID(claude-code) error = %v", err)
		}
		if catID != "ai/claude-code-alpine" {
			t.Errorf("resolveModCatID(claude-code) = %q, want %q", catID, "ai/claude-code-alpine")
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

		catID, err := resolveModCatID("claude-code")
		if err != nil {
			t.Fatalf("resolveModCatID(claude-code) error = %v", err)
		}
		if catID != "ai/claude-code" {
			t.Errorf("resolveModCatID(claude-code) = %q, want %q", catID, "ai/claude-code")
		}

		explicitID, err := resolveModCatID("ai/claude-code-alpine")
		if err != nil {
			t.Fatalf("resolveModCatID(ai/claude-code-alpine) error = %v", err)
		}
		if explicitID != "ai/claude-code-alpine" {
			t.Errorf("resolveModCatID(ai/claude-code-alpine) = %q, want %q", explicitID, "ai/claude-code-alpine")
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
