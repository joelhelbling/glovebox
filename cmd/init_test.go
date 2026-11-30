package cmd

import (
	"bufio"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/joelhelbling/glovebox/internal/profile"
)

func resetInitGlobals(t *testing.T) {
	t.Helper()
	origBase := initBase
	origPreset := initPreset
	origOS := initOS
	origMods := initMods
	origYes := initYes
	origReader := promptReader
	initBase = false
	initPreset = ""
	initOS = ""
	initMods = nil
	initYes = false
	t.Cleanup(func() {
		initBase = origBase
		initPreset = origPreset
		initOS = origOS
		initMods = origMods
		initYes = origYes
		promptReader = origReader
	})
}

func TestSimplifyModName(t *testing.T) {
	tests := []struct {
		modID      string
		selectedOS string
		want       string
	}{
		{"shells/zsh-ubuntu", "ubuntu", "zsh"},
		{"editors/vim-fedora", "fedora", "vim"},
		{"shells/fish-alpine", "alpine", "fish"},
		{"tools/homebrew-ubuntu", "ubuntu", "homebrew"},
		{"shells/zsh-ubuntu", "fedora", "zsh-ubuntu"},
		{"shells/zsh-ubuntu", "", "zsh-ubuntu"},
		{"zsh-ubuntu", "ubuntu", "zsh"},
	}

	for _, tt := range tests {
		got := simplifyModName(tt.modID, tt.selectedOS)
		if got != tt.want {
			t.Errorf("simplifyModName(%q, %q) = %q, want %q", tt.modID, tt.selectedOS, got, tt.want)
		}
	}
}

func TestInitHiddenGlobalFlag(t *testing.T) {
	f := initCmd.Flags().Lookup("global")
	if f == nil {
		t.Fatal("expected --global flag on initCmd")
	}
	if !f.Hidden {
		t.Error("expected --global flag on initCmd to be hidden")
	}
}

func TestOfferPostInitOptionsEOF(t *testing.T) {
	// EOF on stdin should not trigger a build; it should show next steps and return cleanly.
	reader := bufio.NewReader(strings.NewReader(""))
	offerPostInitOptions(reader, "/tmp/profile.yaml", true)
}

func TestCollectSuggestedEnv(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)

	t.Run("deduplicates across selected mods for base profile", func(t *testing.T) {
		got := collectSuggestedEnv([]string{"ai/claude-code", "ai/opencode", "ai/gemini-cli"}, true)
		want := []string{"ANTHROPIC_API_KEY", "OPENAI_API_KEY", "GEMINI_API_KEY"}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("collectSuggestedEnv() = %v, want %v", got, want)
		}
	})

	t.Run("excludes vars already in global profile for project profile", func(t *testing.T) {
		globalPath, _ := profile.GlobalPath()
		gp := profile.NewProfile()
		gp.Mods = []string{"os/ubuntu"}
		gp.PassthroughEnv = []string{"ANTHROPIC_API_KEY"}
		if err := gp.SaveTo(globalPath); err != nil {
			t.Fatalf("SaveTo(global) error: %v", err)
		}

		got := collectSuggestedEnv([]string{"ai/claude-code", "ai/opencode"}, false)
		want := []string{"OPENAI_API_KEY"}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("collectSuggestedEnv() = %v, want %v", got, want)
		}
	})
}

func TestPromptSuggestedEnv(t *testing.T) {
	vars := []string{"ANTHROPIC_API_KEY"}

	t.Run("defaults to no on empty input", func(t *testing.T) {
		got := promptSuggestedEnv(bufio.NewReader(strings.NewReader("\n")), vars)
		if len(got) != 0 {
			t.Errorf("expected nil on empty input, got %v", got)
		}
	})

	t.Run("defaults to no on EOF", func(t *testing.T) {
		got := promptSuggestedEnv(bufio.NewReader(strings.NewReader("")), vars)
		if len(got) != 0 {
			t.Errorf("expected nil on EOF, got %v", got)
		}
	})

	t.Run("accepts yes", func(t *testing.T) {
		got := promptSuggestedEnv(bufio.NewReader(strings.NewReader("y\n")), vars)
		if !reflect.DeepEqual(got, vars) {
			t.Errorf("expected %v on 'y', got %v", vars, got)
		}
	})
}

