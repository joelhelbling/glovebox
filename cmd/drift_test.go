package cmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joelhelbling/glovebox/internal/digest"
	"github.com/joelhelbling/glovebox/internal/generator"
	"github.com/joelhelbling/glovebox/internal/profile"
	"github.com/joelhelbling/glovebox/internal/runtime"
)

func TestCollectProfileDriftWarnings(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)

	globalPath, err := profile.GlobalPath()
	if err != nil {
		t.Fatalf("GlobalPath() error: %v", err)
	}
	gp := profile.NewProfile()
	gp.Mods = []string{"os/ubuntu"}
	baseDF, err := generator.GenerateBase(gp.Mods)
	if err != nil {
		t.Fatalf("GenerateBase() error: %v", err)
	}
	gp.UpdateBuildInfo(digest.Calculate(baseDF))
	if err := gp.SaveTo(globalPath); err != nil {
		t.Fatalf("SaveTo(global) error: %v", err)
	}
	gp.IsGlobal = true
	if err := os.WriteFile(gp.DockerfilePath(), []byte(baseDF), 0644); err != nil {
		t.Fatalf("WriteFile(base Dockerfile) error: %v", err)
	}

	projectDir := filepath.Join(t.TempDir(), "my-app")
	pp := profile.NewProfile()
	pp.Mods = []string{"editors/vim-ubuntu"}
	projDF, err := generator.GenerateProject(pp.Mods, gp.Mods)
	if err != nil {
		t.Fatalf("GenerateProject() error: %v", err)
	}
	pp.UpdateBuildInfo(digest.Calculate(projDF))
	pp.SetBaseDigest("docker", "sha256:base-v1")
	if err := pp.SaveTo(profile.ProjectPath(projectDir)); err != nil {
		t.Fatalf("SaveTo(project) error: %v", err)
	}
	if err := os.WriteFile(pp.DockerfilePath(), []byte(projDF), 0644); err != nil {
		t.Fatalf("WriteFile(project Dockerfile) error: %v", err)
	}

	stub := &stubRuntime{
		id:   "docker",
		name: "Docker",
		imageDigests: map[string]string{
			"glovebox:base": "sha256:base-v1",
		},
	}

	t.Run("no drift", func(t *testing.T) {
		if got := collectProfileDriftWarnings(projectDir, stub); len(got) != 0 {
			t.Errorf("expected no warnings, got: %v", got)
		}
	})

	t.Run("base image digest changed", func(t *testing.T) {
		stub.imageDigests["glovebox:base"] = "sha256:base-v2"
		defer func() { stub.imageDigests["glovebox:base"] = "sha256:base-v1" }()

		got := collectProfileDriftWarnings(projectDir, stub)
		if len(got) != 1 || !strings.Contains(got[0], "Base image glovebox:base has changed") {
			t.Errorf("unexpected warnings: %v", got)
		}
	})

	t.Run("cross-runtime missing base digest produces no false warning", func(t *testing.T) {
		appleStub := &stubRuntime{
			id:   "apple",
			name: "Apple Containers",
			imageDigests: map[string]string{
				"glovebox:base": "sha256:apple-base-different",
			},
		}
		if got := collectProfileDriftWarnings(projectDir, appleStub); len(got) != 0 {
			t.Errorf("expected no false warnings on apple runtime, got: %v", got)
		}
	})

	t.Run("project Dockerfile manually modified", func(t *testing.T) {
		if err := os.WriteFile(pp.DockerfilePath(), []byte(projDF+"\n# manual edit\n"), 0644); err != nil {
			t.Fatal(err)
		}
		defer os.WriteFile(pp.DockerfilePath(), []byte(projDF), 0644)

		got := collectProfileDriftWarnings(projectDir, stub)
		if len(got) != 1 || !strings.Contains(got[0], "Project Dockerfile has been modified") {
			t.Errorf("expected distinct project Dockerfile modified warning, got: %v", got)
		}
	})

	t.Run("both base and project profiles changed emit distinct messages", func(t *testing.T) {
		gp.AddMod("shells/zsh-ubuntu")
		if err := gp.Save(); err != nil {
			t.Fatal(err)
		}
		pp.AddMod("ai/claude-code")
		if err := pp.Save(); err != nil {
			t.Fatal(err)
		}
		defer func() {
			gp.RemoveMod("shells/zsh-ubuntu")
			_ = gp.Save()
			pp.RemoveMod("ai/claude-code")
			_ = pp.Save()
		}()

		got := collectProfileDriftWarnings(projectDir, stub)
		if len(got) != 2 {
			t.Fatalf("expected 2 warnings, got %d: %v", len(got), got)
		}
		if !strings.Contains(got[0], "Base profile has changed since the base image was last built") {
			t.Errorf("expected distinct base profile warning, got: %q", got[0])
		}
		if !strings.Contains(got[1], "Project profile has changed since the project image was last built") {
			t.Errorf("expected distinct project profile warning, got: %q", got[1])
		}
	})

	t.Run("non-fatal generator error does not panic or block", func(t *testing.T) {
		pp.AddMod("nonexistent/bogus-mod")
		if err := pp.Save(); err != nil {
			t.Fatal(err)
		}
		defer func() {
			pp.RemoveMod("nonexistent/bogus-mod")
			_ = pp.Save()
		}()

		// Should silently skip the failing generator check without panicking
		_ = collectProfileDriftWarnings(projectDir, stub)
	})
}

