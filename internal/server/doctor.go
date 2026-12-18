package server

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/odyssey/agenc/internal/config"
	"github.com/odyssey/agenc/internal/version"
)

// Names of the checks GET /doctor returns. The CLI prints them as given.
const (
	doctorCheckClaudeResolves = "claude resolves"
	doctorCheckClaudeRuns     = "claude --version"
)

// claudeVersionTimeout bounds `claude --version`, so a hung install cannot
// hang the doctor. A variable so tests can shorten it.
var claudeVersionTimeout = 5 * time.Second

// claudeVersionWaitDelay bounds how long Wait blocks for claude's output pipes
// after the time-out kills it: a child it started may hold them open.
const claudeVersionWaitDelay = time.Second

// handleDoctor handles GET /doctor: the facts needed to tell why a mission
// cannot find or run claude, as this server sees them. The server's version,
// shellPathMode and where its PATH came from, the PATH itself, where claude
// resolves and from which source, and what `claude --version` prints.
//
// It waits for shell PATH resolution first, as a spawn does, so the PATH and
// claude it reports are the ones a spawn would use. config.yml is read from
// disk rather than from the cached copy: the watcher refreshes the cache about
// half a second after a change, and a doctor run straight after `config set`
// must report the value just set. A config.yml that will not load is reported
// as a failure, since the wrapper reads it the same way and would fail too.
func (s *Server) handleDoctor(w http.ResponseWriter, r *http.Request) error {
	s.waitForShellPATH()
	mode, source := s.shellPATHReport()
	resp := DoctorResponse{
		ServerVersion: version.Version,
		ShellPathMode: mode,
		PathSource:    source,
		Path:          os.Getenv("PATH"),
	}
	resp.Claude, resp.Checks = s.doctorClaude(r.Context())
	writeJSON(w, http.StatusOK, resp)
	return nil
}

// doctorClaude resolves claude as a spawn would and runs its --version.
func (s *Server) doctorClaude(ctx context.Context) (DoctorClaude, []DoctorCheck) {
	var claude DoctorClaude
	cfg, _, err := config.ReadAgencConfig(s.agencDirpath)
	if err != nil {
		claude.Error = "config.yml could not be read: " + err.Error()
		return claude, []DoctorCheck{{Name: doctorCheckClaudeResolves, Detail: "config.yml could not be read: " + firstLine(err.Error())}}
	}
	resolved, err := resolveClaudeBinary(cfg.ClaudeBinary)
	if err != nil {
		// The first line says what is wrong; the rest is the remedy, which
		// claude.error carries in full.
		claude.Error = err.Error()
		return claude, []DoctorCheck{{Name: doctorCheckClaudeResolves, Detail: firstLine(err.Error())}}
	}
	claude.Path = resolved.Path
	claude.Source = resolved.Source
	checks := []DoctorCheck{{
		Name:   doctorCheckClaudeResolves,
		OK:     true,
		Detail: fmt.Sprintf("%s (from %s)", resolved.Path, resolved.Source),
	}}

	v, err := runClaudeVersion(ctx, resolved.Path)
	if err != nil {
		claude.Error = err.Error()
		return claude, append(checks, DoctorCheck{Name: doctorCheckClaudeRuns, Detail: err.Error()})
	}
	claude.Version = v
	return claude, append(checks, DoctorCheck{Name: doctorCheckClaudeRuns, OK: true, Detail: v})
}

// runClaudeVersion runs `<path> --version` within claudeVersionTimeout and
// returns the first line it prints. Its stderr goes into the error, trimmed
// and capped as the summarizer's is.
func runClaudeVersion(ctx context.Context, path string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, claudeVersionTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "--version")
	cmd.Dir = os.TempDir()
	cmd.WaitDelay = claudeVersionWaitDelay
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return "", fmt.Errorf("timed out after %v", claudeVersionTimeout)
	}
	if err != nil {
		if text := summarizerStderr(stderr.Bytes(), ""); text != "" {
			return "", fmt.Errorf("%v: %s", err, text)
		}
		return "", err
	}
	v := firstLine(strings.TrimSpace(stdout.String()))
	if v == "" {
		return "", errors.New("printed no version")
	}
	return v, nil
}
