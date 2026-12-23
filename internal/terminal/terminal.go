// Package terminal defines Backend, the interface through which the AgenC
// server performs mission pane and window operations. tmux is the first
// implementation; the interface exists so another terminal backend can follow
// without that server code changing. Keybinding installation is not part of
// Backend: internal/server/keybindings_writer.go writes tmux's file, and
// "agenc rex inject" (internal/rex/install.go) installs Rex's agenc.lua.
package terminal

import "errors"

// ErrUnsupportedKey is wrapped by a backend's SendKeys error when a key name
// has no equivalent the backend can send. It is the caller's mistake, not a
// server failure.
var ErrUnsupportedKey = errors.New("unsupported key")

// ErrNoServer is wrapped by a backend's LinkedSessions error when no terminal
// server is running, so no session can be showing any pane. Any other error
// leaves open what the sessions show.
var ErrNoServer = errors.New("no terminal server is running")

// Paster is implemented by a backend that can paste text into a pane as one
// bracketed paste. It is separate from Backend because tmux pastes through a
// buffer the CLI loads itself (cmd/mission_draft.go), so only a backend with no
// such path needs it. The server answers 501 when its backend is not a Paster.
type Paster interface {
	Paste(paneID, text string) error
}

// PaneInfo is a mission pane and the PID of its root process. PID is 0 when the
// caller asked ListMissionPanes not to resolve PIDs.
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
	// ListMissionPanes includes every live mission pane, wherever it is shown.
	// It may include panes that are not missions (the Rex backend lists every
	// block in every session), so callers must match results against known
	// missions (by wrapper PID or stored pane ID) and must not treat the list as
	// missions-only. withPIDs asks for each pane's
	// root PID; when false, PID may be 0, which lets a backend skip a per-pane
	// lookup.
	ListMissionPanes(withPIDs bool) ([]PaneInfo, error)
	// SessionOfPane returns the name of the session that currently shows the
	// pane (the pool session's name when it is not shown elsewhere).
	SessionOfPane(paneID string) (string, error)
	// LinkedSessions maps paneID to the sorted non-pool sessions showing it. An
	// error means the map may be missing panes; it still holds what could be
	// read. The error wraps ErrNoServer when no terminal server is running.
	LinkedSessions() (map[string][]string, error)
	ShowWindow(paneID, session string, focus bool) error     // tmux: link-window (+ FocusWindow when focus)
	FocusWindow(paneID, session string)                      // best-effort: switch session to the window holding paneID
	HideWindow(paneID, session string) error                 // tmux: unlink-window
	SetTitle(paneID, title string) (applied bool, err error) // tmux: applied=false when pane is not sole pane
	// TitleCarriesStatus reports whether the backend shows window titles as
	// its tab names, so a status emoji belongs in the title. tmux shows status
	// in its status bar instead and returns false.
	TitleCarriesStatus() bool
	SendKeys(paneID string, keys []string) error // tmux key names
	RespawnPane(paneID, command string, beforeRespawn func() error) (newPaneID string, err error)
}
