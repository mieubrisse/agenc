package server

import (
	"bytes"
	"context"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/odyssey/agenc/internal/config"
)

const testServerCloneRepoName = "github.com/owner/repo"

func newCloneTestServer(t *testing.T) (*Server, *bytes.Buffer) {
	t.Helper()
	var logBuf bytes.Buffer
	return &Server{
		agencDirpath: t.TempDir(),
		logger:       log.New(&logBuf, "", 0),
		repoUpdateCh: make(chan repoUpdateRequest, 4),
	}, &logBuf
}

func serverCloneTempEntries(t *testing.T, dirpath string) []string {
	t.Helper()
	entries, err := os.ReadDir(dirpath)
	if err != nil && !os.IsNotExist(err) {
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

func installServerFakeGit(t *testing.T, body string) {
	t.Helper()
	binDirpath := t.TempDir()
	if err := os.WriteFile(filepath.Join(binDirpath, "git"), []byte("#!/bin/sh\n"+body+"\n"), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDirpath+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// A real clone lands at the final path, leaves no temporary directory, and
// queues the first-clone hook.
func TestEnsureRepoCloned_ClonesAndQueuesHook(t *testing.T) {
	srcDirpath := t.TempDir()
	for _, args := range [][]string{
		{"init"},
		{"-c", "user.email=t@t", "-c", "user.name=T", "-c", "commit.gpgsign=false", "commit", "--allow-empty", "-m", "init"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = srcDirpath
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s: %v", args, out, err)
		}
	}
	s, _ := newCloneTestServer(t)
	if err := s.ensureRepoCloned(context.Background(), testServerCloneRepoName, "file://"+srcDirpath); err != nil {
		t.Fatalf("ensureRepoCloned: %v", err)
	}
	finalDirpath := config.GetRepoDirpath(s.agencDirpath, testServerCloneRepoName)
	if _, err := os.Stat(filepath.Join(finalDirpath, ".git")); err != nil {
		t.Errorf("final path has no .git: %v", err)
	}
	if leftover := serverCloneTempEntries(t, filepath.Dir(finalDirpath)); len(leftover) != 0 {
		t.Errorf("temporary clone entries left behind: %v", leftover)
	}
	select {
	case req := <-s.repoUpdateCh:
		if !req.forceRunHook || req.repoName != testServerCloneRepoName {
			t.Errorf("queued %+v, want a forceRunHook request for the repo", req)
		}
	default:
		t.Error("no first-clone hook was queued")
	}
}

// The server's clone goes through the temporary directory too: a clone that
// finds another clone already in place keeps the winner's copy.
func TestEnsureRepoCloned_LosesRaceCleanly(t *testing.T) {
	s, _ := newCloneTestServer(t)
	finalDirpath := config.GetRepoDirpath(s.agencDirpath, testServerCloneRepoName)
	t.Setenv("FAKE_GIT_FINAL", finalDirpath)
	installServerFakeGit(t, `for target; do :; done
mkdir -p "$FAKE_GIT_FINAL/.git" && touch "$FAKE_GIT_FINAL/winner"
mkdir -p "$target/.git" && touch "$target/loser"`)
	if err := s.ensureRepoCloned(context.Background(), testServerCloneRepoName, "file:///nonexistent"); err != nil {
		t.Fatalf("ensureRepoCloned: %v", err)
	}
	if _, err := os.Stat(filepath.Join(finalDirpath, "loser")); err == nil {
		t.Error("the losing clone wrote into the final path")
	}
	if leftover := serverCloneTempEntries(t, filepath.Dir(finalDirpath)); len(leftover) != 0 {
		t.Errorf("temporary clone entries left behind: %v", leftover)
	}
}

// A failed clone logs git's output rather than printing it, and queues no hook.
func TestEnsureRepoCloned_FailureLogsOutput(t *testing.T) {
	s, logBuf := newCloneTestServer(t)
	installServerFakeGit(t, `echo "fatal: no such repo here" >&2; exit 128`)
	if err := s.ensureRepoCloned(context.Background(), testServerCloneRepoName, "file:///nonexistent"); err == nil {
		t.Fatal("ensureRepoCloned succeeded when git failed")
	}
	if !strings.Contains(logBuf.String(), "fatal: no such repo here") {
		t.Errorf("log = %q, want git's output", logBuf.String())
	}
	finalDirpath := config.GetRepoDirpath(s.agencDirpath, testServerCloneRepoName)
	if leftover := serverCloneTempEntries(t, filepath.Dir(finalDirpath)); len(leftover) != 0 {
		t.Errorf("temporary clone entries left behind: %v", leftover)
	}
	select {
	case req := <-s.repoUpdateCh:
		t.Errorf("queued %+v after a failed clone", req)
	default:
	}
}
