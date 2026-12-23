package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/odyssey/agenc/internal/rex"
	"github.com/odyssey/agenc/internal/server"
)

type newMissionHarness struct {
	created []server.CreateMissionRequest
	stdout  bytes.Buffer
	n       rexNewMission
}

func newNewMissionHarness(t *testing.T) *newMissionHarness {
	t.Helper()
	h := &newMissionHarness{}
	h.n = rexNewMission{
		// rexTestDirpath, when a test calls it first, points this at its
		// temporary config.
		agencDirpath: os.Getenv("AGENC_DIRPATH"),
		listRepos:    func() []string { return []string{"github.com/a/x", "github.com/b/y"} },
		resolveReference: func(_ context.Context, input string) (string, error) {
			return "github.com/resolved/" + input, nil
		},
		resolveTimeout: time.Minute,
		create: func(req server.CreateMissionRequest) (*server.MissionResponse, error) {
			h.created = append(h.created, req)
			return &server.MissionResponse{TerminalSessionID: "session:s", TerminalWindowID: "window:w", TerminalTabIndex: 4}, nil
		},
		stdout: &h.stdout,
	}
	return h
}

type decodedNewMissionItems struct {
	Title  string           `json:"title"`
	Native bool             `json:"native"`
	Items  []rexPaletteItem `json:"items"`
}

func TestNewMissionItems_Order(t *testing.T) {
	rexTestDirpath(t, "")
	h := newNewMissionHarness(t)
	out, err := h.n.renderItems()
	if err != nil {
		t.Fatal(err)
	}
	var got decodedNewMissionItems
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("invalid JSON %q: %v", out, err)
	}
	var ids []string
	for _, it := range got.Items {
		ids = append(ids, it.ID)
	}
	want := []string{"adjutant", "github", "repo:github.com/a/x", "repo:github.com/b/y", "blank"}
	if !slices.Equal(ids, want) {
		t.Errorf("ids = %v, want %v", ids, want)
	}
	if !got.Native {
		t.Error("native = false, want true")
	}
	if got.Title != "New Mission" {
		t.Errorf("title = %q", got.Title)
	}
	if got.Items[1].Title != "Github Repo" || got.Items[1].Subtitle != "Type a repo reference" {
		t.Errorf("github item = %+v", got.Items[1])
	}
	if got.Items[2].Title != "📦  a/x" {
		t.Errorf("repo title = %q, want the plain display name with the default icon", got.Items[2].Title)
	}
}

// Repo item titles follow the fzf New Mission list: the configured emoji and
// title, else the default icon and the name without github.com/.
func TestNewMissionItems_RepoTitlesUseConfiguredDisplay(t *testing.T) {
	rexTestDirpath(t, `repoConfig:
  github.com/b/y:
    emoji: "🔥"
    title: "Why"
`)
	h := newNewMissionHarness(t)
	out, err := h.n.renderItems()
	if err != nil {
		t.Fatal(err)
	}
	var got decodedNewMissionItems
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	titles := map[string]string{}
	for _, it := range got.Items {
		titles[it.ID] = it.Title
	}
	if titles["repo:github.com/a/x"] != "📦  a/x" {
		t.Errorf("unconfigured repo title = %q", titles["repo:github.com/a/x"])
	}
	if titles["repo:github.com/b/y"] != "🔥  Why" {
		t.Errorf("configured repo title = %q", titles["repo:github.com/b/y"])
	}
}

func TestNewMissionItems_NoANSI(t *testing.T) {
	rexTestDirpath(t, "")
	h := newNewMissionHarness(t)
	out, err := h.n.renderItems()
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(out, []byte{0x1b}) || strings.Contains(string(out), `\u001b`) {
		t.Errorf("output holds an escape: %q", out)
	}
}

func TestNewMissionItems_OverriddenNotNative(t *testing.T) {
	rexTestDirpath(t, `paletteCommands:
  newMission:
    command: "echo mine"
`)
	h := newNewMissionHarness(t)
	out, err := h.n.renderItems()
	if err != nil {
		t.Fatal(err)
	}
	var got decodedNewMissionItems
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	if got.Native || len(got.Items) != 0 {
		t.Errorf("native = %v, items = %v; want false and none", got.Native, got.Items)
	}
	if !strings.Contains(string(out), `"native":false`) || !strings.Contains(string(out), `"items":[]`) {
		t.Errorf("output = %q", out)
	}
}

