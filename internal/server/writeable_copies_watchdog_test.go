package server

import (
	"context"
	"os"
	"path/filepath"
	"strings"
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
	for deadline := time.Now().Add(30 * time.Second); !isDone(); time.Sleep(5 * time.Millisecond) {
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

func TestDescribeStallCause(t *testing.T) {
	srv, _ := newSyncedCopyForTest(t)
	expect := func(want string) {
		t.Helper()
		if cause := srv.describeStallCause(uncommittedTestRepo); !strings.Contains(cause, want) {
			t.Errorf("expected the cause to contain %q, got: %s", want, cause)
		}
	}
	srv.runningSyncPasses = map[string]time.Time{"github.com/example/other": time.Now()}
	expect("cannot see why")
	srv.runningSyncPasses[uncommittedTestRepo] = time.Now()
	expect("has not ended")
	srv.loopHealth.Store(writeableCopyReconcileLoopName, "crashed")
	expect("`writeable-copy-reconcile` loop has crashed")
}

func TestWatchdog_ForgetsACopyThatLeftTheConfig(t *testing.T) {
	srv, _ := newSyncedCopyForTest(t)
	srv.syncPasses = map[string]syncPassWatch{"github.com/example/gone": {lastEnded: time.Now().Add(-time.Hour)}}
	runWatchdogCycle(t, srv)
	if _, found := srv.syncPasses["github.com/example/gone"]; found {
		t.Error("expected a copy no longer configured to be forgotten")
	}
}
