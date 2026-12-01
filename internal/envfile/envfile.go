package envfile

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/joelhelbling/glovebox/internal/profile"
)

// Source identifies where a resolved environment variable originated.
type Source string

const (
	SourceCLI     Source = "-e flag"
	SourceProject Source = "project file"
	SourceGlobal  Source = "global file"
	SourceHost    Source = "host"
)

// reservedNames are environment variables managed internally by glovebox itself.
// Rejecting them in env files and -e flags keeps banner, label, container env, and drift in sync.
var reservedNames = map[string]bool{
	"MISE_TRUSTED_CONFIG_PATHS": true,
}

// IsReservedName reports whether name is managed internally by glovebox and cannot be overridden.
func IsReservedName(name string) bool {
	return reservedNames[name]
}

// Entry represents a single KEY=VALUE line parsed from an env file or -e flag.
type Entry struct {
	Key   string
	Value string
	Line  int
}

// String formats Entry without ever exposing its value.
func (e Entry) String() string {
	return e.Key
}

// GoString formats Entry without ever exposing its value.
func (e Entry) GoString() string {
	return fmt.Sprintf("Entry{Key:%q, Line:%d}", e.Key, e.Line)
}

// ResolvedVar is a resolved environment variable with its winning value and source.
type ResolvedVar struct {
	Name   string
	Value  string
	Source Source
}

// String formats ResolvedVar by name and source only (never exposing Value).
func (v ResolvedVar) String() string {
	return fmt.Sprintf("%s (%s)", v.Name, v.Source)
}

// GoString formats ResolvedVar without ever exposing Value.
func (v ResolvedVar) GoString() string {
	return fmt.Sprintf("ResolvedVar{Name:%q, Source:%q}", v.Name, v.Source)
}

// Resolution holds all resolved environment variables, their winning sources,
// and any safety warnings (file permissions, git tracking/ignore status).
type Resolution struct {
	Vars     []ResolvedVar     // Sorted by Name across all sources (host, global, project, -e)
	FileVars []ResolvedVar     // Sorted by Name for vars originating from env files (global/project)
	Values   map[string]string // Name -> winning Value
	Sources  map[string]Source // Name -> winning Source
	Warnings []string          // Safety warnings (never contain secret values)
}

// Keys returns the sorted list of all resolved variable names.
func (r *Resolution) Keys() []string {
	if r == nil || len(r.Vars) == 0 {
		return nil
	}
	keys := make([]string, len(r.Vars))
	for i, v := range r.Vars {
		keys[i] = v.Name
	}
	return keys
}

// CLIOverrideKeys returns the sorted list of resolved variable names whose winning
// source was a CLI -e override.
func (r *Resolution) CLIOverrideKeys() []string {
	if r == nil || len(r.Vars) == 0 {
		return nil
	}
	var keys []string
	for _, v := range r.Vars {
		if v.Source == SourceCLI {
			keys = append(keys, v.Name)
		}
	}
	return keys
}

// BannerEntries returns human-readable "NAME (source)" entries for banner display,
// never containing secret values.
func (r *Resolution) BannerEntries() []string {
	if r == nil || len(r.Vars) == 0 {
		return nil
	}
	out := make([]string, len(r.Vars))
	for i, v := range r.Vars {
		out[i] = v.String()
	}
	return out
}

// ResolveOptions configures env resolution across passthrough_env, global/project
// env files, and CLI -e overrides.
type ResolveOptions struct {
	ProjectDir       string
	GlobalEnvPath    string                      // Defaults to GlobalPath() if empty
	ProjectEnvPath   string                      // Defaults to ProjectPath(ProjectDir) if empty and ProjectDir != ""
	PassthroughNames []string                    // Variable names configured in passthrough_env
	CLIOverrides     []Entry                     // Parsed -e NAME=VALUE overrides
	LookupEnv        func(string) (string, bool) // Defaults to os.LookupEnv if nil
	CheckWarnings    bool                        // If true, collect permission and git safety warnings
	DisplayPath      func(string) string         // Optional path formatter for warnings and errors
}

// GlobalPath returns the path to the global shared env file (~/.glovebox/env).
func GlobalPath() (string, error) {
	globalDir, err := profile.GlobalDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(globalDir, "env"), nil
}

// ProjectPath returns the path to the project-scoped env file (<dir>/.glovebox/env).
func ProjectPath(projectDir string) string {
	return filepath.Join(profile.ProjectDir(projectDir), "env")
}

// ValidName reports whether name is a valid POSIX environment variable identifier
// ([A-Za-z_][A-Za-z0-9_]*).
func ValidName(name string) bool {
	if name == "" {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		isLetter := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_'
		isDigit := c >= '0' && c <= '9'
		if i == 0 && !isLetter {
			return false
		}
		if !isLetter && !isDigit {
			return false
		}
	}
	return true
}

