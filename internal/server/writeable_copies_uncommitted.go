package server

import (
	"fmt"
	"strings"
	"time"

	"github.com/mieubrisse/stacktrace"
)

// uncommittedWorkGrace is how long a writeable copy may hold work the loop has
// failed to commit before the user is told.
//
// Most such failures are over by the next tick: another git command held the
// index lock, or someone is part-way through a merge. One that lasts is work
// sitting on disk with nothing capturing it, which used to be written to the
// server log and nowhere else. `writeable-copy ls` stops saying ok at once;
// only the notification waits.
const uncommittedWorkGrace = 5 * time.Minute

// Bounds on the wait between two attempts at a commit that keeps failing. The
// wait doubles from the first to the second, because each attempt runs the
// repo's commit hooks and those can be slow. It applies only while the pending
// changes stay the same: an edit may be the fix, so it is tried at once.
const (
	commitRetryMinWait = 1 * time.Minute
	commitRetryMaxWait = 15 * time.Minute
)

// maxFilesInUncommittedDetail bounds the file list in the notification.
const maxFilesInUncommittedDetail = 10

// uncommittedWork is what the loop remembers about a writeable copy whose
// changes it has been unable to commit.
type uncommittedWork struct {
	// since is when a tick first left the work uncommitted.
	since time.Time
	// failedCommits counts failed attempts in a row; nextAttempt and
	// treeFingerprint decide when the next one may run.
	failedCommits   int
	nextAttempt     time.Time
	treeFingerprint string
	// commitFailure is the cause text for the last failed attempt, for a tick
	// that reports the failure while waiting to retry it.
	commitFailure string
}

// commitRetryWait is how long to wait after the nth consecutive failure.
func commitRetryWait(failedCommits int) time.Duration {
	wait := commitRetryMinWait
	for i := 1; i < failedCommits && wait < commitRetryMaxWait; i++ {
		wait *= 2
	}
	return min(wait, commitRetryMaxWait)
}

// shouldAttemptCommit holds the retry policy as a pure function, like
// shouldAttemptRebase.
func shouldAttemptCommit(work uncommittedWork, treeFingerprint string, now time.Time) bool {
	return work.failedCommits == 0 || treeFingerprint != work.treeFingerprint || !now.Before(work.nextAttempt)
}

// fingerprintPendingChanges identifies a set of pending changes well enough to
// tell whether anything was edited since the last attempt.
func fingerprintPendingChanges(changes []pendingChange) string {
	var sb strings.Builder
	for _, change := range changes {
		sb.WriteString(fmt.Sprintf("%q %d %d\n", change.relPath, change.bytes, change.modTime.UnixNano()))
	}
	return sb.String()
}

// isWaitingToRetryCommit reports whether this tick should leave a failing
// commit alone. A tree that has become clean, or cannot be read, never waits.
func (s *Server) isWaitingToRetryCommit(gc GitCommander, repoName, repoDirpath string) bool {
	s.uncommittedWorkMu.Lock()
	work, found := s.uncommittedWork[repoName]
	s.uncommittedWorkMu.Unlock()
	if !found || work.failedCommits == 0 {
		return false
	}
	if clean, _, err := gc.Status(repoDirpath); err != nil || clean {
		return false
	}
	changes, err := gc.PendingChanges(repoDirpath)
	if err != nil {
		return false
	}
	return !shouldAttemptCommit(work, fingerprintPendingChanges(changes), time.Now())
}

// recordFailedCommit schedules the next attempt. The fingerprint is taken after
// the failure, so files a commit hook rewrote do not read as a new edit.
func (s *Server) recordFailedCommit(gc GitCommander, repoName, repoDirpath string, commitErr error) {
	changes, err := gc.PendingChanges(repoDirpath)
	if err != nil {
		s.logger.Printf("Writeable-copy '%s': could not list pending changes after a failed commit: %v", repoName, err)
	}
	now := time.Now()

	s.uncommittedWorkMu.Lock()
	defer s.uncommittedWorkMu.Unlock()
	work := s.uncommittedWorkLocked(repoName, now)
	work.failedCommits++
	work.nextAttempt = now.Add(commitRetryWait(work.failedCommits))
	work.treeFingerprint = fingerprintPendingChanges(changes)
	work.commitFailure = buildFailedCommitCause(commitErr)
	s.uncommittedWork[repoName] = work
}

func (s *Server) lastCommitFailure(repoName string) string {
	s.uncommittedWorkMu.Lock()
	defer s.uncommittedWorkMu.Unlock()
	return s.uncommittedWork[repoName].commitFailure
}

// uncommittedSince returns when the repo's current stretch of uncommitted work
// began, starting one now if there is none.
func (s *Server) uncommittedSince(repoName string) time.Time {
	s.uncommittedWorkMu.Lock()
	defer s.uncommittedWorkMu.Unlock()
	work := s.uncommittedWorkLocked(repoName, time.Now())
	s.uncommittedWork[repoName] = work
	return work.since
}

// uncommittedWorkLocked must be called with uncommittedWorkMu held.
func (s *Server) uncommittedWorkLocked(repoName string, now time.Time) uncommittedWork {
	if s.uncommittedWork == nil {
		s.uncommittedWork = map[string]uncommittedWork{}
	}
	if work, found := s.uncommittedWork[repoName]; found {
		return work
	}
	return uncommittedWork{since: now}
}

func (s *Server) forgetUncommittedWork(repoName string) {
	s.uncommittedWorkMu.Lock()
	defer s.uncommittedWorkMu.Unlock()
	delete(s.uncommittedWork, repoName)
}

