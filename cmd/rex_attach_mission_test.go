package cmd

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/odyssey/agenc/internal/database"
	"github.com/odyssey/agenc/internal/server"
)

// fakeMissionSearchClient serves missions and full-text results from memory.
type fakeMissionSearchClient struct {
	missions []*database.Mission
	// results is what SearchMissions returns for any query.
	results []server.SearchMissionsResponse
	queries []string
}

func (f *fakeMissionSearchClient) ListMissions(server.ListMissionsRequest) ([]*database.Mission, error) {
	// Hand out copies: the caller sorts in place.
	return slices.Clone(f.missions), nil
}

func (f *fakeMissionSearchClient) SearchMissions(query string, limit int) ([]server.SearchMissionsResponse, error) {
	f.queries = append(f.queries, query)
	return f.results, nil
}

func (f *fakeMissionSearchClient) GetMission(id string) (*database.Mission, error) {
	for _, m := range f.missions {
		if m.ID == id || m.ShortID == id {
			return m, nil
		}
	}
	return nil, errors.New("mission not found")
}

func testMission(n int, sessionName, repo string, at time.Time) *database.Mission {
	id := fmt.Sprintf("%08x-0000-4000-8000-000000000000", n)
	return &database.Mission{
		ID:                   id,
		ShortID:              id[:8],
		Status:               "archived",
		GitRepo:              repo,
		ResolvedSessionTitle: sessionName,
		CreatedAt:            at,
	}
}

type attachHarness struct {
	client   *fakeMissionSearchClient
	attached []string
	blocks   []string
	stdout   bytes.Buffer
	a        rexAttachMission
}

func newAttachHarness(t *testing.T, missions ...*database.Mission) *attachHarness {
	t.Helper()
	h := &attachHarness{client: &fakeMissionSearchClient{missions: missions}}
	h.a = rexAttachMission{
		agencDirpath: os.Getenv("AGENC_DIRPATH"),
		client:       h.client,
		attach: func(missionID, block string) (*server.AttachResponse, error) {
			h.attached = append(h.attached, missionID)
			h.blocks = append(h.blocks, block)
			return &server.AttachResponse{Status: "attached", TerminalSessionID: "session:s", TerminalWindowID: "window:w", TerminalTabIndex: 4}, nil
		},
		stdout: &h.stdout,
	}
	return h
}

type decodedAttachItems struct {
	Native bool             `json:"native"`
	Items  []rexPaletteItem `json:"items"`
}

func decodeAttachItems(t *testing.T, out []byte) decodedAttachItems {
	t.Helper()
	var got decodedAttachItems
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("invalid JSON %q: %v", out, err)
	}
	if got.Items == nil {
		t.Fatalf("items is null, want an array: %q", out)
	}
	return got
}

func TestAttachMissionItems_ListsMissionsMostRecentFirst(t *testing.T) {
	rexTestDirpath(t, "")
	now := time.Now()
	older := testMission(1, "Older work", "github.com/a/x", now.Add(-time.Hour))
	newer := testMission(2, "", "github.com/b/y", now)
	newer.Prompt = "fix   the\nbuild"
	h := newAttachHarness(t, older, newer)

	out, err := h.a.renderItems("")
	if err != nil {
		t.Fatal(err)
	}
	got := decodeAttachItems(t, out)
	if !got.Native {
		t.Error("native = false, want true")
	}
	if len(got.Items) != 2 {
		t.Fatalf("items = %+v, want 2", got.Items)
	}
	first := got.Items[0]
	if first.ID != newer.ID {
		t.Errorf("first id = %q, want the newer mission's full UUID %q", first.ID, newer.ID)
	}
	if first.Title != "fix the build" {
		t.Errorf("title = %q, want the prompt with whitespace collapsed when there is no session name", first.Title)
	}
	// The status and short ID share the quieter second line with the repo,
	// so nothing at the row's far end narrows the mission name.
	if want := "b/y · ARCHIVED · " + newer.ShortID; first.Subtitle != want {
		t.Errorf("subtitle = %q, want %q", first.Subtitle, want)
	}
	if first.Detail != "" {
		t.Errorf("detail = %q, want none so the title keeps the whole first line", first.Detail)
	}
	if got.Items[1].Title != "Older work" {
		t.Errorf("second title = %q, want the session name", got.Items[1].Title)
	}
}

