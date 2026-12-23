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
// prints for the subcommands agenc.lua runs: native New Mission and Attach
// Mission items (a search for "nothing" finds none), and the location of the
// mission dispatch, create-mission or attach-mission reached. The layers
// that newMission and switchMission open print nothing.
const stubAgencScript = `#!/bin/sh
printf '%s\n' "$*" >> "$(dirname "$0")/calls.log"
case "$*" in
  *palette-items*) echo '{"title":"AgenC","items":[{"id":"switchMission","title":"Attach Mission"}]}' ;;
  *new-mission-items*) echo '{"title":"New Mission","native":true,"items":[{"id":"github","title":"GitHub"}]}' ;;
  *"attach-mission-items"*"--query=nothing"*) echo '{"native":true,"items":[]}' ;;
  *"attach-mission-items"*"--query="*) echo '{"native":true,"items":[{"id":"m2","title":"found"}]}' ;;
  *"attach-mission-items"*) echo '{"native":true,"items":[{"id":"m1","title":"recent"}]}' ;;
  *"rex attach-mission "*"-- slow") sleep 40 ;;
  *"rex attach-mission "*) echo '{"session_id":"s3","window_id":"w3"}' ;;
  *"rex dispatch"*"-- newMission") ;;
  *"rex dispatch"*"-- switchMission") ;;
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
	r := runAgencLua(t, ctx, args, pickReturns, inputReturns)
	return r.queued, r.calls, r.raised
}

// luaRun is what one action did under the stubs: the client actions it
// queued, the stub agenc's call log, what it raised, and the title and
// allow_other of each rex.ui.pick it showed, in order.
type luaRun struct {
	queued []map[string]string
	calls  []string
	raised string
	picks  []luaPick
}

type luaPick struct {
	Title      string `json:"title"`
	AllowOther bool   `json:"allow_other"`
	Items      int    `json:"items"`
}

// runAgencLua runs one agenc_run action. pickReturns is a Lua expression
// evaluated on each rex.ui.pick call, with n the call's number from 1, so a
// test can answer the first and second picks differently.
func runAgencLua(t *testing.T, ctx, args, pickReturns, inputReturns string) luaRun {
	t.Helper()
	return runAgencLuaWith(t, "", ctx, args, pickReturns, inputReturns)
}

// runAgencLuaWith is runAgencLua with extra Lua run before agenc.lua loads,
// which may replace more of the rex table.
func runAgencLuaWith(t *testing.T, stubs, ctx, args, pickReturns, inputReturns string) luaRun {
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
local picks = {}
local n = 0
local rex = setmetatable({
  action = function(t) actions[t.name] = t end,
  bind = function() end,
  client = {queue = function(name, a) queued[#queued + 1] = {name = name, session_id = a.session_id, window_id = a.window_id, index = a.index and tostring(a.index)} end},
  ui = {pick = function(spec)
    n = n + 1
    picks[n] = {title = spec.title, allow_other = spec.allow_other == true, items = #(spec.items or {})}
    return ` + pickReturns + `
  end, input = function() return ` + inputReturns + ` end},
}, {__index = real})
` + stubs + lua + `
local ok, err = pcall(actions["agenc_run"].run, ` + ctx + `, ` + args + `)
return {ok = ok, err = err and tostring(err) or "", queued = queued, picks = picks}
`
	out, err := exec.Command("rex", "--autostart=false", "do", "-e", script, "--json").Output()
	if err != nil {
		t.Fatalf("rex do: %v\n%s", err, out)
	}
	var got struct {
		OK     bool            `json:"ok"`
		Err    string          `json:"err"`
		Queued json.RawMessage `json:"queued"`
		Picks  json.RawMessage `json:"picks"`
	}
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("decode %s: %v", out, err)
	}
	var r luaRun
	// An empty Lua table encodes as {} rather than [].
	if s := strings.TrimSpace(string(got.Queued)); s != "{}" && s != "" {
		if err := json.Unmarshal(got.Queued, &r.queued); err != nil {
			t.Fatalf("decode queued %s: %v", got.Queued, err)
		}
	}
	if s := strings.TrimSpace(string(got.Picks)); s != "{}" && s != "" {
		if err := json.Unmarshal(got.Picks, &r.picks); err != nil {
			t.Fatalf("decode picks %s: %v", got.Picks, err)
		}
	}
	log, _ := os.ReadFile(filepath.Join(dir, "calls.log"))
	if !got.OK {
		r.raised = got.Err
	}
	r.calls = strings.Split(strings.TrimSpace(string(log)), "\n")
	return r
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

