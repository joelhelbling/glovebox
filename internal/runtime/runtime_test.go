package runtime

import (
	"bytes"
	"io"
	"os"
	"strings"
	"testing"
)

// envFileValidCase is a map every runtime accepts, used both by the validation table and by the
// "validation does not touch the input" check.
func envFileValidCase() map[string]string {
	return map[string]string{
		"K_DOLLAR": "$HOME ${USER} $(id)",
		"K_EMPTY":  "",
		"K_EQ":     "a=b==c",
		"K_HASH":   "val # with hash",
		"K_SPACES": "hello world  ",
		// A 65535-byte line is the longest one --env-file accepts.
		"K_MAX": strings.Repeat("a", maxEnvFileLineBytes-len("K_MAX")-2),
	}
}

// validateEnvFileRuntimes lists each runtime alongside the envFileOptions its own
// formatEnvFile call uses, so a test can assert the capability says exactly what the runtime
// would have said at `run` time.
var validateEnvFileRuntimes = []struct {
	name string
	rt   Runtime
	opts envFileOptions
}{
	{"docker", NewDocker(Stdio{}), envFileOptions{}},
	{"apple", NewApple(Stdio{}), envFileOptions{rejectUnicodeNewlines: true}},
}

// secretMarkers are the value fragments no error may echo, whichever rule rejected the value.
var secretMarkers = []string{"SEKRIT", "SECRET-"}

