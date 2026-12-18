package mission

import (
	"context"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/mattn/go-isatty"
	"github.com/mieubrisse/stacktrace"

	"github.com/odyssey/agenc/internal/config"
)

const (
	// gitOperationTimeout defines the maximum duration for any single git operation.
	// This prevents indefinite hangs on network failures.
	gitOperationTimeout = 30 * time.Second

	// copyOperationTimeout caps each copy-tool invocation when copying a repo
	// or agent directory into a mission. Sized for a multi-gigabyte rsync
	// fallback copy — far above the git timeout, mirroring the server's
	// clone-scale git timeout — while still preventing an indefinite hang on
	// a stalled volume.
	copyOperationTimeout = 10 * time.Minute
)

// IsRepoStale reports whether the repo's last fetch is older than maxAge.
// Checks the mtime of .git/FETCH_HEAD, which git updates on every fetch.
// Returns true (stale) if the file is missing or on any error — erring on
// the side of freshness.
func IsRepoStale(repoDirpath string, maxAge time.Duration) bool {
	fetchHeadFilepath := filepath.Join(repoDirpath, ".git", "FETCH_HEAD")
	info, err := os.Stat(fetchHeadFilepath)
	if err != nil {
		return true
	}
	return time.Since(info.ModTime()) > maxAge
}

// ForceUpdateRepo fetches from origin and resets the local default branch to
// match the remote. This ensures the repo library clone is up-to-date before
// copying into a mission's agent directory.
func ForceUpdateRepo(repoDirpath string) error {
	ctx, cancel := context.WithTimeout(context.Background(), gitOperationTimeout)
	defer cancel()

	fetchCmd := exec.CommandContext(ctx, "git", "fetch", "origin", "--tags")
	fetchCmd.Dir = repoDirpath
	if output, err := fetchCmd.CombinedOutput(); err != nil {
		return stacktrace.Propagate(err, "git fetch failed: %s", strings.TrimSpace(string(output)))
	}

	defaultBranch, err := GetDefaultBranch(repoDirpath)
	if err != nil {
		return stacktrace.Propagate(err, "failed to determine default branch")
	}

	remoteRef := "origin/" + defaultBranch
	resetCmd := exec.CommandContext(ctx, "git", "reset", "--hard", remoteRef)
	resetCmd.Dir = repoDirpath
	if output, err := resetCmd.CombinedOutput(); err != nil {
		return stacktrace.Propagate(err, "git reset failed: %s", strings.TrimSpace(string(output)))
	}

	return nil
}

// GetHEAD returns the current HEAD commit SHA for a repository.
// Returns an empty string and an error if the repo has no commits or is invalid.
func GetHEAD(repoDirpath string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), gitOperationTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, "git", "rev-parse", "HEAD")
	cmd.Dir = repoDirpath
	output, err := cmd.Output()
	if err != nil {
		return "", stacktrace.Propagate(err, "failed to get HEAD for '%s'", repoDirpath)
	}
	return strings.TrimSpace(string(output)), nil
}

// GetDefaultBranch returns the default branch name for a repository by reading
// origin/HEAD. Returns just the branch name (e.g. "main", "master").
func GetDefaultBranch(repoDirpath string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), gitOperationTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, "git", "symbolic-ref", "refs/remotes/origin/HEAD")
	cmd.Dir = repoDirpath
	output, err := cmd.Output()
	if err != nil {
		return "", stacktrace.NewError("failed to determine default branch in '%s' (origin/HEAD not set)", repoDirpath)
	}
	ref := strings.TrimSpace(string(output))
	return strings.TrimPrefix(ref, "refs/remotes/origin/"), nil
}

// ValidateGitRepo checks that the given directory is a Git repository
// whose default branch (per origin/HEAD) exists locally.
func ValidateGitRepo(repoDirpath string) error {
	ctx, cancel := context.WithTimeout(context.Background(), gitOperationTimeout)
	defer cancel()

	// Check it's a git repo
	cmd := exec.CommandContext(ctx, "git", "rev-parse", "--git-dir")
	cmd.Dir = repoDirpath
	if output, err := cmd.CombinedOutput(); err != nil {
		return stacktrace.NewError("'%s' is not a git repository: %s", repoDirpath, strings.TrimSpace(string(output)))
	}

	// Determine the default branch from origin/HEAD
	defaultBranch, err := GetDefaultBranch(repoDirpath)
	if err != nil {
		return stacktrace.Propagate(err, "cannot determine default branch for '%s'", repoDirpath)
	}

	// Check that the default branch exists locally
	cmd = exec.CommandContext(ctx, "git", "rev-parse", "--verify", defaultBranch)
	cmd.Dir = repoDirpath
	if output, err := cmd.CombinedOutput(); err != nil {
		return stacktrace.NewError("repository '%s' has no '%s' branch: %s", repoDirpath, defaultBranch, strings.TrimSpace(string(output)))
	}

	return nil
}

