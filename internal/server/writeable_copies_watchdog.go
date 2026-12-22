package server

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/mieubrisse/stacktrace"
)

const (
	// syncStallGrace is how long a writeable copy may go without a completed
	// sync pass before it counts as stalled. The sweep asks for a pass every
	// minute. It is longer than gitOperationTimeout, so that one git command
	// running into its timeout is not a stall by itself.
	syncStallGrace = 15 * time.Minute

	writeableCopyWatchdogInterval = 1 * time.Minute
)

// The names runLoop records the sync loops' health under.
const (
	writeableCopyReconcileLoopName = "writeable-copy-reconcile"
	writeableCopySweepLoopName     = "writeable-copy-sweep"
)

// syncPassWatch is what the watchdog knows about one writeable copy.
type syncPassWatch struct {
	// lastEnded is when a sync pass last ran to its end, whatever its outcome.
	// Until one has, it is when the watchdog first saw the copy.
	lastEnded time.Time
	// isChecking is set while a stalled copy is being inspected.
	isChecking bool
}

// runningSyncPass is the pass the reconcile worker is in the middle of. The
// zero value means none.
type runningSyncPass struct {
	repoName  string
	startedAt time.Time
}

// runWriteableCopyPass is one sync pass: a tick, with its start and end noted
// for the watchdog. The end is deliberately not deferred, because a tick that
// panics takes the worker down with it and must read as never having ended.
func (s *Server) runWriteableCopyPass(ctx context.Context, repoName string) error {
	s.syncPassesMu.Lock()
	s.runningSyncPass = runningSyncPass{repoName: repoName, startedAt: time.Now()}
	s.syncPassesMu.Unlock()

	tickErr := s.runWriteableCopyTick(ctx, repoName)

	s.syncPassesMu.Lock()
	s.runningSyncPass = runningSyncPass{}
	if s.syncPasses == nil {
		s.syncPasses = map[string]syncPassWatch{}
	}
	watch := s.syncPasses[repoName]
	watch.lastEnded = time.Now()
	s.syncPasses[repoName] = watch
	s.syncPassesMu.Unlock()

	if err := s.clearSyncStalledRecord(repoName); err != nil {
		s.logger.Printf("Writeable-copy '%s': %v", repoName, err)
	}
	return tickErr
}

// clearSyncStalledRecord ends a stall episode. A pass having ended is all it
// takes, since that is the condition the record describes.
func (s *Server) clearSyncStalledRecord(repoName string) error {
	pause, err := s.db.GetPause(repoName)
	if err != nil {
		return stacktrace.Propagate(err, "failed to read pause for '%v'", repoName)
	}
	_, err = s.clearResolvedPause(repoName, pause, "a sync pass ran", pauseReasonSyncStalled)
	return err
}

