package cmd

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/joelhelbling/glovebox/internal/docker"
	"github.com/joelhelbling/glovebox/internal/runtime"
	"github.com/spf13/cobra"
)

var stopAll bool

var stopCmd = &cobra.Command{
	Use:   "stop [directory]",
	Short: "Stop running glovebox container(s)",
	Long: `Stop the running glovebox container for the current directory (or specified
directory).

Use --all (-a) to stop all running glovebox containers across all projects.`,
	Args: cobra.MaximumNArgs(1),
	RunE: runStop,
}

func init() {
	stopCmd.Flags().BoolVarP(&stopAll, "all", "a", false, "Stop all running glovebox containers")
	rootCmd.AddCommand(stopCmd)
}

func runStop(cmd *cobra.Command, args []string) error {
	if stopAll && len(args) > 0 {
		return fmt.Errorf("cannot specify both --all and a directory")
	}

	if err := ensureRuntime(); err != nil {
		return err
	}

	if stopAll {
		containers, err := rt.ListContainers("", false)
		if err != nil {
			return fmt.Errorf("listing running containers: %w", err)
		}

		var running []runtime.ContainerInfo
		for _, c := range containers {
			if strings.HasPrefix(c.Name, "glovebox-") || strings.HasPrefix(c.Image, "glovebox:") {
				running = append(running, c)
			}
		}

		if len(running) == 0 {
			fmt.Println("No running glovebox containers found.")
			return nil
		}

		sort.Slice(running, func(i, j int) bool {
			return running[i].Name < running[j].Name
		})

		for _, c := range running {
			if err := rt.StopContainer(c.Name); err != nil {
				return fmt.Errorf("stopping container %s: %w", c.Name, err)
			}
			colorGreen.Printf("✓ Stopped container: %s\n", c.Name)
		}
		return nil
	}

	targetDir := "."
	if len(args) > 0 {
		targetDir = args[0]
	}

	absPath, err := filepath.Abs(targetDir)
	if err != nil {
		return fmt.Errorf("resolving path: %w", err)
	}

	info, err := os.Stat(absPath)
	if err != nil {
		return fmt.Errorf("directory not found: %s", absPath)
	}
	if !info.IsDir() {
		return fmt.Errorf("not a directory: %s", absPath)
	}

	containerName := docker.ContainerName(absPath)
	state, err := rt.InspectContainer(containerName)
	if err != nil {
		return fmt.Errorf("inspecting container %s: %w", containerName, err)
	}

	if state == nil || !state.Exists || !state.Running {
		fmt.Printf("No running glovebox container found for %s\n", collapsePath(absPath))
		return nil
	}

	if err := rt.StopContainer(containerName); err != nil {
		return fmt.Errorf("stopping container %s: %w", containerName, err)
	}
	colorGreen.Printf("✓ Stopped container: %s\n", containerName)
	return nil
}
