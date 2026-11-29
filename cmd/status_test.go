package cmd

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/joelhelbling/glovebox/internal/profile"
	"github.com/joelhelbling/glovebox/internal/runtime"
	"github.com/joelhelbling/glovebox/internal/ui"
)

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
	pp.Mods = []string{"tools/homebrew-ubuntu"}
	if err := pp.SaveTo(profile.ProjectPath(projectDir)); err != nil {
		t.Fatalf("SaveTo(project) error: %v", err)
	}

	baseSec := buildBaseSection(gp)
	if len(baseSec.Items) == 0 || baseSec.Items[0].Status != ui.StatusWarning || baseSec.Items[0].Note != "Not checked (runtime unavailable)" {
		t.Errorf("unexpected base image status item when rt==nil: %+v", baseSec.Items[0])
	}

	projSec := buildProjectSection(pp, gp)
	if len(projSec.Items) == 0 || projSec.Items[0].Status != ui.StatusWarning || projSec.Items[0].Note != "Not checked (runtime unavailable)" {
		t.Errorf("unexpected project image status item when rt==nil: %+v", projSec.Items[0])
	}

	rtErr := errors.New("no container runtime found\nInstall Docker: https://docs.docker.com/get-docker/")
	contSec := buildContainerSection(projectDir, rtErr)
	var foundRuntime, foundStatus bool
	for _, item := range contSec.Items {
		if item.Label == "Runtime" {
			foundRuntime = true
			if item.Status != ui.StatusWarning || item.Value != "no container runtime found" {
				t.Errorf("unexpected container runtime item when rt==nil: %+v", item)
			}
		}
		if item.Label == "Status" {
			foundStatus = true
			if item.Status != ui.StatusWarning || item.Value != "Unknown" {
				t.Errorf("unexpected container status item when rt==nil: %+v", item)
			}
		}
	}
	if !foundRuntime {
		t.Error("expected Runtime item in container section when rt==nil")
	}
	if !foundStatus {
		t.Error("expected Status item in container section")
	}
}

func TestRunStatusInvalidRuntimeOverrideFailsFast(t *testing.T) {
	origRT := rt
	origOverride := runtimeOverride
	rt = nil
	runtimeOverride = "bogus"
	t.Cleanup(func() {
		rt = origRT
		runtimeOverride = origOverride
	})

	err := runStatus(nil, nil)
	if err == nil {
		t.Fatal("expected error for unknown runtime override")
	}
	if !errors.Is(err, runtime.ErrUnknownRuntime) {
		t.Errorf("expected errors.Is(err, runtime.ErrUnknownRuntime), got: %v", err)
	}
}

func TestEffectiveRuntimeOverrideEnv(t *testing.T) {
	origOverride := runtimeOverride
	t.Cleanup(func() { runtimeOverride = origOverride })

	t.Run("flag takes precedence over GLOVEBOX_RUNTIME", func(t *testing.T) {
		t.Setenv("GLOVEBOX_RUNTIME", "docker")
		runtimeOverride = "apple"
		if got := effectiveRuntimeOverride(); got != "apple" {
			t.Errorf("effectiveRuntimeOverride() = %q, want %q", got, "apple")
		}
	})

	t.Run("falls back to GLOVEBOX_RUNTIME when flag empty", func(t *testing.T) {
		t.Setenv("GLOVEBOX_RUNTIME", "  docker  ")
		runtimeOverride = ""
		if got := effectiveRuntimeOverride(); got != "docker" {
			t.Errorf("effectiveRuntimeOverride() = %q, want %q", got, "docker")
		}
	})
}

func TestRunStatusInvalidEnvRuntimeFailsFast(t *testing.T) {
	origRT := rt
	origOverride := runtimeOverride
	rt = nil
	runtimeOverride = ""
	t.Setenv("GLOVEBOX_RUNTIME", "bogus-env-rt")
	t.Cleanup(func() {
		rt = origRT
		runtimeOverride = origOverride
	})

	err := runStatus(nil, nil)
	if err == nil {
		t.Fatal("expected error for unknown GLOVEBOX_RUNTIME")
	}
	if !errors.Is(err, runtime.ErrUnknownRuntime) {
		t.Errorf("expected errors.Is(err, runtime.ErrUnknownRuntime), got: %v", err)
	}
}

