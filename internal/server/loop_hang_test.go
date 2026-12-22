package server

import (
	"context"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/odyssey/agenc/internal/config"
)

// setForTest replaces a package variable for the rest of the test.
func setForTest[T any](t *testing.T, variable *T, value T) {
	t.Helper()
	original := *variable
	*variable = value
	t.Cleanup(func() { *variable = original })
}

// newLibraryRepoForTest makes a library clone that is one commit behind its
// origin.
func newLibraryRepoForTest(t *testing.T, agencDirpath, repoName string) (repoDirpath string) {
	t.Helper()
	sourceDirpath := newRepoForTest(t)
	repoDirpath = config.GetRepoDirpath(agencDirpath, repoName)
	runGitForTest(t, sourceDirpath, "clone", "-q", sourceDirpath, repoDirpath)
	writeFileForTest(t, filepath.Join(sourceDirpath, "new.md"), "new")
	runGitForTest(t, sourceDirpath, "add", "-A")
	runGitForTest(t, sourceDirpath, "commit", "-q", "-m", "second")
	return repoDirpath
}

func TestRepoUpdateWorker_ACommandThatNeverReturnsDoesNotStopTheRefresh(t *testing.T) {
	const hungRepo, otherRepo = "github.com/example/hung", "github.com/example/other"
	realGitFilepath, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		hungGitCommand string
		hasHungHook    bool
		wantLog        string
	}{
		"git remote set-head": {hungGitCommand: "remote set-head", wantLog: "git remote set-head failed for '" + hungRepo + "'"},
		"git gc":              {hungGitCommand: "gc --prune=now", wantLog: "git gc failed for '" + hungRepo + "'"},
		"postUpdateHook":      {hasHungHook: true, wantLog: "postUpdateHook failed for '" + hungRepo + "'"},
	} {
		t.Run(name, func(t *testing.T) {
			agencDirpath := t.TempDir()
			hungDirpath := newLibraryRepoForTest(t, agencDirpath, hungRepo)
			otherDirpath := newLibraryRepoForTest(t, agencDirpath, otherRepo)
			pidFilepath := filepath.Join(t.TempDir(), "pid")
			hang := "sleep 120 & echo $! > '" + pidFilepath + "'; wait"

			cfg := &config.AgencConfig{}
			if tc.hasHungHook {
				cfg.SetRepoConfig(hungRepo, config.RepoConfig{PostUpdateHook: hang})
			}
			if err := os.MkdirAll(config.GetConfigDirpath(agencDirpath), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := config.WriteAgencConfig(agencDirpath, cfg, nil); err != nil {
				t.Fatal(err)
			}
			if tc.hungGitCommand != "" {
				installServerFakeGit(t, `if [ "$1 $2" = "`+tc.hungGitCommand+`" ] && [ "$PWD" -ef "`+hungDirpath+`" ]; then `+hang+`; fi
exec "`+realGitFilepath+`" "$@"`)
			}
			// Long enough for the real commands of the other repo.
			setForTest(t, &setHeadTimeout, 5*time.Second)
			setForTest(t, &gcTimeout, 5*time.Second)
			setForTest(t, &postUpdateHookTimeout, 5*time.Second)

			logs := &lockedBuffer{}
			srv := &Server{agencDirpath: agencDirpath, logger: log.New(logs, "", 0), repoUpdateCh: make(chan repoUpdateRequest, 4)}
			ctx, cancel := context.WithCancel(context.Background())
			stopped := make(chan struct{})
			go func() {
				defer close(stopped)
				srv.runRepoUpdateWorker(ctx)
			}()
			t.Cleanup(func() {
				cancel()
				<-stopped
			})

			srv.repoUpdateCh <- repoUpdateRequest{repoName: hungRepo, refreshDefaultBranch: true}
			srv.repoUpdateCh <- repoUpdateRequest{repoName: otherRepo, refreshDefaultBranch: true}
			pid := readHookPID(t, pidFilepath)
			waitFor(t, "the other repo to refresh", func() bool { return pathExists(filepath.Join(otherDirpath, "new.md")) })

			if isProcessRunning(pid) {
				t.Error("expected the hung command's process to be gone")
			}
			if got := logs.String(); !strings.Contains(got, tc.wantLog) || !strings.Contains(got, "timed out after 5s") {
				t.Errorf("expected the log to say %q and that it timed out, got:\n%s", tc.wantLog, got)
			}
		})
	}
}

// After the hang the next cycle has to save the config: git killed outright
// while adding leaves an index.lock that would fail every later cycle.
func TestConfigAutoCommit_ACommandThatNeverReturnsDoesNotStopTheNextCycle(t *testing.T) {
	for name, tc := range map[string]struct {
		hang    func(t *testing.T, configDirpath, script string) (stopHanging func())
		wantLog string
	}{
		"git add": {
			hang: func(t *testing.T, configDirpath, script string) func() {
				writeFileForTest(t, filepath.Join(configDirpath, ".gitattributes"), "*.yml filter=slow\n")
				runGitForTest(t, configDirpath, "config", "filter.slow.clean", script)
				return func() { runGitForTest(t, configDirpath, "config", "--unset", "filter.slow.clean") }
			},
			wantLog: "git add failed: ",
		},
		"commit hook": {
			hang: func(t *testing.T, configDirpath, script string) func() {
				hookFilepath := installHook(t, configDirpath, "pre-commit", script)
				return func() { _ = os.Remove(hookFilepath) }
			},
			wantLog: "git commit failed: ",
		},
	} {
		t.Run(name, func(t *testing.T) {
			_, copyDirpath := newSyncedCopyForTest(t)
			agencDirpath := t.TempDir()
			configDirpath := config.GetConfigDirpath(agencDirpath)
			if err := os.Rename(copyDirpath, configDirpath); err != nil {
				t.Fatal(err)
			}
			runGitForTest(t, configDirpath, "config", "core.hooksPath", filepath.Join(configDirpath, ".git", "hooks"))
			pidFilepath := filepath.Join(t.TempDir(), "pid")
			stopHanging := tc.hang(t, configDirpath, "sleep 120 & echo $! > '"+pidFilepath+"'; wait")
			writeFileForTest(t, filepath.Join(configDirpath, "config.yml"), "{}\n")
			logs := &lockedBuffer{}
			srv := &Server{agencDirpath: agencDirpath, logger: log.New(logs, "", 0)}
			setForTest(t, &configGitTimeout, 5*time.Second)

			startedAt := time.Now()
			srv.runConfigAutoCommitCycle(context.Background())
			if took := time.Since(startedAt); took > 30*time.Second {
				t.Errorf("expected the cycle to end soon after the timeout, took %v", took)
			}
			pid := readHookPID(t, pidFilepath)
			waitFor(t, "the hung command's process to be gone", func() bool { return !isProcessRunning(pid) })
			if got := logs.String(); !strings.Contains(got, tc.wantLog) || !strings.Contains(got, "timed out after 5s") {
				t.Errorf("expected the log to say %q and that it timed out, got:\n%s", tc.wantLog, got)
			}

			stopHanging()
			srv.runConfigAutoCommitCycle(context.Background())
			if got := logs.String(); !strings.Contains(got, "Config auto-commit: pushed to remote") {
				t.Errorf("expected the next cycle to save the config, got:\n%s", got)
			}
		})
	}
}
