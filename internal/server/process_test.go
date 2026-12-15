package server

import (
	"bufio"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"syscall"
	"testing"
)

func TestTryAcquireServerLock_FirstCallerSucceeds(t *testing.T) {
	lockFilepath := filepath.Join(t.TempDir(), "server.lock")

	lockFile, err := tryAcquireServerLock(lockFilepath)
	if err != nil {
		t.Fatalf("expected lock to succeed, got error: %v", err)
	}
	defer lockFile.Close()

	if lockFile == nil {
		t.Fatal("expected non-nil file handle")
	}
}

func TestTryAcquireServerLock_SecondCallerFails(t *testing.T) {
	lockFilepath := filepath.Join(t.TempDir(), "server.lock")

	lockFile1, err := tryAcquireServerLock(lockFilepath)
	if err != nil {
		t.Fatalf("first lock should succeed: %v", err)
	}
	defer lockFile1.Close()

	lockFile2, err := tryAcquireServerLock(lockFilepath)
	if err != ErrServerLocked {
		t.Fatalf("expected ErrServerLocked, got: %v", err)
	}
	if lockFile2 != nil {
		lockFile2.Close()
		t.Fatal("expected nil file handle when lock is held")
	}
}

func TestTryAcquireServerLock_ReleasedLockCanBeReacquired(t *testing.T) {
	lockFilepath := filepath.Join(t.TempDir(), "server.lock")

	lockFile1, err := tryAcquireServerLock(lockFilepath)
	if err != nil {
		t.Fatalf("first lock should succeed: %v", err)
	}
	lockFile1.Close()

	lockFile2, err := tryAcquireServerLock(lockFilepath)
	if err != nil {
		t.Fatalf("second lock should succeed after release: %v", err)
	}
	defer lockFile2.Close()
}

func TestTryAcquireServerLock_CreatesParentDir(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "nested", "dir")
	lockFilepath := filepath.Join(dir, "server.lock")

	lockFile, err := tryAcquireServerLock(lockFilepath)
	if err != nil {
		t.Fatalf("expected lock to succeed, got error: %v", err)
	}
	defer lockFile.Close()

	if _, err := os.Stat(dir); os.IsNotExist(err) {
		t.Fatal("expected parent directory to be created")
	}
}

func TestFindOrphanServerPIDs_EmptyPathReturnsNothing(t *testing.T) {
	// Defensive: with no lock file to scope by, the sweep must not run at all.
	// An unscoped sweep is the cross-directory kill bug (issue #73).
	pids := findOrphanServerPIDs("", map[int]bool{})
	if len(pids) != 0 {
		t.Fatalf("expected no PIDs when lockFilepath is empty, got %v", pids)
	}
}

func TestFindOrphanServerPIDs_NoMatchForMissingLockFile(t *testing.T) {
	// A lock file no process has open (here: one that does not exist) must
	// yield no PIDs.
	missing := filepath.Join(t.TempDir(), "server", "server.lock")
	pids := findOrphanServerPIDs(missing, map[int]bool{})
	if len(pids) != 0 {
		t.Fatalf("expected no PIDs for a lock file nobody holds, got %v", pids)
	}
}

// lockHolderEnvVar names the lock file a re-executed test binary should hold.
// Deliberately not an AGENC_* name, so sanitised environments keep it.
const lockHolderEnvVar = "SERVER_PROCESS_TEST_LOCK_HOLDER_FILE"

// TestHelperLockHolder is not a test. When re-executed by startLockHolder it
// flocks the file named by lockHolderEnvVar, prints "ready", and blocks until
// it is killed, standing in for a server holding its directory's lock.
func TestHelperLockHolder(t *testing.T) {
	lockFilepath := os.Getenv(lockHolderEnvVar)
	if lockFilepath == "" {
		return
	}
	f, err := tryAcquireServerLock(lockFilepath)
	if err != nil {
		_, _ = os.Stdout.WriteString("lock failed: " + err.Error() + "\n")
		os.Exit(1)
	}
	defer f.Close()
	_, _ = os.Stdout.WriteString("ready\n")
	select {}
}