func TestAttachMissionItems_NoANSI(t *testing.T) {
	rexTestDirpath(t, `repoConfig:
  github.com/a/x:
    emoji: "🔥"
`)
	m := testMission(1, "title", "github.com/a/x", time.Now())
	h := newAttachHarness(t, m)
	h.client.results = []server.SearchMissionsResponse{{MissionID: m.ID, ShortID: m.ShortID, Snippet: ">>>hit<<<", GitRepo: m.GitRepo}}
	for _, query := range []string{"", "hit"} {
		out, err := h.a.renderItems(query)
		if err != nil {
			t.Fatal(err)
		}
		if len(decodeAttachItems(t, out).Items) == 0 {
			t.Fatalf("query %q rendered no items, so the check would inspect nothing", query)
		}
		if bytes.Contains(out, []byte{0x1b}) || strings.Contains(string(out), `\u001b`) {
			t.Errorf("query %q: output holds an escape: %q", query, out)
		}
	}
}

func TestAttachMissionItems_CapsAtRexLimit(t *testing.T) {
	rexTestDirpath(t, "")
	now := time.Now()
	var missions []*database.Mission
	for i := 0; i < rexPickMaxItems+5; i++ {
		missions = append(missions, testMission(i, "m", "", now.Add(-time.Duration(i)*time.Minute)))
	}
	h := newAttachHarness(t, missions...)
	out, err := h.a.renderItems("")
	if err != nil {
		t.Fatal(err)
	}
	got := decodeAttachItems(t, out)
	if len(got.Items) != rexPickMaxItems {
		t.Errorf("got %d items, want %d", len(got.Items), rexPickMaxItems)
	}
	if rexPickMaxItems != 2000 {
		t.Errorf("rexPickMaxItems = %d, want Rex's limit of 2000", rexPickMaxItems)
	}
	if got.Items[0].ID != missions[0].ID {
		t.Errorf("first item = %q, want the newest mission kept", got.Items[0].ID)
	}
}

func TestAttachMissionItems_OverriddenNotNative(t *testing.T) {
	rexTestDirpath(t, `paletteCommands:
  switchMission:
    command: "echo mine"
`)
	h := newAttachHarness(t, testMission(1, "t", "", time.Now()))
	out, err := h.a.renderItems("")
	if err != nil {
		t.Fatal(err)
	}
	got := decodeAttachItems(t, out)
	if got.Native || len(got.Items) != 0 {
		t.Errorf("native = %v, items = %v; want false and none", got.Native, got.Items)
	}
}

func TestAttachMissionItems_QueryUsesFullTextSearch(t *testing.T) {
	rexTestDirpath(t, "")
	now := time.Now()
	a := testMission(1, "alpha", "", now)
	b := testMission(2, "beta", "", now.Add(-time.Hour))
	h := newAttachHarness(t, a, b)
	h.client.results = []server.SearchMissionsResponse{{MissionID: b.ID, ShortID: b.ShortID, Snippet: "deep in the transcript"}}

	out, err := h.a.renderItems("transcript words")
	if err != nil {
		t.Fatal(err)
	}
	got := decodeAttachItems(t, out)
	if !slices.Equal(h.client.queries, []string{"transcript words"}) {
		t.Errorf("full-text queries = %v", h.client.queries)
	}
	if len(got.Items) != 1 || got.Items[0].ID != b.ID {
		t.Errorf("items = %+v, want only the full-text hit %s", got.Items, b.ID)
	}
}

