package rex

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/odyssey/agenc/internal/config"
)

func resolvedBuiltin(name string) config.ResolvedPaletteCommand {
	b := config.BuiltinPaletteCommands[name]
	return config.ResolvedPaletteCommand{Name: name, Command: *b.Command, IsBuiltin: true}
}

func TestEveryBuiltinHasARexPlanOrIsHidden(t *testing.T) {
	for _, name := range config.BuiltinPaletteCommandOrder() {
		cmd := resolvedBuiltin(name)
		plan := PlanFor(cmd)
		if plan.Kind == PlanShell && strings.Contains(cmd.Command, "tmux") {
			t.Errorf("builtin %q runs tmux but has no Rex plan: it would fall through to sh -c", name)
		}
	}
}

func TestBuiltinPlanTable(t *testing.T) {
	want := map[string]PlanKind{
		"quickClaude": PlanCreateMission, "talkToAgenc": PlanCreateMission, "detachMission": PlanArgv,
		"stopMission": PlanArgv, "reloadMission": PlanArgv, "sendFeedback": PlanCreateMission,
		"starAgenc": PlanArgv,
		"shell":     PlanNewTab, "copyMissionUuid": PlanShell, "exitTmux": PlanUnsupported,
		"sideShell": PlanSplitShell, "draft": PlanSplitArgv,
	}
	for name, kind := range want {
		if got := PlanFor(resolvedBuiltin(name)).Kind; got != kind {
			t.Errorf("%s: kind = %v, want %v", name, got, kind)
		}
	}
	layers := map[string][2]float64{
		"showNotifications": {0.95, 0.90}, "switchMission": {0.85, 0.80},
		"newMission": {0.68, 0.63}, "renameSession": {0.68, 0.63},
		"removeMission": {0.68, 0.63}, "nukeMissions": {0.68, 0.63},
		"stashWorkspace": {0.68, 0.63}, "restoreWorkspace": {0.68, 0.63},
	}
	for name, wh := range layers {
		p := PlanFor(resolvedBuiltin(name))
		if p.Kind != PlanLayer || p.W != wh[0] || p.H != wh[1] {
			t.Errorf("%s: plan = %+v, want layer %v", name, p, wh)
		}
	}
	if !PlanFor(resolvedBuiltin("sideShell")).MissionDir {
		t.Error("sideShell must run in the mission directory")
	}
}

func TestBuiltinPlanArgvExact(t *testing.T) {
	u := "$AGENC_CALLING_MISSION_UUID"
	want := map[string][]string{
		"quickClaude":       nil,
		"talkToAgenc":       nil,
		"detachMission":     {"agenc", "mission", "detach", u},
		"stopMission":       {"agenc", "mission", "stop", u},
		"reloadMission":     {"agenc", "mission", "reload", u},
		"sendFeedback":      nil,
		"starAgenc":         {"agenc", "star"},
		"showNotifications": {"agenc", "notification", "manage"},
		"switchMission":     {"agenc", "mission", "attach"},
		"newMission":        {"agenc", "mission", "new"},
		"renameSession":     {"agenc", "mission", "rename", u},
		"removeMission":     {"agenc", "mission", "rm"},
		"nukeMissions":      {"agenc", "mission", "nuke"},
		"stashWorkspace":    {"agenc", "stash", "push"},
		"restoreWorkspace":  {"agenc", "stash", "pop"},
		"draft":             {"agenc", "mission", "draft", u},
		"sideShell":         nil,
		"shell":             nil,
		"copyMissionUuid":   nil,
		"exitTmux":          nil,
	}
	for name, argv := range want {
		if got := PlanFor(resolvedBuiltin(name)).Argv; !reflect.DeepEqual(got, argv) {
			t.Errorf("%s: argv = %q, want %q", name, got, argv)
		}
	}
}

func TestOverriddenBuiltinUsesShellOrUnsupported(t *testing.T) {
	cmd := resolvedBuiltin("showNotifications")
	cmd.Command = "echo hi"
	if k := PlanFor(cmd).Kind; k != PlanShell {
		t.Errorf("overridden builtin: kind = %v, want PlanShell", k)
	}
	cmd.Command = "tmux display-popup -E 'echo hi'"
	if k := PlanFor(cmd).Kind; k != PlanUnsupported {
		t.Errorf("overridden builtin with tmux: kind = %v, want PlanUnsupported", k)
	}
}

func TestCustomTmuxCommandIsUnsupported(t *testing.T) {
	custom := config.ResolvedPaletteCommand{Name: "mine", Command: "tmux new-window htop"}
	if k := PlanFor(custom).Kind; k != PlanUnsupported {
		t.Errorf("kind = %v, want PlanUnsupported", k)
	}
	custom.Command = "echo hi"
	if k := PlanFor(custom).Kind; k != PlanShell {
		t.Errorf("kind = %v, want PlanShell", k)
	}
}

