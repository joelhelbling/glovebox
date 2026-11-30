package cmd

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/joelhelbling/glovebox/internal/docker"
	"github.com/joelhelbling/glovebox/internal/profile"
	"github.com/joelhelbling/glovebox/internal/runtime"
	"github.com/joelhelbling/glovebox/internal/ui"
	"github.com/spf13/cobra"
)

var (
	runFresh bool
	runRM    bool
	runYes   bool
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
container's writable layer. After exiting, you'll be shown a summary of changes
if any were detected.

Use --fresh to recreate the project's persistent container from the current
image (pass -y/--yes to skip confirmation prompts).
Use --rm to launch an ephemeral container that is removed on exit without
touching the project's persistent container.`,
	Args: cobra.MaximumNArgs(1),
	RunE: runRun,
}

func init() {
	runCmd.Flags().BoolVar(&runFresh, "fresh", false, "Recreate the project's persistent container from the current image")
	runCmd.Flags().BoolVar(&runRM, "rm", false, "Run an ephemeral container that is automatically removed on exit")
	runCmd.Flags().BoolVarP(&runYes, "yes", "y", false, "Skip confirmation prompts (e.g., when using --fresh)")
	runCmd.MarkFlagsMutuallyExclusive("fresh", "rm")
	rootCmd.AddCommand(runCmd)
}

func runRun(cmd *cobra.Command, args []string) error {
	if runFresh && runRM {
		return fmt.Errorf("--fresh and --rm cannot be used together")
	}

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

	// Determine which image to use (and fetch its current digest in one inspect call)
	imageName, imageDigest, err := determineImage(absPath)
	if err != nil {
		if errors.Is(err, ErrAborted) && cmd != nil {
			cmd.SilenceUsage = true
		}
		return err
	}

	dirName := filepath.Base(absPath)
	// Mount workspace at /<dirName> so the prompt shows the project name
	workspacePath := "/" + dirName

	// Determine OS from profile
	osName := getEffectiveOS(absPath)

	// Ephemeral mode (--rm): distinct container name, never touches persistent container
	if runRM {
		containerName := docker.EphemeralContainerName(absPath, os.Getpid())
		passthroughVars := collectHostPassthroughVars(absPath)

		banner := ui.NewBanner()
		banner.Print(ui.BannerInfo{
			Workspace:       collapsePath(absPath),
			OS:              osName,
			Runtime:         rt.Name(),
			Image:           imageName,
			Container:       containerName,
			ContainerStatus: "ephemeral",
			PassthroughEnv:  passthroughVars,
		})

		printProfileDriftWarnings(absPath)

		return createAndStartContainerWithEnv(containerName, imageName, absPath, workspacePath, true)
	}

	// Persistent mode
	containerName := docker.ContainerName(absPath)

	// Inspect container once for Exists, Running, ImageDigest, Env, and Labels
	state, err := rt.InspectContainer(containerName)
	if err != nil {
		return fmt.Errorf("inspecting container %s: %w", containerName, err)
	}

	// Handle --fresh: remove existing stopped container before recreating
	if runFresh && state.Exists {
		if state.Running {
			return fmt.Errorf("container %s is currently running; exit the running session before using --fresh", containerName)
		}

		if !runYes {
			if err := confirmFreshDiscard(containerName, workspacePath); err != nil {
				if errors.Is(err, ErrAborted) && cmd != nil {
					cmd.SilenceUsage = true
				}
				return err
			}
		}

		if err := rt.RemoveContainer(containerName); err != nil {
			return fmt.Errorf("removing container: %w", err)
		}
		state = &runtime.ContainerState{Exists: false}
	}

	// Determine container status for banner
	var containerStatus string
	if state.Running {
		containerStatus = "running"
	} else if state.Exists {
		containerStatus = "existing"
	} else {
		containerStatus = "new"
	}

	// Get passthrough env vars for banner (only relevant for new containers)
	var passthroughVars []string
	if !state.Exists {
		passthroughVars = collectHostPassthroughVars(absPath)
	}

	// Display the banner
	banner := ui.NewBanner()
	banner.Print(ui.BannerInfo{
		Workspace:       collapsePath(absPath),
		OS:              osName,
		Runtime:         rt.Name(),
		Image:           imageName,
		Container:       containerName,
		ContainerStatus: containerStatus,
		PassthroughEnv:  passthroughVars,
	})

	// Print non-blocking profile drift warnings
	printProfileDriftWarnings(absPath)

	// Print stale container warnings for existing containers (not freshly recreated)
	if state.Exists && !runFresh {
		cDrift := checkContainerDrift(absPath, state, imageDigest)
		prompt := ui.NewPrompt()
		if cDrift.ImageStale {
			fmt.Print(prompt.RenderWarning(fmt.Sprintf(
				`Container was created from an older version of %s. Run "glovebox run --fresh" or "glovebox reset" to recreate it.`,
				imageName,
			)))
		}
		if cDrift.HasEnvDrift() {
			fmt.Print(prompt.RenderWarning(fmt.Sprintf(
				`Container environment is out of date (%s). Run "glovebox run --fresh" or "glovebox reset" to recreate it.`,
				cDrift.FormatEnvSummary(),
			)))
		}
	}

	if state.Running {
		// Container is already running - attach to it
		colorYellow.Printf("Attaching to running container...\n")
		return attachToContainer(containerName, absPath, workspacePath)
	}

	if state.Exists {
		// Container exists but stopped - start it
		if err := startContainer(containerName, absPath, workspacePath); err != nil {
			return err
		}
	} else {
		// Create new persistent container
		if err := createAndStartContainerWithEnv(containerName, imageName, absPath, workspacePath, false); err != nil {
			return err
		}
	}

	// After container exits, check for changes and show exit summary
	return handlePostExit(containerName, imageName, workspacePath)
}