// runWriteableCopyWatchdogLoop reports writeable copies the sync loop has
// stopped visiting.
//
// Every other failure is reported by the tick that meets it, so none of them
// can say that no tick is running: the reconcile worker is a single goroutine,
// and a git command that never returns, or a panic, ends syncing for every
// copy at once and in silence. This loop shares nothing with the worker or the
// sweep except the times they leave behind.
func (s *Server) runWriteableCopyWatchdogLoop(ctx context.Context) {
	ticker := time.NewTicker(writeableCopyWatchdogInterval)
	defer ticker.Stop()

	for {
		s.runWriteableCopyWatchdogCycle()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// runWriteableCopyWatchdogCycle starts a check of every stalled copy. Each runs
// in its own goroutine, at most one per copy, so that a checkout whose git
// status hangs cannot keep the others from being reported.
func (s *Server) runWriteableCopyWatchdogCycle() {
	for repoName, repoDirpath := range s.claimStalledCopies(time.Now()) {
		go func() {
			defer s.releaseStalledCopy(repoName)
			if err := s.reportStalledSync(repoName, repoDirpath); err != nil {
				s.logger.Printf("Writeable-copy watchdog failed for '%s': %v", repoName, err)
			}
		}()
	}
}

// claimStalledCopies returns the stalled copies nobody is checking yet, by path,
// and marks them as being checked. It also starts watching copies new to the
// config and forgets those that have left it.
func (s *Server) claimStalledCopies(now time.Time) map[string]string {
	configured := s.getConfig().GetAllWriteableCopies()

	s.syncPassesMu.Lock()
	defer s.syncPassesMu.Unlock()
	if s.syncPasses == nil {
		s.syncPasses = map[string]syncPassWatch{}
	}
	for repoName := range s.syncPasses {
		if _, found := configured[repoName]; !found {
			delete(s.syncPasses, repoName)
		}
	}
	stalled := map[string]string{}
	for repoName, repoDirpath := range configured {
		watch, found := s.syncPasses[repoName]
		if !found {
			watch.lastEnded = now
		} else if !watch.isChecking && now.Sub(watch.lastEnded) >= syncStallGrace {
			watch.isChecking = true
			stalled[repoName] = repoDirpath
		}
		s.syncPasses[repoName] = watch
	}
	return stalled
}

func (s *Server) releaseStalledCopy(repoName string) {
	s.syncPassesMu.Lock()
	defer s.syncPassesMu.Unlock()
	if watch, found := s.syncPasses[repoName]; found {
		watch.isChecking = false
		s.syncPasses[repoName] = watch
	}
}

// stalledSince returns when the last sync pass ended, if that is longer ago
// than syncStallGrace.
func (s *Server) stalledSince(repoName string) (since time.Time, isStalled bool) {
	s.syncPassesMu.Lock()
	defer s.syncPassesMu.Unlock()
	watch, found := s.syncPasses[repoName]
	if !found || time.Since(watch.lastEnded) < syncStallGrace {
		return time.Time{}, false
	}
	return watch.lastEnded, true
}

// reportStalledSync notifies about a stalled copy that holds uncommitted work.
// A clean one has nothing to lose, so it only stops reading "ok" in
// `writeable-copy ls`.
func (s *Server) reportStalledSync(repoName, repoDirpath string) error {
	gc := s.gitCommander
	if gc == nil {
		gc = newRealGit()
	}
	clean, _, err := gc.Status(repoDirpath)
	if err != nil {
		return stacktrace.Propagate(err, "failed to read the status of a stalled writeable copy")
	}
	if clean {
		return nil
	}
	changes, err := gc.PendingChanges(repoDirpath)
	if err != nil {
		// The list is an aid; the notification matters more.
		s.logger.Printf("Writeable-copy '%s': could not list uncommitted files: %v", repoName, err)
	}
	// Asked again because git can be slow, and a pass may have ended meanwhile.
	since, isStalled := s.stalledSince(repoName)
	if !isStalled {
		return nil
	}
	return s.recordWriteableCopyFailure(gc, repoName, repoDirpath, pauseReasonSyncStalled,
		titleForPauseReason(pauseReasonSyncStalled, repoName),
		buildSyncStalledDetail(repoDirpath, since, s.describeStallCause(), changes))
}

// describeStallCause says what the server can see of why passes have stopped.
func (s *Server) describeStallCause() string {
	for _, loopName := range []string{writeableCopyReconcileLoopName, writeableCopySweepLoopName} {
		if health, found := s.loopHealth.Load(loopName); found && health != "running" {
			return fmt.Sprintf("The server's `%s` loop has %v, and only a server restart brings it back.", loopName, health)
		}
	}
	s.syncPassesMu.Lock()
	running := s.runningSyncPass
	s.syncPassesMu.Unlock()
	if running.repoName != "" {
		return fmt.Sprintf("The sync loop handles one writeable copy at a time, and it has been busy with `%s` since %s. "+
			"A git command or a commit hook that never finishes there is the usual cause.",
			running.repoName, running.startedAt.UTC().Format(time.RFC3339))
	}
	return "The server cannot see why: the sync loop is running and is not busy. `agenc server logs` may say more."
}

func buildSyncStalledDetail(repoDirpath string, since time.Time, cause string, changes []pendingChange) string {
	var sb strings.Builder
	sb.WriteString("# The sync loop has stopped visiting this writeable copy\n\n")
	sb.WriteString(fmt.Sprintf("**Path:** %s\n\n", repoDirpath))
	sb.WriteString(fmt.Sprintf("**No sync pass since:** %s\n\n", since.UTC().Format(time.RFC3339)))
	sb.WriteString("The copy holds uncommitted work, and nothing is committing it.\n\n")
	sb.WriteString(cause + "\n\n")
	writePendingFileList(&sb, changes)
	sb.WriteString("## How to resolve\n\n")
	sb.WriteString("Restart the server: run `agenc server stop`, then `agenc server start`. If the same thing happens again, " +
		"run `git fetch` and the commit hooks by hand, in the copy the loop was busy with, to find what hangs.\n\n")
	sb.WriteString(pauseResolutionNote(pauseReasonSyncStalled))
	return sb.String()
}
