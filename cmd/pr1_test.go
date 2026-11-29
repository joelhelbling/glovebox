package cmd

import (
	"path/filepath"
	"reflect"
	"testing"

	"github.com/joelhelbling/glovebox/internal/profile"
	"github.com/joelhelbling/glovebox/internal/ui"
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
	projectProfile.Mods = []string{"tools/homebrew"}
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
		Mods:     []string{"tools/homebrew"},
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
		pp.Mods = []string{"tools/homebrew"}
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

func TestSimplifyModName(t *testing.T) {
	tests := []struct {
		modID      string
		selectedOS string
		want       string
	}{
		{"shells/zsh-ubuntu", "ubuntu", "zsh"},
		{"editors/vim-fedora", "fedora", "vim"},
		{"shells/fish-alpine", "alpine", "fish"},
		{"tools/homebrew", "ubuntu", "homebrew"},
		{"shells/zsh-ubuntu", "fedora", "zsh-ubuntu"},
		{"shells/zsh-ubuntu", "", "zsh-ubuntu"},
		{"zsh-ubuntu", "ubuntu", "zsh"},
	}

	for _, tt := range tests {
		got := simplifyModName(tt.modID, tt.selectedOS)
		if got != tt.want {
			t.Errorf("simplifyModName(%q, %q) = %q, want %q", tt.modID, tt.selectedOS, got, tt.want)
		}
	}
}

func TestFilterNoiseWithWorkspacePath(t *testing.T) {
	changes := []string{
		"A /my-app",
		"C /my-app/main.go",
		"A /workspace",
		"A /workspace/file.txt",
		"C /home",
		"C /home/dev",
		"A /home/dev/.bash_history",
		"A /home/dev/.vimrc",
		"A /my-app-other/notes.txt",
	}

	got := filterNoise(changes, "/my-app")
	want := []string{
		"A /home/dev/.vimrc",
		"A /my-app-other/notes.txt",
	}

	if !reflect.DeepEqual(got, want) {
		t.Errorf("filterNoise() = %v, want %v", got, want)
	}
}

func TestInitHiddenGlobalFlag(t *testing.T) {
	f := initCmd.Flags().Lookup("global")
	if f == nil {
		t.Fatal("expected --global flag on initCmd")
	}
	if !f.Hidden {
		t.Error("expected --global flag on initCmd to be hidden")
	}
}

func TestStatusSectionsWithNilRuntime(t *testing.T) {
	origRT := rt
	rt = nil
	t.Cleanup(func() { rt = origRT })

	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)

	globalPath, err := profile.GlobalPath()
	if err != nil {
		t.Fatalf("GlobalPath() error: %v", err)
	}
	gp := profile.NewProfile()
	gp.Mods = []string{"os/ubuntu"}
	if err := gp.SaveTo(globalPath); err != nil {
		t.Fatalf("SaveTo(global) error: %v", err)
	}
	gp.IsGlobal = true

	projectDir := filepath.Join(t.TempDir(), "my-app")
	pp := profile.NewProfile()
	pp.Mods = []string{"tools/homebrew"}
	if err := pp.SaveTo(profile.ProjectPath(projectDir)); err != nil {
		t.Fatalf("SaveTo(project) error: %v", err)
	}

	baseSec := buildBaseSection(gp)
	if len(baseSec.Items) == 0 || baseSec.Items[0].Status != ui.StatusWarning || baseSec.Items[0].Note != "Container runtime unavailable" {
		t.Errorf("unexpected base image status item when rt==nil: %+v", baseSec.Items[0])
	}

	projSec := buildProjectSection(pp, gp)
	if len(projSec.Items) == 0 || projSec.Items[0].Status != ui.StatusWarning || projSec.Items[0].Note != "Container runtime unavailable" {
		t.Errorf("unexpected project image status item when rt==nil: %+v", projSec.Items[0])
	}

	contSec := buildContainerSection(projectDir)
	foundStatus := false
	for _, item := range contSec.Items {
		if item.Label == "Status" {
			foundStatus = true
			if item.Status != ui.StatusWarning || item.Value != "Unknown (container runtime unavailable)" {
				t.Errorf("unexpected container status item when rt==nil: %+v", item)
			}
		}
	}
	if !foundStatus {
		t.Error("expected Status item in container section")
	}
}
