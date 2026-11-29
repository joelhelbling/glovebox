package cmd

import (
	"testing"

	"github.com/joelhelbling/glovebox/internal/profile"
)

func TestGetProfileOSFallback(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)

	globalPath, err := profile.GlobalPath()
	if err != nil {
		t.Fatalf("GlobalPath() error: %v", err)
	}
	globalProfile := profile.NewProfile()
	globalProfile.Mods = []string{"os/fedora", "shells/zsh-fedora"}
	if err := globalProfile.SaveTo(globalPath); err != nil {
		t.Fatalf("SaveTo(global) error: %v", err)
	}

	projectDir := t.TempDir()
	projectProfile := profile.NewProfile()
	projectProfile.Mods = []string{"tools/homebrew-fedora"}
	if err := projectProfile.SaveTo(profile.ProjectPath(projectDir)); err != nil {
		t.Fatalf("SaveTo(project) error: %v", err)
	}

	loadedProject, err := profile.LoadProject(projectDir)
	if err != nil {
		t.Fatalf("LoadProject() error: %v", err)
	}

	if got := getProfileOS(loadedProject); got != "fedora" {
		t.Errorf("getProfileOS(project without OS) = %q, want %q", got, "fedora")
	}

	if got := getEffectiveOS(projectDir); got != "fedora" {
		t.Errorf("getEffectiveOS(projectDir) = %q, want %q", got, "fedora")
	}

	// Project profile with explicit OS takes precedence over global
	explicitProject := &profile.Profile{
		Mods:     []string{"os/alpine"},
		IsGlobal: false,
	}
	if got := getProfileOS(explicitProject); got != "alpine" {
		t.Errorf("getProfileOS(project with alpine) = %q, want %q", got, "alpine")
	}

	// Global profile without OS mod returns empty string
	emptyGlobal := &profile.Profile{
		Mods:     []string{"tools/homebrew-ubuntu"},
		IsGlobal: true,
	}
	if got := getProfileOS(emptyGlobal); got != "" {
		t.Errorf("getProfileOS(global without OS) = %q, want empty", got)
	}

	// Nil profile returns empty string
	if got := getProfileOS(nil); got != "" {
		t.Errorf("getProfileOS(nil) = %q, want empty", got)
	}
}

func TestGetEffectiveShell(t *testing.T) {
	t.Run("defaults to bash when no profiles exist", func(t *testing.T) {
		t.Setenv("HOME", t.TempDir())
		projectDir := t.TempDir()

		if got := getEffectiveShell(projectDir); got != "bash" {
			t.Errorf("getEffectiveShell() = %q, want %q", got, "bash")
		}
	})

	t.Run("uses global shell when project has no shell mod", func(t *testing.T) {
		t.Setenv("HOME", t.TempDir())
		globalPath, err := profile.GlobalPath()
		if err != nil {
			t.Fatalf("GlobalPath() error: %v", err)
		}

		gp := profile.NewProfile()
		gp.Mods = []string{"os/ubuntu", "shells/zsh-ubuntu"}
		if err := gp.SaveTo(globalPath); err != nil {
			t.Fatalf("SaveTo(global) error: %v", err)
		}

		projectDir := t.TempDir()
		pp := profile.NewProfile()
		pp.Mods = []string{"tools/homebrew-ubuntu"}
		if err := pp.SaveTo(profile.ProjectPath(projectDir)); err != nil {
			t.Fatalf("SaveTo(project) error: %v", err)
		}

		if got := getEffectiveShell(projectDir); got != "/usr/bin/zsh" {
			t.Errorf("getEffectiveShell() = %q, want %q", got, "/usr/bin/zsh")
		}
	})

	t.Run("project shell overrides global shell", func(t *testing.T) {
		t.Setenv("HOME", t.TempDir())
		globalPath, err := profile.GlobalPath()
		if err != nil {
			t.Fatalf("GlobalPath() error: %v", err)
		}

		gp := profile.NewProfile()
		gp.Mods = []string{"os/ubuntu", "shells/zsh-ubuntu"}
		if err := gp.SaveTo(globalPath); err != nil {
			t.Fatalf("SaveTo(global) error: %v", err)
		}

		projectDir := t.TempDir()
		pp := profile.NewProfile()
		pp.Mods = []string{"shells/fish-ubuntu"}
		if err := pp.SaveTo(profile.ProjectPath(projectDir)); err != nil {
			t.Fatalf("SaveTo(project) error: %v", err)
		}

		if got := getEffectiveShell(projectDir); got != "/usr/bin/fish" {
			t.Errorf("getEffectiveShell() = %q, want %q", got, "/usr/bin/fish")
		}
	})
}
