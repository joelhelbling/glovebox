package cmd

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/joelhelbling/glovebox/internal/docker"
	"github.com/joelhelbling/glovebox/internal/profile"
	"github.com/joelhelbling/glovebox/internal/runtime"
)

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

func resetRunGlobals(t *testing.T) {
	t.Helper()
	origFresh := runFresh
	origRM := runRM
	origYes := runYes
	origRT := rt
	origReader := promptReader
	runFresh = false
	runRM = false
	runYes = false
	t.Cleanup(func() {
		runFresh = origFresh
		runRM = origRM
		runYes = origYes
		rt = origRT
		promptReader = origReader
	})
}

func setupProjectDirForRunTest(t *testing.T) string {
	t.Helper()
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)
	globalPath, err := profile.GlobalPath()
	if err != nil {
		t.Fatal(err)
	}
	gp := profile.NewProfile()
	gp.Mods = []string{"os/ubuntu"}
	gp.PassthroughEnv = []string{"MY_API_TOKEN"}
	if err := gp.SaveTo(globalPath); err != nil {
		t.Fatal(err)
	}
	projectDir := filepath.Join(t.TempDir(), "demo-proj")
	if err := os.MkdirAll(projectDir, 0755); err != nil {
		t.Fatal(err)
	}
	return projectDir
}

