package cmd

import (
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/joelhelbling/glovebox/internal/digest"
	"github.com/joelhelbling/glovebox/internal/generator"
	"github.com/joelhelbling/glovebox/internal/profile"
	"github.com/joelhelbling/glovebox/internal/runtime"
	"github.com/spf13/cobra"
)

func setupBaseProfileForBuildTest(t *testing.T) (*profile.Profile, string) {
	t.Helper()
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)

	globalPath, err := profile.GlobalPath()
	if err != nil {
		t.Fatalf("GlobalPath() error: %v", err)
	}
	gp := profile.NewProfile()
	gp.Mods = []string{"os/ubuntu"}
	df, err := generator.GenerateBase(gp.Mods)
	if err != nil {
		t.Fatalf("GenerateBase() error: %v", err)
	}
	gp.UpdateBuildInfo(digest.Calculate(df))
	gp.Build.ImageName = "glovebox:base"
	gp.SetImageDigest("docker", "sha256:built-v1")
	if err := gp.SaveTo(globalPath); err != nil {
		t.Fatalf("SaveTo() error: %v", err)
	}
	gp.IsGlobal = true
	if err := os.WriteFile(gp.DockerfilePath(), []byte(df), 0644); err != nil {
		t.Fatalf("WriteFile() error: %v", err)
	}
	return gp, df
}

func resetBuildGlobals(t *testing.T) {
	t.Helper()
	origForce := buildForce
	origGen := buildGenerate
	origBase := buildBase
	origRT := rt
	origReader := promptReader
	buildForce = false
	buildGenerate = false
	buildBase = false
	t.Cleanup(func() {
		buildForce = origForce
		buildGenerate = origGen
		buildBase = origBase
		rt = origRT
		promptReader = origReader
	})
}

func TestBuildCommitOverwriteProtection(t *testing.T) {
	t.Run("declined prompt returns ErrAborted without building or modifying files", func(t *testing.T) {
		resetBuildGlobals(t)
		gp, origDF := setupBaseProfileForBuildTest(t)

		stub := &stubRuntime{
			id:   "docker",
			name: "Docker",
			caps: runtime.Capabilities{SupportsCommit: true},
			imageDigests: map[string]string{
				"glovebox:base": "sha256:committed-v2",
			},
		}
		rt = stub
		promptReader = strings.NewReader("n\n")

		err := buildImage(gp, gp.DockerfilePath(), "glovebox:base", origDF+"\n# new line\n", "")
		if !errors.Is(err, ErrAborted) {
			t.Fatalf("expected ErrAborted, got %v", err)
		}
		if len(stub.buildCalls) != 0 {
			t.Errorf("expected no BuildImage calls on abort, got %v", stub.buildCalls)
		}
		gotDF, _ := os.ReadFile(gp.DockerfilePath())
		if string(gotDF) != origDF {
			t.Error("Dockerfile should not have been modified on abort")
		}
	})

	t.Run("EOF on prompt returns ErrAborted", func(t *testing.T) {
		resetBuildGlobals(t)
		gp, origDF := setupBaseProfileForBuildTest(t)

		rt = &stubRuntime{
			id:           "docker",
			name:         "Docker",
			caps:         runtime.Capabilities{SupportsCommit: true},
			imageDigests: map[string]string{"glovebox:base": "sha256:committed-v2"},
		}
		promptReader = strings.NewReader("")

		err := buildImage(gp, gp.DockerfilePath(), "glovebox:base", origDF, "")
		if !errors.Is(err, ErrAborted) {
			t.Fatalf("expected ErrAborted on EOF, got %v", err)
		}
	})

	t.Run("accepted prompt rebuilds and records new digest", func(t *testing.T) {
		resetBuildGlobals(t)
		gp, origDF := setupBaseProfileForBuildTest(t)

		stub := &stubRuntime{
			id:               "docker",
			name:             "Docker",
			caps:             runtime.Capabilities{SupportsCommit: true},
			imageDigests:     map[string]string{"glovebox:base": "sha256:committed-v2"},
			afterBuildDigest: map[string]string{"glovebox:base": "sha256:rebuilt-v3"},
		}
		rt = stub
		promptReader = strings.NewReader("y\n")

		if err := buildImage(gp, gp.DockerfilePath(), "glovebox:base", origDF, ""); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(stub.buildCalls) != 1 {
			t.Fatalf("expected 1 build call, got %d", len(stub.buildCalls))
		}
		reloaded, err := profile.LoadGlobal()
		if err != nil {
			t.Fatal(err)
		}
		if reloaded.GetImageDigest("docker") != "sha256:rebuilt-v3" {
			t.Errorf("recorded docker digest = %q, want sha256:rebuilt-v3", reloaded.GetImageDigest("docker"))
		}
	})

	t.Run("--force skips overwrite prompt", func(t *testing.T) {
		resetBuildGlobals(t)
		gp, origDF := setupBaseProfileForBuildTest(t)
		buildForce = true

		stub := &stubRuntime{
			id:               "docker",
			name:             "Docker",
			caps:             runtime.Capabilities{SupportsCommit: true},
			imageDigests:     map[string]string{"glovebox:base": "sha256:committed-v2"},
			afterBuildDigest: map[string]string{"glovebox:base": "sha256:forced-v4"},
		}
		rt = stub
		promptReader = strings.NewReader("") // would abort if prompted

		if err := buildImage(gp, gp.DockerfilePath(), "glovebox:base", origDF, ""); err != nil {
			t.Fatalf("unexpected error with --force: %v", err)
		}
		if len(stub.buildCalls) != 1 {
			t.Errorf("expected 1 build call, got %d", len(stub.buildCalls))
		}
	})

	t.Run("cross-runtime build on apple skips docker digest and preserves both", func(t *testing.T) {
		resetBuildGlobals(t)
		gp, origDF := setupBaseProfileForBuildTest(t)

		stub := &stubRuntime{
			id:               "apple",
			name:             "Apple Containers",
			caps:             runtime.Capabilities{SupportsCommit: false},
			imageDigests:     map[string]string{"glovebox:base": "sha256:apple-existing"},
			afterBuildDigest: map[string]string{"glovebox:base": "sha256:apple-built"},
		}
		rt = stub
		promptReader = strings.NewReader("") // would abort if false prompt triggered

		if err := buildImage(gp, gp.DockerfilePath(), "glovebox:base", origDF, ""); err != nil {
			t.Fatalf("unexpected error on cross-runtime build: %v", err)
		}
		reloaded, err := profile.LoadGlobal()
		if err != nil {
			t.Fatal(err)
		}
		if reloaded.GetImageDigest("docker") != "sha256:built-v1" {
			t.Errorf("docker digest should be preserved, got %q", reloaded.GetImageDigest("docker"))
		}
		if reloaded.GetImageDigest("apple") != "sha256:apple-built" {
			t.Errorf("apple digest = %q, want sha256:apple-built", reloaded.GetImageDigest("apple"))
		}
	})

	t.Run("--generate-only never prompts and preserves ImageDigests", func(t *testing.T) {
		resetBuildGlobals(t)
		gp, origDF := setupBaseProfileForBuildTest(t)
		buildGenerate = true

		stub := &stubRuntime{
			id:           "docker",
			name:         "Docker",
			caps:         runtime.Capabilities{SupportsCommit: true},
			imageDigests: map[string]string{"glovebox:base": "sha256:committed-v2"},
		}
		rt = stub
		promptReader = strings.NewReader("")

		if err := buildImage(gp, gp.DockerfilePath(), "glovebox:base", origDF, ""); err != nil {
			t.Fatalf("unexpected error with --generate-only: %v", err)
		}
		if len(stub.buildCalls) != 0 {
			t.Errorf("expected no build calls, got %d", len(stub.buildCalls))
		}
		reloaded, _ := profile.LoadGlobal()
		if reloaded.GetImageDigest("docker") != "sha256:built-v1" {
			t.Errorf("ImageDigests must be preserved on --generate-only, got %q", reloaded.GetImageDigest("docker"))
		}
	})

	t.Run("failed BuildImage does not overwrite recorded digests", func(t *testing.T) {
		resetBuildGlobals(t)
		gp, origDF := setupBaseProfileForBuildTest(t)

		stub := &stubRuntime{
			id:           "docker",
			name:         "Docker",
			imageDigests: map[string]string{"glovebox:base": "sha256:built-v1"},
			buildErr:     errors.New("build boom"),
		}
		rt = stub

		newDF := origDF + "\n# changed\n"
		err := buildImage(gp, gp.DockerfilePath(), "glovebox:base", newDF, "")
		if err == nil {
			t.Fatal("expected build error")
		}
		reloaded, _ := profile.LoadGlobal()
		if reloaded.Build.DockerfileDigest != digest.Calculate(origDF) {
			t.Errorf("DockerfileDigest should not update after failed build")
		}
		if reloaded.GetImageDigest("docker") != "sha256:built-v1" {
			t.Errorf("ImageDigest should not change after failed build")
		}
	})
}

