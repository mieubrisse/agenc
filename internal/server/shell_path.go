package server

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/odyssey/agenc/internal/config"
	"github.com/odyssey/agenc/internal/shellpath"
)

// shellPATHWaitBound caps how long a waiter blocks on shell PATH resolution:
// the shell's own timeout plus time to kill its process group. Resolution
// always closes the channel well within it; the bound only guards against a
// bug leaving a waiter blocked for good.
const shellPATHWaitBound = shellpath.DefaultTimeout + 5*time.Second

// shellStartPATH is the PATH the user's shell is started with: the default
// login(1) gives a fresh terminal. Login shells keep inherited PATH entries
// (macOS path_helper appends them), so starting the shell with the server's
// own PATH would carry whatever the server inherited into the plists, and
// from there into every cron-forked server for ever.
const shellStartPATH = "/usr/bin:/bin:/usr/sbin:/sbin"

// shellEnv returns environ with PATH replaced by shellStartPATH.
func shellEnv(environ []string) []string {
	env := make([]string, 0, len(environ)+1)
	for _, kv := range environ {
		if !strings.HasPrefix(kv, "PATH=") {
			env = append(env, kv)
		}
	}
	return append(env, "PATH="+shellStartPATH)
}

// startShellPATHResolution adopts the PATH of the user's shell, so the server
// finds claude (and every tool a mission needs) however it was started — from
// a terminal, on demand by the CLI, or by a cron job with a fixed PATH.
//
// It returns at once. The shell runs in a goroutine and s.shellPATHReady is
// closed when it finishes, whether or not it succeeded; waitForShellPATH is
// how the users of PATH (mission wrapper commands, the auto-summariser, cron
// syncs) wait for it. The shell starts from shellStartPATH in $HOME, as a fresh
// terminal would, so neither the server's inherited PATH nor its working
// directory (direnv, mise) shapes the result. On success the server's PATH
// becomes the shell's entries followed by any inherited extras, and the cron
// syncer is given the shell's own PATH for plists. On any failure the
// inherited PATH is kept.
//
// A shellPathMode that cannot be read or is invalid is logged and treated as
// off: the user's shell startup files are not run when we cannot tell what the
// user asked for.
func (s *Server) startShellPATHResolution(ctx context.Context) {
	ready := make(chan struct{})
	s.shellPATHReady = ready

	raw, err := config.ReadShellPathMode(s.agencDirpath)
	if err != nil {
		// The reason goes last: a propagated error spans several lines.
		s.logger.Printf("Shell PATH: could not read shellPathMode, treating it as off; keeping inherited PATH: %v", err)
		close(ready)
		return
	}
	mode, err := config.EffectiveShellPathMode(raw, config.IsTestEnv())
	if err != nil {
		// Built here rather than from err, whose stack trace spans lines.
		s.logger.Printf("Shell PATH: invalid shellPathMode %q (must be interactive, login or off), treating it as off; keeping inherited PATH", raw)
		close(ready)
		return
	}
	if mode == shellpath.ModeOff {
		s.logger.Printf("Shell PATH: mode=off; keeping inherited PATH")
		close(ready)
		return
	}

	go func() {
		defer close(ready)

		shell, err := shellpath.UserShell(os.Getenv)
		if err != nil {
			s.logger.Printf("Shell PATH: cannot determine the user's shell: %v; keeping inherited PATH", err)
			return
		}
		home, _ := os.UserHomeDir() // empty on failure: run in the server's directory
		resolved, err := shellpath.Resolve(ctx, shellpath.Options{
			Shell: shell,
			Mode:  mode,
			Env:   shellEnv(os.Environ()),
			Dir:   home,
		})
		if err != nil {
			s.logger.Printf("Shell PATH: %v; keeping inherited PATH", err)
			return
		}
		merged := shellpath.Merge(resolved, os.Getenv("PATH"))
		if err := os.Setenv("PATH", merged); err != nil {
			s.logger.Printf("Shell PATH: cannot set PATH: %v; keeping inherited PATH", err)
			return
		}
		s.cronSyncer.SetPlistPATH(resolved)

		claudePath := "not found"
		if p, err := exec.LookPath("claude"); err == nil {
			claudePath = p
		}
		s.logger.Printf("Shell PATH: mode=%s shell=%s PATH=%s; claude=%s; set shellPathMode: off to keep the inherited PATH",
			mode, shell, merged, claudePath)
	}()
}

// waitForShellPATH blocks until shell PATH resolution has finished, bounded by
// shellPATHWaitBound. It returns at once when resolution was never started
// (a Server built without Run, as in most unit tests).
func (s *Server) waitForShellPATH() {
	if s.shellPATHReady == nil {
		return
	}
	select {
	case <-s.shellPATHReady:
	case <-time.After(shellPATHWaitBound):
		s.logger.Printf("Shell PATH: still resolving after %v; continuing with the current PATH", shellPATHWaitBound)
	}
}