func TestRunFreshAndRM(t *testing.T) {
	t.Run("--fresh and --rm together returns error", func(t *testing.T) {
		resetRunGlobals(t)
		runFresh = true
		runRM = true
		err := runRun(nil, nil)
		if err == nil || !strings.Contains(err.Error(), "cannot be used together") {
			t.Fatalf("expected mutual exclusivity error, got %v", err)
		}
	})

	t.Run("--fresh on running container returns error without removing", func(t *testing.T) {
		resetRunGlobals(t)
		dir := setupProjectDirForRunTest(t)
		cName := docker.ContainerName(dir)

		stub := &stubRuntime{
			id:           "docker",
			name:         "Docker",
			imageDigests: map[string]string{"glovebox:base": "sha256:base"},
			containerStates: map[string]*runtime.ContainerState{
				cName: {Exists: true, Running: true, ImageDigest: "sha256:base"},
			},
		}
		rt = stub
		runFresh = true

		err := runRun(nil, []string{dir})
		if err == nil || !strings.Contains(err.Error(), "currently running") {
			t.Fatalf("expected running container error, got %v", err)
		}
		if len(stub.removed) != 0 {
			t.Errorf("must not remove running container, removed=%v", stub.removed)
		}
	})

	t.Run("--fresh on Docker with meaningful diff prompts and aborts on decline/EOF", func(t *testing.T) {
		for _, input := range []string{"n\n", "\n", ""} {
			resetRunGlobals(t)
			dir := setupProjectDirForRunTest(t)
			cName := docker.ContainerName(dir)

			stub := &stubRuntime{
				id:           "docker",
				name:         "Docker",
				caps:         runtime.Capabilities{SupportsDiff: true, SupportsCommit: true},
				imageDigests: map[string]string{"glovebox:base": "sha256:base"},
				containerStates: map[string]*runtime.ContainerState{
					cName: {Exists: true, Running: false, ImageDigest: "sha256:base"},
				},
				diffs: map[string][]runtime.FileDiff{
					cName: {{ChangeType: "A", Path: "/home/dev/.vimrc"}},
				},
			}
			rt = stub
			runFresh = true
			promptReader = strings.NewReader(input)

			err := runRun(nil, []string{dir})
			if !errors.Is(err, ErrAborted) {
				t.Fatalf("input %q: expected ErrAborted, got %v", input, err)
			}
			if len(stub.removed) != 0 {
				t.Errorf("input %q: container must not be removed on abort", input)
			}
		}
	})

	t.Run("--fresh on Docker with meaningful diff accepted removes and recreates with label", func(t *testing.T) {
		resetRunGlobals(t)
		dir := setupProjectDirForRunTest(t)
		t.Setenv("MY_API_TOKEN", "secret-val")
		cName := docker.ContainerName(dir)

		stub := &stubRuntime{
			id:           "docker",
			name:         "Docker",
			caps:         runtime.Capabilities{SupportsDiff: true, SupportsCommit: true},
			imageDigests: map[string]string{"glovebox:base": "sha256:base"},
			containerStates: map[string]*runtime.ContainerState{
				cName: {Exists: true, Running: false, ImageDigest: "sha256:old"},
			},
			diffs: map[string][]runtime.FileDiff{
				cName: {{ChangeType: "A", Path: "/home/dev/.vimrc"}},
			},
		}
		rt = stub
		runFresh = true
		promptReader = strings.NewReader("y\n")

		if err := runRun(nil, []string{dir}); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(stub.removed) != 1 || stub.removed[0] != cName {
			t.Errorf("expected container %s removed, got %v", cName, stub.removed)
		}
		if len(stub.runCalls) != 1 {
			t.Fatalf("expected 1 RunInteractive call, got %d", len(stub.runCalls))
		}
		cfg := stub.runCalls[0]
		if cfg.Remove {
			t.Error("--fresh must create a persistent container (Remove=false)")
		}
		if cfg.Labels[runtime.PassthroughEnvLabel] != "MY_API_TOKEN" {
			t.Errorf("expected passthrough label 'MY_API_TOKEN', got %+v", cfg.Labels)
		}
	})

	t.Run("--fresh on Docker with noise-only diff removes without prompt", func(t *testing.T) {
		resetRunGlobals(t)
		dir := setupProjectDirForRunTest(t)
		cName := docker.ContainerName(dir)

		stub := &stubRuntime{
			id:           "docker",
			name:         "Docker",
			caps:         runtime.Capabilities{SupportsDiff: true},
			imageDigests: map[string]string{"glovebox:base": "sha256:base"},
			containerStates: map[string]*runtime.ContainerState{
				cName: {Exists: true, Running: false, ImageDigest: "sha256:base"},
			},
			diffs: map[string][]runtime.FileDiff{
				cName: {{ChangeType: "A", Path: "/home/dev/.bash_history"}},
			},
		}
		rt = stub
		runFresh = true
		promptReader = strings.NewReader("") // would fail with ErrAborted if prompted

		if err := runRun(nil, []string{dir}); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(stub.removed) != 1 || len(stub.runCalls) != 1 {
			t.Errorf("expected remove + recreate, removed=%v runs=%d", stub.removed, len(stub.runCalls))
		}
	})

	t.Run("--fresh on Apple (SupportsDiff=false) prompts and aborts on decline, succeeds on y or -y", func(t *testing.T) {
		// Decline -> ErrAborted
		resetRunGlobals(t)
		dir := setupProjectDirForRunTest(t)
		cName := docker.ContainerName(dir)
		stub := &stubRuntime{
			id:           "apple",
			name:         "Apple Containers",
			caps:         runtime.Capabilities{SupportsDiff: false},
			imageDigests: map[string]string{"glovebox:base": "sha256:base"},
			containerStates: map[string]*runtime.ContainerState{
				cName: {Exists: true, Running: false, ImageDigest: "sha256:base"},
			},
		}
		rt = stub
		runFresh = true
		promptReader = strings.NewReader("n\n")
		if err := runRun(nil, []string{dir}); !errors.Is(err, ErrAborted) {
			t.Fatalf("expected ErrAborted on Apple --fresh decline, got %v", err)
		}
		if len(stub.removed) != 0 {
			t.Error("must not remove container on decline")
		}

		// With -y/--yes -> skips prompt and removes
		runYes = true
		promptReader = strings.NewReader("")
		if err := runRun(nil, []string{dir}); err != nil {
			t.Fatalf("expected success with --fresh -y on Apple, got %v", err)
		}
		if len(stub.removed) != 1 || len(stub.runCalls) != 1 {
			t.Errorf("expected remove + recreate with -y, removed=%v runs=%d", stub.removed, len(stub.runCalls))
		}
	})

	t.Run("--rm leaves persistent container untouched and skips handlePostExit diff", func(t *testing.T) {
		resetRunGlobals(t)
		dir := setupProjectDirForRunTest(t)
		cName := docker.ContainerName(dir)

		stub := &stubRuntime{
			id:           "docker",
			name:         "Docker",
			caps:         runtime.Capabilities{SupportsDiff: true},
			imageDigests: map[string]string{"glovebox:base": "sha256:base"},
			containerStates: map[string]*runtime.ContainerState{
				cName: {Exists: true, Running: false, ImageDigest: "sha256:old"},
			},
		}
		rt = stub
		runRM = true

		if err := runRun(nil, []string{dir}); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(stub.removed) != 0 {
			t.Errorf("--rm must not remove persistent container, removed=%v", stub.removed)
		}
		if len(stub.diffCalls) != 0 {
			t.Errorf("--rm must skip handlePostExit diff, diffCalls=%v", stub.diffCalls)
		}
		if len(stub.runCalls) != 1 {
			t.Fatalf("expected 1 RunInteractive call, got %d", len(stub.runCalls))
		}
		cfg := stub.runCalls[0]
		if !cfg.Remove {
			t.Error("expected RunConfig.Remove=true for --rm")
		}
		if cfg.ContainerName == cName || !strings.Contains(cfg.ContainerName, "-ephemeral-") {
			t.Errorf("expected distinct ephemeral name, got %q (persistent=%q)", cfg.ContainerName, cName)
		}
		if _, ok := cfg.Labels[runtime.PassthroughEnvLabel]; !ok {
			t.Errorf("expected passthrough label stamped even when empty, got %+v", cfg.Labels)
		}
	})

	t.Run("determineImage surfaces non-ErrImageNotFound errors directly without auto-build", func(t *testing.T) {
		resetRunGlobals(t)
		dir := setupProjectDirForRunTest(t)
		daemonErr := errors.New("cannot connect to daemon")
		stub := &stubRuntime{
			id:             "docker",
			name:           "Docker",
			imageDigestErr: daemonErr,
		}
		rt = stub

		_, _, err := determineImage(dir)
		if !errors.Is(err, daemonErr) {
			t.Fatalf("expected daemon error to be surfaced, got %v", err)
		}
		if len(stub.buildCalls) != 0 {
			t.Errorf("must not auto-build on non-ErrImageNotFound error, buildCalls=%v", stub.buildCalls)
		}
	})
}
