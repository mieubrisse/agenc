package cmd

import (
	"bytes"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/mieubrisse/stacktrace"

	"github.com/odyssey/agenc/internal/config"
	"github.com/odyssey/agenc/internal/rex"
	"github.com/odyssey/agenc/internal/server"
)

const rexTestMissionUUID = "11111111-2222-3333-4444-555555555555"

// rexTestDirpath points AGENC_DIRPATH at a fresh temp dir holding configYAML
// (none when empty), so buildPaletteEntries reads a known config.
func rexTestDirpath(t *testing.T, configYAML string) string {
	t.Helper()
	dirpath := t.TempDir()
	t.Setenv("AGENC_DIRPATH", dirpath)
	if configYAML != "" {
		configFilepath := config.GetConfigFilepath(dirpath)
		if err := os.MkdirAll(filepath.Dir(configFilepath), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(configFilepath, []byte(configYAML), 0644); err != nil {
			t.Fatal(err)
		}
	}
	return dirpath
}

func decodePaletteItems(t *testing.T, out []byte) rexPaletteItems {
	t.Helper()
	if !json.Valid(out) {
		t.Fatalf("palette-items output is not valid JSON: %q", out)
	}
	var items rexPaletteItems
	if err := json.Unmarshal(out, &items); err != nil {
		t.Fatal(err)
	}
	return items
}

func itemIDs(items rexPaletteItems) []string {
	var ids []string
	for _, it := range items.Items {
		ids = append(ids, it.ID)
	}
	return ids
}

func TestPaletteItemsHidesMissionScopedWithoutBlock(t *testing.T) {
	rexTestDirpath(t, "")

	out, err := renderRexPaletteItems("", 0)
	if err != nil {
		t.Fatal(err)
	}
	ids := itemIDs(decodePaletteItems(t, out))
	if !slices.Contains(ids, "showNotifications") {
		t.Errorf("showNotifications missing from %v", ids)
	}
	for _, scoped := range []string{"detachMission", "sideShell", "draft", "renameSession", "copyMissionUuid"} {
		if slices.Contains(ids, scoped) {
			t.Errorf("mission-scoped %s shown with no calling mission", scoped)
		}
	}

	out, err = renderRexPaletteItems(rexTestMissionUUID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if ids := itemIDs(decodePaletteItems(t, out)); !slices.Contains(ids, "detachMission") {
		t.Errorf("detachMission missing with a calling mission: %v", ids)
	}
}

func TestPaletteItemsOmitsUnsupported(t *testing.T) {
	rexTestDirpath(t, `paletteCommands:
  tmuxy:
    title: "Tmux thing"
    command: "tmux kill-server"
`)
	out, err := renderRexPaletteItems(rexTestMissionUUID, 0)
	if err != nil {
		t.Fatal(err)
	}
	ids := itemIDs(decodePaletteItems(t, out))
	for _, hidden := range []string{"exitTmux", "tmuxy"} {
		if slices.Contains(ids, hidden) {
			t.Errorf("%s cannot run under Rex but is listed: %v", hidden, ids)
		}
	}
}

func TestPaletteItemsTitleDetailAndSubtitle(t *testing.T) {
	rexTestDirpath(t, "")
	for unread, want := range map[int]string{0: "AgenC", 1: "AgenC — 1 unread notification", 3: "AgenC — 3 unread notifications"} {
		out, err := renderRexPaletteItems("", unread)
		if err != nil {
			t.Fatal(err)
		}
		if got := decodePaletteItems(t, out).Title; got != want {
			t.Errorf("unread %d: title %q, want %q", unread, got, want)
		}
	}

	out, _ := renderRexPaletteItems("", 0)
	for _, it := range decodePaletteItems(t, out).Items {
		switch it.ID {
		case "showNotifications":
			if it.Detail != "ctrl+n" || it.Title == "" || it.Subtitle == "" {
				t.Errorf("showNotifications item = %+v", it)
			}
		case "quickClaude":
			if it.Detail != "" {
				t.Errorf("quickClaude has no root key but detail = %q", it.Detail)
			}
		}
	}
}

func TestPaletteItemsJSONHasNoANSI(t *testing.T) {
	hostile := "Evil \x1b[31mred\x1b[0m \"quoted\" \\ back\nnew\tline \x00 nul"
	rexTestDirpath(t, `paletteCommands:
  hostile:
    title: "Evil \e[31mred\e[0m \"quoted\" \\ back\nnew\tline \0 nul"
    description: "desc \e[1mbold\e[0m"
    command: "echo hi"
`)
	out, err := renderRexPaletteItems(rexTestMissionUUID, 2)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.IndexByte(out, 0x1b) >= 0 {
		t.Errorf("palette-items output carries a raw ESC byte: %q", out)
	}
	for _, b := range out {
		if b < 0x20 && b != '\n' {
			t.Fatalf("palette-items output carries raw control byte %#x: %q", b, out)
		}
	}
	items := decodePaletteItems(t, out)
	found := false
	for _, it := range items.Items {
		if it.ID == "hostile" {
			found = true
			if it.Title != hostile {
				t.Errorf("title did not round-trip: %q, want %q", it.Title, hostile)
			}
		}
	}
	if !found {
		t.Errorf("hostile entry missing: %v", itemIDs(items))
	}
}

// fakeRexRunner records every Rex call a dispatch makes.
type fakeRexRunner struct {
	calls []string
	envs  []map[string]string
	argvs [][]string
	cwds  []string
}

func (f *fakeRexRunner) OpenLayer(callerBlock string, argv []string, env map[string]string, w, h float64) error {
	f.calls = append(f.calls, "layer:"+callerBlock)
	f.argvs = append(f.argvs, argv)
	f.envs = append(f.envs, env)
	return nil
}

func (f *fakeRexRunner) Split(callerBlock, cwd string, argv []string, env map[string]string) error {
	f.calls = append(f.calls, "split:"+callerBlock)
	f.argvs = append(f.argvs, argv)
	f.envs = append(f.envs, env)
	f.cwds = append(f.cwds, cwd)
	return nil
}

func (f *fakeRexRunner) NewTab(session, cwd string, env map[string]string) error {
	f.calls = append(f.calls, "tab:"+session)
	f.envs = append(f.envs, env)
	f.cwds = append(f.cwds, cwd)
	return nil
}

type startedChild struct {
	name string
	argv []string
	env  []string
}

type rexDispatchHarness struct {
	runner  *fakeRexRunner
	started []startedChild
	created []server.CreateMissionRequest
	// createErr, when set, is what the fake create returns.
	createErr error
	stdout    bytes.Buffer
	d         rexDispatcher
}

func newRexDispatchHarness(t *testing.T, missionUUID string, environ []string) *rexDispatchHarness {
	t.Helper()
	h := &rexDispatchHarness{runner: &fakeRexRunner{}}
	h.d = rexDispatcher{
		agencDirpath: os.Getenv("AGENC_DIRPATH"),
		agencPath:    "/opt/agenc/bin/agenc",
		environ:      environ,
		runner:       h.runner,
		resolveMission: func(block string) string {
			return missionUUID
		},
		start: func(name string, argv []string, env []string) error {
			h.started = append(h.started, startedChild{name: name, argv: slices.Clone(argv), env: slices.Clone(env)})
			return nil
		},
		create: func(req server.CreateMissionRequest) (*server.MissionResponse, error) {
			h.created = append(h.created, req)
			if h.createErr != nil {
				return nil, h.createErr
			}
			return &server.MissionResponse{TerminalSessionID: "session:s", TerminalWindowID: "window:w", TerminalTabIndex: 4}, nil
		},
		stdout: &h.stdout,
	}
	return h
}

func (h *rexDispatchHarness) ranNothing() bool {
	return len(h.runner.calls) == 0 && len(h.started) == 0
}

func TestDispatchNoMissionExitsWithMessage(t *testing.T) {
	rexTestDirpath(t, "")
	for _, name := range []string{"detachMission", "stopMission", "sideShell", "draft", "renameSession", "copyMissionUuid"} {
		h := newRexDispatchHarness(t, "", []string{"PATH=/usr/bin"})
		err := h.d.dispatch(name, "block:abc", "sess")
		if !errors.Is(err, errRexNoMission) {
			t.Errorf("%s with no mission: err = %v, want errRexNoMission", name, err)
		}
		if code := rexDispatchExitCode(err); code != 3 {
			t.Errorf("%s with no mission: exit code %d, want 3", name, code)
		}
		if !h.ranNothing() {
			t.Errorf("%s with no mission ran something: %v %v", name, h.runner.calls, h.started)
		}
	}
	if errRexNoMission.Error() != "No AgenC mission in this pane" {
		t.Errorf("message = %q", errRexNoMission.Error())
	}
}

func TestDispatchUnknownAndUnsupportedExitOne(t *testing.T) {
	rexTestDirpath(t, "")
	for _, name := range []string{"noSuchCommand", "exitTmux"} {
		h := newRexDispatchHarness(t, rexTestMissionUUID, []string{"PATH=/usr/bin"})
		err := h.d.dispatch(name, "block:abc", "sess")
		if err == nil || rexDispatchExitCode(err) != 1 {
			t.Errorf("%s: err = %v, exit %d; want an exit-1 error", name, err, rexDispatchExitCode(err))
		}
		if !h.ranNothing() {
			t.Errorf("%s ran something", name)
		}
	}
}

func envSliceToMap(env []string) map[string]string {
	m := map[string]string{}
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		m[k] = v
	}
	return m
}

func TestDispatchEnvDropsTmuxAndSetsCaller(t *testing.T) {
	rexTestDirpath(t, "")
	environ := []string{
		"PATH=/opt/homebrew/bin:/usr/bin",
		"HOME=/Users/x",
		"TMUX=/tmp/tmux-501/default,1,0",
		"TMUX_PANE=%9",
		"AGENC_CALLING_SESSION_NAME=stale",
		"AGENC_CALLING_PANE_ID=%9",
		"AGENC_CALLING_MISSION_UUID=stale-uuid",
	}
	h := newRexDispatchHarness(t, rexTestMissionUUID, environ)
	if err := h.d.dispatch("copyMissionUuid", "block:abc", "sess"); err != nil {
		t.Fatal(err)
	}
	if len(h.started) != 1 {
		t.Fatalf("started %d children, want 1", len(h.started))
	}
	env := envSliceToMap(h.started[0].env)
	for _, dropped := range []string{"TMUX", "TMUX_PANE", "AGENC_CALLING_SESSION_NAME"} {
		if _, ok := env[dropped]; ok {
			t.Errorf("%s survived into the child env", dropped)
		}
	}
	want := map[string]string{
		"PATH":                       "/opt/homebrew/bin:/usr/bin",
		"HOME":                       "/Users/x",
		"AGENC_CALLING_PANE_ID":      "block:abc",
		"REX_BLOCK":                  "block:abc",
		"AGENC_CALLING_MISSION_UUID": rexTestMissionUUID,
	}
	for k, v := range want {
		if env[k] != v {
			t.Errorf("child env %s = %q, want %q", k, env[k], v)
		}
	}
	// One value per key: a duplicate lets the stale value win in some libcs.
	seen := map[string]bool{}
	for _, kv := range h.started[0].env {
		k, _, _ := strings.Cut(kv, "=")
		if seen[k] {
			t.Errorf("child env carries %s twice", k)
		}
		seen[k] = true
	}
	// copyMissionUuid is the user's own command text, run as run-shell ran it.
	if got := h.started[0].argv; len(got) != 3 || got[0] != "sh" || got[1] != "-c" || got[2] != `printf '%s' $AGENC_CALLING_MISSION_UUID | pbcopy` {
		t.Errorf("PlanShell argv = %q", got)
	}

	// An unscoped command does not receive a mission UUID, even a stale one.
	h = newRexDispatchHarness(t, rexTestMissionUUID, environ)
	if err := h.d.dispatch("starAgenc", "block:abc", "sess"); err != nil {
		t.Fatal(err)
	}
	if _, ok := envSliceToMap(h.started[0].env)["AGENC_CALLING_MISSION_UUID"]; ok {
		t.Error("unscoped starAgenc received AGENC_CALLING_MISSION_UUID")
	}
}

func TestDispatchEnvSetsDirpathOnlyForNamespacedInstall(t *testing.T) {
	dirpath := rexTestDirpath(t, "")
	t.Setenv("AGENC_TEST_ENV", "1")
	env := rexDispatchEnv(dirpath, "block:abc", "", "/usr/bin", "")
	if env["AGENC_DIRPATH"] != dirpath || env["AGENC_TEST_ENV"] != "1" {
		t.Errorf("namespaced test env: %v", env)
	}

	// A default install (~/.agenc) exports neither, as the tmux palette never did.
	home := t.TempDir()
	t.Setenv("HOME", home)
	env = rexDispatchEnv(filepath.Join(home, ".agenc"), "block:abc", "", "/usr/bin", "")
	for _, k := range []string{"AGENC_DIRPATH", "AGENC_TEST_ENV"} {
		if _, ok := env[k]; ok {
			t.Errorf("default install exports %s: %v", k, env)
		}
	}
}

// TestDispatchInteractiveShellsCarryNoCallerIdentity: a split or tab running
// the user's shell must not know the calling mission, or `agenc mission
// rename` with no argument in that shell would rename it. tmux's split-window
// never carried those variables. Only PATH and the dirpath gate pass.
func TestDispatchInteractiveShellsCarryNoCallerIdentity(t *testing.T) {
	dirpath := rexTestDirpath(t, "")
	t.Setenv("AGENC_TEST_ENV", "1")
	h := newRexDispatchHarness(t, rexTestMissionUUID, []string{"PATH=/opt/homebrew/bin:/usr/bin"})
	for _, name := range []string{"sideShell", "shell"} {
		if err := h.d.dispatch(name, "block:abc", "sess"); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	want := map[string]string{
		"PATH":           "/opt/homebrew/bin:/usr/bin",
		"AGENC_DIRPATH":  dirpath,
		"AGENC_TEST_ENV": "1",
	}
	for i, env := range h.runner.envs {
		if !reflect.DeepEqual(env, want) {
			t.Errorf("%s env = %v, want only %v", h.runner.calls[i], env, want)
		}
	}

	// The draft split runs an agenc command, not a shell: it keeps the caller.
	h = newRexDispatchHarness(t, rexTestMissionUUID, []string{"PATH=/usr/bin"})
	if err := h.d.dispatch("draft", "block:abc", "sess"); err != nil {
		t.Fatal(err)
	}
	if h.runner.envs[0]["AGENC_CALLING_MISSION_UUID"] != rexTestMissionUUID || h.runner.envs[0]["AGENC_CALLING_PANE_ID"] != "block:abc" {
		t.Errorf("draft env lost the caller: %v", h.runner.envs[0])
	}
}

func TestDispatchArgvFillsMissionUUID(t *testing.T) {
	rexTestDirpath(t, "")
	h := newRexDispatchHarness(t, rexTestMissionUUID, []string{"PATH=/usr/bin"})
	if err := h.d.dispatch("detachMission", "block:abc", "sess"); err != nil {
		t.Fatal(err)
	}
	if len(h.started) != 1 {
		t.Fatalf("started %d children", len(h.started))
	}
	want := []string{"/opt/agenc/bin/agenc", "mission", "detach", rexTestMissionUUID}
	if !slices.Equal(h.started[0].argv, want) {
		t.Errorf("argv = %q, want %q (no shell)", h.started[0].argv, want)
	}
	if h.started[0].name != "detachMission" {
		t.Errorf("start got name %q, want the palette command's name", h.started[0].name)
	}
}

func TestSubstituteMissionUUIDCopiesAndReplacesWholeElementsOnly(t *testing.T) {
	in := []string{"agenc", "x", "$AGENC_CALLING_MISSION_UUID", "pre$AGENC_CALLING_MISSION_UUID", "$AGENC_CALLING_MISSION_UUID-post"}
	orig := slices.Clone(in)
	got, err := substituteMissionUUID(in, rexTestMissionUUID)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"agenc", "x", rexTestMissionUUID, "pre$AGENC_CALLING_MISSION_UUID", "$AGENC_CALLING_MISSION_UUID-post"}
	if !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
	if !slices.Equal(in, orig) {
		t.Errorf("input mutated: %q", in)
	}
	got[0] = "mutated"
	if in[0] != "agenc" {
		t.Error("result shares the input's backing array")
	}
}

func TestSubstituteMissionUUIDRefusesEmptyOrToken(t *testing.T) {
	argv := []string{"agenc", "mission", "stop", "$AGENC_CALLING_MISSION_UUID"}
	for _, uuid := range []string{"", "$AGENC_CALLING_MISSION_UUID"} {
		got, err := substituteMissionUUID(argv, uuid)
		if err == nil {
			t.Errorf("uuid %q: got %q, want an error", uuid, got)
		}
	}
	// No token, no mission needed.
	if got, err := substituteMissionUUID([]string{"agenc", "star"}, ""); err != nil || !slices.Equal(got, []string{"agenc", "star"}) {
		t.Errorf("tokenless argv: %q, %v", got, err)
	}
}

func TestDispatchLayersAndSplitsAlwaysCarryPATH(t *testing.T) {
	dirpath := rexTestDirpath(t, "")
	for _, environ := range [][]string{{"PATH=/opt/homebrew/bin:/usr/bin"}, {}} {
		h := newRexDispatchHarness(t, rexTestMissionUUID, environ)
		for _, name := range []string{"showNotifications", "renameSession", "sideShell", "draft", "shell"} {
			if err := h.d.dispatch(name, "block:abc", "sess"); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
		}
		if len(h.runner.envs) != 5 {
			t.Fatalf("recorded %d Rex calls: %v", len(h.runner.envs), h.runner.calls)
		}
		for i, env := range h.runner.envs {
			if env["PATH"] == "" {
				t.Errorf("call %s has no PATH (environ %v)", h.runner.calls[i], environ)
			}
			// sideShell (2) and shell (4) are interactive shells and carry
			// no caller; see TestDispatchInteractiveShellsCarryNoCallerIdentity.
			if i == 2 || i == 4 {
				continue
			}
			if env["AGENC_CALLING_PANE_ID"] != "block:abc" {
				t.Errorf("call %s: AGENC_CALLING_PANE_ID = %q", h.runner.calls[i], env["AGENC_CALLING_PANE_ID"])
			}
		}
		wantCalls := []string{"layer:block:abc", "layer:block:abc", "split:block:abc", "split:block:abc", "tab:sess"}
		if !slices.Equal(h.runner.calls, wantCalls) {
			t.Errorf("calls = %v, want %v", h.runner.calls, wantCalls)
		}
		if got := h.runner.argvs[1]; !slices.Equal(got, []string{"/opt/agenc/bin/agenc", "mission", "rename", rexTestMissionUUID}) {
			t.Errorf("renameSession layer argv = %q", got)
		}
		agentDirpath := config.GetMissionAgentDirpath(dirpath, rexTestMissionUUID)
		if h.runner.cwds[0] != agentDirpath {
			t.Errorf("sideShell cwd = %q, want %q", h.runner.cwds[0], agentDirpath)
		}
		if h.runner.cwds[2] != agentDirpath {
			t.Errorf("shell tab cwd = %q, want %q", h.runner.cwds[2], agentDirpath)
		}
	}
}

func TestDispatchLayerWithoutBlockRefuses(t *testing.T) {
	rexTestDirpath(t, "")
	h := newRexDispatchHarness(t, "", []string{"PATH=/usr/bin"})
	if err := h.d.dispatch("showNotifications", "", "sess"); err == nil {
		t.Error("a layer with no calling block should fail")
	}
	if !h.ranNothing() {
		t.Error("ran something with no calling block")
	}
}

// TestResolveMissionForPaneTmuxUnchanged serves a fake /missions over the
// server socket and checks the extracted resolver sends what the tmux command
// always sent ("%" stripped), and passes a Rex block ID through intact.
func TestResolveMissionForPaneTmuxUnchanged(t *testing.T) {
	// Short temp dir: t.TempDir can exceed the ~104-byte macOS socket limit.
	dirpath, err := os.MkdirTemp("", "rx")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dirpath) })
	t.Setenv("AGENC_DIRPATH", dirpath)

	socketFilepath := config.GetServerSocketFilepath(dirpath)
	if err := os.MkdirAll(filepath.Dir(socketFilepath), 0755); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("unix", socketFilepath)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var queried []string
	mux := http.NewServeMux()
	mux.HandleFunc("/missions", func(w http.ResponseWriter, r *http.Request) {
		pane := r.URL.Query().Get("tmux_pane")
		mu.Lock()
		queried = append(queried, pane)
		mu.Unlock()
		resp := []map[string]string{}
		if pane == "42" || pane == "block:u-1" {
			resp = append(resp, map[string]string{"id": "mission-for-" + pane})
		}
		_ = json.NewEncoder(w).Encode(resp)
	})
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(listener) }()
	t.Cleanup(func() { _ = srv.Close() })

	for in, want := range map[string]string{
		"%42":       "mission-for-42",
		"42":        "mission-for-42",
		"block:u-1": "mission-for-block:u-1",
		"%7":        "",
		"":          "",
		"%":         "",
	} {
		if got := resolveMissionUUIDForPane(in); got != want {
			t.Errorf("resolveMissionUUIDForPane(%q) = %q, want %q", in, got, want)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	// An empty tmux_pane is read by the server as "no filter" and answered
	// with every mission; it must never be sent.
	if slices.Contains(queried, "") {
		t.Errorf("server received an empty tmux_pane query: %q", queried)
	}
	if !slices.Contains(queried, "42") || !slices.Contains(queried, "block:u-1") || slices.Contains(queried, "%42") {
		t.Errorf("server saw %v", queried)
	}
}

func TestRexActionFailureMessageHasNoStackFrames(t *testing.T) {
	wrapped := stacktrace.Propagate(stacktrace.Propagate(errors.New("unknown palette command \"x\""), "outer"), "outermost")
	if !strings.Contains(wrapped.Error(), "--- at ") {
		t.Fatalf("test needs an error that carries stack frames, got %q", wrapped.Error())
	}
	got := rexActionFailureMessage(wrapped)
	if got != `unknown palette command "x"` {
		t.Errorf("message = %q", got)
	}
	if strings.Contains(got, "--- at ") || strings.Contains(got, ".go:") {
		t.Errorf("message carries stack frames: %q", got)
	}
}

func TestRexDispatchNeedsATabMessageNamesNoFlags(t *testing.T) {
	d := rexDispatcher{}
	for _, err := range []error{
		d.run("sideShell", config.ResolvedPaletteCommand{}, rex.Plan{Kind: rex.PlanSplitShell}, nil, "", nil, "", ""),
		d.run("newTab", config.ResolvedPaletteCommand{}, rex.Plan{Kind: rex.PlanNewTab}, nil, "", nil, "", ""),
	} {
		if err == nil {
			t.Fatal("want an error with no block or session")
		}
		if strings.Contains(err.Error(), "--") || !strings.Contains(err.Error(), "Open this from a terminal tab in Rex.") {
			t.Errorf("message %q must name no flag and say where to open it", err.Error())
		}
	}
}

// shortRexBackgroundGrace shortens the grace period for one test.
func shortRexBackgroundGrace(t *testing.T, grace time.Duration) {
	t.Helper()
	old := rexBackgroundGrace
	rexBackgroundGrace = grace
	t.Cleanup(func() { rexBackgroundGrace = old })
}

func TestStartDetachedToLogRaisesEarlyFailureWithoutStackFrames(t *testing.T) {
	shortRexBackgroundGrace(t, 2*time.Second)
	logFilepath := filepath.Join(t.TempDir(), "logs", "palette.log")
	err := startDetachedToLog("stopMission", []string{"sh", "-c", `echo "Error: boom" >&2; echo " --- at x.go:1 (f) ---" >&2; exit 2`}, os.Environ(), logFilepath)
	if err == nil {
		t.Fatal("want an error for a command that exits 2 within the grace period")
	}
	msg := rexActionFailureMessage(err)
	if !strings.HasPrefix(msg, "stopMission failed: ") || !strings.Contains(msg, "boom") {
		t.Errorf("message = %q, want the command name and its error text", msg)
	}
	if strings.Contains(msg, "--- at") {
		t.Errorf("message carries a stack frame: %q", msg)
	}
	logged, _ := os.ReadFile(logFilepath)
	if !strings.Contains(string(logged), "boom") {
		t.Errorf("the palette log lost the command's output: %q", logged)
	}
}

func TestStartDetachedToLogSuccessReturnsNil(t *testing.T) {
	shortRexBackgroundGrace(t, 2*time.Second)
	logFilepath := filepath.Join(t.TempDir(), "palette.log")
	if err := startDetachedToLog("ok", []string{"sh", "-c", "exit 0"}, os.Environ(), logFilepath); err != nil {
		t.Errorf("exit 0 returned %v", err)
	}
}

func TestStartDetachedToLogSilentFailureNamesExitStatusAndLog(t *testing.T) {
	shortRexBackgroundGrace(t, 2*time.Second)
	logFilepath := filepath.Join(t.TempDir(), "palette.log")
	// Output an earlier run left in the log must not be quoted.
	if err := os.WriteFile(logFilepath, []byte("Error: stale from an earlier run\n"), 0644); err != nil {
		t.Fatal(err)
	}
	err := startDetachedToLog("reloadMission", []string{"sh", "-c", "exit 4"}, os.Environ(), logFilepath)
	if err == nil {
		t.Fatal("want an error for a command that exits 4")
	}
	msg := rexActionFailureMessage(err)
	if !strings.HasPrefix(msg, "reloadMission failed: ") || !strings.Contains(msg, "exit status 4") || !strings.Contains(msg, logFilepath) {
		t.Errorf("message = %q, want the name, exit status 4 and the log path", msg)
	}
	if strings.Contains(msg, "stale") {
		t.Errorf("message quotes an earlier run's output: %q", msg)
	}
}

func TestStartDetachedToLogCapsLongOutput(t *testing.T) {
	shortRexBackgroundGrace(t, 2*time.Second)
	logFilepath := filepath.Join(t.TempDir(), "palette.log")
	err := startDetachedToLog("x", []string{"sh", "-c", `i=0; while [ $i -lt 40 ]; do echo "Error: line $i of a long failure" >&2; i=$((i+1)); done; exit 1`}, os.Environ(), logFilepath)
	if err == nil {
		t.Fatal("want an error")
	}
	msg := rexActionFailureMessage(err)
	text := strings.TrimPrefix(msg, "x failed: ")
	if len([]rune(text)) > 300 {
		t.Errorf("text is %d runes, want at most 300: %q", len([]rune(text)), text)
	}
	if !strings.Contains(text, "line 0 of a long failure; Error: line 1") {
		t.Errorf("lines are not joined with '; ': %q", text)
	}
}

func TestStartDetachedToLogDetachesALongRunningCommand(t *testing.T) {
	shortRexBackgroundGrace(t, 500*time.Millisecond)
	dir := t.TempDir()
	logFilepath := filepath.Join(dir, "palette.log")
	pidFilepath := filepath.Join(dir, "pid")
	began := time.Now()
	err := startDetachedToLog("slow", []string{"sh", "-c", "echo $$ > '" + pidFilepath + "'; exec sleep 5"}, os.Environ(), logFilepath)
	elapsed := time.Since(began)
	if err != nil {
		t.Fatalf("a still-running command returned %v", err)
	}
	if elapsed > 500*time.Millisecond+time.Second {
		t.Errorf("returned after %v, want within the grace period plus a second", elapsed)
	}
	var pidText []byte
	var readErr error
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if pidText, readErr = os.ReadFile(pidFilepath); readErr == nil && len(pidText) > 0 {
			break
		}
	}
	if readErr != nil {
		t.Fatalf("the command never wrote its pid: %v", readErr)
	}
	pid, convErr := strconv.Atoi(strings.TrimSpace(string(pidText)))
	if convErr != nil {
		t.Fatal(convErr)
	}
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
	if err := syscall.Kill(pid, 0); err != nil {
		t.Errorf("the detached command is no longer running: %v", err)
	}
}

