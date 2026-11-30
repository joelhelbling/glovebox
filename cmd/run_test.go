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

func TestShellStartupNoiseFiltering(t *testing.T) {
	// Verbatim docker diff outputs observed from real no-op first sessions across
	// ubuntu, alpine, and fedora for bash, zsh, and fish.
	cases := []struct {
		name      string
		workspace string
		changes   []string
	}{
		{
			name:      "bash ubuntu, alpine, and fedora verbatim no-op session",
			workspace: "/gb-i23-proj-8iek5qtx",
			changes: []string{
				"A /gb-i23-proj-8iek5qtx",
				"C /home",
				"C /home/dev",
				"A /home/dev/.bash_history",
			},
		},
		{
			name:      "zsh ubuntu verbatim no-op session",
			workspace: "/gb-i23-proj-8iek5qtx",
			changes: []string{
				"A /gb-i23-proj-8iek5qtx",
				"C /home",
				"C /home/dev",
				"A /home/dev/.zcompdump",
			},
		},
		{
			name:      "zsh alpine and fedora verbatim no-op session",
			workspace: "/gb-i23-r2-proj-q2x3d12h",
			changes: []string{
				"A /gb-i23-r2-proj-q2x3d12h",
			},
		},
		{
			name:      "fish ubuntu verbatim no-op session",
			workspace: "/gb-i23-proj-8iek5qtx",
			changes: []string{
				"A /gb-i23-proj-8iek5qtx",
				"C /home",
				"C /home/dev",
				"A /home/dev/.cache",
				"A /home/dev/.cache/fish",
				"A /home/dev/.cache/fish/generated_completions",
				"C /home/dev/.local",
				"A /home/dev/.local/share",
				"A /home/dev/.local/share/fish",
				"A /home/dev/.local/share/fish/fish_history",
			},
		},
		{
			name:      "fish alpine verbatim no-op session",
			workspace: "/gb-i23-r2-proj-q2x3d12h",
			changes: []string{
				"A /gb-i23-r2-proj-q2x3d12h",
				"C /tmp",
				"A /tmp/fish.dev",
				"A /tmp/fish.dev/fish_universal_variables.notifier",
				"C /home",
				"C /home/dev",
				"C /home/dev/.config",
				"C /home/dev/.config/fish",
				"A /home/dev/.config/fish/completions",
				"A /home/dev/.config/fish/conf.d",
				"A /home/dev/.config/fish/fish_variables",
				"A /home/dev/.config/fish/functions",
				"C /home/dev/.local",
				"A /home/dev/.local/share",
				"A /home/dev/.local/share/fish",
				"A /home/dev/.local/share/fish/fish_history",
			},
		},
		{
			name:      "fish fedora verbatim no-op session",
			workspace: "/gb-i23-r2-proj-q2x3d12h",
			changes: []string{
				"C /home",
				"C /home/dev",
				"C /home/dev/.config",
				"C /home/dev/.config/fish",
				"A /home/dev/.config/fish/conf.d",
				"A /home/dev/.config/fish/fish_variables",
				"A /home/dev/.config/fish/functions",
				"A /home/dev/.config/fish/completions",
				"C /home/dev/.local",
				"A /home/dev/.local/share",
				"A /home/dev/.local/share/fish",
				"A /home/dev/.local/share/fish/fish_history",
				"A /home/dev/.local/share/fish/generated_completions",
				"C /tmp",
				"A /tmp/fish.dev",
				"A /tmp/fish.dev/fish_universal_variables.notifier",
				"A /gb-i23-r2-proj-q2x3d12h",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := filterNoise(tc.changes, tc.workspace); len(got) != 0 {
				t.Errorf("filterNoise() = %v, want empty", got)
			}
			if got := summarizeChanges(tc.changes, tc.workspace); len(got) != 0 {
				t.Errorf("summarizeChanges() = %v, want nil/empty", got)
			}
		})
	}
}

