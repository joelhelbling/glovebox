package cmd

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/joelhelbling/glovebox/internal/docker"
	"github.com/joelhelbling/glovebox/internal/profile"
	"github.com/joelhelbling/glovebox/internal/runtime"
	"github.com/joelhelbling/glovebox/internal/ui"
	"github.com/spf13/cobra"
)

var runCmd = &cobra.Command{
	Use:   "run [directory]",
	Short: "Run glovebox container with a mounted directory",
	Long: `Run the glovebox container with the specified directory mounted as workspace.

If no directory is specified, the current directory is used.

The command will:
1. Check for a project profile (.glovebox/profile.yaml) and use that image
2. Fall back to glovebox:base if no project profile exists
3. Build images automatically if they don't exist

Each project gets its own persistent container. Any changes you make to the
container (installing tools, configuring editors, etc.) are preserved in the
container's writable layer. After exiting, you'll be prompted to commit
changes to the image if any were detected.`,
	Args: cobra.MaximumNArgs(1),
	RunE: runRun,
}

func init() {
	rootCmd.AddCommand(runCmd)
}

func runRun(cmd *cobra.Command, args []string) error {
	if err := ensureRuntime(); err != nil {
		return err
	}

	// Determine target directory
	targetDir := "."
	if len(args) > 0 {
		targetDir = args[0]
	}

	// Resolve to absolute path
	absPath, err := filepath.Abs(targetDir)
	if err != nil {
		return fmt.Errorf("resolving path: %w", err)
	}

	// Verify directory exists
	info, err := os.Stat(absPath)
	if err != nil {
		return fmt.Errorf("directory not found: %s", absPath)
	}
	if !info.IsDir() {
		return fmt.Errorf("not a directory: %s", absPath)
	}

	// Determine which image to use
	imageName, err := determineImage(absPath)
	if err != nil {
		return err
	}

	// Generate container name for this project
	containerName := docker.ContainerName(absPath)
	dirName := filepath.Base(absPath)

	// Check if container already exists
	containerExists := rt.ContainerExists(containerName)
	containerRunning := rt.ContainerRunning(containerName)

	// Mount workspace at /<dirName> so the prompt shows the project name
	workspacePath := "/" + dirName

	// Determine container status for banner
	var containerStatus string
	if containerRunning {
		containerStatus = "running"
	} else if containerExists {
		containerStatus = "existing"
	} else {
		containerStatus = "new"
	}

	// Determine OS from profile
	osName := getEffectiveOS(absPath)

	// Get passthrough env vars for banner (only relevant for new containers)
	var passthroughVars []string
	if !containerExists {
		passthroughEnv, err := profile.EffectivePassthroughEnv(absPath)
		if err != nil {
			colorYellow.Printf("Warning: could not load passthrough env: %v\n", err)
		} else {
			for _, env := range passthroughEnv {
				if os.Getenv(env) != "" {
					passthroughVars = append(passthroughVars, env)
				}
			}
		}
	}

	// Display the banner
	banner := ui.NewBanner()
	banner.Print(ui.BannerInfo{
		Workspace:       collapsePath(absPath),
		OS:              osName,
		Image:           imageName,
		Container:       containerName,
		ContainerStatus: containerStatus,
		PassthroughEnv:  passthroughVars,
	})

	if containerRunning {
		// Container is already running - attach to it
		colorYellow.Printf("Attaching to running container...\n")
		return attachToContainer(containerName, absPath)
	}

	if containerExists {
		// Container exists but stopped - start it
		if err := startContainer(containerName, absPath, workspacePath); err != nil {
			return err
		}
	} else {
		// Create new container (passthrough already computed above)
		if err := createAndStartContainerWithEnv(containerName, imageName, absPath, workspacePath, passthroughVars); err != nil {
			return err
		}
	}

	// After container exits, check for changes and offer to commit
	return handlePostExit(containerName, imageName, workspacePath)
}

// attachToContainer attaches to a running container
func attachToContainer(containerName, absPath string) error {
	return rt.Attach(containerName, getEffectiveShell(absPath))
}

// startContainer starts an existing stopped container
func startContainer(name, hostPath, workspacePath string) error {
	return rt.StartInteractive(name)
}

