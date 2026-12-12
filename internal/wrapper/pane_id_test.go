package wrapper

import "testing"

// TestWrapperPaneIDPrefersTmuxThenRexBlock checks the pane ID the wrapper
// reports in its heartbeat: tmux's pane with its "%" stripped (only when TMUX
// is also set), else the Rex block exactly as $REX_BLOCK holds it, else empty
// (headless).
func TestWrapperPaneIDPrefersTmuxThenRexBlock(t *testing.T) {
	tests := []struct {
		name     string
		tmux     string
		tmuxPane string
		rexBlock string
		want     string
	}{
		{name: "neither set", want: ""},
		{name: "tmux only", tmux: "/tmp/tmux-501/default,1,0", tmuxPane: "%42", want: "42"},
		{name: "rex only", rexBlock: "block:6f1c-uuid", want: "block:6f1c-uuid"},
		{name: "both set prefers tmux", tmux: "/tmp/tmux-501/default,1,0", tmuxPane: "%7", rexBlock: "block:abc", want: "7"},
		{name: "tmux without percent", tmux: "/tmp/tmux-501/default,1,0", tmuxPane: "9", want: "9"},
		// Rex strips TMUX but a TMUX_PANE inherited from wherever Rex was
		// started can survive; without TMUX it is stale, so the block wins.
		{name: "stale TMUX_PANE without TMUX uses rex", tmuxPane: "%3", rexBlock: "block:abc", want: "block:abc"},
		{name: "stale TMUX_PANE alone is headless", tmuxPane: "%3", want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("TMUX", tt.tmux)
			t.Setenv("TMUX_PANE", tt.tmuxPane)
			t.Setenv("REX_BLOCK", tt.rexBlock)
			if got := paneIDFromEnv(); got != tt.want {
				t.Errorf("paneIDFromEnv() = %q, want %q", got, tt.want)
			}
		})
	}
}
