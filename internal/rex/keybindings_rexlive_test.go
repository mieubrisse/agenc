//go:build rexlive

package rex

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestLuaStringRoundTripsThroughRex evaluates each escaped literal in Rex's own
// Lua and reads the bytes back. Bytes, not the JSON string, because invalid
// UTF-8 cannot survive a JSON string intact.
func TestLuaStringRoundTripsThroughRex(t *testing.T) {
	if _, err := exec.LookPath("rex"); err != nil {
		t.Skip("rex not installed")
	}
	for _, s := range hostileCorpus {
		script := "local s = " + luaString(s) +
			" local t = {} for i = 1, #s do t[i] = s:byte(i) end return {n = #s, b = t}"
		out, err := exec.Command("rex", "--autostart=false", "do", "-e", script, "--json").Output()
		if err != nil {
			t.Fatalf("rex do for %q: %v", s, err)
		}
		var got struct {
			N int             `json:"n"`
			B json.RawMessage `json:"b"`
		}
		if err := json.Unmarshal(out, &got); err != nil {
			t.Fatalf("decode %s: %v", out, err)
		}
		var bytes []int
		if got.N > 0 {
			if err := json.Unmarshal(got.B, &bytes); err != nil {
				t.Fatalf("decode bytes %s: %v", got.B, err)
			}
		}
		if got.N != len(s) || len(bytes) != len(s) {
			t.Errorf("%q: Rex read %d bytes, want %d", s, got.N, len(s))
			continue
		}
		for i := range bytes {
			if bytes[i] != int(s[i]) {
				t.Errorf("%q: byte %d is %d, want %d", s, i, bytes[i], s[i])
			}
		}
	}
}

// stubAgencScript logs each call's arguments and prints what the real agenc
// prints for the subcommands agenc.lua runs: native New Mission items, and
// the location of the mission dispatch or create-mission made.
const stubAgencScript = `#!/bin/sh
printf '%s\n' "$*" >> "$(dirname "$0")/calls.log"
case "$*" in
  *new-mission-items*) echo '{"title":"New Mission","native":true,"items":[{"id":"github","title":"GitHub"}]}' ;;
  *"rex dispatch"*"-- newMission") ;;
  *"rex dispatch"*"-- slowCreate") sleep 40 ;;
  *"rex dispatch"*"-- slowOther") sleep 40 ;;
  *"rex dispatch"*"-- open-repo-slow") sleep 40 ;;
  *"rex dispatch"*) echo '{"session_id":"s","window_id":"w"}' ;;
  *create-mission*) echo '{"session_id":"s2","window_id":"w2"}' ;;
esac
`

// runAgencLuaAction loads the generated agenc.lua under rex do with rex
// shadowed by a table whose action, bind, client.queue, ui.pick and ui.input
// are stubs, then runs one action. Nothing reaches a real client, session or
// window: the queue only records, and agenc is the stub above. It returns
// the queued client actions, the stub's call log and what the action raised.
func runAgencLuaAction(t *testing.T, ctx, args, pickReturns string) (queued []map[string]string, calls []string, raised string) {
	t.Helper()
	return runAgencLuaActionInput(t, ctx, args, pickReturns, `"o/r"`)
}

// runAgencLuaActionInput is runAgencLuaAction with the Lua expression that
// the rex.ui.input stub returns.
func runAgencLuaActionInput(t *testing.T, ctx, args, pickReturns, inputReturns string) (queued []map[string]string, calls []string, raised string) {
	t.Helper()
	if _, err := exec.LookPath("rex"); err != nil {
		t.Skip("rex not installed")
	}
	dir := t.TempDir()
	stub := filepath.Join(dir, "agenc")
	if err := os.WriteFile(stub, []byte(stubAgencScript), 0755); err != nil {
		t.Fatal(err)
	}
	lua := GenerateAgencLua(LuaParams{AgencPath: stub, PATH: "/usr/bin:/bin", CreateCommands: []string{"quickClaude", "slowCreate"}})
	script := `local real = rex
local actions = {}
local queued = {}
local rex = setmetatable({
  action = function(t) actions[t.name] = t end,
  bind = function() end,
  client = {queue = function(name, a) queued[#queued + 1] = {name = name, session_id = a.session_id, window_id = a.window_id} end},
  ui = {pick = function() return ` + pickReturns + ` end, input = function() return ` + inputReturns + ` end},
}, {__index = real})
` + lua + `
local ok, err = pcall(actions["agenc_run"].run, ` + ctx + `, ` + args + `)
return {ok = ok, err = err and tostring(err) or "", queued = queued}
`
	out, err := exec.Command("rex", "--autostart=false", "do", "-e", script, "--json").Output()
	if err != nil {
		t.Fatalf("rex do: %v\n%s", err, out)
	}
	var got struct {
		OK     bool            `json:"ok"`
		Err    string          `json:"err"`
		Queued json.RawMessage `json:"queued"`
	}
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("decode %s: %v", out, err)
	}
	// An empty Lua table encodes as {} rather than [].
	if s := strings.TrimSpace(string(got.Queued)); s != "{}" && s != "" {
		if err := json.Unmarshal(got.Queued, &queued); err != nil {
			t.Fatalf("decode queued %s: %v", got.Queued, err)
		}
	}
	log, _ := os.ReadFile(filepath.Join(dir, "calls.log"))
	if !got.OK {
		raised = got.Err
	}
	return queued, strings.Split(strings.TrimSpace(string(log)), "\n"), raised
}