func TestCreateMissionChoice(t *testing.T) {
	tests := []struct {
		choice  string
		want    rex.CreateSpec
		wantErr string
	}{
		{choice: "blank", want: rex.CreateSpec{}},
		{choice: "adjutant", want: rex.CreateSpec{Adjutant: true}},
		{choice: "repo:github.com/a/x", want: rex.CreateSpec{Repo: "github.com/a/x"}},
		{choice: "github:  a/b ", want: rex.CreateSpec{Repo: "github.com/resolved/a/b"}},
		{choice: "github:   ", wantErr: "Not a valid repo reference:"},
		{choice: "github:two words", wantErr: "Not a valid repo reference: two words"},
		{choice: "bogus", wantErr: "Unknown New Mission choice: bogus"},
	}
	for _, tt := range tests {
		t.Run(tt.choice, func(t *testing.T) {
			h := newNewMissionHarness(t)
			got, err := h.n.specFor(tt.choice)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Errorf("spec = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestCreateMission_PrintsLocationForBlock(t *testing.T) {
	h := newNewMissionHarness(t)
	if err := h.n.createMission("repo:github.com/a/x", "block:abc"); err != nil {
		t.Fatal(err)
	}
	if want := "{\"session_id\":\"session:s\",\"window_id\":\"window:w\",\"tab_index\":4}\n"; h.stdout.String() != want {
		t.Errorf("stdout = %q, want %q", h.stdout.String(), want)
	}
	if len(h.created) != 1 || h.created[0].Repo != "github.com/a/x" || h.created[0].CallingPane != "block:abc" {
		t.Errorf("created = %+v", h.created)
	}
}

func TestCreateMission_ResolveErrorCreatesNothing(t *testing.T) {
	h := newNewMissionHarness(t)
	h.n.resolveReference = func(context.Context, string) (string, error) { return "", errors.New("no such repo") }
	if err := h.n.createMission("github:a/b", "block:abc"); err == nil {
		t.Fatal("want an error")
	}
	if len(h.created) != 0 || h.stdout.Len() != 0 {
		t.Errorf("created %v, stdout %q", h.created, h.stdout.String())
	}
}

// A reference that takes too long to resolve fails with a one-line message
// well before Rex's own limit, and creates nothing.
func TestCreateMission_SlowResolveTimesOut(t *testing.T) {
	h := newNewMissionHarness(t)
	release := make(chan struct{})
	defer close(release)
	resolveCtx := make(chan context.Context, 1)
	h.n.resolveReference = func(ctx context.Context, input string) (string, error) {
		resolveCtx <- ctx
		select {
		case <-ctx.Done():
			// As mission.EnsureRepoClone does: the context's error,
			// wrapped by a library that does not unwrap.
			return "", fmt.Errorf("clone stopped: %v", ctx.Err())
		case <-release:
			return "github.com/resolved/" + input, nil
		}
	}
	h.n.resolveTimeout = 20 * time.Millisecond
	start := time.Now()
	err := h.n.createMission("github:a/b", "block:abc")
	if err == nil || err.Error() != "Fetching a/b took too long; try again." {
		t.Fatalf("err = %v", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Errorf("took %v, want about the timeout", elapsed)
	}
	if len(h.created) != 0 || h.stdout.Len() != 0 {
		t.Errorf("created %v, stdout %q", h.created, h.stdout.String())
	}
	// The resolve was told to stop, so a clone it started does not outlive
	// this command.
	select {
	case ctx := <-resolveCtx:
		if ctx.Err() == nil {
			t.Error("the resolve's context is still live after the timeout")
		}
	default:
		t.Error("resolveReference was never called")
	}
}

// The production timeout leaves room under the 25 s the generated agenc.lua
// waits for create-mission.
func TestRexReferenceResolveTimeout_UnderLuaLimit(t *testing.T) {
	if rexReferenceResolveTimeout <= 0 || rexReferenceResolveTimeout > 20*time.Second {
		t.Errorf("rexReferenceResolveTimeout = %v", rexReferenceResolveTimeout)
	}
	if got := newRexNewMission().resolveTimeout; got != rexReferenceResolveTimeout {
		t.Errorf("newRexNewMission().resolveTimeout = %v", got)
	}
}
