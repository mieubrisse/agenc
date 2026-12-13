package tmux

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/odyssey/agenc/internal/terminal"
)

func TestParsePaneSessions(t *testing.T) {
	out := "agenc-pool %1\nagenc %1\nwork %1\nagenc-pool %2\nbadline\n"
	got := parsePaneSessions(out, "agenc-pool")
	want := map[string][]string{"1": {"agenc", "work"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestParsePaneSessionsEmpty(t *testing.T) {
	got := parsePaneSessions("", "agenc-pool")
	if got == nil || len(got) != 0 {
		t.Fatalf("want empty non-nil map, got %#v", got)
	}
}

func TestParsePanePIDs(t *testing.T) {
	got := parsePanePIDs("%3 123\n%4 x\n")
	want := []terminal.PaneInfo{{PaneID: "3", PID: 123}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestFindWindowIndex(t *testing.T) {
	out := "%7 2\n%8 5\n"
	if got := findWindowIndex(out, "8"); got != "5" {
		t.Fatalf("got %q, want 5", got)
	}
	if got := findWindowIndex(out, "9"); got != "" {
		t.Fatalf("got %q, want empty", got)
	}
}

type testLogger struct{}

func (testLogger) Printf(string, ...any) {}

func TestRespawnPaneRestoresRemainOnExitWhenStopFails(t *testing.T) {
	b := NewBackend("agenc-pool", testLogger{})
	var calls []string
	fake := func(args ...string) ([]byte, error) {
		calls = append(calls, strings.Join(args, " "))
		if len(args) > 0 && args[0] == "display-message" {
			if args[len(args)-1] == "#{pane_id}" {
				return []byte("%5\n"), nil
			}
			return []byte("@2\n"), nil
		}
		return nil, nil
	}
	b.run = fake
	b.runCombined = fake

	stopErr := errors.New("stop failed")
	_, err := b.RespawnPane("5", "cmd", func() error { return stopErr })
	if !errors.Is(err, stopErr) {
		t.Fatalf("want stop error, got %v", err)
	}
	var restored bool
	for _, c := range calls {
		if strings.HasPrefix(c, "respawn-pane") {
			t.Fatalf("respawn-pane must not run after a failed stop: %v", calls)
		}
		if c == "set-option -w -t @2 remain-on-exit off" {
			restored = true
		}
	}
	if !restored {
		t.Fatalf("remain-on-exit off not restored: %v", calls)
	}
}

func TestSessionOfPaneAsksTmuxForTheSessionName(t *testing.T) {
	b := NewBackend("agenc-pool", testLogger{})
	var calls []string
	b.run = func(args ...string) ([]byte, error) {
		calls = append(calls, strings.Join(args, " "))
		return []byte("agenc\n"), nil
	}
	got, err := b.SessionOfPane("42")
	if err != nil || got != "agenc" {
		t.Fatalf("SessionOfPane = %q, %v; want agenc", got, err)
	}
	want := []string{"display-message -p -t %42 #{session_name}"}
	if !reflect.DeepEqual(calls, want) {
		t.Fatalf("tmux calls = %v, want %v", calls, want)
	}
}

func TestTmuxTitleCarriesStatusIsFalse(t *testing.T) {
	if NewBackend("pool", nil).TitleCarriesStatus() {
		t.Fatal("tmux titles do not carry status; the status bar does")
	}
}
