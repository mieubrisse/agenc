package server

import (
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/odyssey/agenc/internal/claudebin"
)

// stubClaudeResolver makes resolveClaudeBinary return path for one test and
// counts its calls.
func stubClaudeResolver(t *testing.T, path string) *int {
	t.Helper()
	calls := 0
	orig := resolveClaudeBinary
	resolveClaudeBinary = func(string) (claudebin.Result, error) {
		calls++
		return claudebin.Result{Path: path, Source: claudebin.SourcePATH}, nil
	}
	t.Cleanup(func() { resolveClaudeBinary = orig })
	return &calls
}

// The wrapper must run exactly the claude the server's preflight checked. A
// pool window takes its environment from the terminal backend (the user's tmux
// server, or a Rex block whose PATH the AgenC server never sets), so the
// resume command exports the path the preflight resolved, from one
// resolution, whatever the server's own AGENC_CLAUDE_BIN is. Each case runs
// with and without the namespaced-install prefix.
func TestBuildWrapperResumeCmd_ExportsThePreflightResolvedClaude(t *testing.T) {
	homeDir, err := os.UserHomeDir()
	if err != nil {
		t.Skipf("cannot determine home dir: %v", err)
	}
	for _, dirpath := range []string{"/tmp/agenc-test", homeDir + "/.agenc"} {
		t.Run("plain "+dirpath, func(t *testing.T) {
			t.Setenv("AGENC_CLAUDE_BIN", "")
			calls := stubClaudeResolver(t, "/x/claude")
			s := &Server{agencDirpath: dirpath}
			cmd, err := s.buildWrapperResumeCmd("mission-id-123", "", false)
			if err != nil {
				t.Fatal(err)
			}
			want := "export AGENC_CLAUDE_BIN='/x/claude'; "
			if !strings.HasPrefix(cmd, want) {
				t.Errorf("command %q does not start with %q", cmd, want)
			}
			if *calls != 1 {
				t.Errorf("claude resolved %d times, want exactly once", *calls)
			}
		})
		t.Run("quoted "+dirpath, func(t *testing.T) {
			const tricky = "/opt/my tools/it's/claude"
			// The server's own value is irrelevant: the resolver's answer is
			// what gets exported.
			t.Setenv("AGENC_CLAUDE_BIN", "/some/other/claude")
			stubClaudeResolver(t, tricky)
			s := &Server{agencDirpath: dirpath}
			cmd, err := s.buildWrapperResumeCmd("mission-id-123", "", false)
			if err != nil {
				t.Fatal(err)
			}
			want := `export AGENC_CLAUDE_BIN='/opt/my tools/it'\''s/claude'; `
			if !strings.HasPrefix(cmd, want) {
				t.Fatalf("command %q does not start with %q", cmd, want)
			}
			// A shell must read the value back exactly, over an inherited one.
			sh := exec.Command("/bin/sh", "-c", strings.TrimSuffix(want, " ")+` printf %s "$AGENC_CLAUDE_BIN"`)
			sh.Env = append(os.Environ(), "AGENC_CLAUDE_BIN=/inherited/claude")
			out, err := sh.Output()
			if err != nil {
				t.Fatal(err)
			}
			if string(out) != tricky {
				t.Errorf("shell read back %q, want %q", out, tricky)
			}
		})
	}
}
