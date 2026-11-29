package cmd

import (
	"io"
	"os"
	"strings"
	"testing"

	"github.com/joelhelbling/glovebox/internal/profile"
	"github.com/spf13/cobra"
)

func TestResolveModIDForRemovalBareNames(t *testing.T) {
	p := &profile.Profile{
		Mods:     []string{"os/ubuntu", "editors/vim-ubuntu", "ai/claude-code"},
		IsGlobal: true,
	}

	t.Run("removes bare OS-specific mod", func(t *testing.T) {
		got, err := resolveModIDForRemoval("vim", p)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got != "editors/vim-ubuntu" {
			t.Errorf("got %q, want %q", got, "editors/vim-ubuntu")
		}
	})

	t.Run("removes bare OS-agnostic mod", func(t *testing.T) {
		got, err := resolveModIDForRemoval("claude-code", p)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got != "ai/claude-code" {
			t.Errorf("got %q, want %q", got, "ai/claude-code")
		}
	})

	t.Run("returns ambiguity error when bare name matches multiple installed mods", func(t *testing.T) {
		ambigProfile := &profile.Profile{
			Mods:     []string{"os/ubuntu", "editors/vim-ubuntu", "custom/vim"},
			IsGlobal: true,
		}
		_, err := resolveModIDForRemoval("vim", ambigProfile)
		if err == nil {
			t.Fatal("expected ambiguity error")
		}
		if !strings.Contains(err.Error(), "ambiguous") {
			t.Errorf("expected ambiguity error, got: %v", err)
		}
	})
}

func TestRunRemoveMultiArgAndBaseFlag(t *testing.T) {
	origRemoveBase := removeBase
	t.Cleanup(func() { removeBase = origRemoveBase })

	origWd, err := os.Getwd()
	if err != nil {
		t.Fatalf("Getwd() error: %v", err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWd) })

	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)
	projectDir := t.TempDir()
	if err := os.Chdir(projectDir); err != nil {
		t.Fatalf("Chdir() error: %v", err)
	}

	gp := profile.NewProfile()
	gp.Mods = []string{"os/ubuntu", "shells/zsh-ubuntu", "editors/vim-ubuntu"}
	globalPath, _ := profile.GlobalPath()
	if err := gp.SaveTo(globalPath); err != nil {
		t.Fatalf("SaveTo(global) error: %v", err)
	}

	pp := profile.NewProfile()
	pp.Mods = []string{"editors/vim-ubuntu", "ai/claude-code"}
	if err := pp.SaveTo(profile.ProjectPath(projectDir)); err != nil {
		t.Fatalf("SaveTo(project) error: %v", err)
	}

	// Remove multiple mods from project profile using bare names
	removeBase = false
	if err := runRemove(removeCmd, []string{"vim", "claude-code"}); err != nil {
		t.Fatalf("runRemove(vim, claude-code) error = %v", err)
	}
	reloadedProject, _ := profile.LoadProject(projectDir)
	if len(reloadedProject.Mods) != 0 {
		t.Errorf("expected project mods to be empty, got %v", reloadedProject.Mods)
	}

	// Remove from base profile with --base
	removeBase = true
	if err := runRemove(removeCmd, []string{"zsh"}); err != nil {
		t.Fatalf("runRemove(--base zsh) error = %v", err)
	}
	reloadedGlobal, _ := profile.LoadGlobal()
	if reloadedGlobal.HasMod("shells/zsh-ubuntu") {
		t.Errorf("expected shells/zsh-ubuntu removed from global profile, got %v", reloadedGlobal.Mods)
	}
	if !reloadedGlobal.HasMod("editors/vim-ubuntu") {
		t.Errorf("expected editors/vim-ubuntu to remain in global profile, got %v", reloadedGlobal.Mods)
	}
}

func TestCompleteProfileMods(t *testing.T) {
	origRemoveBase := removeBase
	t.Cleanup(func() { removeBase = origRemoveBase })

	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)

	gp := profile.NewProfile()
	gp.Mods = []string{"os/ubuntu", "shells/zsh-ubuntu", "ai/claude-code"}
	globalPath, _ := profile.GlobalPath()
	if err := gp.SaveTo(globalPath); err != nil {
		t.Fatalf("SaveTo(global) error: %v", err)
	}

	removeBase = true
	cands, dir := completeProfileMods(removeCmd, []string{"shells/zsh-ubuntu"}, "")
	if dir != cobra.ShellCompDirectiveNoFileComp {
		t.Errorf("expected ShellCompDirectiveNoFileComp, got %v", dir)
	}
	if len(cands) != 2 || cands[0] != "os/ubuntu" || cands[1] != "ai/claude-code" {
		t.Errorf("unexpected completion candidates: %v", cands)
	}
}

func TestRunRemoveBaseProfileHint(t *testing.T) {
	origRemoveBase := removeBase
	t.Cleanup(func() { removeBase = origRemoveBase })

	origWd, err := os.Getwd()
	if err != nil {
		t.Fatalf("Getwd() error: %v", err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWd) })

	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)
	projectDir := t.TempDir()
	if err := os.Chdir(projectDir); err != nil {
		t.Fatalf("Chdir() error: %v", err)
	}

	gp := profile.NewProfile()
	gp.Mods = []string{"os/ubuntu", "shells/zsh-ubuntu"}
	globalPath, _ := profile.GlobalPath()
	if err := gp.SaveTo(globalPath); err != nil {
		t.Fatalf("SaveTo(global) error: %v", err)
	}

	pp := profile.NewProfile()
	pp.Mods = []string{"ai/claude-code"}
	if err := pp.SaveTo(profile.ProjectPath(projectDir)); err != nil {
		t.Fatalf("SaveTo(project) error: %v", err)
	}

	// Capture stdout while running remove for a mod that lives in the base profile
	origStdout := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe() error: %v", err)
	}
	os.Stdout = w
	t.Cleanup(func() { os.Stdout = origStdout })

	removeBase = false
	runErr := runRemove(removeCmd, []string{"zsh"})
	_ = w.Close()
	os.Stdout = origStdout

	if runErr != nil {
		t.Fatalf("runRemove(zsh) error = %v", runErr)
	}

	outBytes, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("io.ReadAll() error: %v", err)
	}
	output := string(outBytes)
	want := "Mod 'zsh' is not in your project profile (it is in your base profile; use 'glovebox remove --base zsh' to remove it there)."
	if !strings.Contains(output, want) {
		t.Errorf("expected output to contain %q, got:\n%s", want, output)
	}
}