// TestDispatchEnvResolvesEditor: the EDITOR captured at inject reaches the
// command with its first word resolved against the dispatch PATH, because the
// draft split puts Rex's login PATH first and would otherwise pick a different
// binary, or none. The rest of the value is kept as written.
func TestDispatchEnvResolvesEditor(t *testing.T) {
	bin := t.TempDir()
	editorFilepath := filepath.Join(bin, "myed")
	if err := os.WriteFile(editorFilepath, []byte("#!/bin/sh\n"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "notexec"), []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	path := "/nonexistent/dir:" + bin
	for _, tc := range []struct{ editor, want string }{
		{"myed", editorFilepath},
		{"myed -s", editorFilepath + " -s"},
		{"myed  -c 'set x'", editorFilepath + "  -c 'set x'"},
		{"/opt/abs/ed -x", "/opt/abs/ed -x"},
		{"./rel/ed", "./rel/ed"},
		{"nosuch-editor -s", "nosuch-editor -s"},
		{"notexec", "notexec"},
	} {
		env := rexDispatchEnv("", "block:abc", "", path, tc.editor)
		if got := env["EDITOR"]; got != tc.want {
			t.Errorf("EDITOR %q: got %q, want %q", tc.editor, got, tc.want)
		}
	}
	if _, ok := rexDispatchEnv("", "block:abc", "", path, "")["EDITOR"]; ok {
		t.Error("an unset EDITOR was exported")
	}
}

// TestDispatchDraftSplitGetsResolvedEditor: the dispatcher's own EDITOR (the
// one agenc.lua carries) reaches the draft split, resolved.
func TestDispatchDraftSplitGetsResolvedEditor(t *testing.T) {
	rexTestDirpath(t, "")
	bin := t.TempDir()
	editorFilepath := filepath.Join(bin, "myed")
	if err := os.WriteFile(editorFilepath, []byte("#!/bin/sh\n"), 0755); err != nil {
		t.Fatal(err)
	}
	h := newRexDispatchHarness(t, rexTestMissionUUID, []string{"PATH=" + bin, "EDITOR=myed -w"})
	if err := h.d.dispatch("draft", "block:abc", "sess"); err != nil {
		t.Fatal(err)
	}
	if got := h.runner.envs[0]["EDITOR"]; got != editorFilepath+" -w" {
		t.Errorf("draft split EDITOR = %q, want %q", got, editorFilepath+" -w")
	}
}

// TestDispatchEnvLeavesEditorWhosePathHasWhitespace: agenc mission draft
// splits EDITOR on whitespace, so a resolved path holding a space (the
// JetBrains Toolbox scripts under "Application Support") would break the
// draft. Such a value passes through unresolved, like a name not found.
func TestDispatchEnvLeavesEditorWhosePathHasWhitespace(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "Application Support", "scripts")
	if err := os.MkdirAll(bin, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "goland"), []byte("#!/bin/sh\n"), 0755); err != nil {
		t.Fatal(err)
	}
	for _, editor := range []string{"goland", "goland --wait"} {
		if got := rexDispatchEnv("", "block:abc", "", bin, editor)["EDITOR"]; got != editor {
			t.Errorf("EDITOR %q: got %q, want it unchanged", editor, got)
		}
	}
}

