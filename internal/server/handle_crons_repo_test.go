package server

import (
	"errors"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/odyssey/agenc/internal/config"
)

func newCronRepoTestServer(t *testing.T) *Server {
	t.Helper()
	tmpDir := t.TempDir()
	if err := os.MkdirAll(config.GetConfigDirpath(tmpDir), 0o755); err != nil {
		t.Fatalf("failed to create config dir: %v", err)
	}
	return &Server{agencDirpath: tmpDir, logger: log.New(os.Stderr, "", 0)}
}

func assertBadRequest(t *testing.T, err error, wantInMessage string) {
	t.Helper()
	var httpErr *httpError
	if !errors.As(err, &httpErr) {
		t.Fatalf("expected an *httpError, got %v", err)
	}
	if httpErr.status != http.StatusBadRequest {
		t.Errorf("expected status 400, got %d", httpErr.status)
	}
	if !strings.Contains(httpErr.message, wantInMessage) {
		t.Errorf("expected message to contain %q, got %q", wantInMessage, httpErr.message)
	}
}

func TestHandleCreateCron_RejectsInvalidRepo(t *testing.T) {
	for _, repo := range []string{"owner/repo", "https://github.com/o/r", "-x", "github.com/-x/y", "../evil"} {
		t.Run(strings.ReplaceAll(repo, "/", "_"), func(t *testing.T) {
			srv := newCronRepoTestServer(t)
			body := `{"name":"c","schedule":"0 9 * * *","prompt":"p","repo":"` + repo + `"}`
			req := httptest.NewRequest("POST", "/crons", strings.NewReader(body))
			err := srv.handleCreateCron(httptest.NewRecorder(), req)
			assertBadRequest(t, err, "repo")
		})
	}
}

func TestHandleUpdateCron_RejectsInvalidRepo(t *testing.T) {
	for _, repo := range []string{"owner/repo", "https://github.com/o/r", "-x", "github.com/-x/y", "../evil"} {
		t.Run(strings.ReplaceAll(repo, "/", "_"), func(t *testing.T) {
			srv := newCronRepoTestServer(t)
			body := `{"repo":"` + repo + `"}`
			req := httptest.NewRequest("PATCH", "/crons/c", strings.NewReader(body))
			req.SetPathValue("name", "c")
			err := srv.handleUpdateCron(httptest.NewRecorder(), req)
			assertBadRequest(t, err, "repo")
		})
	}
}

func TestHandleCreateCron_AcceptsCanonicalRepo(t *testing.T) {
	for _, repo := range []string{"", "github.com/owner/repo"} {
		if err := config.ValidateCronRepo(repo); err != nil {
			t.Errorf("config.ValidateCronRepo(%q) = %v, want nil", repo, err)
		}
	}
}
