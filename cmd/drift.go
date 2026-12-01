package cmd

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/joelhelbling/glovebox/internal/digest"
	"github.com/joelhelbling/glovebox/internal/envfile"
	"github.com/joelhelbling/glovebox/internal/generator"
	"github.com/joelhelbling/glovebox/internal/profile"
	"github.com/joelhelbling/glovebox/internal/runtime"
	agentstate "github.com/joelhelbling/glovebox/internal/state"
)

// ErrAborted is returned when a user declines (or closes stdin on) an interactive confirmation prompt.
var ErrAborted = errors.New("aborted")

// dockerfileDriftState classifies the drift state between a profile, its on-disk
// Dockerfile, and the Dockerfile digest last built into an image on the active runtime.
type dockerfileDriftState int

const (
	dockerfileUpToDate dockerfileDriftState = iota
	dockerfileProfileChanged
	dockerfileModified
	dockerfileImageBehind
)

// checkDockerfileDrift checks whether a profile, its on-disk Dockerfile, or the
// active runtime's built image has drifted. Missing BuiltDockerfileDigests for the
// active runtime (or a nil runtime) is treated as unknown (no image-behind drift).
func checkDockerfileDrift(p *profile.Profile, expectedContent string, r runtime.Runtime) dockerfileDriftState {
	if p == nil || p.Build.DockerfileDigest == "" {
		return dockerfileUpToDate
	}

	var expectedDigest string
	var profileChanged bool
	if expectedContent != "" {
		expectedDigest = digest.Calculate(expectedContent)
		profileChanged = expectedDigest != p.Build.DockerfileDigest
	}

	var fileModified bool
	if currentFileDigest, err := digest.CalculateFile(p.DockerfilePath()); err == nil {
		fileModified = currentFileDigest != p.Build.DockerfileDigest
	}

	var imageBehind bool
	if r != nil {
		if builtDigest := p.GetBuiltDockerfileDigest(r.ID()); builtDigest != "" {
			if (expectedDigest != "" && expectedDigest != builtDigest) || p.Build.DockerfileDigest != builtDigest {
				imageBehind = true
			}
		}
	}

	switch {
	case profileChanged:
		return dockerfileProfileChanged
	case fileModified:
		return dockerfileModified
	case imageBehind:
		return dockerfileImageBehind
	default:
		return dockerfileUpToDate
	}
}

// checkBaseImageDrift reports whether glovebox:base has a different digest on the active
// runtime than the one recorded when projectProfile was last built.
// Returns false when no base digest is recorded for the active runtime (cross-runtime safe).
func checkBaseImageDrift(projectProfile *profile.Profile, r runtime.Runtime) bool {
	if projectProfile == nil || r == nil {
		return false
	}
	recordedBase := projectProfile.GetBaseDigest(r.ID())
	if recordedBase == "" {
		return false
	}
	currentBase, err := r.GetImageDigest("glovebox:base")
	if err != nil || currentBase == "" {
		return false
	}
	return currentBase != recordedBase
}