// TestAttachMissionItems_QueryHitsAreMostRecentFirst pins the order of
// several full-text hits: most recent activity first, as mission search-fzf
// sorts them, not the order the search ranked them in.
func TestAttachMissionItems_QueryHitsAreMostRecentFirst(t *testing.T) {
	rexTestDirpath(t, "")
	now := time.Now().UTC().Truncate(time.Second)
	old := testMission(1, "old", "", now.Add(-48*time.Hour))
	mid := testMission(2, "mid", "", now.Add(-24*time.Hour))
	recent := testMission(3, "recent", "", now.Add(-2*time.Hour))
	h := newAttachHarness(t, old, mid, recent)
	prompted := now.Add(-time.Minute).Format(time.RFC3339)
	// Ranked old, recent, mid; old was prompted a minute ago, so it is the
	// most recent of all by activity.
	h.client.results = []server.SearchMissionsResponse{
		{MissionID: mid.ID, ShortID: mid.ShortID, CreatedAt: mid.CreatedAt.Format(time.RFC3339)},
		{MissionID: old.ID, ShortID: old.ShortID, CreatedAt: old.CreatedAt.Format(time.RFC3339), LastUserPromptAt: &prompted},
		{MissionID: recent.ID, ShortID: recent.ShortID, CreatedAt: recent.CreatedAt.Format(time.RFC3339)},
	}

	out, err := h.a.renderItems("zzz-transcript-only")
	if err != nil {
		t.Fatal(err)
	}
	got := decodeAttachItems(t, out)
	var ids []string
	for _, it := range got.Items {
		ids = append(ids, it.ID)
	}
	if want := []string{old.ID, recent.ID, mid.ID}; !slices.Equal(ids, want) {
		t.Errorf("item order = %v, want %v (most recent activity first)", ids, want)
	}
}

func TestAttachMissionItems_QueryWithNoHitsIsEmpty(t *testing.T) {
	rexTestDirpath(t, "")
	h := newAttachHarness(t, testMission(1, "alpha", "github.com/a/x", time.Now()))
	out, err := h.a.renderItems("nothing-matches-this")
	if err != nil {
		t.Fatal(err)
	}
	got := decodeAttachItems(t, out)
	if !got.Native || len(got.Items) != 0 {
		t.Errorf("native = %v, items = %v; want true and none", got.Native, got.Items)
	}
	if !strings.Contains(string(out), `"items":[]`) {
		t.Errorf("output %q does not carry an empty items array", out)
	}
}

func TestAttachMission_PrintsLocation(t *testing.T) {
	rexTestDirpath(t, "")
	h := newAttachHarness(t)
	if err := h.a.attachMission("11111111-0000-4000-8000-000000000000", "block:b1"); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(h.attached, []string{"11111111-0000-4000-8000-000000000000"}) || !slices.Equal(h.blocks, []string{"block:b1"}) {
		t.Errorf("attached %v from blocks %v", h.attached, h.blocks)
	}
	if got, want := h.stdout.String(), `{"session_id":"session:s","window_id":"window:w","tab_index":4}`+"\n"; got != want {
		t.Errorf("stdout = %q, want %q", got, want)
	}
}

func TestAttachMission_FailureIsReturnedAndPrintsNothing(t *testing.T) {
	rexTestDirpath(t, "")
	h := newAttachHarness(t)
	h.a.attach = func(string, string) (*server.AttachResponse, error) {
		return nil, errors.New("mission not found: x")
	}
	err := h.a.attachMission("x", "block:b1")
	if err == nil || rexActionFailureMessage(err) != "mission not found: x" {
		t.Errorf("err = %v, want the server's message as is", err)
	}
	if h.stdout.Len() != 0 {
		t.Errorf("stdout = %q, want nothing", h.stdout.String())
	}
}

func TestRexAttachItem_NoRepoShowsStatusAndShortID(t *testing.T) {
	m := testMission(3, "Blank work", "", time.Now())
	item := rexAttachItem(m, nil)
	if want := "ARCHIVED · " + m.ShortID; item.Subtitle != want {
		t.Errorf("subtitle = %q, want %q (no repo placeholder)", item.Subtitle, want)
	}
	if item.Detail != "" {
		t.Errorf("detail = %q, want none", item.Detail)
	}
}