func TestInitPresets(t *testing.T) {
	tests := []struct {
		name     string
		preset   string
		osName   string
		wantMods []string
	}{
		{
			name:   "minimal on default ubuntu",
			preset: "minimal",
			wantMods: []string{
				"os/ubuntu",
				"shells/bash",
				"editors/vim-ubuntu",
			},
		},
		{
			name:   "standard on default ubuntu",
			preset: "standard",
			wantMods: []string{
				"os/ubuntu",
				"shells/zsh-ubuntu",
				"editors/neovim-ubuntu",
				"tools/mise",
			},
		},
		{
			name:   "ai on default ubuntu",
			preset: "ai",
			wantMods: []string{
				"os/ubuntu",
				"shells/zsh-ubuntu",
				"editors/neovim-ubuntu",
				"tools/mise",
				"ai/claude-code",
			},
		},
		{
			name:   "ai on alpine selects claude-code-alpine",
			preset: "ai",
			osName: "alpine",
			wantMods: []string{
				"os/alpine",
				"shells/zsh-alpine",
				"editors/neovim-alpine",
				"tools/mise",
				"ai/claude-code-alpine",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resetInitGlobals(t)
			t.Setenv("HOME", t.TempDir())
			promptReader = strings.NewReader("") // must remain completely non-interactive

			initBase = true
			initPreset = tt.preset
			initOS = tt.osName

			if err := runInit(nil, nil); err != nil {
				t.Fatalf("runInit() error: %v", err)
			}

			gp, err := profile.LoadGlobal()
			if err != nil {
				t.Fatalf("LoadGlobal() error: %v", err)
			}
			if gp == nil {
				t.Fatal("expected global profile to be created")
			}
			if !reflect.DeepEqual(gp.Mods, tt.wantMods) {
				t.Errorf("gp.Mods = %v, want %v", gp.Mods, tt.wantMods)
			}
		})
	}
}

func TestInitPresetAndModsCombinationAndDedup(t *testing.T) {
	t.Run("preset plus mods deduplicates preserving order", func(t *testing.T) {
		resetInitGlobals(t)
		t.Setenv("HOME", t.TempDir())
		promptReader = strings.NewReader("")

		initBase = true
		initPreset = "minimal"
		initMods = []string{"editors/vim", "tmux", "shells/bash", "tmux"}

		if err := runInit(nil, nil); err != nil {
			t.Fatalf("runInit() error: %v", err)
		}

		gp, err := profile.LoadGlobal()
		if err != nil || gp == nil {
			t.Fatalf("LoadGlobal() = (%v, %v)", gp, err)
		}
		want := []string{"os/ubuntu", "shells/bash", "editors/vim-ubuntu", "tools/tmux-ubuntu"}
		if !reflect.DeepEqual(gp.Mods, want) {
			t.Errorf("gp.Mods = %v, want %v", gp.Mods, want)
		}
	})

	t.Run("base --mods with explicit os/alpine uses alpine for all mods", func(t *testing.T) {
		resetInitGlobals(t)
		t.Setenv("HOME", t.TempDir())
		promptReader = strings.NewReader("")

		initBase = true
		initMods = []string{"vim", "os/alpine", "ai/claude-code"}

		if err := runInit(nil, nil); err != nil {
			t.Fatalf("runInit() error: %v", err)
		}

		gp, err := profile.LoadGlobal()
		if err != nil || gp == nil {
			t.Fatalf("LoadGlobal() = (%v, %v)", gp, err)
		}
		want := []string{"os/alpine", "editors/vim-alpine", "ai/claude-code-alpine"}
		if !reflect.DeepEqual(gp.Mods, want) {
			t.Errorf("gp.Mods = %v, want %v", gp.Mods, want)
		}
	})

	t.Run("project --mods rejects OS mod", func(t *testing.T) {
		resetInitGlobals(t)
		t.Setenv("HOME", t.TempDir())
		globalPath, _ := profile.GlobalPath()
		gp := profile.NewProfile()
		gp.Mods = []string{"os/ubuntu"}
		if err := gp.SaveTo(globalPath); err != nil {
			t.Fatal(err)
		}

		initBase = false
		initMods = []string{"os/alpine"}

		err := runInit(nil, nil)
		if err == nil || !strings.Contains(err.Error(), "project profiles cannot include OS mod") {
			t.Fatalf("expected OS mod rejection error, got %v", err)
		}
	})
}

