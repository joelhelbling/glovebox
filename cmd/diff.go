package cmd

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/joelhelbling/glovebox/internal/docker"
	"github.com/joelhelbling/glovebox/internal/runtime"
	agentstate "github.com/joelhelbling/glovebox/internal/state"
	"github.com/spf13/cobra"
)

var diffRaw bool

var diffCmd = &cobra.Command{
	Use:   "diff",
	Short: "Show changes in the container's filesystem",
	Long: `Show filesystem changes in the current project's container.

By default, changes are grouped by category and noise (history files,
cache, etc.) is filtered out. Use --raw to see all changes as reported
by the container runtime.

Change types:
  A = Added
  C = Changed
  D = Deleted`,
	RunE: runDiff,
}

func init() {
	diffCmd.Flags().BoolVar(&diffRaw, "raw", false, "Show raw diff output (no filtering)")
	rootCmd.AddCommand(diffCmd)
}

func runDiff(cmd *cobra.Command, args []string) error {
	if err := ensureRuntime(); err != nil {
		return err
	}

	// Get current directory
	cwd, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("getting current directory: %w", err)
	}

	absPath, err := filepath.Abs(cwd)
	if err != nil {
		return fmt.Errorf("resolving path: %w", err)
	}

	// Get container name for this project
	containerName := docker.ContainerName(absPath)

	if !rt.ContainerExists(containerName) {
		fmt.Println("No container found for this project.")
		return nil
	}

	caps := rt.Capabilities()
	if !caps.SupportsDiff {
		return fmt.Errorf("diff is not supported by %s runtime", rt.Name())
	}

	diffs, err := rt.Diff(containerName)
	if err != nil {
		return fmt.Errorf("getting container diff: %w", err)
	}

	// Convert to string format for existing processing logic
	var lines []string
	for _, d := range diffs {
		lines = append(lines, fmt.Sprintf("%s %s", d.ChangeType, d.Path))
	}

	if len(lines) == 0 {
		fmt.Println("No changes detected in container.")
		return nil
	}

	if diffRaw {
		// Raw mode: just print each diff line
		for _, line := range lines {
			fmt.Println(line)
		}
		return nil
	}

	// Use the shared filterNoise function (excluding persisted state mountpoints)
	allChanges := lines
	workspacePath := "/" + filepath.Base(absPath)

	var persistPaths []string
	if st, inspectErr := rt.InspectContainer(containerName); inspectErr == nil && st != nil && st.Exists {
		persistPaths = agentstate.ParseMountPaths(st.Labels[runtime.PersistMountsLabel])
	}
	meaningful := filterNoiseWithMounts(allChanges, workspacePath, persistPaths)
	noiseCount := len(allChanges) - len(meaningful)

	// Categorize meaningful changes
	var (
		brew   []string
		config []string
		system []string
		other  []string
	)

	for _, line := range meaningful {
		parts := strings.SplitN(line, " ", 2)
		if len(parts) != 2 {
			continue
		}
		path := parts[1]

		switch {
		case strings.Contains(path, "/.linuxbrew/"):
			brew = append(brew, line)
		case strings.Contains(path, "/home/dev/.") || strings.Contains(path, "/root/."):
			config = append(config, line)
		case strings.HasPrefix(path, "/var/") || strings.HasPrefix(path, "/etc/") || strings.HasPrefix(path, "/usr/"):
			system = append(system, line)
		default:
			other = append(other, line)
		}
	}

	// Print categorized output
	printCategory := func(name string, items []string, showAll bool) {
		if len(items) == 0 {
			return
		}
		sort.Strings(items)
		colorBold.Printf("\n%s (%d):\n", name, len(items))
		if showAll {
			for _, item := range items {
				fmt.Printf("  %s\n", item)
			}
		} else {
			limit := 10
			if len(items) < limit {
				limit = len(items)
			}
			for _, item := range items[:limit] {
				fmt.Printf("  %s\n", item)
			}
			if len(items) > 10 {
				colorDim.Printf("  ... and %d more\n", len(items)-10)
			}
		}
	}

	fmt.Printf("Container: %s\n", containerName)
	fmt.Printf("Total changes: %d\n", len(allChanges))

	// Show meaningful changes first
	printCategory("Homebrew", brew, false)
	printCategory("Config files", config, true)
	printCategory("System", system, false)
	printCategory("Other", other, true)

	// Show filtered categories last
	if noiseCount > 0 {
		colorDim.Printf("\nFiltered as noise (%d): ", noiseCount)
		colorDim.Printf("use --raw to see all\n")
	}

	return nil
}