// Parse parses plain KEY=VALUE lines from r.
//   - A leading UTF-8 BOM on line 1 is stripped.
//   - Blank lines and full comment lines (first non-whitespace char is '#') are ignored.
//   - An optional leading "export " prefix is accepted.
//   - Optional matching surrounding single or double quotes are stripped from values;
//     unterminated opening quotes (including multi-line values) are rejected.
//   - No variable interpolation, command substitution, or inline '#' stripping is performed.
//   - Returned errors NEVER echo any part of the offending line (file/line number only).
func Parse(r io.Reader) ([]Entry, error) {
	reader := bufio.NewReader(r)
	var entries []Entry
	lineNum := 0

	for {
		line, err := reader.ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return nil, fmt.Errorf("reading env file: %w", err)
		}
		if len(line) == 0 && errors.Is(err, io.EOF) {
			break
		}
		lineNum++

		if lineNum == 1 {
			line = strings.TrimPrefix(line, "\uFEFF")
		}

		// Strip trailing newline and optional CR
		line = strings.TrimRight(line, "\r\n")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			if errors.Is(err, io.EOF) {
				break
			}
			continue
		}

		eqIdx := strings.IndexByte(line, '=')
		if eqIdx < 0 {
			return nil, fmt.Errorf("line %d: invalid entry (expected KEY=VALUE)", lineNum)
		}

		key := strings.TrimSpace(line[:eqIdx])
		if strings.HasPrefix(key, "export ") || strings.HasPrefix(key, "export\t") {
			key = strings.TrimSpace(key[len("export"):])
		}
		if key == "" {
			return nil, fmt.Errorf("line %d: empty variable name", lineNum)
		}
		if !ValidName(key) {
			return nil, fmt.Errorf("line %d: invalid variable name", lineNum)
		}
		if IsReservedName(key) {
			return nil, fmt.Errorf("line %d: %s is managed by glovebox and cannot be overridden", lineNum, key)
		}

		rawVal := strings.Trim(line[eqIdx+1:], " \t")

		// An unquoted value must not be empty or consist only of '=' characters
		// (prevents bare single- or double-padded base64 tokens pasted without a KEY=
		// prefix from being mistaken for variable names). Intentional empty or '='-only
		// values must be quoted (KEY="" or KEY="=").
		if strings.Trim(rawVal, "=") == "" {
			return nil, fmt.Errorf("line %d: empty or '='-only unquoted value (use KEY=\"\" for an empty value)", lineNum)
		}

		val, quoteErr := parseValue(rawVal, lineNum)
		if quoteErr != nil {
			return nil, quoteErr
		}

		entries = append(entries, Entry{
			Key:   key,
			Value: val,
			Line:  lineNum,
		})

		if errors.Is(err, io.EOF) {
			break
		}
	}

	return entries, nil
}

// parseValue strips one layer of matching surrounding single or double quotes while
// rejecting unterminated opening quotes (e.g. multi-line PEM values) and trailing text
// after a closing quote (e.g. KEY="value" # note). Content inside quotes is kept literal.
func parseValue(rawVal string, lineNum int) (string, error) {
	if len(rawVal) > 0 && (rawVal[0] == '"' || rawVal[0] == '\'') {
		quote := rawVal[0]
		if len(rawVal) < 2 {
			return "", fmt.Errorf("line %d: unterminated quote (multi-line values are not supported)", lineNum)
		}
		if rawVal[len(rawVal)-1] == quote {
			return rawVal[1 : len(rawVal)-1], nil
		}
		if strings.IndexByte(rawVal[1:], quote) >= 0 {
			return "", fmt.Errorf("line %d: unexpected text after closing quote", lineNum)
		}
		return "", fmt.Errorf("line %d: unterminated quote (multi-line values are not supported)", lineNum)
	}
	return rawVal, nil
}

// ParseFile reads and parses an env file at path.
// If the file does not exist, it returns (nil, false, nil).
// Returned errors never include secret values.
func ParseFile(path string) ([]Entry, bool, error) {
	return parseFileWithDisplay(path, path)
}

func parseFileWithDisplay(path, displayPath string) ([]Entry, bool, error) {
	if displayPath == "" {
		displayPath = path
	}
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("opening env file %s: %w", displayPath, err)
	}
	defer f.Close()

	entries, err := Parse(f)
	if err != nil {
		return nil, true, fmt.Errorf("%s: %w", displayPath, err)
	}
	return entries, true, nil
}