// TestValidateEnvValues_matchesFormatEnvFile is the contract of the EnvValidator capability: for
// every invalid class, each runtime's ValidateEnvValues reports exactly the name-only message its
// own formatEnvFile would have reported, and for every valid class it reports nil.
func TestValidateEnvValues_matchesFormatEnvFile(t *testing.T) {
	// No CLI on PATH: validation must decide everything without touching a container.
	withoutCLI(t)

	oversized := "SEKRIT-PREFIX-" + strings.Repeat("A", maxEnvFileLineBytes)

	cases := []struct {
		name  string
		env   map[string]string
		wants []string // fragments the message must contain, in addition to the variable name
	}{
		{
			name:  "newline in value",
			env:   map[string]string{"PEM_KEY": "SEKRIT-BEFORE\nSEKRIT-AFTER"},
			wants: []string{"PEM_KEY", "newline"},
		},
		{
			name:  "carriage return in value",
			env:   map[string]string{"CR_KEY": "SEKRIT-BEFORE\rSEKRIT-AFTER"},
			wants: []string{"CR_KEY", "newline"},
		},
		{
			name:  "NUL byte in value",
			env:   map[string]string{"NUL_KEY": "SEKRIT-BEFORE\x00SEKRIT-AFTER"},
			wants: []string{"NUL_KEY", "NUL"},
		},
		{
			name:  "invalid UTF-8 in value",
			env:   map[string]string{"BAD_UTF8": "SEKRIT\xff\xfeTAIL"},
			wants: []string{"BAD_UTF8", "UTF-8"},
		},
		{
			name:  "line at or over the 64 KiB limit",
			env:   map[string]string{"BIG_VAR": oversized},
			wants: []string{"BIG_VAR", "64 KiB"},
		},
		{
			name:  "name containing a newline",
			env:   map[string]string{"BAD\nNAME": "SEKRIT-VALUE"},
			wants: []string{"invalid environment variable name"},
		},
		{
			name:  "name containing a NUL byte",
			env:   map[string]string{"BAD\x00NAME": "SEKRIT-VALUE"},
			wants: []string{"invalid environment variable name"},
		},
		{
			name:  "empty name",
			env:   map[string]string{"": "SEKRIT-VALUE"},
			wants: []string{"invalid environment variable name"},
		},
	}

	// Unicode newlines are the one class Docker accepts and Apple rejects, so they are asserted
	// per runtime rather than in the shared table above.
	unicodeCases := []struct {
		name string
		ch   string
	}{
		{"VT", "\v"},
		{"FF", "\f"},
		{"NEL", "\u0085"},
		{"LS", "\u2028"},
		{"PS", "\u2029"},
	}

	for _, rt := range validateEnvFileRuntimes {
		t.Run(rt.name, func(t *testing.T) {
			validator, ok := AsEnvValidator(rt.rt)
			if !ok {
				t.Fatalf("%s should implement EnvValidator", rt.name)
			}

			for _, tc := range cases {
				t.Run(tc.name, func(t *testing.T) {
					got := validator.ValidateEnvValues(tc.env)
					_, wantErr := formatEnvFile(tc.env, rt.opts)
					if got == nil || wantErr == nil {
						t.Fatalf("expected rejection: ValidateEnvValues = %v, formatEnvFile = %v", got, wantErr)
					}
					if got.Error() != wantErr.Error() {
						t.Errorf("ValidateEnvValues = %q, want the formatEnvFile message %q", got.Error(), wantErr.Error())
					}
					for _, want := range tc.wants {
						if !strings.Contains(got.Error(), want) {
							t.Errorf("error %q missing %q", got.Error(), want)
						}
					}
					for _, marker := range secretMarkers {
						if strings.Contains(got.Error(), marker) {
							t.Errorf("error leaked a value: %v", got)
						}
					}
				})
			}

			t.Run("reports the first entry in sorted order", func(t *testing.T) {
				env := map[string]string{
					"B_BAD": "SEKRIT-BEFORE\x00SEKRIT-AFTER",
					"A_BAD": "SEKRIT-BEFORE\nSEKRIT-AFTER",
					"OK":    "fine",
				}
				got := validator.ValidateEnvValues(env)
				_, wantErr := formatEnvFile(env, rt.opts)
				if got == nil || wantErr == nil {
					t.Fatalf("expected rejection: ValidateEnvValues = %v, formatEnvFile = %v", got, wantErr)
				}
				if got.Error() != wantErr.Error() {
					t.Errorf("ValidateEnvValues = %q, want the formatEnvFile message %q", got.Error(), wantErr.Error())
				}
				if !strings.Contains(got.Error(), "A_BAD") {
					t.Errorf("expected the first sorted name A_BAD, got: %v", got)
				}
			})

			t.Run("valid map and empty map are accepted", func(t *testing.T) {
				if err := validator.ValidateEnvValues(envFileValidCase()); err != nil {
					t.Errorf("valid map rejected: %v", err)
				}
				if err := validator.ValidateEnvValues(map[string]string{}); err != nil {
					t.Errorf("empty map rejected: %v", err)
				}
				if err := validator.ValidateEnvValues(nil); err != nil {
					t.Errorf("nil map rejected: %v", err)
				}
			})

			t.Run("Unicode newlines follow this runtime's --env-file parser", func(t *testing.T) {
				for _, uc := range unicodeCases {
					env := map[string]string{"UNI_KEY": "SEKRIT-BEFORE" + uc.ch + "SEKRIT-AFTER"}
					got := validator.ValidateEnvValues(env)
					_, wantErr := formatEnvFile(env, rt.opts)
					switch {
					case got == nil && wantErr == nil:
						if rt.name != "docker" {
							t.Errorf("%s: only Docker accepts %q, got nil from both", uc.name, uc.ch)
						}
					case got == nil || wantErr == nil:
						t.Errorf("%s: ValidateEnvValues = %v, formatEnvFile = %v, want the two to agree", uc.name, got, wantErr)
					default:
						if rt.name != "apple" {
							t.Errorf("%s: %s should accept %q, got: %v", uc.name, rt.name, uc.ch, got)
						}
						if got.Error() != wantErr.Error() {
							t.Errorf("%s: ValidateEnvValues = %q, want the formatEnvFile message %q", uc.name, got.Error(), wantErr.Error())
						}
						if !strings.Contains(got.Error(), "UNI_KEY") {
							t.Errorf("%s: expected variable name in error, got: %v", uc.name, got)
						}
						for _, marker := range secretMarkers {
							if strings.Contains(got.Error(), marker) {
								t.Errorf("%s: error leaked a value: %v", uc.name, got)
							}
						}
					}
				}
			})
		})
	}
}

