package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// breakRemote moves the copy's remote away, as an outage would look to git.
func breakRemote(t *testing.T, copyDirpath string) (restore func()) {
	t.Helper()
	remoteDirpath := filepath.Join(filepath.Dir(copyDirpath), "remote.git")
	awayDirpath := remoteDirpath + ".away"
	if err := os.Rename(remoteDirpath, awayDirpath); err != nil {
		t.Fatal(err)
	}
	return func() {
		t.Helper()
		if err := os.Rename(awayDirpath, remoteDirpath); err != nil {
			t.Fatal(err)
		}
	}
}

// ageFetchFailures makes the current run of failures look d longer.
func ageFetchFailures(t *testing.T, srv *Server, d time.Duration) {
	t.Helper()
	run, found := srv.fetchFailures[uncommittedTestRepo]
	if !found {
		t.Fatal("expected the loop to be tracking failed fetches")
	}
	run.since = run.since.Add(-d)
	srv.fetchFailures[uncommittedTestRepo] = run
}

func TestFetchFailing_AShortOfflineSpellRaisesNothing(t *testing.T) {
	srv, copyDirpath := newSyncedCopyForTest(t)
	restore := breakRemote(t, copyDirpath)
	tickRepo(t, srv, uncommittedTestRepo)
	ageFetchFailures(t, srv, fetchFailureGrace-time.Minute)
	tickRepo(t, srv, uncommittedTestRepo)
	restore()
	tickRepo(t, srv, uncommittedTestRepo)

	// The next outage starts from nothing, rather than adding to the last one.
	breakRemote(t, copyDirpath)
	tickRepo(t, srv, uncommittedTestRepo)
	ageFetchFailures(t, srv, 2*time.Minute)
	tickRepo(t, srv, uncommittedTestRepo)

	if n := countNotifications(t, srv, uncommittedTestRepo); n != 0 {
		t.Errorf("expected no notification, got %d", n)
	}
}

func TestFetchFailing_AStandingFailureNotifiesOnceAndClears(t *testing.T) {
	srv, copyDirpath := newSyncedCopyForTest(t)
	restore := breakRemote(t, copyDirpath)
	tickRepo(t, srv, uncommittedTestRepo)
	ageFetchFailures(t, srv, fetchFailureGrace)
	tickRepo(t, srv, uncommittedTestRepo)
	tickRepo(t, srv, uncommittedTestRepo)

	if n := countNotifications(t, srv, uncommittedTestRepo); n != 1 {
		t.Fatalf("expected exactly one notification for the episode, got %d", n)
	}
	got := listedCopy(t, srv)
	if got.Status != writeableCopyStatusPaused || got.PausedReason != pauseReasonFetchFailing {
		t.Errorf("expected the copy to be listed as paused for fetch_failing, got %+v", got)
	}
	body := notificationBody(t, srv, got.NotificationID)
	for _, want := range []string{"does not appear to be a git repository", copyDirpath} {
		if !strings.Contains(body, want) {
			t.Errorf("expected the notification to contain %q, got:\n%s", want, body)
		}
	}
	if strings.Contains(body, " --- at ") {
		t.Errorf("expected no Go stack trace in the notification, got:\n%s", body)
	}

	restore()
	tickRepo(t, srv, uncommittedTestRepo)
	if got := listedCopy(t, srv); got.Status != writeableCopyStatusOK {
		t.Errorf("expected ok once a fetch succeeds, got %+v", got)
	}
}

func TestExtendFetchFailureRun(t *testing.T) {
	start := time.Now()
	run := extendFetchFailureRun(fetchFailureRun{}, start)
	run = extendFetchFailureRun(run, start.Add(fetchFailureMaxGap))
	if !run.since.Equal(start) {
		t.Error("expected failures close together to be one run")
	}
	restart := run.last.Add(fetchFailureMaxGap + time.Second)
	if run = extendFetchFailureRun(run, restart); !run.since.Equal(restart) {
		t.Error("expected a failure after a long silence to start a new run")
	}
}

// A rebase onto an unchanged remote tip is not retried, so a conflict whose
// record an outage replaced would otherwise never be reported again.
func TestFetchFailing_AReplacedRebaseConflictIsReportedAgain(t *testing.T) {
	srv, copyDirpath := newSyncedCopyForTest(t)
	otherDirpath := filepath.Join(filepath.Dir(copyDirpath), "other")
	runGitForTest(t, copyDirpath, "clone", "-q", filepath.Join(filepath.Dir(copyDirpath), "remote.git"), otherDirpath)
	writeFileForTest(t, filepath.Join(otherDirpath, "README.md"), "theirs")
	runGitForTest(t, otherDirpath, "-c", "user.email=t@example.com", "-c", "user.name=t", "-c", "commit.gpgsign=false", "commit", "-q", "-a", "-m", "theirs")
	runGitForTest(t, otherDirpath, "push", "-q")
	writeFileForTest(t, filepath.Join(copyDirpath, "README.md"), "ours")

	expectReason := func(want string) {
		t.Helper()
		tickRepo(t, srv, uncommittedTestRepo)
		if pause := currentPause(t, srv, uncommittedTestRepo); pause == nil || pause.PausedReason != want {
			t.Fatalf("expected a %s record, got %+v", want, pause)
		}
	}
	expectReason(pauseReasonRebaseConflict)
	restore := breakRemote(t, copyDirpath)
	expectReason(pauseReasonRebaseConflict)
	ageFetchFailures(t, srv, fetchFailureGrace)
	expectReason(pauseReasonFetchFailing)
	restore()
	expectReason(pauseReasonRebaseConflict)
}