// ParseFlag parses a CLI -e NAME=VALUE argument.
// Returned errors never echo the argument or value.
func ParseFlag(raw string) (Entry, error) {
	eqIdx := strings.IndexByte(raw, '=')
	if eqIdx < 0 {
		return Entry{}, fmt.Errorf("invalid -e argument: expected NAME=VALUE")
	}
	key := strings.TrimSpace(raw[:eqIdx])
	if key == "" {
		return Entry{}, fmt.Errorf("invalid -e argument: empty variable name")
	}
	if !ValidName(key) {
		return Entry{}, fmt.Errorf("invalid -e argument: invalid variable name")
	}
	if IsReservedName(key) {
		return Entry{}, fmt.Errorf("invalid -e argument: %s is managed by glovebox and cannot be overridden", key)
	}
	val := raw[eqIdx+1:]
	if strings.ContainsAny(val, "\r\n") {
		return Entry{}, fmt.Errorf("invalid -e value for %s: newlines are not supported", key)
	}
	return Entry{
		Key:   key,
		Value: val,
	}, nil
}

// Resolve merges variables according to precedence (most specific wins):
//  1. CLIOverrides (-e NAME=VALUE)
//  2. Project env file (<project>/.glovebox/env)
//  3. Global env file (~/.glovebox/env)
//  4. PassthroughNames from host environment (non-empty values only)
//
// An explicit empty assignment (KEY="" in an env file or -e KEY=) overrides lower-precedence
// sources (including non-empty host passthrough values) with an empty string.
func Resolve(opts ResolveOptions) (*Resolution, error) {
	lookupEnv := opts.LookupEnv
	if lookupEnv == nil {
		lookupEnv = os.LookupEnv
	}
	displayPath := opts.DisplayPath
	if displayPath == nil {
		displayPath = func(p string) string { return p }
	}

	globalPath := opts.GlobalEnvPath
	if globalPath == "" {
		var err error
		globalPath, err = GlobalPath()
		if err != nil {
			globalPath = ""
		}
	}

	projectPath := opts.ProjectEnvPath
	if projectPath == "" && opts.ProjectDir != "" {
		projectPath = ProjectPath(opts.ProjectDir)
	}

	res := &Resolution{
		Values:  make(map[string]string),
		Sources: make(map[string]Source),
	}

	// 4. Lowest precedence: passthrough_env from host environment (non-empty only)
	for _, name := range opts.PassthroughNames {
		if IsReservedName(name) {
			continue
		}
		if !ValidName(name) {
			if opts.CheckWarnings {
				res.Warnings = append(res.Warnings, "Skipping invalid passthrough_env entry in profile (variable names must match [A-Za-z_][A-Za-z0-9_]*)")
			}
			continue
		}
		if val, ok := lookupEnv(name); ok && val != "" {
			res.Values[name] = val
			res.Sources[name] = SourceHost
		}
	}

	fileValues := make(map[string]string)
	fileSources := make(map[string]Source)

	// 3. Global env file (~/.glovebox/env)
	if globalPath != "" {
		dispGlobal := displayPath(globalPath)
		entries, exists, err := parseFileWithDisplay(globalPath, dispGlobal)
		if err != nil {
			return nil, err
		}
		if exists {
			if opts.CheckWarnings {
				if w := CheckPermissions(globalPath, dispGlobal); w != "" {
					res.Warnings = append(res.Warnings, w)
				}
			}
			for _, e := range entries {
				res.Values[e.Key] = e.Value
				res.Sources[e.Key] = SourceGlobal
				fileValues[e.Key] = e.Value
				fileSources[e.Key] = SourceGlobal
			}
		}
	}

	// 2. Project env file (<project>/.glovebox/env)
	if projectPath != "" {
		dispProj := displayPath(projectPath)
		entries, exists, err := parseFileWithDisplay(projectPath, dispProj)
		if err != nil {
			return nil, err
		}
		if exists {
			if opts.CheckWarnings {
				if w := CheckPermissions(projectPath, dispProj); w != "" {
					res.Warnings = append(res.Warnings, w)
				}
				if w := CheckGitSafety(opts.ProjectDir, projectPath, dispProj); w != "" {
					res.Warnings = append(res.Warnings, w)
				}
			}
			for _, e := range entries {
				res.Values[e.Key] = e.Value
				res.Sources[e.Key] = SourceProject
				fileValues[e.Key] = e.Value
				fileSources[e.Key] = SourceProject
			}
		}
	}

	// 1. Highest precedence: CLI -e NAME=VALUE overrides
	for _, e := range opts.CLIOverrides {
		if IsReservedName(e.Key) {
			return nil, fmt.Errorf("invalid -e argument: %s is managed by glovebox and cannot be overridden", e.Key)
		}
		res.Values[e.Key] = e.Value
		res.Sources[e.Key] = SourceCLI
	}

	// Build sorted Vars
	keys := make([]string, 0, len(res.Values))
	for k := range res.Values {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		res.Vars = append(res.Vars, ResolvedVar{
			Name:   k,
			Value:  res.Values[k],
			Source: res.Sources[k],
		})
	}

	// Build sorted FileVars
	fileKeys := make([]string, 0, len(fileValues))
	for k := range fileValues {
		fileKeys = append(fileKeys, k)
	}
	sort.Strings(fileKeys)
	for _, k := range fileKeys {
		res.FileVars = append(res.FileVars, ResolvedVar{
			Name:   k,
			Value:  fileValues[k],
			Source: fileSources[k],
		})
	}

	return res, nil
}

