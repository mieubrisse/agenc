package server

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/odyssey/agenc/internal/boundedexec"
)

// installHook writes an executable git hook into the copy.
func installHook(t *testing.T, copyDirpath, name, script string) (hookFilepath string) {
	t.Helper()
	hookFilepath = filepath.Join(copyDirpath, ".git", "hooks", name)
	writeFileForTest(t, hookFilepath, "#!/bin/sh\n"+script+"\n")
	if err := os.Chmod(hookFilepath, 0o755); err != nil {
		t.Fatal(err)
	}
	return hookFilepath
}

// readHookPID waits for a hook to write its background process's PID, and
// stops that process at the end of the test if it is still there.
func readHookPID(t *testing.T, pidFilepath string) int {
	t.Helper()
	var pid int
	waitFor(t, "the hook to start its process", func() bool {
		content, err := os.ReadFile(pidFilepath)
		if err != nil {
			return false
		}
		pid, err = strconv.Atoi(strings.TrimSpace(string(content)))
		return err == nil
	})
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
	return pid
}

func isProcessRunning(pid int) bool {
	return syscall.Kill(pid, 0) == nil
}

// startReconcileWorker runs the worker until the test ends.
func startReconcileWorker(t *testing.T, srv *Server) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		srv.runWriteableCopyReconcileWorker(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		<-stopped
	})
}

func TestGitTimeout_KillsAHookThatNeverReturns(t *testing.T) {
	_, copyDirpath := newSyncedCopyForTest(t)
	pidFilepath := filepath.Join(copyDirpath, ".git", "hook-pid")
	// The hook's child holds git's output open, which is what outlived the
	// timeout when only git was killed.
	installHook(t, copyDirpath, "pre-commit", "sleep 120 &\necho $! > '"+pidFilepath+"'\nwait")
	writeFileForTest(t, filepath.Join(copyDirpath, "a.md"), "work")
	gc := &realGit{timeout: 3 * time.Second}
	if err := gc.AddAll(copyDirpath); err != nil {
		t.Fatal(err)
	}

	startedAt := time.Now()
	err := gc.Commit(copyDirpath, "never lands")
	if err == nil || !strings.Contains(err.Error(), "timed out after 3s") {
		t.Errorf("expected a timeout error, got %v", err)
	}
	if took := time.Since(startedAt); took > 30*time.Second {
		t.Errorf("expected the commit to return soon after its timeout, took %v", took)
	}
	pid := readHookPID(t, pidFilepath)
	waitFor(t, "the hook's process to be gone", func() bool { return !isProcessRunning(pid) })
}

func TestGitCommit_SucceedsWhenAHookLeavesAProcessRunning(t *testing.T) {
	_, copyDirpath := newSyncedCopyForTest(t)
	pidFilepath := filepath.Join(copyDirpath, ".git", "hook-pid")
	installHook(t, copyDirpath, "post-commit", "sleep 120 &\necho $! > '"+pidFilepath+"'")
	writeFileForTest(t, filepath.Join(copyDirpath, "a.md"), "work")
	gc := newRealGit()
	if err := gc.AddAll(copyDirpath); err != nil {
		t.Fatal(err)
	}

	startedAt := time.Now()
	if err := gc.Commit(copyDirpath, "lands"); err != nil {
		t.Errorf("expected a commit that landed to succeed, got %v", err)
	}
	if took := time.Since(startedAt); took > 30*time.Second {
		t.Errorf("expected the commit not to wait for the process, took %v", took)
	}
	if clean, _, err := gc.Status(copyDirpath); err != nil || !clean {
		t.Errorf("expected the work to be committed (clean=%v, err=%v)", clean, err)
	}
	if pid := readHookPID(t, pidFilepath); !isProcessRunning(pid) {
		t.Error("expected the process the hook left running to be left alone")
	}
}

// The copy with the hung hook recovers too, with no server restart.
func TestReconcileWorker_AHungCommitHookDoesNotStopSyncing(t *testing.T) {
	const hungRepo, otherRepo = "github.com/example/hung", "github.com/example/other"
	_, hungDirpath := newSyncedCopyForTest(t)
	_, otherDirpath := newSyncedCopyForTest(t)
	gc := &realGit{timeout: 5 * time.Second}
	srv := newWriteableCopyTestServerForRepos(t, map[string]string{hungRepo: hungDirpath, otherRepo: otherDirpath}, gc)
	pidFilepath := filepath.Join(hungDirpath, ".git", "hook-pid")
	hookFilepath := installHook(t, hungDirpath, "pre-commit", "sleep 120 &\necho $! > '"+pidFilepath+"'\nwait")
	isPushed := func(copyDirpath string) bool {
		status, _ := describeWriteableCopySync(gc, copyDirpath)
		return status == writeableCopyStatusOK
	}
	startReconcileWorker(t, srv)

	writeFileForTest(t, filepath.Join(hungDirpath, "a.md"), "work")
	srv.enqueueWriteableCopyReconcile(hungRepo)
	pid := readHookPID(t, pidFilepath)
	writeFileForTest(t, filepath.Join(otherDirpath, "a.md"), "work")
	srv.enqueueWriteableCopyReconcile(otherRepo)
	waitFor(t, "the other copy to sync", func() bool { return isPushed(otherDirpath) })

	waitFor(t, "the hung commit to be given up", func() bool { return srv.lastCommitFailure(hungRepo) != "" })
	if isProcessRunning(pid) {
		t.Error("expected the hook's process to be gone")
	}
	if err := os.Remove(hookFilepath); err != nil {
		t.Fatal(err)
	}
	writeFileForTest(t, filepath.Join(hungDirpath, "a.md"), "edited")
	srv.enqueueWriteableCopyReconcile(hungRepo)
	waitFor(t, "the copy whose hook hung to sync", func() bool { return isPushed(hungDirpath) })
}

