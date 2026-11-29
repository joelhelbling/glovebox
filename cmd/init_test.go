package cmd

import (
	"bufio"
	"reflect"
	"strings"
	"testing"

	"github.com/joelhelbling/glovebox/internal/profile"
)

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