// copyDirContents copies everything inside srcDirpath into dstDirpath, which
// must already exist and must not be nested inside srcDirpath. The destination
// receives a full, independent copy — including dotfiles, symlinks (copied as
// symlinks, never followed), modes and mtimes.
//
// On macOS this runs /bin/cp -c -p -R, which uses clonefile(2) to make each
// file a copy-on-write clone of its source. A clone is a complete, independent
// file: writing to either side breaks sharing for the affected blocks only, so
// the two copies can never alias each other. What it buys is that the copy is
// near-instant and initially costs no additional disk. Two details of that
// invocation are load-bearing:
//
//   - /bin/cp, not a PATH lookup: GNU coreutils cp (commonly ahead on PATH via
//     Homebrew's gnubin) rejects -c, which would silently disable cloning on
//     every copy forever.
//   - -p: when the destination cannot clone (non-APFS filesystem, cross-volume
//     target), cp degrades per-file to a plain copyfile(2) copy and still
//     exits 0 — the rsync fallback below never sees this case. Without -p that
//     degraded copy would arrive with fresh mtimes and default modes. -p also
//     applies the source root's own mode to the destination root, matching
//     what rsync -a does.
//
// On any cp error, this falls back to the `rsync -a` that AgenC has always
// used — logging the cp failure first — so mission creation is never blocked by
// cloning being unavailable. A partial cp tree is safe to repair with rsync:
// its size+mtime quick-check either skips a file cp completed or re-copies it,
// and re-copying is wasted work, not corruption.
//
// Known cp/rsync divergences accepted here (no occurrences in any AgenC copy
// source today, and none producible by a git checkout): cp skips Unix sockets
// while still exiting 0 where rsync recreates them; cp preserves xattrs and
// BSD file flags where rsync strips them; and cp refuses to carry
// setuid/setgid on regular files (a clonefile security property) where rsync
// preserves them.
func copyDirContents(logger *log.Logger, srcDirpath string, dstDirpath string) error {
	// Trailing slashes make both tools copy the CONTENTS of src into dst,
	// rather than nesting src as a subdirectory of dst.
	srcPath := srcDirpath + "/"
	dstPath := dstDirpath + "/"

	if runtime.GOOS == "darwin" {
		cloneCtx, cloneCancel := context.WithTimeout(context.Background(), copyOperationTimeout)
		defer cloneCancel()
		cloneCmd := exec.CommandContext(cloneCtx, "/bin/cp", "-c", "-p", "-R", srcPath, dstPath)
		cloneOutput, cloneErr := cloneCmd.CombinedOutput()
		if cloneErr == nil {
			return nil
		}
		logger.Printf("Warning: clone-based copy of '%s' failed, falling back to rsync: %v: %s",
			srcDirpath, cloneErr, strings.TrimSpace(string(cloneOutput)))
	}

	rsyncCtx, rsyncCancel := context.WithTimeout(context.Background(), copyOperationTimeout)
	defer rsyncCancel()
	rsyncCmd := exec.CommandContext(rsyncCtx, "rsync", "-a", srcPath, dstPath)
	output, err := rsyncCmd.CombinedOutput()
	if err != nil {
		return stacktrace.Propagate(err, "rsync failed: %s", strings.TrimSpace(string(output)))
	}
	return nil
}

// CopyRepo copies an entire git repository from srcRepoDirpath to
// dstRepoDirpath. The destination receives a full independent copy including
// the .git/ directory.
func CopyRepo(logger *log.Logger, srcRepoDirpath string, dstRepoDirpath string) error {
	if err := os.MkdirAll(dstRepoDirpath, 0755); err != nil {
		return stacktrace.Propagate(err, "failed to create directory '%s'", dstRepoDirpath)
	}

	if err := copyDirContents(logger, srcRepoDirpath, dstRepoDirpath); err != nil {
		return stacktrace.Propagate(err, "failed to copy repo")
	}
	return nil
}

