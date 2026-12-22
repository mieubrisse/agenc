// Package boundedexec runs commands that always end by their timeout, together
// with every process they started.
package boundedexec

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os/exec"
	"syscall"
	"time"

	"github.com/mieubrisse/stacktrace"
)

const (
	// OutputWaitDelay is how long to wait for the end of a command's output
	// once the command itself has ended. Whatever it wrote is already in the
	// pipe by then; only a process it left running can keep the pipe open.
	OutputWaitDelay = 2 * time.Second

	// terminateGrace is how long a command has to clean up after SIGTERM before
	// SIGKILL. Git needs it: killed outright it leaves its index.lock behind,
	// and every later command that writes that index then fails.
	terminateGrace = 2 * time.Second

	terminatePollInterval = 20 * time.Millisecond
)

// Run runs one command in dirpath. It returns soon after timeout passes or ctx
// is done, even when a process the command started, such as a git hook, never
// ends: killing the command alone would leave that process holding the output
// pipe, and Wait waits for the pipe.
//
// A command that succeeds but leaves a process running counts as a success, and
// that process is left alone.
func Run(ctx context.Context, timeout time.Duration, dirpath string, stdout, stderr io.Writer, name string, args ...string) error {
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(runCtx, name, args...)
	cmd.Dir = dirpath
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	// Setsid puts the command and everything it starts in one new process
	// group, which Cancel can end as a whole, and detaches it from any terminal,
	// so a prompt fails instead of waiting for an answer.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Cancel = func() error { return endProcessGroup(cmd.Process.Pid) }
	cmd.WaitDelay = OutputWaitDelay

	err := cmd.Run()
	if err == nil || errors.Is(err, exec.ErrWaitDelay) {
		// ErrWaitDelay means the command did its work, and is about a process it
		// left running.
		return nil
	}
	if ctx.Err() == nil && runCtx.Err() != nil {
		return stacktrace.Propagate(err, "timed out after %v", timeout)
	}
	return err
}

// CombinedOutput is Run returning the command's stdout and stderr together.
func CombinedOutput(ctx context.Context, timeout time.Duration, dirpath string, name string, args ...string) (string, error) {
	var output bytes.Buffer
	err := Run(ctx, timeout, dirpath, &output, &output, name, args...)
	return output.String(), err
}

// endProcessGroup asks every process in the group to end, and kills whatever is
// still there after terminateGrace.
func endProcessGroup(processGroupID int) error {
	if err := syscall.Kill(-processGroupID, syscall.SIGTERM); err != nil {
		return err
	}
	for deadline := time.Now().Add(terminateGrace); time.Now().Before(deadline); time.Sleep(terminatePollInterval) {
		if errors.Is(syscall.Kill(-processGroupID, 0), syscall.ESRCH) {
			return nil
		}
	}
	if err := syscall.Kill(-processGroupID, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
		return err
	}
	return nil
}