func TestPlanFor_CreateMissionBuiltins(t *testing.T) {
	want := map[string]CreateSpec{
		"quickClaude":  {},
		"talkToAgenc":  {Adjutant: true},
		"sendFeedback": {Adjutant: true, Prompt: "I'd like to send feedback about AgenC"},
	}
	for name, spec := range want {
		p := PlanFor(resolvedBuiltin(name))
		if p.Kind != PlanCreateMission || p.Create != spec {
			t.Errorf("%s: plan = %+v, want PlanCreateMission with %+v", name, p, spec)
		}
	}
	open := config.ResolvedPaletteCommand{Name: "open-repo-github.com/o/r", Command: "agenc mission new github.com/o/r"}
	p := PlanFor(open)
	if p.Kind != PlanCreateMission || p.Create != (CreateSpec{Repo: "github.com/o/r"}) {
		t.Errorf("open-repo: plan = %+v", p)
	}
}

func TestPlanFor_OverriddenQuickClaudeIsShell(t *testing.T) {
	cmd := resolvedBuiltin("quickClaude")
	cmd.Command = "echo hi"
	if k := PlanFor(cmd).Kind; k != PlanShell {
		t.Errorf("kind = %v, want PlanShell", k)
	}
}

type call struct {
	stdin []byte
	args  []string
}

func recordingRunner(calls *[]call, responses ...string) Runner {
	i := 0
	return Runner{run: func(stdin []byte, args ...string) ([]byte, error) {
		*calls = append(*calls, call{stdin, args})
		var out string
		if i < len(responses) {
			out = responses[i]
		}
		i++
		return []byte(out), nil
	}}
}

func TestLayerArgsCarryPATHAndCallerEnv(t *testing.T) {
	var calls []call
	r := recordingRunner(&calls, `{"session_id":"session:s1","block":{"window_id":"window:w1"}}`, `{}`)
	argv := []string{"agenc", "notification", "manage"}
	env := map[string]string{"PATH": "/opt/homebrew/bin:/usr/bin", "AGENC_CALLING_PANE_ID": "block:b1"}
	if err := r.OpenLayer("block:b1", argv, env, 0.68, 0.63); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 2 {
		t.Fatalf("calls = %d, want 2", len(calls))
	}
	wantInspect := []string{"--autostart=false", "block", "inspect", "block:b1", "--json"}
	if !reflect.DeepEqual(calls[0].args, wantInspect) {
		t.Errorf("inspect args = %v, want %v", calls[0].args, wantInspect)
	}
	wantCall := []string{"--autostart=false", "api", "call", "-s", "block:b1", "session.new_layer", "-"}
	if !reflect.DeepEqual(calls[1].args, wantCall) {
		t.Errorf("call args = %v, want %v", calls[1].args, wantCall)
	}
	var body struct {
		WindowID string    `json:"window_id"`
		Bounds   []float64 `json:"bounds"`
		Focus    bool      `json:"focus"`
		Layout   struct {
			Block struct {
				Flavor  string `json:"flavor"`
				Label   string `json:"label"`
				Options struct {
					Command []string          `json:"command"`
					Env     map[string]string `json:"env"`
				} `json:"options"`
			} `json:"block"`
		} `json:"layout"`
	}
	if err := json.Unmarshal(calls[1].stdin, &body); err != nil {
		t.Fatal(err)
	}
	if body.WindowID != "window:w1" || !body.Focus || body.Layout.Block.Label != "agenc" ||
		body.Layout.Block.Flavor != "com.superlogical.terminal.shell" {
		t.Errorf("body = %s", calls[1].stdin)
	}
	wantBounds := []float64{(1 - 0.68) / 2, (1 - 0.63) / 2, 0.68, 0.63}
	if len(body.Bounds) != 4 {
		t.Fatalf("bounds = %v", body.Bounds)
	}
	for i := range wantBounds {
		if math.Abs(body.Bounds[i]-wantBounds[i]) > 1e-9 {
			t.Errorf("bounds = %v, want %v", body.Bounds, wantBounds)
		}
	}
	if !reflect.DeepEqual(body.Layout.Block.Options.Command, argv) {
		t.Errorf("command = %v, want %v", body.Layout.Block.Options.Command, argv)
	}
	if !reflect.DeepEqual(body.Layout.Block.Options.Env, env) {
		t.Errorf("env = %v, want %v", body.Layout.Block.Options.Env, env)
	}
}