// createAndStartContainerWithEnv creates a new container with pre-computed env vars
func createAndStartContainerWithEnv(name, imageName, hostPath, workspacePath string, _ []string) error {
	passthroughEnv, err := profile.EffectivePassthroughEnv(hostPath)
	if err != nil {
		passthroughEnv = nil
	}

	env := make(map[string]string)
	for _, envName := range passthroughEnv {
		if val := os.Getenv(envName); val != "" {
			env[envName] = val
		}
	}
	env["MISE_TRUSTED_CONFIG_PATHS"] = fmt.Sprintf("%s:%s/**", workspacePath, workspacePath)

	return rt.RunInteractive(runtime.RunConfig{
		ContainerName: name,
		ImageName:     imageName,
		HostPath:      hostPath,
		WorkspacePath: workspacePath,
		Env:           env,
		Hostname:      "glovebox",
	})
}

// handlePostExit shows a summary of container changes (no prompt)
func handlePostExit(containerName, imageName, workspacePath string) error {
	// Get the diff
	changes, err := getContainerDiff(containerName)
	if err != nil {
		// Don't fail on diff errors, just show simple exit
		prompt := ui.NewPrompt()
		prompt.PrintExitSummary(nil)
		return nil
	}

	// Filter and summarize changes
	summary := summarizeChanges(changes, workspacePath)

	// Display the exit summary (with or without changes)
	prompt := ui.NewPrompt()
	prompt.PrintExitSummary(summary)

	return nil
}

// getContainerDiff returns the filesystem changes in a container
func getContainerDiff(name string) ([]string, error) {
	caps := rt.Capabilities()
	if !caps.SupportsDiff {
		return nil, nil
	}

	diffs, err := rt.Diff(name)
	if err != nil {
		return nil, err
	}

	var changes []string
	for _, d := range diffs {
		changes = append(changes, fmt.Sprintf("%s %s", d.ChangeType, d.Path))
	}
	return changes, nil
}

// noisePatterns contains substrings that indicate a noisy file
var noisePatterns = []string{
	// Shell history files
	".bash_history",
	".zsh_history",
	".local/share/fish/fish_history",
	".zsh_sessions",
	".history",
	// Cache directories
	"/.cache/",
	"/.cache",
	// Temp files
	"/tmp/",
	"/var/tmp/",
	// Lock files
	".lock",
	".pid",
	// Editor swap/backup files
	".swp",
	".swo",
	"~",
	// Logs
	"/var/log/",
	// Package manager caches
	"/var/cache/",
	"/var/lib/apt/",
	"/var/lib/dpkg/",
	// Shell state
	"/.local/share/recently-used",
}

// isNoiseFile returns true if a path is a noisy file (not considering parent dirs)
func isNoiseFile(path string) bool {
	for _, pattern := range noisePatterns {
		if strings.Contains(path, pattern) {
			return true
		}
	}
	return false
}

// isWorkspacePath returns true if path matches "/workspace" or any of the given workspacePaths.
func isWorkspacePath(path string, workspacePaths []string) bool {
	if path == "/workspace" || strings.HasPrefix(path, "/workspace/") {
		return true
	}
	for _, wp := range workspacePaths {
		wp = strings.TrimRight(wp, "/")
		if wp == "" {
			continue
		}
		if path == wp || strings.HasPrefix(path, wp+"/") {
			return true
		}
	}
	return false
}

// filterNoise takes all changes and returns only meaningful ones.
// It automatically filters parent directories if all their descendants are noise.
func filterNoise(changes []string, workspacePaths ...string) []string {
	// First pass: identify all noisy file paths
	noisyPaths := make(map[string]bool)
	allPaths := make(map[string]string) // path -> change type

	for _, change := range changes {
		parts := strings.SplitN(change, " ", 2)
		if len(parts) != 2 {
			continue
		}
		changeType := parts[0]
		path := parts[1]

		// Skip workspace (on host)
		if isWorkspacePath(path, workspacePaths) {
			continue
		}

		allPaths[path] = changeType

		if isNoiseFile(path) {
			noisyPaths[path] = true
		}
	}

	// Second pass: mark parent directories of noisy files as noisy too
	for noisyPath := range noisyPaths {
		// Mark all parent directories
		parts := strings.Split(noisyPath, "/")
		for i := 1; i < len(parts); i++ {
			parentPath := strings.Join(parts[:i], "/")
			if parentPath == "" {
				continue
			}
			// If this parent is in allPaths and marked as Changed, it's just
			// a parent dir being marked changed due to child changes
			if changeType, exists := allPaths[parentPath]; exists && changeType == "C" {
				noisyPaths[parentPath] = true
			}
		}
	}

	// Third pass: collect non-noisy changes
	var result []string
	for _, change := range changes {
		parts := strings.SplitN(change, " ", 2)
		if len(parts) != 2 {
			continue
		}
		path := parts[1]

		if isWorkspacePath(path, workspacePaths) {
			continue
		}

		if !noisyPaths[path] {
			result = append(result, change)
		}
	}

	return result
}

