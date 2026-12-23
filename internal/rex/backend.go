// Package rex implements terminal.Backend on the Rex terminal multiplexer by
// shelling out to the `rex` CLI. Pane IDs are Rex block IDs ("block:<uuid>"),
// stored as Rex prints them. The pool session is found by its ID, so renaming
// it does not lose it; other sessions are matched by label, and one with no
// label is named by its ID. See docs/research/rex-capabilities-2026-12-12.md.
package rex

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"unicode"

	"github.com/mieubrisse/stacktrace"

	"github.com/odyssey/agenc/internal/terminal"
)

// Backend is the Rex implementation of terminal.Backend.
type Backend struct {
	poolSessionName string
	logger          interface{ Printf(string, ...any) }

	// poolID is the ID of the session last used as the pool, "" when none is
	// known. poolIDFilepath keeps it across AgenC server restarts.
	poolID         atomic.Value
	poolIDFilepath string

	// run executes rex and returns stdout only; a failure's error carries
	// rex's stderr. The call is bounded by rexCallTimeout. Tests replace it.
	run func(args ...string) ([]byte, error)

	// runStdin is run with data on rex's stdin, under the same deadline. Tests
	// replace it.
	runStdin func(stdin []byte, args ...string) ([]byte, error)

	// ensureMu serialises the check-then-create of EnsureSession and
	// ensurePoolID, which concurrent mission restores reach.
	ensureMu sync.Mutex
}

// NewBackend returns a Rex backend that creates its pool session with the label
// poolSessionName and records that session's ID in poolIDFilepath. It works on
// every session, so its rex calls never carry the tab this process started in.
func NewBackend(poolSessionName, poolIDFilepath string, logger interface{ Printf(string, ...any) }) *Backend {
	b := &Backend{
		poolSessionName: poolSessionName,
		poolIDFilepath:  poolIDFilepath,
		logger:          logger,
		run: func(args ...string) ([]byte, error) {
			return runRexFromNoTab(nil, args...)
		},
		runStdin: func(stdin []byte, args ...string) ([]byte, error) {
			return runRexFromNoTab(stdin, args...)
		},
	}
	data, err := os.ReadFile(poolIDFilepath)
	if err != nil && !os.IsNotExist(err) {
		logger.Printf("rex: cannot read the pool session's ID, finding the pool by its label: %v", err)
	}
	b.poolID.Store(strings.TrimSpace(string(data)))
	return b
}

func (b *Backend) Name() string { return "rex" }

// rex runs the rex CLI with --autostart=false ahead of the subcommand, so AgenC
// never starts a Rex server (the same ownership rule as tmux).
func (b *Backend) rex(args ...string) ([]byte, error) {
	return b.run(append([]string{"--autostart=false"}, args...)...)
}

type sessionInfo struct {
	ID    string `json:"session_id"`
	Label string `json:"label"`
}

// name is the session's label, or its ID when it has none.
func (s sessionInfo) name() string {
	if s.Label != "" {
		return s.Label
	}
	return s.ID
}

type blockRef struct {
	BlockID string `json:"block_id"`
}

type windowList struct {
	Windows []struct {
		WindowID string `json:"window_id"`
		Layers   []struct {
			Blocks []blockRef `json:"blocks"`
		} `json:"layers"`
	} `json:"windows"`
}

type blockInspect struct {
	SessionID string `json:"session_id"`
	Block     struct {
		WindowID string `json:"window_id"`
	} `json:"block"`
}

type processInfo struct {
	Child struct {
		PID int `json:"pid"`
	} `json:"child"`
}

func parseSessions(data []byte) ([]sessionInfo, error) {
	var v struct {
		Sessions []sessionInfo `json:"sessions"`
	}
	if err := json.Unmarshal(data, &v); err != nil {
		return nil, stacktrace.Propagate(err, "cannot parse 'rex ls --json' output")
	}
	return v.Sessions, nil
}

func parseWindowBlockIDs(data []byte) ([]string, error) {
	var v windowList
	if err := json.Unmarshal(data, &v); err != nil {
		return nil, stacktrace.Propagate(err, "cannot parse 'rex window ls --json' output")
	}
	var ids []string
	for _, w := range v.Windows {
		for _, l := range w.Layers {
			for _, blk := range l.Blocks {
				ids = append(ids, blk.BlockID)
			}
		}
	}
	return ids, nil
}