// TestDispatchEnvSkipsEditorNotExecutableByUser: as exec.LookPath does, a
// file this user may not execute is skipped for a later PATH entry, even if
// another class has an exec bit.
func TestDispatchEnvSkipsEditorNotExecutableByUser(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root may execute any file with an exec bit")
	}
	first, second := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(first, "myed"), []byte("#!/bin/sh\n"), 0644); err != nil {
		t.Fatal(err)
	}
	// Group-executable only: the owner (this user) may not run it.
	if err := os.Chmod(filepath.Join(first, "myed"), 0670); err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(second, "myed")
	if err := os.WriteFile(want, []byte("#!/bin/sh\n"), 0755); err != nil {
		t.Fatal(err)
	}
	if got := rexDispatchEnv("", "block:abc", "", first+":"+second, "myed")["EDITOR"]; got != want {
		t.Errorf("EDITOR = %q, want %q", got, want)
	}
}

func TestDispatch_CreateMissionPrintsLocation(t *testing.T) {
	h := newRexDispatchHarness(t, "", nil)
	if err := h.d.dispatch("quickClaude", "block:abc", "sess"); err != nil {
		t.Fatal(err)
	}
	if got, want := h.stdout.String(), "{\"session_id\":\"session:s\",\"window_id\":\"window:w\",\"tab_index\":4}\n"; got != want {
		t.Errorf("stdout = %q, want %q", got, want)
	}
	if len(h.created) != 1 || h.created[0].CallingPane != "block:abc" {
		t.Errorf("created = %+v, want one request with CallingPane block:abc", h.created)
	}
	if len(h.started) != 0 {
		t.Errorf("start was called: %+v", h.started)
	}
}

