package cmd

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/joelhelbling/glovebox/internal/digest"
	"github.com/joelhelbling/glovebox/internal/docker"
	"github.com/joelhelbling/glovebox/internal/generator"
	"github.com/joelhelbling/glovebox/internal/profile"
	"github.com/joelhelbling/glovebox/internal/runtime"
	"github.com/spf13/cobra"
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

func TestDetermineImageFirstRunHandoff(t *testing.T) {
	t.Run("declining or EOF returns error without creating profile or building", func(t *testing.T) {
		for _, input := range []string{"n\n", "no\n", ""} {
			resetRunGlobals(t)
			resetInitGlobals(t)
			t.Setenv("HOME", t.TempDir())
			projectDir := t.TempDir()

			stub := &stubRuntime{
				id:           "docker",
				name:         "Docker",
				imageDigests: map[string]string{}, // empty -> ErrImageNotFound
			}
			rt = stub
			promptReader = strings.NewReader(input)

			_, _, err := determineImage(projectDir)
			if err == nil || !strings.Contains(err.Error(), "no glovebox profile found") {
				t.Fatalf("input %q: expected 'no glovebox profile found' error, got %v", input, err)
			}

			gp, loadErr := profile.LoadGlobal()
			if loadErr != nil {
				t.Fatalf("input %q: LoadGlobal() error: %v", input, loadErr)
			}
			if gp != nil {
				t.Errorf("input %q: expected no global profile to be created", input)
			}
			if len(stub.buildCalls) != 0 {
				t.Errorf("input %q: expected no build calls, got %v", input, stub.buildCalls)
			}
		}
	})

	t.Run("accepting runs base init and builds base image once", func(t *testing.T) {
		for _, acceptLine := range []string{"y\n", "\n"} {
			resetRunGlobals(t)
			resetInitGlobals(t)
			t.Setenv("HOME", t.TempDir())
			projectDir := t.TempDir()

			stub := &stubRuntime{
				id:               "docker",
				name:             "Docker",
				imageDigests:     map[string]string{}, // empty -> ErrImageNotFound
				afterBuildDigest: map[string]string{"glovebox:base": "sha256:base-built"},
			}
			rt = stub

			// Answer handoff prompt, then select OS 1 (ubuntu), shell 1 (bash),
			// skip remaining categories (editors, tools, languages, ai).
			// No post-init menu input is needed because the handoff skips offerPostInitOptions.
			promptReader = strings.NewReader(acceptLine + "1\n1\nnone\nnone\nnone\nnone\n")

			imgName, imgDigest, err := determineImage(projectDir)
			if err != nil {
				t.Fatalf("accept %q: determineImage() error: %v", acceptLine, err)
			}
			if imgName != "glovebox:base" {
				t.Errorf("accept %q: imageName = %q, want glovebox:base", acceptLine, imgName)
			}
			if imgDigest != "sha256:base-built" {
				t.Errorf("accept %q: imageDigest = %q, want sha256:base-built", acceptLine, imgDigest)
			}

			gp, loadErr := profile.LoadGlobal()
			if loadErr != nil || gp == nil {
				t.Fatalf("accept %q: expected global profile to be created, got (%v, %v)", acceptLine, gp, loadErr)
			}
			wantMods := []string{"os/ubuntu", "shells/bash"}
			if !reflect.DeepEqual(gp.Mods, wantMods) {
				t.Errorf("accept %q: gp.Mods = %v, want %v", acceptLine, gp.Mods, wantMods)
			}
			if len(stub.buildCalls) != 1 || stub.buildCalls[0] != "glovebox:base" {
				t.Errorf("accept %q: buildCalls = %v, want [glovebox:base]", acceptLine, stub.buildCalls)
			}
		}
	})

	t.Run("accepting calls BuildImage at most once even when build fails", func(t *testing.T) {
		resetRunGlobals(t)
		resetInitGlobals(t)
		t.Setenv("HOME", t.TempDir())
		projectDir := t.TempDir()

		buildFailure := errors.New("docker build failed")
		stub := &stubRuntime{
			id:           "docker",
			name:         "Docker",
			imageDigests: map[string]string{}, // empty -> ErrImageNotFound
			buildErr:     buildFailure,
		}
		rt = stub

		// Include a trailing "1\n" that would trigger option 1 in offerPostInitOptions if it were shown
		promptReader = strings.NewReader("y\n1\n1\nnone\nnone\nnone\nnone\n1\n")

		_, _, err := determineImage(projectDir)
		if !errors.Is(err, buildFailure) {
			t.Fatalf("expected build failure error, got %v", err)
		}
		if len(stub.buildCalls) != 1 || stub.buildCalls[0] != "glovebox:base" {
			t.Errorf("expected BuildImage to be called exactly once for glovebox:base, got %v", stub.buildCalls)
		}
		gp, loadErr := profile.LoadGlobal()
		if loadErr != nil || gp == nil {
			t.Fatalf("expected global profile to be saved before build failure, got (%v, %v)", gp, loadErr)
		}
	})

	t.Run("project profile without base profile triggers handoff before building", func(t *testing.T) {
		// Decline -> error, no builds
		resetRunGlobals(t)
		resetInitGlobals(t)
		t.Setenv("HOME", t.TempDir())
		projectDir := filepath.Join(t.TempDir(), "proj-handoff")
		if err := os.MkdirAll(projectDir, 0755); err != nil {
			t.Fatal(err)
		}
		pp := profile.NewProfile()
		pp.Mods = []string{"tools/tmux-ubuntu"}
		if err := pp.SaveTo(profile.ProjectPath(projectDir)); err != nil {
			t.Fatal(err)
		}

		stub := &stubRuntime{
			id:           "docker",
			name:         "Docker",
			imageDigests: map[string]string{},
		}
		rt = stub
		promptReader = strings.NewReader("n\n")

		_, _, err := determineImage(projectDir)
		if err == nil || !strings.Contains(err.Error(), "no glovebox profile found") {
			t.Fatalf("expected 'no glovebox profile found' error on decline, got %v", err)
		}
		if len(stub.buildCalls) != 0 {
			t.Errorf("expected 0 build calls on decline, got %v", stub.buildCalls)
		}

		// Accept -> creates base profile, builds glovebox:base once and project image once
		projImg := pp.ImageName()
		stub.afterBuildDigest = map[string]string{
			"glovebox:base": "sha256:base-built",
			projImg:         "sha256:proj-built",
		}
		promptReader = strings.NewReader("y\n1\n1\nnone\nnone\nnone\nnone\n")

		imgName, imgDigest, err := determineImage(projectDir)
		if err != nil {
			t.Fatalf("determineImage() error: %v", err)
		}
		if imgName != projImg || imgDigest != "sha256:proj-built" {
			t.Errorf("got (%q, %q), want (%q, sha256:proj-built)", imgName, imgDigest, projImg)
		}
		wantCalls := []string{"glovebox:base", projImg}
		if !reflect.DeepEqual(stub.buildCalls, wantCalls) {
			t.Errorf("buildCalls = %v, want %v", stub.buildCalls, wantCalls)
		}
	})
}

