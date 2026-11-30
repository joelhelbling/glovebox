package cmd

import (
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/joelhelbling/glovebox/internal/digest"
	"github.com/joelhelbling/glovebox/internal/generator"
	"github.com/joelhelbling/glovebox/internal/profile"
	"github.com/joelhelbling/glovebox/internal/runtime"
)

// ErrAborted is returned when a user declines (or closes stdin on) an interactive confirmation prompt.
var ErrAborted = errors.New("aborted")

// checkDockerfileDrift checks whether a profile's generated Dockerfile or on-disk
// Dockerfile has drifted from the last built DockerfileDigest.
func checkDockerfileDrift(p *profile.Profile, expectedContent string) (profileChanged bool, fileModified bool) {
	if p == nil || p.Build.DockerfileDigest == "" {
		return false, false
	}

	if expectedContent != "" {
		profileChanged = digest.Calculate(expectedContent) != p.Build.DockerfileDigest
	}

	if currentFileDigest, err := digest.CalculateFile(p.DockerfilePath()); err == nil {
		fileModified = currentFileDigest != p.Build.DockerfileDigest
	}

	return profileChanged, fileModified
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

	var baseProfileChanged, baseFileModified bool
	if globalProfile != nil && globalProfile.Build.DockerfileDigest != "" {
		expectedBase, err := generator.GenerateBase(globalProfile.Mods)
		if err == nil {
			baseProfileChanged, baseFileModified = checkDockerfileDrift(globalProfile, expectedBase)
		}
	}

	if projectProfile != nil {
		var baseMods []string
		if globalProfile != nil {
			baseMods = globalProfile.Mods
		}

		var projProfileChanged, projFileModified bool
		if projectProfile.Build.DockerfileDigest != "" {
			expectedProj, err := generator.GenerateProject(projectProfile.Mods, baseMods)
			if err == nil {
				projProfileChanged, projFileModified = checkDockerfileDrift(projectProfile, expectedProj)
			}
		}

		if baseProfileChanged {
			warnings = append(warnings, `Base profile has changed since the base image was last built. Run "glovebox build --base" (and then "glovebox build") to update the image.`)
		} else if baseFileModified {
			warnings = append(warnings, `Base Dockerfile has been modified since last generation. Run "glovebox build --base" (and then "glovebox build") to rebuild.`)
		}

		if projProfileChanged {
			warnings = append(warnings, `Project profile has changed since the project image was last built. Run "glovebox build" to update the image.`)
		} else if projFileModified {
			warnings = append(warnings, `Project Dockerfile has been modified since last generation. Run "glovebox build" to rebuild.`)
		} else if checkBaseImageDrift(projectProfile, r) {
			warnings = append(warnings, `Base image glovebox:base has changed since this project image was built. Run "glovebox build" to update the image.`)
		}

		return warnings
	}

	if baseProfileChanged {
		warnings = append(warnings, `Base profile has changed since the base image was last built. Run "glovebox build --base" to update the image.`)
	} else if baseFileModified {
		warnings = append(warnings, `Base Dockerfile has been modified since last generation. Run "glovebox build --base" to rebuild.`)
	}

	return warnings
}

// containerDrift captures how an existing container has drifted from the current image
// and effective passthrough_env configuration.
type containerDrift struct {
	ImageStale bool
	AddedEnv   []string // Host-set passthrough_env keys missing from container
	RemovedEnv []string // Keys stamped in container label but no longer in profile or unset on host
	ChangedEnv []string // Keys present in both whose host value differs from container value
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

// checkContainerDrift compares an existing container's state against the current image
// digest and current effective host-set passthrough_env variables. Makes zero CLI calls.
func checkContainerDrift(projectDir string, state *runtime.ContainerState, currentImageDigest string) containerDrift {
	var d containerDrift
	if state == nil || !state.Exists {
		return d
	}

	if state.ImageDigest != "" && currentImageDigest != "" && state.ImageDigest != currentImageDigest {
		d.ImageStale = true
	}

	passthroughEnv, err := profile.EffectivePassthroughEnv(projectDir)
	if err != nil {
		return d
	}

	desiredEnv := make(map[string]string)
	var desiredKeys []string
	for _, key := range passthroughEnv {
		if val := os.Getenv(key); val != "" {
			if _, seen := desiredEnv[key]; !seen {
				desiredEnv[key] = val
				desiredKeys = append(desiredKeys, key)
			}
		}
	}
	sort.Strings(desiredKeys)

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
			hostVal := desiredEnv[k]
			cVal, inEnv := state.Env[k]
			if !stampedSet[k] || !inEnv {
				d.AddedEnv = append(d.AddedEnv, k)
			} else if cVal != hostVal {
				d.ChangedEnv = append(d.ChangedEnv, k)
			}
		}
		for _, k := range stampedKeys {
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