// parseTabIndex returns the place of the window with the given ID in the
// session's tab order, counted from 1.
func parseTabIndex(data []byte, windowID string) (int, error) {
	var v windowList
	if err := json.Unmarshal(data, &v); err != nil {
		return 0, stacktrace.Propagate(err, "cannot parse 'rex window ls --json' output")
	}
	for i, w := range v.Windows {
		if w.WindowID == windowID {
			return i + 1, nil
		}
	}
	return 0, stacktrace.NewError("Rex window '%v' is not listed", windowID)
}

// parseWindowBlocks returns the block IDs of the window with the given ID, and
// whether that window was listed.
func parseWindowBlocks(data []byte, windowID string) ([]string, bool, error) {
	var v windowList
	if err := json.Unmarshal(data, &v); err != nil {
		return nil, false, stacktrace.Propagate(err, "cannot parse 'rex window ls --json' output")
	}
	for _, w := range v.Windows {
		if w.WindowID != windowID {
			continue
		}
		ids := []string{}
		for _, l := range w.Layers {
			for _, blk := range l.Blocks {
				ids = append(ids, blk.BlockID)
			}
		}
		return ids, true, nil
	}
	return nil, false, nil
}

func parseCreatedBlockID(data []byte) (string, error) {
	var v struct {
		BlockIDs []string `json:"block_ids"`
	}
	if err := json.Unmarshal(data, &v); err != nil {
		return "", stacktrace.Propagate(err, "cannot parse the JSON of 'rex window new' or 'rex split'")
	}
	if len(v.BlockIDs) == 0 {
		return "", stacktrace.NewError("'rex window new' or 'rex split' returned no block ID")
	}
	return v.BlockIDs[0], nil
}

func parseCreatedSessionID(data []byte) (string, error) {
	var v sessionInfo
	if err := json.Unmarshal(data, &v); err != nil {
		return "", stacktrace.Propagate(err, "cannot parse 'rex new --json' output")
	}
	if v.ID == "" {
		return "", stacktrace.NewError("'rex new' returned no session ID")
	}
	return v.ID, nil
}

func parseBlockInspect(data []byte) (blockInspect, error) {
	var v blockInspect
	if err := json.Unmarshal(data, &v); err != nil {
		return v, stacktrace.Propagate(err, "cannot parse 'rex block inspect --json' output")
	}
	return v, nil
}

func parseProcessPID(data []byte) (int, error) {
	var v processInfo
	if err := json.Unmarshal(data, &v); err != nil {
		return 0, stacktrace.Propagate(err, "cannot parse 'rex block call process' output")
	}
	return v.Child.PID, nil
}

func (b *Backend) listSessions() ([]sessionInfo, error) {
	out, err := b.rex("ls", "--json")
	if err != nil {
		return nil, stacktrace.Propagate(err, "failed to list Rex sessions")
	}
	return parseSessions(out)
}

// RequireRunning succeeds when a Rex server answers `rex whoami --json`.
func (b *Backend) RequireRunning() error {
	if _, err := b.rex("whoami", "--json"); err != nil {
		return stacktrace.Propagate(err, "the Rex server is not running or not reachable; start Rex first (AgenC never starts it)")
	}
	return nil
}

// EnsurePool creates the pool session when there is none.
func (b *Backend) EnsurePool() error {
	_, err := b.ensurePoolID()
	return err
}

// findPool returns the ID of the pool among sessions, or "" when none is the
// pool. The recorded ID decides, because a label can be changed; Rex keeps a
// session's ID across a rename and when it restores sessions after a server
// restart. The label is used only when no session has the recorded ID: on the
// first run after an upgrade, or when that session has gone.
func (b *Backend) findPool(sessions []sessionInfo) string {
	recorded := b.poolID.Load().(string)
	labelled := ""
	for _, s := range sessions {
		if s.ID == recorded {
			return s.ID
		}
		if labelled == "" && s.Label == b.poolSessionName {
			labelled = s.ID
		}
	}
	return labelled
}