func TestBuildModifiedDockerfilePrompt(t *testing.T) {
	t.Run("abort, empty, unrecognised, and EOF print Aborted once and return ErrAborted", func(t *testing.T) {
		cases := []struct {
			name  string
			input string
		}{
			{name: "abort short", input: "a\n"},
			{name: "abort full", input: "abort\n"},
			{name: "empty input", input: "\n"},
			{name: "unrecognised input", input: "invalid\n"},
			{name: "closed stdin EOF", input: ""},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				resetBuildGlobals(t)
				gp, origDF := setupBaseProfileForBuildTest(t)

				modifiedDF := origDF + "\n# manual edit\n"
				if err := os.WriteFile(gp.DockerfilePath(), []byte(modifiedDF), 0644); err != nil {
					t.Fatalf("WriteFile() error: %v", err)
				}

				stub := &stubRuntime{
					id:           "docker",
					name:         "Docker",
					imageDigests: map[string]string{"glovebox:base": "sha256:built-v1"},
				}
				rt = stub
				buildBase = true
				promptReader = strings.NewReader(tc.input)

				cmd := &cobra.Command{}
				out, runErr := captureStdout(t, func() error {
					return runBuild(cmd, nil)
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

				gotDF, err := os.ReadFile(gp.DockerfilePath())
				if err != nil {
					t.Fatalf("ReadFile() error: %v", err)
				}
				if string(gotDF) != modifiedDF {
					t.Error("Dockerfile should not have been modified on abort")
				}

				reloaded, err := profile.LoadGlobal()
				if err != nil {
					t.Fatalf("LoadGlobal() error: %v", err)
				}
				if reloaded.Build.DockerfileDigest != digest.Calculate(origDF) {
					t.Errorf("DockerfileDigest changed on abort: got %q, want %q", reloaded.Build.DockerfileDigest, digest.Calculate(origDF))
				}
				if reloaded.GetImageDigest("docker") != "sha256:built-v1" {
					t.Errorf("ImageDigest changed on abort: got %q", reloaded.GetImageDigest("docker"))
				}
			})
		}
	})

	t.Run("keep preserves modified Dockerfile and updates digest", func(t *testing.T) {
		for _, input := range []string{"k\n", "keep\n", "k"} {
			resetBuildGlobals(t)
			gp, origDF := setupBaseProfileForBuildTest(t)

			modifiedDF := origDF + "\n# manual edit\n"
			if err := os.WriteFile(gp.DockerfilePath(), []byte(modifiedDF), 0644); err != nil {
				t.Fatalf("WriteFile() error: %v", err)
			}

			stub := &stubRuntime{
				id:               "docker",
				name:             "Docker",
				imageDigests:     map[string]string{"glovebox:base": "sha256:built-v1"},
				afterBuildDigest: map[string]string{"glovebox:base": "sha256:kept-v2"},
			}
			rt = stub
			buildBase = true
			promptReader = strings.NewReader(input)

			if err := runBuild(&cobra.Command{}, nil); err != nil {
				t.Fatalf("input %q: unexpected error: %v", input, err)
			}
			if len(stub.buildCalls) != 1 {
				t.Fatalf("input %q: expected 1 build call, got %d", input, len(stub.buildCalls))
			}
			gotDF, _ := os.ReadFile(gp.DockerfilePath())
			if string(gotDF) != modifiedDF {
				t.Errorf("input %q: Dockerfile should remain modified when keeping changes", input)
			}
			reloaded, err := profile.LoadGlobal()
			if err != nil {
				t.Fatal(err)
			}
			if reloaded.Build.DockerfileDigest != digest.Calculate(modifiedDF) {
				t.Errorf("input %q: DockerfileDigest = %q, want digest of modified Dockerfile", input, reloaded.Build.DockerfileDigest)
			}
		}
	})

	t.Run("regenerate overwrites modified Dockerfile and builds", func(t *testing.T) {
		for _, input := range []string{"r\n", "regenerate\n", "r"} {
			resetBuildGlobals(t)
			gp, origDF := setupBaseProfileForBuildTest(t)

			modifiedDF := origDF + "\n# manual edit\n"
			if err := os.WriteFile(gp.DockerfilePath(), []byte(modifiedDF), 0644); err != nil {
				t.Fatalf("WriteFile() error: %v", err)
			}

			stub := &stubRuntime{
				id:               "docker",
				name:             "Docker",
				imageDigests:     map[string]string{"glovebox:base": "sha256:built-v1"},
				afterBuildDigest: map[string]string{"glovebox:base": "sha256:regen-v2"},
			}
			rt = stub
			buildBase = true
			promptReader = strings.NewReader(input)

			if err := runBuild(&cobra.Command{}, nil); err != nil {
				t.Fatalf("input %q: unexpected error: %v", input, err)
			}
			if len(stub.buildCalls) != 1 {
				t.Fatalf("input %q: expected 1 build call, got %d", input, len(stub.buildCalls))
			}
			gotDF, _ := os.ReadFile(gp.DockerfilePath())
			if string(gotDF) != origDF {
				t.Errorf("input %q: Dockerfile should be regenerated", input)
			}
			reloaded, err := profile.LoadGlobal()
			if err != nil {
				t.Fatal(err)
			}
			if reloaded.Build.DockerfileDigest != digest.Calculate(origDF) {
				t.Errorf("input %q: DockerfileDigest = %q, want digest of regenerated Dockerfile", input, reloaded.Build.DockerfileDigest)
			}
		}
	})

	t.Run("non-EOF read error is returned without printing Aborted", func(t *testing.T) {
		resetBuildGlobals(t)
		gp, origDF := setupBaseProfileForBuildTest(t)

		modifiedDF := origDF + "\n# manual edit\n"
		if err := os.WriteFile(gp.DockerfilePath(), []byte(modifiedDF), 0644); err != nil {
			t.Fatalf("WriteFile() error: %v", err)
		}

		stub := &stubRuntime{
			id:           "docker",
			name:         "Docker",
			imageDigests: map[string]string{"glovebox:base": "sha256:built-v1"},
		}
		rt = stub
		buildBase = true
		readErr := errors.New("stdin read failure")
		promptReader = iotest.ErrReader(readErr)

		out, runErr := captureStdout(t, func() error {
			return runBuild(&cobra.Command{}, nil)
		})

		if !errors.Is(runErr, readErr) {
			t.Fatalf("expected read error %v, got %v", readErr, runErr)
		}
		if errors.Is(runErr, ErrAborted) {
			t.Fatalf("did not expect ErrAborted for non-EOF read error")
		}
		if strings.Contains(out, "Aborted.") {
			t.Errorf("did not expect 'Aborted.' on non-EOF read error, got:\n%s", out)
		}
		if len(stub.buildCalls) != 0 {
			t.Errorf("expected no build calls, got %v", stub.buildCalls)
		}
	})
}

