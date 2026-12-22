package server

import (
	"bytes"
	"context"
	"log"
	"strings"
	"time"

	"github.com/odyssey/agenc/internal/boundedexec"
	"github.com/odyssey/agenc/internal/config"
	"github.com/odyssey/agenc/internal/mission"
)

const (
	// postUpdateHookWarnThreshold is how long a hook runs before warnings start.
	postUpdateHookWarnThreshold = 5 * time.Minute

	// postUpdateHookWarnInterval is how often to log a warning once the
	// threshold is exceeded.
	postUpdateHookWarnInterval = 5 * time.Minute

	// repoUpdateChannelSize is the buffer size for the update request channel.
	repoUpdateChannelSize = 64
)

// Hard limits on each command the worker runs, so that one that hangs cannot
// stop the library refresh. Variables so tests can shorten them.
var (
	postUpdateHookTimeout = 30 * time.Minute
	setHeadTimeout        = gitCommandTimeout
	gcTimeout             = gitOperationTimeout
)

// repoUpdateRequest represents a request to force-update a repo library clone.
type repoUpdateRequest struct {
	repoName             string
	refreshDefaultBranch bool
	forceRunHook         bool
}

// runRepoUpdateWorker reads update requests from the channel and processes
// them sequentially. Each request force-pulls the repo and runs the
// postUpdateHook if HEAD changed (or forceRunHook is set).
func (s *Server) runRepoUpdateWorker(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case req := <-s.repoUpdateCh:
			s.processRepoUpdate(ctx, req)
		}
	}
}

// processRepoUpdate handles a single repo update request.
func (s *Server) processRepoUpdate(ctx context.Context, req repoUpdateRequest) {
	repoDirpath := config.GetRepoDirpath(s.agencDirpath, req.repoName)

	// Periodically refresh origin/HEAD so we track the remote's default branch
	if req.refreshDefaultBranch {
		if output, err := boundedexec.CombinedOutput(ctx, setHeadTimeout, repoDirpath, "git", "remote", "set-head", "origin", "--auto"); err != nil {
			s.logger.Printf("Repo update: git remote set-head failed for '%s': %v\n%s", req.repoName, err, output)
		}
	}

	// Capture HEAD before update
	headBefore, _ := mission.GetHEAD(repoDirpath)

	if err := mission.ForceUpdateRepo(repoDirpath); err != nil {
		s.logger.Printf("Repo update: failed to update '%s': %v", req.repoName, err)
		return
	}

	// Capture HEAD after update
	headAfter, _ := mission.GetHEAD(repoDirpath)

	// Run garbage collection when new objects were fetched. This keeps the
	// library repo compact — without it, loose objects accumulate indefinitely
	// because fetch+reset never triggers git's built-in auto-gc.
	headChanged := headBefore != headAfter && headAfter != ""
	if headChanged {
		if output, err := boundedexec.CombinedOutput(ctx, gcTimeout, repoDirpath, "git", "gc", "--prune=now"); err != nil {
			s.logger.Printf("Repo update: git gc failed for '%s': %v\n%s", req.repoName, err, output)
		}
	}

	// Fan out to writeable copy if one is configured for this repo and HEAD
	// changed, so the writeable copy reconciles against the new origin tip.
	if headChanged {
		s.enqueueWriteableCopyReconcile(req.repoName)
	}

	// Run hook if HEAD changed or forceRunHook is set
	if headChanged || req.forceRunHook {
		cfg, _, err := config.ReadAgencConfig(s.agencDirpath)
		if err != nil {
			s.logger.Printf("Repo update: failed to read config for hook: %v", err)
			return
		}
		rc, ok := cfg.GetRepoConfig(req.repoName)
		if ok && rc.PostUpdateHook != "" {
			if headChanged {
				s.logger.Printf("Repo update: HEAD changed for '%s' (%s -> %s), running postUpdateHook",
					req.repoName, abbreviateSHA(headBefore), abbreviateSHA(headAfter))
			} else {
				s.logger.Printf("Repo update: running postUpdateHook for '%s' (first clone)", req.repoName)
			}
			runPostUpdateHook(ctx, s.logger, req.repoName, repoDirpath, rc.PostUpdateHook)
		}
	}
}

// runPostUpdateHook executes a shell command in the repo directory. It logs
// success or failure but never returns an error — hook failures are non-fatal.
// A hook still running after postUpdateHookTimeout is ended, together with
// everything it started.
func runPostUpdateHook(ctx context.Context, logger *log.Logger, repoName string, repoDirpath string, hookCmd string) {
	// Start a goroutine to emit warnings if the hook runs too long
	done := make(chan struct{})
	go func() {
		timer := time.NewTimer(postUpdateHookWarnThreshold)
		defer timer.Stop()
		for {
			select {
			case <-done:
				return
			case <-timer.C:
				logger.Printf("Repo update: WARN postUpdateHook for '%s' has been running for >%v, still waiting...",
					repoName, postUpdateHookWarnThreshold)
				timer.Reset(postUpdateHookWarnInterval)
			}
		}
	}()

	var stderr bytes.Buffer
	err := boundedexec.Run(ctx, postUpdateHookTimeout, repoDirpath, nil, &stderr, "sh", "-c", hookCmd)
	close(done)

	if err != nil {
		logger.Printf("Repo update: postUpdateHook failed for '%s': %v\nstderr: %s",
			repoName, err, strings.TrimSpace(stderr.String()))
	} else {
		logger.Printf("Repo update: postUpdateHook succeeded for '%s'", repoName)
	}
}

// abbreviateSHA returns the first 8 characters of a git SHA, or the full
// string if shorter.
func abbreviateSHA(sha string) string {
	if len(sha) > 8 {
		return sha[:8]
	}
	return sha
}
