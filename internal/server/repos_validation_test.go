package server

import (
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/odyssey/agenc/internal/database"
	"github.com/odyssey/agenc/internal/terminal"
)

// outsideMarker creates a directory beside the repo library that a traversal
// repo name could reach, and returns its path.
func outsideMarker(t *testing.T, agencDirpath string) string {
	t.Helper()
	makeConfigDir(t, agencDirpath)
	outsideDirpath := filepath.Join(agencDirpath, "outside")
	if err := os.MkdirAll(outsideDirpath, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outsideDirpath, "keep.txt"), []byte("keep"), 0644); err != nil {
		t.Fatal(err)
	}
	return outsideDirpath
}

// makeConfigDir creates the config directory, so a handler that gets past its
// name check can take the config lock and reach its filesystem operations.
func makeConfigDir(t *testing.T, agencDirpath string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(agencDirpath, "config"), 0755); err != nil {
		t.Fatal(err)
	}
}

// The handlers read the repo name from the raw path, which http.ServeMux
// cleans before routing; they are called directly here so the guard in the
// handler itself is what is tested.

func TestHandleRemoveRepo_RejectsTraversalName(t *testing.T) {
	agencDirpath := t.TempDir()
	outsideDirpath := outsideMarker(t, agencDirpath)
	srv := &Server{agencDirpath: agencDirpath, logger: log.New(os.Stderr, "", 0)}

	req := httptest.NewRequest("DELETE", "/repos/x", nil)
	req.URL.Path = "/repos/github.com/../../outside"
	err := srv.handleRemoveRepo(httptest.NewRecorder(), req)
	if err == nil || httpStatusFromError(err) != http.StatusBadRequest {
		t.Fatalf("handleRemoveRepo(traversal) error = %v, want a 400", err)
	}
	if _, statErr := os.Stat(filepath.Join(outsideDirpath, "keep.txt")); statErr != nil {
		t.Errorf("directory outside the repo library was removed: %v", statErr)
	}
}

func TestHandleMoveRepo_RejectsTraversalNewName(t *testing.T) {
	agencDirpath := t.TempDir()
	makeConfigDir(t, agencDirpath)
	oldDirpath := filepath.Join(agencDirpath, "repos", "github.com", "owner", "repo")
	if err := os.MkdirAll(oldDirpath, 0755); err != nil {
		t.Fatal(err)
	}
	srv := &Server{agencDirpath: agencDirpath, logger: log.New(os.Stderr, "", 0)}

	body := strings.NewReader(`{"new_name": "github.com/../../escaped"}`)
	req := httptest.NewRequest("POST", "/repos/github.com/owner/repo/mv", body)
	err := srv.handleMoveRepo(httptest.NewRecorder(), req)
	if err == nil || httpStatusFromError(err) != http.StatusBadRequest {
		t.Fatalf("handleMoveRepo(traversal new name) error = %v, want a 400", err)
	}
	if _, statErr := os.Stat(oldDirpath); statErr != nil {
		t.Errorf("repo was moved: %v", statErr)
	}
	if _, statErr := os.Stat(filepath.Join(agencDirpath, "escaped")); statErr == nil {
		t.Error("repo was moved outside the repo library")
	}
}

func TestHandleMoveRepo_RejectsTraversalOldName(t *testing.T) {
	agencDirpath := t.TempDir()
	outsideDirpath := outsideMarker(t, agencDirpath)
	srv := &Server{agencDirpath: agencDirpath, logger: log.New(os.Stderr, "", 0)}

	body := strings.NewReader(`{"new_name": "github.com/owner/new"}`)
	req := httptest.NewRequest("POST", "/repos/x/mv", body)
	req.URL.Path = "/repos/github.com/../../outside/mv"
	err := srv.handleMoveRepo(httptest.NewRecorder(), req)
	if err == nil || httpStatusFromError(err) != http.StatusBadRequest {
		t.Fatalf("handleMoveRepo(traversal old name) error = %v, want a 400", err)
	}
	if _, statErr := os.Stat(outsideDirpath); statErr != nil {
		t.Errorf("directory outside the repo library was moved: %v", statErr)
	}
}

func TestHandlePushEvent_RejectsTraversalName(t *testing.T) {
	agencDirpath := t.TempDir()
	outsideMarker(t, agencDirpath)
	srv := &Server{agencDirpath: agencDirpath, logger: log.New(os.Stderr, "", 0), repoUpdateCh: make(chan repoUpdateRequest, 1)}

	req := httptest.NewRequest("POST", "/repos/x/push-event", nil)
	req.URL.Path = "/repos/github.com/../../outside/push-event"
	err := srv.handlePushEvent(httptest.NewRecorder(), req)
	if err == nil || httpStatusFromError(err) != http.StatusBadRequest {
		t.Fatalf("handlePushEvent(traversal) error = %v, want a 400", err)
	}
	if len(srv.repoUpdateCh) != 0 {
		t.Error("an update was queued for a traversal repo name")
	}
}

// TestRealGitClone_EndsOptionsBeforeURL pins that the writeable-copy clone
// passes "--" before the URL, as mission.CloneIntoPlace does.
func TestRealGitClone_EndsOptionsBeforeURL(t *testing.T) {
	binDirpath := t.TempDir()
	argvFilepath := filepath.Join(t.TempDir(), "argv")
	script := "#!/bin/sh\nfor a in \"$@\"; do printf '%s\\n' \"$a\"; done > \"" + argvFilepath + "\"\nexit 1\n"
	if err := os.WriteFile(filepath.Join(binDirpath, "git"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDirpath+string(os.PathListSeparator)+os.Getenv("PATH"))

	cloneURL := "--upload-pack=touch /tmp/pwned"
	targetDirpath := filepath.Join(t.TempDir(), "copy")
	if err := (realGit{}).Clone(cloneURL, targetDirpath); err == nil {
		t.Fatal("Clone succeeded against a fake git that fails")
	}
	raw, err := os.ReadFile(argvFilepath)
	if err != nil {
		t.Fatalf("fake git did not record its argv: %v", err)
	}
	got := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
	want := []string{"clone", "--", cloneURL, targetDirpath}
	if strings.Join(got, "\x00") != strings.Join(want, "\x00") {
		t.Errorf("git argv = %q, want %q", got, want)
	}
}

// TestHandleCreateMission_RejectsTraversalRepo pins that a create request's
// repo name is checked before it becomes a library path: the create flow runs
// git fetch and git reset --hard in that path and copies it into the mission.
func TestHandleCreateMission_RejectsTraversalRepo(t *testing.T) {
	srv := newIdleTimeoutTestServer(t)
	srv.terminal = terminal.NewFake()

	body := `{"repo":"github.com/../../outside","headless":true,"no_focus":true}`
	req := httptest.NewRequest("POST", "/missions", strings.NewReader(body))
	err := srv.handleCreateMission(httptest.NewRecorder(), req)
	if err == nil || httpStatusFromError(err) != http.StatusBadRequest {
		t.Fatalf("handleCreateMission(traversal repo) error = %v, want a 400", err)
	}
	missions, listErr := srv.db.ListMissions(database.ListMissionsParams{IncludeArchived: true})
	if listErr != nil {
		t.Fatal(listErr)
	}
	if len(missions) != 0 {
		t.Errorf("a mission record was created for a traversal repo name: %d records", len(missions))
	}
}