func TestCheckContainerDriftBidirectionalAndLegacy(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)
	globalPath, _ := profile.GlobalPath()
	gp := profile.NewProfile()
	gp.Mods = []string{"os/ubuntu"}
	gp.PassthroughEnv = []string{"KEEP_KEY", "NEW_KEY", "UNSET_KEY"}
	if err := gp.SaveTo(globalPath); err != nil {
		t.Fatal(err)
	}

	projectDir := filepath.Join(t.TempDir(), "app")

	t.Run("stamped label detects added, removed, and changed without leaking values", func(t *testing.T) {
		t.Setenv("KEEP_KEY", "rotated-secret-123")
		t.Setenv("NEW_KEY", "brand-new-secret-456")
		t.Setenv("UNSET_KEY", "")

		st := &runtime.ContainerState{
			Exists:      true,
			ImageDigest: "sha256:old",
			Env: map[string]string{
				"KEEP_KEY": "old-secret",
				"OLD_KEY":  "removed-secret",
				"EDITOR":   "nvim",
			},
			Labels: map[string]string{
				runtime.PassthroughEnvLabel: "KEEP_KEY,OLD_KEY",
			},
		}

		d := checkContainerDrift(projectDir, st, "sha256:new")
		if !d.ImageStale {
			t.Error("expected ImageStale=true")
		}
		summary := d.FormatEnvSummary()
		if !strings.Contains(summary, "added: NEW_KEY") ||
			!strings.Contains(summary, "removed: OLD_KEY") ||
			!strings.Contains(summary, "changed: KEEP_KEY") {
			t.Errorf("unexpected summary: %q", summary)
		}
		for _, secret := range []string{"rotated-secret-123", "brand-new-secret-456", "old-secret", "removed-secret"} {
			if strings.Contains(summary, secret) {
				t.Errorf("summary leaked secret %q: %q", secret, summary)
			}
		}
	})

	t.Run("empty stamped label detects newly added host var", func(t *testing.T) {
		t.Setenv("KEEP_KEY", "val")
		t.Setenv("NEW_KEY", "")
		st := &runtime.ContainerState{
			Exists:      true,
			ImageDigest: "sha256:same",
			Env:         map[string]string{"EDITOR": "nvim"},
			Labels:      map[string]string{runtime.PassthroughEnvLabel: ""},
		}
		d := checkContainerDrift(projectDir, st, "sha256:same")
		if d.ImageStale {
			t.Error("expected ImageStale=false")
		}
		if d.FormatEnvSummary() != "added: KEEP_KEY" {
			t.Errorf("got %q, want %q", d.FormatEnvSummary(), "added: KEEP_KEY")
		}
	})

	t.Run("legacy container without label uses one-direction fallback", func(t *testing.T) {
		t.Setenv("KEEP_KEY", "same")
		t.Setenv("NEW_KEY", "added-val")
		t.Setenv("UNSET_KEY", "")

		st := &runtime.ContainerState{
			Exists:      true,
			ImageDigest: "sha256:same",
			Env: map[string]string{
				"KEEP_KEY":  "same",
				"UNSET_KEY": "from-image", // must NOT be flagged on legacy container
				"EDITOR":    "nvim",
			},
			Labels: map[string]string{},
		}
		d := checkContainerDrift(projectDir, st, "sha256:same")
		if len(d.RemovedEnv) != 0 {
			t.Errorf("legacy fallback must not flag removed vars, got: %v", d.RemovedEnv)
		}
		if d.FormatEnvSummary() != "added: NEW_KEY" {
			t.Errorf("got %q, want %q", d.FormatEnvSummary(), "added: NEW_KEY")
		}
	})
}
