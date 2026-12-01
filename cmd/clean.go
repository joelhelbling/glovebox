package cmd

import (
	"bufio"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/fatih/color"
	"github.com/joelhelbling/glovebox/internal/docker"
	agentstate "github.com/joelhelbling/glovebox/internal/state"
	"github.com/spf13/cobra"
)

var (
	cleanImage        bool
	cleanAll          bool
	cleanForce        bool
	cleanIncludeState bool
)

var cleanCmd = &cobra.Command{
	Use:   "clean [directory]",
	Short: "Remove glovebox container (and optionally image)",
	Long: `Remove glovebox container for the current project.

By default, removes only the container (preserving the image and persisted state):
  - Discards any uncommitted changes in the container
  - Next run creates a fresh container from the existing image
  - Safe: committed changes in the image and persisted agent state are preserved

With --image, also removes the project image:
  - Removes both container and image
  - Next run triggers a full image rebuild
  - Warning: any user-committed changes will be lost

With --all, removes all glovebox images and containers (requires confirmation):
  - All glovebox:* images
  - All glovebox-* containers
  - Preserves ~/.glovebox/state/ unless --include-state is also specified

With --include-state:
  - With --all: also removes ~/.glovebox/state/ (all shared and per-project agent logins)
  - Without --all: also removes this project's isolated state directory if present

Use --force to skip confirmation prompts.`,
	Args: cobra.MaximumNArgs(1),
	RunE: runClean,
}

func init() {
	cleanCmd.Flags().BoolVar(&cleanImage, "image", false, "Also remove the project image (loses committed changes)")
	cleanCmd.Flags().BoolVar(&cleanAll, "all", false, "Remove all glovebox images and containers (requires confirmation)")
	cleanCmd.Flags().BoolVar(&cleanIncludeState, "include-state", false, "Also remove persisted agent state (all state with --all, or project isolated state otherwise)")
	cleanCmd.Flags().BoolVarP(&cleanForce, "force", "f", false, "Skip confirmation prompts")
	rootCmd.AddCommand(cleanCmd)
}

func runClean(cmd *cobra.Command, args []string) error {
	if err := ensureRuntime(); err != nil {
		return err
	}

	yellow := color.New(color.FgYellow)
	green := color.New(color.FgGreen)
	red := color.New(color.FgRed)

	// Check for running containers first
	runningContainers, err := findRunningGloveboxContainers()
	if err != nil {
		return fmt.Errorf("checking for running containers: %w", err)
	}
	if len(runningContainers) > 0 {
		red.Println("Cannot clean while glovebox containers are running:")
		for _, c := range runningContainers {
			fmt.Printf("  - %s (image: %s)\n", c.name, c.image)
		}
		fmt.Println("\nPlease exit the running container(s) or run 'glovebox stop' first.")
		return fmt.Errorf("running containers detected")
	}

	if cleanAll {
		return cleanAllGlovebox(yellow, green, red)
	}

	// Determine target directory
	targetDir := "."
	if len(args) > 0 {
		targetDir = args[0]
	}

	// Calculate image and container names
	imageName := docker.ImageName(targetDir)
	containerName := docker.ContainerName(targetDir)

	// Check if there's anything to clean
	imageFound := rt.ImageExists(imageName)
	containerFound := rt.ContainerExists(containerName)

	var isolatedStateDir string
	isolatedStateFound := false
	if cleanIncludeState {
		if dir, err := projectIsolatedStateDir(targetDir); err == nil {
			if info, statErr := os.Stat(dir); statErr == nil && info.IsDir() {
				isolatedStateDir = dir
				isolatedStateFound = true
			}
		}
	}

	if !containerFound && (!cleanImage || !imageFound) && !isolatedStateFound {
		yellow.Printf("No glovebox container found for %s\n", collapsePath(targetDir))
		return nil
	}

	if isolatedStateFound && !cleanForce {
		red.Printf("Warning: This will also remove this project's isolated agent state at %s\n", collapsePath(isolatedStateDir))
		fmt.Print("Continue? [y/N] ")
		if !confirmPrompt() {
			fmt.Println("Aborted.")
			return nil
		}
	}

	// Clean project resources
	fmt.Printf("Cleaning glovebox resources for %s\n", collapsePath(targetDir))

	// Remove container first (must be done before image)
	if containerFound {
		if err := removeContainer(containerName, green); err != nil {
			yellow.Printf("Warning: could not remove container %s: %v\n", containerName, err)
		}
	}

	// Only remove image if --image flag is set
	if cleanImage && imageFound {
		if err := removeImage(imageName, green); err != nil {
			yellow.Printf("Warning: could not remove image %s: %v\n", imageName, err)
		}
	}

	// Only remove project's isolated state if --include-state is set
	if isolatedStateFound {
		if err := removeStateDir(isolatedStateDir, "isolated state", green, yellow); err != nil {
			return err
		}
	}

	return nil
}

type containerInfo struct {
	name  string
	image string
}

func findRunningGloveboxContainers() ([]containerInfo, error) {
	containers, err := rt.ListContainers("", false) // running only
	if err != nil {
		return nil, err
	}

	var result []containerInfo
	for _, c := range containers {
		if strings.HasPrefix(c.Image, "glovebox:") {
			result = append(result, containerInfo{name: c.Name, image: c.Image})
		}
	}
	return result, nil
}