func TestBuildBuiltDockerfileDigests(t *testing.T) {
	t.Run("generate-only on fresh profile never writes BuiltDockerfileDigests", func(t *testing.T) {
		resetBuildGlobals(t)
		tmpHome := t.TempDir()
		t.Setenv("HOME", tmpHome)

		globalPath, err := profile.GlobalPath()
		if err != nil {
			t.Fatal(err)
		}
		gp := profile.NewProfile()
		gp.Mods = []string{"os/ubuntu"}
		if err := gp.SaveTo(globalPath); err != nil {
			t.Fatal(err)
		}

		stub := &stubRuntime{id: "docker", name: "Docker", imageDigests: map[string]string{}}
		rt = stub
		buildBase = true
		buildGenerate = true

		if err := runBuild(&cobra.Command{}, nil); err != nil {
			t.Fatalf("runBuild(--generate-only) error: %v", err)
		}
		if len(stub.buildCalls) != 0 {
			t.Fatalf("expected 0 build calls, got %v", stub.buildCalls)
		}

		reloaded, err := profile.LoadGlobal()
		if err != nil {
			t.Fatal(err)
		}
		if reloaded.Build.DockerfileDigest == "" {
			t.Error("expected DockerfileDigest to be populated after --generate-only")
		}
		if len(reloaded.Build.BuiltDockerfileDigests) != 0 {
			t.Errorf("--generate-only must never write BuiltDockerfileDigests, got %v", reloaded.Build.BuiltDockerfileDigests)
		}
	})

	t.Run("repro: build, add mod, generate-only keeps warning until build succeeds", func(t *testing.T) {
		resetBuildGlobals(t)
		tmpHome := t.TempDir()
		t.Setenv("HOME", tmpHome)

		globalPath, err := profile.GlobalPath()
		if err != nil {
			t.Fatal(err)
		}
		gp := profile.NewProfile()
		gp.Mods = []string{"os/ubuntu"}
		if err := gp.SaveTo(globalPath); err != nil {
			t.Fatal(err)
		}

		projectDir := t.TempDir()
		stub := &stubRuntime{
			id:               "docker",
			name:             "Docker",
			imageDigests:     map[string]string{},
			afterBuildDigest: map[string]string{"glovebox:base": "sha256:img-v1"},
		}
		rt = stub
		buildBase = true

		// 1. glovebox build
		if err := runBuild(&cobra.Command{}, nil); err != nil {
			t.Fatalf("initial build error: %v", err)
		}
		gp1, err := profile.LoadGlobal()
		if err != nil {
			t.Fatal(err)
		}
		d1 := gp1.Build.DockerfileDigest
		if gp1.GetBuiltDockerfileDigest("docker") != d1 {
			t.Fatalf("BuiltDockerfileDigests[docker] = %q, want %q", gp1.GetBuiltDockerfileDigest("docker"), d1)
		}
		if warnings := collectProfileDriftWarnings(projectDir, stub); len(warnings) != 0 {
			t.Fatalf("expected 0 warnings after build, got %v", warnings)
		}

		// 2. glovebox add <mod>
		gp1.AddMod("editors/vim-ubuntu")
		if err := gp1.Save(); err != nil {
			t.Fatal(err)
		}
		warnings := collectProfileDriftWarnings(projectDir, stub)
		if len(warnings) != 1 || !strings.Contains(warnings[0], "Base profile has changed") {
			t.Fatalf("expected profile changed warning after add, got %v", warnings)
		}

		// 3. glovebox build --generate-only
		buildGenerate = true
		if err := runBuild(&cobra.Command{}, nil); err != nil {
			t.Fatalf("generate-only error: %v", err)
		}
		buildGenerate = false

		gp2, err := profile.LoadGlobal()
		if err != nil {
			t.Fatal(err)
		}
		d2 := gp2.Build.DockerfileDigest
		if d2 == d1 {
			t.Fatal("expected DockerfileDigest to change after adding mod and regenerating")
		}
		if gp2.GetBuiltDockerfileDigest("docker") != d1 {
			t.Errorf("--generate-only must preserve previous BuiltDockerfileDigests[docker]=%q, got %q", d1, gp2.GetBuiltDockerfileDigest("docker"))
		}

		// Both run drift warnings and status must still warn
		warnings = collectProfileDriftWarnings(projectDir, stub)
		if len(warnings) != 1 || !strings.Contains(warnings[0], "Base Dockerfile has been regenerated since the base image was last built") {
			t.Fatalf("expected regenerated-not-rebuilt warning after --generate-only, got %v", warnings)
		}
		baseSec := buildBaseSection(gp2)
		var sawUpToDate, sawRegenerated bool
		for _, item := range baseSec.Items {
			if item.Value == "Up to date" {
				sawUpToDate = true
			}
			if item.Value == "Dockerfile regenerated; image not rebuilt" {
				sawRegenerated = true
			}
		}
		if sawUpToDate {
			t.Errorf("status must not show 'Up to date' after --generate-only, items: %+v", baseSec.Items)
		}
		if !sawRegenerated {
			t.Errorf("expected 'Dockerfile regenerated; image not rebuilt' in status, items: %+v", baseSec.Items)
		}

		// Failed build must keep BuiltDockerfileDigests at d1 and keep warning
		stub.buildErr = errors.New("build boom")
		if err := runBuild(&cobra.Command{}, nil); err == nil {
			t.Fatal("expected build error")
		}
		stub.buildErr = nil
		gpFailed, _ := profile.LoadGlobal()
		if gpFailed.GetBuiltDockerfileDigest("docker") != d1 {
			t.Errorf("failed build must not update BuiltDockerfileDigests[docker], got %q, want %q", gpFailed.GetBuiltDockerfileDigest("docker"), d1)
		}
		if warnings := collectProfileDriftWarnings(projectDir, stub); len(warnings) != 1 {
			t.Errorf("expected warning to remain after failed build, got %v", warnings)
		}

		// 4. Successful glovebox build clears warning
		stub.afterBuildDigest["glovebox:base"] = "sha256:img-v2"
		if err := runBuild(&cobra.Command{}, nil); err != nil {
			t.Fatalf("rebuild error: %v", err)
		}
		gp3, err := profile.LoadGlobal()
		if err != nil {
			t.Fatal(err)
		}
		if gp3.GetBuiltDockerfileDigest("docker") != d2 {
			t.Errorf("BuiltDockerfileDigests[docker] = %q, want %q after rebuild", gp3.GetBuiltDockerfileDigest("docker"), d2)
		}
		if warnings := collectProfileDriftWarnings(projectDir, stub); len(warnings) != 0 {
			t.Errorf("expected 0 warnings after successful rebuild, got %v", warnings)
		}
	})

	t.Run("cross-runtime build records active runtime built digest without clobbering others", func(t *testing.T) {
		resetBuildGlobals(t)
		gp, origDF := setupBaseProfileForBuildTest(t)
		origDigest := digest.Calculate(origDF)
		gp.SetBuiltDockerfileDigest("docker", "sha256:older-docker-df")
		if err := gp.Save(); err != nil {
			t.Fatal(err)
		}

		stub := &stubRuntime{
			id:               "apple",
			name:             "Apple Containers",
			imageDigests:     map[string]string{"glovebox:base": "sha256:apple-old"},
			afterBuildDigest: map[string]string{"glovebox:base": "sha256:apple-new"},
		}
		rt = stub
		buildBase = true

		if err := runBuild(&cobra.Command{}, nil); err != nil {
			t.Fatalf("apple build error: %v", err)
		}

		reloaded, err := profile.LoadGlobal()
		if err != nil {
			t.Fatal(err)
		}
		if reloaded.GetBuiltDockerfileDigest("apple") != origDigest {
			t.Errorf("apple built dockerfile digest = %q, want %q", reloaded.GetBuiltDockerfileDigest("apple"), origDigest)
		}
		if reloaded.GetBuiltDockerfileDigest("docker") != "sha256:older-docker-df" {
			t.Errorf("docker built dockerfile digest should be preserved, got %q", reloaded.GetBuiltDockerfileDigest("docker"))
		}
	})
}

