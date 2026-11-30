package cmd

import (
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/joelhelbling/glovebox/internal/digest"
	"github.com/joelhelbling/glovebox/internal/generator"
	"github.com/joelhelbling/glovebox/internal/profile"
	"github.com/joelhelbling/glovebox/internal/runtime"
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
