package cmd

import (
	"testing"

	"github.com/odyssey/agenc/internal/config"
)

// TestGetCallerTarget checks which identity the CLI sends the server: the tmux
// session when there is one, else the Rex block it runs in.
func TestGetCallerTarget(t *testing.T) {
	tests := []struct {
		name        string
		session     string
		rexBlock    string
		wantSession string
		wantPane    string
	}{
		{name: "neither", wantSession: "", wantPane: ""},
		{name: "tmux session only", session: "work", wantSession: "work"},
		{name: "rex block only", rexBlock: "block:abc", wantPane: "block:abc"},
		{name: "tmux wins over rex", session: "work", rexBlock: "block:abc", wantSession: "work"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("TMUX", "") // keep getCallingSessionName off the live tmux server
			t.Setenv(config.CallingSessionNameEnvVar, tt.session)
			t.Setenv("REX_BLOCK", tt.rexBlock)
			session, pane := getCallerTarget()
			if session != tt.wantSession || pane != tt.wantPane {
				t.Errorf("getCallerTarget() = (%q, %q), want (%q, %q)", session, pane, tt.wantSession, tt.wantPane)
			}
		})
	}
}
