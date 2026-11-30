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
	DisplayPath      func(string) string         // Optional path formatter for warnings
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
// Blank lines and lines whose first non-whitespace character is '#' are ignored.
// Optional matching surrounding single or double quotes are stripped from values.
// No variable interpolation or command substitution is performed.
// Returned errors never include secret values.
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
		if key == "" {
			return nil, fmt.Errorf("line %d: empty variable name", lineNum)
		}
		if !ValidName(key) {
			return nil, fmt.Errorf("line %d: invalid variable name %q", lineNum, key)
		}

		rawVal := strings.Trim(line[eqIdx+1:], " \t")
		val := stripOptionalQuotes(rawVal)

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

// stripOptionalQuotes removes one layer of matching surrounding double or single quotes.
// Content inside quotes is kept completely literal (no interpolation or escape expansion).
func stripOptionalQuotes(s string) string {
	if len(s) >= 2 {
		if (s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'') {
			return s[1 : len(s)-1]
		}
	}
	return s
}

// ParseFile reads and parses an env file at path.
// If the file does not exist, it returns (nil, false, nil).
// Returned errors never include secret values.
func ParseFile(path string) ([]Entry, bool, error) {
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("opening env file %s: %w", path, err)
	}
	defer f.Close()

	entries, err := Parse(f)
	if err != nil {
		return nil, true, fmt.Errorf("%s: %w", path, err)
	}
	return entries, true, nil
}

// ParseFlag parses a CLI -e NAME=VALUE argument.
// Returned errors never include the value portion.
func ParseFlag(raw string) (Entry, error) {
	eqIdx := strings.IndexByte(raw, '=')
	if eqIdx < 0 {
		return Entry{}, fmt.Errorf("invalid -e argument %q: expected NAME=VALUE", raw)
	}
	key := strings.TrimSpace(raw[:eqIdx])
	if key == "" {
		return Entry{}, fmt.Errorf("invalid -e argument: empty variable name")
	}
	if !ValidName(key) {
		return Entry{}, fmt.Errorf("invalid -e variable name %q", key)
	}
	return Entry{
		Key:   key,
		Value: raw[eqIdx+1:],
	}, nil
}

// Resolve merges variables according to precedence (most specific wins):
//  1. CLIOverrides (-e NAME=VALUE)
//  2. Project env file (<project>/.glovebox/env)
//  3. Global env file (~/.glovebox/env)
//  4. PassthroughNames from host environment (non-empty values only)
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
		if val, ok := lookupEnv(name); ok && val != "" {
			res.Values[name] = val
			res.Sources[name] = SourceHost
		}
	}

	fileValues := make(map[string]string)
	fileSources := make(map[string]Source)

	// 3. Global env file (~/.glovebox/env)
	if globalPath != "" {
		entries, exists, err := ParseFile(globalPath)
		if err != nil {
			return nil, err
		}
		if exists {
			if opts.CheckWarnings {
				if w := CheckPermissions(globalPath, displayPath(globalPath)); w != "" {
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
		entries, exists, err := ParseFile(projectPath)
		if err != nil {
			return nil, err
		}
		if exists {
			if opts.CheckWarnings {
				if w := CheckPermissions(projectPath, displayPath(projectPath)); w != "" {
					res.Warnings = append(res.Warnings, w)
				}
				if w := CheckGitSafety(opts.ProjectDir, projectPath, displayPath(projectPath)); w != "" {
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
