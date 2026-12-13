package terminal

import (
	"errors"
	"reflect"
	"testing"
)

var _ Backend = (*Fake)(nil)

func TestFakeShowHideRoundTrip(t *testing.T) {
	f := NewFake()
	id, err := f.CreatePoolWindow("abc", "cmd")
	if err != nil {
		t.Fatalf("CreatePoolWindow: %v", err)
	}
	if err := f.ShowWindow(id, "agenc", true); err != nil {
		t.Fatalf("ShowWindow: %v", err)
	}
	got, err := f.LinkedSessions()
	if err != nil {
		t.Fatalf("LinkedSessions: %v", err)
	}
	if want := []string{"agenc"}; !reflect.DeepEqual(got[id], want) {
		t.Fatalf("LinkedSessions()[%q] = %v, want %v", id, got[id], want)
	}
	if !f.PaneInSession(id, "agenc") {
		t.Errorf("PaneInSession(%q, agenc) = false, want true", id)
	}

	if err := f.HideWindow(id, "agenc"); err != nil {
		t.Fatalf("HideWindow: %v", err)
	}
	got, _ = f.LinkedSessions()
	if _, ok := got[id]; ok {
		t.Fatalf("LinkedSessions still has %q after HideWindow: %v", id, got)
	}
	if f.PaneInSession(id, "agenc") {
		t.Errorf("PaneInSession after HideWindow = true, want false")
	}
}

func TestFakeLinkedSessionsExcludesPool(t *testing.T) {
	f := NewFake()
	id, _ := f.CreatePoolWindow("abc", "cmd")
	got, _ := f.LinkedSessions()
	if _, ok := got[id]; ok {
		t.Fatalf("pool-only pane %q present in LinkedSessions: %v", id, got)
	}
	panes, _ := f.ListMissionPanes(false)
	if len(panes) != 1 || panes[0].PaneID != id {
		t.Fatalf("ListMissionPanes = %v, want one pane %q", panes, id)
	}
}

func TestFakeDestroyWindowRemovesPaneEverywhere(t *testing.T) {
	f := NewFake()
	id, _ := f.CreatePoolWindow("abc", "cmd")
	_ = f.ShowWindow(id, "agenc", false)
	if err := f.DestroyWindow(id); err != nil {
		t.Fatalf("DestroyWindow: %v", err)
	}
	if panes, _ := f.ListMissionPanes(false); len(panes) != 0 {
		t.Errorf("ListMissionPanes after destroy = %v, want empty", panes)
	}
	if got, _ := f.LinkedSessions(); len(got) != 0 {
		t.Errorf("LinkedSessions after destroy = %v, want empty", got)
	}
}

func TestFakeRespawnPane(t *testing.T) {
	f := NewFake()
	id, _ := f.CreatePoolWindow("abc", "cmd")

	// Empty RespawnNewID returns the input pane ID; the hook runs first.
	hooked := false
	got, err := f.RespawnPane(id, "new", func() error { hooked = true; return nil })
	if err != nil || got != id || !hooked {
		t.Fatalf("RespawnPane = (%q, %v) hooked=%v, want (%q, nil) hooked", got, err, hooked, id)
	}

	f.RespawnNewID = "99"
	if got, _ := f.RespawnPane(id, "new", nil); got != "99" {
		t.Errorf("RespawnPane with RespawnNewID = %q, want 99", got)
	}

	// A failing hook aborts before respawning.
	boom := errors.New("boom")
	if _, err := f.RespawnPane(id, "new", func() error { return boom }); !errors.Is(err, boom) {
		t.Fatalf("RespawnPane hook error = %v, want boom", err)
	}
	if f.Respawned[id] != 2 {
		t.Errorf("Respawned[%q] = %d, want 2 (failed hook must not respawn)", id, f.Respawned[id])
	}
}

func TestFakeErrInjectionAndCalls(t *testing.T) {
	f := NewFake()
	boom := errors.New("boom")
	f.Err = map[string]error{"EnsurePool": boom}
	if err := f.EnsurePool(); !errors.Is(err, boom) {
		t.Fatalf("EnsurePool = %v, want boom", err)
	}
	if want := []string{"EnsurePool"}; !reflect.DeepEqual(f.Calls, want) {
		t.Errorf("Calls = %v, want %v", f.Calls, want)
	}
}

