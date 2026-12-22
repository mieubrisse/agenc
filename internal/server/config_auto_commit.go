package server

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/odyssey/agenc/internal/boundedexec"
	"github.com/odyssey/agenc/internal/config"
)

const (
	configAutoCommitInterval = 10 * time.Minute
)

// configGitTimeout caps each git command of an auto-commit cycle, hooks
// included. A variable so tests can shorten it.
var configGitTimeout = gitOperationTimeout

// runConfigGit runs one git command in the config directory and returns its
// combined output.
func runConfigGit(ctx context.Context, configDirpath string, args ...string) (string, error) {
	output, err := boundedexec.CombinedOutput(ctx, configGitTimeout, configDirpath, "git", args...)
	return strings.TrimSpace(output), err
}

// runConfigAutoCommitLoop periodically checks whether the config directory is
// a Git repository with uncommitted changes, and if so auto-commits and pushes.
func (s *Server) runConfigAutoCommitLoop(ctx context.Context) {
	// Run first cycle after a short delay so it doesn't race with startup I/O
	select {
	case <-ctx.Done():
		return
	case <-time.After(configAutoCommitInterval):
		s.runConfigAutoCommitCycle(ctx)
	}

	ticker := time.NewTicker(configAutoCommitInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.runConfigAutoCommitCycle(ctx)
		}
	}
}

// runConfigAutoCommitCycle performs a single auto-commit/push cycle for the
// config directory.
func (s *Server) runConfigAutoCommitCycle(ctx context.Context) {
	configDirpath := config.GetConfigDirpath(s.agencDirpath)

	if !isGitRepo(configDirpath) {
		return
	}

	// git status --porcelain prints nothing to stdout when the working tree is
	// clean. A warning on stderr is not a change.
	var status, statusErrors bytes.Buffer
	if err := boundedexec.Run(ctx, configGitTimeout, configDirpath, &status, &statusErrors, "git", "status", "--porcelain"); err != nil {
		s.logger.Printf("Config auto-commit: git status failed: %v\n%s", err, strings.TrimSpace(statusErrors.String()))
		return
	}
	if status.Len() == 0 {
		return
	}

	// Stage all changes
	if output, err := runConfigGit(ctx, configDirpath, "add", "-A"); err != nil {
		s.logger.Printf("Config auto-commit: git add failed: %v\n%s", err, output)
		return
	}

	// Commit with timestamp
	timestamp := time.Now().UTC().Format(time.RFC3339)
	commitMsg := fmt.Sprintf("%s agenc auto-commit", timestamp)
	if output, err := runConfigGit(ctx, configDirpath, "commit", "-m", commitMsg); err != nil {
		s.logger.Printf("Config auto-commit: git commit failed: %v\n%s", err, output)
		return
	}

	s.logger.Printf("Config auto-commit: committed changes: %s", commitMsg)

	// Fails when there is no "origin" remote
	if _, err := runConfigGit(ctx, configDirpath, "remote", "get-url", "origin"); err != nil {
		return
	}

	// Push to remote
	if output, err := runConfigGit(ctx, configDirpath, "push"); err != nil {
		s.logger.Printf("Config auto-commit: git push failed: %v\n%s", err, output)
		return
	}

	s.logger.Println("Config auto-commit: pushed to remote")
}

// isGitRepo returns true if the given directory contains a .git subdirectory.
func isGitRepo(dirpath string) bool {
	gitDirpath := dirpath + "/.git"
	info, err := os.Stat(gitDirpath)
	if err != nil {
		return false
	}
	return info.IsDir()
}