// outageGit is a remote whose fetches hang until git's timeout while isDown.
// Every copy always has a fresh edit, which each commit captures.
type outageGit struct {
	fakeGit
	mu            sync.Mutex
	isDown        bool
	isFetching    map[string]bool
	hasOverlapped bool
}

func (g *outageGit) AddAll(string) error         { return nil }
func (g *outageGit) Commit(string, string) error { return nil }

func (g *outageGit) Fetch(repoDirpath string) error {
	g.mu.Lock()
	g.hasOverlapped = g.hasOverlapped || g.isFetching[repoDirpath]
	g.isFetching[repoDirpath] = true
	isDown := g.isDown
	g.mu.Unlock()
	if isDown {
		time.Sleep(gitOperationTimeout + boundedexec.OutputWaitDelay)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.isFetching[repoDirpath] = false
	if isDown {
		return errors.New("timed out")
	}
	return nil
}

func (g *outageGit) setDown(isDown bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.isDown = isDown
}

// sawOverlap reports whether two fetches ever ran at once in one copy. The
// worker may still be fetching when a test asks, so it reads under the lock.
func (g *outageGit) sawOverlap() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.hasOverlapped
}

// Run on a fake clock, against the real worker, sweep and watchdog. With more
// than a couple of copies, fetches that hang one after another would leave each
// copy unvisited for longer than fetchFailureMaxGap and syncStallGrace.
func TestReconcileWorker_FetchesThatHangInSeveralCopies(t *testing.T) {
	const copyCount = 13
	for name, outage := range map[string]struct {
		length            time.Duration
		wantNotifications int
	}{
		"a short outage raises nothing":               {fetchFailureGrace - 15*time.Minute, 0},
		"a standing outage is reported once per copy": {fetchFailureGrace + time.Hour, 1},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				gc := &outageGit{isFetching: map[string]bool{}}
				gc.defaultBranch, gc.currentBranch = "main", "main"
				repos := map[string]string{}
				for i := range copyCount {
					repos[fmt.Sprintf("github.com/example/copy-%d", i)] = t.TempDir()
				}
				srv := newWriteableCopyTestServerForRepos(t, repos, gc)
				startReconcileWorker(t, srv)
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				go srv.runWriteableCopySweepLoop(ctx)
				go srv.runWriteableCopyWatchdogLoop(ctx)

				time.Sleep(5 * time.Minute)
				gc.setDown(true)
				time.Sleep(outage.length)
				for repoName := range repos {
					if n := countNotifications(t, srv, repoName); n != outage.wantNotifications {
						t.Errorf("%s: expected %d notification(s) during the outage, got %d", repoName, outage.wantNotifications, n)
					}
					if pause := currentPause(t, srv, repoName); pause != nil && pause.PausedReason != pauseReasonFetchFailing {
						t.Errorf("%s: expected only fetch_failing, got %s", repoName, pause.PausedReason)
					}
				}

				gc.setDown(false)
				time.Sleep(30 * time.Minute)
				for repoName := range repos {
					if pause := currentPause(t, srv, repoName); pause != nil {
						t.Errorf("%s: expected the record to clear after the outage, got %s", repoName, pause.PausedReason)
					}
					if n := countNotifications(t, srv, repoName); n != outage.wantNotifications {
						t.Errorf("%s: expected no notification after the outage, got %d", repoName, n-outage.wantNotifications)
					}
				}
				if gc.sawOverlap() {
					t.Error("expected one pass at a time in each copy")
				}
			})
		})
	}
}

type panickingGit struct{ fakeGit }

func (g *panickingGit) IndexLockExists(repoDirpath string) bool {
	if strings.HasSuffix(repoDirpath, "bad") {
		panic("boom")
	}
	return false
}

func TestReconcileWorker_APanicCostsOnlyItsOwnCopy(t *testing.T) {
	const badRepo, goodRepo = "github.com/example/bad", "github.com/example/good"
	badDirpath := filepath.Join(t.TempDir(), "bad")
	if err := os.Mkdir(badDirpath, 0o755); err != nil {
		t.Fatal(err)
	}
	gc := &panickingGit{}
	gc.statusClean, gc.defaultBranch, gc.currentBranch = true, "main", "main"
	srv := newWriteableCopyTestServerForRepos(t, map[string]string{badRepo: badDirpath, goodRepo: t.TempDir()}, gc)
	startReconcileWorker(t, srv)
	hasPassed := func(repoName string) bool {
		srv.syncPassesMu.Lock()
		defer srv.syncPassesMu.Unlock()
		_, found := srv.syncPasses[repoName]
		return found
	}

	srv.enqueueWriteableCopyReconcile(badRepo)
	srv.enqueueWriteableCopyReconcile(goodRepo)
	waitFor(t, "the good copy's pass", func() bool { return hasPassed(goodRepo) })
	if hasPassed(badRepo) {
		t.Error("expected a pass that panicked to read as never having ended")
	}
}