// TestAgencLuaAttachMissionPickSwitchesTab: picking a listed mission attaches
// it and switches the calling app to the location attach-mission reports.
func TestAgencLuaAttachMissionPickSwitchesTab(t *testing.T) {
	r := runAgencLua(t, `{client_id = "c", block_id = "b", session_id = "s0"}`, `{command = "switchMission"}`, `"m1"`, "nil")
	mustNotRaise(t, r.raised)
	if len(r.calls) != 2 || !strings.HasSuffix(r.calls[0], "rex attach-mission-items --block b --session s0 --") ||
		!strings.HasSuffix(r.calls[1], "rex attach-mission --block b --session s0 -- m1") {
		t.Errorf("calls = %q", r.calls)
	}
	if len(r.picks) != 1 || r.picks[0].Title != "Attach Mission" || !r.picks[0].AllowOther || r.picks[0].Items != 1 {
		t.Errorf("picks = %+v, want one Attach Mission pick of 1 item taking typed text", r.picks)
	}
	if len(r.queued) != 1 || r.queued[0]["name"] != "session.select" || r.queued[0]["session_id"] != "s3" || r.queued[0]["window_id"] != "w3" {
		t.Errorf("queued = %v, want one session.select s3/w3", r.queued)
	}
}

func TestAgencLuaAttachMissionFromPaletteSwitchesTab(t *testing.T) {
	// The palette's own pick answers switchMission; the attach picker then
	// answers m1.
	r := runAgencLua(t, `{client_id = "c"}`, `{}`, `(n == 1) and "switchMission" or "m1"`, "nil")
	if len(r.queued) != 1 || r.queued[0]["session_id"] != "s3" {
		t.Errorf("raised %q calls = %q queued = %v, want the attach to switch to s3", r.raised, r.calls, r.queued)
	}
}

func TestAgencLuaAttachMissionSearchThenPickSwitchesTab(t *testing.T) {
	r := runAgencLua(t, `{client_id = "c"}`, `{command = "switchMission"}`, `(n == 1) and {text = "  fix the bug  "} or "m2"`, "nil")
	mustNotRaise(t, r.raised)
	if len(r.calls) != 3 || !strings.HasSuffix(r.calls[0], "rex attach-mission-items --") ||
		!strings.HasSuffix(r.calls[1], "rex attach-mission-items --query=fix the bug --") ||
		!strings.HasSuffix(r.calls[2], "rex attach-mission -- m2") {
		t.Errorf("calls = %q", r.calls)
	}
	if len(r.picks) != 2 || r.picks[1].Title != "Search results" || r.picks[1].AllowOther || r.picks[1].Items != 1 {
		t.Errorf("picks = %+v, want a second plain Search results pick of 1 item", r.picks)
	}
	if len(r.queued) != 1 || r.queued[0]["session_id"] != "s3" || r.queued[0]["window_id"] != "w3" {
		t.Errorf("queued = %v, want one session.select s3/w3", r.queued)
	}
}

func TestAgencLuaAttachMissionEmptySearchSaysSo(t *testing.T) {
	r := runAgencLua(t, `{client_id = "c"}`, `{command = "switchMission"}`, `{text = "nothing"}`, "nil")
	if r.raised != "No missions match nothing." {
		t.Errorf("raised %q, want the no-match message", r.raised)
	}
	if len(r.picks) != 1 || len(r.calls) != 2 || len(r.queued) != 0 {
		t.Errorf("picks = %+v calls = %q queued = %v, want no second pick, no attach, no switch", r.picks, r.calls, r.queued)
	}
}

func TestAgencLuaAttachMissionBlankTextIsACancel(t *testing.T) {
	r := runAgencLua(t, `{client_id = "c"}`, `{command = "switchMission"}`, `{text = "   "}`, "nil")
	mustNotRaise(t, r.raised)
	if len(r.calls) != 1 || len(r.queued) != 0 {
		t.Errorf("calls = %q queued = %v, want items only", r.calls, r.queued)
	}
}

func TestAgencLuaAttachMissionCancelIsSilent(t *testing.T) {
	for _, pick := range []string{
		`nil, "cancelled"`,
		`nil, "timeout"`,
		`(n == 1) and {text = "fix"} or nil, "cancelled"`,
	} {
		r := runAgencLua(t, `{client_id = "c"}`, `{command = "switchMission"}`, pick, "nil")
		mustNotRaise(t, r.raised)
		for _, c := range r.calls {
			if strings.Contains(c, "rex attach-mission ") || strings.Contains(c, "dispatch") {
				t.Errorf("pick %s: call %q after a cancel", pick, c)
			}
		}
		if len(r.queued) != 0 {
			t.Errorf("pick %s: queued = %v, want none", pick, r.queued)
		}
		// The third case cancels at the second pick, so that pick must have
		// been shown: the search results.
		if strings.HasPrefix(pick, "(n == 1)") && (len(r.picks) != 2 || r.picks[1].Title != "Search results") {
			t.Errorf("pick %s: picks = %+v, want the cancel at a second Search results pick", pick, r.picks)
		}
	}
}

