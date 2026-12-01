package cmd

import (
	"errors"
	"fmt"
	"github.com/joelhelbling/glovebox/internal/envfile"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/fatih/color"

	"github.com/joelhelbling/glovebox/internal/digest"
	"github.com/joelhelbling/glovebox/internal/docker"
	"github.com/joelhelbling/glovebox/internal/generator"
	"github.com/joelhelbling/glovebox/internal/mod"
	"github.com/joelhelbling/glovebox/internal/profile"
	"github.com/joelhelbling/glovebox/internal/runtime"
	"github.com/joelhelbling/glovebox/internal/ui"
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
	origEnv := runEnv
	origRT := rt
	origReader := promptReader
	origChatter := chatterToStderr
	runFresh = false
	runRM = false
	runYes = false
	runEnv = nil
	chatterToStderr = false
	t.Cleanup(func() {
		runFresh = origFresh
		runRM = origRM
		runYes = origYes
		runEnv = origEnv
		rt = origRT
		promptReader = origReader
		chatterToStderr = origChatter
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

// commandStubRuntime adds the optional runtime.CommandRunner capability to the shared stub so
// command-mode behavior can be tested without a container runtime.
type commandStubRuntime struct {
	*stubRuntime
	createErr error
	execErr   error
	runErr    error
	created   []runtime.RunConfig
	execNames []string
	execPaths []string
	execArgvs [][]string

	// execOutput is written to os.Stdout when ExecCommand runs, standing in for the container's
	// own output. It is written at call time so tests can capture it by swapping os.Stdout first.
	execOutput string

	// runOutput is written to os.Stdout when RunInteractive runs, for the same reason.
	runOutput string
}

type execCall struct {
	name          string
	workspacePath string
	argv          []string
}

func (s *commandStubRuntime) CreateDetached(cfg runtime.RunConfig) error {
	s.created = append(s.created, cfg)
	return s.createErr
}

func (s *commandStubRuntime) ExecCommand(name, workspacePath string, argv []string) error {
	s.execNames = append(s.execNames, name)
	s.execPaths = append(s.execPaths, workspacePath)
	s.execArgvs = append(s.execArgvs, argv)
	if s.execOutput != "" {
		fmt.Fprint(os.Stdout, s.execOutput)
	}
	return s.execErr
}

func (s *commandStubRuntime) RunInteractive(cfg runtime.RunConfig) error {
	s.runCalls = append(s.runCalls, cfg)
	if s.runOutput != "" {
		fmt.Fprint(os.Stdout, s.runOutput)
	}
	return s.runErr
}

// captureExitCode replaces exitFunc so a test can see the exit status glovebox would exit with.
func captureExitCode(t *testing.T) *int {
	t.Helper()
	orig := exitFunc
	code := -1
	exitFunc = func(c int) { code = c }
	t.Cleanup(func() { exitFunc = orig })
	return &code
}

// resetRunFlags clears runCmd's flags between test invocations and rebuilds its flag set.
// pflag only resets the recorded position of `--` when a FlagSet is created, so reusing runCmd's
// flag set for several Execute calls in one process makes ArgsLenAtDash report the *previous*
// invocation's value (and leaves Changed set, which trips runCmd's --fresh/--rm exclusivity).
// Rebuilding the flag set gives each invocation the same state a real `glovebox run` has.
func resetRunFlags(t *testing.T) {
	t.Helper()
	runFresh = false
	runRM = false
	runYes = false
	runCmd.ResetFlags()
	bindRunFlags()
	t.Cleanup(func() {
		runFresh = false
		runRM = false
		runYes = false
	})
}

// executeRunArgs drives the real `glovebox run` command through the real root command, so flags,
// `--`, ArgsLenAtDash and runCmd's own argument validator are exercised exactly as in real usage.
func executeRunArgs(t *testing.T, args ...string) error {
	t.Helper()

	resetRunFlags(t)
	rootCmd.SetArgs(append([]string{"run"}, args...))
	t.Cleanup(func() { rootCmd.SetArgs(nil) })
	return rootCmd.Execute()
}

// captureRunStreams swaps both os.Stdout and os.Stderr (and color.Output, which follows stdout)
// for pipes, runs fn, and returns what landed on each stream. The runtime's own stdio is not
// touched: a stub writes to os.Stdout at call time, exactly as the real runtime writes the
// container's output to the stdio it captured.
func captureRunStreams(t *testing.T, fn func() error) (string, string, error) {
	t.Helper()

	origStdout, origStderr := os.Stdout, os.Stderr
	origColorOutput := color.Output

	outR, outW, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe() error: %v", err)
	}
	errR, errW, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe() error: %v", err)
	}
	os.Stdout, os.Stderr = outW, errW
	color.Output = outW

	fnErr := fn()

	_ = outW.Close()
	_ = errW.Close()
	os.Stdout, os.Stderr = origStdout, origStderr
	color.Output = origColorOutput

	stdout, readErr := io.ReadAll(outR)
	if readErr != nil {
		t.Fatalf("reading captured stdout: %v", readErr)
	}
	stderr, readErr := io.ReadAll(errR)
	if readErr != nil {
		t.Fatalf("reading captured stderr: %v", readErr)
	}
	return string(stdout), string(stderr), fnErr
}

func TestSplitRunArgs(t *testing.T) {
	tests := []struct {
		name           string
		args           []string
		argsLenAtDash  int
		wantDir        string
		wantCommand    []string
		wantErrMessage string
	}{
		{
			name:          "no arguments keeps the interactive default",
			args:          nil,
			argsLenAtDash: -1,
			wantDir:       ".",
		},
		{
			name:          "single directory",
			args:          []string{"/home/user/app"},
			argsLenAtDash: -1,
			wantDir:       "/home/user/app",
		},
		{
			name:          "command only",
			args:          []string{"claude", "-c", "Do the thing"},
			argsLenAtDash: 0,
			wantDir:       ".",
			wantCommand:   []string{"claude", "-c", "Do the thing"},
		},
		{
			name:          "directory then command",
			args:          []string{"/home/user/app", "ls", "-la"},
			argsLenAtDash: 1,
			wantDir:       "/home/user/app",
			wantCommand:   []string{"ls", "-la"},
		},
		{
			name:           "bare terminator has no command",
			args:           nil,
			argsLenAtDash:  0,
			wantErrMessage: "no command given after --",
		},
		{
			name:           "more than one directory before the terminator",
			args:           []string{"/a", "/b", "make"},
			argsLenAtDash:  2,
			wantErrMessage: "at most one directory",
		},
		{
			name:           "two directories without a terminator",
			args:           []string{"/a", "/b"},
			argsLenAtDash:  -1,
			wantErrMessage: "at most one directory",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir, command, err := splitRunArgs(tt.args, tt.argsLenAtDash)
			if tt.wantErrMessage != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErrMessage) {
					t.Fatalf("expected error containing %q, got %v", tt.wantErrMessage, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if dir != tt.wantDir {
				t.Errorf("dir = %q, want %q", dir, tt.wantDir)
			}
			if strings.Join(command, "\x00") != strings.Join(tt.wantCommand, "\x00") {
				t.Errorf("command = %q, want %q", command, tt.wantCommand)
			}
		})
	}
}

func TestRunCommandFlagParsing(t *testing.T) {
	// Glovebox's own flags must be parsed before `--`, and everything after it must reach the
	// container untouched - including options that look like glovebox flags. Captured from the real
	// runCmd, with only its RunE swapped for a recorder.
	resetRunGlobals(t)
	resetRunFlags(t)
	origRunE := runCmd.RunE
	t.Cleanup(func() { runCmd.RunE = origRunE })

	var dash int
	var got []string
	runCmd.RunE = func(c *cobra.Command, args []string) error {
		dash = c.ArgsLenAtDash()
		got = args
		return nil
	}
	// cobra's Execute always runs from the root command, so the arguments go on rootCmd.
	rootCmd.SetArgs([]string{"run", "--fresh", "/home/user/app", "--", "claude", "-c", "Do the thing", "--fresh"})
	t.Cleanup(func() { rootCmd.SetArgs(nil) })

	if err := rootCmd.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}

	dir, command, err := splitRunArgs(got, dash)
	if err != nil {
		t.Fatalf("splitRunArgs: %v", err)
	}
	if dir != "/home/user/app" {
		t.Errorf("dir = %q, want /home/user/app", dir)
	}
	want := []string{"claude", "-c", "Do the thing", "--fresh"}
	if strings.Join(command, "\x00") != strings.Join(want, "\x00") {
		t.Errorf("command = %q, want %q", command, want)
	}
}