func TestSplitPassesArgvAfterDashDash(t *testing.T) {
	var calls []call
	r := recordingRunner(&calls, `{}`)
	argv := []string{"agenc", "mission", "draft", "u; rm -rf ~"}
	if err := r.Split("block:b1", "/work/dir", argv, map[string]string{"B": "2", "A": "1"}); err != nil {
		t.Fatal(err)
	}
	want := []string{"--autostart=false", "split", "-b", "block:b1", "--split=right", "-c", "/work/dir",
		"--env", "A=1", "--env", "B=2", "--", "agenc", "mission", "draft", "u; rm -rf ~"}
	if !reflect.DeepEqual(calls[0].args, want) {
		t.Errorf("args = %v, want %v", calls[0].args, want)
	}
	calls = nil
	if err := r.Split("block:b1", "/w", nil, nil); err != nil {
		t.Fatal(err)
	}
	for _, a := range calls[0].args {
		if a == "--" {
			t.Errorf("empty argv must not add --: %v", calls[0].args)
		}
	}
}

func TestNewTabArgs(t *testing.T) {
	var calls []call
	r := recordingRunner(&calls, `{}`)
	if err := r.NewTab("agenc-main", "/w", map[string]string{"K": "V"}); err != nil {
		t.Fatal(err)
	}
	want := []string{"--autostart=false", "run", "-s", "agenc-main", "-c", "/w", "--env", "K=V"}
	if !reflect.DeepEqual(calls[0].args, want) {
		t.Errorf("args = %v, want %v", calls[0].args, want)
	}
}

func TestRunnerAlwaysPassesAutostartFalse(t *testing.T) {
	var calls []call
	r := recordingRunner(&calls, `{"block":{"window_id":"w"}}`, `{}`, `{}`, `{}`)
	_ = r.OpenLayer("block:b", []string{"x"}, nil, 0.5, 0.5)
	_ = r.Split("block:b", "/w", nil, nil)
	_ = r.NewTab("s", "/w", nil)
	if len(calls) != 4 {
		t.Fatalf("calls = %d, want 4", len(calls))
	}
	for i, c := range calls {
		if len(c.args) == 0 || c.args[0] != "--autostart=false" {
			t.Errorf("call %d args = %v: missing leading --autostart=false", i, c.args)
		}
	}
	// NewRunner wires the same prefix to the real binary.
	if NewRunner().run == nil {
		t.Error("NewRunner has no run function")
	}
}

func TestOpenLayerPropagatesErrors(t *testing.T) {
	r := Runner{run: func([]byte, ...string) ([]byte, error) { return nil, fmt.Errorf("boom") }}
	if err := r.OpenLayer("block:b", []string{"x"}, nil, 0.5, 0.5); err == nil {
		t.Error("expected error")
	}
}

func TestPlanForReturnsIndependentArgv(t *testing.T) {
	for _, name := range []string{"stopMission", "sendFeedback", "renameSession"} {
		p := PlanFor(resolvedBuiltin(name))
		want := append([]string(nil), p.Argv...)
		for i := range p.Argv {
			p.Argv[i] = "uuid-1"
		}
		if got := PlanFor(resolvedBuiltin(name)).Argv; !reflect.DeepEqual(got, want) {
			t.Errorf("%s: mutating one result changed the next: %v, want %v", name, got, want)
		}
	}
}

func TestNewRunnerPassesAutostartFalseExactlyOnce(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "args")
	script := "#!/bin/sh\nfor a in \"$@\"; do printf '%s\\n' \"$a\"; done > " + out + "\n"
	if err := os.WriteFile(filepath.Join(dir, "rex"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	if err := NewRunner().Split("block:b", "/w", []string{"x"}, nil); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	want := "--autostart=false\nsplit\n-b\nblock:b\n--split=right\n-c\n/w\n--\nx\n"
	if string(data) != want {
		t.Errorf("real argv = %q, want %q", data, want)
	}
}

// TestSplitAndNewTabOmitCwdWhenEmpty: the draft split has no mission
// directory, and `-c ""` is not "the caller's directory"; with no cwd, Rex
// chooses, as tmux split-window does without -c.
func TestSplitAndNewTabOmitCwdWhenEmpty(t *testing.T) {
	var calls []call
	r := recordingRunner(&calls, `{}`, `{}`)
	if err := r.Split("block:b1", "", []string{"agenc"}, nil); err != nil {
		t.Fatal(err)
	}
	if err := r.NewTab("s", "", nil); err != nil {
		t.Fatal(err)
	}
	want := [][]string{
		{"--autostart=false", "split", "-b", "block:b1", "--split=right", "--", "agenc"},
		{"--autostart=false", "run", "-s", "s"},
	}
	for i := range want {
		if !reflect.DeepEqual(calls[i].args, want[i]) {
			t.Errorf("args = %v, want %v", calls[i].args, want[i])
		}
	}
}