func TestInitFlagValidationErrors(t *testing.T) {
	t.Run("unknown preset returns error", func(t *testing.T) {
		resetInitGlobals(t)
		t.Setenv("HOME", t.TempDir())
		initBase = true
		initPreset = "turbo"

		err := runInit(nil, nil)
		if err == nil || !strings.Contains(err.Error(), `unknown preset "turbo"`) {
			t.Fatalf("expected unknown preset error, got %v", err)
		}
	})

	t.Run("--os without --base returns error", func(t *testing.T) {
		resetInitGlobals(t)
		t.Setenv("HOME", t.TempDir())
		initBase = false
		initOS = "alpine"

		err := runInit(nil, nil)
		if err == nil || !strings.Contains(err.Error(), "--os can only be used with --base") {
			t.Fatalf("expected --os without --base error, got %v", err)
		}
	})

	t.Run("invalid --os returns error", func(t *testing.T) {
		resetInitGlobals(t)
		t.Setenv("HOME", t.TempDir())
		initBase = true
		initOS = "arch"

		err := runInit(nil, nil)
		if err == nil || !strings.Contains(err.Error(), `invalid OS "arch"`) {
			t.Fatalf("expected invalid OS error, got %v", err)
		}
	})

	t.Run("--yes on project profile without --preset or --mods returns error", func(t *testing.T) {
		resetInitGlobals(t)
		t.Setenv("HOME", t.TempDir())
		globalPath, _ := profile.GlobalPath()
		gp := profile.NewProfile()
		gp.Mods = []string{"os/ubuntu"}
		if err := gp.SaveTo(globalPath); err != nil {
			t.Fatal(err)
		}

		initBase = false
		initYes = true

		err := runInit(nil, nil)
		if err == nil || !strings.Contains(err.Error(), "--yes on a project profile requires --preset or --mods") {
			t.Fatalf("expected project --yes error, got %v", err)
		}
	})

	t.Run("--yes on base profile defaults to standard preset", func(t *testing.T) {
		resetInitGlobals(t)
		t.Setenv("HOME", t.TempDir())
		promptReader = strings.NewReader("")

		initBase = true
		initYes = true

		if err := runInit(nil, nil); err != nil {
			t.Fatalf("runInit() error: %v", err)
		}
		gp, err := profile.LoadGlobal()
		if err != nil || gp == nil {
			t.Fatalf("LoadGlobal() = (%v, %v)", gp, err)
		}
		want := []string{"os/ubuntu", "shells/zsh-ubuntu", "editors/neovim-ubuntu", "tools/mise"}
		if !reflect.DeepEqual(gp.Mods, want) {
			t.Errorf("gp.Mods = %v, want %v", gp.Mods, want)
		}
	})
}