// TestAgencLuaAttachMissionFallsBackToLayerAtSecondPick: when the search
// results pick cannot be shown (busy), the fzf layer opens instead, and
// nothing is attached or queued.
func TestAgencLuaAttachMissionFallsBackToLayerAtSecondPick(t *testing.T) {
	r := runAgencLua(t, `{client_id = "c"}`, `{command = "switchMission"}`, `(n == 1) and {text = "fix"} or nil, "busy"`, "nil")
	mustNotRaise(t, r.raised)
	if len(r.picks) != 2 || r.picks[1].Title != "Search results" {
		t.Errorf("picks = %+v, want the busy answer at the second Search results pick", r.picks)
	}
	if len(r.calls) == 0 || !strings.HasSuffix(r.calls[len(r.calls)-1], "rex dispatch -- switchMission") {
		t.Errorf("calls = %q, want the layer last", r.calls)
	}
	for _, c := range r.calls {
		if strings.Contains(c, "rex attach-mission ") {
			t.Errorf("call %q after the fallback, want no attach", c)
		}
	}
	if len(r.queued) != 0 {
		t.Errorf("queued = %v, want none", r.queued)
	}
}

func TestAgencLuaAttachMissionFallsBackToLayer(t *testing.T) {
	for _, why := range []string{"unsupported", "no_client", "busy"} {
		r := runAgencLua(t, `{client_id = "c"}`, `{command = "switchMission"}`, `nil, "`+why+`"`, "nil")
		mustNotRaise(t, r.raised)
		if len(r.calls) != 2 || !strings.HasSuffix(r.calls[1], "rex dispatch -- switchMission") {
			t.Errorf("%s: calls = %q, want the layer", why, r.calls)
		}
		if len(r.queued) != 0 {
			t.Errorf("%s: queued = %v; the layer prints no location, want none", why, r.queued)
		}
	}
}

func TestAgencLuaAttachMissionOtherReasonIsRaised(t *testing.T) {
	r := runAgencLua(t, `{client_id = "c"}`, `{command = "switchMission"}`, `nil, "failed", "boom"`, "nil")
	if r.raised != "Attach Mission got no answer: failed: boom" {
		t.Errorf("raised %q", r.raised)
	}
}

func TestAgencLuaAttachMissionWithoutClientAttachesButDoesNotSwitch(t *testing.T) {
	r := runAgencLua(t, `{}`, `{command = "switchMission"}`, `"m1"`, "nil")
	mustNotRaise(t, r.raised)
	if len(r.calls) != 2 || !strings.HasSuffix(r.calls[1], "rex attach-mission -- m1") {
		t.Errorf("calls = %q", r.calls)
	}
	if len(r.queued) != 0 {
		t.Errorf("queued = %v with no client_id, want none", r.queued)
	}
}

// TestAgencLuaAttachMissionTimeoutSaysMissionIsResuming: attaching a stopped
// mission resumes it, which can outlast the create limit. The server still
// finishes the attach and links the tab into the caller's session (not the
// pool), so that timeout says the mission is resuming and its tab will open
// here, not that AgenC failed. Takes 25 seconds.
func TestAgencLuaAttachMissionTimeoutSaysMissionIsResuming(t *testing.T) {
	r := runAgencLua(t, `{client_id = "c"}`, `{command = "switchMission"}`, `"slow"`, "nil")
	want := "The mission is still resuming; its tab will open in this session. Run Attach Mission again to switch to it."
	if r.raised != want {
		t.Errorf("raised %q, want %q", r.raised, want)
	}
	if len(r.queued) != 0 {
		t.Errorf("queued = %v after a timeout, want none", r.queued)
	}
}

// remoteHostStub stands in for a session on another Rex server: rex.servers
// names the server, and the hidden block run_remote opens there prints output
// and exits 0.
func remoteHostStub(output string) string {
	return `rex.servers = function() return {"studio"} end
rex.call = function(method, a)
  if method == "session.new_block" then return {block_id = "remote"} end
  if method == "block.close" then return {} end
  if a.method == "process" then return {last_exit = {exit_code = 0}} end
  return {content = ` + "[==[" + output + "]==]" + `}
end
`
}

// session.select looks for the session on the app's own server, so a tab on
// another server is reached by its place in the session the app is showing.
func TestAgencLuaRemoteSessionGoesToTheTabByPosition(t *testing.T) {
	const ctx = `{client_id = "c", block_id = "b", session_id = "s0", server = "studio"}`
	for _, tc := range []struct {
		name, output, wantIndex string
	}{
		{"position reported", `{"session_id":"s","window_id":"w","tab_index":3}`, "3"},
		{"older server reports no position", `{"session_id":"s","window_id":"w"}`, ""},
		{"position is not a number", `{"session_id":"s","window_id":"w","tab_index":"3"}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := runAgencLuaWith(t, remoteHostStub(tc.output), ctx, `{command = "quickClaude"}`, "nil", "nil")
			mustNotRaise(t, r.raised)
			if tc.wantIndex == "" {
				if len(r.queued) != 0 {
					t.Errorf("queued = %v, want none", r.queued)
				}
				return
			}
			if len(r.queued) != 1 || r.queued[0]["name"] != "client.tab.goto" || r.queued[0]["index"] != tc.wantIndex {
				t.Errorf("queued = %v, want one client.tab.goto %s", r.queued, tc.wantIndex)
			}
		})
	}
}