// TestValidateEnvValues_doesNotMutateInput guards the pre-flight call: a caller validates the same
// map it is about to hand to the runtime, so validation may not reorder, trim or rewrite it.
func TestValidateEnvValues_doesNotMutateInput(t *testing.T) {
	withoutCLI(t)

	for _, rt := range validateEnvFileRuntimes {
		t.Run(rt.name, func(t *testing.T) {
			validator, ok := AsEnvValidator(rt.rt)
			if !ok {
				t.Fatalf("%s should implement EnvValidator", rt.name)
			}

			env := envFileValidCase()
			snapshot := make(map[string]string, len(env))
			for k, v := range env {
				snapshot[k] = v
			}

			if err := validator.ValidateEnvValues(env); err != nil {
				t.Fatalf("ValidateEnvValues: %v", err)
			}
			if len(env) != len(snapshot) {
				t.Fatalf("map size changed from %d to %d", len(snapshot), len(env))
			}
			for k, v := range snapshot {
				got, ok := env[k]
				if !ok {
					t.Fatalf("key %q disappeared from the map", k)
				}
				if got != v {
					t.Errorf("value for %q changed from %q to %q", k, v, got)
				}
			}

			// An invalid map is left alone too, so the caller can report on the values it still has.
			invalid := map[string]string{"NEWLINE": "SEKRIT-BEFORE\nSEKRIT-AFTER", "OK": "fine"}
			invalidSnapshot := map[string]string{"NEWLINE": "SEKRIT-BEFORE\nSEKRIT-AFTER", "OK": "fine"}
			if err := validator.ValidateEnvValues(invalid); err == nil {
				t.Fatal("expected the invalid map to be rejected")
			}
			for k, v := range invalidSnapshot {
				if got := invalid[k]; got != v {
					t.Errorf("value for %q changed from %q to %q", k, v, got)
				}
			}
		})
	}
}

// runtimeWithoutEnvValidation is a Runtime that deliberately does not implement EnvValidator - the
// way a runtime predating the capability, or a minimal test double, does not. It embeds Runtime
// only to satisfy the interface; none of the promoted methods are called.
type runtimeWithoutEnvValidation struct{ Runtime }

func TestAsEnvValidator(t *testing.T) {
	t.Run("Docker and Apple report the capability", func(t *testing.T) {
		for _, rt := range validateEnvFileRuntimes {
			validator, ok := AsEnvValidator(rt.rt)
			if !ok {
				t.Errorf("%s should report EnvValidator", rt.name)
				continue
			}
			if err := validator.ValidateEnvValues(map[string]string{"K": "v"}); err != nil {
				t.Errorf("%s: ValidateEnvValues: %v", rt.name, err)
			}
		}
	})

	t.Run("a runtime without the capability reports false", func(t *testing.T) {
		if _, ok := AsEnvValidator(runtimeWithoutEnvValidation{}); ok {
			t.Error("runtimeWithoutEnvValidation should not report EnvValidator")
		}
	})
}

// fixedBuild stands in for a caller-supplied Stdio.Build that resolves to the same writer every time.
func fixedBuild(w io.Writer) func() io.Writer {
	return func() io.Writer { return w }
}

// TestBuildOutputHandsOverTheStreamItself covers the contract exec depends on: whatever Build resolves to
// is handed to the container CLI unchanged. os/exec gives a child a pipe for any stdout that is not an
// *os.File, so wrapping the stream here - even a transparent one - would take the builder off the terminal
// and reorder its output against stderr.
func TestBuildOutputHandsOverTheStreamItself(t *testing.T) {
	t.Run("Build's own stream is returned unchanged", func(t *testing.T) {
		calls := 0
		s := Stdio{Stdout: os.Stdout, Stderr: os.Stderr, Build: func() io.Writer {
			calls++
			return os.Stderr
		}}
		if got := s.buildOutput(); got != io.Writer(os.Stderr) {
			t.Errorf("buildOutput() = %T, want os.Stderr itself rather than a wrapper around it", got)
		}
		if calls != 1 {
			t.Errorf("Build was called %d times, want exactly one resolution per build", calls)
		}
	})

	t.Run("each build resolves the stream again", func(t *testing.T) {
		commandMode := false
		s := Stdio{Stdout: os.Stdout, Stderr: os.Stderr, Build: func() io.Writer {
			if commandMode {
				return os.Stderr
			}
			return os.Stdout
		}}
		if got := s.buildOutput(); got != io.Writer(os.Stdout) {
			t.Fatalf("buildOutput() outside command mode = %T, want os.Stdout", got)
		}
		commandMode = true
		if got := s.buildOutput(); got != io.Writer(os.Stderr) {
			t.Errorf("buildOutput() in command mode = %T, want os.Stderr: a Stdio built earlier must not freeze the choice", got)
		}
	})

	t.Run("no Build, or one that resolves to nil, falls back to Stdout", func(t *testing.T) {
		var out bytes.Buffer
		if got := (Stdio{Stdout: &out}).buildOutput(); got != io.Writer(&out) {
			t.Errorf("without Build, buildOutput() = %T, want Stdout itself", got)
		}
		if got := (Stdio{Stdout: &out, Build: func() io.Writer { return nil }}).buildOutput(); got != io.Writer(&out) {
			t.Errorf("with a Build that resolves to nil, buildOutput() = %T, want Stdout itself", got)
		}
	})
}
