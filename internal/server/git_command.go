package server

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/mieubrisse/stacktrace"
)

func pathExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// gitOperationTimeout caps any single git invocation. Long-running operations
// (clone of a giant repo, slow network) will be cancelled.
const gitOperationTimeout = 10 * time.Minute

// gitOutputWaitDelay is how long to wait for the end of git's output once git
// itself has exited or been killed. Whatever git wrote is already in the pipe
// by then; only a process it left running can keep the pipe open.
const gitOutputWaitDelay = 2 * time.Second

// GitCommander is a narrow interface over git invocations used by the
// writeable-copy reconcile worker. The interface allows the tick state
// machine to be unit-tested with a fake implementation.
type GitCommander interface {
	// Status reports whether the working tree is clean and lists files in a
	// conflicted state (UU/AA/etc.). A clean tree returns (true, nil, nil).
	Status(repoDirpath string) (clean bool, conflicted []string, err error)
	// HEAD returns the current HEAD commit SHA.
	HEAD(repoDirpath string) (string, error)
	// DefaultBranch returns the name of the default branch from origin/HEAD.
	DefaultBranch(repoDirpath string) (string, error)
	// CurrentBranch returns the currently checked-out branch name. Returns an
	// empty string when in detached-HEAD state.
	CurrentBranch(repoDirpath string) (string, error)
	// OriginURL returns the configured URL for the "origin" remote.
	OriginURL(repoDirpath string) (string, error)
	// Fetch fetches from origin.
	Fetch(repoDirpath string) error
	// PendingChanges lists the working-tree paths whose content `git add -A`
	// would write into the repo — new and modified files, honouring
	// .gitignore — each with its size on disk. Deletions are left out: they
	// add nothing to history.
	PendingChanges(repoDirpath string) ([]pendingChange, error)
	// AddAll stages every change in the working tree.
	AddAll(repoDirpath string) error
	// Commit creates a commit with the given message. Returns nil if there is
	// nothing to commit (the caller should call Status first to decide).
	Commit(repoDirpath, message string) error
	// PullRebaseAutostash runs `git pull --rebase --autostash`. Returns the
	// list of conflicted files if the rebase failed; an empty list with a nil
	// error means success.
	PullRebaseAutostash(repoDirpath string) (conflicted []string, err error)
	// RebaseAbort aborts any rebase in progress.
	RebaseAbort(repoDirpath string) error
	// MergeFFOnly fast-forwards the current branch to the named ref. Fails
	// with a non-FF error when fast-forward is not possible.
	MergeFFOnly(repoDirpath, ref string) error
	// Push pushes the current branch to origin. On failure the returned
	// pushResult classifies why and carries git's own output, which the
	// reconcile logic uses both to decide whether a retry could help and to
	// record what actually happened in the pause it posts.
	Push(repoDirpath string) (pushResult, error)
	// Clone clones url into dir.
	Clone(url, dir string) error
	// IsRebaseInProgress reports whether a rebase is mid-flight (.git/rebase-* exists).
	IsRebaseInProgress(repoDirpath string) bool
	// IsMergeInProgress reports whether a merge is mid-flight (.git/MERGE_HEAD exists).
	IsMergeInProgress(repoDirpath string) bool
	// IndexLockExists reports whether .git/index.lock exists (some other git
	// command is holding the lock).
	IndexLockExists(repoDirpath string) bool
	// RevParse resolves a ref (e.g. "HEAD", "origin/main") to a SHA.
	RevParse(repoDirpath, ref string) (string, error)
	// MergeBase returns the merge-base SHA of two refs.
	MergeBase(repoDirpath, a, b string) (string, error)
}

// pushResult captures the disposition of a push attempt.
type pushResult struct {
	// Rejected means the remote refused to update the ref. Why it refused is
	// deliberately not split out, because the reason git gives is not a safe
	// basis for deciding whether to try again. A ref-lock collision
	// ("cannot lock ref", "failed to update ref") and a genuine
	// non-fast-forward are both refusals, and only a fetch can tell which
	// state the remote is actually in — see pushWithRejectionRetry.
	Rejected bool
	// AuthFailure is kept separate because no retry or fetch can clear it; it
	// is the one push failure that still pauses the loop.
	AuthFailure bool
	// Output is git's combined stdout+stderr from the failed push. Without it
	// a pause or a retry records only a guess at what went wrong, which is
	// what made the three KEV-230 incidents unattributable after the fact.
	Output string
}

