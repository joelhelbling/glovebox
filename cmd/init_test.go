package cmd

import (
	"bufio"
	"strings"
	"testing"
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
