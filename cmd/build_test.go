package cmd

import (
	"errors"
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