// collectProfileDriftWarnings inspects global and project profiles and Dockerfiles for
// drift against the last built images. All load and generator errors are non-fatal so
// drift checks never block `glovebox run`.
func collectProfileDriftWarnings(projectDir string, r runtime.Runtime) []string {
	var warnings []string

	globalProfile, _ := profile.LoadGlobal()
	projectProfile, _ := profile.LoadProject(projectDir)

	var baseState dockerfileDriftState
	if globalProfile != nil && globalProfile.Build.DockerfileDigest != "" {
		expectedBase, err := generator.GenerateBase(globalProfile.Mods)
		if err != nil {
			expectedBase = ""
		}
		baseState = checkDockerfileDrift(globalProfile, expectedBase, r)
	}

	if projectProfile != nil {
		var baseMods []string
		if globalProfile != nil {
			baseMods = globalProfile.Mods
		}

		var projState dockerfileDriftState
		if projectProfile.Build.DockerfileDigest != "" {
			expectedProj, err := generator.GenerateProject(projectProfile.Mods, baseMods)
			if err != nil {
				expectedProj = ""
			}
			projState = checkDockerfileDrift(projectProfile, expectedProj, r)
		}

		switch baseState {
		case dockerfileProfileChanged:
			warnings = append(warnings, `Base profile has changed since the base image was last built. Run "glovebox build --base" (and then "glovebox build") to update the image.`)
		case dockerfileModified:
			warnings = append(warnings, `Base Dockerfile has been modified since last generation. Run "glovebox build --base" (and then "glovebox build") to rebuild.`)
		case dockerfileImageBehind:
			warnings = append(warnings, `Base Dockerfile has been regenerated since the base image was last built. Run "glovebox build --base" (and then "glovebox build") to update the image.`)
		}

		switch projState {
		case dockerfileProfileChanged:
			warnings = append(warnings, `Project profile has changed since the project image was last built. Run "glovebox build" to update the image.`)
		case dockerfileModified:
			warnings = append(warnings, `Project Dockerfile has been modified since last generation. Run "glovebox build" to rebuild.`)
		case dockerfileImageBehind:
			warnings = append(warnings, `Project Dockerfile has been regenerated since the project image was last built. Run "glovebox build" to update the image.`)
		default:
			if checkBaseImageDrift(projectProfile, r) {
				warnings = append(warnings, `Base image glovebox:base has changed since this project image was built. Run "glovebox build" to update the image.`)
			}
		}

		return warnings
	}

	switch baseState {
	case dockerfileProfileChanged:
		warnings = append(warnings, `Base profile has changed since the base image was last built. Run "glovebox build --base" to update the image.`)
	case dockerfileModified:
		warnings = append(warnings, `Base Dockerfile has been modified since last generation. Run "glovebox build --base" to rebuild.`)
	case dockerfileImageBehind:
		warnings = append(warnings, `Base Dockerfile has been regenerated since the base image was last built. Run "glovebox build --base" to update the image.`)
	}

	return warnings
}

// containerDrift captures how an existing container has drifted from the current image,
// effective environment variables, and mod-declared persisted state mounts.
type containerDrift struct {
	ImageStale   bool
	AddedEnv     []string // Host-set passthrough_env / env-file keys missing from container
	RemovedEnv   []string // Keys stamped in container label but no longer desired
	ChangedEnv   []string // Keys present in both whose desired value differs from container value
	AddedState   []string // Desired persist paths missing from existing container
	RemovedState []string // Stamped persist paths no longer declared by any mod
	ChangedState []string // Persist paths whose isolation mode changed (shared <-> isolated)
	StateErr     error    // Error resolving desired state mounts, if any
}

// HasEnvDrift reports whether any passthrough_env drift was detected.
func (d containerDrift) HasEnvDrift() bool {
	return len(d.AddedEnv) > 0 || len(d.RemovedEnv) > 0 || len(d.ChangedEnv) > 0
}

// FormatEnvSummary formats env drift using variable names only (never values).
func (d containerDrift) FormatEnvSummary() string {
	var parts []string
	if len(d.AddedEnv) > 0 {
		parts = append(parts, fmt.Sprintf("added: %s", strings.Join(d.AddedEnv, ", ")))
	}
	if len(d.RemovedEnv) > 0 {
		parts = append(parts, fmt.Sprintf("removed: %s", strings.Join(d.RemovedEnv, ", ")))
	}
	if len(d.ChangedEnv) > 0 {
		parts = append(parts, fmt.Sprintf("changed: %s", strings.Join(d.ChangedEnv, ", ")))
	}
	return strings.Join(parts, "; ")
}

// HasStateDrift reports whether any persisted state mount drift was detected.
func (d containerDrift) HasStateDrift() bool {
	return len(d.AddedState) > 0 || len(d.RemovedState) > 0 || len(d.ChangedState) > 0
}