// executeBuildArgs drives the real `glovebox build` command through the real root command.
func executeBuildArgs(t *testing.T, args ...string) error {
	t.Helper()

	resetBuildGlobals(t)
	rootCmd.SetArgs(append([]string{"build"}, args...))
	t.Cleanup(func() { rootCmd.SetArgs(nil) })
	return rootCmd.Execute()
}

// TestBuildChatterStaysOnStdoutOutsideCommandMode pins the other half of the chatter split: when
// no command owns stdout, glovebox's own build chatter is still printed on stdout exactly as it
// was before `glovebox run -- <command>` existed.
func TestBuildChatterStaysOnStdoutOutsideCommandMode(t *testing.T) {
	// The lines the auto-build path prints: generated Dockerfile, build start, build success.
	wantChatter := func(t *testing.T, stream, label string, imageName string) {
		t.Helper()
		for _, want := range []string{
			"Generated Dockerfile",
			"Building image " + imageName,
			"Image " + imageName + " built successfully",
		} {
			if !strings.Contains(stream, want) {
				t.Errorf("expected %s to contain %q, got %s:\n%s", label, want, label, stream)
			}
		}
	}

	t.Run("plain 'glovebox build' chatter lands on stdout", func(t *testing.T) {
		resetRunGlobals(t) // also clears chatterToStderr
		chatterToStderr = false
		dir := setupProjectDirForRunTest(t) // HOME with a global profile, no project profile
		t.Chdir(dir)

		rt = &stubRuntime{
			id:               "docker",
			name:             "Docker",
			imageDigests:     map[string]string{},
			afterBuildDigest: map[string]string{"glovebox:base": "sha256:base-built"},
		}

		stdout, stderr, err := captureRunStreams(t, func() error {
			return executeBuildArgs(t)
		})
		if err != nil {
			t.Fatalf("build: %v\nstdout:\n%s\nstderr:\n%s", err, stdout, stderr)
		}
		wantChatter(t, stdout, "stdout", "glovebox:base")
		if stderr != "" {
			t.Errorf("nothing of a plain build should move to stderr, got:\n%s", stderr)
		}
	})

	t.Run("an interactive run that auto-builds prints its chatter on stdout", func(t *testing.T) {
		resetRunGlobals(t)
		chatterToStderr = false
		dir := setupProjectDirForRunTest(t)
		imageName := setupProjectProfileForRunTest(t, dir, []string{"os/ubuntu", "tools/tmux-ubuntu"})

		stub := newCommandStubForRunTest(dir, &runtime.ContainerState{Exists: false})
		stub.afterBuildDigest = map[string]string{imageName: "sha256:project-built"}
		stub.runOutput = "hello\n"
		rt = stub

		stdout, stderr, err := captureRunStreams(t, func() error {
			return executeRunArgs(t, dir)
		})
		if err != nil {
			t.Fatalf("run: %v\nstdout:\n%s\nstderr:\n%s", err, stdout, stderr)
		}
		wantChatter(t, stdout, "stdout", imageName)
		if strings.Contains(stderr, "Generated Dockerfile") || strings.Contains(stderr, "Building image") {
			t.Errorf("interactive build chatter must not move to stderr, got:\n%s", stderr)
		}
	})
}

