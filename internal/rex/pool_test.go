package rex

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// poolRex models the part of a Rex server the pool depends on: sessions with a
// fixed ID and a changeable label, and which session each window opened in.
type poolRex struct {
	t        *testing.T
	sessions []sessionInfo
	created  int
	windows  map[string][]string // session ID -> block IDs
	lsErr    error
}

func newPoolRex(t *testing.T, sessions ...sessionInfo) *poolRex {
	return &poolRex{t: t, sessions: sessions, windows: map[string][]string{}}
}

// resolve finds a session by ID or label, as Rex's -s and --to do.
func (r *poolRex) resolve(target string) (string, error) {
	for _, s := range r.sessions {
		if s.ID == target || s.Label == target {
			return s.ID, nil
		}
	}
	return "", fmt.Errorf("no session %q", target)
}

func (r *poolRex) rename(id, label string) {
	for i := range r.sessions {
		if r.sessions[i].ID == id {
			r.sessions[i].Label = label
			return
		}
	}
	r.t.Fatalf("rename: no session %q", id)
}

func (r *poolRex) kill(id string) {
	r.sessions = slices.DeleteFunc(r.sessions, func(s sessionInfo) bool { return s.ID == id })
	delete(r.windows, id)
}

func (r *poolRex) json(v any) ([]byte, error) {
	data, err := json.Marshal(v)
	if err != nil {
		r.t.Fatal(err)
	}
	return data, nil
}

func (r *poolRex) run(args ...string) ([]byte, error) {
	args = args[1:] // --autostart=false
	switch {
	case args[0] == "ls":
		if r.lsErr != nil {
			return nil, r.lsErr
		}
		return r.json(map[string]any{"sessions": r.sessions})
	case args[0] == "new":
		r.created++
		s := sessionInfo{ID: fmt.Sprintf("session:new-%d", r.created), Label: args[1]}
		r.sessions = append(r.sessions, s)
		return r.json(map[string]any{"session_id": s.ID})
	case args[0] == "window" && args[1] == "new":
		id, err := r.resolve(args[3])
		if err != nil {
			return nil, err
		}
		block := "block:" + args[4]
		r.windows[id] = append(r.windows[id], block)
		return r.json(map[string]any{"block_ids": []string{block}})
	case args[0] == "window" && args[1] == "ls":
		blocks := []blockRef{}
		for _, b := range r.windows[args[3]] {
			blocks = append(blocks, blockRef{BlockID: b})
		}
		return r.json(map[string]any{"windows": []any{map[string]any{"window_id": "window:x", "layers": []any{map[string]any{"blocks": blocks}}}}})
	case args[0] == "window" && args[1] == "move":
		from, to := args[4], args[6]
		id, err := r.resolve(to)
		if err != nil {
			return nil, err
		}
		block := "block:" + args[2][len("window:"):]
		r.windows[from] = slices.DeleteFunc(r.windows[from], func(b string) bool { return b == block })
		r.windows[id] = append(r.windows[id], block)
		return nil, nil
	case args[0] == "block" && args[1] == "inspect":
		for id, blocks := range r.windows {
			if slices.Contains(blocks, args[2]) {
				return r.json(map[string]any{"session_id": id, "block": map[string]any{"window_id": "window:" + args[2][len("block:"):]}})
			}
		}
		return nil, fmt.Errorf("no block %q", args[2])
	case args[0] == "block" && args[1] == "rename":
		_, err := r.resolve(args[3])
		return nil, err
	}
	return nil, fmt.Errorf("unexpected rex call: %v", args)
}

// backend returns a backend on this fake that keeps its pool ID at idFilepath.
// A second call with the same path stands for a restarted AgenC server.
func (r *poolRex) backend(idFilepath string) *Backend {
	b := NewBackend("pool", idFilepath, nopLogger{})
	b.run = r.run
	return b
}

func mustOpen(t *testing.T, b *Backend, window string) {
	t.Helper()
	if _, err := b.CreatePoolWindow(window, "true"); err != nil {
		t.Fatal(err)
	}
}

func checkWindows(t *testing.T, r *poolRex, sessionID string, want ...string) {
	t.Helper()
	if got := r.windows[sessionID]; !slices.Equal(got, want) {
		t.Errorf("windows of %s = %v, want %v (all: %v)", sessionID, got, want, r.windows)
	}
}

// A renamed pool stays the pool: the next mission's window lands in it and no
// second pool is made, in the same AgenC server and in a restarted one.
func TestRenamedPoolIsStillThePool(t *testing.T) {
	r := newPoolRex(t)
	idFilepath := filepath.Join(t.TempDir(), "pool-id")
	b := r.backend(idFilepath)
	mustOpen(t, b, "m1")
	poolID := r.sessions[0].ID

	r.rename(poolID, "my missions")
	mustOpen(t, b, "m2")
	mustOpen(t, r.backend(idFilepath), "m3")

	checkWindows(t, r, poolID, "block:m1", "block:m2", "block:m3")
	if r.created != 1 || len(r.sessions) != 1 {
		t.Errorf("created %d sessions, have %v; want the one pool", r.created, r.sessions)
	}
}