// ensurePoolID returns the pool session's ID, creating the session when there
// is none, and records the ID when it is new. Calls are serialised so
// concurrent callers create one pool.
func (b *Backend) ensurePoolID() (string, error) {
	b.ensureMu.Lock()
	defer b.ensureMu.Unlock()
	sessions, err := b.listSessions()
	if err != nil {
		return "", err
	}
	id := b.findPool(sessions)
	if id == "" {
		out, err := b.rex("new", b.poolSessionName, "--json")
		if err != nil {
			return "", stacktrace.Propagate(err, "failed to create Rex pool session '%v'", b.poolSessionName)
		}
		if id, err = parseCreatedSessionID(out); err != nil {
			return "", err
		}
	}
	if id != b.poolID.Load().(string) {
		b.poolID.Store(id)
		if err := os.WriteFile(b.poolIDFilepath, []byte(id+"\n"), 0644); err != nil {
			b.logger.Printf("rex: cannot record the pool session's ID; a renamed pool will be lost when the AgenC server restarts: %v", err)
		}
	}
	return id, nil
}

// idPrefix starts every Rex session ID. SessionOfPane and LinkedSessions name
// an unlabelled session by its ID, so a name with this prefix is an ID.
const idPrefix = "session:"

// EnsureSession creates a session labelled name only when no session has that
// label or ID. An ID-shaped name that matches nothing is never created: rex
// new would make a junk session labelled with the ID, so it logs and returns
// nil and leaves the caller's next call on that session to report the real
// error. Calls are serialised so concurrent callers create a session once.
func (b *Backend) EnsureSession(name string) error {
	b.ensureMu.Lock()
	defer b.ensureMu.Unlock()
	sessions, err := b.listSessions()
	if err != nil {
		return err
	}
	for _, s := range sessions {
		if s.Label == name || s.ID == name {
			return nil
		}
	}
	if strings.HasPrefix(name, idPrefix) {
		b.logger.Printf("rex: session '%v' no longer exists; not creating a session labelled with an ID", name)
		return nil
	}
	if _, err := b.rex("new", name); err != nil {
		return stacktrace.Propagate(err, "failed to create Rex session '%v'", name)
	}
	return nil
}

// CreatePoolWindow opens a window in the pool session running command through
// sh -c (Rex runs a command directly unless given a shell) and returns its
// block ID. The block is labelled "Mission Claude <windowName>".
func (b *Backend) CreatePoolWindow(windowName, command string) (string, error) {
	// Self-heal like tmux: the pool may have been killed since the server started.
	poolID, err := b.ensurePoolID()
	if err != nil {
		return "", err
	}
	out, err := b.rex("window", "new", "-s", poolID, windowName, "--focus=false", "--json", "--", "sh", "-c", command)
	if err != nil {
		return "", stacktrace.Propagate(err, "failed to create Rex pool window '%v'", windowName)
	}
	blockID, err := parseCreatedBlockID(out)
	if err != nil {
		return "", err
	}
	// Label the mission's own block so that, on a phone, it is obvious which
	// pane runs the mission (#30). Best effort: the mission works unlabelled.
	label := sanitizeLabel("Mission Claude " + windowName)
	if _, err := b.rex("block", "rename", "-s", poolID, blockID, "--", label); err != nil {
		b.logger.Printf("rex: cannot label block '%v' '%v': %v", blockID, label, err)
	}
	return blockID, nil
}

// DestroyWindow closes the window containing the block.
func (b *Backend) DestroyWindow(paneID string) error {
	out, err := b.rex("block", "inspect", paneID, "--json")
	if err != nil {
		return stacktrace.Propagate(err, "failed to inspect Rex block '%v'", paneID)
	}
	info, err := parseBlockInspect(out)
	if err != nil {
		return err
	}
	if _, err := b.rex("window", "close", "-s", info.SessionID, info.Block.WindowID); err != nil {
		return stacktrace.Propagate(err, "failed to close Rex window '%v'", info.Block.WindowID)
	}
	return nil
}

// PaneExists is true when the block can be inspected.
func (b *Backend) PaneExists(paneID string) bool {
	_, err := b.rex("block", "inspect", paneID, "--json")
	return err == nil
}

// SessionOfPane returns the label (or ID, when unlabelled) of the session that
// holds the block.
func (b *Backend) SessionOfPane(paneID string) (string, error) {
	out, err := b.rex("block", "inspect", paneID, "--json")
	if err != nil {
		return "", stacktrace.Propagate(err, "failed to inspect Rex block '%v'", paneID)
	}
	info, err := parseBlockInspect(out)
	if err != nil {
		return "", err
	}
	sessions, err := b.listSessions()
	if err != nil {
		return "", err
	}
	for _, s := range sessions {
		if s.ID == info.SessionID {
			return s.name(), nil
		}
	}
	return info.SessionID, nil
}

