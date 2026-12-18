// Package shellpath resolves the PATH a user's own shell would give a process,
// so a daemon started with a minimal environment (launchd, cron) can find the
// same tools the user's terminal does.
//
// Only PATH is ever read from the shell. Nothing else the shell prints, on
// stdout or stderr, is returned or logged: startup files can print secrets
// (a `set -x` echoing an exported token, say), and errors reach the log.
package shellpath

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// Mode selects how the user's shell is started.
type Mode string

const (
	// ModeInteractive runs the shell as login and interactive, so it reads
	// the rc files (such as .zshrc) where most users extend PATH.
	ModeInteractive Mode = "interactive"
	// ModeLogin runs the shell as a login shell only. It skips rc files read
	// only by interactive shells, a trade-off for shells whose rc files are
	// slow or misbehave without a terminal.
	ModeLogin Mode = "login"
	// ModeOff disables resolution.
	ModeOff Mode = "off"
)

// DefaultTimeout bounds how long the shell may run.
const DefaultTimeout = 10 * time.Second

const (
	beginMarker = "__AGENC_PATH_BEGIN__"
	endMarker   = "__AGENC_PATH_END__"

	// waitDelay bounds how long Wait lingers for a child still holding the
	// output pipe after the process group has been killed.
	waitDelay = 2 * time.Second
)

// script prints PATH between markers using absolute paths, so it does not
// depend on the PATH being resolved.
const script = "/bin/echo " + beginMarker + "; /usr/bin/printenv PATH; /bin/echo " + endMarker

// ParseMode converts a configuration string to a Mode. The empty string is an
// error; callers decide the default.
func ParseMode(s string) (Mode, error) {
	switch m := Mode(s); m {
	case ModeInteractive, ModeLogin, ModeOff:
		return m, nil
	}
	return "", fmt.Errorf("invalid shell PATH mode %q: must be one of interactive, login, off", s)
}

// Options configures Resolve.
type Options struct {
	// Shell is the absolute path of the shell to run.
	Shell string
	// Mode selects interactive or login startup.
	Mode Mode
	// Timeout bounds the run; zero means DefaultTimeout.
	Timeout time.Duration
	// Env is the environment the shell runs with; nil means os.Environ().
	Env []string
	// Dir is the working directory the shell runs in; empty means the
	// caller's.
	Dir string
}

// Resolve runs the shell and returns its sanitised PATH.
func Resolve(ctx context.Context, opts Options) (string, error) {
	var args []string
	switch opts.Mode {
	case ModeInteractive:
		args = []string{"-l", "-i", "-c", script}
	case ModeLogin:
		args = []string{"-l", "-c", script}
	case ModeOff:
		return "", errors.New("shell PATH resolution is off")
	default:
		return "", fmt.Errorf("invalid shell PATH mode %q", opts.Mode)
	}
	if !filepath.IsAbs(opts.Shell) {
		return "", fmt.Errorf("shell %q is not an absolute path", opts.Shell)
	}
	fi, err := os.Stat(opts.Shell)
	if err != nil {
		return "", fmt.Errorf("shell: %w", err)
	}
	if fi.IsDir() || fi.Mode()&0o111 == 0 {
		return "", fmt.Errorf("shell %q is not executable", opts.Shell)
	}

	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var stdout bytes.Buffer
	cmd := exec.CommandContext(ctx, opts.Shell, args...)
	cmd.Env = opts.Env
	if cmd.Env == nil {
		cmd.Env = os.Environ()
	}
	cmd.Dir = opts.Dir
	cmd.Stdin = nil // /dev/null
	cmd.Stdout = &stdout
	// Discarded: it may carry secrets, and errors reach the server log.
	cmd.Stderr = io.Discard
	// Setsid makes a new session and process group (so killing -pid reaches
	// every child) and detaches the shell from any controlling terminal, so a
	// server run in the foreground cannot have the shell stop on SIGTTIN.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Cancel = func() error {
		// Kill the whole group: rc files may leave background children.
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	cmd.WaitDelay = waitDelay

	runErr := cmd.Run()
	// Rc files may leave background children; never let them outlive the call.
	if cmd.Process != nil {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	// A background child holding the pipe makes Wait give up after WaitDelay
	// even though the shell exited cleanly and printed everything; the output
	// captured so far is complete, so parse it.
	if runErr != nil && !errors.Is(runErr, exec.ErrWaitDelay) {
		if ctx.Err() != nil {
			return "", fmt.Errorf("shell timed out after %s", timeout)
		}
		return "", fmt.Errorf("shell failed: %w", runErr)
	}

	raw, err := Parse(stdout.Bytes())
	if err != nil {
		return "", err
	}
	path := Sanitize(raw)
	if path == "" {
		return "", errors.New("shell PATH is empty after sanitising")
	}
	return path, nil
}

// endsWithMarker reports whether the line, after a trailing \r is trimmed, is
// the marker or ends with it. The suffix form covers rc files (iTerm2 shell
// integration) that print escape sequences with no newline just before the
// script runs. A marker with text after it, or in the middle, never matches.
func endsWithMarker(line, marker string) bool {
	return strings.HasSuffix(strings.TrimRight(line, "\r"), marker)
}

// Parse extracts the text between the first BEGIN marker line and the next END
// marker line, without the trailing newline. A marker line may carry rc-file
// output before the marker; only the lines between the two are the PATH.
func Parse(stdout []byte) (string, error) {
	lines := strings.Split(string(stdout), "\n")
	begin := -1
	for i, l := range lines {
		if endsWithMarker(l, beginMarker) {
			begin = i
			break
		}
	}
	if begin < 0 {
		return "", errors.New("shell output has no PATH begin marker")
	}
	for i := begin + 1; i < len(lines); i++ {
		if endsWithMarker(lines[i], endMarker) {
			return strings.TrimRight(strings.Join(lines[begin+1:i], "\n"), "\r\n"), nil
		}
	}
	return "", errors.New("shell output has no PATH end marker")
}

// Sanitize drops empty and non-absolute entries from a PATH.
func Sanitize(path string) string {
	var keep []string
	for _, e := range strings.Split(path, ":") {
		if filepath.IsAbs(e) {
			keep = append(keep, e)
		}
	}
	return strings.Join(keep, ":")
}

// Merge returns the shell's entries in order followed by the inherited entries
// not already present, with no duplicates. Empty and non-absolute entries are
// dropped from both inputs, so the result never resolves commands relative to
// the current directory.
func Merge(shellPATH, inheritedPATH string) string {
	seen := map[string]bool{}
	var out []string
	for _, p := range []string{Sanitize(shellPATH), Sanitize(inheritedPATH)} {
		for _, e := range strings.Split(p, ":") {
			if e == "" || seen[e] {
				continue
			}
			seen[e] = true
			out = append(out, e)
		}
	}
	return strings.Join(out, ":")
}
