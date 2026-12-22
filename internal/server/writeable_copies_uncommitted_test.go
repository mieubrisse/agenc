package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const uncommittedTestRepo = "github.com/example/uncommitted"

// newSyncedCopyForTest builds a bare remote and a clone of it that is clean and
// in step, driven by the real git.
func newSyncedCopyForTest(t *testing.T) (srv *Server, copyDirpath string) {
	t.Helper()
	scratchDirpath := t.TempDir()
	remoteDirpath := filepath.Join(scratchDirpath, "remote.git")
	copyDirpath = filepath.Join(scratchDirpath, "copy")
	runGitForTest(t, scratchDirpath, "init", "-q", "--bare", "-b", "main", remoteDirpath)
	runGitForTest(t, scratchDirpath, "init", "-q", "-b", "main", copyDirpath)
	runGitForTest(t, copyDirpath, "config", "user.email", "test@example.com")
	runGitForTest(t, copyDirpath, "config", "user.name", "test")
	runGitForTest(t, copyDirpath, "config", "commit.gpgsign", "false")
	runGitForTest(t, copyDirpath, "config", "core.hooksPath", filepath.Join(copyDirpath, ".git", "hooks"))
	runGitForTest(t, copyDirpath, "remote", "add", "origin", remoteDirpath)
	writeFileForTest(t, filepath.Join(copyDirpath, "README.md"), "seed")
	runGitForTest(t, copyDirpath, "add", "-A")
	runGitForTest(t, copyDirpath, "commit", "-q", "-m", "seed")
	runGitForTest(t, copyDirpath, "push", "-q", "-u", "origin", "main")
	runGitForTest(t, copyDirpath, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
	return newWriteableCopyTestServer(t, uncommittedTestRepo, copyDirpath, newRealGit()), copyDirpath
}

// installRefusingHook makes every commit fail, and counts the attempts.
func installRefusingHook(t *testing.T, copyDirpath string) (hookFilepath string, attempts func() int) {
	t.Helper()
	hookFilepath = filepath.Join(copyDirpath, ".git", "hooks", "pre-commit")
	attemptsFilepath := filepath.Join(copyDirpath, ".git", "hook-attempts")
	writeFileForTest(t, hookFilepath, "#!/bin/sh\necho x >> '"+attemptsFilepath+"'\necho 'house rule broken' >&2\nexit 1\n")
	if err := os.Chmod(hookFilepath, 0o755); err != nil {
		t.Fatal(err)
	}
	return hookFilepath, func() int {
		content, err := os.ReadFile(attemptsFilepath)
		if err != nil {
			return 0
		}
		return strings.Count(string(content), "x")
	}
}

// ageUncommittedWork makes the recorded episode look d older.
func ageUncommittedWork(t *testing.T, srv *Server, d time.Duration) {
	t.Helper()
	work, found := srv.uncommittedWork[uncommittedTestRepo]
	if !found {
		t.Fatal("expected the loop to be tracking uncommitted work")
	}
	work.since = work.since.Add(-d)
	work.nextAttempt = work.nextAttempt.Add(-d)
	srv.uncommittedWork[uncommittedTestRepo] = work
}

func listedCopy(t *testing.T, srv *Server) WriteableCopyResponse {
	t.Helper()
	recorder := httptest.NewRecorder()
	if err := srv.handleListWriteableCopies(recorder, httptest.NewRequest(http.MethodGet, "/writeable-copies", nil)); err != nil {
		t.Fatal(err)
	}
	var copies []WriteableCopyResponse
	if err := json.Unmarshal(recorder.Body.Bytes(), &copies); err != nil {
		t.Fatal(err)
	}
	if len(copies) != 1 {
		t.Fatalf("expected 1 writeable copy, got %d", len(copies))
	}
	return copies[0]
}

func TestUncommitted_ARefusedCommitIsListedNotifiedOnceAndClears(t *testing.T) {
	srv, copyDirpath := newSyncedCopyForTest(t)
	if got := listedCopy(t, srv); got.Status != writeableCopyStatusOK {
		t.Fatalf("expected a clean, synced copy to be ok, got %+v", got)
	}

	hookFilepath, _ := installRefusingHook(t, copyDirpath)
	writeFileForTest(t, filepath.Join(copyDirpath, "stranded.md"), "work")
	tickRepo(t, srv, uncommittedTestRepo)

	if got := listedCopy(t, srv); got.Status != writeableCopyStatusUncommitted {
		t.Errorf("expected the copy to read as uncommitted at once, got %+v", got)
	}
	if n := countNotifications(t, srv, uncommittedTestRepo); n != 0 {
		t.Errorf("expected no notification inside the grace period, got %d", n)
	}

	ageUncommittedWork(t, srv, uncommittedWorkGrace)
	tickRepo(t, srv, uncommittedTestRepo)
	tickRepo(t, srv, uncommittedTestRepo)

	if n := countNotifications(t, srv, uncommittedTestRepo); n != 1 {
		t.Fatalf("expected exactly one notification for the episode, got %d", n)
	}
	pause := currentPause(t, srv, uncommittedTestRepo)
	if pause == nil || pause.PausedReason != pauseReasonUncommittedWork {
		t.Fatalf("expected an uncommitted_work record, got %+v", pause)
	}
	body := notificationBody(t, srv, pause.NotificationID)
	for _, want := range []string{"house rule broken", "`stranded.md`", copyDirpath} {
		if !strings.Contains(body, want) {
			t.Errorf("expected the notification to contain %q, got:\n%s", want, body)
		}
	}
	if strings.Contains(body, " --- at ") {
		t.Errorf("expected no Go stack trace in the notification, got:\n%s", body)
	}
	if got := listedCopy(t, srv); got.Status != writeableCopyStatusPaused || got.PausedReason != pauseReasonUncommittedWork {
		t.Errorf("expected the copy to be listed as paused for uncommitted_work, got %+v", got)
	}

	// The hook starts passing with nothing else changed, as in the incident the
	// retry exists for.
	if err := os.Remove(hookFilepath); err != nil {
		t.Fatal(err)
	}
	ageUncommittedWork(t, srv, commitRetryMaxWait)
	tickRepo(t, srv, uncommittedTestRepo)
	if pause := currentPause(t, srv, uncommittedTestRepo); pause != nil {
		t.Errorf("expected the record to clear, got %+v", pause)
	}
	if got := listedCopy(t, srv); got.Status != writeableCopyStatusOK {
		t.Errorf("expected ok once the work is pushed, got %+v", got)
	}
}

func TestUncommitted_ARefusedCommitBacksOffUntilTheTreeChanges(t *testing.T) {
	srv, copyDirpath := newSyncedCopyForTest(t)
	_, attempts := installRefusingHook(t, copyDirpath)
	writeFileForTest(t, filepath.Join(copyDirpath, "a.md"), "one")

	tickRepo(t, srv, uncommittedTestRepo)
	tickRepo(t, srv, uncommittedTestRepo)
	if got := attempts(); got != 1 {
		t.Errorf("expected an unchanged tree not to be retried inside the wait, got %d attempts", got)
	}
	writeFileForTest(t, filepath.Join(copyDirpath, "a.md"), "edited")
	tickRepo(t, srv, uncommittedTestRepo)
	if got := attempts(); got != 2 {
		t.Errorf("expected an edit to be tried at once, got %d attempts", got)
	}
	ageUncommittedWork(t, srv, commitRetryMaxWait)
	tickRepo(t, srv, uncommittedTestRepo)
	if got := attempts(); got != 3 {
		t.Errorf("expected a retry once the wait is over, got %d attempts", got)
	}

	// Committing by hand ends it without waiting.
	runGitForTest(t, copyDirpath, "commit", "-q", "--no-verify", "-m", "by hand")
	tickRepo(t, srv, uncommittedTestRepo)
	if got := listedCopy(t, srv); got.Status != writeableCopyStatusOK {
		t.Errorf("expected a hand-made commit to be pushed on the next tick, got %+v", got)
	}
}

func TestUncommitted_WorkBehindAStaleIndexLockIsReported(t *testing.T) {
	srv, copyDirpath := newSyncedCopyForTest(t)
	lockFilepath := filepath.Join(copyDirpath, ".git", "index.lock")
	writeFileForTest(t, lockFilepath, "")

	// Nothing is caught behind the lock yet.
	tickRepo(t, srv, uncommittedTestRepo)
	if _, tracked := srv.uncommittedWork[uncommittedTestRepo]; tracked {
		t.Error("expected a clean tree behind a lock not to count as uncommitted work")
	}

	writeFileForTest(t, filepath.Join(copyDirpath, "stranded.md"), "work")
	tickRepo(t, srv, uncommittedTestRepo)
	if n := countNotifications(t, srv, uncommittedTestRepo); n != 0 {
		t.Errorf("expected a brief lock to stay quiet, got %d notifications", n)
	}
	ageUncommittedWork(t, srv, uncommittedWorkGrace)
	tickRepo(t, srv, uncommittedTestRepo)
	pause := currentPause(t, srv, uncommittedTestRepo)
	if pause == nil || pause.PausedReason != pauseReasonUncommittedWork {
		t.Fatalf("expected an uncommitted_work record, got %+v", pause)
	}
	if body := notificationBody(t, srv, pause.NotificationID); !strings.Contains(body, "index.lock") {
		t.Errorf("expected the notification to name the lock, got:\n%s", body)
	}

	if err := os.Remove(lockFilepath); err != nil {
		t.Fatal(err)
	}
	tickRepo(t, srv, uncommittedTestRepo)
	if got := listedCopy(t, srv); got.Status != writeableCopyStatusOK {
		t.Errorf("expected ok once the lock is gone, got %+v", got)
	}
}

// Resolving a reported rebase conflict is itself a rebase in progress, and must
// not produce a second notification.
func TestUncommitted_ASkippedTickLeavesAnExistingRecordAlone(t *testing.T) {
	gc := &fakeGit{rebaseInProgress: true, statusClean: false}
	srv := newWriteableCopyTestServer(t, uncommittedTestRepo, t.TempDir(), gc)
	pauseRepo(t, srv, uncommittedTestRepo, "aaaa")
	srv.uncommittedWork = map[string]uncommittedWork{uncommittedTestRepo: {since: time.Now().Add(-time.Hour)}}

	tickRepo(t, srv, uncommittedTestRepo)

	if n := countNotifications(t, srv, uncommittedTestRepo); n != 1 {
		t.Errorf("expected only the original notification, got %d", n)
	}
}

func TestDescribeWriteableCopySync(t *testing.T) {
	_, copyDirpath := newSyncedCopyForTest(t)
	expect := func(want string) {
		t.Helper()
		if got, detail := describeWriteableCopySync(newRealGit(), copyDirpath); got != want {
			t.Errorf("expected %s, got %s (%s)", want, got, detail)
		}
	}
	expect(writeableCopyStatusOK)
	if err := os.Remove(filepath.Join(copyDirpath, "README.md")); err != nil {
		t.Fatal(err)
	}
	expect(writeableCopyStatusUncommitted) // a deletion alone counts
	runGitForTest(t, copyDirpath, "commit", "-q", "-a", "-m", "not pushed")
	expect(writeableCopyStatusUnsynced)
	runGitForTest(t, copyDirpath, "push", "-q")
	expect(writeableCopyStatusOK)
	runGitForTest(t, copyDirpath, "symbolic-ref", "-d", "refs/remotes/origin/HEAD")
	expect(writeableCopyStatusUnknown)
	if err := os.RemoveAll(filepath.Join(copyDirpath, ".git")); err != nil {
		t.Fatal(err)
	}
	if exec.Command("git", "-C", copyDirpath, "rev-parse").Run() != nil {
		expect(writeableCopyStatusUnknown)
	}
}

func TestCommitRetryWait(t *testing.T) {
	for failures, want := range map[int]time.Duration{
		1: time.Minute, 2: 2 * time.Minute, 4: 8 * time.Minute, 5: 15 * time.Minute, 500: 15 * time.Minute,
	} {
		if got := commitRetryWait(failures); got != want {
			t.Errorf("after %d failures: expected %v, got %v", failures, want, got)
		}
	}
}