func TestRunCommandMode(t *testing.T) {
	newStub := func(dir string, state *runtime.ContainerState) *commandStubRuntime {
		return &commandStubRuntime{stubRuntime: &stubRuntime{
			id:           "docker",
			name:         "Docker",
			caps:         runtime.Capabilities{SupportsDiff: true},
			imageDigests: map[string]string{"glovebox:base": "sha256:base"},
			containerStates: map[string]*runtime.ContainerState{
				docker.ContainerName(dir): state,
			},
			diffs: map[string][]runtime.FileDiff{docker.ContainerName(dir): {{ChangeType: "A", Path: "/home/dev/.vimrc"}}},
		}}
	}

	t.Run("command in a new container creates it detached and execs the command", func(t *testing.T) {
		resetRunGlobals(t)
		code := captureExitCode(t)
		dir := setupProjectDirForRunTest(t)
		cName := docker.ContainerName(dir)
		stub := newStub(dir, &runtime.ContainerState{Exists: false})
		rt = stub

		if err := executeRunArgs(t, dir, "--", "claude", "-c", "Do the thing"); err != nil {
			t.Fatalf("runRun: %v", err)
		}

		if len(stub.created) != 1 {
			t.Fatalf("expected one CreateDetached call, got %d", len(stub.created))
		}
		cfg := stub.created[0]
		if cfg.ContainerName != cName || cfg.HostPath != dir || cfg.ImageName != "glovebox:base" {
			t.Errorf("unexpected create config: %+v", cfg)
		}
		if cfg.WorkspacePath != "/"+filepath.Base(dir) {
			t.Errorf("WorkspacePath = %q", cfg.WorkspacePath)
		}
		if len(stub.execArgvs) != 1 {
			t.Fatalf("expected one ExecCommand call, got %d", len(stub.execArgvs))
		}
		want := []string{"claude", "-c", "Do the thing"}
		if strings.Join(stub.execArgvs[0], "\x00") != strings.Join(want, "\x00") {
			t.Errorf("argv = %q, want %q", stub.execArgvs[0], want)
		}
		if stub.execPaths[0] != "/"+filepath.Base(dir) {
			t.Errorf("workspace path = %q", stub.execPaths[0])
		}
		if len(stub.runCalls) != 0 {
			t.Errorf("the container must not be created by running the command as its init process: %+v", stub.runCalls)
		}
		if len(stub.attachCalls) != 0 {
			t.Errorf("command mode must not attach a shell, got %v", stub.attachCalls)
		}
		if len(stub.diffCalls) == 0 {
			t.Error("expected the post-exit change summary to run after the command")
		}
		if *code != -1 {
			t.Errorf("expected no exit call for a successful command, got code %d", *code)
		}
	})

	t.Run("command in a running container execs into it without attaching", func(t *testing.T) {
		resetRunGlobals(t)
		code := captureExitCode(t)
		dir := setupProjectDirForRunTest(t)
		stub := newStub(dir, &runtime.ContainerState{Exists: true, Running: true, ImageDigest: "sha256:base"})
		rt = stub

		if err := executeRunArgs(t, dir, "--", "make", "test"); err != nil {
			t.Fatalf("runRun: %v", err)
		}

		if len(stub.created) != 0 {
			t.Errorf("must not recreate a running container, created=%d", len(stub.created))
		}
		if len(stub.execArgvs) != 1 || strings.Join(stub.execArgvs[0], " ") != "make test" {
			t.Errorf("expected exec of make test, got %q", stub.execArgvs)
		}
		if len(stub.startCalls) != 0 || len(stub.attachCalls) != 0 {
			t.Errorf("must not start or attach, got start=%v attach=%v", stub.startCalls, stub.attachCalls)
		}
		if *code != -1 {
			t.Errorf("unexpected exit code %d", *code)
		}
	})

	t.Run("command exit status becomes glovebox exit status after the change summary", func(t *testing.T) {
		resetRunGlobals(t)
		code := captureExitCode(t)
		dir := setupProjectDirForRunTest(t)
		stub := newStub(dir, &runtime.ContainerState{Exists: true, ImageDigest: "sha256:base"})
		stub.execErr = &runtime.CommandExitError{Args: []string{"make", "test"}, Code: 7}
		rt = stub

		if err := executeRunArgs(t, dir, "--", "make", "test"); err != nil {
			t.Fatalf("runRun: %v", err)
		}
		if *code != 7 {
			t.Errorf("exit code = %d, want 7", *code)
		}
		if len(stub.diffCalls) == 0 {
			t.Error("a failed command should still report the changes it made")
		}
	})

	t.Run("runtime failure is returned as an error, not an exit status", func(t *testing.T) {
		resetRunGlobals(t)
		code := captureExitCode(t)
		dir := setupProjectDirForRunTest(t)
		stub := newStub(dir, &runtime.ContainerState{Exists: true, ImageDigest: "sha256:base"})
		stub.execErr = errors.New("docker daemon unreachable")
		rt = stub

		err := executeRunArgs(t, dir, "--", "make", "test")
		if err == nil || !strings.Contains(err.Error(), "unreachable") {
			t.Fatalf("expected the runtime error, got %v", err)
		}
		if *code != -1 {
			t.Errorf("must not exit with a status for a runtime failure, got %d", *code)
		}
	})

	t.Run("existing container that cannot host a command suggests --fresh or --rm", func(t *testing.T) {
		resetRunGlobals(t)
		dir := setupProjectDirForRunTest(t)
		stub := newStub(dir, &runtime.ContainerState{Exists: true, ImageDigest: "sha256:base"})
		stub.execErr = fmt.Errorf("%w: Apple Containers needs an attached session", runtime.ErrContainerNotRunnable)
		rt = stub

		err := executeRunArgs(t, dir, "--", "make")
		if err == nil || !strings.Contains(err.Error(), "--fresh") || !strings.Contains(err.Error(), "--rm") {
			t.Fatalf("expected guidance about --fresh/--rm, got %v", err)
		}
	})

	t.Run("--fresh with a command recreates the container and runs it", func(t *testing.T) {
		resetRunGlobals(t)
		dir := setupProjectDirForRunTest(t)
		cName := docker.ContainerName(dir)
		stub := newStub(dir, &runtime.ContainerState{Exists: true, ImageDigest: "sha256:base"})
		rt = stub

		if err := executeRunArgs(t, dir, "--fresh", "-y", "--", "make", "test"); err != nil {
			t.Fatalf("runRun: %v", err)
		}
		if len(stub.removed) != 1 || stub.removed[0] != cName {
			t.Errorf("expected the container to be removed first, got %v", stub.removed)
		}
		if len(stub.created) != 1 || len(stub.execArgvs) != 1 {
			t.Errorf("expected a fresh container created for the command, created=%d exec=%q", len(stub.created), stub.execArgvs)
		}
	})

	t.Run("--rm runs the command as the ephemeral container's init process", func(t *testing.T) {
		resetRunGlobals(t)
		code := captureExitCode(t)
		dir := setupProjectDirForRunTest(t)
		stub := newStub(dir, &runtime.ContainerState{Exists: false})
		stub.runErr = &runtime.CommandExitError{Args: []string{"make"}, Code: 2}
		rt = stub

		if err := executeRunArgs(t, dir, "--rm", "--", "make"); err != nil {
			t.Fatalf("runRun: %v", err)
		}
		if len(stub.runCalls) != 1 {
			t.Fatalf("expected one RunInteractive call, got %d", len(stub.runCalls))
		}
		cfg := stub.runCalls[0]
		if !cfg.Remove {
			t.Error("--rm must create an ephemeral container")
		}
		want := []string{"make"}
		if strings.Join(cfg.Command, " ") != "make" {
			t.Errorf("Command = %q, want %q", cfg.Command, want)
		}
		if len(stub.created) != 0 || len(stub.execArgvs) != 0 {
			t.Error("--rm should run the command directly, without a detached create/exec round trip")
		}
		if len(stub.diffCalls) != 0 {
			t.Errorf("--rm removes the container, so there is nothing to diff, got %v", stub.diffCalls)
		}
		if *code != 2 {
			t.Errorf("exit code = %d, want 2", *code)
		}
	})

	t.Run("runtime without CreateDetached runs the command as the init process", func(t *testing.T) {
		resetRunGlobals(t)
		dir := setupProjectDirForRunTest(t)
		stub := newStub(dir, &runtime.ContainerState{Exists: false})
		stub.createErr = fmt.Errorf("%w: cannot create a container without running it", runtime.ErrNotSupported)
		rt = stub

		if err := executeRunArgs(t, dir, "--", "make", "test"); err != nil {
			t.Fatalf("runRun: %v", err)
		}
		if len(stub.created) != 1 {
			t.Errorf("expected CreateDetached to be attempted, got %d", len(stub.created))
		}
		if len(stub.runCalls) != 1 {
			t.Fatalf("expected the init-process fallback, got runCalls=%d", len(stub.runCalls))
		}
		if strings.Join(stub.runCalls[0].Command, " ") != "make test" {
			t.Errorf("Command = %q", stub.runCalls[0].Command)
		}
	})

	t.Run("runtime without command support says so", func(t *testing.T) {
		resetRunGlobals(t)
		dir := setupProjectDirForRunTest(t)
		plain := &stubRuntime{
			id:              "apple",
			name:            "Apple Containers",
			imageDigests:    map[string]string{"glovebox:base": "sha256:base"},
			containerStates: map[string]*runtime.ContainerState{docker.ContainerName(dir): {Exists: true, ImageDigest: "sha256:base"}},
		}
		rt = plain

		err := executeRunArgs(t, dir, "--", "make")
		if err == nil || !strings.Contains(err.Error(), "cannot run a command in an existing container") {
			t.Fatalf("expected an unsupported-runtime error, got %v", err)
		}
		if len(plain.runCalls) != 0 {
			t.Errorf("must not run anything, got %+v", plain.runCalls)
		}
	})

	t.Run("--fresh with a command still refuses to remove a running container", func(t *testing.T) {
		resetRunGlobals(t)
		code := captureExitCode(t)
		dir := setupProjectDirForRunTest(t)
		stub := newStub(dir, &runtime.ContainerState{Exists: true, Running: true, ImageDigest: "sha256:base"})
		rt = stub

		err := executeRunArgs(t, dir, "--fresh", "-y", "--", "make", "test")
		if err == nil || !strings.Contains(err.Error(), "currently running") {
			t.Fatalf("expected the running container error, got %v", err)
		}
		if len(stub.removed) != 0 || len(stub.execArgvs) != 0 {
			t.Errorf("must not touch a running container, removed=%v exec=%q", stub.removed, stub.execArgvs)
		}
		if *code != -1 {
			t.Errorf("unexpected exit code %d", *code)
		}
	})

	t.Run("terminator without a command is an error", func(t *testing.T) {
		resetRunGlobals(t)
		dir := setupProjectDirForRunTest(t)
		stub := newStub(dir, &runtime.ContainerState{Exists: false})
		rt = stub

		err := executeRunArgs(t, dir, "--")
		if err == nil || !strings.Contains(err.Error(), "no command given after --") {
			t.Fatalf("expected a missing command error, got %v", err)
		}
		if len(stub.created) != 0 || len(stub.runCalls) != 0 {
			t.Errorf("nothing should have run, created=%d run=%d", len(stub.created), len(stub.runCalls))
		}
	})

	t.Run("without a terminator the interactive session is unchanged", func(t *testing.T) {
		resetRunGlobals(t)
		dir := setupProjectDirForRunTest(t)
		stub := newStub(dir, &runtime.ContainerState{Exists: false})
		rt = stub

		if err := executeRunArgs(t, dir); err != nil {
			t.Fatalf("runRun: %v", err)
		}
		if len(stub.runCalls) != 1 {
			t.Fatalf("expected the interactive create path, got runCalls=%d created=%d", len(stub.runCalls), len(stub.created))
		}
		if len(stub.runCalls[0].Command) != 0 {
			t.Errorf("interactive run must not carry a command: %q", stub.runCalls[0].Command)
		}
	})
}

// newCommandStubForRunTest builds a command-capable stub for a project directory: base image
// present, the project container in the given state, and one uncommitted change to summarize.
func newCommandStubForRunTest(dir string, state *runtime.ContainerState) *commandStubRuntime {
	return &commandStubRuntime{stubRuntime: &stubRuntime{
		id:           "docker",
		name:         "Docker",
		caps:         runtime.Capabilities{SupportsDiff: true},
		imageDigests: map[string]string{"glovebox:base": "sha256:base"},
		containerStates: map[string]*runtime.ContainerState{
			docker.ContainerName(dir): state,
		},
		diffs: map[string][]runtime.FileDiff{docker.ContainerName(dir): {{ChangeType: "A", Path: "/home/dev/.vimrc"}}},
	}}
}

// TestRunCommandModeStreams verifies that in command mode (everything after --) stdout carries
// only the command's own output: every piece of glovebox chatter is routed to stderr.
func TestRunCommandModeStreams(t *testing.T) {
	const payload = "1\n2\n3\n"

	t.Run("stdout is exactly the command output; banner and summary land on stderr", func(t *testing.T) {
		resetRunGlobals(t)
		captureExitCode(t)
		dir := setupProjectDirForRunTest(t)
		stub := newCommandStubForRunTest(dir, &runtime.ContainerState{Exists: false})
		stub.execOutput = payload
		rt = stub

		stdout, stderr, err := captureRunStreams(t, func() error {
			return executeRunArgs(t, dir, "--", "wc", "-l")
		})
		if err != nil {
			t.Fatalf("run: %v\nstdout:\n%s\nstderr:\n%s", err, stdout, stderr)
		}
		if stdout != payload {
			t.Errorf("stdout = %q, want exactly %q (glovebox chatter must not reach stdout)", stdout, payload)
		}
		for _, want := range []string{"Workspace", "Image", "Session ended"} {
			if !strings.Contains(stderr, want) {
				t.Errorf("expected stderr to contain %q, got:\n%s", want, stderr)
			}
		}
	})

	t.Run("drift warnings and build chatter also go to stderr in command mode", func(t *testing.T) {
		resetRunGlobals(t)
		captureExitCode(t)
		dir := setupProjectDirForRunTest(t)
		stub := newCommandStubForRunTest(dir, &runtime.ContainerState{Exists: true, ImageDigest: "sha256:old"})
		stub.execOutput = payload
		rt = stub

		stdout, stderr, err := captureRunStreams(t, func() error {
			return executeRunArgs(t, dir, "--", "wc", "-l")
		})
		if err != nil {
			t.Fatalf("run: %v\nstderr:\n%s", err, stderr)
		}
		if stdout != payload {
			t.Errorf("stdout = %q, want exactly %q", stdout, payload)
		}
		if !strings.Contains(stderr, "older version") {
			t.Errorf("expected the stale-container warning on stderr, got:\n%s", stderr)
		}
	})

	t.Run("ephemeral --rm command mode keeps stdout clean as well", func(t *testing.T) {
		resetRunGlobals(t)
		captureExitCode(t)
		dir := setupProjectDirForRunTest(t)
		stub := newCommandStubForRunTest(dir, &runtime.ContainerState{Exists: false})
		stub.runOutput = payload
		rt = stub

		stdout, stderr, err := captureRunStreams(t, func() error {
			return executeRunArgs(t, "--rm", dir, "--", "wc", "-l")
		})
		if err != nil {
			t.Fatalf("run: %v\nstderr:\n%s", err, stderr)
		}
		if stdout != payload {
			t.Errorf("stdout = %q, want exactly %q", stdout, payload)
		}
		if !strings.Contains(stderr, "Workspace") {
			t.Errorf("expected the banner on stderr, got:\n%s", stderr)
		}
	})

	t.Run("the interactive session still prints its banner and summary on stdout", func(t *testing.T) {
		resetRunGlobals(t)
		dir := setupProjectDirForRunTest(t)
		stub := newCommandStubForRunTest(dir, &runtime.ContainerState{Exists: false})
		stub.runOutput = payload
		rt = stub

		stdout, stderr, err := captureRunStreams(t, func() error {
			return executeRunArgs(t, dir)
		})
		if err != nil {
			t.Fatalf("run: %v\nstdout:\n%s\nstderr:\n%s", err, stdout, stderr)
		}
		for _, want := range []string{"Workspace", "Image"} {
			if !strings.Contains(stdout, want) {
				t.Errorf("expected the banner on stdout, got stdout:\n%s", stdout)
			}
		}
		if strings.Contains(stderr, "Workspace") {
			t.Errorf("interactive chatter must not move to stderr, got stderr:\n%s", stderr)
		}
	})
}