// pendingChange is one path an auto-commit would add to history.
type pendingChange struct {
	// relPath is relative to the repo root, as git prints it.
	relPath string
	bytes   int64
	modTime time.Time
}

// realGit is the production GitCommander implementation backed by the git CLI.
type realGit struct {
	// timeout replaces gitOperationTimeout when set. Tests use it.
	timeout time.Duration
}

func newRealGit() GitCommander {
	return &realGit{}
}

// run runs one git command. It returns soon after the timeout even when a
// process git started, such as a commit hook, never ends: killing git alone
// would leave that process holding the output pipe, and Wait waits for the pipe.
func (g realGit) run(repoDirpath string, stdout, stderr io.Writer, args ...string) error {
	timeout := g.timeout
	if timeout == 0 {
		timeout = gitOperationTimeout
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = repoDirpath
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	// Setsid puts git and everything it starts in one new process group, which
	// Cancel can kill as a whole, and detaches it from any terminal, so a prompt
	// fails instead of waiting for an answer.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Cancel = func() error {
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	cmd.WaitDelay = gitOutputWaitDelay

	err := cmd.Run()
	if err == nil {
		return nil
	}
	if cmd.ProcessState != nil && cmd.ProcessState.Success() {
		// Git did its work. The error is about a process it left running, which
		// is a hook's own business and is left alone.
		return nil
	}
	if ctx.Err() != nil {
		return stacktrace.Propagate(err, "timed out after %v", timeout)
	}
	return err
}

func (g realGit) runGit(repoDirpath string, args ...string) (string, error) {
	var output bytes.Buffer
	if err := g.run(repoDirpath, &output, &output, args...); err != nil {
		return output.String(), stacktrace.Propagate(err, "git %s failed in '%v': %s", strings.Join(args, " "), repoDirpath, strings.TrimSpace(output.String()))
	}
	return output.String(), nil
}

func (g realGit) Status(repoDirpath string) (bool, []string, error) {
	// --no-optional-locks: `writeable-copy ls` runs this alongside the sync
	// loop, and a status that takes the index lock can fail someone's commit.
	out, err := g.runGit(repoDirpath, "--no-optional-locks", "status", "--porcelain=v1")
	if err != nil {
		return false, nil, err
	}
	if strings.TrimSpace(out) == "" {
		return true, nil, nil
	}
	var conflicted []string
	for _, line := range strings.Split(out, "\n") {
		if len(line) < 3 {
			continue
		}
		// Conflicted statuses: DD, AU, UD, UA, DU, AA, UU
		x, y := line[0], line[1]
		if (x == 'U' || y == 'U') || (x == 'A' && y == 'A') || (x == 'D' && y == 'D') {
			conflicted = append(conflicted, strings.TrimSpace(line[3:]))
		}
	}
	return false, conflicted, nil
}

func (g realGit) HEAD(repoDirpath string) (string, error) {
	out, err := g.runGit(repoDirpath, "rev-parse", "HEAD")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

func (g realGit) DefaultBranch(repoDirpath string) (string, error) {
	out, err := g.runGit(repoDirpath, "symbolic-ref", "refs/remotes/origin/HEAD")
	if err != nil {
		return "", stacktrace.Propagate(err, "failed to determine default branch (origin/HEAD not set)")
	}
	ref := strings.TrimSpace(out)
	return strings.TrimPrefix(ref, "refs/remotes/origin/"), nil
}

func (g realGit) CurrentBranch(repoDirpath string) (string, error) {
	out, err := g.runGit(repoDirpath, "symbolic-ref", "--short", "HEAD")
	if err != nil {
		// Detached HEAD: symbolic-ref fails. Treat as empty string.
		return "", nil
	}
	return strings.TrimSpace(out), nil
}

func (g realGit) OriginURL(repoDirpath string) (string, error) {
	out, err := g.runGit(repoDirpath, "remote", "get-url", "origin")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

func (g realGit) Fetch(repoDirpath string) error {
	_, err := g.runGit(repoDirpath, "fetch", "origin")
	return err
}

// PendingChanges reads `git status` with every untracked file listed
// individually rather than collapsed into its directory, which is what makes a
// directory of ten thousand generated files count as ten thousand. Renames are
// split into a deletion and an addition so that every entry carries one path.
// Sizes come from the filesystem: a path git lists that is no longer on disk is
// a deletion, or a file removed since git looked, and adds nothing. A path that
// cannot be sized for any other reason still counts as a file.
//
// Stdout only, unlike runGit: a warning git writes to stderr (an unreadable
// directory, say) would otherwise land in the middle of the NUL-separated list.
func (g realGit) PendingChanges(repoDirpath string) ([]pendingChange, error) {
	var stdout, stderr bytes.Buffer
	if err := g.run(repoDirpath, &stdout, &stderr, "--no-optional-locks", "status", "--porcelain=v1", "-z", "--untracked-files=all", "--no-renames"); err != nil {
		return nil, stacktrace.Propagate(err, "git status failed while measuring pending changes in '%v': %s", repoDirpath, strings.TrimSpace(stderr.String()))
	}
	var changes []pendingChange
	for _, entry := range strings.Split(stdout.String(), "\x00") {
		// Each entry is "XY <path>".
		if len(entry) < 4 {
			continue
		}
		relPath := entry[3:]
		info, err := os.Lstat(filepath.Join(repoDirpath, relPath))
		if os.IsNotExist(err) || errors.Is(err, syscall.ENOTDIR) {
			// ENOTDIR: a tracked dir/file whose directory has since been
			// replaced by a file. Also a deletion.
			continue
		}
		if err != nil {
			// Counted, unsized. Failing the measurement instead would stop
			// every later tick at the same entry, with nothing saying so.
			changes = append(changes, pendingChange{relPath: relPath})
			continue
		}
		changes = append(changes, pendingChange{relPath: relPath, bytes: info.Size(), modTime: info.ModTime()})
	}
	return changes, nil
}

func (g realGit) AddAll(repoDirpath string) error {
	_, err := g.runGit(repoDirpath, "add", "-A")
	return err
}

func (g realGit) Commit(repoDirpath, message string) error {
	_, err := g.runGit(repoDirpath, "commit", "-m", message)
	if err != nil {
		// "nothing to commit" is a benign case (race with another commit). Detect
		// by output content; treat as a no-op.
		if strings.Contains(err.Error(), "nothing to commit") {
			return nil
		}
		return err
	}
	return nil
}

func (g realGit) PullRebaseAutostash(repoDirpath string) ([]string, error) {
	out, err := g.runGit(repoDirpath, "pull", "--rebase", "--autostash", "origin")
	if err == nil {
		return nil, nil
	}
	// On rebase conflict, git prints conflicted paths in its output.
	conflicted := extractConflictedPathsFromGitOutput(out)
	return conflicted, err
}

func (g realGit) RebaseAbort(repoDirpath string) error {
	_, err := g.runGit(repoDirpath, "rebase", "--abort")
	return err
}

func (g realGit) MergeFFOnly(repoDirpath, ref string) error {
	_, err := g.runGit(repoDirpath, "merge", "--ff-only", ref)
	return err
}

func (g realGit) Push(repoDirpath string) (pushResult, error) {
	out, err := g.runGit(repoDirpath, "push", "origin")
	if err == nil {
		return pushResult{}, nil
	}
	return classifyPushOutput(out), err
}

// classifyPushOutput reads git's own account of a failed push, and does so as
// coarsely as it safely can.
//
// It deliberately does NOT try to tell a retryable refusal from a permanent
// one. Reading the three KEV-230 incidents against the reflog showed why: the
// last change to origin/main before each pause was this checkout's own push,
// 9 to 17 seconds earlier, so the remote was an ancestor every time and a true
// non-fast-forward was mechanically impossible. The likely text was a remote
// ref-lock collision, whose actual wording (captured from git on 2026-11-13)
// is `! [remote rejected] main -> main (failed to update ref)` — a phrase no
// reasonable reader classifies as "retry this". Deciding from the message
// would have paused the loop on all three. The decision belongs to
// pushWithRejectionRetry, which asks the remote instead of reading prose.
//
// The phrases matched here are therefore just "the remote refused the ref
// update", in every wording git is known to use for one.
//
// Authentication is checked first and kept apart: it is the one failure where
// neither a fetch nor a retry can help, and its wording ("permission denied")
// can appear inside a refusal. A rejection that says "permission denied" is
// therefore read as auth, which is the right way round to be wrong — it still
// surfaces, with git's own text in the notification.
//
// The phrases are more than the obvious ones because the obvious ones miss the
// most likely real case. GitHub's SSH authorization failure says
// `ERROR: Permission to owner/repo.git denied to user.` followed by
// `fatal: Could not read from remote repository.` — which contains neither
// "permission denied" nor "authentication", so before the first of those
// matches it fell through to the generic transient branch and was retried
// forever in silence, with no counter and no notification.
//
// The second of its lines is deliberately NOT matched. "could not read from
// remote repository" is also what git prints when the host is simply
// unreachable, and this daemon runs on a laptop that sleeps, travels and loses
// wifi — matching it would turn every network blip into an auth notification
// telling Kevin to check credentials that are fine. An unreachable remote stays
// transient here; "unreachable for N minutes running" is a different condition
// and wants its own count and its own honest label (KEV-230 follow-up).
func classifyPushOutput(out string) pushResult {
	lower := strings.ToLower(out)
	result := pushResult{Output: out}
	switch {
	case strings.Contains(lower, "authentication") || // covers "Authentication failed"
		strings.Contains(lower, "permission denied") ||
		(strings.Contains(lower, "permission to ") && strings.Contains(lower, " denied to ")) ||
		strings.Contains(lower, "invalid username or token") ||
		(strings.Contains(lower, "could not read") && strings.Contains(lower, "username")):
		result.AuthFailure = true
	case strings.Contains(lower, "rejected") ||
		strings.Contains(lower, "non-fast-forward") ||
		strings.Contains(lower, "fetch first") ||
		strings.Contains(lower, "failed to update ref") ||
		strings.Contains(lower, "cannot lock ref"):
		result.Rejected = true
	}
	return result
}

func (g realGit) Clone(url, dir string) error {
	var output bytes.Buffer
	// "--" ends git's options, so a url beginning with "-" is never one.
	if err := g.run("", &output, &output, "clone", "--", url, dir); err != nil {
		return stacktrace.Propagate(err, "git clone of '%v' into '%v' failed: %s", url, dir, strings.TrimSpace(output.String()))
	}
	return nil
}

func (realGit) IsRebaseInProgress(repoDirpath string) bool {
	for _, name := range []string{"rebase-apply", "rebase-merge"} {
		if pathExists(filepath.Join(repoDirpath, ".git", name)) {
			return true
		}
	}
	return false
}

func (realGit) IsMergeInProgress(repoDirpath string) bool {
	return pathExists(filepath.Join(repoDirpath, ".git", "MERGE_HEAD"))
}

func (realGit) IndexLockExists(repoDirpath string) bool {
	return pathExists(filepath.Join(repoDirpath, ".git", "index.lock"))
}

func (g realGit) RevParse(repoDirpath, ref string) (string, error) {
	out, err := g.runGit(repoDirpath, "rev-parse", ref)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

func (g realGit) MergeBase(repoDirpath, a, b string) (string, error) {
	out, err := g.runGit(repoDirpath, "merge-base", a, b)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

// extractConflictedPathsFromGitOutput parses CONFLICT lines from the output of
// `git pull --rebase`. Each line has the form: "CONFLICT (content): Merge conflict in <path>".
func extractConflictedPathsFromGitOutput(out string) []string {
	var paths []string
	for _, line := range strings.Split(out, "\n") {
		const marker = "Merge conflict in "
		idx := strings.Index(line, marker)
		if idx < 0 {
			continue
		}
		path := strings.TrimSpace(line[idx+len(marker):])
		if path != "" {
			paths = append(paths, path)
		}
	}
	return paths
}
