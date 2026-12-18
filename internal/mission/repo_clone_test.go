package mission

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/odyssey/agenc/internal/config"
)

const testCloneRepoName = "github.com/owner/repo"

// makeSourceRepo creates a git repo with one commit and returns a file:// URL
// that git can clone from.
func makeSourceRepo(t *testing.T) string {
	t.Helper()
	srcDirpath := t.TempDir()
	runGit := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = srcDirpath
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %s: %v", args, output, err)
		}
	}
	runGit("init")
	runGit("config", "user.email", "test@test.com")
	runGit("config", "user.name", "Test")
	if err := os.WriteFile(filepath.Join(srcDirpath, "file.txt"), []byte("hello"), 0644); err != nil {
		t.Fatal(err)
	}
	runGit("add", "file.txt")
	runGit("-c", "commit.gpgsign=false", "commit", "-m", "initial commit")
	return "file://" + srcDirpath
}

// installFakeGit puts a `git` shell script with the given body first on PATH
// for the rest of the test. Only the tests that call it see the fake.
func installFakeGit(t *testing.T, body string) {
	t.Helper()
	binDirpath := t.TempDir()
	script := "#!/bin/sh\n" + body + "\n"
	if err := os.WriteFile(filepath.Join(binDirpath, "git"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDirpath+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// cloneTempEntries lists the entries in dirpath that look like a temporary
// clone directory.
func cloneTempEntries(t *testing.T, dirpath string) []string {
	t.Helper()
	entries, err := os.ReadDir(dirpath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		if strings.Contains(entry.Name(), ".clone-") {
			names = append(names, entry.Name())
		}
	}
	return names
}

func TestEnsureRepoClone_ClonesAtomically(t *testing.T) {
	cloneURL := makeSourceRepo(t)
	agencDirpath := t.TempDir()
	finalDirpath := config.GetRepoDirpath(agencDirpath, testCloneRepoName)

	got, err := EnsureRepoClone(context.Background(), agencDirpath, testCloneRepoName, cloneURL)
	if err != nil {
		t.Fatalf("EnsureRepoClone: %v", err)
	}
	if got != finalDirpath {
		t.Errorf("path = %q, want %q", got, finalDirpath)
	}
	if _, err := os.Stat(filepath.Join(finalDirpath, ".git")); err != nil {
		t.Errorf("final path has no .git: %v", err)
	}
	if _, err := os.Stat(filepath.Join(finalDirpath, "file.txt")); err != nil {
		t.Errorf("final path has no checked-out file: %v", err)
	}
	if leftover := cloneTempEntries(t, filepath.Dir(finalDirpath)); len(leftover) != 0 {
		t.Errorf("temporary clone entries left behind: %v", leftover)
	}
	// The library root is copied into missions with its mode, so it must be
	// an ordinary 0755 directory, not os.MkdirTemp's 0700.
	info, err := os.Stat(finalDirpath)
	if err != nil {
		t.Fatal(err)
	}
	if mode := info.Mode().Perm(); mode != 0755 {
		t.Errorf("final path mode = %o, want 755", mode)
	}
}

func TestEnsureRepoClone_ExistingPathIsKept(t *testing.T) {
	agencDirpath := t.TempDir()
	finalDirpath := config.GetRepoDirpath(agencDirpath, testCloneRepoName)
	if err := os.MkdirAll(finalDirpath, 0755); err != nil {
		t.Fatal(err)
	}
	keepFilepath := filepath.Join(finalDirpath, "keep.txt")
	if err := os.WriteFile(keepFilepath, []byte("mine"), 0644); err != nil {
		t.Fatal(err)
	}
	markerFilepath := filepath.Join(t.TempDir(), "git-ran")
	t.Setenv("FAKE_GIT_MARKER", markerFilepath)
	installFakeGit(t, `touch "$FAKE_GIT_MARKER"; exit 1`)

	got, err := EnsureRepoClone(context.Background(), agencDirpath, testCloneRepoName, "file:///nonexistent")
	if err != nil {
		t.Fatalf("EnsureRepoClone: %v", err)
	}
	if got != finalDirpath {
		t.Errorf("path = %q, want %q", got, finalDirpath)
	}
	if data, err := os.ReadFile(keepFilepath); err != nil || string(data) != "mine" {
		t.Errorf("existing content changed: %q, %v", data, err)
	}
	if _, err := os.Stat(markerFilepath); err == nil {
		t.Error("git was run for a path that already exists")
	}
}

// A clone whose context is cancelled must stop promptly, kill git's own
// children too (a grandchild holding git's stdout would otherwise keep a
// reader waiting), and leave nothing at the final path or in a temporary
// directory.
func TestEnsureRepoClone_CancelLeavesNothing(t *testing.T) {
	agencDirpath := t.TempDir()
	finalDirpath := config.GetRepoDirpath(agencDirpath, testCloneRepoName)
	setStdinIsTerminal(t, false)
	pidFilepath := filepath.Join(t.TempDir(), "grandchild.pid")
	t.Setenv("FAKE_GIT_PIDFILE", pidFilepath)
	installFakeGit(t, `sleep 60 &
echo $! > "$FAKE_GIT_PIDFILE"
sleep 60`)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	time.AfterFunc(200*time.Millisecond, cancel)

	start := time.Now()
	_, err := EnsureRepoClone(ctx, agencDirpath, testCloneRepoName, "file:///nonexistent")
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("EnsureRepoClone succeeded after cancel")
	}
	if elapsed > 3*time.Second {
		t.Errorf("took %v after cancel, want under 3s", elapsed)
	}
	if _, statErr := os.Stat(finalDirpath); !os.IsNotExist(statErr) {
		t.Errorf("final path exists after cancel: %v", statErr)
	}
	if leftover := cloneTempEntries(t, filepath.Dir(finalDirpath)); len(leftover) != 0 {
		t.Errorf("temporary clone entries left behind: %v", leftover)
	}

	pidBytes, err := os.ReadFile(pidFilepath)
	if err != nil {
		t.Fatalf("fake git never recorded its background child: %v", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(pidBytes)))
	if err != nil {
		t.Fatalf("bad pid %q: %v", pidBytes, err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		if err := syscall.Kill(pid, 0); errors.Is(err, syscall.ESRCH) {
			break
		}
		if time.Now().After(deadline) {
			_ = syscall.Kill(pid, syscall.SIGKILL)
			t.Fatalf("git's background child %d is still alive after cancel", pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// When a concurrent clone puts the final path in place first, this clone
// gives way: it removes its own copy and returns the winner's path.
func TestEnsureRepoClone_LosesRaceCleanly(t *testing.T) {
	agencDirpath := t.TempDir()
	finalDirpath := config.GetRepoDirpath(agencDirpath, testCloneRepoName)
	t.Setenv("FAKE_GIT_FINAL", finalDirpath)
	installFakeGit(t, `for target; do :; done
mkdir -p "$FAKE_GIT_FINAL/.git" && touch "$FAKE_GIT_FINAL/winner"
mkdir -p "$target/.git" && touch "$target/loser"`)

	got, err := EnsureRepoClone(context.Background(), agencDirpath, testCloneRepoName, "file:///nonexistent")
	if err != nil {
		t.Fatalf("EnsureRepoClone: %v", err)
	}
	if got != finalDirpath {
		t.Errorf("path = %q, want %q", got, finalDirpath)
	}
	if _, err := os.Stat(filepath.Join(finalDirpath, "winner")); err != nil {
		t.Errorf("the winner's clone is not at the final path: %v", err)
	}
	if _, err := os.Stat(filepath.Join(finalDirpath, "loser")); err == nil {
		t.Error("the losing clone replaced the winner's")
	}
	if leftover := cloneTempEntries(t, filepath.Dir(finalDirpath)); len(leftover) != 0 {
		t.Errorf("temporary clone entries left behind: %v", leftover)
	}
}

// A clone that fails for a real reason reports the error and removes its
// temporary directory.
func TestEnsureRepoClone_FailureLeavesNothing(t *testing.T) {
	agencDirpath := t.TempDir()
	finalDirpath := config.GetRepoDirpath(agencDirpath, testCloneRepoName)
	missingURL := "file://" + filepath.Join(t.TempDir(), "no-such-repo")

	if _, err := EnsureRepoClone(context.Background(), agencDirpath, testCloneRepoName, missingURL); err == nil {
		t.Fatal("EnsureRepoClone succeeded for a repo that does not exist")
	}
	if _, statErr := os.Stat(finalDirpath); !os.IsNotExist(statErr) {
		t.Errorf("final path exists after a failed clone: %v", statErr)
	}
	if leftover := cloneTempEntries(t, filepath.Dir(finalDirpath)); len(leftover) != 0 {
		t.Errorf("temporary clone entries left behind: %v", leftover)
	}
}

// setStdinIsTerminal fixes what the clone code believes about stdin for the
// rest of the test, so a test does not depend on how go test was started.
func setStdinIsTerminal(t *testing.T, isTerminal bool) {
	t.Helper()
	orig := stdinIsTerminal
	stdinIsTerminal = func() bool { return isTerminal }
	t.Cleanup(func() { stdinIsTerminal = orig })
}

func TestCloneInOwnProcessGroup(t *testing.T) {
	if cloneInOwnProcessGroup(true) {
		t.Error("with a terminal on stdin, git must stay in the foreground group so it can prompt and Ctrl-C reaches it")
	}
	if !cloneInOwnProcessGroup(false) {
		t.Error("without a terminal (Rex exec, the server), git must get its own group so cancel kills its helpers")
	}
}

// A pipe is not a terminal: the server and Rex exec give agenc no tty.
func TestIsTerminalFile_Pipe(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	if isTerminalFile(r) {
		t.Error("a pipe reported as a terminal")
	}
}

// The process-group decision reaches git: with a terminal git shares this
// process's group, and without one it leads its own.
func TestEnsureRepoClone_ProcessGroupFollowsTerminal(t *testing.T) {
	for _, tc := range []struct {
		name       string
		isTerminal bool
		wantShared bool
	}{
		{"terminal", true, true},
		{"no terminal", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setStdinIsTerminal(t, tc.isTerminal)
			pgidFilepath := filepath.Join(t.TempDir(), "pgid")
			t.Setenv("FAKE_GIT_PGIDFILE", pgidFilepath)
			installFakeGit(t, `ps -o pgid= -p $$ > "$FAKE_GIT_PGIDFILE"
exit 1`)
			_, _ = EnsureRepoClone(context.Background(), t.TempDir(), testCloneRepoName, "file:///nonexistent")
			data, err := os.ReadFile(pgidFilepath)
			if err != nil {
				t.Fatalf("fake git did not record its group: %v", err)
			}
			gitPgid, err := strconv.Atoi(strings.TrimSpace(string(data)))
			if err != nil {
				t.Fatalf("bad pgid %q: %v", data, err)
			}
			if shared := gitPgid == syscall.Getpgrp(); shared != tc.wantShared {
				t.Errorf("git pgid %d, test pgid %d: shared = %v, want %v", gitPgid, syscall.Getpgrp(), shared, tc.wantShared)
			}
		})
	}
}

// CloneIntoPlace sends git's output to the writer it is given, which is how
// the server captures it for its log.
func TestCloneIntoPlace_OutputGoesToWriter(t *testing.T) {
	finalDirpath := filepath.Join(t.TempDir(), "host", "owner", "repo")
	installFakeGit(t, `echo "out-line"; echo "err-line" >&2; exit 1`)
	var buf strings.Builder
	if err := CloneIntoPlace(context.Background(), finalDirpath, "file:///nonexistent", time.Minute, &buf); err == nil {
		t.Fatal("CloneIntoPlace succeeded when git failed")
	}
	if got := buf.String(); !strings.Contains(got, "out-line") || !strings.Contains(got, "err-line") {
		t.Errorf("output = %q, want both of git's streams", got)
	}
	if leftover := cloneTempEntries(t, filepath.Dir(finalDirpath)); len(leftover) != 0 {
		t.Errorf("temporary clone entries left behind: %v", leftover)
	}
}

// An in-progress clone's temporary directory is not a repo: protocol
// detection must not count it.
func TestDetectPreferredProtocol_SkipsInProgressClones(t *testing.T) {
	// A user's url.<base>.insteadOf rewrite would change what
	// `git remote get-url` reports, so keep their git config out.
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	agencDirpath := t.TempDir()
	addRepoWithOrigin := func(relPath, origin string) {
		dirpath := filepath.Join(config.GetReposDirpath(agencDirpath), relPath)
		if err := os.MkdirAll(dirpath, 0755); err != nil {
			t.Fatal(err)
		}
		for _, args := range [][]string{{"init"}, {"remote", "add", "origin", origin}} {
			cmd := exec.Command("git", args...)
			cmd.Dir = dirpath
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("git %v: %s: %v", args, out, err)
			}
		}
	}
	addRepoWithOrigin("github.com/owner/real", "git@github.com:owner/real.git")
	addRepoWithOrigin("github.com/owner/.other.clone-1", "https://github.com/owner/other.git")
	if !DetectPreferredProtocol(agencDirpath) {
		t.Error("an in-progress HTTPS clone outvoted the only real (SSH) repo")
	}
}

// TestCloneIntoPlace_EndsOptionsBeforeURL pins that git clone receives "--"
// before the clone URL, so a URL beginning with "-" (for example
// "--upload-pack=<cmd>") is taken as a repository, never as a git option.
func TestCloneIntoPlace_EndsOptionsBeforeURL(t *testing.T) {
	argvFilepath := filepath.Join(t.TempDir(), "argv")
	t.Setenv("FAKE_GIT_ARGV", argvFilepath)
	// Records each argument on its own line, then fails so nothing is renamed.
	installFakeGit(t, `for a in "$@"; do printf '%s\n' "$a"; done > "$FAKE_GIT_ARGV"; exit 1`)

	finalDirpath := filepath.Join(t.TempDir(), "github.com", "owner", "repo")
	cloneURL := "--upload-pack=touch /tmp/pwned"
	var buf strings.Builder
	if err := CloneIntoPlace(context.Background(), finalDirpath, cloneURL, time.Minute, &buf); err == nil {
		t.Fatal("CloneIntoPlace succeeded against a fake git that fails")
	}

	raw, err := os.ReadFile(argvFilepath)
	if err != nil {
		t.Fatalf("fake git did not record its argv: %v", err)
	}
	argv := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
	if len(argv) != 4 || argv[0] != "clone" || argv[1] != "--" || argv[2] != cloneURL {
		t.Fatalf("git argv = %q, want [clone -- %q <tempdir>]", argv, cloneURL)
	}
	if !strings.HasPrefix(filepath.Base(argv[3]), ".repo.clone-") {
		t.Errorf("git clone target = %q, want the temporary sibling directory", argv[3])
	}
}

// TestEnsureRepoClone_RejectsUnsafeRepoName pins that a repo name that would
// resolve outside the repo library is refused before anything touches disk or
// runs git.
func TestEnsureRepoClone_RejectsUnsafeRepoName(t *testing.T) {
	markerFilepath := filepath.Join(t.TempDir(), "git-ran")
	t.Setenv("FAKE_GIT_MARKER", markerFilepath)
	installFakeGit(t, `touch "$FAKE_GIT_MARKER"; exit 1`)

	agencDirpath := filepath.Join(t.TempDir(), "agenc")
	for _, repoName := range []string{"github.com/../../escape", "github.com/owner/..", "../escape/x"} {
		if _, err := EnsureRepoClone(context.Background(), agencDirpath, repoName, "https://github.com/owner/repo.git"); err == nil {
			t.Errorf("EnsureRepoClone(%q) succeeded, want an error", repoName)
		}
	}
	if _, err := os.Stat(markerFilepath); err == nil {
		t.Error("git ran for an unsafe repo name")
	}
	if _, err := os.Stat(agencDirpath); err == nil {
		t.Error("EnsureRepoClone created directories for an unsafe repo name")
	}
}