// CheckPermissions warns if the env file at path is readable by group or others,
// suggesting chmod 600. Returns empty string if the file does not exist or has safe permissions.
func CheckPermissions(path, displayPath string) string {
	info, err := os.Stat(path)
	if err != nil {
		return ""
	}
	perm := info.Mode().Perm()
	if perm&0044 != 0 {
		if displayPath == "" {
			displayPath = path
		}
		return fmt.Sprintf("Env file %s has permissions %04o (readable by group/others). Run: chmod 600 %s", displayPath, perm, displayPath)
	}
	return ""
}

// CheckGitSafety warns if a project env file exists inside a git repository and is
// either tracked by git or not ignored by git. Returns empty string if safe or outside a git repo.
func CheckGitSafety(projectDir, envPath, displayPath string) string {
	if projectDir == "" || envPath == "" {
		return ""
	}
	if _, err := os.Stat(envPath); err != nil {
		return ""
	}
	if exec.Command("git", "-C", projectDir, "rev-parse", "--is-inside-work-tree").Run() != nil {
		return ""
	}

	relPath, err := filepath.Rel(projectDir, envPath)
	if err != nil || strings.HasPrefix(relPath, "..") {
		relPath = filepath.Join(profile.ProjectProfileDir, "env")
	}
	relPath = filepath.ToSlash(relPath)

	if displayPath == "" {
		displayPath = relPath
	}

	// Tracked by git takes priority even if also listed in .gitignore
	if exec.Command("git", "-C", projectDir, "ls-files", "--error-unmatch", "--", relPath).Run() == nil {
		return fmt.Sprintf("Project env file %s is tracked by git. Untrack it with 'git rm --cached %s' and add %s to .gitignore.", displayPath, relPath, relPath)
	}

	// Check whether git ignores it
	ignoreCmd := exec.Command("git", "-C", projectDir, "check-ignore", "-q", "--", relPath)
	if err := ignoreCmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
			return fmt.Sprintf("Project env file %s is not ignored by git. Add %s to .gitignore to avoid committing secrets.", displayPath, relPath)
		}
	}

	return ""
}

// EnsureGitignore ensures .glovebox/env is ignored in projectDir when projectDir is
// inside a git repository. It appends ".glovebox/env" to <projectDir>/.gitignore if
// the path is not already ignored. Returns (true, nil) when an entry was added.
func EnsureGitignore(projectDir string) (bool, error) {
	if projectDir == "" {
		return false, nil
	}
	if exec.Command("git", "-C", projectDir, "rev-parse", "--is-inside-work-tree").Run() != nil {
		return false, nil
	}

	const entry = ".glovebox/env"
	if exec.Command("git", "-C", projectDir, "check-ignore", "-q", "--", entry).Run() == nil {
		return false, nil
	}

	gitignorePath := filepath.Join(projectDir, ".gitignore")
	existing, err := os.ReadFile(gitignorePath)
	if err != nil && !os.IsNotExist(err) {
		return false, fmt.Errorf("reading %s: %w", gitignorePath, err)
	}

	mode := os.FileMode(0644)
	if info, statErr := os.Stat(gitignorePath); statErr == nil {
		mode = info.Mode().Perm()
	}

	for _, line := range strings.Split(string(existing), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == entry || trimmed == ".glovebox/" || trimmed == ".glovebox" {
			return false, nil
		}
	}

	var b strings.Builder
	b.Write(existing)
	if len(existing) > 0 && existing[len(existing)-1] != '\n' {
		b.WriteByte('\n')
	}
	b.WriteString(entry)
	b.WriteByte('\n')

	if err := os.WriteFile(gitignorePath, []byte(b.String()), mode); err != nil {
		return false, fmt.Errorf("writing %s: %w", gitignorePath, err)
	}
	return true, nil
}