// CopyAgentDir copies an entire agent directory from srcAgentDirpath to
// dstAgentDirpath. If the source directory does not exist, this is a no-op
// (empty agent directory = nothing to copy).
func CopyAgentDir(logger *log.Logger, srcAgentDirpath string, dstAgentDirpath string) error {
	if _, err := os.Stat(srcAgentDirpath); os.IsNotExist(err) {
		return nil
	}

	if err := os.MkdirAll(dstAgentDirpath, 0755); err != nil {
		return stacktrace.Propagate(err, "failed to create directory '%s'", dstAgentDirpath)
	}

	if err := copyDirContents(logger, srcAgentDirpath, dstAgentDirpath); err != nil {
		return stacktrace.Propagate(err, "failed to copy agent directory")
	}
	return nil
}

// githubSSHRegex matches git@github.com:owner/repo or git@github.com:owner/repo.git
var githubSSHRegex = regexp.MustCompile(`^git@github\.com:([^/]+)/([^/]+?)(?:\.git)?$`)

// githubHTTPSRegex matches https://github.com/owner/repo or https://github.com/owner/repo.git
var githubHTTPSRegex = regexp.MustCompile(`^https://github\.com/([^/]+)/([^/]+?)(?:\.git)?$`)

// githubSSHProtoRegex matches ssh://git@github.com/owner/repo or ssh://git@github.com/owner/repo.git
var githubSSHProtoRegex = regexp.MustCompile(`^ssh://git@github\.com/([^/]+)/([^/]+?)(?:\.git)?$`)

// ParseGitHubRemoteURL parses a GitHub remote URL (SSH or HTTPS) into
// "github.com/owner/repo" format.
func ParseGitHubRemoteURL(remoteURL string) (string, error) {
	remoteURL = strings.TrimSpace(remoteURL)

	for _, re := range []*regexp.Regexp{githubSSHRegex, githubHTTPSRegex, githubSSHProtoRegex} {
		if m := re.FindStringSubmatch(remoteURL); m != nil {
			if err := validateOwnerAndRepo(m[1], m[2]); err != nil {
				return "", stacktrace.NewError("remote URL '%s' does not name a GitHub repository: %v", remoteURL, err)
			}
			return fmt.Sprintf("github.com/%s/%s", m[1], m[2]), nil
		}
	}

	return "", stacktrace.NewError("remote URL '%s' is not a GitHub URL; only GitHub repositories are supported", remoteURL)
}

// ExtractGitHubRepoName reads the origin remote URL from the given git repo
// and parses it into "github.com/owner/repo" format.
// Errors if origin is not a GitHub URL.
func ExtractGitHubRepoName(repoDirpath string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), gitOperationTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, "git", "remote", "get-url", "origin")
	cmd.Dir = repoDirpath
	output, err := cmd.Output()
	if err != nil {
		return "", stacktrace.Propagate(err, "failed to read origin remote URL from '%s'", repoDirpath)
	}

	return ParseGitHubRemoteURL(strings.TrimSpace(string(output)))
}

// cloneWaitDelay bounds how long Run waits, once git has been killed, for a
// non-*os.File output writer's copy to finish. With such a writer (the
// server's log buffer) exec copies through a pipe, and a helper git started
// can hold that pipe open after git itself is gone. An *os.File writer is
// handed to git directly, so there is no pipe to wait on and this only bounds
// the wait for the kill to take effect.
const cloneWaitDelay = 2 * time.Second

// stdinIsTerminal reports whether this process's stdin is a terminal. A
// variable so tests can fix the answer.
var stdinIsTerminal = func() bool { return isTerminalFile(os.Stdin) }

// isTerminalFile reports whether f is a terminal.
func isTerminalFile(f *os.File) bool {
	return isatty.IsTerminal(f.Fd())
}

// cloneInOwnProcessGroup decides whether git clone runs in a process group of
// its own. A person at a terminal needs git in the foreground group: git reads
// credential, ssh host-key and passphrase prompts from /dev/tty, and a
// background group gets SIGTTIN instead, so the clone would hang until its
// timeout; and Ctrl-C reaches only the foreground group. Without a terminal
// (Rex exec, the server) nothing can prompt, and an own group lets a cancel
// kill git's helpers too, so none outlives the caller.
func cloneInOwnProcessGroup(stdinIsTerminal bool) bool {
	return !stdinIsTerminal
}