func collectHostPassthroughVars(absPath string) []string {
	passthroughEnv, err := profile.EffectivePassthroughEnv(absPath)
	if err != nil {
		colorYellow.Printf("Warning: could not load passthrough env: %v\n", err)
		return nil
	}
	var vars []string
	for _, env := range passthroughEnv {
		if os.Getenv(env) != "" {
			vars = append(vars, env)
		}
	}
	return vars
}

func printProfileDriftWarnings(absPath string) {
	warnings := collectProfileDriftWarnings(absPath, rt)
	if len(warnings) == 0 {
		return
	}
	prompt := ui.NewPrompt()
	for _, w := range warnings {
		fmt.Print(prompt.RenderWarning(w))
	}
}

func confirmFreshDiscard(containerName, workspacePath string) error {
	if rt.Capabilities().SupportsDiff {
		changes, err := getContainerDiff(containerName)
		if err != nil {
			colorYellow.Printf("Warning: could not check container for uncommitted changes: %v\n", err)
			fmt.Print("Discard existing container and start fresh? [y/N]: ")
			if !confirmPrompt() {
				fmt.Println("Aborted.")
				return ErrAborted
			}
			return nil
		}

		summary := summarizeChanges(changes, workspacePath)
		if len(summary) == 0 {
			return nil
		}

		colorYellow.Println("⚠ Container has uncommitted changes:")
		for _, item := range summary {
			fmt.Printf("  - %s\n", item)
		}
		fmt.Print("Discard uncommitted changes and start fresh? [y/N]: ")
		if !confirmPrompt() {
			fmt.Println("Aborted.")
			return ErrAborted
		}
		return nil
	}

	// Runtime does not support filesystem diff (e.g., Apple Containers):
	// prompt because Glovebox cannot prove the container has no uncommitted changes.
	colorYellow.Printf("⚠ Cannot inspect uncommitted changes on %s.\n", rt.Name())
	fmt.Print("Discard existing container and start fresh? [y/N]: ")
	if !confirmPrompt() {
		fmt.Println("Aborted.")
		return ErrAborted
	}
	return nil
}

// attachToContainer attaches to a running container
func attachToContainer(containerName, absPath, workspacePath string) error {
	return rt.Attach(containerName, workspacePath, getEffectiveShell(absPath))
}

// startContainer starts an existing stopped container
func startContainer(name, hostPath, workspacePath string) error {
	return rt.StartInteractive(name)
}

