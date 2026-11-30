package runtime

import (
	"errors"
	"strings"
	"testing"
)

func TestAppleRuntime_IDAndName(t *testing.T) {
	rt := NewApple(Stdio{})
	if rt.ID() != "apple" {
		t.Errorf("expected 'apple', got %q", rt.ID())
	}
	if rt.Name() != "Apple Containers" {
		t.Errorf("expected 'Apple Containers', got %q", rt.Name())
	}
}

func TestAppleRuntime_parseImageDigest(t *testing.T) {
	tests := []struct {
		name       string
		output     string
		want       string
		wantErr    bool
		wantNotFnd bool
	}{
		{
			name: "CLI 1.7.1 configuration.descriptor.digest",
			output: `[{
				"configuration": {"descriptor": {"digest": "sha256:6e01a9d9f1d8"}},
				"id": "6e01a9d9f1d8"
			}]`,
			want: "sha256:6e01a9d9f1d8",
		},
		{
			name:   "legacy index.digest",
			output: `[{"index": {"digest": "sha256:legacy123"}}]`,
			want:   "sha256:legacy123",
		},
		{
			name:   "id fallback without sha256 prefix",
			output: `[{"id": "abcdef123456"}]`,
			want:   "sha256:abcdef123456",
		},
		{
			name:   "id fallback with sha256 prefix",
			output: `[{"id": "sha256:abcdef123456"}]`,
			want:   "sha256:abcdef123456",
		},
		{
			name:       "empty array returns ErrImageNotFound",
			output:     `[]`,
			wantErr:    true,
			wantNotFnd: true,
		},
		{
			name:    "missing digest fields returns error",
			output:  `[{}]`,
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseImageDigest([]byte(tt.output), "glovebox:base")
			if tt.wantErr {
				if err == nil {
					t.Fatalf("expected error, got nil (digest=%q)", got)
				}
				if tt.wantNotFnd && !errors.Is(err, ErrImageNotFound) {
					t.Errorf("expected ErrImageNotFound, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tt.want {
				t.Errorf("parseImageDigest() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestAppleRuntime_isAppleNotFound(t *testing.T) {
	tests := []struct {
		output string
		want   bool
	}{
		{"Error: container not found: glovebox-nope-000", true},
		{"Error: image not found: glovebox:missing", true},
		{"NOT FOUND", true},
		{"Error: connection refused", false},
		{"", false},
	}
	for _, tt := range tests {
		if got := isAppleNotFound(tt.output); got != tt.want {
			t.Errorf("isAppleNotFound(%q) = %v, want %v", tt.output, got, tt.want)
		}
	}
}

func TestAppleRuntime_parseAppleContainerInspect(t *testing.T) {
	t.Run("CLI 1.7.1 object status with digest env and labels", func(t *testing.T) {
		raw := `[{
			"status": {"state": "running"},
			"configuration": {
				"image": {"descriptor": {"digest": "sha256:6e01a9d9"}},
				"initProcess": {"environment": ["FOO=bar=baz", "SHELL=/usr/bin/fish", "INVALID"]},
				"labels": {"glovebox.passthrough_env": "FOO"}
			}
		}]`
		st, err := parseAppleContainerInspect([]byte(raw))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !st.Exists || !st.Running {
			t.Errorf("expected Exists=true, Running=true, got %+v", st)
		}
		if st.ImageDigest != "sha256:6e01a9d9" {
			t.Errorf("ImageDigest = %q, want sha256:6e01a9d9", st.ImageDigest)
		}
		if st.Env["FOO"] != "bar=baz" || st.Env["SHELL"] != "/usr/bin/fish" {
			t.Errorf("unexpected Env: %+v", st.Env)
		}
		if st.Labels[PassthroughEnvLabel] != "FOO" {
			t.Errorf("unexpected Labels: %+v", st.Labels)
		}
	})

	t.Run("legacy string status stopped with nil labels", func(t *testing.T) {
		raw := `[{"status": "stopped", "configuration": {"image": {"descriptor": {"digest": "sha256:abc"}}}}]`
		st, err := parseAppleContainerInspect([]byte(raw))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !st.Exists || st.Running {
			t.Errorf("expected Exists=true, Running=false, got %+v", st)
		}
		if st.Labels == nil {
			t.Error("expected non-nil Labels map")
		}
	})

	t.Run("empty array returns Exists false", func(t *testing.T) {
		st, err := parseAppleContainerInspect([]byte(`[]`))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if st.Exists {
			t.Errorf("expected Exists=false for empty array, got %+v", st)
		}
	})
}

func TestAppleRuntime_buildRunArgs(t *testing.T) {
	rt := NewApple(Stdio{})

	t.Run("basic args without hostname", func(t *testing.T) {
		args := rt.buildRunArgs(RunConfig{
			ContainerName: "my-container",
			ImageName:     "my-image:latest",
			HostPath:      "/home/user/project",
			WorkspacePath: "/project",
			Hostname:      "glovebox", // should be ignored
		})

		argsStr := strings.Join(args, " ")
		for _, want := range []string{
			"run", "-it",
			"--name my-container",
			"-v /home/user/project:/project",
			"-w /project",
		} {
			if !strings.Contains(argsStr, want) {
				t.Errorf("expected %q in args, got: %s", want, argsStr)
			}
		}

		// --hostname should NOT appear (Apple Containers uses --name for hostname)
		if strings.Contains(argsStr, "--hostname") {
			t.Error("Apple Containers should not use --hostname flag")
		}

		// Image should be last
		if args[len(args)-1] != "my-image:latest" {
			t.Errorf("expected image as last arg, got %q", args[len(args)-1])
		}
	})

	t.Run("env vars sorted deterministically", func(t *testing.T) {
		args := rt.buildRunArgs(RunConfig{
			ContainerName: "test",
			ImageName:     "test:latest",
			HostPath:      "/path",
			WorkspacePath: "/workspace",
			Env:           map[string]string{"ZZZ": "last", "AAA": "first"},
		})

		argsStr := strings.Join(args, " ")
		if !strings.Contains(argsStr, "-e AAA=first") {
			t.Error("expected AAA env var in args")
		}
		if !strings.Contains(argsStr, "-e ZZZ=last") {
			t.Error("expected ZZZ env var in args")
		}

		// Verify AAA comes before ZZZ
		aIdx := strings.Index(argsStr, "AAA")
		zIdx := strings.Index(argsStr, "ZZZ")
		if aIdx > zIdx {
			t.Error("env vars should be sorted: AAA before ZZZ")
		}
	})

	t.Run("remove flag and sorted labels", func(t *testing.T) {
		args := rt.buildRunArgs(RunConfig{
			ContainerName: "test-ephemeral",
			ImageName:     "test:latest",
			HostPath:      "/path",
			WorkspacePath: "/workspace",
			Remove:        true,
			Labels:        map[string]string{"z.key": "2", "a.key": "1"},
		})

		argsStr := strings.Join(args, " ")
		if !strings.Contains(argsStr, "--rm") {
			t.Errorf("expected --rm in args, got: %s", argsStr)
		}
		if !strings.Contains(argsStr, "--label a.key=1") || !strings.Contains(argsStr, "--label z.key=2") {
			t.Errorf("expected sorted --label flags, got: %s", argsStr)
		}
		if strings.Index(argsStr, "a.key=1") > strings.Index(argsStr, "z.key=2") {
			t.Errorf("expected a.key before z.key, got: %s", argsStr)
		}
	})
}

func TestAppleRuntime_buildAttachArgs(t *testing.T) {
	rt := NewApple(Stdio{})

	t.Run("with workspacePath and custom shell", func(t *testing.T) {
		args := rt.buildAttachArgs("my-container", "/project", "/usr/bin/fish")
		want := []string{"exec", "-it", "-w", "/project", "my-container", "/usr/bin/fish"}
		if strings.Join(args, " ") != strings.Join(want, " ") {
			t.Errorf("expected %v, got %v", want, args)
		}
	})

	t.Run("empty workspacePath omits -w", func(t *testing.T) {
		args := rt.buildAttachArgs("my-container", "", "/usr/bin/fish")
		want := []string{"exec", "-it", "my-container", "/usr/bin/fish"}
		if strings.Join(args, " ") != strings.Join(want, " ") {
			t.Errorf("expected %v, got %v", want, args)
		}
	})

	t.Run("empty shell defaults to /bin/sh", func(t *testing.T) {
		args := rt.buildAttachArgs("my-container", "/project", "")
		want := []string{"exec", "-it", "-w", "/project", "my-container", "/bin/sh"}
		if strings.Join(args, " ") != strings.Join(want, " ") {
			t.Errorf("expected %v, got %v", want, args)
		}
	})
}

func TestAppleRuntime_Capabilities(t *testing.T) {
	rt := NewApple(Stdio{})
	caps := rt.Capabilities()

	if caps.SupportsDiff {
		t.Error("Apple Containers should not support diff")
	}
	if caps.SupportsCommit {
		t.Error("Apple Containers should not support commit")
	}
	if !caps.SupportsExport {
		t.Error("Apple Containers should support export")
	}
}

func TestAppleRuntime_Diff_returnsErrNotSupported(t *testing.T) {
	rt := NewApple(Stdio{})
	_, err := rt.Diff("any-container")
	if err != ErrNotSupported {
		t.Errorf("expected ErrNotSupported, got %v", err)
	}
}

func TestAppleRuntime_Commit_returnsErrNotSupported(t *testing.T) {
	rt := NewApple(Stdio{})
	err := rt.Commit("any-container", "any-image")
	if err != ErrNotSupported {
		t.Errorf("expected ErrNotSupported, got %v", err)
	}
}

func TestAppleRuntime_normalizeExitError(t *testing.T) {
	rt := NewApple(Stdio{})

	t.Run("nil error passes through", func(t *testing.T) {
		if err := rt.normalizeExitError(nil); err != nil {
			t.Errorf("expected nil, got %v", err)
		}
	})
}

func TestAppleRuntime_parseContainerRunning(t *testing.T) {
	tests := []struct {
		name   string
		output string
		want   bool
	}{
		{
			name:   "object form running",
			output: `[{"status": {"state": "running", "pid": 1234}}]`,
			want:   true,
		},
		{
			name:   "object form stopped",
			output: `[{"status": {"state": "stopped"}}]`,
			want:   false,
		},
		{
			name:   "string form running",
			output: `[{"status": "running"}]`,
			want:   true,
		},
		{
			name:   "string form stopped",
			output: `[{"status": "stopped"}]`,
			want:   false,
		},
		{
			name:   "empty array",
			output: `[]`,
			want:   false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := parseContainerRunning([]byte(tt.output))
			if got != tt.want {
				t.Errorf("parseContainerRunning(%s) = %v, want %v", tt.output, got, tt.want)
			}
		})
	}
}

func TestMatchesFilter(t *testing.T) {
	tests := []struct {
		name   string
		image  string
		filter string
		want   bool
	}{
		{"empty filter matches all", "anything:latest", "", true},
		{"exact match", "glovebox:base", "glovebox:base", true},
		{"name-only matches with tag", "glovebox:base", "glovebox", true},
		{"glob prefix match", "glovebox:base", "glovebox*", true},
		{"glob prefix no match", "other:latest", "glovebox*", false},
		{"no match", "other:latest", "glovebox", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := matchesFilter(tt.image, tt.filter)
			if got != tt.want {
				t.Errorf("matchesFilter(%q, %q) = %v, want %v", tt.image, tt.filter, got, tt.want)
			}
		})
	}
}