// EnsureRepoClone clones the repo into $AGENC_DIRPATH/repos/ if not already
// present. Uses the provided cloneURL for the clone. Returns the clone
// directory path.
//
// The clone goes through CloneIntoPlace, so the final path only ever holds a
// complete clone and cancelling ctx stops the clone. git's stdout goes to this
// process's stderr, so clone progress never reaches machine-readable stdout.
// The clone is also bounded by gitOperationTimeout.
func EnsureRepoClone(ctx context.Context, agencDirpath string, repoName string, cloneURL string) (string, error) {
	cloneDirpath, err := LibraryRepoDirpath(agencDirpath, repoName)
	if err != nil {
		return "", err
	}

	// If already cloned, return immediately
	if _, err := os.Stat(cloneDirpath); err == nil {
		return cloneDirpath, nil
	}

	if err := CloneIntoPlace(ctx, cloneDirpath, cloneURL, gitOperationTimeout, os.Stderr); err != nil {
		return "", err
	}
	return cloneDirpath, nil
}

// CloneIntoPlace clones cloneURL so that it ends up at cloneDirpath, which only
// ever holds a complete clone: git clones into a temporary sibling directory
// (named ".<leaf>.clone-<random>", which the repo-library walkers skip), and
// that is renamed into place only after git succeeds. If a concurrent clone
// puts cloneDirpath in place first, this one deletes its copy and returns nil.
// On any failure the temporary directory is removed.
//
// git's stdout and stderr both go to output. The clone stops when ctx is done
// or timeout passes. Without a terminal, git runs in its own process group and
// the whole group is killed (see cloneInOwnProcessGroup).
func CloneIntoPlace(ctx context.Context, cloneDirpath string, cloneURL string, timeout time.Duration, output io.Writer) error {
	parentDirpath := filepath.Dir(cloneDirpath)
	if err := os.MkdirAll(parentDirpath, 0755); err != nil {
		return stacktrace.Propagate(err, "failed to create directory '%s'", parentDirpath)
	}

	tempDirpath, err := os.MkdirTemp(parentDirpath, "."+filepath.Base(cloneDirpath)+".clone-")
	if err != nil {
		return stacktrace.Propagate(err, "failed to create a temporary clone directory in '%s'", parentDirpath)
	}
	// Removes the temporary directory on every path that does not rename it
	// into place; after a successful rename it no longer exists.
	defer func() { _ = os.RemoveAll(tempDirpath) }()
	// MkdirTemp makes the directory 0700; it becomes the library repo's root,
	// whose mode is copied into missions, so give it an ordinary mode.
	if err := os.Chmod(tempDirpath, 0755); err != nil {
		return stacktrace.Propagate(err, "failed to set the mode of '%s'", tempDirpath)
	}

	cloneCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	// "--" ends git's options, so a cloneURL beginning with "-" (for example
	// "--upload-pack=<cmd>") is taken as a repository, never as an option.
	gitCmd := exec.CommandContext(cloneCtx, "git", "clone", "--", cloneURL, tempDirpath)
	gitCmd.Stdout = output
	gitCmd.Stderr = output
	if cloneInOwnProcessGroup(stdinIsTerminal()) {
		// AgenC builds for darwin and linux only (.goreleaser.yaml).
		gitCmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		gitCmd.Cancel = func() error { return syscall.Kill(-gitCmd.Process.Pid, syscall.SIGKILL) }
	}
	gitCmd.WaitDelay = cloneWaitDelay
	if err := gitCmd.Run(); err != nil {
		if ctxErr := cloneCtx.Err(); ctxErr != nil {
			return stacktrace.Propagate(ctxErr, "clone of '%s' stopped: %v", cloneURL, err)
		}
		return stacktrace.Propagate(err, "failed to clone '%s'", cloneURL)
	}

	// A concurrent clone may have finished first; keep its copy.
	if _, err := os.Stat(cloneDirpath); err == nil {
		return nil
	}
	if err := os.Rename(tempDirpath, cloneDirpath); err != nil {
		if _, statErr := os.Stat(cloneDirpath); statErr == nil {
			return nil
		}
		return stacktrace.Propagate(err, "failed to move the clone of '%s' into place", cloneURL)
	}
	return nil
}