// PaneInSession is true when the block's session matches session by label or ID.
func (b *Backend) PaneInSession(paneID, session string) bool {
	out, err := b.rex("block", "inspect", paneID, "--json")
	if err != nil {
		return false
	}
	info, err := parseBlockInspect(out)
	if err != nil {
		return false
	}
	if info.SessionID == session {
		return true
	}
	sessions, err := b.listSessions()
	if err != nil {
		return false
	}
	for _, s := range sessions {
		if s.ID == info.SessionID && s.Label == session {
			return true
		}
	}
	return false
}

// sessionBlock is a block and the session that currently holds it.
type sessionBlock struct {
	blockID string
	session sessionInfo
}

// blocksIn lists every block in the given sessions. A session whose window list
// fails is logged and skipped, and the returned error names every such session.
func (b *Backend) blocksIn(sessions []sessionInfo) ([]sessionBlock, error) {
	var result []sessionBlock
	var failures []error
	for _, s := range sessions {
		out, err := b.rex("window", "ls", "-s", s.ID, "--json")
		if err != nil {
			b.logger.Printf("rex: cannot list windows of session '%v': %v", s.name(), err)
			failures = append(failures, fmt.Errorf("cannot list windows of Rex session '%v': %w", s.name(), err))
			continue
		}
		ids, err := parseWindowBlockIDs(out)
		if err != nil {
			b.logger.Printf("rex: %v", err)
			failures = append(failures, fmt.Errorf("cannot read the windows of Rex session '%v': %w", s.name(), stacktrace.RootCause(err)))
			continue
		}
		for _, id := range ids {
			result = append(result, sessionBlock{blockID: id, session: s})
		}
	}
	return result, errors.Join(failures...)
}

// ListMissionPanes returns every block in every session, so it includes every
// live mission pane wherever it is shown, and may include panes that are not
// missions. Callers must match results against known missions (by wrapper PID
// or stored pane ID) and must not treat the list as missions-only. PIDs come from
// `rex block call process` (the child PID) only when withPIDs is set, because
// `rex block ls` carries none.
func (b *Backend) ListMissionPanes(withPIDs bool) ([]terminal.PaneInfo, error) {
	sessions, err := b.listSessions()
	if err != nil {
		return nil, err
	}
	blocks, _ := b.blocksIn(sessions) // logged there; list the panes that could be read
	var panes []terminal.PaneInfo
	for _, blk := range blocks {
		info := terminal.PaneInfo{PaneID: blk.blockID}
		if withPIDs {
			out, err := b.rex("block", "call", "-b", blk.blockID, "process")
			if err != nil {
				b.logger.Printf("rex: cannot read the PID of block '%v': %v", blk.blockID, err)
			} else if pid, err := parseProcessPID(out); err != nil {
				b.logger.Printf("rex: %v", err)
			} else {
				info.PID = pid
			}
		}
		panes = append(panes, info)
	}
	return panes, nil
}

// LinkedSessions maps each block shown in a non-pool session to that session's
// name. A Rex window lives in exactly one session, so each list has one entry.
// When some sessions cannot be read it returns the rest with an error. The
// error wraps terminal.ErrNoServer when no Rex server is running.
func (b *Backend) LinkedSessions() (map[string][]string, error) {
	sessions, err := b.listSessions()
	if err != nil {
		return map[string][]string{}, markNoServer(fmt.Errorf("cannot list Rex sessions: %w", stacktrace.RootCause(err)))
	}
	poolID := b.findPool(sessions)
	result := make(map[string][]string)
	blocks, blocksErr := b.blocksIn(sessions)
	for _, blk := range blocks {
		if blk.session.ID == poolID {
			continue
		}
		result[blk.blockID] = []string{blk.session.name()}
	}
	for _, names := range result {
		sort.Strings(names)
	}
	return result, markNoServer(blocksErr)
}

// markNoServer wraps err with terminal.ErrNoServer when rex says no server is
// running. rex exits 4 for every connection failure, including one to a live
// server it may not reach, so only its message tells them apart.
func markNoServer(err error) error {
	if err != nil && strings.Contains(err.Error(), "no Rex server is running at ") {
		return fmt.Errorf("%w: %w", terminal.ErrNoServer, err)
	}
	return err
}

// inspectBlock returns the block's session ID and window ID.
func (b *Backend) inspectBlock(paneID string) (blockInspect, error) {
	out, err := b.rex("block", "inspect", paneID, "--json")
	if err != nil {
		return blockInspect{}, stacktrace.Propagate(err, "failed to inspect Rex block '%v'", paneID)
	}
	return parseBlockInspect(out)
}