// stubRuntime is a minimal runtime.Runtime for testing status rendering.
type stubRuntime struct {
	name string
}

func (s *stubRuntime) Name() string                                                 { return s.name }
func (s *stubRuntime) ImageExists(string) bool                                      { return true }
func (s *stubRuntime) GetImageDigest(string) (string, error)                        { return "sha256:abc", nil }
func (s *stubRuntime) BuildImage(string, string, string) error                      { return nil }
func (s *stubRuntime) RemoveImage(string) error                                     { return nil }
func (s *stubRuntime) ListImages(string) ([]string, error)                          { return nil, nil }
func (s *stubRuntime) ContainerExists(string) bool                                  { return false }
func (s *stubRuntime) ContainerRunning(string) bool                                 { return false }
func (s *stubRuntime) RunInteractive(runtime.RunConfig) error                       { return nil }
func (s *stubRuntime) StartInteractive(string) error                                { return nil }
func (s *stubRuntime) Attach(string, string, string) error                          { return nil }
func (s *stubRuntime) RemoveContainer(string) error                                 { return nil }
func (s *stubRuntime) ForceRemoveContainer(string) error                            { return nil }
func (s *stubRuntime) ListContainers(string, bool) ([]runtime.ContainerInfo, error) { return nil, nil }
func (s *stubRuntime) Diff(string) ([]runtime.FileDiff, error)                      { return nil, nil }
func (s *stubRuntime) Commit(string, string) error                                  { return nil }
func (s *stubRuntime) Capabilities() runtime.Capabilities                           { return runtime.Capabilities{} }

func TestStatusContainerSectionRuntimeAndPassthroughEnv(t *testing.T) {
	origRT := rt
	rt = &stubRuntime{name: "Apple Containers"}
	t.Cleanup(func() { rt = origRT })

	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)
	t.Setenv("TEST_SET_VAR", "secret")
	t.Setenv("TEST_UNSET_VAR", "")

	globalPath, err := profile.GlobalPath()
	if err != nil {
		t.Fatalf("GlobalPath() error: %v", err)
	}
	gp := profile.NewProfile()
	gp.Mods = []string{"os/ubuntu"}
	gp.PassthroughEnv = []string{"TEST_SET_VAR", "TEST_UNSET_VAR"}
	if err := gp.SaveTo(globalPath); err != nil {
		t.Fatalf("SaveTo(global) error: %v", err)
	}

	projectDir := filepath.Join(t.TempDir(), "my-app")
	sec := buildContainerSection(projectDir, nil)

	var foundRuntime, foundPassthrough, foundSet, foundUnset bool
	for _, item := range sec.Items {
		if item.Label == "Runtime" && item.Value == "Apple Containers" {
			foundRuntime = true
		}
		if item.Label == "Passthrough" && item.Value == "2 configured" {
			foundPassthrough = true
		}
		if item.IsList && item.Value == "TEST_SET_VAR (set on host)" && item.Status == ui.StatusOK {
			foundSet = true
		}
		if item.IsList && item.Value == "TEST_UNSET_VAR (not set on host)" && item.Status == ui.StatusWarning {
			foundUnset = true
		}
	}

	if !foundRuntime {
		t.Errorf("expected Runtime item with Apple Containers, got items: %+v", sec.Items)
	}
	if !foundPassthrough {
		t.Errorf("expected Passthrough header item, got items: %+v", sec.Items)
	}
	if !foundSet {
		t.Errorf("expected TEST_SET_VAR (set) list item, got items: %+v", sec.Items)
	}
	if !foundUnset {
		t.Errorf("expected TEST_UNSET_VAR (not set on host) list item, got items: %+v", sec.Items)
	}
}
