package cmd

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/odyssey/agenc/internal/config"
)

// recordingReader counts reads, so a test can prove stdin was never touched.
type recordingReader struct {
	r     io.Reader
	reads int
}

func (r *recordingReader) Read(p []byte) (int, error) {
	r.reads++
	return r.r.Read(p)
}

const resumeTestMissionID = "11111111-2222-3333-4444-555555555555"

// wrapperFailureEnv points AGENC_DIRPATH at a temporary directory holding the
// mission's directory, and returns the agenc dir.
func wrapperFailureEnv(t *testing.T) string {
	t.Helper()
	agencDirpath := t.TempDir()
	t.Setenv("AGENC_DIRPATH", agencDirpath)
	if err := os.MkdirAll(config.GetMissionDirpath(agencDirpath, resumeTestMissionID), 0o755); err != nil {
		t.Fatal(err)
	}
	return agencDirpath
}

// failingWrapper stands in for doRunWrapperDirect: it reports the mission's
// source and fails, as a wrapper that cannot find claude does. It never
// starts anything.
func failingWrapper(source string) func(string, string) (string, error) {
	return func(string, string) (string, error) {
		return source, errors.New("claude binary not found\n  PATH searched: /usr/bin")
	}
}

func readWrapperLog(t *testing.T, agencDirpath string) string {
	t.Helper()
	data, err := os.ReadFile(config.GetMissionWrapperLogFilepath(agencDirpath, resumeTestMissionID))
	if err != nil {
		t.Fatalf("wrapper.log not written: %v", err)
	}
	return string(data)
}

func TestRunWrapperDirectUnattendedFailureLogsAndDoesNotReadStdin(t *testing.T) {
	for _, tc := range []struct {
		name       string
		unattended bool
		source     string
	}{
		{"started headless (--unattended)", true, ""},
		{"cron source", false, "cron"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			agencDirpath := wrapperFailureEnv(t)
			stdin := &recordingReader{r: strings.NewReader("\n")}
			var stderr bytes.Buffer

			err := runWrapperDirectWith(resumeTestMissionID, "", tc.unattended, failingWrapper(tc.source), stdin, &stderr)

			if err == nil {
				t.Fatal("expected the wrapper's error to be returned")
			}
			if stdin.reads != 0 {
				t.Errorf("stdin was read %d time(s) for an unattended mission", stdin.reads)
			}
			if strings.Contains(stderr.String(), "Press Enter") {
				t.Errorf("unattended failure asked for Enter: %q", stderr.String())
			}
			if !strings.Contains(stderr.String(), "claude binary not found") {
				t.Errorf("stderr lacks the error: %q", stderr.String())
			}
			assertWrapperLogHasFailure(t, readWrapperLog(t, agencDirpath))
		})
	}
}

func TestRunWrapperDirectAttendedFailureLogsAndWaitsForEnter(t *testing.T) {
	agencDirpath := wrapperFailureEnv(t)
	stdin := &recordingReader{r: strings.NewReader("\n")}
	var stderr bytes.Buffer

	err := runWrapperDirectWith(resumeTestMissionID, "", false, failingWrapper(""), stdin, &stderr)

	if err == nil {
		t.Fatal("expected the wrapper's error to be returned")
	}
	if stdin.reads == 0 {
		t.Error("an attended failure did not wait for Enter")
	}
	if !strings.Contains(stderr.String(), "Press Enter") {
		t.Errorf("attended failure did not prompt: %q", stderr.String())
	}
	assertWrapperLogHasFailure(t, readWrapperLog(t, agencDirpath))
}

func TestRunWrapperDirectSuccessWritesNothing(t *testing.T) {
	agencDirpath := wrapperFailureEnv(t)
	stdin := &recordingReader{r: strings.NewReader("\n")}
	var stderr bytes.Buffer
	ok := func(string, string) (string, error) { return "", nil }

	if err := runWrapperDirectWith(resumeTestMissionID, "", false, ok, stdin, &stderr); err != nil {
		t.Fatal(err)
	}
	if stdin.reads != 0 || stderr.Len() != 0 {
		t.Errorf("success read stdin (%d) or wrote %q", stdin.reads, stderr.String())
	}
	if _, err := os.Stat(config.GetMissionWrapperLogFilepath(agencDirpath, resumeTestMissionID)); !os.IsNotExist(err) {
		t.Errorf("success wrote wrapper.log (stat err %v)", err)
	}
}

// A log line the wrapper already wrote must survive: the failure is appended.
func TestRunWrapperDirectFailureAppendsToWrapperLog(t *testing.T) {
	agencDirpath := wrapperFailureEnv(t)
	logPath := config.GetMissionWrapperLogFilepath(agencDirpath, resumeTestMissionID)
	if err := os.WriteFile(logPath, []byte("{\"msg\":\"earlier\"}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	_ = runWrapperDirectWith(resumeTestMissionID, "", true, failingWrapper(""), strings.NewReader(""), &stderr)

	got := readWrapperLog(t, agencDirpath)
	if !strings.HasPrefix(got, "{\"msg\":\"earlier\"}\n") {
		t.Errorf("earlier log content lost: %q", got)
	}
	assertWrapperLogHasFailure(t, got)
}

// assertWrapperLogHasFailure checks the last line is a JSON record, like the
// wrapper's own slog lines, with a parseable time and the full error.
func assertWrapperLogHasFailure(t *testing.T, log string) {
	t.Helper()
	lines := strings.Split(strings.TrimRight(log, "\n"), "\n")
	var rec struct {
		Time  string `json:"time"`
		Level string `json:"level"`
		Msg   string `json:"msg"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &rec); err != nil {
		t.Fatalf("last wrapper.log line is not JSON: %q (%v)", lines[len(lines)-1], err)
	}
	if _, err := time.Parse(time.RFC3339Nano, rec.Time); err != nil {
		t.Errorf("wrapper.log line has no timestamp: %q", rec.Time)
	}
	if rec.Level != "ERROR" || !strings.Contains(rec.Error, "claude binary not found") || !strings.Contains(rec.Error, "PATH searched") {
		t.Errorf("wrapper.log line does not carry the error: %+v", rec)
	}
}