// ParseRepoReference parses a repository reference in the format "owner/repo",
// "github.com/owner/repo", or a full GitHub URL (SSH or HTTPS) into the
// canonical repo name and a clone URL. If the host is omitted, github.com is
// assumed. Extra path segments after owner/repo in a URL are ignored.
//
// If defaultOwner is non-empty and ref is a bare repo name (no slashes),
// it expands "repo" to "defaultOwner/repo" before parsing.
//
// The clone URL protocol is determined as follows:
//   - If an SSH URL is provided (git@github.com:... or ssh://...), returns SSH clone URL
//   - If an HTTPS URL is provided, returns HTTPS clone URL
//   - If just "owner/repo" is provided, uses preferSSH to decide (true = SSH, false = HTTPS)
func ParseRepoReference(ref string, preferSSH bool, defaultOwner string) (repoName string, cloneURL string, err error) {
	originalRef := ref
	invalidName := func(nameErr error) error {
		return stacktrace.NewError("invalid repo reference '%s': %v", originalRef, nameErr)
	}

	// Expand shorthand if it's a single word and defaultOwner is set
	if defaultOwner != "" && !strings.Contains(ref, "/") {
		ref = defaultOwner + "/" + ref
	}
	// Check for SSH URL formats first
	for _, re := range []*regexp.Regexp{githubSSHRegex, githubSSHProtoRegex} {
		if m := re.FindStringSubmatch(ref); m != nil {
			owner, repo := m[1], m[2]
			if err := validateOwnerAndRepo(owner, repo); err != nil {
				return "", "", invalidName(err)
			}
			repoName = fmt.Sprintf("github.com/%s/%s", owner, repo)
			cloneURL = fmt.Sprintf("git@github.com:%s/%s.git", owner, repo)
			return repoName, cloneURL, nil
		}
	}

	// Check for HTTPS URL format
	const githubURLPrefix = "https://github.com/"
	if strings.HasPrefix(ref, githubURLPrefix) {
		ref = strings.TrimPrefix(ref, "https://")
		// Strip trailing slash and any .git suffix before splitting
		ref = strings.TrimRight(ref, "/")
		ref = strings.TrimSuffix(ref, ".git")
		// Keep only github.com/owner/repo (first 3 segments)
		segments := strings.SplitN(ref, "/", 4)
		if len(segments) >= 3 {
			owner, repo := segments[1], segments[2]
			if err := validateOwnerAndRepo(owner, repo); err != nil {
				return "", "", invalidName(err)
			}
			repoName = fmt.Sprintf("github.com/%s/%s", owner, repo)
			cloneURL = fmt.Sprintf("https://github.com/%s/%s.git", owner, repo)
			return repoName, cloneURL, nil
		}
	}

	// Handle shorthand formats: "owner/repo" or "github.com/owner/repo"
	parts := strings.Split(ref, "/")

	var owner, repo string
	switch len(parts) {
	case 2:
		// owner/repo → github.com/owner/repo
		owner, repo = parts[0], parts[1]
	case 3:
		// github.com/owner/repo
		if parts[0] != "github.com" {
			return "", "", stacktrace.NewError("unsupported host '%s'; only github.com is supported", parts[0])
		}
		owner, repo = parts[1], parts[2]
	default:
		return "", "", stacktrace.NewError("invalid repo reference '%s'; expected 'owner/repo', 'github.com/owner/repo', or a GitHub URL", ref)
	}

	if err := validateOwnerAndRepo(owner, repo); err != nil {
		return "", "", invalidName(err)
	}

	repoName = fmt.Sprintf("github.com/%s/%s", owner, repo)
	if preferSSH {
		cloneURL = fmt.Sprintf("git@github.com:%s/%s.git", owner, repo)
	} else {
		cloneURL = fmt.Sprintf("https://github.com/%s/%s.git", owner, repo)
	}
	return repoName, cloneURL, nil
}

// gitHubNameRegex matches the characters GitHub allows in an owner or repo
// name: ASCII letters, digits, '-', '_' and '.'.
var gitHubNameRegex = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

// validateGitHubName reports whether name, the kind component ("owner", "repo"
// or "host") of a repo name, is safe to use as one path segment of the repo
// library and as part of a clone URL. Beyond GitHub's character set it rejects
// "." and "..", which would move the library path, and a leading '-', which git
// could read as an option. A leading '.' is otherwise valid (".github").
func validateGitHubName(kind string, name string) error {
	if name == "." || name == ".." || strings.HasPrefix(name, "-") || !gitHubNameRegex.MatchString(name) {
		return fmt.Errorf("%s '%s' is not a valid GitHub name", kind, name)
	}
	return nil
}

// validateOwnerAndRepo applies validateGitHubName to both components of a
// GitHub repository, owner first.
func validateOwnerAndRepo(owner string, repo string) error {
	if err := validateGitHubName("owner", owner); err != nil {
		return err
	}
	return validateGitHubName("repo", repo)
}

