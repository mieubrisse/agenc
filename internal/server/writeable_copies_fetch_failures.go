package server

import (
	"fmt"
	"strings"
	"time"
)

// fetchFailureGrace is how long a writeable copy's fetch may keep failing
// before the user is told.
//
// A single failure means nothing: this server runs on laptops that lose their
// network for a commute or a meeting. But every push follows a fetch, so while
// fetches fail nothing leaves this machine and nothing arrives, and a clean
// copy would go on reading "ok" against a remote it can no longer see. Two
// hours outlasts an ordinary offline spell and still reports a broken remote
// the same day.
const fetchFailureGrace = 2 * time.Hour

// fetchFailureMaxGap is the longest silence between two failed fetches that
// still counts as one run of failures. A tick that stops before the fetch says
// nothing about the remote, so two blips hours apart, with only such ticks
// between them, are not hours of failing. It has to outlast a fetch that hangs
// until gitOperationTimeout plus the wait for the next sweep, or an outage that
// makes fetches hang would never add up to fetchFailureGrace.
const fetchFailureMaxGap = 30 * time.Minute

// fetchFailureRun is an unbroken run of failed fetches. The times are compared
// with their monotonic reading, which stands still while a Mac sleeps, so a
// night with the lid shut does not count towards fetchFailureGrace.
type fetchFailureRun struct {
	since time.Time
	last  time.Time
}

// extendFetchFailureRun adds a failure at now to run, or starts a new run. The
// zero run is "none so far".
func extendFetchFailureRun(run fetchFailureRun, now time.Time) fetchFailureRun {
	if run.since.IsZero() || now.Sub(run.last) > fetchFailureMaxGap {
		run.since = now
	}
	run.last = now
	return run
}

// reportFetchFailure notes one failed fetch, and notifies once the run has
// outlasted fetchFailureGrace.
func (s *Server) reportFetchFailure(gc GitCommander, repoName, repoDirpath string, fetchErr error) error {
	s.fetchFailuresMu.Lock()
	if s.fetchFailures == nil {
		s.fetchFailures = map[string]fetchFailureRun{}
	}
	run := extendFetchFailureRun(s.fetchFailures[repoName], time.Now())
	s.fetchFailures[repoName] = run
	s.fetchFailuresMu.Unlock()

	if run.last.Sub(run.since) < fetchFailureGrace {
		return nil
	}
	return s.recordWriteableCopyFailure(gc, repoName, repoDirpath, pauseReasonFetchFailing,
		titleForPauseReason(pauseReasonFetchFailing, repoName),
		buildFetchFailingDetail(repoDirpath, run.since, fetchErr))
}

func (s *Server) forgetFetchFailures(repoName string) {
	s.fetchFailuresMu.Lock()
	defer s.fetchFailuresMu.Unlock()
	delete(s.fetchFailures, repoName)
}

func buildFetchFailingDetail(repoDirpath string, since time.Time, fetchErr error) string {
	var sb strings.Builder
	sb.WriteString("# This writeable copy cannot reach its remote\n\n")
	sb.WriteString(fmt.Sprintf("**Path:** %s\n\n", repoDirpath))
	sb.WriteString(fmt.Sprintf("**Failing since:** %s\n\n", since.UTC().Format(time.RFC3339)))
	sb.WriteString("Every `git fetch` has failed since then, so nothing has been pushed from this copy and no change made elsewhere has reached it.\n\n")
	// %#s is stacktrace's one-line form: git's output without the Go trace.
	sb.WriteString("## What git said\n\n```\n" + trimGitOutputTail(fmt.Sprintf("%#s", fetchErr)) + "\n```\n\n")
	sb.WriteString("## How to resolve\n\n")
	sb.WriteString(fmt.Sprintf("If this machine has simply been offline, nothing: it clears once the network is back. Otherwise run `git -C %s fetch origin` and fix what it reports. "+
		"Expired credentials, and a remote that was moved, renamed or deleted, are the usual causes.\n\n", repoDirpath))
	sb.WriteString(pauseResolutionNote(pauseReasonFetchFailing))
	return sb.String()
}
