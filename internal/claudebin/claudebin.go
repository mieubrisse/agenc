// Package claudebin finds the claude binary that AgenC runs. Every place that
// starts claude (mission spawn, the session summarizer, token setup) resolves
// it here, so they all agree on which binary runs and all fail with the same
// explanation when none is found.
//
// Resolution order:
//  1. the AGENC_CLAUDE_BIN environment variable;
//  2. the claudeBinary key in config.yml, passed in by the caller;
//  3. claude on PATH;
//  4. well-known install locations (see fallbackLocations).
//
// An override (1 or 2) that is relative, missing or not executable is an
// error and never falls through, because whoever set it wants to know it is
// wrong. An empty override counts as unset. A leading "~/" is expanded.
//
// Nothing is cached: each call looks again, so a reinstall or auto-update is
// picked up without restarting anything.
//
// The package depends on no other internal/ package, so config can call it.
package claudebin

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// EnvVar names the environment variable that overrides every other source.
const EnvVar = "AGENC_CLAUDE_BIN"

// Values of Result.Source.
const (
	SourceEnv      = "env"
	SourceConfig   = "config"
	SourcePATH     = "PATH"
	SourceFallback = "fallback"
	// SourcePinned is a path the AgenC server resolved and pinned for a
	// mission's wrapper (see Lookup).
	SourcePinned = "pinned"
)

// Lookup is what a mission's wrapper resolves claude from. Pinned is the
// absolute path the AgenC server resolved before starting the wrapper, handed
// over in EnvVar and taken out of the environment by the wrapper so it never
// reaches Claude or anything Claude runs. Configured is config's claudeBinary.
type Lookup struct {
	Pinned     string
	Configured string
}

// Resolve runs the pinned path when there is one, checked like any explicit
// setting and never falling through, and otherwise Resolve(l.Configured).
func (l Lookup) Resolve() (Result, error) {
	if l.Pinned != "" {
		return checkOverride(l.Pinned, SourcePinned, "the claude path the AgenC server resolved for this mission")
	}
	return Resolve(l.Configured)
}

// Result is where claude was found and which source found it.
type Result struct {
	Path   string
	Source string
}

// fallbackLocations lists where claude's installers put it, in the order they
// are tried after PATH. It is a variable so tests can point it at a temporary
// directory; the real machine's /opt/homebrew and /usr/local would otherwise
// leak into them. An empty home means the home directory is unknown: only the
// absolute locations are returned, and homeRelativeFallbacks names the rest.
var fallbackLocations = func(home string) []string {
	var locs []string
	if home != "" {
		locs = append(locs, filepath.Join(home, ".local", "bin", "claude"))
	}
	locs = append(locs, "/opt/homebrew/bin/claude", "/usr/local/bin/claude")
	if home != "" {
		locs = append(locs, filepath.Join(home, ".claude", "local", "claude"))
	}
	return locs
}

// homeRelativeFallbacks are the fallback locations that need the home
// directory, as the error names them when it is unknown.
var homeRelativeFallbacks = []string{"~/.local/bin/claude", "~/.claude/local/claude"}

// Resolve finds the claude binary. configured is the claudeBinary value from
// config.yml; pass "" when it is unset.
func Resolve(configured string) (Result, error) {
	if v := os.Getenv(EnvVar); v != "" {
		return checkOverride(v, SourceEnv, "the "+EnvVar+" environment variable")
	}
	if configured != "" {
		return checkOverride(configured, SourceConfig, "claudeBinary in config.yml")
	}

	if p, err := exec.LookPath("claude"); err == nil {
		return Result{Path: p, Source: SourcePATH}, nil
	}

	home, homeErr := os.UserHomeDir()
	if homeErr != nil {
		home = ""
	}
	tried := fallbackLocations(home)
	for _, p := range tried {
		if isExecutableFile(p) {
			return Result{Path: p, Source: SourceFallback}, nil
		}
	}
	return Result{}, notFoundError(tried, homeErr)
}

// checkOverride validates an explicitly set path. origin names where the
// value came from, for the error message.
func checkOverride(value, source, origin string) (Result, error) {
	path, err := expandHome(value)
	if err != nil {
		return Result{}, fmt.Errorf("%s is %q, but %v", origin, value, err)
	}
	if !filepath.IsAbs(path) {
		return Result{}, fmt.Errorf("%s is %q, which is not an absolute path; set it to claude's absolute path (a leading ~/ is allowed)", origin, value)
	}
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return Result{}, fmt.Errorf("%s is %q, which does not exist; fix or unset it", origin, value)
		}
		return Result{}, fmt.Errorf("%s is %q, which cannot be read: %v", origin, value, err)
	}
	if info.IsDir() || info.Mode().Perm()&0o111 == 0 {
		return Result{}, fmt.Errorf("%s is %q, which is not executable; fix or unset it", origin, value)
	}
	return Result{Path: path, Source: source}, nil
}

// expandHome replaces a leading "~/" with the user's home directory.
func expandHome(p string) (string, error) {
	if !strings.HasPrefix(p, "~/") {
		return p, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("the home directory to expand ~/ is unknown: %v", err)
	}
	return filepath.Join(home, p[2:]), nil
}

// isExecutableFile reports whether p, after following symlinks, is a regular
// file with an execute bit set.
func isExecutableFile(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0
}

// notFoundError says what was searched and how to fix it.
func notFoundError(tried []string, homeErr error) error {
	searched := os.Getenv("PATH")
	if searched == "" {
		searched = "(empty)"
	}
	var b strings.Builder
	b.WriteString("claude binary not found\n")
	fmt.Fprintf(&b, "  PATH searched: %s\n", searched)
	fmt.Fprintf(&b, "  Also tried: %s\n", strings.Join(tried, ", "))
	if homeErr != nil {
		fmt.Fprintf(&b, "  Not tried, because the home directory is unknown (%v): %s\n", homeErr, strings.Join(homeRelativeFallbacks, ", "))
	}
	b.WriteString("To fix it, either:\n")
	b.WriteString("  - set claudeBinary to claude's absolute path: agenc config set claudeBinary <path> (find it with 'command -v claude' in your terminal); or\n")
	b.WriteString("  - put claude's directory on your shell's PATH, then run 'agenc server restart' from that shell. Unless shellPathMode is off, the server adopts the PATH your shell's startup files set up, so that PATH is the one that counts")
	return errors.New(b.String())
}