// reportUncommittedWork notifies once the repo's work has gone uncommitted for
// longer than uncommittedWorkGrace. cause is Markdown saying what stopped it.
func (s *Server) reportUncommittedWork(gc GitCommander, repoName, repoDirpath, cause string) error {
	since := s.uncommittedSince(repoName)
	if time.Since(since) < uncommittedWorkGrace {
		return nil
	}
	changes, err := gc.PendingChanges(repoDirpath)
	if err != nil {
		// The list is an aid; the notification matters more.
		s.logger.Printf("Writeable-copy '%s': could not list uncommitted files: %v", repoName, err)
	}
	return s.recordWriteableCopyFailure(gc, repoName, repoDirpath, pauseReasonUncommittedWork,
		titleForPauseReason(pauseReasonUncommittedWork, repoName),
		buildUncommittedWorkDetail(repoDirpath, since, cause, changes))
}

// handleSkippedTick covers a tick the sanity check skipped. Skipping is right
// for a state that is about to pass, but a stale index.lock or an abandoned
// merge never does, so work caught behind one is reported like any other.
func (s *Server) handleSkippedTick(gc GitCommander, repoName, repoDirpath, skipReason string) error {
	clean, _, err := gc.Status(repoDirpath)
	if err != nil {
		s.logger.Printf("Writeable-copy '%s': git status failed while %s: %v", repoName, skipReason, err)
		return nil
	}
	if clean {
		s.forgetUncommittedWork(repoName)
		return nil
	}
	pause, err := s.db.GetPause(repoName)
	if err != nil {
		return stacktrace.Propagate(err, "failed to read pause for '%v'", repoName)
	}
	if pause != nil {
		// Already reported, and probably being fixed: resolving a rebase
		// conflict is itself a rebase in progress.
		return nil
	}
	return s.reportUncommittedWork(gc, repoName, repoDirpath, fmt.Sprintf(
		"The sync loop is skipping this repo because %s. If no git command is running there and nobody is part-way "+
			"through that, it was left behind and has to be cleared by hand.", skipReason))
}

func buildFailedCommitCause(commitErr error) string {
	// %#s is stacktrace's one-line form: git's output without the Go trace.
	return "The auto-commit keeps failing. A pre-commit hook that rejects the changes, or never finishes, is the usual cause.\n\n" +
		"## What git said\n\n```\n" + trimGitOutputTail(fmt.Sprintf("%#s", commitErr)) + "\n```"
}

func buildUncommittedWorkDetail(repoDirpath string, since time.Time, cause string, changes []pendingChange) string {
	var sb strings.Builder
	sb.WriteString("# Work in this writeable copy is not being committed\n\n")
	sb.WriteString(fmt.Sprintf("**Path:** %s\n\n", repoDirpath))
	sb.WriteString(fmt.Sprintf("**Uncommitted since:** %s\n\n", since.UTC().Format(time.RFC3339)))
	sb.WriteString(cause + "\n\n")
	writePendingFileList(&sb, changes)
	sb.WriteString("## How to resolve\n\n")
	sb.WriteString(fmt.Sprintf("Run `git -C %s status`, fix what is described above, and either leave the commit to the loop or make it yourself.\n\n", repoDirpath))
	sb.WriteString(pauseResolutionNote(pauseReasonUncommittedWork))
	return sb.String()
}

// writePendingFileList writes a bounded list of the files caught in the copy.
// Deletions are not in changes, so it can be empty for a dirty tree.
func writePendingFileList(sb *strings.Builder, changes []pendingChange) {
	if len(changes) == 0 {
		return
	}
	sb.WriteString("## New or changed files\n\n")
	for i, change := range changes {
		if i == maxFilesInUncommittedDetail {
			sb.WriteString(fmt.Sprintf("- and %d more\n", len(changes)-i))
			break
		}
		sb.WriteString(fmt.Sprintf("- `%s`\n", change.relPath))
	}
	sb.WriteString("\n")
}

// describeWriteableCopySync inspects a writeable copy that has no failure on
// record. "ok" is a claim that nothing here exists only on this machine, so it
// is made from the checkout itself and not from the absence of a pause row.
func describeWriteableCopySync(gc GitCommander, repoDirpath string) (status string, detail string) {
	clean, _, err := gc.Status(repoDirpath)
	if err != nil {
		return writeableCopyStatusUnknown, "git status failed"
	}
	if !clean {
		// Deletions are not in the list, so it can be empty for a dirty tree.
		changes, err := gc.PendingChanges(repoDirpath)
		if err != nil || len(changes) == 0 {
			return writeableCopyStatusUncommitted, "uncommitted changes"
		}
		return writeableCopyStatusUncommitted, fmt.Sprintf("%d new or changed file(s) not committed", len(changes))
	}
	if gc.IsRebaseInProgress(repoDirpath) {
		return writeableCopyStatusUnsynced, "a rebase is in progress"
	}
	if gc.IsMergeInProgress(repoDirpath) {
		return writeableCopyStatusUnsynced, "a merge is in progress"
	}
	localHead, err := gc.HEAD(repoDirpath)
	if err != nil {
		return writeableCopyStatusUnknown, "could not read HEAD"
	}
	remoteHead, err := gc.RevParse(repoDirpath, "origin/HEAD")
	if err != nil {
		return writeableCopyStatusUnknown, "could not read origin/HEAD"
	}
	if localHead != remoteHead {
		return writeableCopyStatusUnsynced, fmt.Sprintf("local HEAD %s, origin %s", abbrevSHA(localHead), abbrevSHA(remoteHead))
	}
	return writeableCopyStatusOK, ""
}