// Another session that takes the pool's label does not become the pool while
// the real one is alive.
func TestPoolIDWinsOverLabel(t *testing.T) {
	r := newPoolRex(t)
	b := r.backend(filepath.Join(t.TempDir(), "pool-id"))
	mustOpen(t, b, "m1")
	poolID := r.sessions[0].ID
	r.rename(poolID, "renamed")
	r.sessions = append([]sessionInfo{{ID: "session:other", Label: "pool"}}, r.sessions...)

	mustOpen(t, b, "m2")
	checkWindows(t, r, poolID, "block:m1", "block:m2")
	checkWindows(t, r, "session:other")
}

// When the pool session no longer exists a new one is made and remembered.
func TestNewPoolWhenTheOldOneIsGone(t *testing.T) {
	r := newPoolRex(t)
	idFilepath := filepath.Join(t.TempDir(), "pool-id")
	b := r.backend(idFilepath)
	mustOpen(t, b, "m1")
	oldID := r.sessions[0].ID
	r.kill(oldID)

	mustOpen(t, b, "m2")
	if r.created != 2 || len(r.sessions) != 1 || r.sessions[0].ID == oldID {
		t.Fatalf("created %d sessions, have %v; want one new pool", r.created, r.sessions)
	}
	newID := r.sessions[0].ID
	r.rename(newID, "renamed")
	mustOpen(t, r.backend(idFilepath), "m3")
	checkWindows(t, r, newID, "block:m2", "block:m3")
}

// A pool made before AgenC recorded its ID is adopted by its label, and is
// then recognised after a rename.
func TestExistingPoolIsAdoptedByLabel(t *testing.T) {
	r := newPoolRex(t, sessionInfo{ID: "session:old", Label: "pool"})
	idFilepath := filepath.Join(t.TempDir(), "pool-id")
	if err := r.backend(idFilepath).EnsurePool(); err != nil {
		t.Fatal(err)
	}
	r.rename("session:old", "renamed")
	mustOpen(t, r.backend(idFilepath), "m1")
	checkWindows(t, r, "session:old", "block:m1")
	if r.created != 0 {
		t.Errorf("created %d sessions, want none", r.created)
	}
}

// A detached window goes back to the renamed pool, and windows there do not
// count as shown in a user's session.
func TestHideAndLinkedSessionsFollowARenamedPool(t *testing.T) {
	r := newPoolRex(t, sessionInfo{ID: "session:w", Label: "work"})
	b := r.backend(filepath.Join(t.TempDir(), "pool-id"))
	mustOpen(t, b, "m1")
	poolID := r.sessions[1].ID
	r.rename(poolID, "renamed")
	r.windows["session:w"] = []string{"block:m2"}

	linked, err := b.LinkedSessions()
	if err != nil {
		t.Fatal(err)
	}
	if len(linked) != 1 || !slices.Equal(linked["block:m2"], []string{"work"}) {
		t.Errorf("LinkedSessions = %v, want only block:m2 in work", linked)
	}
	if err := b.HideWindow("block:m2", "work"); err != nil {
		t.Fatal(err)
	}
	checkWindows(t, r, poolID, "block:m1", "block:m2")
}

// A failed session list says nothing about the pool, so no pool is made and
// the recorded ID is kept.
func TestPoolIsKeptWhenSessionsCannotBeListed(t *testing.T) {
	r := newPoolRex(t)
	idFilepath := filepath.Join(t.TempDir(), "pool-id")
	b := r.backend(idFilepath)
	mustOpen(t, b, "m1")
	poolID := r.sessions[0].ID
	r.rename(poolID, "renamed")

	r.lsErr = fmt.Errorf("rex is down")
	if _, err := b.CreatePoolWindow("m2", "true"); err == nil {
		t.Error("CreatePoolWindow must fail when sessions cannot be listed")
	}
	r.lsErr = nil
	mustOpen(t, r.backend(idFilepath), "m3")
	checkWindows(t, r, poolID, "block:m1", "block:m3")
}

// If the ID cannot be written, this server still follows the pool by ID.
func TestPoolIDHeldInMemoryWhenItCannotBeSaved(t *testing.T) {
	r := newPoolRex(t)
	idFilepath := filepath.Join(t.TempDir(), "missing-dir", "pool-id")
	b := r.backend(idFilepath)
	mustOpen(t, b, "m1")
	if _, err := os.Stat(idFilepath); !os.IsNotExist(err) {
		t.Fatalf("the ID file should not exist: %v", err)
	}
	poolID := r.sessions[0].ID
	r.rename(poolID, "renamed")
	mustOpen(t, b, "m2")
	checkWindows(t, r, poolID, "block:m1", "block:m2")
}