func mustNotRaise(t *testing.T, raised string) {
	t.Helper()
	if raised != "" {
		t.Fatalf("action raised: %s", raised)
	}
}

func TestAgencLuaQuickClaudeSwitchesTabUnderRex(t *testing.T) {
	queued, calls, raised := runAgencLuaAction(t, `{client_id = "c", block_id = "b", session_id = "s0"}`, `{command = "quickClaude"}`, "nil")
	mustNotRaise(t, raised)
	if len(calls) != 1 || !strings.HasSuffix(calls[0], "rex dispatch --block b --session s0 -- quickClaude") {
		t.Errorf("calls = %q", calls)
	}
	if len(queued) != 1 || queued[0]["name"] != "session.select" || queued[0]["session_id"] != "s" || queued[0]["window_id"] != "w" {
		t.Errorf("queued = %v, want one session.select s/w", queued)
	}
}

func TestAgencLuaWithoutClientCreatesButDoesNotSwitch(t *testing.T) {
	queued, calls, raised := runAgencLuaAction(t, `{}`, `{command = "quickClaude"}`, "nil")
	mustNotRaise(t, raised)
	if len(calls) != 1 || !strings.HasSuffix(calls[0], "rex dispatch -- quickClaude") {
		t.Errorf("calls = %q", calls)
	}
	if len(queued) != 0 {
		t.Errorf("queued = %v with no client_id, want none", queued)
	}
}

func TestAgencLuaNewMissionGithubCreatesAndSwitches(t *testing.T) {
	queued, calls, raised := runAgencLuaAction(t, `{client_id = "c"}`, `{command = "newMission"}`, `"github"`)
	mustNotRaise(t, raised)
	if len(calls) != 2 || !strings.HasSuffix(calls[0], "rex new-mission-items --") || !strings.HasSuffix(calls[1], "rex create-mission -- github:o/r") {
		t.Errorf("calls = %q", calls)
	}
	if len(queued) != 1 || queued[0]["session_id"] != "s2" || queued[0]["window_id"] != "w2" {
		t.Errorf("queued = %v, want one session.select s2/w2", queued)
	}
}

func TestAgencLuaNewMissionBlankGithubRefIsACancel(t *testing.T) {
	for _, input := range []string{`""`, `"   "`} {
		queued, calls, raised := runAgencLuaActionInput(t, `{client_id = "c"}`, `{command = "newMission"}`, `"github"`, input)
		mustNotRaise(t, raised)
		if len(calls) != 1 || !strings.HasSuffix(calls[0], "rex new-mission-items --") || len(queued) != 0 {
			t.Errorf("input %s: calls = %q queued = %v, want items only and no create", input, calls, queued)
		}
	}
}

func TestAgencLuaNewMissionFallsBackWhenPromptsUnsupported(t *testing.T) {
	queued, calls, raised := runAgencLuaAction(t, `{client_id = "c"}`, `{command = "newMission"}`, `nil, "unsupported"`)
	mustNotRaise(t, raised)
	if len(calls) != 2 || !strings.HasSuffix(calls[1], "rex dispatch -- newMission") {
		t.Errorf("calls = %q", calls)
	}
	if len(queued) != 0 {
		t.Errorf("queued = %v; the layer prints no location, want none", queued)
	}
}

func TestAgencLuaNewMissionCancelIsSilent(t *testing.T) {
	queued, calls, raised := runAgencLuaAction(t, `{client_id = "c"}`, `{command = "newMission"}`, `nil, "cancelled"`)
	mustNotRaise(t, raised)
	if len(calls) != 1 || len(queued) != 0 {
		t.Errorf("calls = %q queued = %v, want items only and no switch", calls, queued)
	}
}

// TestAgencLuaCreateTimeoutSaysMissionIsStarting: a 25-second create that
// rex.exec stops (timed_out) raises the message pointing at Attach Mission.
// Takes 25 seconds.
func TestAgencLuaCreateTimeoutSaysMissionIsStarting(t *testing.T) {
	queued, _, raised := runAgencLuaAction(t, `{client_id = "c"}`, `{command = "slowCreate"}`, "nil")
	want := "The mission is still starting; it will appear in the pool. Switch to it with Attach Mission."
	if raised != want {
		t.Errorf("raised %q, want %q", raised, want)
	}
	if len(queued) != 0 {
		t.Errorf("queued = %v after a timeout, want none", queued)
	}
}

// TestAgencLuaOpenRepoTimeoutSaysMissionIsStarting: an Open <repo> entry is
// a create by its name prefix, though inject never lists it. Takes 25 seconds.
func TestAgencLuaOpenRepoTimeoutSaysMissionIsStarting(t *testing.T) {
	_, _, raised := runAgencLuaAction(t, `{client_id = "c"}`, `{command = "open-repo-slow"}`, "nil")
	want := "The mission is still starting; it will appear in the pool. Switch to it with Attach Mission."
	if raised != want {
		t.Errorf("raised %q, want %q", raised, want)
	}
}

// TestAgencLuaOtherTimeoutIsGeneric: a palette command that creates no
// mission and times out must not claim a mission is starting. Takes 25 seconds.
func TestAgencLuaOtherTimeoutIsGeneric(t *testing.T) {
	queued, _, raised := runAgencLuaAction(t, `{client_id = "c"}`, `{command = "slowOther"}`, "nil")
	if raised != "AgenC took too long to answer." {
		t.Errorf("raised %q, want the generic timeout message", raised)
	}
	if len(queued) != 0 {
		t.Errorf("queued = %v after a timeout, want none", queued)
	}
}
