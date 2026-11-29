package cmd

import (
	"reflect"
	"testing"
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
