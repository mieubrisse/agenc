// Package terminal defines Backend, the interface through which the AgenC
// server performs mission pane and window operations. tmux is the first
// implementation; the interface exists so another terminal backend can follow
// without that server code changing. Keybinding installation
// (internal/server/keybindings_writer.go) still calls the tmux package
// directly and is handled with keybindings in M4.
package terminal

// PaneInfo is a pane in the pool session and the PID of its root process.
type PaneInfo struct {
	PaneID string // stored form (tmux: "42", no "%")
	PID    int
}

// Backend is the set of mission pane and window operations the AgenC server
// performs. Pane IDs are opaque strings in stored form.
//
// Implementations must be safe for concurrent use: the server calls the backend
// from HTTP handlers, background loops and stash goroutines.
//
// SendKeys receives tmux key names (for example "Enter", "C-c") straight from
// the API; a non-tmux backend must translate them.
type Backend interface {
	Name() string                    // "tmux"
	RequireRunning() error           // server precondition (tmux.RequireRunningServer)
	EnsurePool() error               // create the pool session if missing
	EnsureSession(name string) error // create a detached user session if missing (stash pop)
	CreatePoolWindow(windowName, command string) (paneID string, err error)
	DestroyWindow(paneID string) error         // window containing paneID
	KillOtherPanesInWindow(keepPaneID string)  // best-effort side-pane cleanup, logs failures
	PaneInSession(paneID, session string) bool // false on any failure; asks about one named session
	PaneExists(paneID string) bool             // pane is alive wherever it is shown; false on any failure
	// ListMissionPanes returns every pane created by CreatePoolWindow that is
	// still alive, wherever it is currently shown.
	ListMissionPanes() ([]PaneInfo, error)
	LinkedSessions() (map[string][]string, error)            // paneID -> sorted non-pool sessions showing it
	ShowWindow(paneID, session string, focus bool) error     // tmux: link-window (+ FocusWindow when focus)
	FocusWindow(paneID, session string)                      // best-effort: switch session to the window holding paneID
	HideWindow(paneID, session string) error                 // tmux: unlink-window
	SetTitle(paneID, title string) (applied bool, err error) // applied=false when pane is not sole pane
	SendKeys(paneID string, keys []string) error             // tmux key names
	RespawnPane(paneID, command string, beforeRespawn func() error) (newPaneID string, err error)
}
