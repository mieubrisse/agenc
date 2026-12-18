package server

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/odyssey/agenc/internal/config"
)

// writeFailingStandInClaude writes a stand-in claude that prints stderrScript's
// output to stderr and exits 1. It never runs a real claude.
func writeFailingStandInClaude(t *testing.T, stderrScript string) string {
	t.Helper()
	standIn := filepath.Join(t.TempDir(), "claude")
	script := "#!/bin/sh\n{ " + stderrScript + "; } >&2\nexit 1\n"
	if err := os.WriteFile(standIn, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return standIn
}

// TestGenerateSessionSummaryIncludesClaudeStderr pins that a failing claude's
// stderr reaches the error, so the log says why it failed rather than only
// "exit status 1".
func TestGenerateSessionSummaryIncludesClaudeStderr(t *testing.T) {
	t.Setenv("AGENC_CLAUDE_BIN", "")
	standIn := writeFailingStandInClaude(t, "echo 'Invalid API key - please run /login'")

	_, err := generateSessionSummary(context.Background(), t.TempDir(), standIn, "please fix login", 10)
	if err == nil {
		t.Fatal("generateSessionSummary succeeded, want an error")
	}
	if !strings.Contains(err.Error(), "Invalid API key - please run /login") {
		t.Errorf("error does not carry claude's stderr: %v", err)
	}
	if !strings.Contains(err.Error(), "exit status 1") {
		t.Errorf("error lost the exit status: %v", err)
	}
}

// TestGenerateSessionSummaryRedactsTheOAuthTokenInStderr pins that the token
// passed to claude as CLAUDE_CODE_OAUTH_TOKEN never reaches the error (and so
// the log), even when claude echoes it.
func TestGenerateSessionSummaryRedactsTheOAuthTokenInStderr(t *testing.T) {
	t.Setenv("AGENC_CLAUDE_BIN", "")
	agencDirpath := t.TempDir()
	const token = "sk-ant-oat01-SECRETSECRETSECRET"
	if err := config.WriteOAuthToken(agencDirpath, token); err != nil {
		t.Fatalf("WriteOAuthToken: %v", err)
	}
	standIn := writeFailingStandInClaude(t, `echo "token $CLAUDE_CODE_OAUTH_TOKEN rejected"`)

	_, err := generateSessionSummary(context.Background(), agencDirpath, standIn, "please fix login", 10)
	if err == nil {
		t.Fatal("generateSessionSummary succeeded, want an error")
	}
	if strings.Contains(err.Error(), "SECRETSECRET") {
		t.Fatalf("error leaks the OAuth token: %v", err)
	}
	// Positive control: the stand-in did run and its stderr did arrive, so
	// the absence of the token above is redaction, not missing stderr.
	if !strings.Contains(err.Error(), "token [REDACTED] rejected") {
		t.Errorf("error does not show the redacted stderr: %v", err)
	}
}

// TestGenerateSessionSummaryCapsClaudeStderr pins the 500-byte cap.
func TestGenerateSessionSummaryCapsClaudeStderr(t *testing.T) {
	t.Setenv("AGENC_CLAUDE_BIN", "")
	// 2000 'x' bytes, then a marker that must be cut off.
	standIn := writeFailingStandInClaude(t, `printf 'x%.0s' $(seq 1 2000); echo TAILMARKER`)

	_, err := generateSessionSummary(context.Background(), t.TempDir(), standIn, "please fix login", 10)
	if err == nil {
		t.Fatal("generateSessionSummary succeeded, want an error")
	}
	if strings.Contains(err.Error(), "TAILMARKER") {
		t.Errorf("stderr was not capped: the tail reached the error")
	}
	// The stderr is one run of x's; the cap keeps exactly the first 500.
	if !strings.Contains(err.Error(), strings.Repeat("x", summarizerMaxStderrLen)) {
		t.Errorf("error lacks the first %d bytes of stderr: %v", summarizerMaxStderrLen, err)
	}
	if strings.Contains(err.Error(), strings.Repeat("x", summarizerMaxStderrLen+1)) {
		t.Errorf("error carries more than %d bytes of stderr", summarizerMaxStderrLen)
	}
}

// TestSummarizerStderrRedactsBeforeCapping pins the order: a token that
// straddles the cap must not leave a prefix of itself behind.
func TestSummarizerStderrRedactsBeforeCapping(t *testing.T) {
	const token = "TOKENVALUE0123456789"
	stderr := strings.Repeat("a", summarizerMaxStderrLen-5) + token
	got := summarizerStderr([]byte(stderr), token)
	if strings.Contains(got, "TOKEN") {
		t.Errorf("a prefix of the token survived capping: %q", got[len(got)-20:])
	}
	if len(got) > summarizerMaxStderrLen+len("...") {
		t.Errorf("len = %d, want at most the cap plus an ellipsis", len(got))
	}
}