// pipeStdinForTest replaces os.Stdin (and promptReader) with a pipe that already holds data, so a
// test can prove that a prompt never read it. The returned func closes the write end and reports
// what is still unread.
func pipeStdinForTest(t *testing.T, data string) func() string {
	t.Helper()

	readEnd, writeEnd, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe() error: %v", err)
	}
	if _, err := writeEnd.WriteString(data); err != nil {
		t.Fatalf("writing piped stdin: %v", err)
	}

	origStdin := os.Stdin
	os.Stdin = readEnd
	promptReader = readEnd
	t.Cleanup(func() {
		os.Stdin = origStdin
		_ = readEnd.Close()
	})

	return func() string {
		_ = writeEnd.Close()
		leftover, err := io.ReadAll(readEnd)
		if err != nil {
			t.Fatalf("reading leftover stdin: %v", err)
		}
		return string(leftover)
	}
}

const pipedCommandInput = "DATA1\nDATA2\n"

// TestBuildConfirmationsInCommandMode covers the two confirmations the auto-build path can reach:
// the commit-overwrite prompt and the modified-Dockerfile action prompt. While a `--` command owns
// stdin they must explain, not ask - and they must not read a single byte of that stdin. With no
// command they behave exactly as they always have.
func TestBuildConfirmationsInCommandMode(t *testing.T) {
	// overwriteStub reports an image that changed since the last 'glovebox build', which is what
	// makes buildImage ask "Proceed with rebuild? [y/N]".
	overwriteStub := func() *stubRuntime {
		return &stubRuntime{
			id:           "docker",
			name:         "Docker",
			caps:         runtime.Capabilities{SupportsCommit: true},
			imageDigests: map[string]string{"glovebox:base": "sha256:committed-v2"},
		}
	}

	// modifiedDFProfile records the generated Dockerfile's digest and then edits the Dockerfile on
	// disk, which is what makes buildImage call promptBuildAction.
	modifiedDFProfile := func(t *testing.T) (*profile.Profile, string, string) {
		t.Helper()
		gp, origDF := setupBaseProfileForBuildTest(t)
		gp.UpdateBuildInfo(digest.Calculate(origDF))
		gp.Build.ImageName = "glovebox:base"
		if err := gp.Save(); err != nil {
			t.Fatal(err)
		}
		edited := origDF + "\n# hand edit\n"
		if err := os.WriteFile(gp.DockerfilePath(), []byte(edited), 0644); err != nil {
			t.Fatal(err)
		}
		// origDF stays the content a build would generate; edited is what is on disk.
		return gp, origDF, edited
	}

	// The stub reports the current image digest exactly as the profile recorded it, so the
	// commit-overwrite prompt is skipped and the modified-Dockerfile prompt is reached.
	unmodifiedImageStub := func() *stubRuntime {
		return &stubRuntime{
			id:           "docker",
			name:         "Docker",
			caps:         runtime.Capabilities{SupportsCommit: true},
			imageDigests: map[string]string{"glovebox:base": "sha256:built-v1"},
		}
	}

	t.Run("commit-overwrite prompt explains instead of consuming the command's stdin", func(t *testing.T) {
		resetBuildGlobals(t)
		resetRunGlobals(t) // saves and restores chatterToStderr and promptReader too
		chatterToStderr = true
		gp, origDF := setupBaseProfileForBuildTest(t)

		stub := overwriteStub()
		rt = stub
		leftover := pipeStdinForTest(t, pipedCommandInput)

		stdout, stderr, err := captureRunStreams(t, func() error {
			return buildImage(gp, gp.DockerfilePath(), "glovebox:base", origDF, "")
		})

		if !errors.Is(err, errStdinOwnedByCommand) {
			t.Fatalf("error = %v, want the stdin-owned-by-command error", err)
		}
		if !strings.Contains(err.Error(), "glovebox build") {
			t.Errorf("error = %v, want guidance to run 'glovebox build' first", err)
		}
		if got := leftover(); got != pipedCommandInput {
			t.Errorf("piped stdin was consumed, leftover = %q", got)
		}
		if strings.Contains(stdout, "Proceed with rebuild?") || strings.Contains(stderr, "Proceed with rebuild?") {
			t.Errorf("nothing should have been prompted, stdout:\n%s\nstderr:\n%s", stdout, stderr)
		}
		if stdout != "" {
			t.Errorf("stdout = %q, want nothing while a command owns it", stdout)
		}
		if len(stub.buildCalls) != 0 {
			t.Errorf("no image should be built, got %v", stub.buildCalls)
		}
		if got, _ := os.ReadFile(gp.DockerfilePath()); string(got) != origDF {
			t.Error("the Dockerfile should not have been modified")
		}
		reloaded, err := profile.LoadGlobal()
		if err != nil {
			t.Fatal(err)
		}
		if reloaded.GetImageDigest("docker") != "sha256:built-v1" {
			t.Errorf("recorded digest = %q, want sha256:built-v1 (untouched)", reloaded.GetImageDigest("docker"))
		}
	})

	t.Run("modified-Dockerfile action prompt explains instead of consuming the command's stdin", func(t *testing.T) {
		resetBuildGlobals(t)
		resetRunGlobals(t)
		chatterToStderr = true
		gp, origDF, edited := modifiedDFProfile(t)

		stub := unmodifiedImageStub()
		rt = stub
		leftover := pipeStdinForTest(t, pipedCommandInput)

		stdout, stderr, err := captureRunStreams(t, func() error {
			return buildImage(gp, gp.DockerfilePath(), "glovebox:base", origDF, "")
		})

		if !errors.Is(err, errStdinOwnedByCommand) {
			t.Fatalf("error = %v, want the stdin-owned-by-command error", err)
		}
		if !strings.Contains(err.Error(), "glovebox build") {
			t.Errorf("error = %v, want guidance to run 'glovebox build' first", err)
		}
		if got := leftover(); got != pipedCommandInput {
			t.Errorf("piped stdin was consumed, leftover = %q", got)
		}
		for _, promptText := range []string{"Proceed?", "[r]egenerate"} {
			if strings.Contains(stdout, promptText) || strings.Contains(stderr, promptText) {
				t.Errorf("nothing should have been prompted, stdout:\n%s\nstderr:\n%s", stdout, stderr)
			}
		}
		if stdout != "" {
			t.Errorf("stdout = %q, want nothing while a command owns it", stdout)
		}
		if len(stub.buildCalls) != 0 {
			t.Errorf("no image should be built, got %v", stub.buildCalls)
		}
		if got, _ := os.ReadFile(gp.DockerfilePath()); string(got) != edited {
			t.Error("the hand-edited Dockerfile should not have been overwritten")
		}
	})

	t.Run("both prompts still work when no command owns stdin", func(t *testing.T) {
		t.Run("commit-overwrite prompt still asks and aborts on a decline", func(t *testing.T) {
			resetBuildGlobals(t)
			resetRunGlobals(t)
			gp, origDF := setupBaseProfileForBuildTest(t)

			stub := overwriteStub()
			rt = stub
			promptReader = strings.NewReader("n\n")

			stdout, _, err := captureRunStreams(t, func() error {
				return buildImage(gp, gp.DockerfilePath(), "glovebox:base", origDF, "")
			})
			if !errors.Is(err, ErrAborted) {
				t.Fatalf("error = %v, want ErrAborted", err)
			}
			if !strings.Contains(stdout, "Proceed with rebuild? [y/N]: ") {
				t.Errorf("expected the prompt on stdout, got:\n%s", stdout)
			}
			if len(stub.buildCalls) != 0 {
				t.Errorf("no image should be built, got %v", stub.buildCalls)
			}
		})

		t.Run("modified-Dockerfile prompt still asks and keeps the edits on [k]", func(t *testing.T) {
			resetBuildGlobals(t)
			resetRunGlobals(t)
			gp, origDF, edited := modifiedDFProfile(t)

			stub := unmodifiedImageStub()
			rt = stub
			promptReader = strings.NewReader("k\n")

			stdout, _, err := captureRunStreams(t, func() error {
				return buildImage(gp, gp.DockerfilePath(), "glovebox:base", origDF, "")
			})
			if err != nil {
				t.Fatalf("buildImage: %v\nstdout:\n%s", err, stdout)
			}
			if !strings.Contains(stdout, "Proceed? [r]egenerate / [k]eep changes / [a]bort: ") {
				t.Errorf("expected the prompt on stdout, got:\n%s", stdout)
			}
			if !strings.Contains(stdout, "Keeping current Dockerfile") {
				t.Errorf("expected the keep confirmation on stdout, got:\n%s", stdout)
			}
			if got, _ := os.ReadFile(gp.DockerfilePath()); string(got) != edited {
				t.Error("the hand-edited Dockerfile should be kept")
			}
		})
	})
}