// isNoiseChange returns true for changes that are expected every session
// and don't represent meaningful modifications worth mentioning
func isNoiseChange(path string) bool {
	return isNoiseFile(path)
}

// summarizeChanges filters and summarizes container changes for display.
// Returns nil if only noise changes were detected.
func summarizeChanges(changes []string, workspacePaths ...string) []string {
	// Filter out noise first
	meaningful := filterNoise(changes, workspacePaths...)
	if len(meaningful) == 0 {
		return nil
	}

	var brewPackages []string
	var configFiles []string
	var otherChanges []string

	for _, change := range meaningful {
		parts := strings.SplitN(change, " ", 2)
		if len(parts) != 2 {
			continue
		}
		changeType := parts[0]
		path := parts[1]

		// Categorize the change
		switch {
		case strings.Contains(path, "/.linuxbrew/Cellar/"):
			// Homebrew package
			cellarParts := strings.Split(path, "/Cellar/")
			if len(cellarParts) > 1 {
				pkgParts := strings.Split(cellarParts[1], "/")
				if len(pkgParts) > 0 {
					brewPackages = append(brewPackages, pkgParts[0])
				}
			}
		case strings.Contains(path, "/home/dev/.") || strings.Contains(path, "/root/."):
			// Dotfile/config file
			pathParts := strings.Split(path, "/")
			if len(pathParts) > 0 {
				filename := pathParts[len(pathParts)-1]
				if changeType == "A" {
					configFiles = append(configFiles, "added "+filename)
				} else if changeType == "C" {
					configFiles = append(configFiles, "modified "+filename)
				}
			}
		default:
			// Other meaningful change
			if changeType == "A" {
				otherChanges = append(otherChanges, "added "+path)
			} else if changeType == "C" {
				otherChanges = append(otherChanges, "modified "+path)
			} else if changeType == "D" {
				otherChanges = append(otherChanges, "deleted "+path)
			}
		}
	}

	var result []string

	// Dedupe and add brew packages
	seen := make(map[string]bool)
	for _, pkg := range brewPackages {
		if !seen[pkg] {
			seen[pkg] = true
			result = append(result, "brew install "+pkg)
		}
	}

	// Dedupe and add config files (limit to 5)
	seen = make(map[string]bool)
	configCount := 0
	for _, cf := range configFiles {
		if !seen[cf] && configCount < 5 {
			seen[cf] = true
			result = append(result, cf)
			configCount++
		}
	}
	if len(configFiles) > 5 {
		result = append(result, fmt.Sprintf("...and %d more config changes", len(configFiles)-5))
	}

	// Add other changes (limit to 3)
	if len(otherChanges) > 0 {
		limit := 3
		if len(otherChanges) < limit {
			limit = len(otherChanges)
		}
		result = append(result, otherChanges[:limit]...)
		if len(otherChanges) > 3 {
			result = append(result, fmt.Sprintf("...and %d more changes", len(otherChanges)-3))
		}
	}

	return result
}

// commitContainer commits container changes to its image
func commitContainer(containerName, imageName string) error {
	return rt.Commit(containerName, imageName)
}

// deleteContainer removes a container without printing
func deleteContainer(containerName string) error {
	return rt.RemoveContainer(containerName)
}

// determineImage figures out which image to use for the given directory
func determineImage(dir string) (string, error) {
	// Check for project profile
	projectProfile, err := profile.LoadProject(dir)
	if err != nil {
		return "", fmt.Errorf("checking project profile: %w", err)
	}

	if projectProfile != nil {
		// Project profile exists - use project image
		imageName := projectProfile.ImageName()

		if !rt.ImageExists(imageName) {
			colorYellow.Printf("Project image %s not found. Building...\n\n", imageName)
			if err := buildProjectImage(projectProfile); err != nil {
				return "", fmt.Errorf("building project image: %w", err)
			}
			fmt.Println()
		}

		return imageName, nil
	}

	// No project profile - use base image
	if !rt.ImageExists("glovebox:base") {
		// Check if global profile exists
		globalProfile, err := profile.LoadGlobal()
		if err != nil {
			return "", fmt.Errorf("checking global profile: %w", err)
		}

		if globalProfile == nil {
			return "", fmt.Errorf("no glovebox profile found.\nRun 'glovebox init --base' to create a global profile first")
		}

		colorYellow.Println("Base image glovebox:base not found. Building...")
		if err := buildBaseImage(); err != nil {
			return "", fmt.Errorf("building base image: %w", err)
		}
		fmt.Println()
	}

	return "glovebox:base", nil
}