func TestRealChangesStillReportedAlongsideShellNoise(t *testing.T) {
	t.Run("file added under /etc alongside fish startup noise", func(t *testing.T) {
		changes := []string{
			"A /demo-proj",
			"C /home",
			"C /home/dev",
			"C /home/dev/.local",
			"A /home/dev/.local/share",
			"A /home/dev/.local/share/fish",
			"A /home/dev/.local/share/fish/fish_history",
			"C /etc",
			"A /etc/myapp.conf",
		}
		summary := summarizeChanges(changes, "/demo-proj")
		if len(summary) == 0 {
			t.Fatal("expected /etc change to be reported, got empty summary")
		}
		found := false
		for _, s := range summary {
			if strings.Contains(s, "/etc/myapp.conf") {
				found = true
			}
		}
		if !found {
			t.Errorf("expected summary to mention /etc/myapp.conf, got %v", summary)
		}
	})

	t.Run("package install reported alongside apt/dpkg cache noise", func(t *testing.T) {
		changes := []string{
			"A /demo-proj",
			"C /var",
			"C /var/lib",
			"C /var/lib/dpkg",
			"C /var/lib/dpkg/status",
			"C /var/cache",
			"A /var/cache/apt/pkgcache.bin",
			"C /usr",
			"C /usr/bin",
			"A /usr/bin/jq",
		}
		summary := summarizeChanges(changes, "/demo-proj")
		found := false
		for _, s := range summary {
			if strings.Contains(s, "/usr/bin/jq") {
				found = true
			}
		}
		if !found {
			t.Errorf("expected /usr/bin/jq in summary, got %v", summary)
		}
	})

	t.Run("brew install reported as single package summary", func(t *testing.T) {
		changes := []string{
			"A /demo-proj",
			"C /home",
			"C /home/dev",
			"A /home/dev/.zcompdump",
			"A /home/linuxbrew/.linuxbrew/Cellar/ripgrep/14.1.0/bin/rg",
			"A /home/linuxbrew/.linuxbrew/Cellar/ripgrep/14.1.0/README.md",
		}
		summary := summarizeChanges(changes, "/demo-proj")
		want := []string{"brew install ripgrep"}
		if !reflect.DeepEqual(summary, want) {
			t.Errorf("summarizeChanges() = %v, want %v", summary, want)
		}
	})

	t.Run("user fish function and non-noise files under .local/share are preserved", func(t *testing.T) {
		changes := []string{
			"A /demo-proj",
			"C /home",
			"C /home/dev",
			"C /home/dev/.config",
			"C /home/dev/.config/fish",
			"A /home/dev/.config/fish/functions",
			"A /home/dev/.config/fish/functions/greet.fish",
			"C /home/dev/.local",
			"A /home/dev/.local/share",
			"A /home/dev/.local/share/fish",
			"A /home/dev/.local/share/fish/fish_history",
			"A /home/dev/.local/share/myapp",
			"A /home/dev/.local/share/myapp/data.db",
		}
		got := filterNoise(changes, "/demo-proj")
		var sawFunc, sawApp bool
		for _, c := range got {
			if c == "A /home/dev/.config/fish/functions/greet.fish" {
				sawFunc = true
			}
			if c == "A /home/dev/.local/share/myapp/data.db" {
				sawApp = true
			}
		}
		if !sawFunc {
			t.Errorf("expected user fish function to be preserved, got %v", got)
		}
		if !sawApp {
			t.Errorf("expected user file under .local/share/myapp to be preserved, got %v", got)
		}
	})

	t.Run("run --fresh does not prompt when container only has fish and zsh startup noise", func(t *testing.T) {
		resetRunGlobals(t)
		dir := setupProjectDirForRunTest(t)
		cName := docker.ContainerName(dir)
		wsPath := "/" + filepath.Base(dir)

		stub := &stubRuntime{
			id:           "docker",
			name:         "Docker",
			caps:         runtime.Capabilities{SupportsDiff: true},
			imageDigests: map[string]string{"glovebox:base": "sha256:base"},
			containerStates: map[string]*runtime.ContainerState{
				cName: {Exists: true, Running: false, ImageDigest: "sha256:base"},
			},
			diffs: map[string][]runtime.FileDiff{
				cName: {
					{ChangeType: "A", Path: wsPath},
					{ChangeType: "C", Path: "/home"},
					{ChangeType: "C", Path: "/home/dev"},
					{ChangeType: "A", Path: "/home/dev/.zcompdump"},
					{ChangeType: "A", Path: "/home/dev/.cache"},
					{ChangeType: "A", Path: "/home/dev/.cache/fish"},
					{ChangeType: "A", Path: "/home/dev/.cache/fish/generated_completions"},
					{ChangeType: "C", Path: "/home/dev/.local"},
					{ChangeType: "A", Path: "/home/dev/.local/share"},
					{ChangeType: "A", Path: "/home/dev/.local/share/fish"},
					{ChangeType: "A", Path: "/home/dev/.local/share/fish/fish_history"},
				},
			},
		}
		rt = stub
		runFresh = true
		promptReader = strings.NewReader("") // would fail with ErrAborted if prompted

		if err := runRun(nil, []string{dir}); err != nil {
			t.Fatalf("expected --fresh to recreate clean container without prompt, got %v", err)
		}
		if len(stub.removed) != 1 || len(stub.runCalls) != 1 {
			t.Errorf("expected remove + recreate, removed=%v runs=%d", stub.removed, len(stub.runCalls))
		}
	})

	t.Run("edited or added config.fish is never treated as noise", func(t *testing.T) {
		for _, changeType := range []string{"A", "C"} {
			changes := []string{
				"A /demo-proj",
				"C /home",
				"C /home/dev",
				"C /home/dev/.config",
				"C /home/dev/.config/fish",
				changeType + " /home/dev/.config/fish/config.fish",
				"A /home/dev/.local/share/fish/fish_history",
			}
			got := filterNoise(changes, "/demo-proj")
			if len(got) == 0 {
				t.Fatalf("changeType %s: expected config.fish change to be preserved, got empty", changeType)
			}
			found := false
			for _, c := range got {
				if c == changeType+" /home/dev/.config/fish/config.fish" {
					found = true
				}
			}
			if !found {
				t.Errorf("changeType %s: config.fish missing from filterNoise result: %v", changeType, got)
			}
			if summary := summarizeChanges(changes, "/demo-proj"); len(summary) == 0 {
				t.Errorf("changeType %s: expected non-empty summarizeChanges for config.fish", changeType)
			}
		}
	})

	t.Run("file under ~/.local/share/fish/vendor_completions.d is still reported", func(t *testing.T) {
		changes := []string{
			"A /demo-proj",
			"C /home",
			"C /home/dev",
			"C /home/dev/.local",
			"A /home/dev/.local/share",
			"A /home/dev/.local/share/fish",
			"A /home/dev/.local/share/fish/fish_history",
			"A /home/dev/.local/share/fish/vendor_completions.d",
			"A /home/dev/.local/share/fish/vendor_completions.d/uv.fish",
		}
		got := filterNoise(changes, "/demo-proj")
		found := false
		for _, c := range got {
			if c == "A /home/dev/.local/share/fish/vendor_completions.d/uv.fish" {
				found = true
			}
		}
		if !found {
			t.Errorf("expected vendor_completions.d/uv.fish to be preserved, got %v", got)
		}
	})

	t.Run("matching fish and zsh paths outside home directories are never filtered", func(t *testing.T) {
		changes := []string{
			"A /demo-proj",
			"A /srv/dotfiles",
			"A /srv/dotfiles/.config",
			"A /srv/dotfiles/.config/fish",
			"A /srv/dotfiles/.config/fish/config.fish",
			"A /srv/dotfiles/.config/fish/functions",
			"A /opt/x/.local/share/fish",
			"C /etc",
			"A /etc/zsh/.zcompdump",
		}
		got := filterNoise(changes, "/demo-proj")
		want := []string{
			"A /srv/dotfiles",
			"A /srv/dotfiles/.config",
			"A /srv/dotfiles/.config/fish",
			"A /srv/dotfiles/.config/fish/config.fish",
			"A /srv/dotfiles/.config/fish/functions",
			"A /opt/x/.local/share/fish",
			"C /etc",
			"A /etc/zsh/.zcompdump",
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("filterNoise() = %v, want %v", got, want)
		}
	})

	t.Run("deleted home fish directory and modified fish_variables are still reported", func(t *testing.T) {
		changes := []string{
			"A /demo-proj",
			"C /home",
			"C /home/dev",
			"C /home/dev/.config",
			"C /home/dev/.config/fish",
			"D /home/dev/.config/fish/functions",
			"C /home/dev/.config/fish/fish_variables",
		}
		got := filterNoise(changes, "/demo-proj")
		var sawDeletedDir, sawModifiedVars bool
		for _, c := range got {
			if c == "D /home/dev/.config/fish/functions" {
				sawDeletedDir = true
			}
			if c == "C /home/dev/.config/fish/fish_variables" {
				sawModifiedVars = true
			}
		}
		if !sawDeletedDir {
			t.Errorf("expected deleted functions dir to be preserved, got %v", got)
		}
		if !sawModifiedVars {
			t.Errorf("expected modified fish_variables to be preserved, got %v", got)
		}
	})

	t.Run("user-created directory whose only child is noisy is not collapsed", func(t *testing.T) {
		changes := []string{
			"A /demo-proj",
			"C /home",
			"C /home/dev",
			"A /home/dev/notes",
			"A /home/dev/notes/.todo.swp",
		}
		got := filterNoise(changes, "/demo-proj")
		want := []string{"A /home/dev/notes"}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("filterNoise() = %v, want %v", got, want)
		}
	})

	t.Run("deleted dotfile is reported in summarizeChanges", func(t *testing.T) {
		changes := []string{
			"A /demo-proj",
			"C /home",
			"C /home/dev",
			"A /home/dev/.bash_history",
			"D /home/dev/.bashrc",
		}
		summary := summarizeChanges(changes, "/demo-proj")
		want := []string{"deleted .bashrc"}
		if !reflect.DeepEqual(summary, want) {
			t.Errorf("summarizeChanges() = %v, want %v", summary, want)
		}
	})

	t.Run("fish mods pre-create skeleton config.fish before tools/mise appends to it", func(t *testing.T) {
		combos := [][]string{
			{"os/ubuntu", "shells/fish-ubuntu", "tools/mise"},
			{"os/alpine", "shells/fish-alpine", "tools/mise"},
			{"os/fedora", "shells/fish-fedora", "tools/mise"},
		}
		for _, mods := range combos {
			df, err := generator.GenerateBase(mods)
			if err != nil {
				t.Fatalf("GenerateBase(%v) error: %v", mods, err)
			}
			skelIdx := strings.Index(df, "[ ! -f /home/dev/.config/fish/config.fish ]")
			miseIdx := strings.Index(df, "mise activate fish | source")
			if skelIdx < 0 {
				t.Errorf("%v: expected non-clobbering config.fish skeleton in Dockerfile", mods)
			}
			if miseIdx < 0 {
				t.Errorf("%v: expected mise fish activation in Dockerfile", mods)
			}
			if skelIdx >= 0 && miseIdx >= 0 && skelIdx > miseIdx {
				t.Errorf("%v: expected config.fish skeleton before mise activation (skel=%d, mise=%d)", mods, skelIdx, miseIdx)
			}
		}
	})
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