func TestInitYesOverwritesExistingProfile(t *testing.T) {
	t.Run("without --yes declining or EOF aborts and preserves profile", func(t *testing.T) {
		for _, input := range []string{"n\n", ""} {
			resetInitGlobals(t)
			t.Setenv("HOME", t.TempDir())

			globalPath, _ := profile.GlobalPath()
			orig := profile.NewProfile()
			orig.Mods = []string{"os/fedora", "shells/bash"}
			if err := orig.SaveTo(globalPath); err != nil {
				t.Fatal(err)
			}

			initBase = true
			initPreset = "minimal"
			promptReader = strings.NewReader(input)

			err := runInit(nil, nil)
			if !errors.Is(err, ErrAborted) {
				t.Fatalf("input %q: expected ErrAborted, got %v", input, err)
			}

			reloaded, _ := profile.LoadGlobal()
			if !reflect.DeepEqual(reloaded.Mods, orig.Mods) {
				t.Errorf("input %q: profile should be preserved, got %v", input, reloaded.Mods)
			}
		}
	})

	t.Run("with --yes overwrites existing profile non-interactively", func(t *testing.T) {
		resetInitGlobals(t)
		t.Setenv("HOME", t.TempDir())

		globalPath, _ := profile.GlobalPath()
		orig := profile.NewProfile()
		orig.Mods = []string{"os/fedora", "shells/bash"}
		if err := orig.SaveTo(globalPath); err != nil {
			t.Fatal(err)
		}

		initBase = true
		initPreset = "minimal"
		initOS = "alpine"
		initYes = true
		promptReader = strings.NewReader("") // would abort if prompted

		if err := runInit(nil, nil); err != nil {
			t.Fatalf("runInit() error: %v", err)
		}

		reloaded, err := profile.LoadGlobal()
		if err != nil || reloaded == nil {
			t.Fatalf("LoadGlobal() = (%v, %v)", reloaded, err)
		}
		want := []string{"os/alpine", "shells/bash", "editors/vim-alpine"}
		if !reflect.DeepEqual(reloaded.Mods, want) {
			t.Errorf("reloaded.Mods = %v, want %v", reloaded.Mods, want)
		}
	})

	t.Run("project init with --mods inherits base OS non-interactively", func(t *testing.T) {
		resetInitGlobals(t)
		t.Setenv("HOME", t.TempDir())

		globalPath, _ := profile.GlobalPath()
		gp := profile.NewProfile()
		gp.Mods = []string{"os/alpine"}
		if err := gp.SaveTo(globalPath); err != nil {
			t.Fatal(err)
		}

		projDir := t.TempDir()
		origWD, err := os.Getwd()
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Chdir(projDir); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chdir(origWD) })

		initBase = false
		initMods = []string{"tmux", "claude-code"}
		promptReader = strings.NewReader("")

		if err := runInit(nil, nil); err != nil {
			t.Fatalf("runInit() error: %v", err)
		}

		pp, err := profile.LoadProject(projDir)
		if err != nil || pp == nil {
			t.Fatalf("LoadProject() = (%v, %v)", pp, err)
		}
		want := []string{"tools/tmux-alpine", "ai/claude-code-alpine"}
		if !reflect.DeepEqual(pp.Mods, want) {
			t.Errorf("pp.Mods = %v, want %v", pp.Mods, want)
		}
	})

	t.Run("project init with --preset filters out mods already in base profile", func(t *testing.T) {
		resetInitGlobals(t)
		t.Setenv("HOME", t.TempDir())

		globalPath, _ := profile.GlobalPath()
		gp := profile.NewProfile()
		gp.Mods = []string{"os/ubuntu", "shells/zsh-ubuntu", "editors/neovim-ubuntu", "tools/mise"}
		if err := gp.SaveTo(globalPath); err != nil {
			t.Fatal(err)
		}

		projDir := t.TempDir()
		origWD, err := os.Getwd()
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Chdir(projDir); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chdir(origWD) })

		initBase = false
		initPreset = "ai"
		promptReader = strings.NewReader("")

		if err := runInit(nil, nil); err != nil {
			t.Fatalf("runInit() error: %v", err)
		}

		pp, err := profile.LoadProject(projDir)
		if err != nil || pp == nil {
			t.Fatalf("LoadProject() = (%v, %v)", pp, err)
		}
		want := []string{"ai/claude-code"}
		if !reflect.DeepEqual(pp.Mods, want) {
			t.Errorf("pp.Mods = %v, want %v", pp.Mods, want)
		}
	})

	t.Run("project init with --preset and --mods succeeds when all preset mods are in base", func(t *testing.T) {
		resetInitGlobals(t)
		t.Setenv("HOME", t.TempDir())

		globalPath, _ := profile.GlobalPath()
		gp := profile.NewProfile()
		gp.Mods = []string{"os/ubuntu", "shells/zsh-ubuntu", "editors/neovim-ubuntu", "tools/mise"}
		if err := gp.SaveTo(globalPath); err != nil {
			t.Fatal(err)
		}

		projDir := t.TempDir()
		origWD, err := os.Getwd()
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Chdir(projDir); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chdir(origWD) })

		initBase = false
		initPreset = "standard"
		initMods = []string{"tmux"}
		promptReader = strings.NewReader("")

		if err := runInit(nil, nil); err != nil {
			t.Fatalf("runInit() error: %v", err)
		}

		pp, err := profile.LoadProject(projDir)
		if err != nil || pp == nil {
			t.Fatalf("LoadProject() = (%v, %v)", pp, err)
		}
		want := []string{"tools/tmux-ubuntu"}
		if !reflect.DeepEqual(pp.Mods, want) {
			t.Errorf("pp.Mods = %v, want %v", pp.Mods, want)
		}
	})

	t.Run("project init with --preset errors when all preset mods are already in base and no --mods added", func(t *testing.T) {
		resetInitGlobals(t)
		t.Setenv("HOME", t.TempDir())

		globalPath, _ := profile.GlobalPath()
		gp := profile.NewProfile()
		gp.Mods = []string{"os/ubuntu", "shells/zsh-ubuntu", "editors/neovim-ubuntu", "tools/mise"}
		if err := gp.SaveTo(globalPath); err != nil {
			t.Fatal(err)
		}

		projDir := t.TempDir()
		origWD, err := os.Getwd()
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Chdir(projDir); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chdir(origWD) })

		initBase = false
		initPreset = "standard"
		promptReader = strings.NewReader("")

		err = runInit(nil, nil)
		if err == nil || !strings.Contains(err.Error(), "already in your base profile") {
			t.Fatalf("expected error when all preset mods are in base, got %v", err)
		}

		pp, _ := profile.LoadProject(projDir)
		if pp != nil {
			t.Errorf("expected no empty project profile to be created, got %+v", pp)
		}
	})
}