// FormatStateSummary formats state mount drift using container paths and modes only.
func (d containerDrift) FormatStateSummary() string {
	return agentstate.MountDrift{
		Added:   d.AddedState,
		Removed: d.RemovedState,
		Changed: d.ChangedState,
	}.FormatSummary()
}

// checkContainerDrift compares an existing container's state against the current image
// digest, effective environment variables (from env files and passthrough_env), and
// mod-declared persisted state mounts. Makes zero CLI calls.
func checkContainerDrift(projectDir string, state *runtime.ContainerState, currentImageDigest string) containerDrift {
	var d containerDrift
	if state == nil || !state.Exists {
		return d
	}

	if state.ImageDigest != "" && currentImageDigest != "" && state.ImageDigest != currentImageDigest {
		d.ImageStale = true
	}

	// Check persisted state mount drift independently of env-file resolution.
	if desiredMounts, stateErr := resolveProjectStateMounts(projectDir, false); stateErr != nil {
		d.StateErr = stateErr
	} else {
		stampedState, hasStateLabel := state.Labels[runtime.PersistMountsLabel]
		md := agentstate.DiffMounts(desiredMounts, stampedState, hasStateLabel)
		d.AddedState = md.Added
		d.RemovedState = md.Removed
		d.ChangedState = md.Changed
	}

	passthroughEnv, err := profile.EffectivePassthroughEnv(projectDir)
	if err != nil {
		return d
	}

	envRes, err := envfile.Resolve(envfile.ResolveOptions{
		ProjectDir:       projectDir,
		PassthroughNames: passthroughEnv,
	})
	if err != nil {
		return d
	}

	desiredEnv := envRes.Values
	desiredKeys := envRes.Keys()

	// Exempt keys intentionally set via `glovebox run -e` so one-off overrides on a
	// persistent container do not trigger permanent drift warnings on subsequent runs.
	cliSet := make(map[string]bool)
	if cliVal, ok := state.Labels[runtime.CLIEnvLabel]; ok {
		for _, raw := range strings.Split(cliVal, ",") {
			if k := strings.TrimSpace(raw); k != "" {
				cliSet[k] = true
			}
		}
	}

	labelVal, hasLabel := state.Labels[runtime.PassthroughEnvLabel]
	if hasLabel {
		stampedSet := make(map[string]bool)
		var stampedKeys []string
		for _, raw := range strings.Split(labelVal, ",") {
			k := strings.TrimSpace(raw)
			if k != "" && !stampedSet[k] {
				stampedSet[k] = true
				stampedKeys = append(stampedKeys, k)
			}
		}
		sort.Strings(stampedKeys)

		for _, k := range desiredKeys {
			if cliSet[k] {
				continue
			}
			hostVal := desiredEnv[k]
			cVal, inEnv := state.Env[k]
			if !stampedSet[k] || !inEnv {
				d.AddedEnv = append(d.AddedEnv, k)
			} else if cVal != hostVal {
				d.ChangedEnv = append(d.ChangedEnv, k)
			}
		}
		for _, k := range stampedKeys {
			if cliSet[k] {
				continue
			}
			if _, stillDesired := desiredEnv[k]; !stillDesired {
				d.RemovedEnv = append(d.RemovedEnv, k)
			}
		}
		return d
	}

	// Legacy fallback (containers created before PR 3 without glovebox.passthrough_env label):
	// one-direction check only so image-defined env vars are never flagged as false positives.
	for _, k := range desiredKeys {
		hostVal := desiredEnv[k]
		cVal, inEnv := state.Env[k]
		if !inEnv {
			d.AddedEnv = append(d.AddedEnv, k)
		} else if cVal != hostVal {
			d.ChangedEnv = append(d.ChangedEnv, k)
		}
	}

	return d
}
