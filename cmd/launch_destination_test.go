package cmd

import (
	"strings"
	"testing"
)

// TestLaunchDestinationMessage pins where `mission new` says the mission went.
// The tmux messages are unchanged; under Rex a calling pane means the window
// moved into the caller's session, so it is reported as attached, in words
// that name no tmux-only concept.
func TestLaunchDestinationMessage(t *testing.T) {
	tests := []struct {
		name        string
		headless    bool
		source      string
		tmuxSession string
		callingPane string
		underRex    bool
		want        string
	}{
		{name: "tmux headless", headless: true, want: "Running headless (pool window; not linked to any tmux session)"},
		{name: "tmux attached", tmuxSession: "work", want: "Launched in tmux pool"},
		{name: "tmux from mission", source: "mission", want: "Launched in tmux pool"},
		{name: "tmux background", want: "Running in background (pool window)"},
		{name: "rex attached", callingPane: "block:abc", underRex: true, want: "Launched in a pool window, shown in your current session"},
		{name: "rex attached from mission", source: "mission", callingPane: "block:abc", underRex: true, want: "Launched in a pool window, shown in your current session"},
		{name: "rex headless", headless: true, underRex: true, want: "Running headless (pool window; not linked to any session)"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := launchDestinationMessage(tt.headless, tt.source, tt.tmuxSession, tt.callingPane, tt.underRex)
			if got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
			if strings.Contains(got, "\033") {
				t.Errorf("message carries an ANSI escape: %q", got)
			}
			if tt.underRex && strings.Contains(got, "tmux") {
				t.Errorf("Rex message names tmux: %q", got)
			}
		})
	}
}
