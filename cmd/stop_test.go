package cmd

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/joelhelbling/glovebox/internal/docker"
	"github.com/joelhelbling/glovebox/internal/runtime"
)

func resetStopGlobals(t *testing.T) {
	t.Helper()
	origStopAll := stopAll
	origRT := rt
	stopAll = false
	t.Cleanup(func() {
		stopAll = origStopAll
		rt = origRT
	})
}

func TestRootCmdSilenceUsage(t *testing.T) {
	if !rootCmd.SilenceUsage {
		t.Error("expected rootCmd.SilenceUsage to be true")
	}
}

func TestRunStop_SingleProject(t *testing.T) {
	t.Run("stops running project container", func(t *testing.T) {
		resetStopGlobals(t)
		projectDir := t.TempDir()
		cName := docker.ContainerName(projectDir)

		stub := &stubRuntime{
			name: "Docker",
			containerStates: map[string]*runtime.ContainerState{
				cName: {Exists: true, Running: true},
			},
		}
		rt = stub

		out, runErr := captureStdout(t, func() error {
			return runStop(nil, []string{projectDir})
		})
		if runErr != nil {
			t.Fatalf("runStop() unexpected error: %v", runErr)
		}
		if !reflect.DeepEqual(stub.stopped, []string{cName}) {
			t.Errorf("stopped = %v, want [%s]", stub.stopped, cName)
		}
		if !strings.Contains(out, "Stopped container: "+cName) {
			t.Errorf("expected confirmation in stdout, got:\n%s", out)
		}
	})

	t.Run("no-op when container is already stopped", func(t *testing.T) {
		resetStopGlobals(t)
		projectDir := t.TempDir()
		cName := docker.ContainerName(projectDir)

		stub := &stubRuntime{
			name: "Docker",
			containerStates: map[string]*runtime.ContainerState{
				cName: {Exists: true, Running: false},
			},
		}
		rt = stub

		out, runErr := captureStdout(t, func() error {
			return runStop(nil, []string{projectDir})
		})
		if runErr != nil {
			t.Fatalf("runStop() unexpected error: %v", runErr)
		}
		if len(stub.stopped) != 0 {
			t.Errorf("expected no stop calls, got %v", stub.stopped)
		}
		if !strings.Contains(out, "No running glovebox container found for") {
			t.Errorf("expected no-running message, got:\n%s", out)
		}
	})

	t.Run("no-op when container does not exist", func(t *testing.T) {
		resetStopGlobals(t)
		projectDir := t.TempDir()

		stub := &stubRuntime{name: "Docker"}
		rt = stub

		out, runErr := captureStdout(t, func() error {
			return runStop(nil, []string{projectDir})
		})
		if runErr != nil {
			t.Fatalf("runStop() unexpected error: %v", runErr)
		}
		if len(stub.stopped) != 0 {
			t.Errorf("expected no stop calls, got %v", stub.stopped)
		}
		if !strings.Contains(out, "No running glovebox container found for") {
			t.Errorf("expected no-running message, got:\n%s", out)
		}
	})

	t.Run("returns error for missing path or file", func(t *testing.T) {
		resetStopGlobals(t)
		rt = &stubRuntime{name: "Docker"}

		missing := filepath.Join(t.TempDir(), "does-not-exist")
		if err := runStop(nil, []string{missing}); err == nil || !strings.Contains(err.Error(), "directory not found") {
			t.Errorf("expected directory not found error, got: %v", err)
		}

		filePath := filepath.Join(t.TempDir(), "regular.txt")
		if err := os.WriteFile(filePath, []byte("hi"), 0644); err != nil {
			t.Fatal(err)
		}
		if err := runStop(nil, []string{filePath}); err == nil || !strings.Contains(err.Error(), "not a directory") {
			t.Errorf("expected not a directory error, got: %v", err)
		}
	})
}

func TestRunStop_All(t *testing.T) {
	t.Run("stops all running glovebox containers sorted by name", func(t *testing.T) {
		resetStopGlobals(t)
		stopAll = true

		stub := &stubRuntime{
			name: "Docker",
			containers: []runtime.ContainerInfo{
				{Name: "glovebox-zeta-2222", Image: "glovebox:base", Status: "running"},
				{Name: "glovebox-stopped-3333", Image: "glovebox:base", Status: "stopped"},
				{Name: "unrelated-postgres", Image: "postgres:16", Status: "running"},
				{Name: "glovebox-alpha-1111", Image: "glovebox:alpha-1111", Status: "running"},
			},
		}
		rt = stub

		out, runErr := captureStdout(t, func() error {
			return runStop(nil, nil)
		})
		if runErr != nil {
			t.Fatalf("runStop(--all) unexpected error: %v", runErr)
		}

		want := []string{"glovebox-alpha-1111", "glovebox-zeta-2222"}
		if !reflect.DeepEqual(stub.stopped, want) {
			t.Errorf("stopped = %v, want %v", stub.stopped, want)
		}
		if !strings.Contains(out, "Stopped container: glovebox-alpha-1111") ||
			!strings.Contains(out, "Stopped container: glovebox-zeta-2222") {
			t.Errorf("expected stopped messages in stdout, got:\n%s", out)
		}
	})

	t.Run("no-op when no glovebox containers are running", func(t *testing.T) {
		resetStopGlobals(t)
		stopAll = true

		stub := &stubRuntime{
			name: "Docker",
			containers: []runtime.ContainerInfo{
				{Name: "glovebox-stopped-1111", Image: "glovebox:base", Status: "stopped"},
				{Name: "other-running", Image: "nginx:latest", Status: "running"},
			},
		}
		rt = stub

		out, runErr := captureStdout(t, func() error {
			return runStop(nil, nil)
		})
		if runErr != nil {
			t.Fatalf("runStop(--all) unexpected error: %v", runErr)
		}
		if len(stub.stopped) != 0 {
			t.Errorf("expected no stop calls, got %v", stub.stopped)
		}
		if !strings.Contains(out, "No running glovebox containers found.") {
			t.Errorf("expected empty message, got:\n%s", out)
		}
	})

	t.Run("errors when both --all and directory are provided", func(t *testing.T) {
		resetStopGlobals(t)
		stopAll = true
		rt = &stubRuntime{name: "Docker"}

		err := runStop(nil, []string{t.TempDir()})
		if err == nil || !strings.Contains(err.Error(), "cannot specify both --all and a directory") {
			t.Errorf("expected mutual exclusivity error, got: %v", err)
		}
	})

	t.Run("propagates StopContainer error", func(t *testing.T) {
		resetStopGlobals(t)
		stopAll = true
		rt = &stubRuntime{
			name: "Docker",
			containers: []runtime.ContainerInfo{
				{Name: "glovebox-app-1111", Image: "glovebox:base", Status: "running"},
			},
			stopErr: errors.New("stop failed"),
		}

		err := runStop(nil, nil)
		if err == nil || !strings.Contains(err.Error(), "stop failed") {
			t.Errorf("expected stop failed error, got: %v", err)
		}
	})
}