// createAndStartContainerWithEnv creates a new container with effective passthrough env vars
// and stamps the glovebox.passthrough_env label.
func createAndStartContainerWithEnv(name, imageName, hostPath, workspacePath string, remove bool) error {
	passthroughEnv, err := profile.EffectivePassthroughEnv(hostPath)
	if err != nil {
		passthroughEnv = nil
	}

	env := make(map[string]string)
	var injectedKeys []string
	for _, envName := range passthroughEnv {
		if val := os.Getenv(envName); val != "" {
			env[envName] = val
			injectedKeys = append(injectedKeys, envName)
		}
	}
	sort.Strings(injectedKeys)
	env["MISE_TRUSTED_CONFIG_PATHS"] = fmt.Sprintf("%s:%s/**", workspacePath, workspacePath)

	labels := map[string]string{
		runtime.PassthroughEnvLabel: strings.Join(injectedKeys, ","),
	}

	return rt.RunInteractive(runtime.RunConfig{
		ContainerName: name,
		ImageName:     imageName,
		HostPath:      hostPath,
		WorkspacePath: workspacePath,
		Env:           env,
		Labels:        labels,
		Hostname:      "glovebox",
		Remove:        remove,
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

// homeNoiseAddedPaths are exact paths under a user's home directory (/home/dev/ or /root/)
// observed to be auto-created by shells on a no-op first startup. They are filtered only
// when added ("A") so modifications ("C"), deletions ("D"), and matching paths outside
// home directories (e.g. /srv/dotfiles/.config/fish/..., /etc/zsh/.zcompdump) are still
// reported.
//
// Deliberate trade-offs:
//   - ~/.config/fish/config.fish is NOT listed here (it is pre-created by the fish mods at
//     image build so no-op sessions stay clean while any user edit to config.fish is always
//     reported as "C" and never dropped by `run --fresh`).
//   - ~/.config/fish/fish_variables is filtered only on "A" (auto-created on first startup
//     by fish 3.x on Alpine and Fedora); edits to a committed fish_variables ("C") are still
//     reported, while first-session `set -U` / `fish_add_path` before committing shares that
//     newly-created file (an inherent trade-off of pattern filtering vs. a baseline snapshot).
var homeNoiseAddedPaths = map[string]bool{
	"/home/dev/.zcompdump":                              true,
	"/root/.zcompdump":                                  true,
	"/home/dev/.local/share/fish":                       true,
	"/root/.local/share/fish":                           true,
	"/home/dev/.local/share/fish/generated_completions": true,
	"/root/.local/share/fish/generated_completions":     true,
	"/home/dev/.config/fish/functions":                  true,
	"/root/.config/fish/functions":                      true,
	"/home/dev/.config/fish/completions":                true,
	"/root/.config/fish/completions":                    true,
	"/home/dev/.config/fish/conf.d":                     true,
	"/root/.config/fish/conf.d":                         true,
	"/home/dev/.config/fish/fish_variables":             true,
	"/root/.config/fish/fish_variables":                 true,
}

// homeNoiseAddedParentDirs are standard XDG/shell parent directories under home that may
// be newly added ("A") solely to hold shell startup files (e.g. ~/.local/share created
// for ~/.local/share/fish/fish_history). They are collapsed only when every recorded
// descendant beneath them is noisy; arbitrary user directories (e.g. /home/dev/notes)
// are never collapsed.
var homeNoiseAddedParentDirs = map[string]bool{
	"/home/dev/.local":       true,
	"/home/dev/.local/share": true,
	"/home/dev/.config":      true,
	"/home/dev/.config/fish": true,
	"/root/.local":           true,
	"/root/.local/share":     true,
	"/root/.config":          true,
	"/root/.config/fish":     true,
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

// isNoiseEntry returns true if a diff entry (changeType + path) is shell/system noise.
func isNoiseEntry(changeType, path string) bool {
	if changeType == "A" && homeNoiseAddedPaths[path] {
		return true
	}
	return isNoiseFile(path)
}

// isWorkspacePath returns true if path matches "/workspace" or workspacePath.
func isWorkspacePath(path, workspacePath string) bool {
	if path == "/workspace" || strings.HasPrefix(path, "/workspace/") {
		return true
	}
	wp := strings.TrimRight(workspacePath, "/")
	if wp != "" && (path == wp || strings.HasPrefix(path, wp+"/")) {
		return true
	}
	return false
}

// filterNoise takes all changes and returns only meaningful ones.
// It automatically filters parent directories if all their descendants are noise.
func filterNoise(changes []string, workspacePath string) []string {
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
		if isWorkspacePath(path, workspacePath) {
			continue
		}

		allPaths[path] = changeType

		if isNoiseEntry(changeType, path) {
			noisyPaths[path] = true
		}
	}

	// Second pass: mark parent directories of noisy files as noisy too.
	// - "C" (changed) ancestor dirs are marked noisy because Docker marks parent dirs
	//   changed whenever a child is written.
	// - "A" (added) ancestor dirs are marked noisy ONLY for known home XDG/shell parent
	//   directories (homeNoiseAddedParentDirs) when every recorded descendant beneath
	//   them is noisy (e.g. ~/.local/share created solely for fish_history).
	addedAncestors := make(map[string]bool)
	for noisyPath := range noisyPaths {
		parts := strings.Split(noisyPath, "/")
		for i := 1; i < len(parts); i++ {
			parentPath := strings.Join(parts[:i], "/")
			if parentPath == "" {
				continue
			}
			changeType, exists := allPaths[parentPath]
			if !exists || noisyPaths[parentPath] {
				continue
			}
			if changeType == "C" {
				noisyPaths[parentPath] = true
			} else if changeType == "A" && homeNoiseAddedParentDirs[parentPath] {
				addedAncestors[parentPath] = true
			}
		}
	}

	if len(addedAncestors) > 0 {
		ancestors := make([]string, 0, len(addedAncestors))
		for p := range addedAncestors {
			ancestors = append(ancestors, p)
		}
		sort.Slice(ancestors, func(i, j int) bool {
			return len(ancestors[i]) > len(ancestors[j])
		})
		for _, parent := range ancestors {
			prefix := parent + "/"
			allDescendantsNoisy := true
			for p := range allPaths {
				if strings.HasPrefix(p, prefix) && !noisyPaths[p] {
					allDescendantsNoisy = false
					break
				}
			}
			if allDescendantsNoisy {
				noisyPaths[parent] = true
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

		if isWorkspacePath(path, workspacePath) {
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
func summarizeChanges(changes []string, workspacePath string) []string {
	// Filter out noise first
	meaningful := filterNoise(changes, workspacePath)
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
				} else if changeType == "D" {
					configFiles = append(configFiles, "deleted "+filename)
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

// determineImage figures out which image to use for the given directory and returns
// its name and current digest. Auto-builds only when ErrImageNotFound is returned.
func determineImage(dir string) (string, string, error) {
	// Check for project profile
	projectProfile, err := profile.LoadProject(dir)
	if err != nil {
		return "", "", fmt.Errorf("checking project profile: %w", err)
	}

	if projectProfile != nil {
		// Project profile exists - use project image
		imageName := projectProfile.ImageName()

		imgDigest, err := rt.GetImageDigest(imageName)
		if err == nil {
			return imageName, imgDigest, nil
		}
		if !errors.Is(err, runtime.ErrImageNotFound) {
			return "", "", fmt.Errorf("checking project image %s: %w", imageName, err)
		}

		// Ensure base image / global profile exists before building project image
		if _, baseErr := rt.GetImageDigest("glovebox:base"); errors.Is(baseErr, runtime.ErrImageNotFound) {
			if err := ensureGlobalProfileHandoff(); err != nil {
				return "", "", err
			}
		} else if baseErr != nil {
			return "", "", fmt.Errorf("checking base image glovebox:base: %w", baseErr)
		}

		colorYellow.Printf("Project image %s not found. Building...\n\n", imageName)
		if err := buildProjectImage(projectProfile); err != nil {
			return "", "", fmt.Errorf("building project image: %w", err)
		}
		fmt.Println()

		imgDigest, _ = rt.GetImageDigest(imageName)
		return imageName, imgDigest, nil
	}

	// No project profile - use base image
	imgDigest, err := rt.GetImageDigest("glovebox:base")
	if err == nil {
		return "glovebox:base", imgDigest, nil
	}
	if !errors.Is(err, runtime.ErrImageNotFound) {
		return "", "", fmt.Errorf("checking base image glovebox:base: %w", err)
	}

	if err := ensureGlobalProfileHandoff(); err != nil {
		return "", "", err
	}

	colorYellow.Println("Base image glovebox:base not found. Building...")
	if err := buildBaseImage(); err != nil {
		return "", "", fmt.Errorf("building base image: %w", err)
	}
	fmt.Println()

	imgDigest, _ = rt.GetImageDigest("glovebox:base")
	return "glovebox:base", imgDigest, nil
}

// ensureGlobalProfileHandoff ensures ~/.glovebox/profile.yaml exists before building
// glovebox:base, prompting the user to run 'glovebox init --base' if it is missing.
func ensureGlobalProfileHandoff() error {
	globalProfile, err := profile.LoadGlobal()
	if err != nil {
		return fmt.Errorf("checking global profile: %w", err)
	}
	if globalProfile != nil {
		return nil
	}

	reader := bufio.NewReader(promptReader)
	fmt.Println("No glovebox base profile found.")
	fmt.Print("Run 'glovebox init --base' now to set up your base environment? [Y/n]: ")

	line, readErr := reader.ReadString('\n')
	answer := strings.TrimSpace(strings.ToLower(line))
	if (readErr != nil && answer == "") || (answer != "" && answer != "y" && answer != "yes") {
		return fmt.Errorf("no glovebox profile found.\nRun 'glovebox init --base' to create a global profile first")
	}

	if err := runInteractiveBaseInit(reader); err != nil {
		return err
	}

	globalProfile, err = profile.LoadGlobal()
	if err != nil {
		return fmt.Errorf("checking global profile: %w", err)
	}
	if globalProfile == nil {
		return ErrAborted
	}

	return nil
}