// ValidateRepoName checks that repoName is a canonical library repo name,
// "<host>/<owner>/<repo>", whose every component passes validateGitHubName.
// Use it on any repo name that arrives from outside the process (a request
// path or body) before building a path from it.
func ValidateRepoName(repoName string) error {
	parts := strings.Split(repoName, "/")
	if len(parts) != 3 {
		return stacktrace.NewError("invalid repo name '%s'; expected 'host/owner/repo'", repoName)
	}
	for i, kind := range []string{"host", "owner", "repo"} {
		if err := validateGitHubName(kind, parts[i]); err != nil {
			return stacktrace.NewError("invalid repo name '%s': %v", repoName, err)
		}
	}
	return nil
}

// LibraryRepoDirpath returns the repo library path for repoName after checking
// that the name is valid (ValidateRepoName) and that the cleaned path lies
// inside the library root. Filesystem operations on a library repo whose name
// came from input go through this rather than config.GetRepoDirpath.
func LibraryRepoDirpath(agencDirpath string, repoName string) (string, error) {
	if err := ValidateRepoName(repoName); err != nil {
		return "", err
	}
	reposDirpath := filepath.Clean(config.GetReposDirpath(agencDirpath))
	repoDirpath := filepath.Clean(config.GetRepoDirpath(agencDirpath, repoName))
	if !strings.HasPrefix(repoDirpath, reposDirpath+string(os.PathSeparator)) {
		return "", stacktrace.NewError("repo name '%s' resolves outside the repo library '%s'", repoName, reposDirpath)
	}
	return repoDirpath, nil
}

// ResolveRepoCloneDirpath returns the agenc-owned clone path for a
// git repo value (stored in the git_repo DB column). Handles both
// old-format (absolute path) and new-format (github.com/owner/repo) values.
func ResolveRepoCloneDirpath(agencDirpath string, gitRepo string) string {
	if strings.HasPrefix(gitRepo, "/") {
		return gitRepo // old format: raw filesystem path
	}
	return config.GetRepoDirpath(agencDirpath, gitRepo) // new format: repo name
}

// DetectPreferredProtocol examines existing repos in $AGENC_DIRPATH/repos/ to infer
// the user's preferred clone protocol. Returns true if SSH should be preferred,
// false for HTTPS. If no repos exist or protocols are mixed, defaults to false
// (HTTPS).
func DetectPreferredProtocol(agencDirpath string) bool {
	reposDirpath := config.GetReposDirpath(agencDirpath)

	var sshCount, httpsCount int

	// Walk three levels: host/owner/repo
	hosts, err := os.ReadDir(reposDirpath)
	if err != nil {
		return false // No repos dir, default to HTTPS
	}

	for _, host := range hosts {
		if !host.IsDir() {
			continue
		}
		owners, _ := os.ReadDir(filepath.Join(reposDirpath, host.Name()))
		for _, owner := range owners {
			if !owner.IsDir() {
				continue
			}
			repos, _ := os.ReadDir(filepath.Join(reposDirpath, host.Name(), owner.Name()))
			for _, repo := range repos {
				if !repo.IsDir() || !config.IsLibraryRepoDirname(repo.Name()) {
					continue
				}
				repoDirpath := filepath.Join(reposDirpath, host.Name(), owner.Name(), repo.Name())
				protocol := detectRepoProtocol(repoDirpath)
				switch protocol {
				case "ssh":
					sshCount++
				case "https":
					httpsCount++
				}
			}
		}
	}

	// If user has any SSH repos, prefer SSH (they've explicitly set it up)
	// This is more user-friendly than requiring all repos to be SSH
	return sshCount > 0 && httpsCount == 0
}

// detectRepoProtocol reads the origin remote URL from a git repo and returns
// "ssh", "https", or "" if it cannot be determined.
func detectRepoProtocol(repoDirpath string) string {
	ctx, cancel := context.WithTimeout(context.Background(), gitOperationTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, "git", "remote", "get-url", "origin")
	cmd.Dir = repoDirpath
	output, err := cmd.Output()
	if err != nil {
		return ""
	}

	url := strings.TrimSpace(string(output))
	if githubSSHRegex.MatchString(url) || githubSSHProtoRegex.MatchString(url) {
		return "ssh"
	}
	if githubHTTPSRegex.MatchString(url) {
		return "https"
	}
	return ""
}