// TestBuildChatterColourShapes pins the ANSI shape of the build chatter call sites that were whole-line
// Println calls before the chatter helpers existed: fatih/color writes the colour reset before the
// newline it appends for Println and after it for Printf. The bytes come from the real build path with
// colour forced, so a site drifting to the other shape fails.
func TestBuildChatterColourShapes(t *testing.T) {
	// A profile whose recorded Dockerfile digest no longer matches the file on disk is what makes
	// buildImage ask, and answering [k] prints the whole-line green confirmation.
	t.Run("whole-line green confirmation closes the colour before the newline", func(t *testing.T) {
		resetBuildGlobals(t)
		resetRunGlobals(t) // saves and restores chatterToStderr and promptReader too

		gp, origDF := setupBaseProfileForBuildTest(t)
		gp.UpdateBuildInfo(digest.Calculate(origDF))
		gp.Build.ImageName = "glovebox:base"
		if err := gp.Save(); err != nil {
			t.Fatal(err)
		}
		edited := origDF + "\n# hand edit\n"
		if err := os.WriteFile(gp.DockerfilePath(), []byte(edited), 0644); err != nil {
			t.Fatal(err)
		}

		// The image digest matches what the profile recorded, so the commit-overwrite prompt is
		// skipped and the modified-Dockerfile prompt is reached.
		rt = &stubRuntime{
			id:           "docker",
			name:         "Docker",
			caps:         runtime.Capabilities{SupportsCommit: true},
			imageDigests: map[string]string{"glovebox:base": "sha256:built-v1"},
		}
		promptReader = strings.NewReader("k\n")
		forceColourForTest(t)

		stdout, stderr, err := captureRunStreams(t, func() error {
			return buildImage(gp, gp.DockerfilePath(), "glovebox:base", origDF, "")
		})
		if err != nil {
			t.Fatalf("buildImage: %v\nstdout:\n%s\nstderr:\n%s", err, stdout, stderr)
		}

		// chatterGreenln -> colorGreen.Println: colour, text, reset, then the newline.
		const want = "\x1b[32m✓ Keeping current Dockerfile and updating digest\x1b[0m\n"
		if !strings.Contains(stdout, want) {
			t.Errorf("stdout does not contain %q (reset before the newline), got:\n%q", want, stdout)
		}
		const wrong = "\x1b[32m✓ Keeping current Dockerfile and updating digest\n\x1b[0m"
		if strings.Contains(stdout, wrong) {
			t.Error("this site has gone back to a Printf-shaped chatter call; the reset must close the line")
		}

		// The build success line next to it was Printf-shaped all along and stays that way.
		const wantPrintf = "\x1b[32m\n✓ Image glovebox:base built successfully\n\x1b[0m"
		if !strings.Contains(stdout, wantPrintf) {
			t.Errorf("stdout does not contain %q (reset after the newline), got:\n%q", wantPrintf, stdout)
		}
	})

	// The two rebuild warnings in buildImage are whole lines, and the line above each of them
	// ("⚠ Image ... has been/has changed ...") is genuinely Printf-shaped, so both shapes show up in
	// one capture.
	overwriteWarnings := func(t *testing.T, caps runtime.Capabilities, want, wrong string) {
		t.Helper()
		resetBuildGlobals(t)
		resetRunGlobals(t) // saves and restores chatterToStderr and promptReader too
		chatterToStderr = false

		gp, origDF := setupBaseProfileForBuildTest(t)
		// The current image digest differs from the one the profile recorded, which is what makes
		// buildImage warn before asking "Proceed with rebuild?".
		rt = &stubRuntime{
			id:           "docker",
			name:         "Docker",
			caps:         caps,
			imageDigests: map[string]string{"glovebox:base": "sha256:committed-v2"},
		}
		promptReader = strings.NewReader("n\n") // decline: the warning prints, then the build aborts
		forceColourForTest(t)

		stdout, stderr, err := captureRunStreams(t, func() error {
			return buildImage(gp, gp.DockerfilePath(), "glovebox:base", origDF, "")
		})
		if !errors.Is(err, ErrAborted) {
			t.Fatalf("expected the declined rebuild to abort, got %v\nstdout:\n%s\nstderr:\n%s", err, stdout, stderr)
		}

		if !strings.Contains(stdout, want) {
			t.Errorf("stdout does not contain %q (reset before the newline), got:\n%q", want, stdout)
		}
		if strings.Contains(stdout, wrong) {
			t.Error("this site has gone back to a Printf-shaped chatter call; the reset must close the line")
		}
	}

	t.Run("whole-line commit-overwrite warning closes the colour before the newline", func(t *testing.T) {
		overwriteWarnings(t,
			runtime.Capabilities{SupportsCommit: true},
			"\x1b[33m  Rebuilding from the Dockerfile will overwrite those committed changes.\x1b[0m\n",
			"\x1b[33m  Rebuilding from the Dockerfile will overwrite those committed changes.\n\x1b[0m",
		)
	})

	t.Run("whole-line warning for a runtime without commit support closes the colour before the newline", func(t *testing.T) {
		overwriteWarnings(t,
			runtime.Capabilities{SupportsCommit: false},
			"\x1b[33m  Rebuilding from the Dockerfile will replace the current image.\x1b[0m\n",
			"\x1b[33m  Rebuilding from the Dockerfile will replace the current image.\n\x1b[0m",
		)
	})

	// 'glovebox build' for a project whose base image has moved on prints a whole-line yellow warning
	// from buildProjectImage, followed by a plain uncoloured line.
	t.Run("whole-line changed-base-image warning closes the colour before the newline", func(t *testing.T) {
		resetRunGlobals(t) // also clears chatterToStderr, so a plain build stays on stdout
		chatterToStderr = false
		dir := setupProjectDirForRunTest(t)
		t.Chdir(dir)
		imageName := setupProjectProfileForRunTest(t, dir, []string{"tools/tmux-ubuntu"})

		// The project remembers a base digest that no longer matches the image on the runtime.
		pp, err := profile.LoadProject(dir)
		if err != nil {
			t.Fatal(err)
		}
		pp.SetBaseDigest("docker", "sha256:old-base")
		if err := pp.Save(); err != nil {
			t.Fatal(err)
		}

		rt = &stubRuntime{
			id:               "docker",
			name:             "Docker",
			caps:             runtime.Capabilities{SupportsCommit: true},
			imageDigests:     map[string]string{"glovebox:base": "sha256:new-base"},
			afterBuildDigest: map[string]string{imageName: "sha256:project-built"},
		}
		forceColourForTest(t)

		stdout, stderr, err := captureRunStreams(t, func() error {
			return executeBuildArgs(t)
		})
		if err != nil {
			t.Fatalf("build: %v\nstdout:\n%s\nstderr:\n%s", err, stdout, stderr)
		}

		const want = "\x1b[33m⚠ Base image has changed since last build\x1b[0m\n"
		if !strings.Contains(stdout, want) {
			t.Errorf("stdout does not contain %q (reset before the newline), got:\n%q", want, stdout)
		}
		const wrong = "\x1b[33m⚠ Base image has changed since last build\n\x1b[0m"
		if strings.Contains(stdout, wrong) {
			t.Error("this site has gone back to a Printf-shaped chatter call; the reset must close the line")
		}
		if !strings.Contains(stdout, "Project image will be rebuilt with new base.\n") {
			t.Errorf("stdout does not contain the plain line under the warning, got:\n%q", stdout)
		}
	})
}