func TestFormatInitModDescription(t *testing.T) {
	baseModSet := map[string]bool{
		"editors/vim-ubuntu": true,
		"editors/vim":        true,
		"tools/mise":         true,
	}

	tests := []struct {
		name   string
		modID  string
		desc   string
		base   map[string]bool
		expect string
	}{
		{
			name:   "exact match in base appends annotation",
			modID:  "editors/vim-ubuntu",
			desc:   "Vim editor",
			base:   baseModSet,
			expect: "Vim editor (already in base)",
		},
		{
			name:   "stripped OS suffix match appends annotation",
			modID:  "editors/vim-alpine",
			desc:   "Vim editor",
			base:   baseModSet,
			expect: "Vim editor (already in base)",
		},
		{
			name:   "empty description returns annotation only",
			modID:  "tools/mise",
			desc:   "",
			base:   baseModSet,
			expect: "(already in base)",
		},
		{
			name:   "mod not in base leaves description unchanged",
			modID:  "tools/tmux-ubuntu",
			desc:   "Terminal multiplexer",
			base:   baseModSet,
			expect: "Terminal multiplexer",
		},
		{
			name:   "nil baseModSet leaves description unchanged",
			modID:  "tools/mise",
			desc:   "Polyglot runtime manager",
			base:   nil,
			expect: "Polyglot runtime manager",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := formatInitModDescription(tt.modID, tt.desc, tt.base)
			if got != tt.expect {
				t.Errorf("formatInitModDescription(%q, %q) = %q, want %q", tt.modID, tt.desc, got, tt.expect)
			}
		})
	}
}

func TestInitProjectAddsGitignoreAndHintsEnvFiles(t *testing.T) {
	resetInitGlobals(t)
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)

	// Set up base profile
	gp := profile.NewProfile()
	gp.Mods = []string{"os/ubuntu", "shells/bash"}
	globalPath, _ := profile.GlobalPath()
	if err := gp.SaveTo(globalPath); err != nil {
		t.Fatal(err)
	}

	// Create a git repository for the project
	projDir := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", projDir).CombinedOutput(); err != nil {
		t.Fatalf("git init failed: %v (%s)", err, string(out))
	}

	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(projDir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWD) })

	initBase = false
	initMods = []string{"ai/claude-code"}
	initYes = true
	promptReader = strings.NewReader("")

	out, err := captureStdout(t, func() error {
		return runInit(nil, nil)
	})
	if err != nil {
		t.Fatalf("runInit() error: %v", err)
	}

	// Verify .glovebox/env was added to .gitignore
	gitignoreBytes, err := os.ReadFile(filepath.Join(projDir, ".gitignore"))
	if err != nil {
		t.Fatalf("expected .gitignore to be created, got error: %v", err)
	}
	if !strings.Contains(string(gitignoreBytes), ".glovebox/env") {
		t.Errorf("expected .gitignore to contain .glovebox/env, got:\n%s", string(gitignoreBytes))
	}

	// Verify output mentions env files and .gitignore
	if !strings.Contains(out, ".glovebox/env") {
		t.Errorf("expected init output to mention .glovebox/env, got:\n%s", out)
	}
	if !strings.Contains(out, "ANTHROPIC_API_KEY") {
		t.Errorf("expected init output to hint ANTHROPIC_API_KEY, got:\n%s", out)
	}
}