// startLockHolder starts a process holding an flock on lockFilepath. With
// asServer, its command line ends in "server run", like a real server's.
func startLockHolder(t *testing.T, lockFilepath string, asServer bool) int {
	t.Helper()
	args := []string{"-test.run=^TestHelperLockHolder$"}
	if asServer {
		args = append(args, "--", "server", "run")
	}
	cmd := exec.Command(os.Args[0], args...) //nolint:gosec // G204: re-executing the test binary
	cmd.Env = append(os.Environ(), lockHolderEnvVar+"="+lockFilepath)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("stdout pipe: %v", err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start lock holder: %v", err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil || line != "ready\n" {
		t.Fatalf("lock holder did not become ready: line=%q err=%v", line, err)
	}
	return cmd.Process.Pid
}

func requireLsof(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("lsof"); err != nil {
		t.Skip("lsof not available")
	}
}

func TestFindOrphanServerPIDs_OnlyHoldersOfThisLock(t *testing.T) {
	requireLsof(t)
	lockA := filepath.Join(t.TempDir(), "server", "server.lock")
	lockB := filepath.Join(t.TempDir(), "server", "server.lock")

	serverA := startLockHolder(t, lockA, true)
	serverB := startLockHolder(t, lockB, true)

	pids := findOrphanServerPIDs(lockA, nil)
	if !slices.Equal(pids, []int{serverA}) {
		t.Fatalf("expected only directory A's server %d, got %v (directory B's server is %d)", serverA, pids, serverB)
	}

	if got := findOrphanServerPIDs(lockA, map[int]bool{serverA: true}); len(got) != 0 {
		t.Fatalf("expected excluded PID to be skipped, got %v", got)
	}
}

func TestFindOrphanServerPIDs_IgnoresLockHolderThatIsNotAServer(t *testing.T) {
	requireLsof(t)
	lockA := filepath.Join(t.TempDir(), "server", "server.lock")
	holder := startLockHolder(t, lockA, false)

	if pids := findOrphanServerPIDs(lockA, nil); len(pids) != 0 {
		t.Fatalf("expected no PIDs for holder %d whose command line lacks ' server run', got %v", holder, pids)
	}
}

func TestStopServer_SweepsOnlyThisDirectoryEvenWithDeadPIDFile(t *testing.T) {
	requireLsof(t)
	dirA := t.TempDir()
	lockA := filepath.Join(dirA, "server", "server.lock")
	lockB := filepath.Join(t.TempDir(), "server", "server.lock")

	serverA := startLockHolder(t, lockA, true)
	serverB := startLockHolder(t, lockB, true)

	// The PID file names a process that has already exited, so only the sweep
	// can find directory A's server.
	dead := exec.Command("true")
	if err := dead.Run(); err != nil {
		t.Fatalf("run true: %v", err)
	}
	deadPID := dead.Process.Pid
	pidFilepath := filepath.Join(dirA, "server", "server.pid")
	if err := os.WriteFile(pidFilepath, []byte(strconv.Itoa(deadPID)), 0644); err != nil {
		t.Fatalf("write pid file: %v", err)
	}

	if err := StopServer(pidFilepath, lockA); err != nil {
		t.Fatalf("StopServer: %v", err)
	}

	if processAlive(serverA) {
		t.Fatalf("directory A's server %d survived StopServer", serverA)
	}
	if !processAlive(serverB) {
		t.Fatalf("directory B's server %d was killed by a stop aimed at directory A", serverB)
	}
}

// processAlive reports whether pid is running and not a zombie. The helpers are
// our children, so a killed one lingers as a zombie until t.Cleanup reaps it.
func processAlive(pid int) bool {
	var ws syscall.WaitStatus
	reaped, err := syscall.Wait4(pid, &ws, syscall.WNOHANG, nil)
	if err == nil && reaped == pid {
		return false
	}
	out, err := exec.Command("ps", "-o", "stat=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return false
	}
	return len(out) > 0 && out[0] != 'Z'
}