func cleanAllGlovebox(yellow, green, red *color.Color) error {
	// Find all glovebox images
	images, err := findGloveboxImages()
	if err != nil {
		return fmt.Errorf("listing images: %w", err)
	}

	// Find all glovebox containers
	containers, err := findGloveboxContainers()
	if err != nil {
		return fmt.Errorf("listing containers: %w", err)
	}

	stateRoot, _ := agentstate.StateRoot()
	stateExists := false
	if stateRoot != "" {
		if info, statErr := os.Stat(stateRoot); statErr == nil && info.IsDir() {
			stateExists = true
		}
	}

	if len(images) == 0 && len(containers) == 0 && (!cleanIncludeState || !stateExists) {
		yellow.Println("No glovebox resources found.")
		if stateExists && !cleanIncludeState {
			fmt.Printf("Preserved persisted agent state at %s (pass --include-state to remove it).\n", collapsePath(stateRoot))
		}
		return nil
	}

	if !cleanForce {
		if cleanIncludeState && stateExists {
			red.Println("Warning: This will remove ALL glovebox images, containers, and persisted agent state:")
		} else {
			red.Println("Warning: This will remove ALL glovebox images and containers:")
		}
		if len(containers) > 0 {
			fmt.Println("\nContainers:")
			for _, c := range containers {
				fmt.Printf("  - %s\n", c)
			}
		}
		if len(images) > 0 {
			fmt.Println("\nImages:")
			for _, img := range images {
				fmt.Printf("  - %s\n", img)
			}
		}
		if cleanIncludeState && stateExists {
			fmt.Println("\nPersisted State:")
			fmt.Printf("  - %s\n", collapsePath(stateRoot))
		}
		fmt.Print("\nContinue? [y/N] ")

		if !confirmPrompt() {
			fmt.Println("Aborted.")
			return nil
		}
	}

	// Remove all containers first (must be done before images)
	for _, c := range containers {
		if err := removeContainer(c, green); err != nil {
			yellow.Printf("Warning: could not remove container %s: %v\n", c, err)
		}
	}

	// Remove all images
	for _, img := range images {
		if err := removeImage(img, green); err != nil {
			yellow.Printf("Warning: could not remove image %s: %v\n", img, err)
		}
	}

	// Only remove ~/.glovebox/state/ when explicitly requested via --include-state
	if cleanIncludeState && stateExists {
		if err := removeStateDir(stateRoot, "persisted state", green, yellow); err != nil {
			return err
		}
	} else if stateExists {
		fmt.Printf("Preserved persisted agent state at %s (pass --include-state to remove it).\n", collapsePath(stateRoot))
	}

	return nil
}

// removeStateDir deletes dir and, if any entries could not be removed (for example,
// container-created files owned by UID 1000 on a host with a different UID), reports
// the specific remaining paths and returns an error.
func removeStateDir(dir, label string, green, yellow *color.Color) error {
	err := os.RemoveAll(dir)
	if err == nil {
		green.Printf("Removed %s: %s\n", label, collapsePath(dir))
		return nil
	}

	var remaining []string
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			remaining = append(remaining, p)
			return nil
		}
		if p != dir {
			remaining = append(remaining, p)
		}
		return nil
	})

	yellow.Printf("Warning: could not completely remove %s at %s: %v\n", label, collapsePath(dir), err)
	if len(remaining) > 0 {
		yellow.Println("Remaining paths that could not be deleted:")
		limit := len(remaining)
		if limit > 10 {
			limit = 10
		}
		for _, p := range remaining[:limit] {
			fmt.Printf("  - %s\n", collapsePath(p))
		}
		if len(remaining) > limit {
			fmt.Printf("  ... and %d more\n", len(remaining)-limit)
		}
		yellow.Printf("If files were created by container UID 1000 on a host with a different UID, remove them with: sudo rm -rf %s\n", dir)
	}
	return fmt.Errorf("could not completely remove %s at %s: %w", label, collapsePath(dir), err)
}

func findGloveboxImages() ([]string, error) {
	return rt.ListImages("glovebox:*")
}

func findGloveboxContainers() ([]string, error) {
	containers, err := rt.ListContainers("glovebox-", true) // all, including stopped
	if err != nil {
		return nil, err
	}

	var names []string
	for _, c := range containers {
		if strings.HasPrefix(c.Name, "glovebox-") {
			names = append(names, c.Name)
		}
	}
	return names, nil
}

func removeContainer(name string, green *color.Color) error {
	if err := rt.ForceRemoveContainer(name); err != nil {
		return err
	}
	green.Printf("Removed container: %s\n", name)
	return nil
}

func removeImage(name string, green *color.Color) error {
	if err := rt.RemoveImage(name); err != nil {
		return err
	}
	green.Printf("Removed image: %s\n", name)
	return nil
}

// promptReader is the input source for interactive confirmation prompts (overridable in tests).
var promptReader io.Reader = os.Stdin

func confirmPrompt() bool {
	return confirmPromptFrom(promptReader)
}

func confirmPromptFrom(r io.Reader) bool {
	reader := bufio.NewReader(r)
	response, err := reader.ReadString('\n')
	if err != nil && (err != io.EOF || len(response) == 0) {
		return false
	}
	response = strings.TrimSpace(strings.ToLower(response))
	return response == "y" || response == "yes"
}