// WindowLocation returns the ID of the session and of the window that hold the
// block, and the window's place in the session's tab order, counted from 1. The
// place is 0 when Rex cannot say, which is logged: the IDs are still good.
func (b *Backend) WindowLocation(paneID string) (string, string, int, error) {
	info, err := b.inspectBlock(paneID)
	if err != nil {
		return "", "", 0, err
	}
	tabIndex := 0
	out, err := b.rex("window", "ls", "-s", info.SessionID, "--json")
	if err == nil {
		tabIndex, err = parseTabIndex(out, info.Block.WindowID)
	}
	if err != nil {
		b.logger.Printf("rex: cannot tell the tab position of window '%v': %v", info.Block.WindowID, err)
	}
	return info.SessionID, info.Block.WindowID, tabIndex, nil
}

// windowBlocks returns the block IDs sharing the window of the given block.
func (b *Backend) windowBlocks(info blockInspect) ([]string, error) {
	out, err := b.rex("window", "ls", "-s", info.SessionID, "--json")
	if err != nil {
		return nil, stacktrace.Propagate(err, "failed to list windows of Rex session '%v'", info.SessionID)
	}
	ids, found, err := parseWindowBlocks(out, info.Block.WindowID)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, stacktrace.NewError("Rex window '%v' not found in session '%v'", info.Block.WindowID, info.SessionID)
	}
	return ids, nil
}

// ShowWindow moves the block's window into session. When it is already there it
// is not moved, and is focused only when focus is true.
func (b *Backend) ShowWindow(paneID, session string, focus bool) error {
	if b.PaneInSession(paneID, session) {
		if focus {
			b.FocusWindow(paneID, session)
		}
		return nil
	}
	return b.moveWindow(paneID, session, focus)
}

// HideWindow moves the block's window back to the pool. It does nothing when
// the block is not in session.
func (b *Backend) HideWindow(paneID, session string) error {
	if !b.PaneInSession(paneID, session) {
		return nil
	}
	// Self-heal like tmux: the pool may have been deleted since startup.
	poolID, err := b.ensurePoolID()
	if err != nil {
		return err
	}
	return b.moveWindow(paneID, poolID, false)
}

func (b *Backend) moveWindow(paneID, toSession string, focus bool) error {
	info, err := b.inspectBlock(paneID)
	if err != nil {
		return err
	}
	args := []string{"window", "move", info.Block.WindowID, "-s", info.SessionID, "--to", toSession}
	if focus {
		args = append(args, "--focus")
	}
	if _, err := b.rex(args...); err != nil {
		return stacktrace.Propagate(err, "failed to move Rex window '%v' to session '%v'", info.Block.WindowID, toSession)
	}
	return nil
}

// FocusWindow makes the window holding paneID active in session. Best effort.
func (b *Backend) FocusWindow(paneID, session string) {
	info, err := b.inspectBlock(paneID)
	if err != nil {
		b.logger.Printf("rex: cannot focus window of '%v': %v", paneID, err)
		return
	}
	if _, err := b.rex("window", "focus", "-s", session, info.Block.WindowID); err != nil {
		b.logger.Printf("rex: cannot focus window '%v' in session '%v': %v", info.Block.WindowID, session, err)
	}
}

// maxLabelRunes is Rex's window label limit.
const maxLabelRunes = 128

// TitleCarriesStatus is true: Rex has no status bar, so the tab name is the
// only place a status emoji can show.
func (b *Backend) TitleCarriesStatus() bool { return true }

// isSpoofingRune reports bidirectional controls and line separators, which can
// visually reverse or spoof a tab title. Other format characters (notably the
// zero-width joiner, which multi-part emoji need) are deliberately kept.
func isSpoofingRune(r rune) bool {
	switch {
	case r >= 0x202A && r <= 0x202E, r >= 0x2066 && r <= 0x2069:
		return true
	}
	switch r {
	case 0x200E, 0x200F, 0x061C, 0x2028, 0x2029:
		return true
	}
	return false
}

// sanitizeLabel drops control and spoofing characters (a title may embed
// escapes or newlines; invalid UTF-8 becomes U+FFFD) and caps the result at Rex's label limit.
func sanitizeLabel(title string) string {
	out := make([]rune, 0, len(title))
	for _, r := range title {
		if unicode.IsControl(r) || isSpoofingRune(r) {
			continue
		}
		out = append(out, r)
		if len(out) == maxLabelRunes {
			break
		}
	}
	return string(out)
}

