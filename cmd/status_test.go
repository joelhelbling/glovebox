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
