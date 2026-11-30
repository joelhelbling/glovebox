package cmd

import (
	"errors"
	"strings"
	"testing"

	"github.com/joelhelbling/glovebox/internal/runtime"
	"github.com/joelhelbling/glovebox/internal/ui"
)

func TestListCommandAliases(t *testing.T) {
	if listCmd.Use != "list" {
		t.Errorf("listCmd.Use = %q, want %q", listCmd.Use, "list")
	}
	wantAliases := map[string]bool{"ls": true, "ps": true}
	if len(listCmd.Aliases) != len(wantAliases) {
		t.Fatalf("listCmd.Aliases = %v, want ls and ps", listCmd.Aliases)
	}
	for _, a := range listCmd.Aliases {
		if !wantAliases[a] {
			t.Errorf("unexpected alias %q", a)
		}
	}
}

func TestBuildListSections_WithContainersAndImages(t *testing.T) {
	containers := []runtime.ContainerInfo{
		{Name: "glovebox-zeta-22222222", Image: "glovebox:zeta-22222222", Status: "stopped"},
		{Name: "unrelated-db", Image: "postgres:16", Status: "running"},
		{Name: "glovebox-alpha-11111111", Image: "glovebox:base", Status: "running"},
	}
	images := []string{
		"glovebox:zeta-22222222",
		"glovebox:alpha-11111111",
		"glovebox:base",
	}

	sections := buildListSections("Docker", containers, images)
	if len(sections) != 2 {
		t.Fatalf("expected 2 sections, got %d", len(sections))
	}

	cSec := sections[0]
	if cSec.Title != "Containers (Docker)" {
		t.Errorf("container section title = %q, want %q", cSec.Title, "Containers (Docker)")
	}
	if len(cSec.Items) != 2 {
		t.Fatalf("expected 2 glovebox containers, got %d: %+v", len(cSec.Items), cSec.Items)
	}
	// Sorted by Name: alpha before zeta
	if !strings.Contains(cSec.Items[0].Value, "glovebox-alpha-11111111") ||
		!strings.Contains(cSec.Items[0].Value, "running") ||
		!strings.Contains(cSec.Items[0].Value, "(glovebox:base)") {
		t.Errorf("unexpected first container item: %+v", cSec.Items[0])
	}
	if cSec.Items[0].Status != ui.StatusOK {
		t.Errorf("running container status = %v, want StatusOK", cSec.Items[0].Status)
	}
	if !strings.Contains(cSec.Items[1].Value, "glovebox-zeta-22222222") ||
		!strings.Contains(cSec.Items[1].Value, "stopped") ||
		!strings.Contains(cSec.Items[1].Value, "(glovebox:zeta-22222222)") {
		t.Errorf("unexpected second container item: %+v", cSec.Items[1])
	}
	if cSec.Items[1].Status != ui.StatusInfo {
		t.Errorf("stopped container status = %v, want StatusInfo", cSec.Items[1].Status)
	}

	iSec := sections[1]
	if iSec.Title != "Images (Docker)" {
		t.Errorf("image section title = %q, want %q", iSec.Title, "Images (Docker)")
	}
	wantImages := []string{"glovebox:base", "glovebox:alpha-11111111", "glovebox:zeta-22222222"}
	if len(iSec.Items) != len(wantImages) {
		t.Fatalf("expected %d images, got %d: %+v", len(wantImages), len(iSec.Items), iSec.Items)
	}
	for i, want := range wantImages {
		if iSec.Items[i].Value != want || !iSec.Items[i].IsList {
			t.Errorf("image item[%d] = %+v, want Value=%q IsList=true", i, iSec.Items[i], want)
		}
	}
}

func TestBuildListSections_Empty(t *testing.T) {
	sections := buildListSections("Apple Containers", nil, nil)
	if len(sections) != 2 {
		t.Fatalf("expected 2 sections, got %d", len(sections))
	}

	if sections[0].Title != "Containers (Apple Containers)" {
		t.Errorf("container title = %q", sections[0].Title)
	}
	if len(sections[0].Items) != 1 || sections[0].Items[0].Value != "No glovebox containers found" || sections[0].Items[0].Status != ui.StatusInfo {
		t.Errorf("unexpected empty container items: %+v", sections[0].Items)
	}

	if sections[1].Title != "Images (Apple Containers)" {
		t.Errorf("image title = %q", sections[1].Title)
	}
	if len(sections[1].Items) != 1 || sections[1].Items[0].Value != "No glovebox images found" || sections[1].Items[0].Status != ui.StatusInfo {
		t.Errorf("unexpected empty image items: %+v", sections[1].Items)
	}
}

func TestRunList(t *testing.T) {
	t.Run("renders containers and images", func(t *testing.T) {
		origRT := rt
		t.Cleanup(func() { rt = origRT })

		rt = &stubRuntime{
			name: "Docker",
			containers: []runtime.ContainerInfo{
				{Name: "glovebox-proj-1111", Image: "glovebox:base", Status: "running"},
				{Name: "glovebox-old-2222", Image: "glovebox:old-2222", Status: "stopped"},
			},
			images: []string{"glovebox:old-2222", "glovebox:base"},
		}

		out, runErr := captureStdout(t, func() error {
			return runList(nil, nil)
		})
		if runErr != nil {
			t.Fatalf("runList() unexpected error: %v", runErr)
		}
		for _, want := range []string{
			"Containers (Docker)",
			"glovebox-proj-1111",
			"running",
			"glovebox-old-2222",
			"stopped",
			"Images (Docker)",
			"glovebox:base",
			"glovebox:old-2222",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("expected %q in output:\n%s", want, out)
			}
		}
		// glovebox:base should appear before glovebox:old-2222 in Images section
		imgSectionIdx := strings.Index(out, "Images (Docker)")
		imgOut := out[imgSectionIdx:]
		if strings.Index(imgOut, "glovebox:base") > strings.Index(imgOut, "glovebox:old-2222") {
			t.Errorf("expected glovebox:base before glovebox:old-2222 in Images section:\n%s", imgOut)
		}
	})

	t.Run("renders empty state", func(t *testing.T) {
		origRT := rt
		t.Cleanup(func() { rt = origRT })

		rt = &stubRuntime{name: "Apple Containers"}

		out, runErr := captureStdout(t, func() error {
			return runList(nil, nil)
		})
		if runErr != nil {
			t.Fatalf("runList() unexpected error: %v", runErr)
		}
		if !strings.Contains(out, "No glovebox containers found") {
			t.Errorf("expected empty containers message, got:\n%s", out)
		}
		if !strings.Contains(out, "No glovebox images found") {
			t.Errorf("expected empty images message, got:\n%s", out)
		}
	})

	t.Run("propagates runtime errors", func(t *testing.T) {
		origRT := rt
		t.Cleanup(func() { rt = origRT })

		rt = &stubRuntime{
			name:              "Docker",
			listContainersErr: errors.New("daemon unavailable"),
		}
		err := runList(nil, nil)
		if err == nil || !strings.Contains(err.Error(), "daemon unavailable") {
			t.Errorf("expected daemon error, got: %v", err)
		}

		rt = &stubRuntime{
			name:          "Docker",
			listImagesErr: errors.New("image list failed"),
		}
		err = runList(nil, nil)
		if err == nil || !strings.Contains(err.Error(), "image list failed") {
			t.Errorf("expected image list error, got: %v", err)
		}
	})
}