// TestRunFreshWithCommand checks that --fresh never reads the confirmation from the stdin a
// command needs.
func TestRunFreshWithCommand(t *testing.T) {
	t.Run("command mode without -y and a non-terminal stdin errors instead of prompting", func(t *testing.T) {
		resetRunGlobals(t)
		dir := setupProjectDirForRunTest(t)
		stub := newCommandStubForRunTest(dir, &runtime.ContainerState{Exists: true, ImageDigest: "sha256:base"})
		rt = stub

		// Simulate a piped stdin: `echo ... | glovebox run --fresh -- make test`.
		origStdin := os.Stdin
		_, writeEnd, err := os.Pipe()
		if err != nil {
			t.Fatalf("os.Pipe() error: %v", err)
		}
		os.Stdin = writeEnd // read end unused; either way stdin is not a terminal
		t.Cleanup(func() {
			os.Stdin = origStdin
			_ = writeEnd.Close()
		})

		err = executeRunArgs(t, dir, "--fresh", "--", "make", "test")
		if err == nil || !strings.Contains(err.Error(), "--fresh with a command needs -y/--yes") {
			t.Fatalf("expected the --fresh needs -y error, got %v", err)
		}
		if len(stub.removed) != 0 || len(stub.execArgvs) != 0 {
			t.Errorf("nothing may be removed or run, removed=%v exec=%q", stub.removed, stub.execArgvs)
		}
	})

	t.Run("command mode with -y proceeds", func(t *testing.T) {
		resetRunGlobals(t)
		dir := setupProjectDirForRunTest(t)
		cName := docker.ContainerName(dir)
		stub := newCommandStubForRunTest(dir, &runtime.ContainerState{Exists: true, ImageDigest: "sha256:base"})
		rt = stub

		if err := executeRunArgs(t, dir, "--fresh", "-y", "--", "make", "test"); err != nil {
			t.Fatalf("run: %v", err)
		}
		if len(stub.removed) != 1 || stub.removed[0] != cName || len(stub.execArgvs) != 1 {
			t.Errorf("expected remove of %s then exec, removed=%v exec=%q", cName, stub.removed, stub.execArgvs)
		}
	})

	t.Run("the interactive --fresh prompt is unchanged without a command", func(t *testing.T) {
		resetRunGlobals(t)
		dir := setupProjectDirForRunTest(t)
		stub := newCommandStubForRunTest(dir, &runtime.ContainerState{Exists: true, ImageDigest: "sha256:base"})
		rt = stub
		promptReader = strings.NewReader("n\n")

		err := executeRunArgs(t, dir, "--fresh")
		if !errors.Is(err, ErrAborted) {
			t.Fatalf("expected ErrAborted from the interactive --fresh prompt, got %v", err)
		}
		if len(stub.removed) != 0 {
			t.Errorf("must not remove on decline, removed=%v", stub.removed)
		}
	})
}

// TestRunArgsValidation checks both argument-error texts through the real CLI: cobra's own wording
// must survive for the interactive form, and the command-mode rule must report the directories
// given before `--`.
func TestRunArgsValidation(t *testing.T) {
	t.Run("too many directories without -- keeps cobra's message", func(t *testing.T) {
		resetRunGlobals(t)
		dir := setupProjectDirForRunTest(t)
		rt = newCommandStubForRunTest(dir, &runtime.ContainerState{Exists: false})

		err := executeRunArgs(t, dir, "another-dir")
		want := "accepts at most 1 arg(s), received 2"
		if err == nil || err.Error() != want {
			t.Fatalf("error = %v, want %q", err, want)
		}
	})

	t.Run("too many directories before -- reports the run-specific message", func(t *testing.T) {
		resetRunGlobals(t)
		dir := setupProjectDirForRunTest(t)
		rt = newCommandStubForRunTest(dir, &runtime.ContainerState{Exists: false})

		err := executeRunArgs(t, dir, "another-dir", "--", "make")
		if err == nil || !strings.Contains(err.Error(), "at most one directory before --") {
			t.Fatalf("expected the before--- error, got %v", err)
		}
		if !strings.Contains(err.Error(), dir) || !strings.Contains(err.Error(), "another-dir") {
			t.Errorf("error should name the offending directories, got %v", err)
		}
	})

	t.Run("one directory plus a command is accepted", func(t *testing.T) {
		resetRunGlobals(t)
		dir := setupProjectDirForRunTest(t)
		stub := newCommandStubForRunTest(dir, &runtime.ContainerState{Exists: true, ImageDigest: "sha256:base"})
		rt = stub

		if err := executeRunArgs(t, dir, "--", "make"); err != nil {
			t.Fatalf("run: %v", err)
		}
		if len(stub.execArgvs) != 1 || strings.Join(stub.execArgvs[0], " ") != "make" {
			t.Errorf("expected exec of make, got %q", stub.execArgvs)
		}
	})
}

// setupProjectProfileForRunTest writes a project profile into dir and returns the image name
// glovebox will build for it.
func setupProjectProfileForRunTest(t *testing.T, dir string, mods []string) string {
	t.Helper()
	pp := profile.NewProfile()
	pp.Mods = mods
	if err := pp.SaveTo(profile.ProjectPath(dir)); err != nil {
		t.Fatalf("saving project profile: %v", err)
	}
	return profile.GenerateImageName(dir)
}

// TestRunAutoBuildStreamPurity checks that images glovebox builds on a run's behalf never write
// into the stdout that a `--` command owns: the auto-build chatter lands on stderr, byte for byte.
func TestRunAutoBuildStreamPurity(t *testing.T) {
	const payload = "hello\n"

	// The lines 'glovebox build' prints while generating a Dockerfile and building an image.
	t.Run("an auto-built project image leaves stdout as exactly the command output", func(t *testing.T) {
		resetRunGlobals(t)
		captureExitCode(t)
		dir := setupProjectDirForRunTest(t)
		imageName := setupProjectProfileForRunTest(t, dir, []string{"os/ubuntu", "tools/tmux-ubuntu"})

		stub := newCommandStubForRunTest(dir, &runtime.ContainerState{Exists: false})
		stub.afterBuildDigest = map[string]string{imageName: "sha256:project-built"}
		stub.execOutput = payload
		rt = stub

		stdout, stderr, err := captureRunStreams(t, func() error {
			return executeRunArgs(t, dir, "--", "cat", "out")
		})
		if err != nil {
			t.Fatalf("run: %v\nstdout:\n%s\nstderr:\n%s", err, stdout, stderr)
		}
		if stdout != payload {
			t.Errorf("stdout = %q, want exactly %q (auto-build chatter must not reach stdout)", stdout, payload)
		}
		for _, want := range []string{
			"Project image " + imageName + " not found. Building...",
			"Generated Dockerfile",
			"Building image " + imageName,
			"Image " + imageName + " built successfully",
		} {
			if !strings.Contains(stderr, want) {
				t.Errorf("expected stderr to contain %q, got:\n%s", want, stderr)
			}
		}
		if strings.Contains(stdout, "Dockerfile") || strings.Contains(stdout, "Building image") {
			t.Errorf("build chatter leaked to stdout:\n%s", stdout)
		}
		if len(stub.buildCalls) != 1 || stub.buildCalls[0] != imageName {
			t.Errorf("expected the project image to be built once, got %v", stub.buildCalls)
		}
	})

	t.Run("an auto-built base image is kept off stdout as well", func(t *testing.T) {
		resetRunGlobals(t)
		captureExitCode(t)
		dir := setupProjectDirForRunTest(t)
		imageName := setupProjectProfileForRunTest(t, dir, []string{"os/ubuntu", "tools/tmux-ubuntu"})

		stub := newCommandStubForRunTest(dir, &runtime.ContainerState{Exists: false})
		stub.imageDigests = map[string]string{} // no base image and no project image yet
		stub.afterBuildDigest = map[string]string{
			"glovebox:base": "sha256:base-built",
			imageName:       "sha256:project-built",
		}
		stub.execOutput = payload
		rt = stub

		stdout, stderr, err := captureRunStreams(t, func() error {
			return executeRunArgs(t, dir, "--", "cat", "out")
		})
		if err != nil {
			t.Fatalf("run: %v\nstdout:\n%s\nstderr:\n%s", err, stdout, stderr)
		}
		if stdout != payload {
			t.Errorf("stdout = %q, want exactly %q", stdout, payload)
		}
		for _, want := range []string{
			"Base image not found. Building glovebox:base first...",
			"Building image glovebox:base",
			"Image glovebox:base built successfully",
			"Building image " + imageName,
			"Image " + imageName + " built successfully",
		} {
			if !strings.Contains(stderr, want) {
				t.Errorf("expected stderr to contain %q, got:\n%s", want, stderr)
			}
		}
		if stdout != payload {
			t.Errorf("stdout must stay exactly the command output, got:\n%s", stdout)
		}
		if len(stub.buildCalls) != 2 || stub.buildCalls[0] != "glovebox:base" || stub.buildCalls[1] != imageName {
			t.Errorf("expected base then project image builds, got %v", stub.buildCalls)
		}
	})
}

// TestRunBaseProfileHandoffWithCommand checks that a missing base profile never turns into a
// prompt that eats the stdin a `--` command needs.
func TestRunBaseProfileHandoffWithCommand(t *testing.T) {
	// setupEmptyHomeProjectDir returns a project directory with no project profile and a HOME with
	// no ~/.glovebox/profile.yaml, the state where 'glovebox run' would offer to run init.
	setupEmptyHomeProjectDir := func(t *testing.T) string {
		t.Helper()
		t.Setenv("HOME", t.TempDir())
		dir := filepath.Join(t.TempDir(), "demo-proj")
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
		return dir
	}

	t.Run("command mode with a piped stdin errors, prompts nothing and consumes nothing", func(t *testing.T) {
		resetRunGlobals(t)
		captureExitCode(t)
		dir := setupEmptyHomeProjectDir(t)

		stub := newCommandStubForRunTest(dir, &runtime.ContainerState{Exists: false})
		stub.imageDigests = map[string]string{} // no base image either
		rt = stub

		// Simulate `printf "DATA1\nDATA2\n" | glovebox run -- cat`.
		readEnd, writeEnd, err := os.Pipe()
		if err != nil {
			t.Fatalf("os.Pipe() error: %v", err)
		}
		if _, err := writeEnd.WriteString("DATA1\nDATA2\n"); err != nil {
			t.Fatalf("writing piped stdin: %v", err)
		}
		origStdin := os.Stdin
		os.Stdin = readEnd
		promptReader = readEnd
		t.Cleanup(func() {
			os.Stdin = origStdin
			_ = readEnd.Close()
		})

		stdout, stderr, runErr := captureRunStreams(t, func() error {
			return executeRunArgs(t, dir, "--", "cat")
		})
		_ = writeEnd.Close()
		leftover, readErr := io.ReadAll(readEnd)
		if readErr != nil {
			t.Fatalf("reading leftover stdin: %v", readErr)
		}

		if runErr == nil {
			t.Fatalf("expected an error, got nil\nstdout:\n%s\nstderr:\n%s", stdout, stderr)
		}
		if !strings.Contains(runErr.Error(), "glovebox init --base") || !strings.Contains(runErr.Error(), "command owns stdin") {
			t.Errorf("error = %v, want the init --base guidance and the stdin explanation", runErr)
		}
		if !runCmd.SilenceUsage {
			t.Error("expected SilenceUsage to be set when a command owns stdin")
		}
		if string(leftover) != "DATA1\nDATA2\n" {
			t.Errorf("piped stdin was consumed, leftover = %q", string(leftover))
		}
		if strings.Contains(stderr, "No glovebox base profile found") || strings.Contains(stderr, "[Y/n]") {
			t.Errorf("nothing should have been prompted, stderr:\n%s", stderr)
		}
		if stdout != "" {
			t.Errorf("stdout = %q, want nothing but the command's own output (the command never ran)", stdout)
		}
		if len(stub.buildCalls) != 0 || len(stub.runCalls) != 0 || len(stub.execNames) != 0 {
			t.Errorf("nothing should have been built or run, builds=%v runs=%d execs=%v", stub.buildCalls, len(stub.runCalls), stub.execNames)
		}
	})

	t.Run("the interactive session still offers to run init --base", func(t *testing.T) {
		for _, input := range []string{"n\n", ""} {
			resetRunGlobals(t)
			dir := setupEmptyHomeProjectDir(t)

			stub := newCommandStubForRunTest(dir, &runtime.ContainerState{Exists: false})
			stub.imageDigests = map[string]string{}
			rt = stub
			promptReader = strings.NewReader(input)

			stdout, stderr, runErr := captureRunStreams(t, func() error {
				return executeRunArgs(t, dir)
			})

			if runErr == nil || !strings.Contains(runErr.Error(), "glovebox init --base") {
				t.Fatalf("expected the init --base error for input %q, got %v", input, runErr)
			}
			if !strings.Contains(stdout, "No glovebox base profile found") || !strings.Contains(stdout, "[Y/n]") {
				t.Errorf("expected the prompt on stdout for input %q, got stdout:\n%s\nstderr:\n%s", input, stdout, stderr)
			}
			if strings.Contains(stderr, "No glovebox base profile found") {
				t.Errorf("interactive prompt must stay on stdout, stderr:\n%s", stderr)
			}
			if len(stub.buildCalls) != 0 {
				t.Errorf("no image should be built after a declined prompt, got %v", stub.buildCalls)
			}
		}
	})
}