func TestFakeSetTitle(t *testing.T) {
	f := NewFake()
	id, _ := f.CreatePoolWindow("abc", "cmd")
	applied, err := f.SetTitle(id, "t")
	if err != nil || !applied {
		t.Fatalf("SetTitle = (%v, %v), want (true, nil)", applied, err)
	}
	if f.Titles[id] != "t" {
		t.Errorf("Titles[%q] = %q, want t", id, f.Titles[id])
	}
	f.NotSolePane[id] = true
	if applied, _ := f.SetTitle(id, "u"); applied || f.Titles[id] != "t" {
		t.Errorf("SetTitle on a non-sole pane applied=%v title=%q, want false and unchanged", applied, f.Titles[id])
	}
}

func TestFakePaneExistsAnywhere(t *testing.T) {
	f := NewFake()
	id, _ := f.CreatePoolWindow("abc", "cmd")
	if !f.PaneExists(id) {
		t.Errorf("PaneExists(%q) = false for a live pane", id)
	}
	if f.PaneExists("nope") {
		t.Errorf("PaneExists(unknown) = true")
	}
	if err := f.DestroyWindow(id); err != nil {
		t.Fatalf("DestroyWindow: %v", err)
	}
	if f.PaneExists(id) {
		t.Errorf("PaneExists after destroy = true")
	}
	id2, _ := f.CreatePoolWindow("def", "cmd")
	f.Err["PaneExists"] = errors.New("boom")
	if f.PaneExists(id2) {
		t.Errorf("PaneExists with injected error = true, want false")
	}
}

func TestFakeRespawnNewIDMovesMembership(t *testing.T) {
	f := NewFake()
	old, _ := f.CreatePoolWindow("abc", "cmd")
	if err := f.ShowWindow(old, "work", false); err != nil {
		t.Fatalf("ShowWindow: %v", err)
	}
	f.RespawnNewID = "new"
	got, err := f.RespawnPane(old, "cmd", nil)
	if err != nil || got != "new" {
		t.Fatalf("RespawnPane = %q, %v; want new", got, err)
	}
	if f.PaneExists(old) {
		t.Errorf("old pane still exists after respawn to a new ID")
	}
	if !f.PaneExists("new") || !f.PaneInSession("new", "work") {
		t.Errorf("new pane did not inherit pool and session membership")
	}
	if err := f.ShowWindow("new", "other", false); err != nil {
		t.Errorf("ShowWindow on new ID: %v", err)
	}
	panes, _ := f.ListMissionPanes(false)
	if len(panes) != 1 || panes[0].PaneID != "new" {
		t.Errorf("ListMissionPanes = %v, want only new", panes)
	}
}

func TestFakeSessionOfPane(t *testing.T) {
	f := NewFake()
	id, _ := f.CreatePoolWindow("abc", "cmd")

	if got, err := f.SessionOfPane(id); err != nil || got != f.PoolName {
		t.Errorf("hidden pane: SessionOfPane = %q, %v; want pool %q", got, err, f.PoolName)
	}
	_ = f.ShowWindow(id, "agenc", false)
	if got, err := f.SessionOfPane(id); err != nil || got != "agenc" {
		t.Errorf("shown pane: SessionOfPane = %q, %v; want agenc", got, err)
	}
	if _, err := f.SessionOfPane("nope"); err == nil {
		t.Error("unknown pane: want error")
	}
	f.Err["SessionOfPane"] = errors.New("boom")
	if _, err := f.SessionOfPane(id); err == nil {
		t.Error("injected error: want error")
	}
}

func TestFakeTitleCarriesStatusFollowsField(t *testing.T) {
	f := NewFake()
	if f.TitleCarriesStatus() {
		t.Fatal("zero Fake should report false")
	}
	f.CarriesStatus = true
	if !f.TitleCarriesStatus() {
		t.Fatal("Fake with CarriesStatus=true should report true")
	}
}
