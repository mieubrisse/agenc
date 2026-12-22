package server

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// ageSyncPasses makes every copy's last sync pass look d older.
func ageSyncPasses(srv *Server, d time.Duration) {
	srv.syncPassesMu.Lock()
	defer srv.syncPassesMu.Unlock()
	for repoName, watch := range srv.syncPasses {
		watch.lastEnded = watch.lastEnded.Add(-d)
		srv.syncPasses[repoName] = watch
	}
}

// runWatchdogCycle runs a cycle and waits for the checks it started.
func runWatchdogCycle(t *testing.T, srv *Server) {
	t.Helper()
	srv.runWriteableCopyWatchdogCycle()
	waitFor(t, "the watchdog's checks to finish", func() bool {
		srv.syncPassesMu.Lock()
		defer srv.syncPassesMu.Unlock()
		for _, watch := range srv.syncPasses {
			if watch.isChecking {
				return false
			}
		}
		return true
	})
}

func waitFor(t *testing.T, what string, isDone func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); !isDone(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

// No pass ever runs here, which is the case no tick can report.
func TestWatchdog_UncommittedWorkInAnUnvisitedCopyIsReportedOnce(t *testing.T) {
	srv, copyDirpath := newSyncedCopyForTest(t)
	writeFileForTest(t, filepath.Join(copyDirpath, "stranded.md"), "work")

	runWatchdogCycle(t, srv)
	ageSyncPasses(srv, syncStallGrace-time.Minute)
	runWatchdogCycle(t, srv)
	if n := countNotifications(t, srv, uncommittedTestRepo); n != 0 {
		t.Errorf("expected no notification inside the grace period, got %d", n)
	}

	ageSyncPasses(srv, time.Minute)
	runWatchdogCycle(t, srv)
	runWatchdogCycle(t, srv)
	if n := countNotifications(t, srv, uncommittedTestRepo); n != 1 {
		t.Fatalf("expected exactly one notification for the episode, got %d", n)
	}
	got := listedCopy(t, srv)
	if got.Status != writeableCopyStatusPaused || got.PausedReason != pauseReasonSyncStalled {
		t.Errorf("expected the copy to be listed as paused for sync_stalled, got %+v", got)
	}
	body := notificationBody(t, srv, got.NotificationID)
	for _, want := range []string{"`stranded.md`", copyDirpath, "agenc server stop"} {
		if !strings.Contains(body, want) {
			t.Errorf("expected the notification to contain %q, got:\n%s", want, body)
		}
	}

	// A pass that skips the repo still ends the stall. The record has to go, or
	// the skipped work would never be reported as uncommitted_work.
	lockFilepath := filepath.Join(copyDirpath, ".git", "index.lock")
	writeFileForTest(t, lockFilepath, "")
	runPass := func() {
		t.Helper()
		if err := srv.runWriteableCopyPass(context.Background(), uncommittedTestRepo); err != nil {
			t.Fatal(err)
		}
	}
	runPass()
	if got := listedCopy(t, srv); got.Status != writeableCopyStatusUncommitted {
		t.Errorf("expected the stall record to clear when a pass ends, got %+v", got)
	}
	if err := os.Remove(lockFilepath); err != nil {
		t.Fatal(err)
	}
	runPass()
	if got := listedCopy(t, srv); got.Status != writeableCopyStatusOK {
		t.Errorf("expected ok once a pass has run, got %+v", got)
	}
}

func TestWatchdog_ACleanStalledCopyIsListedButNotNotified(t *testing.T) {
	srv, _ := newSyncedCopyForTest(t)
	runWatchdogCycle(t, srv)
	ageSyncPasses(srv, syncStallGrace)
	runWatchdogCycle(t, srv)

	if n := countNotifications(t, srv, uncommittedTestRepo); n != 0 {
		t.Errorf("expected no notification for a clean copy, got %d", n)
	}
	if got := listedCopy(t, srv); got.Status != writeableCopyStatusUnsynced || !strings.Contains(got.Detail, "no sync pass since") {
		t.Errorf("expected the copy to be listed as unsynced, got %+v", got)
	}
}

// hangingFetchGit is a remote that never answers, until released.
type hangingFetchGit struct {
	fakeGit
	release chan struct{}
}

func (g *hangingFetchGit) Fetch(string) error {
	<-g.release
	return nil
}

// One copy's hung git command holds the only worker, so the copies behind it
// are the ones left without a pass.
func TestWatchdog_NamesTheCopyHoldingTheWorker(t *testing.T) {
	const hungRepo, waitingRepo = "github.com/example/hung", "github.com/example/waiting"
	gc := &hangingFetchGit{release: make(chan struct{})}
	gc.statusClean = false
	gc.defaultBranch, gc.currentBranch = "main", "main"
	srv := newWriteableCopyTestServerForRepos(t, map[string]string{hungRepo: t.TempDir(), waitingRepo: t.TempDir()}, gc)

	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		srv.runWriteableCopyReconcileWorker(ctx)
	}()
	defer wg.Wait()
	defer cancel()
	defer close(gc.release)

	runWatchdogCycle(t, srv)
	srv.enqueueWriteableCopyReconcile(hungRepo)
	srv.enqueueWriteableCopyReconcile(waitingRepo)
	waitFor(t, "the worker to pick up the hung copy", func() bool {
		srv.syncPassesMu.Lock()
		defer srv.syncPassesMu.Unlock()
		return srv.runningSyncPass.repoName == hungRepo
	})
	ageSyncPasses(srv, syncStallGrace)
	runWatchdogCycle(t, srv)

	pause := currentPause(t, srv, waitingRepo)
	if pause == nil || pause.PausedReason != pauseReasonSyncStalled {
		t.Fatalf("expected a sync_stalled record for the waiting copy, got %+v", pause)
	}
	if body := notificationBody(t, srv, pause.NotificationID); !strings.Contains(body, "busy with `"+hungRepo+"`") {
		t.Errorf("expected the notification to name the copy holding the worker, got:\n%s", body)
	}
}

func TestDescribeStallCause_NamesACrashedLoop(t *testing.T) {
	srv, _ := newSyncedCopyForTest(t)
	srv.loopHealth.Store(writeableCopyReconcileLoopName, "crashed")
	if cause := srv.describeStallCause(); !strings.Contains(cause, "`writeable-copy-reconcile` loop has crashed") {
		t.Errorf("expected the cause to name the crashed loop, got: %s", cause)
	}
}

func TestWatchdog_ForgetsACopyThatLeftTheConfig(t *testing.T) {
	srv, _ := newSyncedCopyForTest(t)
	srv.syncPasses = map[string]syncPassWatch{"github.com/example/gone": {lastEnded: time.Now().Add(-time.Hour)}}
	runWatchdogCycle(t, srv)
	if _, found := srv.syncPasses["github.com/example/gone"]; found {
		t.Error("expected a copy no longer configured to be forgotten")
	}
}