// TestRunCommandModeBlocksBuildConfirmations drives the whole path: a `glovebox run -- <command>`
// that has to build an image whose Dockerfile was edited by hand must refuse to ask, and must
// leave the command's piped stdin untouched.
func TestRunCommandModeBlocksBuildConfirmations(t *testing.T) {
	t.Run("a hand-edited project Dockerfile errors instead of consuming the command's stdin", func(t *testing.T) {
		resetRunGlobals(t)
		captureExitCode(t)
		dir := setupProjectDirForRunTest(t)
		imageName := setupProjectProfileForRunTest(t, dir, []string{"os/ubuntu", "tools/tmux-ubuntu"})

		// Record the digest of the Dockerfile glovebox would generate, then edit the file by hand.
		pp, err := profile.LoadProject(dir)
		if err != nil {
			t.Fatal(err)
		}
		content, err := generator.GenerateProject(pp.Mods, []string{"os/ubuntu"})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(pp.DockerfilePath(), []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
		pp.UpdateBuildInfo(digest.Calculate(content))
		pp.Build.ImageName = imageName
		if err := pp.Save(); err != nil {
			t.Fatal(err)
		}
		edited := content + "\n# hand edit\n"
		if err := os.WriteFile(pp.DockerfilePath(), []byte(edited), 0644); err != nil {
			t.Fatal(err)
		}

		stub := newCommandStubForRunTest(dir, &runtime.ContainerState{Exists: false})
		stub.imageDigests = map[string]string{} // neither the base nor the project image exists yet
		stub.afterBuildDigest = map[string]string{"glovebox:base": "sha256:base-built"}
		rt = stub
		leftover := pipeStdinForTest(t, pipedCommandInput)

		stdout, stderr, runErr := captureRunStreams(t, func() error {
			return executeRunArgs(t, dir, "--", "cat")
		})

		if !errors.Is(runErr, errStdinOwnedByCommand) {
			t.Fatalf("error = %v, want the stdin-owned-by-command error\nstdout:\n%s\nstderr:\n%s", runErr, stdout, stderr)
		}
		if !strings.Contains(runErr.Error(), "glovebox build") {
			t.Errorf("error = %v, want guidance to run 'glovebox build' first", runErr)
		}
		if got := leftover(); got != pipedCommandInput {
			t.Errorf("piped stdin was consumed, leftover = %q", got)
		}
		for _, promptText := range []string{"Proceed?", "[r]egenerate"} {
			if strings.Contains(stderr, promptText) || strings.Contains(stdout, promptText) {
				t.Errorf("nothing should have been prompted, stdout:\n%s\nstderr:\n%s", stdout, stderr)
			}
		}
		if stdout != "" {
			t.Errorf("stdout = %q, want nothing while a command owns it", stdout)
		}
		if !runCmd.SilenceUsage {
			t.Error("expected SilenceUsage to be set when a command owns stdin")
		}
		if len(stub.execNames) != 0 || len(stub.runCalls) != 0 {
			t.Errorf("the command should never have run, execs=%v runs=%d", stub.execNames, len(stub.runCalls))
		}
		if got, _ := os.ReadFile(pp.DockerfilePath()); string(got) != edited {
			t.Error("the hand-edited Dockerfile should not have been regenerated")
		}
	})
}

func TestRunEnvFilesAndCLIOverrides(t *testing.T) {
	t.Run("precedence, project scoping, label stamping, and non-exported env file keys", func(t *testing.T) {
		resetRunGlobals(t)
		dirA := setupProjectDirForRunTest(t)
		dirB := filepath.Join(t.TempDir(), "other-proj")
		if err := os.MkdirAll(dirB, 0755); err != nil {
			t.Fatal(err)
		}

		// Host env has MY_API_TOKEN (in passthrough_env) and SHARED_KEY (in passthrough_env)
		gp, err := profile.LoadGlobal()
		if err != nil {
			t.Fatal(err)
		}
		gp.PassthroughEnv = []string{"MY_API_TOKEN", "SHARED_KEY"}
		if err := gp.Save(); err != nil {
			t.Fatal(err)
		}
		t.Setenv("MY_API_TOKEN", "host-only-secret-111")
		t.Setenv("SHARED_KEY", "host-shared-secret-222")
		// Ensure GLOBAL_ONLY and PROJ_ONLY are NOT exported in host shell
		t.Setenv("GLOBAL_ONLY", "")
		t.Setenv("PROJ_ONLY", "")

		// ~/.glovebox/env
		homeDir := os.Getenv("HOME")
		globalEnv := filepath.Join(homeDir, ".glovebox", "env")
		if err := os.WriteFile(globalEnv, []byte(
			"GLOBAL_ONLY=global-secret-333\nSHARED_KEY=global-shared-444\nCLI_TARGET=global-cli-555\n",
		), 0600); err != nil {
			t.Fatal(err)
		}

		// <dirA>/.glovebox/env
		projAEnv := filepath.Join(dirA, ".glovebox", "env")
		if err := os.MkdirAll(filepath.Dir(projAEnv), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(projAEnv, []byte(
			"PROJ_ONLY=projA-secret-666\nSHARED_KEY=projA-shared-777\nCLI_TARGET=projA-cli-888\n",
		), 0600); err != nil {
			t.Fatal(err)
		}

		stub := newCommandStubForRunTest(dirA, &runtime.ContainerState{Exists: false})
		rt = stub

		// Test repeatable -e including comma and '=' in value
		stdout, stderr, err := captureRunStreams(t, func() error {
			return executeRunArgs(t, "-e", "CLI_TARGET=cli,with=special-999", "-e", "ONE_OFF=oneoff-secret-000", dirA)
		})
		if err != nil {
			t.Fatalf("executeRunArgs() error: %v", err)
		}
		if len(stub.runCalls) != 1 {
			t.Fatalf("expected 1 RunInteractive call, got %d", len(stub.runCalls))
		}

		cfg := stub.runCalls[0]
		// File and -e winners go into cfg.Env (passed via --env-file pipe);
		// host passthrough winners go into cfg.PassthroughEnv (passed via name-only -e NAME);
		// MISE_TRUSTED_CONFIG_PATHS goes into cfg.PublicEnv (passed via plain -e KEY=VALUE).
		wantEnv := map[string]string{
			"CLI_TARGET":  "cli,with=special-999",
			"GLOBAL_ONLY": "global-secret-333",
			"ONE_OFF":     "oneoff-secret-000",
			"PROJ_ONLY":   "projA-secret-666",
			"SHARED_KEY":  "projA-shared-777",
		}
		if len(cfg.Env) != len(wantEnv) {
			t.Errorf("len(cfg.Env) = %d (%v), want %d (%v)", len(cfg.Env), cfg.Env, len(wantEnv), wantEnv)
		}
		for k, want := range wantEnv {
			if got := cfg.Env[k]; got != want {
				t.Errorf("cfg.Env[%q] = %q, want %q", k, got, want)
			}
		}
		if len(cfg.PassthroughEnv) != 1 || cfg.PassthroughEnv[0] != "MY_API_TOKEN" {
			t.Errorf("cfg.PassthroughEnv = %v, want [MY_API_TOKEN] (SHARED_KEY was overridden by project file and must not be in PassthroughEnv)", cfg.PassthroughEnv)
		}
		if cfg.PublicEnv["MISE_TRUSTED_CONFIG_PATHS"] == "" {
			t.Errorf("expected MISE_TRUSTED_CONFIG_PATHS in cfg.PublicEnv, got %v", cfg.PublicEnv)
		}
		if _, inEnv := cfg.Env["MISE_TRUSTED_CONFIG_PATHS"]; inEnv {
			t.Error("MISE_TRUSTED_CONFIG_PATHS must be in PublicEnv, not Env")
		}

		// Label records all injected names from all sources (by name only, never values),
		// and CLIEnvLabel records which names came from -e so drift exempts them.
		wantLabel := "CLI_TARGET,GLOBAL_ONLY,MY_API_TOKEN,ONE_OFF,PROJ_ONLY,SHARED_KEY"
		if got := cfg.Labels[runtime.PassthroughEnvLabel]; got != wantLabel {
			t.Errorf("label = %q, want %q", got, wantLabel)
		}
		wantCLILabel := "CLI_TARGET,ONE_OFF"
		if got := cfg.Labels[runtime.CLIEnvLabel]; got != wantCLILabel {
			t.Errorf("CLIEnvLabel = %q, want %q", got, wantCLILabel)
		}

		// Banner shows variable names + sources, NEVER any secret value
		combined := stdout + "\n" + stderr
		for _, secret := range []string{
			"host-only-secret-111", "host-shared-secret-222",
			"global-secret-333", "global-shared-444", "global-cli-555",
			"projA-secret-666", "projA-shared-777", "projA-cli-888",
			"cli,with=special-999", "oneoff-secret-000",
		} {
			if strings.Contains(combined, secret) {
				t.Errorf("output leaked secret %q:\nstdout=%s\nstderr=%s", secret, stdout, stderr)
			}
			if strings.Contains(cfg.Labels[runtime.PassthroughEnvLabel], secret) {
				t.Errorf("label leaked secret %q", secret)
			}
		}
		if !strings.Contains(stdout, "PROJ_ONLY (project file)") ||
			!strings.Contains(stdout, "GLOBAL_ONLY (global file)") ||
			!strings.Contains(stdout, "MY_API_TOKEN (host)") ||
			!strings.Contains(stdout, "CLI_TARGET (-e flag)") {
			t.Errorf("expected banner to list names and sources, got:\n%s", stdout)
		}

		// Project B gets global env file, NOT Project A's env file
		stubB := newCommandStubForRunTest(dirB, &runtime.ContainerState{Exists: false})
		rt = stubB
		if err := executeRunArgs(t, dirB); err != nil {
			t.Fatalf("executeRunArgs(dirB) error: %v", err)
		}
		cfgB := stubB.runCalls[0]
		if _, ok := cfgB.Env["PROJ_ONLY"]; ok {
			t.Error("dirA project secret leaked into dirB")
		}
		if cfgB.Env["GLOBAL_ONLY"] != "global-secret-333" || cfgB.Env["SHARED_KEY"] != "global-shared-444" {
			t.Errorf("dirB env = %v, expected global values", cfgB.Env)
		}
		if len(cfgB.PassthroughEnv) != 1 || cfgB.PassthroughEnv[0] != "MY_API_TOKEN" {
			t.Errorf("dirB PassthroughEnv = %v, want [MY_API_TOKEN]", cfgB.PassthroughEnv)
		}
	})

	t.Run("multi-line host passthrough_env routes via PassthroughEnv without touching --env-file", func(t *testing.T) {
		resetRunGlobals(t)
		dir := setupProjectDirForRunTest(t)

		gp, err := profile.LoadGlobal()
		if err != nil {
			t.Fatalf("LoadGlobal: %v", err)
		}
		gp.PassthroughEnv = []string{"PEM_KEY"}
		if err := gp.Save(); err != nil {
			t.Fatalf("Save: %v", err)
		}
		t.Setenv("PEM_KEY", "-----BEGIN KEY-----\nline1\nline2\n-----END KEY-----")

		stub := newCommandStubForRunTest(dir, &runtime.ContainerState{Exists: false})
		rt = stub
		if err := executeRunArgs(t, dir); err != nil {
			t.Fatalf("executeRunArgs() error: %v", err)
		}
		if len(stub.runCalls) != 1 {
			t.Fatalf("expected 1 RunInteractive call, got %d", len(stub.runCalls))
		}
		cfg := stub.runCalls[0]
		if len(cfg.Env) != 0 {
			t.Errorf("expected empty cfg.Env when only host passthrough is used, got %v", cfg.Env)
		}
		if len(cfg.PassthroughEnv) != 1 || cfg.PassthroughEnv[0] != "PEM_KEY" {
			t.Errorf("cfg.PassthroughEnv = %v, want [PEM_KEY]", cfg.PassthroughEnv)
		}
		if cfg.Labels[runtime.PassthroughEnvLabel] != "PEM_KEY" {
			t.Errorf("label = %q, want PEM_KEY", cfg.Labels[runtime.PassthroughEnvLabel])
		}
	})

	t.Run("command mode applies -e and env files via CreateDetached and sends warnings to stderr only", func(t *testing.T) {
		resetRunGlobals(t)
		dir := setupProjectDirForRunTest(t)

		// Turn project dir into a git repo with an unignored .glovebox/env and loose perms
		if out, err := exec.Command("git", "init", "-q", dir).CombinedOutput(); err != nil {
			t.Fatalf("git init failed: %v (%s)", err, string(out))
		}
		projEnv := filepath.Join(dir, ".glovebox", "env")
		if err := os.MkdirAll(filepath.Dir(projEnv), 0755); err != nil {
			t.Fatal(err)
		}
		projSecret := "CMD_MODE_PROJ_SECRET_XYZ"
		cliSecret := "CMD_MODE_CLI_SECRET_ABC"
		if err := os.WriteFile(projEnv, []byte("PROJ_KEY="+projSecret+"\nOVERRIDE_KEY="+projSecret+"\n"), 0644); err != nil {
			t.Fatal(err)
		}

		stub := newCommandStubForRunTest(dir, &runtime.ContainerState{Exists: false})
		rt = stub

		stdout, stderr, err := captureRunStreams(t, func() error {
			return executeRunArgs(t, "-e", "OVERRIDE_KEY="+cliSecret, dir, "--", "env")
		})
		if err != nil {
			t.Fatalf("executeRunArgs() error: %v", err)
		}

		if stdout != "" {
			t.Errorf("command mode must not write glovebox chatter or warnings to stdout, got:\n%s", stdout)
		}
		if !strings.Contains(stderr, "chmod 600") {
			t.Errorf("expected permission warning on stderr, got:\n%s", stderr)
		}
		if !strings.Contains(stderr, "not ignored by git") {
			t.Errorf("expected git not-ignored warning on stderr, got:\n%s", stderr)
		}
		if strings.Contains(stderr, projSecret) || strings.Contains(stderr, cliSecret) {
			t.Errorf("stderr leaked secret value:\n%s", stderr)
		}

		if len(stub.created) != 1 {
			t.Fatalf("expected 1 CreateDetached call, got %d", len(stub.created))
		}
		cfg := stub.created[0]
		if cfg.Env["PROJ_KEY"] != projSecret || cfg.Env["OVERRIDE_KEY"] != cliSecret {
			t.Errorf("CreateDetached env mismatch: %+v", cfg.Env)
		}
		if cfg.Labels[runtime.PassthroughEnvLabel] != "OVERRIDE_KEY,PROJ_KEY" {
			t.Errorf("CreateDetached label = %q, want OVERRIDE_KEY,PROJ_KEY", cfg.Labels[runtime.PassthroughEnvLabel])
		}

		// Also verify Apple Containers fallback (CreateDetached returns ErrNotSupported -> RunInteractive gets env+label)
		resetRunGlobals(t)
		appleStub := newCommandStubForRunTest(dir, &runtime.ContainerState{Exists: false})
		appleStub.id = "apple"
		appleStub.name = "Apple Containers"
		appleStub.createErr = runtime.ErrNotSupported
		rt = appleStub

		if err := executeRunArgs(t, "-e", "OVERRIDE_KEY="+cliSecret, dir, "--", "env"); err != nil {
			t.Fatalf("Apple command mode executeRunArgs() error: %v", err)
		}
		if len(appleStub.runCalls) != 1 {
			t.Fatalf("expected 1 RunInteractive fallback call on Apple Containers, got %d", len(appleStub.runCalls))
		}
		appleCfg := appleStub.runCalls[0]
		if appleCfg.Env["PROJ_KEY"] != projSecret || appleCfg.Env["OVERRIDE_KEY"] != cliSecret {
			t.Errorf("Apple fallback env mismatch: %+v", appleCfg.Env)
		}
		if appleCfg.Labels[runtime.PassthroughEnvLabel] != "OVERRIDE_KEY,PROJ_KEY" {
			t.Errorf("Apple fallback label = %q, want OVERRIDE_KEY,PROJ_KEY", appleCfg.Labels[runtime.PassthroughEnvLabel])
		}
	})

	t.Run("-e on existing container reports --fresh required in both interactive and command mode without leaking values", func(t *testing.T) {
		secretVal := "EXISTING_CONTAINER_SECRET_777"

		// Interactive mode
		resetRunGlobals(t)
		dir := setupProjectDirForRunTest(t)
		stub := newCommandStubForRunTest(dir, &runtime.ContainerState{Exists: true, Running: false, ImageDigest: "sha256:base"})
		rt = stub

		stdout, stderr, err := captureRunStreams(t, func() error {
			return executeRunArgs(t, "-e", "API_KEY="+secretVal, dir)
		})
		if err == nil {
			t.Fatal("expected error when using -e on an existing container")
		}
		if !strings.Contains(err.Error(), "--fresh") || !strings.Contains(err.Error(), "API_KEY") {
			t.Errorf("expected error mentioning --fresh and API_KEY, got: %v", err)
		}
		if strings.Contains(err.Error(), secretVal) || strings.Contains(stdout, secretVal) || strings.Contains(stderr, secretVal) {
			t.Errorf("existing-container -e error leaked secret value: err=%v stdout=%q stderr=%q", err, stdout, stderr)
		}
		if len(stub.startCalls) != 0 || len(stub.attachCalls) != 0 || len(stub.runCalls) != 0 {
			t.Errorf("must not start/attach/run existing container when -e is rejected")
		}

		// Command mode
		resetRunGlobals(t)
		stubCmd := newCommandStubForRunTest(dir, &runtime.ContainerState{Exists: true, Running: false, ImageDigest: "sha256:base"})
		rt = stubCmd

		stdout, stderr, err = captureRunStreams(t, func() error {
			return executeRunArgs(t, "-e", "API_KEY="+secretVal, dir, "--", "echo", "hi")
		})
		if err == nil {
			t.Fatal("expected error when using -e on an existing container in command mode")
		}
		if !strings.Contains(err.Error(), "--fresh") || !strings.Contains(err.Error(), "API_KEY") {
			t.Errorf("command mode: expected error mentioning --fresh and API_KEY, got: %v", err)
		}
		if stdout != "" {
			t.Errorf("command mode: expected empty stdout on -e error, got %q", stdout)
		}
		if strings.Contains(err.Error(), secretVal) || strings.Contains(stderr, secretVal) {
			t.Errorf("command mode: error/stderr leaked secret value: err=%v stderr=%q", err, stderr)
		}
		if len(stubCmd.execArgvs) != 0 {
			t.Errorf("command mode: must not exec command when -e is rejected on existing container")
		}

		// With --fresh -y (command mode): succeeds and applies -e
		resetRunGlobals(t)
		stubFresh := newCommandStubForRunTest(dir, &runtime.ContainerState{Exists: true, Running: false, ImageDigest: "sha256:base"})
		rt = stubFresh
		if err := executeRunArgs(t, "--fresh", "-y", "-e", "API_KEY="+secretVal, dir, "--", "echo", "hi"); err != nil {
			t.Fatalf("--fresh -y -e command mode failed: %v", err)
		}
		if len(stubFresh.created) != 1 || stubFresh.created[0].Env["API_KEY"] != secretVal {
			t.Errorf("expected --fresh to recreate container with API_KEY applied, created=%+v", stubFresh.created)
		}

		// With --rm: succeeds even when a persistent container exists
		resetRunGlobals(t)
		stubRM := newCommandStubForRunTest(dir, &runtime.ContainerState{Exists: true, Running: false, ImageDigest: "sha256:base"})
		rt = stubRM
		if err := executeRunArgs(t, "--rm", "-e", "API_KEY="+secretVal, dir, "--", "echo", "hi"); err != nil {
			t.Fatalf("--rm -e command mode failed: %v", err)
		}
		if len(stubRM.runCalls) != 1 || stubRM.runCalls[0].Env["API_KEY"] != secretVal {
			t.Errorf("expected --rm to create ephemeral container with API_KEY applied, runCalls=%+v", stubRM.runCalls)
		}
	})

	t.Run("no output across run, status, and errors ever contains secret values", func(t *testing.T) {
		resetRunGlobals(t)
		dir := setupProjectDirForRunTest(t)

		secrets := []string{
			"SECRET_VAL_GLOBAL_ALPHA_901",
			"SECRET_VAL_PROJECT_BETA_902",
			"SECRET_VAL_HOST_GAMMA_903",
			"SECRET_VAL_FLAG_DELTA_904",
			"SECRET_VAL_OLD_CONTAINER_905",
		}

		t.Setenv("MY_API_TOKEN", secrets[2])
		homeDir := os.Getenv("HOME")
		if err := os.WriteFile(filepath.Join(homeDir, ".glovebox", "env"), []byte("G_KEY="+secrets[0]+"\n"), 0644); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command("git", "init", "-q", dir).CombinedOutput(); err != nil {
			t.Fatalf("git init failed: %v (%s)", err, string(out))
		}
		projEnv := filepath.Join(dir, ".glovebox", "env")
		if err := os.MkdirAll(filepath.Dir(projEnv), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(projEnv, []byte("P_KEY="+secrets[1]+"\n"), 0644); err != nil {
			t.Fatal(err)
		}

		// Existing container with env drift (G_KEY changed, P_KEY added)
		cName := docker.ContainerName(dir)
		stub := newCommandStubForRunTest(dir, &runtime.ContainerState{
			Exists:      true,
			Running:     false,
			ImageDigest: "sha256:base",
			Env:         map[string]string{"G_KEY": secrets[4]},
			Labels:      map[string]string{runtime.PassthroughEnvLabel: "G_KEY"},
		})
		rt = stub

		// 1. run on existing container (banner + drift warnings + permission + git warnings)
		stdout, stderr, err := captureRunStreams(t, func() error {
			return executeRunArgs(t, dir)
		})
		if err != nil {
			t.Fatalf("run error: %v", err)
		}

		// 2. status rendering
		sec := buildContainerSection(dir, nil)
		statusRendered := ui.NewStatus().Render([]ui.StatusSection{sec})

		// 3. invalid -e flag error
		_, _, badFlagErr := captureRunStreams(t, func() error {
			return executeRunArgs(t, "-e", "1BAD="+secrets[3], dir)
		})
		if badFlagErr == nil {
			t.Fatal("expected error for invalid -e variable name")
		}

		// 4. --rm run with -e override
		rmStdout, rmStderr, rmErr := captureRunStreams(t, func() error {
			return executeRunArgs(t, "--rm", "-e", "CLI_KEY="+secrets[3], dir)
		})
		if rmErr != nil {
			t.Fatalf("--rm run error: %v", rmErr)
		}

		allOutputs := strings.Join([]string{
			stdout, stderr, statusRendered, badFlagErr.Error(), rmStdout, rmStderr,
			stub.containerStates[cName].Labels[runtime.PassthroughEnvLabel],
		}, "\n---SECTION---\n")

		for _, s := range secrets {
			if strings.Contains(allOutputs, s) {
				t.Errorf("command output leaked secret %q!\n%s", s, allOutputs)
			}
		}
	})
}

// forceColourForTest forces fatih/color to emit its ANSI codes even though the captured stdout is a
// pipe, and puts the original setting back.
func forceColourForTest(t *testing.T) {
	t.Helper()
	origNoColor := color.NoColor
	color.NoColor = false
	t.Cleanup(func() { color.NoColor = origNoColor })
}

// TestChatterColourShapes pins the ANSI shape of the chatter call sites that were whole-line Println
// calls before the chatter helpers existed: fatih/color writes the colour reset *before* the newline
// it appends for Println and *after* it for Printf, so rewriting such a site as chatterf changes the
// bytes a colour terminal receives. The bytes are captured from the real CLI with colour forced, so a
// site drifting back to the Printf shape fails.
func TestChatterColourShapes(t *testing.T) {
	// The interactive --fresh discard prompt is the shortest real-CLI path that prints both shapes
	// from the same function: a whole-line warning and a formatted warning.
	declinedFreshPrompt := func(t *testing.T, tweak func(*commandStubRuntime)) string {
		t.Helper()
		resetRunGlobals(t)
		dir := setupProjectDirForRunTest(t)
		stub := newCommandStubForRunTest(dir, &runtime.ContainerState{Exists: true, ImageDigest: "sha256:base"})
		if tweak != nil {
			tweak(stub)
		}
		rt = stub
		promptReader = strings.NewReader("n\n")
		forceColourForTest(t)

		stdout, stderr, err := captureRunStreams(t, func() error {
			return executeRunArgs(t, dir, "--fresh")
		})
		if !errors.Is(err, ErrAborted) {
			t.Fatalf("expected the declined prompt to abort, got %v\nstdout: %q\nstderr:\n%s", err, stdout, stderr)
		}
		return stdout
	}

	t.Run("whole-line yellow chatter closes the colour before the newline", func(t *testing.T) {
		stdout := declinedFreshPrompt(t, nil)

		// chatterln -> colorYellow.Println: colour, text, reset, then the newline.
		const want = "\x1b[33m⚠ Container has uncommitted changes:\x1b[0m\n"
		if !strings.Contains(stdout, want) {
			t.Errorf("stdout does not contain %q (reset before the newline), got:\n%q", want, stdout)
		}
		// The shape chatterf produces, which this site must not fall back to.
		const wrong = "\x1b[33m⚠ Container has uncommitted changes:\n\x1b[0m"
		if strings.Contains(stdout, wrong) {
			t.Error("this site has gone back to a Printf-shaped chatter call; the reset must close the line")
		}
	})

	t.Run("formatted yellow chatter keeps the reset after the newline", func(t *testing.T) {
		stdout := declinedFreshPrompt(t, func(s *commandStubRuntime) {
			s.diffErr = errors.New("diff exploded")
		})

		const want = "\x1b[33mWarning: could not check container for uncommitted changes: diff exploded\n\x1b[0m"
		if !strings.Contains(stdout, want) {
			t.Errorf("stdout does not contain %q (reset after the newline), got:\n%q", want, stdout)
		}
		const wrong = "\x1b[33mWarning: could not check container for uncommitted changes: diff exploded\x1b[0m\n"
		if strings.Contains(stdout, wrong) {
			t.Error("a genuinely Printf-shaped site has been switched to the Println shape")
		}
	})

	// The auto-build notice in determineImage is a whole line that was fmt.Println before the chatter
	// helpers existed.
	t.Run("whole-line base image auto-build notice closes the colour before the newline", func(t *testing.T) {
		resetRunGlobals(t)
		dir := setupProjectDirForRunTest(t) // HOME with a global profile, so no first-run wizard

		stub := newCommandStubForRunTest(dir, &runtime.ContainerState{Exists: false})
		stub.imageDigests = map[string]string{} // glovebox:base missing -> auto-build
		stub.afterBuildDigest = map[string]string{"glovebox:base": "sha256:base-built"}
		rt = stub
		forceColourForTest(t)

		stdout, stderr, err := captureRunStreams(t, func() error {
			return executeRunArgs(t, dir)
		})
		if err != nil {
			t.Fatalf("run: %v\nstdout:\n%s\nstderr:\n%s", err, stdout, stderr)
		}

		const want = "\x1b[33mBase image glovebox:base not found. Building...\x1b[0m\n"
		if !strings.Contains(stdout, want) {
			t.Errorf("stdout does not contain %q (reset before the newline), got:\n%q", want, stdout)
		}
		const wrong = "\x1b[33mBase image glovebox:base not found. Building...\n\x1b[0m"
		if strings.Contains(stdout, wrong) {
			t.Error("this site has gone back to a Printf-shaped chatter call; the reset must close the line")
		}
	})
}

// countingPromptReader records how many bytes an interactive prompt read from it, so a test can
// prove that glovebox read nothing at all.
type countingPromptReader struct {
	r    io.Reader
	read int
}

func (c *countingPromptReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.read += n
	return n, err
}

// TestRunFirstRunWizardNeverRunsInCommandMode pins that the first-run base-profile wizard is never
// offered while a `--` command owns the session, whatever stdin looks like: the menu would be printed
// into whatever the caller redirected and the answer collected from an invisible menu. An interactive
// run still offers it.
func TestRunFirstRunWizardNeverRunsInCommandMode(t *testing.T) {
	emptyHomeProjectDir := func(t *testing.T) string {
		t.Helper()
		t.Setenv("HOME", t.TempDir()) // no ~/.glovebox/profile.yaml
		dir := filepath.Join(t.TempDir(), "demo-proj")
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
		return dir
	}

	wizardTexts := []string{
		"No glovebox base profile found",
		"[Y/n]",
		"Select your base operating system",
	}

	t.Run("command mode refuses even with a yes waiting on the reader", func(t *testing.T) {
		resetRunGlobals(t)
		captureExitCode(t)
		dir := emptyHomeProjectDir(t)

		// Make stdin terminal-shaped, so the old rule ("refuse only when stdin is not a terminal")
		// would have offered the wizard here. A pty master is a terminal fd; nothing is ever read from
		// it. If the machine has no pty, the rule is still checked, just with whatever stdin is.
		if pty, err := os.OpenFile("/dev/ptmx", os.O_RDWR, 0); err == nil {
			origStdin := os.Stdin
			os.Stdin = pty
			t.Cleanup(func() {
				os.Stdin = origStdin
				_ = pty.Close()
			})
			if !runtime.StdinIsTerminal() {
				t.Fatalf("the pty did not make stdin look like a terminal, so this case is not exercised")
			}
		} else {
			t.Logf("no pty available (%v): stdin stays whatever the test harness gave us", err)
		}

		stub := newCommandStubForRunTest(dir, &runtime.ContainerState{Exists: false})
		stub.imageDigests = map[string]string{} // no base image either, so the handoff is reached
		rt = stub

		// A promptReader that would happily answer the wizard, and that a regression would reach for.
		reader := &countingPromptReader{r: strings.NewReader("y\n1\n")}
		promptReader = reader

		stdout, stderr, runErr := captureRunStreams(t, func() error {
			return executeRunArgs(t, dir, "--", "true")
		})

		if !errors.Is(runErr, errStdinOwnedByCommand) {
			t.Fatalf("error = %v, want the stdin-owned-by-command refusal\nstdout: %q\nstderr:\n%s", runErr, stdout, stderr)
		}
		if !strings.Contains(runErr.Error(), "glovebox init --base") {
			t.Errorf("error = %v, want the init --base guidance", runErr)
		}
		for _, text := range wizardTexts {
			if strings.Contains(stdout, text) || strings.Contains(stderr, text) {
				t.Errorf("the wizard must never be offered in command mode (%q), stdout: %q\nstderr:\n%s", text, stdout, stderr)
			}
		}
		if stdout != "" {
			t.Errorf("stdout = %q, want nothing: the command never ran", stdout)
		}
		if len(stub.buildCalls) != 0 || len(stub.runCalls) != 0 || len(stub.created) != 0 || len(stub.execNames) != 0 {
			t.Errorf("nothing may be built or run, builds=%v runs=%d created=%d execs=%v",
				stub.buildCalls, len(stub.runCalls), len(stub.created), stub.execNames)
		}

		if reader.read != 0 {
			t.Errorf("the wizard reader was read (%d bytes), want nothing", reader.read)
		}
	})

	t.Run("an interactive run still offers the wizard to the same reader", func(t *testing.T) {
		resetRunGlobals(t)
		dir := emptyHomeProjectDir(t)

		stub := newCommandStubForRunTest(dir, &runtime.ContainerState{Exists: false})
		stub.imageDigests = map[string]string{}
		rt = stub
		promptReader = strings.NewReader("y\n1\n")

		stdout, stderr, _ := captureRunStreams(t, func() error {
			return executeRunArgs(t, dir)
		})

		if !strings.Contains(stdout, "No glovebox base profile found") {
			t.Errorf("the interactive offer must still be printed on stdout, got:\n%s\nstderr:\n%s", stdout, stderr)
		}
		if !strings.Contains(stdout, "Select your base operating system") {
			t.Errorf("the interactive wizard must still run, got:\n%s\nstderr:\n%s", stdout, stderr)
		}
	})
}

// envValidatingCommandStub adds the optional runtime.EnvValidator capability the way DockerRuntime
// and AppleRuntime do, so the run path can be tested against a runtime that reports which --env-file
// values it cannot deliver. The errors it reports name variables only, like the real runtimes.
type envValidatingCommandStub struct {
	*commandStubRuntime
	validated []map[string]string
}

func newEnvValidatingCommandStub(dir string, state *runtime.ContainerState) *envValidatingCommandStub {
	return &envValidatingCommandStub{commandStubRuntime: newCommandStubForRunTest(dir, state)}
}

func (s *envValidatingCommandStub) ValidateEnvValues(env map[string]string) error {
	names := make([]string, 0, len(env))
	for name := range env {
		names = append(names, name)
	}
	sort.Strings(names)

	s.validated = append(s.validated, env)
	for _, name := range names {
		value := env[name]
		switch {
		case !utf8.ValidString(value):
			return fmt.Errorf("environment variable %s contains invalid UTF-8 bytes, which cannot be passed via --env-file", name)
		case strings.ContainsAny(value, "\r\n"):
			return fmt.Errorf("environment variable %s contains a newline, which cannot be passed via --env-file", name)
		case len(name)+1+len(value) >= 65536:
			return fmt.Errorf("environment variable %s exceeds the 64 KiB --env-file line limit", name)
		}
	}
	return nil
}

// TestRunValidatesEnvValuesBeforeTouchingContainer covers the pre-flight --env-file value check:
// 'glovebox run --fresh -y -- true' must not delete the project's container, build an image, or run
// the command when a value it is about to deliver cannot be delivered at all.
func TestRunValidatesEnvValuesBeforeTouchingContainer(t *testing.T) {
	const oversizedMarker = "OVERSIZED_SECRET_NOT_PRINTED_42"
	oversized := oversizedMarker + strings.Repeat("A", 70000) // the 64 KiB --env-file line limit
	const nonUTF8 = "not-utf8-\xff\xfe-secret"

	writeProjectEnv := func(t *testing.T, dir, content string) {
		t.Helper()
		envPath := filepath.Join(dir, ".glovebox", "env")
		if err := os.MkdirAll(filepath.Dir(envPath), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(envPath, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}

	assertRefused := func(t *testing.T, err error, stdout, stderr, wantName string, stub *envValidatingCommandStub) {
		t.Helper()
		if err == nil {
			t.Fatalf("expected the env-file value to be refused\nstdout: %q\nstderr:\n%s", stdout, stderr)
		}
		if !strings.Contains(err.Error(), wantName) {
			t.Errorf("error = %v, want it to name %s", err, wantName)
		}
		if strings.Contains(err.Error(), oversizedMarker) || strings.Contains(err.Error(), "\xff") {
			t.Errorf("error leaked the offending value: %v", err)
		}
		if strings.Contains(stdout, oversizedMarker) || strings.Contains(stderr, oversizedMarker) || strings.Contains(stderr, "\xff") {
			t.Errorf("output leaked the offending value, stdout: %q stderr: %q", stdout, stderr)
		}
		if len(stub.removed) != 0 {
			t.Errorf("RemoveContainer must not have been called, removed=%v", stub.removed)
		}
		if len(stub.buildCalls) != 0 || len(stub.runCalls) != 0 || len(stub.created) != 0 || len(stub.execNames) != 0 {
			t.Errorf("nothing may be built or run, builds=%v runs=%d created=%d execs=%v",
				stub.buildCalls, len(stub.runCalls), len(stub.created), stub.execNames)
		}
		if stdout != "" {
			t.Errorf("stdout = %q, want nothing while a command owns it", stdout)
		}
		if len(stub.validated) != 1 {
			t.Errorf("expected exactly one pre-flight validation, got %d", len(stub.validated))
		}
	}

	t.Run("an oversized env-file value fails before --fresh removes the container", func(t *testing.T) {
		resetRunGlobals(t)
		captureExitCode(t)
		dir := setupProjectDirForRunTest(t)
		writeProjectEnv(t, dir, "BIG="+oversized+"\n")

		stub := newEnvValidatingCommandStub(dir, &runtime.ContainerState{Exists: true, ImageDigest: "sha256:base"})
		rt = stub

		stdout, stderr, err := captureRunStreams(t, func() error {
			return executeRunArgs(t, dir, "--fresh", "-y", "--", "true")
		})
		assertRefused(t, err, stdout, stderr, "BIG", stub)
	})

	t.Run("a non-UTF-8 env-file value fails the same way", func(t *testing.T) {
		resetRunGlobals(t)
		captureExitCode(t)
		dir := setupProjectDirForRunTest(t)
		writeProjectEnv(t, dir, "BAD_UTF8="+nonUTF8+"\n")

		stub := newEnvValidatingCommandStub(dir, &runtime.ContainerState{Exists: true, ImageDigest: "sha256:base"})
		rt = stub

		stdout, stderr, err := captureRunStreams(t, func() error {
			return executeRunArgs(t, dir, "--fresh", "-y", "--", "true")
		})
		assertRefused(t, err, stdout, stderr, "BAD_UTF8", stub)
	})

	t.Run("an oversized -e override fails before anything is created", func(t *testing.T) {
		resetRunGlobals(t)
		captureExitCode(t)
		dir := setupProjectDirForRunTest(t)
		writeProjectEnv(t, dir, "SMALL=fine\n")

		stub := newEnvValidatingCommandStub(dir, &runtime.ContainerState{Exists: true, ImageDigest: "sha256:base"})
		rt = stub

		stdout, stderr, err := captureRunStreams(t, func() error {
			return executeRunArgs(t, dir, "-e", "CLI_BIG="+oversized, "--fresh", "-y", "--", "true")
		})
		assertRefused(t, err, stdout, stderr, "CLI_BIG", stub)
	})

	t.Run("valid values are validated and delivered unchanged", func(t *testing.T) {
		resetRunGlobals(t)
		dir := setupProjectDirForRunTest(t)
		writeProjectEnv(t, dir, "PROJ_KEY=proj-value\n")
		t.Setenv("MY_API_TOKEN", "host-token-value") // in passthrough_env via setupProjectDirForRunTest

		stub := newEnvValidatingCommandStub(dir, &runtime.ContainerState{Exists: false})
		rt = stub

		if err := executeRunArgs(t, dir, "-e", "CLI_KEY=cli-value"); err != nil {
			t.Fatalf("run: %v", err)
		}
		if len(stub.runCalls) != 1 {
			t.Fatalf("expected 1 RunInteractive call, got %d", len(stub.runCalls))
		}
		cfg := stub.runCalls[0]
		wantEnv := map[string]string{"PROJ_KEY": "proj-value", "CLI_KEY": "cli-value"}
		if !reflect.DeepEqual(cfg.Env, wantEnv) {
			t.Errorf("RunConfig.Env = %v, want %v", cfg.Env, wantEnv)
		}
		if len(stub.validated) != 1 {
			t.Fatalf("expected exactly one pre-flight validation, got %d", len(stub.validated))
		}
		// The up-front check looked at exactly the map the runtime was handed, so the two cannot
		// disagree about what travels through --env-file.
		if !reflect.DeepEqual(stub.validated[0], cfg.Env) {
			t.Errorf("early validation checked %v but the runtime was handed Env %v", stub.validated[0], cfg.Env)
		}
		// Host passthrough variables are delivered name-only, so their values are not glovebox's to
		// validate.
		for _, name := range cfg.PassthroughEnv {
			if _, ok := stub.validated[0][name]; ok {
				t.Errorf("host passthrough %s must not be part of the --env-file payload being validated", name)
			}
		}
		if len(stub.removed) != 0 {
			t.Errorf("nothing to remove, removed=%v", stub.removed)
		}
	})

	t.Run("a runtime that reports no rules is skipped silently", func(t *testing.T) {
		resetRunGlobals(t)
		dir := setupProjectDirForRunTest(t)
		writeProjectEnv(t, dir, "BIG="+oversized+"\n")

		stub := newCommandStubForRunTest(dir, &runtime.ContainerState{Exists: false})
		rt = stub

		if err := executeRunArgs(t, dir); err != nil {
			t.Fatalf("a runtime without the EnvValidator capability must be unaffected, got %v", err)
		}
		if len(stub.runCalls) != 1 {
			t.Fatalf("expected 1 RunInteractive call, got %d", len(stub.runCalls))
		}
		if got := stub.runCalls[0].Env["BIG"]; got != oversized {
			t.Errorf("RunConfig.Env[BIG] = %q..., want the value delivered unchanged", got[:min(len(got), 32)])
		}
	})
}

// firstRunWizardCategories returns the mod categories 'glovebox init --base' walks for the given OS,
// in the same order interactiveModSelection shows them, skipping the ones it prints no menu for.
func firstRunWizardCategories(t *testing.T, selectedOS string) []string {
	t.Helper()
	modsByCategory, err := mod.ListAll()
	if err != nil {
		t.Fatalf("mod.ListAll(): %v", err)
	}

	categoryOrder := []string{"shells", "editors", "tools", "languages", "ai"}
	categoryRank := make(map[string]int, len(categoryOrder))
	for i, cat := range categoryOrder {
		categoryRank[cat] = i
	}

	var categories []string
	for cat := range modsByCategory {
		if cat == "os" || cat == "core" {
			continue
		}
		if len(filterCompatibleMods(modsByCategory[cat], selectedOS)) == 0 {
			continue
		}
		categories = append(categories, cat)
	}
	sort.Slice(categories, func(i, j int) bool {
		rankI, knownI := categoryRank[categories[i]]
		rankJ, knownJ := categoryRank[categories[j]]
		if knownI && knownJ {
			return rankI < rankJ
		}
		if knownI {
			return true
		}
		if knownJ {
			return false
		}
		return categories[i] < categories[j]
	})
	return categories
}

// firstRunWizardInput answers the first-run base-profile wizard the way an interactive user does:
// accept the handoff, take the first OS (ubuntu), walk every mod category in menu order answering
// 'none' except the AI category (which picks aiModID), then answer the suggested_env question. It
// mirrors the menu instead of hard-coding line counts, so adding a mod cannot desynchronise it.
func firstRunWizardInput(t *testing.T, accept, aiModID, passthroughAnswer string) string {
	t.Helper()

	aiAnswer := "none"
	if aiModID != "" {
		modsByCategory, err := mod.ListAll()
		if err != nil {
			t.Fatalf("mod.ListAll(): %v", err)
		}
		compatible := filterCompatibleMods(modsByCategory["ai"], "ubuntu")
		sort.Strings(compatible)
		found := false
		for i, id := range compatible {
			if id == aiModID {
				aiAnswer = fmt.Sprintf("%d", i+1)
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("%s is not offered in the ubuntu AI menu (%v)", aiModID, compatible)
		}
	}

	var b strings.Builder
	b.WriteString(accept + "\n") // "Run 'glovebox init --base' now ... ? [Y/n]"
	b.WriteString("1\n")         // OS menu: ubuntu
	for _, cat := range firstRunWizardCategories(t, "ubuntu") {
		if cat == "ai" {
			b.WriteString(aiAnswer + "\n")
			continue
		}
		b.WriteString("none\n")
	}
	b.WriteString(passthroughAnswer + "\n") // "Pass ANTHROPIC_API_KEY through from host ... ? [y/N]"
	return b.String()
}

// TestRunFirstRunWizardPassthroughEnvReachesContainer pins the first-run handoff end to end: on a
// machine with no ~/.glovebox/profile.yaml and no glovebox:base, 'glovebox run' asks the wizard,
// the wizard writes the global profile - including the passthrough_env the user just said yes to -
// and the container THIS run creates must carry those names in its env list, in the label the
// runtime records, and in the banner. Resolving the run environment before determineImage instead of
// after it silently delivers none of that, and the container is out of date the moment it is created.
func TestRunFirstRunWizardPassthroughEnvReachesContainer(t *testing.T) {
	const hostVar = "ANTHROPIC_API_KEY"
	const hostValue = "RV34-HOST-KEY"

	// A HOME with no base profile and a directory with no project profile: the state that offers the
	// first-run wizard.
	firstRunProjectDir := func(t *testing.T) string {
		t.Helper()
		t.Setenv("HOME", t.TempDir())
		dir := filepath.Join(t.TempDir(), "demo-proj")
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
		return dir
	}

	assertWizardEnvDelivered := func(t *testing.T, stub *commandStubRuntime, stdout, stderr string, wantRemove bool) {
		t.Helper()

		gp, err := profile.LoadGlobal()
		if err != nil || gp == nil {
			t.Fatalf("expected the wizard to write ~/.glovebox/profile.yaml, got (%v, %v)", gp, err)
		}
		if !reflect.DeepEqual(gp.PassthroughEnv, []string{hostVar}) {
			t.Errorf("wizard profile passthrough_env = %v, want [%s]", gp.PassthroughEnv, hostVar)
		}

		if len(stub.buildCalls) != 1 || stub.buildCalls[0] != "glovebox:base" {
			t.Fatalf("expected the wizard's base image to be built once, got %v", stub.buildCalls)
		}
		if len(stub.runCalls) != 1 {
			t.Fatalf("expected exactly one container created by this run, got %d", len(stub.runCalls))
		}

		cfg := stub.runCalls[0]
		if cfg.Remove != wantRemove {
			t.Errorf("RunConfig.Remove = %v, want %v", cfg.Remove, wantRemove)
		}
		if !reflect.DeepEqual(cfg.PassthroughEnv, []string{hostVar}) {
			t.Errorf("RunConfig.PassthroughEnv = %v, want [%s]: the name the wizard just asked about must reach the container it creates", cfg.PassthroughEnv, hostVar)
		}
		if _, inEnv := cfg.Env[hostVar]; inEnv {
			t.Errorf("host passthrough %s must travel name-only, but it was put in RunConfig.Env: %v", hostVar, cfg.Env)
		}
		if got := cfg.Labels[runtime.PassthroughEnvLabel]; got != hostVar {
			t.Errorf("%s label = %q, want %q", runtime.PassthroughEnvLabel, got, hostVar)
		}

		if !strings.Contains(stdout, hostVar+" (host)") {
			t.Errorf("expected the banner to name %s (host), got stdout:\n%s", hostVar, stdout)
		}
		if strings.Contains(stdout, hostValue) || strings.Contains(stderr, hostValue) {
			t.Errorf("the banner must name variables, never values (found %q)", hostValue)
		}
	}

	t.Run("the persistent container a first run creates gets the wizard's passthrough name", func(t *testing.T) {
		resetRunGlobals(t)
		resetInitGlobals(t)
		dir := firstRunProjectDir(t)
		t.Setenv(hostVar, hostValue)

		stub := newCommandStubForRunTest(dir, &runtime.ContainerState{Exists: false})
		stub.imageDigests = map[string]string{} // no glovebox:base yet, so the wizard is reached
		stub.afterBuildDigest = map[string]string{"glovebox:base": "sha256:base-built"}
		rt = stub
		promptReader = strings.NewReader(firstRunWizardInput(t, "y", "ai/claude-code", "y"))

		stdout, stderr, err := captureRunStreams(t, func() error {
			return executeRunArgs(t, dir)
		})
		if err != nil {
			t.Fatalf("run: %v\nstdout:\n%s\nstderr:\n%s", err, stdout, stderr)
		}
		assertWizardEnvDelivered(t, stub, stdout, stderr, false)
	})

	t.Run("--rm on a first run gets it too", func(t *testing.T) {
		resetRunGlobals(t)
		resetInitGlobals(t)
		dir := firstRunProjectDir(t)
		t.Setenv(hostVar, hostValue)

		stub := newCommandStubForRunTest(dir, &runtime.ContainerState{Exists: false})
		stub.imageDigests = map[string]string{}
		stub.afterBuildDigest = map[string]string{"glovebox:base": "sha256:base-built"}
		rt = stub
		promptReader = strings.NewReader(firstRunWizardInput(t, "y", "ai/claude-code", "y"))

		stdout, stderr, err := captureRunStreams(t, func() error {
			return executeRunArgs(t, "--rm", dir)
		})
		if err != nil {
			t.Fatalf("--rm run: %v\nstdout:\n%s\nstderr:\n%s", err, stdout, stderr)
		}
		assertWizardEnvDelivered(t, stub, stdout, stderr, true)
	})

	t.Run("answering the suggested_env question no keeps the name out of the container", func(t *testing.T) {
		resetRunGlobals(t)
		resetInitGlobals(t)
		dir := firstRunProjectDir(t)
		t.Setenv(hostVar, hostValue)

		stub := newCommandStubForRunTest(dir, &runtime.ContainerState{Exists: false})
		stub.imageDigests = map[string]string{}
		stub.afterBuildDigest = map[string]string{"glovebox:base": "sha256:base-built"}
		rt = stub
		promptReader = strings.NewReader(firstRunWizardInput(t, "y", "ai/claude-code", "n"))

		stdout, stderr, err := captureRunStreams(t, func() error {
			return executeRunArgs(t, dir)
		})
		if err != nil {
			t.Fatalf("run: %v\nstdout:\n%s\nstderr:\n%s", err, stdout, stderr)
		}
		gp, err := profile.LoadGlobal()
		if err != nil || gp == nil {
			t.Fatalf("expected the wizard to write ~/.glovebox/profile.yaml, got (%v, %v)", gp, err)
		}
		if len(gp.PassthroughEnv) != 0 {
			t.Errorf("passthrough_env = %v, want nothing after a 'no'", gp.PassthroughEnv)
		}
		if len(stub.runCalls) != 1 {
			t.Fatalf("expected exactly one container created by this run, got %d", len(stub.runCalls))
		}
		cfg := stub.runCalls[0]
		if len(cfg.PassthroughEnv) != 0 {
			t.Errorf("RunConfig.PassthroughEnv = %v, want nothing", cfg.PassthroughEnv)
		}
		if got := cfg.Labels[runtime.PassthroughEnvLabel]; got != "" {
			t.Errorf("%s label = %q, want empty", runtime.PassthroughEnvLabel, got)
		}
		if strings.Contains(stdout, hostVar+" (host)") || strings.Contains(stderr, hostVar+" (host)") {
			t.Errorf("a variable the user declined must not appear in the banner:\nstdout: %q\nstderr: %q", stdout, stderr)
		}
	})
}

// TestRunEnvValueCheckFollowsContainerCreation pins the scope of the up-front --env-file value check.
// A run that is about to create a container has values to deliver, so a value the runtime cannot
// encode must fail before the container is removed, created, or an image built. A run that keeps an
// existing container delivers no values at all - its environment was fixed when it was created - so
// the same value must not lock the project out of a container that would have started, and the only
// thing it gets is the env-drift notice.
func TestRunEnvValueCheckFollowsContainerCreation(t *testing.T) {
	const oversizedMarker = "OVERSIZED_ENV_VALUE_NOT_PRINTED_42"
	oversized := oversizedMarker + strings.Repeat("A", 70000) // past the 64 KiB --env-file line limit
	const driftNotice = "Container environment is out of date (added: BIG, OK1)"

	writeProjectEnv := func(t *testing.T, dir, content string) {
		t.Helper()
		envPath := filepath.Join(dir, ".glovebox", "env")
		if err := os.MkdirAll(filepath.Dir(envPath), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(envPath, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}

	writeGlobalEnv := func(t *testing.T, content string) {
		t.Helper()
		envPath := filepath.Join(os.Getenv("HOME"), ".glovebox", "env")
		if err := os.MkdirAll(filepath.Dir(envPath), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(envPath, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}

	// A container created before BIG and OK1 existed in the env file: nothing env-wise was stamped on
	// it, so both new names show up as env drift while the container itself starts fine.
	existingContainerStub := func(dir string, running bool) *envValidatingCommandStub {
		stub := newEnvValidatingCommandStub(dir, &runtime.ContainerState{
			Exists:      true,
			Running:     running,
			ImageDigest: "sha256:base",
			Labels:      map[string]string{runtime.PassthroughEnvLabel: ""},
		})
		return stub
	}

	assertKeepsExistingContainer := func(t *testing.T, stdout, stderr string, stub *envValidatingCommandStub, wantStart, wantAttach, wantExec bool) {
		t.Helper()
		if len(stub.validated) != 0 {
			t.Errorf("a run that keeps an existing container delivers no env values, so it must not run the --env-file value check: %d validations", len(stub.validated))
		}
		if got := len(stub.startCalls); (got == 1) != wantStart || got > 1 {
			t.Errorf("startCalls = %d, want a start: %v", got, wantStart)
		}
		if got := len(stub.attachCalls); (got == 1) != wantAttach || got > 1 {
			t.Errorf("attachCalls = %d, want an attach: %v", got, wantAttach)
		}
		if got := len(stub.execArgvs); (got == 1) != wantExec || got > 1 {
			t.Errorf("execArgvs = %q, want one exec: %v", stub.execArgvs, wantExec)
		}
		if len(stub.created) != 0 || len(stub.removed) != 0 {
			t.Errorf("the existing container must be left as it is, created=%d removed=%v", len(stub.created), stub.removed)
		}
		if len(stub.buildCalls) != 0 {
			t.Errorf("nothing to build, buildCalls=%v", stub.buildCalls)
		}
		combined := stdout + "\n" + stderr
		if !strings.Contains(combined, driftNotice) {
			t.Errorf("expected the env-drift notice %q instead of a hard failure, stdout:\n%s\nstderr:\n%s", driftNotice, stdout, stderr)
		}
		if strings.Contains(combined, oversizedMarker) {
			t.Errorf("output leaked the offending value:\nstdout: %q\nstderr: %q", stdout, stderr)
		}
	}

	assertRefusedBeforeCreating := func(t *testing.T, err error, stdout, stderr string, stub *envValidatingCommandStub) {
		t.Helper()
		if err == nil {
			t.Fatalf("expected the oversized value to be refused\nstdout: %q\nstderr:\n%s", stdout, stderr)
		}
		if !strings.Contains(err.Error(), "BIG") {
			t.Errorf("error = %v, want it to name BIG", err)
		}
		if strings.Contains(err.Error(), oversizedMarker) || strings.Contains(stdout, oversizedMarker) || strings.Contains(stderr, oversizedMarker) {
			t.Errorf("the error must name variables only (found %q)", oversizedMarker)
		}
		if len(stub.validated) != 1 {
			t.Errorf("expected exactly one pre-flight validation, got %d", len(stub.validated))
		}
		if len(stub.removed) != 0 {
			t.Errorf("RemoveContainer must not have been called, removed=%v", stub.removed)
		}
		if len(stub.buildCalls) != 0 || len(stub.runCalls) != 0 || len(stub.created) != 0 || len(stub.execArgvs) != 0 {
			t.Errorf("nothing may be built or run, builds=%v runs=%d created=%d execs=%q",
				stub.buildCalls, len(stub.runCalls), len(stub.created), stub.execArgvs)
		}
		if stdout != "" {
			t.Errorf("stdout = %q, want nothing before the failure", stdout)
		}
	}

	t.Run("an oversized project env value does not block an existing stopped container", func(t *testing.T) {
		resetRunGlobals(t)
		dir := setupProjectDirForRunTest(t)
		writeProjectEnv(t, dir, "BIG="+oversized+"\nOK1=ok\n")

		stub := existingContainerStub(dir, false)
		rt = stub

		stdout, stderr, err := captureRunStreams(t, func() error {
			return executeRunArgs(t, dir)
		})
		if err != nil {
			t.Fatalf("the env file must not lock the project out of its container: %v\nstdout:\n%s\nstderr:\n%s", err, stdout, stderr)
		}
		assertKeepsExistingContainer(t, stdout, stderr, stub, true, false, false)
	})

	t.Run("a command still runs in the existing container", func(t *testing.T) {
		resetRunGlobals(t)
		captureExitCode(t)
		dir := setupProjectDirForRunTest(t)
		writeProjectEnv(t, dir, "BIG="+oversized+"\nOK1=ok\n")

		stub := existingContainerStub(dir, false)
		stub.execOutput = "hello\n"
		rt = stub

		stdout, stderr, err := captureRunStreams(t, func() error {
			return executeRunArgs(t, dir, "--", "cat", "f")
		})
		if err != nil {
			t.Fatalf("run -- cat f: %v\nstdout: %q\nstderr:\n%s", err, stdout, stderr)
		}
		if stdout != "hello\n" {
			t.Errorf("stdout = %q, want exactly the command's output", stdout)
		}
		assertKeepsExistingContainer(t, stdout, stderr, stub, false, false, true)
	})

	t.Run("a running container is still attached to", func(t *testing.T) {
		resetRunGlobals(t)
		dir := setupProjectDirForRunTest(t)
		writeProjectEnv(t, dir, "BIG="+oversized+"\nOK1=ok\n")

		stub := existingContainerStub(dir, true)
		rt = stub

		stdout, stderr, err := captureRunStreams(t, func() error {
			return executeRunArgs(t, dir)
		})
		if err != nil {
			t.Fatalf("attaching to a running container must not be blocked by the env file: %v\nstdout:\n%s\nstderr:\n%s", err, stdout, stderr)
		}
		assertKeepsExistingContainer(t, stdout, stderr, stub, false, true, false)
	})

	t.Run("an oversized value in ~/.glovebox/env does not block every project's container either", func(t *testing.T) {
		resetRunGlobals(t)
		dir := setupProjectDirForRunTest(t)
		writeGlobalEnv(t, "BIG="+oversized+"\nOK1=ok\n")

		stub := existingContainerStub(dir, false)
		rt = stub

		stdout, stderr, err := captureRunStreams(t, func() error {
			return executeRunArgs(t, dir)
		})
		if err != nil {
			t.Fatalf("the global env file must not lock out an existing container: %v\nstdout:\n%s\nstderr:\n%s", err, stdout, stderr)
		}
		assertKeepsExistingContainer(t, stdout, stderr, stub, true, false, false)
	})

	t.Run("--fresh with an existing container still refuses before removing it or building", func(t *testing.T) {
		resetRunGlobals(t)
		captureExitCode(t)
		dir := setupProjectDirForRunTest(t)
		writeProjectEnv(t, dir, "BIG="+oversized+"\nOK1=ok\n")

		stub := existingContainerStub(dir, false)
		stub.imageDigests = map[string]string{} // the image would have to be rebuilt: it must not be
		rt = stub

		stdout, stderr, err := captureRunStreams(t, func() error {
			return executeRunArgs(t, dir, "--fresh", "-y", "--", "true")
		})
		assertRefusedBeforeCreating(t, err, stdout, stderr, stub)
		if !strings.Contains(err.Error(), "64 KiB") {
			t.Errorf("error = %v, want the --env-file line limit", err)
		}
	})

	t.Run("a run with no existing container still refuses before creating one", func(t *testing.T) {
		resetRunGlobals(t)
		dir := setupProjectDirForRunTest(t)
		writeProjectEnv(t, dir, "BIG="+oversized+"\nOK1=ok\n")

		stub := newEnvValidatingCommandStub(dir, &runtime.ContainerState{Exists: false})
		stub.imageDigests = map[string]string{} // no project image yet either
		rt = stub

		stdout, stderr, err := captureRunStreams(t, func() error {
			return executeRunArgs(t, dir)
		})
		assertRefusedBeforeCreating(t, err, stdout, stderr, stub)
	})

	t.Run("--rm still refuses before creating the ephemeral container", func(t *testing.T) {
		resetRunGlobals(t)
		dir := setupProjectDirForRunTest(t)
		writeProjectEnv(t, dir, "BIG="+oversized+"\nOK1=ok\n")

		stub := existingContainerStub(dir, false)
		stub.imageDigests = map[string]string{}
		rt = stub

		stdout, stderr, err := captureRunStreams(t, func() error {
			return executeRunArgs(t, "--rm", dir)
		})
		assertRefusedBeforeCreating(t, err, stdout, stderr, stub)
	})
}

// TestRunReinspectsTheContainerAfterTheImageDecision covers the window between the read-only inspect
// that decides whether the pre-flight is needed and the inspect the persistent path acts on. An
// auto-build or the first-run wizard can take long enough for another glovebox session to create,
// start or remove this container; on origin/main the single inspect happened after all of that, and
// reusing the earlier answer would not.
func TestRunReinspectsTheContainerAfterTheImageDecision(t *testing.T) {
	t.Run("a container created by another session during the build is used, not recreated", func(t *testing.T) {
		resetRunGlobals(t)
		captureExitCode(t)
		dir := setupProjectDirForRunTest(t)

		stub := newCommandStubForRunTest(dir, &runtime.ContainerState{Exists: false})
		stub.imageDigests = map[string]string{} // the project image is missing too, so run builds it
		stub.containerStates = map[string]*runtime.ContainerState{}
		// First answer (before the image decision): nothing exists. Second answer (after the build):
		// another session has created the container in the meantime.
		stub.inspectQueue = []*runtime.ContainerState{
			{Exists: false},
			{Exists: true, Running: false, ImageDigest: "sha256:other"},
		}
		stub.execOutput = "hello\n"
		rt = stub

		stdout, stderr, err := captureRunStreams(t, func() error {
			return executeRunArgs(t, dir, "--", "cat", "f")
		})
		if err != nil {
			t.Fatalf("run: %v\nstdout:\n%s\nstderr:\n%s", err, stdout, stderr)
		}

		name := docker.ContainerName(dir)
		if len(stub.buildCalls) == 0 {
			t.Fatalf("this test needs the auto-build window; buildCalls = %v", stub.buildCalls)
		}
		if len(stub.inspectCalls) < 2 {
			t.Fatalf("inspectCalls = %v, want the container inspected again after the image decision", stub.inspectCalls)
		}
		if len(stub.created) != 0 {
			t.Errorf("run created %d container(s) although one already existed: %+v", len(stub.created), stub.created)
		}
		if len(stub.execNames) != 1 || stub.execNames[0] != name {
			t.Errorf("execNames = %v, want the command run in the existing container %s", stub.execNames, name)
		}
		if stdout != "hello\n" {
			t.Errorf("stdout = %q, want the command's output", stdout)
		}
		if !strings.Contains(stderr, "existing") {
			t.Errorf("banner should describe the container as existing, stderr:\n%s", stderr)
		}
	})

	t.Run("a container removed by another session during the build is created, not started", func(t *testing.T) {
		resetRunGlobals(t)
		captureExitCode(t)
		dir := setupProjectDirForRunTest(t)

		stub := newCommandStubForRunTest(dir, &runtime.ContainerState{Exists: true, Running: false, ImageDigest: "sha256:base"})
		stub.imageDigests = map[string]string{"glovebox:base": "sha256:base"}
		// First answer: it exists (so the pre-flight is skipped, as it is for any kept container).
		// Second answer: glovebox clean took it while the image decision was running.
		stub.inspectQueue = []*runtime.ContainerState{
			{Exists: true, Running: false, ImageDigest: "sha256:base"},
			{Exists: false},
		}
		stub.runOutput = ""
		rt = stub

		_, stderr, err := captureRunStreams(t, func() error {
			return executeRunArgs(t, dir)
		})
		if err != nil {
			t.Fatalf("run: %v\nstderr:\n%s", err, stderr)
		}

		name := docker.ContainerName(dir)
		if len(stub.startCalls) != 0 {
			t.Errorf("startCalls = %v, want no attempt to start a container that is no longer there", stub.startCalls)
		}
		if len(stub.runCalls) != 1 || stub.runCalls[0].ContainerName != name {
			t.Errorf("runCalls = %+v, want one call creating a new container %s", stub.runCalls, name)
		}
		if len(stub.inspectCalls) < 2 {
			t.Fatalf("inspectCalls = %v, want the container inspected again after the image decision", stub.inspectCalls)
		}
	})

	t.Run("--rm never inspects the persistent container", func(t *testing.T) {
		resetRunGlobals(t)
		captureExitCode(t)
		dir := setupProjectDirForRunTest(t)

		stub := newCommandStubForRunTest(dir, &runtime.ContainerState{Exists: false})
		stub.execOutput = "hello\n"
		rt = stub

		if _, _, err := captureRunStreams(t, func() error {
			return executeRunArgs(t, dir, "--rm", "--", "cat", "f")
		}); err != nil {
			t.Fatalf("run --rm: %v", err)
		}
		if len(stub.inspectCalls) != 0 {
			t.Errorf("inspectCalls = %v, want none: --rm never touches the persistent container", stub.inspectCalls)
		}
	})
}

// TestRunPreFlightResolutionSkipsWarnings pins the cheapness of the up-front value check: it must see
// the same values the run will deliver, but it must not recompute the permission and git-safety
// warnings (which spawn git subprocesses) because those are reported from the resolution that runs
// after the image decision, and printing them twice would be the bigger mistake.
func TestRunPreFlightResolutionSkipsWarnings(t *testing.T) {
	resetRunGlobals(t)
	dir := setupProjectDirForRunTest(t)
	if err := os.MkdirAll(filepath.Join(dir, ".glovebox"), 0755); err != nil {
		t.Fatal(err)
	}
	// 0644 is readable by group and others, which is what makes the full resolution warn.
	if err := os.WriteFile(filepath.Join(dir, ".glovebox", "env"), []byte("FU34_FILE=one\n"), 0644); err != nil {
		t.Fatal(err)
	}
	overrides := []envfile.Entry{{Key: "FU34_CLI", Value: "cli"}}

	pending, err := resolveRunEnvValues(dir, overrides)
	if err != nil {
		t.Fatalf("resolveRunEnvValues: %v", err)
	}
	full, err := resolveRunEnv(dir, overrides)
	if err != nil {
		t.Fatalf("resolveRunEnv: %v", err)
	}

	if len(full.Warnings) == 0 {
		t.Fatal("this test needs a resolution that produces a warning; the setup stopped producing one")
	}
	if len(pending.Warnings) != 0 {
		t.Errorf("the pre-flight resolution reported %d warning(s) it cannot print: %v", len(pending.Warnings), pending.Warnings)
	}

	// The warning work is the only thing the pre-flight leaves out: the values it validates are the
	// values the runtime will be given.
	pendingValues, fullValues := envFileValues(pending), envFileValues(full)
	if !reflect.DeepEqual(pendingValues, fullValues) {
		t.Errorf("pre-flight validates %v but the run delivers %v", testSortedKeys(pendingValues), testSortedKeys(fullValues))
	}
	for _, name := range []string{"FU34_FILE", "FU34_CLI"} {
		if _, ok := pendingValues[name]; !ok {
			t.Errorf("pre-flight does not see %s, which the run will deliver", name)
		}
	}
	if _, ok := pendingValues["MY_API_TOKEN"]; ok {
		t.Error("host passthrough values must not be part of the pre-flight: they travel name-only, from the host")
	}
}

// testSortedKeys lists a map's keys in order, for error messages that compare two resolutions.
func testSortedKeys(values map[string]string) []string {
	keys := make([]string, 0, len(values))
	for k := range values {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
