package boundedexec

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// readPID reads a PID a finished script wrote, and stops that process at the
// end of the test if it is still there.
func readPID(t *testing.T, pidFilepath string) int {
	t.Helper()
	content, err := os.ReadFile(pidFilepath)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(content)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
	return pid
}

func isRunning(pid int) bool { return syscall.Kill(pid, 0) == nil }

func waitUntilGone(t *testing.T, pid int) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); isRunning(pid); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("process %d is still running", pid)
		}
	}
}

func TestRun_EndsEverythingAtTheTimeout(t *testing.T) {
	for name, script := range map[string]string{
		"a process that ends when asked":         "sleep 120 & echo $! > pid; wait",
		"a process that ignores the request":     "trap '' TERM; sleep 120 & echo $! > pid; wait",
		"a parent that ends before its children": "(trap '' TERM; exec sleep 120) & echo $! > pid; wait",
	} {
		t.Run(name, func(t *testing.T) {
			dirpath := t.TempDir()
			startedAt := time.Now()
			_, err := CombinedOutput(context.Background(), time.Second, dirpath, "sh", "-c", script)
			if err == nil || !strings.Contains(err.Error(), "timed out after 1s") {
				t.Errorf("expected a timeout error, got %v", err)
			}
			if took := time.Since(startedAt); took > 30*time.Second {
				t.Errorf("expected to return soon after the timeout, took %v", took)
			}
			waitUntilGone(t, readPID(t, filepath.Join(dirpath, "pid")))
		})
	}
}

func TestRun_CancellingTheContextEndsEverything(t *testing.T) {
	dirpath := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	_, err := CombinedOutput(ctx, time.Hour, dirpath, "sh", "-c", "sleep 120 & echo $! > pid; wait")
	if err == nil || strings.Contains(err.Error(), "timed out after") {
		t.Errorf("expected an error that does not blame the command's timeout, got %v", err)
	}
	waitUntilGone(t, readPID(t, filepath.Join(dirpath, "pid")))
}

func TestRun_LeavesAProcessASuccessfulCommandStarted(t *testing.T) {
	dirpath := t.TempDir()
	output, err := CombinedOutput(context.Background(), time.Minute, dirpath, "sh", "-c", "sleep 120 & echo $! > pid; echo done")
	if err != nil || strings.TrimSpace(output) != "done" {
		t.Errorf("expected success with the command's output, got %q, %v", output, err)
	}
	if pid := readPID(t, filepath.Join(dirpath, "pid")); !isRunning(pid) {
		t.Error("expected the process to be left alone")
	}
}

func TestRun_ReportsAFailure(t *testing.T) {
	output, err := CombinedOutput(context.Background(), time.Minute, t.TempDir(), "sh", "-c", "echo why >&2; exit 3")
	if err == nil || strings.TrimSpace(output) != "why" {
		t.Errorf("expected a failure with its output, got %q, %v", output, err)
	}
}