// SetTitle labels the block's window. Unlike tmux, it does not decline when
// the window holds more than one block: a Rex label belongs to the window, so
// a split (a side shell) must not freeze the status emoji. It returns
// (false, nil) only when the sanitized title is empty.
func (b *Backend) SetTitle(paneID, title string) (bool, error) {
	label := sanitizeLabel(title)
	if label == "" {
		return false, nil // nothing to show; leave the existing name alone
	}
	info, err := b.inspectBlock(paneID)
	if err != nil {
		return false, err
	}
	if _, err := b.rex("window", "rename", "-s", info.SessionID, info.Block.WindowID, "--", label); err != nil {
		return false, stacktrace.Propagate(err, "failed to rename Rex window '%v'", info.Block.WindowID)
	}
	return true, nil
}

// KillOtherPanesInWindow closes every other block in keepPaneID's window.
// Best effort: failures are logged.
func (b *Backend) KillOtherPanesInWindow(keepPaneID string) {
	info, err := b.inspectBlock(keepPaneID)
	if err != nil {
		b.logger.Printf("rex: cannot clean up side panes of '%v': %v", keepPaneID, err)
		return
	}
	ids, err := b.windowBlocks(info)
	if err != nil {
		b.logger.Printf("rex: cannot clean up side panes of '%v': %v", keepPaneID, err)
		return
	}
	for _, id := range ids {
		if id == keepPaneID {
			continue
		}
		if _, err := b.rex("block", "close", id); err != nil {
			b.logger.Printf("rex: cannot close side block '%v': %v", id, err)
		}
	}
}

// SendKeys translates tmux key names and sends them in order. Consecutive
// named keys share one send-key call; text goes to send on its own. A key Rex
// cannot send fails the whole call before anything is sent (the error wraps
// terminal.ErrUnsupportedKey).
func (b *Backend) SendKeys(paneID string, keys []string) error {
	// Translate everything first so a refused key sends nothing.
	items := make([]sendItem, len(keys))
	for i, name := range keys {
		it, err := translateSendKey(name)
		if err != nil {
			return err
		}
		items[i] = it
	}
	var batch []string
	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		args := append([]string{"send-key", "-b", paneID}, batch...)
		batch = nil
		if _, err := b.rex(args...); err != nil {
			return stacktrace.Propagate(err, "failed to send keys to Rex block '%v'", paneID)
		}
		return nil
	}
	for _, it := range items {
		if it.key != "" {
			batch = append(batch, it.key)
			continue
		}
		if err := flush(); err != nil {
			return err
		}
		// "--" keeps text that begins with a dash from being read as a flag.
		if _, err := b.rex("send", "-b", paneID, "--", it.text); err != nil {
			return stacktrace.Propagate(err, "failed to send text to Rex block '%v'", paneID)
		}
	}
	return flush()
}

// IsBlockID reports whether paneID is a Rex block ID ("block:<uuid>") rather
// than a tmux pane number. Callers that must pick a backend's behaviour from a
// stored pane ID use it.
func IsBlockID(paneID string) bool { return strings.HasPrefix(paneID, "block:") }

// Paste pastes text into the block as one bracketed paste, through the control
// API's block.event with a paste event. Rex wraps the text in the bracketed
// paste markers itself when the program in the block has asked for them (mode
// 2004; measured: ESC[200~ ... ESC[201~ reached a program that had enabled it,
// newlines intact). Rex is also observed to turn ESC and NUL in the text into
// spaces (observed live in review on 2026-12-13). Paste does not rely on that:
// it removes the two markers itself, repeatedly, until none remains, so text
// that joins into a marker once another is cut out cannot survive either. The
// text travels as JSON on stdin, never in argv or a shell string, so quotes,
// newlines and a leading dash are inert.
func (b *Backend) Paste(paneID, text string) error {
	if !IsBlockID(paneID) {
		return fmt.Errorf("%q is not a Rex block ID", paneID)
	}
	for {
		stripped := bracketedPasteMarkers.Replace(text)
		if stripped == text {
			break
		}
		text = stripped // each pass removes at least 6 bytes, so this ends
	}
	type payload struct {
		Text string `json:"text"`
	}
	type event struct {
		Type    string  `json:"type"`
		Payload payload `json:"payload"`
	}
	body, err := json.Marshal(struct {
		BlockID string `json:"block_id"`
		Event   event  `json:"event"`
	}{paneID, event{"paste", payload{text}}})
	if err != nil {
		return stacktrace.Propagate(err, "failed to encode paste event")
	}
	args := []string{"--autostart=false", "api", "call", "-s", paneID, "block.event", "-"}
	if _, err := b.runStdin(body, args...); err != nil {
		return stacktrace.Propagate(err, "failed to paste into Rex block '%v'", paneID)
	}
	return nil
}

