package cmd

import (
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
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
	tmuxFilter := func(ms []*database.Mission, session string) ([]*database.Mission, error) {
		filterCalledWith = session
		return ms, nil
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
	tmuxFilter := func([]*database.Mission, string) ([]*database.Mission, error) {
		t.Error("tmux filter must not run under Rex")
		return nil, nil
	}

	_, err := detachPickerMissions(list, "", "@7", tmuxFilter)
	if err != nil {
		t.Fatal(err)
	}
	if gotReq.ShownWithPane != "@7" {
		t.Errorf("ShownWithPane = %q, want %q", gotReq.ShownWithPane, "@7")
	}
}

// TestDetachPickerReportsATmuxQueryFailure runs the picker's real tmux filter
// against a tmux socket that may not be opened, and checks that it says so
// instead of returning no missions. No tmux server is started or touched.
func TestDetachPickerReportsATmuxQueryFailure(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux is not installed")
	}
	if os.Getuid() == 0 {
		t.Skip("root may open any socket")
	}
	// Short, because a unix socket path is limited to about 104 bytes.
	dirpath, err := os.MkdirTemp("/tmp", "agenc-picker-")
	if err != nil {
		t.Fatalf("failed to create a socket directory: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dirpath) })
	t.Setenv("TMUX", "")
	t.Setenv("TMUX_TMPDIR", dirpath)
	socketDirpath := filepath.Join(dirpath, "tmux-"+strconv.Itoa(os.Getuid()))
	if err := os.Mkdir(socketDirpath, 0o700); err != nil {
		t.Fatalf("failed to create the socket directory: %v", err)
	}
	listener, err := net.Listen("unix", filepath.Join(socketDirpath, "default"))
	if err != nil {
		t.Fatalf("failed to create a socket: %v", err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	if err := os.Chmod(filepath.Join(socketDirpath, "default"), 0); err != nil {
		t.Fatalf("failed to chmod the socket: %v", err)
	}

	list := func(server.ListMissionsRequest) ([]*database.Mission, error) { return detachTestMissions(), nil }
	got, err := detachPickerMissions(list, "work", "", filterLinkedMissions)
	if err == nil {
		t.Fatalf("expected an error, got %d missions", len(got))
	}
	if !strings.Contains(err.Error(), "could not ask the terminal") {
		t.Errorf("message does not say why: %v", err)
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