func TestDispatch_CreateMissionErrorFails(t *testing.T) {
	h := newRexDispatchHarness(t, "", nil)
	cause := errors.New("server is down")
	h.createErr = cause
	err := h.d.dispatch("quickClaude", "block:abc", "sess")
	if err == nil {
		t.Fatal("want an error")
	}
	if stacktrace.RootCause(err) != cause {
		t.Errorf("root cause = %v, want %v", stacktrace.RootCause(err), cause)
	}
	if h.stdout.Len() != 0 {
		t.Errorf("stdout = %q, want empty", h.stdout.String())
	}
}

func TestDispatch_OpenRepoCreatesMissionForRepo(t *testing.T) {
	dirpath := rexTestDirpath(t, "")
	if err := os.MkdirAll(filepath.Join(config.GetReposDirpath(dirpath), "github.com", "a", "x"), 0755); err != nil {
		t.Fatal(err)
	}
	h := newRexDispatchHarness(t, "", nil)
	if err := h.d.dispatch("open-repo-github.com/a/x", "block:abc", "sess"); err != nil {
		t.Fatal(err)
	}
	if len(h.created) != 1 || h.created[0].Repo != "github.com/a/x" || h.created[0].CallingPane != "block:abc" {
		t.Errorf("created = %+v, want one request for github.com/a/x with CallingPane block:abc", h.created)
	}
	if len(h.started) != 0 {
		t.Errorf("start was called: %+v", h.started)
	}
}