// bracketedPasteMarkers removes the start and end markers of a bracketed paste.
var bracketedPasteMarkers = strings.NewReplacer("\x1b[200~", "", "\x1b[201~", "")

var _ terminal.Paster = (*Backend)(nil)

// compile-time check that Backend implements terminal.Backend.
var _ terminal.Backend = (*Backend)(nil)

// shellQuote single-quotes s for a POSIX shell.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// respawnScript is the sh -c script the replacement block runs: wait for the
// old block's child (oldPID, skipped when 0) to exit, then exec command through
// sh -c. The exec keeps the block's child PID equal to the program's PID, which
// pane reconciliation matches against wrapper PIDs.
func respawnScript(oldPID int, command string) string {
	run := "exec sh -c " + shellQuote(command)
	if oldPID <= 0 {
		return run
	}
	return "while kill -0 " + strconv.Itoa(oldPID) + " 2>/dev/null; do sleep 0.1; done; " + run
}

// RespawnPane emulates tmux respawn-pane, which Rex lacks. It splits a
// replacement block beside the old one with `rex split`, which (like `rex
// window new`) gives the block the login environment, whose PATH Rex builds
// from the system login PATH and the Rex server's own PATH, never the AgenC
// server's, and makes the command the block's child. The replacement waits for the old
// child to exit, then execs command. When the old program exits Rex closes
// its block, and the window survives because it holds the replacement. Rex
// block IDs are not reused, so the returned ID differs from paneID and the
// server persists it. A beforeRespawn error is returned unwrapped.
//
// beforeRespawn (which stops the old wrapper) normally runs after the split, so
// the window is never empty. When the old block has no child there is nothing
// for the replacement to wait on: it would start at once and could be killed
// by beforeRespawn's cleanup, so beforeRespawn runs first.
func (b *Backend) RespawnPane(paneID, command string, beforeRespawn func() error) (string, error) {
	out, err := b.rex("block", "inspect", paneID, "--json")
	if err != nil {
		return "", fmt.Errorf("rex pane %s no longer exists", paneID)
	}
	info, err := parseBlockInspect(out)
	if err != nil {
		return "", err
	}

	out, err = b.rex("block", "call", "-b", paneID, "process")
	if err != nil {
		return "", stacktrace.Propagate(err, "failed to read the process of Rex block '%v'", paneID)
	}
	oldPID, err := parseProcessPID(out)
	if err != nil {
		return "", err
	}

	stopFirst := oldPID <= 0
	if stopFirst && beforeRespawn != nil {
		if err := beforeRespawn(); err != nil {
			return "", err
		}
	}

	out, err = b.rex("split", "-s", info.SessionID, "-b", paneID, "--focus=false", "--json", "--",
		"sh", "-c", respawnScript(oldPID, command))
	if err != nil {
		return "", stacktrace.Propagate(err, "failed to split a replacement beside Rex block '%v'", paneID)
	}
	newID, err := parseCreatedBlockID(out)
	if err != nil {
		return "", err
	}

	if !stopFirst && beforeRespawn != nil {
		if err := beforeRespawn(); err != nil {
			b.closeBlock(newID)
			return "", err
		}
	}

	// The old block normally closes with its program; close it if it lingers.
	// Rex may close it between the check and the close, which is success.
	if b.PaneExists(paneID) {
		if _, err := b.rex("block", "close", paneID); err != nil && b.PaneExists(paneID) {
			return "", stacktrace.Propagate(err, "failed to close old Rex block '%v'", paneID)
		}
	}
	return newID, nil
}

// closeBlock closes a block, best effort.
func (b *Backend) closeBlock(blockID string) {
	if _, err := b.rex("block", "close", blockID); err != nil {
		b.logger.Printf("rex: cannot close block '%v': %v", blockID, err)
	}
}
