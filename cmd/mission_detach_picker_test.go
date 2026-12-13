package cmd

import (
	"testing"

	"github.com/odyssey/agenc/internal/database"
	"github.com/odyssey/agenc/internal/server"
)

func detachTestMissions() []*database.Mission {
	return []*database.Mission{
		{ID: "11111111-1111-1111-1111-111111111111"},
	}
}

// TestDetachPickerTmuxBranchUnchanged pins that with a known tmux session the
// picker lists with no server-side filter and narrows with filterLinkedMissions.
func TestDetachPickerTmuxBranchUnchanged(t *testing.T) {
	var gotReq server.ListMissionsRequest
	list := func(r server.ListMissionsRequest) ([]*database.Mission, error) {
		gotReq = r
		return detachTestMissions(), nil
	}
	filterCalledWith := ""
	tmuxFilter := func(ms []*database.Mission, session string) []*database.Mission {
		filterCalledWith = session
		return ms
	}

	got, err := detachPickerMissions(list, "work", "%1", tmuxFilter)
	if err != nil {
		t.Fatal(err)
	}
	if filterCalledWith != "work" {
		t.Errorf("tmux filter session = %q, want %q", filterCalledWith, "work")
	}
	if gotReq != (server.ListMissionsRequest{}) {
		t.Errorf("tmux branch sent %+v, want an empty request", gotReq)
	}
	if len(got) != 1 {
		t.Errorf("got %d missions, want 1", len(got))
	}
}

// TestDetachPickerRexBranchAsksServer pins that without a tmux session the
// picker sends the calling block and never touches tmux.
func TestDetachPickerRexBranchAsksServer(t *testing.T) {
	var gotReq server.ListMissionsRequest
	list := func(r server.ListMissionsRequest) ([]*database.Mission, error) {
		gotReq = r
		return detachTestMissions(), nil
	}
	tmuxFilter := func([]*database.Mission, string) []*database.Mission {
		t.Error("tmux filter must not run under Rex")
		return nil
	}

	_, err := detachPickerMissions(list, "", "@7", tmuxFilter)
	if err != nil {
		t.Fatal(err)
	}
	if gotReq.ShownWithPane != "@7" {
		t.Errorf("ShownWithPane = %q, want %q", gotReq.ShownWithPane, "@7")
	}
}

// TestDetachPickerRefusesNoCaller pins that with neither a tmux session nor a
// calling pane the picker errors instead of listing every mission.
func TestDetachPickerRefusesNoCaller(t *testing.T) {
	list := func(server.ListMissionsRequest) ([]*database.Mission, error) {
		t.Error("list must not run without a caller")
		return detachTestMissions(), nil
	}
	if _, err := detachPickerMissions(list, "", "", nil); err == nil {
		t.Fatal("want an error when both session and pane are empty")
	}
}
