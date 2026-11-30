package cmd

import (
	"fmt"
	"sort"
	"strings"

	"github.com/joelhelbling/glovebox/internal/runtime"
	"github.com/joelhelbling/glovebox/internal/ui"
	"github.com/spf13/cobra"
)

var listCmd = &cobra.Command{
	Use:     "list",
	Aliases: []string{"ls", "ps"},
	Short:   "List all glovebox containers and images",
	Long: `List all glovebox containers (running and stopped) and images
managed by the active container runtime.`,
	Args: cobra.NoArgs,
	RunE: runList,
}

func init() {
	rootCmd.AddCommand(listCmd)
}

func runList(cmd *cobra.Command, args []string) error {
	if err := ensureRuntime(); err != nil {
		return err
	}

	rawContainers, err := rt.ListContainers("glovebox-", true)
	if err != nil {
		return fmt.Errorf("listing containers: %w", err)
	}

	rawImages, err := rt.ListImages("glovebox:*")
	if err != nil {
		return fmt.Errorf("listing images: %w", err)
	}

	sections := buildListSections(rt.Name(), rawContainers, rawImages)
	ui.NewStatus().Print(sections)
	fmt.Println()

	return nil
}

func filterAndSortGloveboxContainers(raw []runtime.ContainerInfo) []runtime.ContainerInfo {
	var containers []runtime.ContainerInfo
	for _, c := range raw {
		if strings.HasPrefix(c.Name, "glovebox-") || strings.HasPrefix(c.Image, "glovebox:") {
			containers = append(containers, c)
		}
	}
	sort.Slice(containers, func(i, j int) bool {
		return containers[i].Name < containers[j].Name
	})
	return containers
}

func sortGloveboxImages(raw []string) []string {
	images := append([]string(nil), raw...)
	sort.Slice(images, func(i, j int) bool {
		if images[i] == "glovebox:base" && images[j] != "glovebox:base" {
			return true
		}
		if images[j] == "glovebox:base" && images[i] != "glovebox:base" {
			return false
		}
		return images[i] < images[j]
	})
	return images
}

func buildListSections(runtimeName string, rawContainers []runtime.ContainerInfo, rawImages []string) []ui.StatusSection {
	containers := filterAndSortGloveboxContainers(rawContainers)
	images := sortGloveboxImages(rawImages)

	containerSection := ui.StatusSection{
		Title: fmt.Sprintf("Containers (%s)", runtimeName),
	}
	if len(containers) == 0 {
		containerSection.Items = append(containerSection.Items, ui.StatusItem{
			Value:  "No glovebox containers found",
			Status: ui.StatusInfo,
		})
	} else {
		maxNameLen := 0
		for _, c := range containers {
			if len(c.Name) > maxNameLen {
				maxNameLen = len(c.Name)
			}
		}
		for _, c := range containers {
			st := ui.StatusInfo
			if c.Status == "running" {
				st = ui.StatusOK
			}
			val := fmt.Sprintf("%-*s  %s  (%s)", maxNameLen, c.Name, c.Status, c.Image)
			if c.Image == "" {
				val = fmt.Sprintf("%-*s  %s", maxNameLen, c.Name, c.Status)
			}
			containerSection.Items = append(containerSection.Items, ui.StatusItem{
				Value:  val,
				Status: st,
			})
		}
	}

	imageSection := ui.StatusSection{
		Title: fmt.Sprintf("Images (%s)", runtimeName),
	}
	if len(images) == 0 {
		imageSection.Items = append(imageSection.Items, ui.StatusItem{
			Value:  "No glovebox images found",
			Status: ui.StatusInfo,
		})
	} else {
		for _, img := range images {
			imageSection.Items = append(imageSection.Items, ui.StatusItem{
				Value:  img,
				IsList: true,
			})
		}
	}

	return []ui.StatusSection{containerSection, imageSection}
}