func TestRunAutoBuildAborted(t *testing.T) {
	t.Run("base image auto-build aborted stops without creating container", func(t *testing.T) {
		cases := []struct {
			name  string
			input string
		}{
			{name: "abort", input: "a\n"},
			{name: "empty input", input: "\n"},
			{name: "unrecognised input", input: "bogus\n"},
			{name: "closed stdin EOF", input: ""},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				resetRunGlobals(t)
				resetBuildGlobals(t)
				gp, origDF := setupBaseProfileForBuildTest(t)

				modifiedDF := origDF + "\n# manual edit\n"
				if err := os.WriteFile(gp.DockerfilePath(), []byte(modifiedDF), 0644); err != nil {
					t.Fatalf("WriteFile() error: %v", err)
				}

				projectDir := filepath.Join(t.TempDir(), "demo-proj")
				if err := os.MkdirAll(projectDir, 0755); err != nil {
					t.Fatalf("MkdirAll() error: %v", err)
				}

				stub := &stubRuntime{
					id:           "docker",
					name:         "Docker",
					imageDigests: map[string]string{}, // glovebox:base missing -> auto-build
				}
				rt = stub
				promptReader = strings.NewReader(tc.input)

				cmd := &cobra.Command{}
				out, runErr := captureStdout(t, func() error {
					return runRun(cmd, []string{projectDir})
				})

				if !errors.Is(runErr, ErrAborted) {
					t.Fatalf("expected ErrAborted, got %v", runErr)
				}
				if !cmd.SilenceUsage {
					t.Error("expected SilenceUsage to be set on ErrAborted")
				}
				if got := strings.Count(out, "Aborted."); got != 1 {
					t.Errorf("expected 'Aborted.' once in output, got %d:\n%s", got, out)
				}
				if len(stub.buildCalls) != 0 {
					t.Errorf("expected no BuildImage calls on abort, got %v", stub.buildCalls)
				}
				if len(stub.runCalls) != 0 || len(stub.startCalls) != 0 || len(stub.attachCalls) != 0 {
					t.Errorf("expected no container creation/start/attach on abort, got run=%d start=%d attach=%d",
						len(stub.runCalls), len(stub.startCalls), len(stub.attachCalls))
				}

				gotDF, err := os.ReadFile(gp.DockerfilePath())
				if err != nil {
					t.Fatalf("ReadFile() error: %v", err)
				}
				if string(gotDF) != modifiedDF {
					t.Error("base Dockerfile should not have been modified on abort")
				}
			})
		}
	})

	t.Run("project image auto-build aborted stops without creating container", func(t *testing.T) {
		cases := []struct {
			name  string
			input string
		}{
			{name: "abort", input: "a\n"},
			{name: "empty input", input: "\n"},
			{name: "closed stdin EOF", input: ""},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				resetRunGlobals(t)
				resetBuildGlobals(t)
				gp, _ := setupBaseProfileForBuildTest(t)

				projectDir := filepath.Join(t.TempDir(), "proj-abort")
				if err := os.MkdirAll(projectDir, 0755); err != nil {
					t.Fatalf("MkdirAll() error: %v", err)
				}

				pp := profile.NewProfile()
				pp.Mods = []string{"tools/tmux-ubuntu"}
				origProjDF, err := generator.GenerateProject(pp.Mods, gp.Mods)
				if err != nil {
					t.Fatalf("GenerateProject() error: %v", err)
				}
				pp.UpdateBuildInfo(digest.Calculate(origProjDF))
				if err := pp.SaveTo(profile.ProjectPath(projectDir)); err != nil {
					t.Fatalf("SaveTo() error: %v", err)
				}

				modifiedProjDF := origProjDF + "\n# manual project edit\n"
				if err := os.WriteFile(pp.DockerfilePath(), []byte(modifiedProjDF), 0644); err != nil {
					t.Fatalf("WriteFile() error: %v", err)
				}

				stub := &stubRuntime{
					id:           "docker",
					name:         "Docker",
					imageDigests: map[string]string{"glovebox:base": "sha256:built-v1"}, // project image missing -> auto-build
				}
				rt = stub
				promptReader = strings.NewReader(tc.input)

				cmd := &cobra.Command{}
				out, runErr := captureStdout(t, func() error {
					return runRun(cmd, []string{projectDir})
				})

				if !errors.Is(runErr, ErrAborted) {
					t.Fatalf("expected ErrAborted, got %v", runErr)
				}
				if !cmd.SilenceUsage {
					t.Error("expected SilenceUsage to be set on ErrAborted")
				}
				if got := strings.Count(out, "Aborted."); got != 1 {
					t.Errorf("expected 'Aborted.' once in output, got %d:\n%s", got, out)
				}
				if len(stub.buildCalls) != 0 {
					t.Errorf("expected no BuildImage calls on abort, got %v", stub.buildCalls)
				}
				if len(stub.runCalls) != 0 || len(stub.startCalls) != 0 || len(stub.attachCalls) != 0 {
					t.Errorf("expected no container creation/start/attach on abort, got run=%d start=%d attach=%d",
						len(stub.runCalls), len(stub.startCalls), len(stub.attachCalls))
				}

				gotDF, err := os.ReadFile(pp.DockerfilePath())
				if err != nil {
					t.Fatalf("ReadFile() error: %v", err)
				}
				if string(gotDF) != modifiedProjDF {
					t.Error("project Dockerfile should not have been modified on abort")
				}
			})
		}
	})

	t.Run("project auto-build stops when nested base auto-build is aborted", func(t *testing.T) {
		resetRunGlobals(t)
		resetBuildGlobals(t)
		gp, origBaseDF := setupBaseProfileForBuildTest(t)

		modifiedBaseDF := origBaseDF + "\n# manual base edit\n"
		if err := os.WriteFile(gp.DockerfilePath(), []byte(modifiedBaseDF), 0644); err != nil {
			t.Fatalf("WriteFile() error: %v", err)
		}

		projectDir := filepath.Join(t.TempDir(), "proj-nested-abort")
		if err := os.MkdirAll(projectDir, 0755); err != nil {
			t.Fatalf("MkdirAll() error: %v", err)
		}
		pp := profile.NewProfile()
		pp.Mods = []string{"tools/tmux-ubuntu"}
		if err := pp.SaveTo(profile.ProjectPath(projectDir)); err != nil {
			t.Fatalf("SaveTo() error: %v", err)
		}

		stub := &stubRuntime{
			id:           "docker",
			name:         "Docker",
			imageDigests: map[string]string{}, // both base and project images missing
		}
		rt = stub
		promptReader = strings.NewReader("")

		cmd := &cobra.Command{}
		out, runErr := captureStdout(t, func() error {
			return runRun(cmd, []string{projectDir})
		})

		if !errors.Is(runErr, ErrAborted) {
			t.Fatalf("expected ErrAborted, got %v", runErr)
		}
		if got := strings.Count(out, "Aborted."); got != 1 {
			t.Errorf("expected 'Aborted.' once in output, got %d:\n%s", got, out)
		}
		if len(stub.buildCalls) != 0 {
			t.Errorf("expected no BuildImage calls on abort, got %v", stub.buildCalls)
		}
		if len(stub.runCalls) != 0 || len(stub.startCalls) != 0 || len(stub.attachCalls) != 0 {
			t.Errorf("expected no container creation/start/attach on abort, got run=%d start=%d attach=%d",
				len(stub.runCalls), len(stub.startCalls), len(stub.attachCalls))
		}
	})
}
