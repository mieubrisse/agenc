package rex

import (
	"math/rand"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"testing/quick"

	"github.com/odyssey/agenc/internal/config"
)

func TestBindingKeyTranslatesTodaysDefaults(t *testing.T) {
	tests := map[string]string{
		"-n C-y": "ctrl+y",
		"-n C-n": "ctrl+n",
		"-n C-m": "ctrl+m",
		"-n C-i": "ctrl+i",
		"-n C-p": "ctrl+p",
		"-n C-'": "ctrl+'",
		"-n C-.": "ctrl+.",
	}
	for in, want := range tests {
		got, err := BindingKey(in)
		if err != nil || got != want {
			t.Errorf("BindingKey(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
}

func TestBindingKeyOtherShapes(t *testing.T) {
	tests := map[string]string{
		"-n M-x":      "alt+x",
		"-n C-M-x":    "ctrl+alt+x",
		"-n C-Y":      "ctrl+y",
		"-n M-A":      "alt+shift+a",
		"-n S-F5":     "shift+f5",
		"-n C-Left":   "ctrl+left",
		"-n F1":       "f1",
		"-n  C-y ":    "ctrl+y",
		"-n BTab":     "shift+tab",
		"-n C-\\":     "ctrl+\\",
		"-n C-]":      "ctrl+]",
		"-n M-Enter":  "alt+enter",
		"-n C-PageUp": "ctrl+pageup",
	}
	for in, want := range tests {
		got, err := BindingKey(in)
		if err != nil || got != want {
			t.Errorf("BindingKey(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
}

func TestBindingKeyKeepsCtrlMAndCtrlILiteral(t *testing.T) {
	// Send-keys turns tmux C-m into enter and C-i into tab, because that is
	// what tmux sends. A binding must not: Rex keeps ctrl+m apart from enter
	// (probe 1), and binding enter or tab would stop prompts being submitted.
	for in, want := range map[string]string{"-n C-m": "ctrl+m", "-n C-i": "ctrl+i", "-n C-M": "ctrl+m", "-n C-I": "ctrl+i"} {
		got, err := BindingKey(in)
		if err != nil || got != want {
			t.Errorf("BindingKey(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
}

func TestBindingKeyRejectsTableAndJunk(t *testing.T) {
	tests := map[string]string{
		"f":                 "table bindings are not installed under Rex",
		"-T agenc x":        "table bindings are not installed under Rex",
		"-n C-\"":           "Rex binding",
		"-n C-a; os.exit()": "-n KEY",
		"-n":                "-n KEY",
		"":                  "-n KEY",
		"-n Enter":          "Enter",
		"-n Tab":            "Tab",
		"-n C-m\n":          "",
		"-n KPEnter":        "Rex binding",
		"-n C-é":            "Rex binding",
		"-n F13":            "Rex binding",
		"-n C-":             "Rex binding",
		"-n C-style":        "Rex binding",
	}
	for in, wantMsg := range tests {
		got, err := BindingKey(in)
		if in == "-n C-m\n" {
			// strings.Fields drops the trailing newline; it is still one key.
			if err != nil || got != "ctrl+m" {
				t.Errorf("BindingKey(%q) = %q, %v", in, got, err)
			}
			continue
		}
		if err == nil {
			t.Errorf("BindingKey(%q) = %q, want an error", in, got)
			continue
		}
		if !strings.Contains(err.Error(), wantMsg) {
			t.Errorf("BindingKey(%q) error %q does not mention %q", in, err, wantMsg)
		}
	}
}

func TestValidRexKey(t *testing.T) {
	for _, k := range []string{"ctrl+y", "ctrl+'", "alt+shift+a", "f12", "enter", "ctrl+\\", "ctrl+`", "ctrl+-", "ctrl+="} {
		if !validRexKey(k) {
			t.Errorf("validRexKey(%q) = false", k)
		}
	}
	for _, k := range []string{"", "ctrl+", "ctrl+Y", "ctrl+\"", "f13", "cmd+y", "ctrl+y\n", "ctrl+yy", "[NumpadEnter]", "ctrl+y\") os.exit() --"} {
		if validRexKey(k) {
			t.Errorf("validRexKey(%q) = true", k)
		}
	}
}

// decodeLuaString decodes exactly the grammar luaString emits: a double-quoted
// string of printable ASCII other than `"` and `\`, `\"`, `\\` and `\ddd` with
// three decimal digits. Anything else is a failure. This is deliberately not
// a full Lua decoder: it proves the output stays inside the narrow grammar.
func decodeLuaString(t *testing.T, lit string) string {
	t.Helper()
	if len(lit) < 2 || lit[0] != '"' || lit[len(lit)-1] != '"' {
		t.Fatalf("not a double-quoted literal: %q", lit)
	}
	body := lit[1 : len(lit)-1]
	var out []byte
	for i := 0; i < len(body); i++ {
		c := body[i]
		switch {
		case c == '\\':
			if i+1 >= len(body) {
				t.Fatalf("dangling backslash in %q", lit)
			}
			n := body[i+1]
			switch {
			case n == '\\' || n == '"':
				out = append(out, n)
				i++
			case i+3 < len(body) && isDigit(n) && isDigit(body[i+2]) && isDigit(body[i+3]):
				v, _ := strconv.Atoi(body[i+1 : i+4])
				if v > 255 {
					t.Fatalf("escape out of range in %q", lit)
				}
				out = append(out, byte(v)) //nolint:gosec // G115: v is checked to be at most 255 above
				i += 3
			default:
				t.Fatalf("escape outside the grammar at %d in %q", i, lit)
			}
		case c == '"':
			t.Fatalf("unescaped quote in %q", lit)
		case c < 0x20 || c > 0x7e:
			t.Fatalf("non-printable byte 0x%02x in %q", c, lit)
		default:
			out = append(out, c)
		}
	}
	return string(out)
}

func isDigit(b byte) bool { return b >= '0' && b <= '9' }

var hostileCorpus = []string{
	``,
	`"`,
	`\`,
	"\n",
	"\r",
	"\x00",
	"]]",
	"[[",
	"[==[",
	`"); os.exit() --`,
	`/opt/x"); os.execute("x") --/agenc`,
	"🙂",
	"\xff",
	"\xc3\x28",
	"\"\x001",
	"\x7f",
	"\t\v\f\a\b",
	`\0`,
	"--[[",
	"a\x00b\nc",
	"/usr/bin:/opt/homebrew/bin:/Users/o'brien/bin",
}

func TestLuaStringHostileCorpus(t *testing.T) {
	for _, s := range hostileCorpus {
		lit := luaString(s)
		if got := decodeLuaString(t, lit); got != s {
			t.Errorf("luaString(%q) = %s, decodes to %q", s, lit, got)
		}
		if strings.Contains(lit[1:len(lit)-1], "]]") && !strings.Contains(s, "]]") {
			t.Errorf("luaString(%q) introduced ]]: %s", s, lit)
		}
	}

	// NUL followed by a digit must use the full three-digit form, or Lua
	// would read \01 as byte 1.
	if got, want := luaString("\"\x001"), `"\"\0001"`; got != want {
		t.Errorf("luaString(%q) = %s, want %s", "\"\x001", got, want)
	}
	if got, want := luaString("a\nb"), `"a\010b"`; got != want {
		t.Errorf("luaString newline = %s, want %s", got, want)
	}
}

func TestLuaStringHostilePathIsOneInertLiteral(t *testing.T) {
	hostile := `/opt/a"); os.execute("x") --/agenc`
	lua := GenerateAgencLua(LuaParams{AgencPath: hostile, PATH: "/usr/bin"})
	want := `local agenc = "/opt/a\"); os.execute(\"x\") --/agenc"` + "\n"
	if !strings.Contains(lua, want) {
		t.Fatalf("generated Lua lacks the single escaped literal %s\n%s", want, lua)
	}
	if strings.Contains(lua, `os.execute("x")`) {
		t.Errorf("hostile path escaped its literal:\n%s", lua)
	}
}

var luaLiteralShape = regexp.MustCompile(`^"([ !#-\[\]-~]|\\\\|\\"|\\[0-9]{3})*"$`)

func TestLuaStringIsPrintableASCII(t *testing.T) {
	check := func(b []byte) bool {
		lit := luaString(string(b))
		return luaLiteralShape.MatchString(lit) && decodeLuaString(t, lit) == string(b)
	}
	cfg := &quick.Config{MaxCount: 5000, Rand: rand.New(rand.NewSource(1))} //nolint:gosec // G404: a fixed seed keeps the test reproducible; not security randomness
	if err := quick.Check(check, cfg); err != nil {
		t.Error(err)
	}
	// Every single byte value.
	for i := 0; i < 256; i++ {
		if !check([]byte{byte(i), '7'}) {
			t.Errorf("byte 0x%02x fails", i)
		}
	}
	for _, s := range hostileCorpus {
		if !luaLiteralShape.MatchString(luaString(s)) {
			t.Errorf("luaString(%q) = %s does not match the literal shape", s, luaString(s))
		}
	}
}

func alwaysSupported(config.ResolvedPaletteCommand) bool { return true }

func todaysDefaultParams(t *testing.T) LuaParams {
	t.Helper()
	cfg := &config.AgencConfig{}
	bindings, skipped := BuildLuaBindings(cfg.GetPaletteTmuxKeybinding(), cfg.GetResolvedPaletteCommands(), alwaysSupported)
	if len(skipped) != 0 {
		t.Fatalf("today's defaults skipped %v", skipped)
	}
	if len(bindings) != 7 {
		t.Fatalf("today's defaults gave %d bindings, want 7: %v", len(bindings), bindings)
	}
	return LuaParams{
		AgencPath:      "/opt/homebrew/bin/agenc",
		PATH:           "/opt/homebrew/bin:/usr/bin:/bin:/usr/sbin:/sbin",
		Bindings:       bindings,
		CreateCommands: CreateCommandNames(cfg.GetResolvedPaletteCommands()),
	}
}

func TestGeneratedLuaGolden(t *testing.T) {
	got := GenerateAgencLua(todaysDefaultParams(t))
	goldenFilepath := filepath.Join("testdata", "agenc.lua.golden")
	if os.Getenv("UPDATE_GOLDEN") == "1" {
		if err := os.WriteFile(goldenFilepath, []byte(got), 0644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(goldenFilepath)
	if err != nil {
		t.Fatalf("read golden (run with UPDATE_GOLDEN=1 to create): %v", err)
	}
	if got != string(want) {
		t.Errorf("generated agenc.lua differs from %s; rerun with UPDATE_GOLDEN=1 if intended\n--- got ---\n%s", goldenFilepath, got)
	}
}

func TestGeneratedLuaIsDeterministic(t *testing.T) {
	p := todaysDefaultParams(t)
	p.AgencDirpath = "/tmp/agenc-test"
	first := GenerateAgencLua(p)
	for i := 0; i < 20; i++ {
		if GenerateAgencLua(p) != first {
			t.Fatal("GenerateAgencLua is not byte-identical across runs")
		}
	}
}

func TestGeneratedLuaEnvCarriesDirpathOnlyWhenSet(t *testing.T) {
	p := todaysDefaultParams(t)
	if strings.Contains(GenerateAgencLua(p), "AGENC_DIRPATH") {
		t.Error("AGENC_DIRPATH emitted when unset")
	}
	p.AgencDirpath = "/tmp/agenc\"x"
	if !strings.Contains(GenerateAgencLua(p), `local env = {PATH = "/opt/homebrew/bin:/usr/bin:/bin:/usr/sbin:/sbin", AGENC_DIRPATH = "/tmp/agenc\"x"}`) {
		t.Errorf("AGENC_DIRPATH not emitted as an escaped constant:\n%s", GenerateAgencLua(p))
	}
}

var rexBindCall = regexp.MustCompile(`(?m)^rex\.bind\(("(?:[^"\\]|\\.)*")`)

func TestGeneratedLuaNeverBindsEnterOrTab(t *testing.T) {
	cmds := []config.ResolvedPaletteCommand{
		{Name: "a", TmuxKeybinding: "-n Enter"},
		{Name: "b", TmuxKeybinding: "-n Tab"},
		{Name: "c", TmuxKeybinding: "-n C-m"},
		{Name: "d", TmuxKeybinding: "-n C-i"},
	}
	bindings, _ := BuildLuaBindings("-n C-y", cmds, alwaysSupported)
	// Even bindings handed straight to the generator are filtered.
	bindings = append(bindings, LuaBinding{RexKey: "enter", Command: "x"}, LuaBinding{RexKey: "tab"}, LuaBinding{RexKey: "bogus key", Command: "y"})
	lua := GenerateAgencLua(LuaParams{AgencPath: "agenc", PATH: "/bin", Bindings: bindings})
	var keys []string
	for _, m := range rexBindCall.FindAllStringSubmatch(lua, -1) {
		keys = append(keys, decodeLuaString(t, m[1]))
	}
	for _, k := range keys {
		if k == "enter" || k == "tab" || !validRexKey(k) {
			t.Errorf("generated Lua binds %q", k)
		}
	}
	if strings.Join(keys, ",") != "ctrl+y,ctrl+m,ctrl+i" {
		t.Errorf("bound keys = %v", keys)
	}
}

func TestGeneratedLuaHasNoRuntimeInterpolation(t *testing.T) {
	p := todaysDefaultParams(t)
	p.AgencDirpath = "/tmp/x"
	lua := GenerateAgencLua(p)

	code := stripLuaComments(lua)
	if strings.Contains(code, "..") {
		t.Error("generated Lua uses .. concatenation")
	}
	for _, banned := range []string{"os.execute", "os.exit", "os.getenv", "os.remove", "os.rename", "os.setlocale", "os.tmpname", "io.", "loadstring", "load(", "dofile", "require", "rex.set", "rex.unbind", "[[", "]]"} {
		if strings.Contains(code, banned) {
			t.Errorf("generated Lua contains %q", banned)
		}
	}

	// ctx. appears only inside the argv helper's caller table constructor,
	// in switch_to's nil test of ctx.client_id, in on_remote's read of
	// ctx.server (compared, never placed in an argument or in code), and as
	// the session_id table value run_remote hands to Rex's API.
	allowedCtxLines := map[string]bool{}
	allowedCtxLines[`local caller = {{"--block", ctx.block_id}, {"--session", ctx.session_id}}`] = true
	allowedCtxLines[`if ctx.client_id == nil then`] = true
	allowedCtxLines[`local server = ctx.server`] = true
	allowedCtxLines[`local b, err = rex.call("session.new_block", {session_id = ctx.session_id, flavor = "com.superlogical.terminal.shell", label = "agenc", options = {command = a, env = env, exit = {on_completion = false}}})`] = true
	allowedCtxLines[`local block = {session_id = ctx.session_id, block_id = b.block_id}`] = true
	ctxLines := 0
	for _, line := range strings.Split(code, "\n") {
		if !strings.Contains(line, "ctx.") {
			continue
		}
		ctxLines++
		if !allowedCtxLines[strings.TrimSpace(line)] {
			t.Errorf("ctx. used outside the argv table constructor and the client_id test: %q", line)
		}
	}
	if ctxLines != 5 {
		t.Errorf("found %d lines with ctx., want 5", ctxLines)
	}

	// Every top-level statement is a local, a function, rex.action or rex.bind.
	topLevel := regexp.MustCompile(`^(local |end|rex\.action\{|rex\.bind\(|\}|$)`)
	for _, line := range strings.Split(code, "\n") {
		if strings.HasPrefix(line, " ") {
			continue
		}
		if !topLevel.MatchString(line) {
			t.Errorf("unexpected top-level statement: %q", line)
		}
	}
}

// stripLuaComments removes `--` line comments that start a line, which is the
// only comment form the generator emits.
func stripLuaComments(lua string) string {
	var out []string
	for _, line := range strings.Split(lua, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "-- ") || strings.TrimSpace(line) == "--" {
			continue
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}

func TestBuildLuaBindingsSkipsTmuxOnlyAndTableKeys(t *testing.T) {
	cmds := []config.ResolvedPaletteCommand{
		{Name: "noKey"},
		{Name: "tableKey", TmuxKeybinding: "x"},
		{Name: "tableKey2", TmuxKeybinding: "-T agenc d"},
		{Name: "tmuxOnly", TmuxKeybinding: "-n C-e", Command: "tmux detach"},
		{Name: "good", TmuxKeybinding: "-n C-g", Command: "agenc star"},
		{Name: "dup", TmuxKeybinding: "-n C-g", Command: "agenc star"},
		{Name: "enterKey", TmuxKeybinding: "-n Enter", Command: "agenc star"},
	}
	supported := func(c config.ResolvedPaletteCommand) bool { return !strings.Contains(c.Command, "tmux") }
	bindings, skipped := BuildLuaBindings("-T agenc k", cmds, supported)

	if len(bindings) != 1 || bindings[0] != (LuaBinding{RexKey: "ctrl+g", Command: "good"}) {
		t.Errorf("bindings = %v", bindings)
	}
	wantSkips := []string{"palette", "tableKey", "tableKey2", "tmuxOnly", "dup", "enterKey"}
	if len(skipped) != len(wantSkips) {
		t.Fatalf("skipped = %q, want one per %v", skipped, wantSkips)
	}
	for i, name := range wantSkips {
		if !strings.HasPrefix(skipped[i], name+" ") {
			t.Errorf("skip %d = %q, want it to name %q", i, skipped[i], name)
		}
	}
	for _, s := range skipped {
		if !strings.Contains(s, ":") {
			t.Errorf("skip %q carries no reason", s)
		}
	}
	if !strings.Contains(skipped[0], "table bindings are not installed under Rex") ||
		!strings.Contains(skipped[3], "not supported under Rex") ||
		!strings.Contains(skipped[4], "already bound") {
		t.Errorf("skip reasons wrong: %q", skipped)
	}
}

func TestBuildLuaBindingsPaletteFirst(t *testing.T) {
	bindings, _ := BuildLuaBindings("-n C-y", []config.ResolvedPaletteCommand{{Name: "x", TmuxKeybinding: "-n C-x"}}, nil)
	if len(bindings) != 2 || bindings[0] != (LuaBinding{RexKey: "ctrl+y"}) || bindings[1] != (LuaBinding{RexKey: "ctrl+x", Command: "x"}) {
		t.Errorf("bindings = %v", bindings)
	}
}

func TestBindingKeyBareEnterAndTabGiveTheirOwnReasons(t *testing.T) {
	for in, want := range map[string]string{
		"-n Enter": "would stop prompts being submitted",
		"-n Tab":   "would swallow completion",
	} {
		_, err := BindingKey(in)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("BindingKey(%q) error = %v, want it to say %q", in, err, want)
		}
	}
	if _, err := BindingKey("-n Tab"); err != nil && strings.Contains(err.Error(), "prompts being submitted") {
		t.Errorf("tab's refusal borrows enter's reason: %v", err)
	}
}

// TestGeneratedLuaPaletteHandlesPickReasons pins how the palette action reads
// rex.ui.pick: it returns the chosen item's id (a string), or nil plus a
// reason (Rex docs, customize/custom-ui, "When There Is No Answer"). A cancel
// is silent; any other reason is raised so the person who pressed the key
// sees why nothing happened; only a string id reaches dispatch.
func TestGeneratedLuaPaletteHandlesPickReasons(t *testing.T) {
	code := stripLuaComments(GenerateAgencLua(todaysDefaultParams(t)))
	for _, want := range []string{
		`local choice, why, detail = rex.ui.pick{`,
		`if why == "cancelled" then`,
		`error(table.concat(msg), 0)`,
		`if type(choice) ~= "string" then`,
		`dispatch(ctx, choice)`,
	} {
		if !strings.Contains(code, want) {
			t.Errorf("generated palette action lacks %q", want)
		}
	}
	// attach_mission, defined above palette, rightly returns on a nil
	// answer that attach_pick has already handled; read palette's own body.
	paletteAt := strings.Index(code, "local function palette(ctx)")
	if paletteAt < 0 {
		t.Fatal("generated Lua has no palette function")
	}
	if strings.Contains(code[paletteAt:], "if choice == nil then\n    return\n  end") {
		t.Error("palette still returns silently on every nil pick, hiding busy/no_client/timeout")
	}
}

// TestGeneratedLuaPaletteFallsBackToLayer pins the fallback for apps that
// cannot show rex.ui.pick: "unsupported" and "no_client" run `agenc rex
// palette` (an fzf layer) after the silent cancel and before the raise.
func TestGeneratedLuaPaletteFallsBackToLayer(t *testing.T) {
	all := stripLuaComments(GenerateAgencLua(todaysDefaultParams(t)))
	// new_mission, defined above palette, has the same shape; read palette's
	// own body.
	start := strings.Index(all, "local function palette(ctx)")
	if start < 0 {
		t.Fatal("generated Lua has no palette function")
	}
	code := all[start:]
	cancelled := strings.Index(code, `if why == "cancelled" then`)
	fallback := strings.Index(code, `if why == "unsupported" or why == "no_client" then`)
	runPalette := strings.Index(code, `run(ctx, argv(ctx, "palette"), 10)`)
	raise := strings.Index(code, `error(table.concat(msg), 0)`)
	if cancelled < 0 || fallback < 0 || runPalette < 0 || raise < 0 {
		t.Fatalf("missing piece: cancelled=%d fallback=%d run=%d raise=%d", cancelled, fallback, runPalette, raise)
	}
	if !(cancelled < fallback && fallback < runPalette && runPalette < raise) {
		t.Errorf("order wrong: cancelled=%d fallback=%d run=%d raise=%d", cancelled, fallback, runPalette, raise)
	}
	cancelBlock := code[cancelled:fallback]
	if !strings.Contains(cancelBlock, "return") {
		t.Error("cancelled no longer returns before the fallback")
	}
	for _, reason := range []string{"timeout", "busy", "failed"} {
		if strings.Contains(code[fallback:runPalette], reason) {
			t.Errorf("fallback condition mentions %q", reason)
		}
	}
}

// TestGeneratedLuaEnvCarriesEditorOnlyWhenSet: the EDITOR captured at inject
// travels into the actions' environment as one escaped constant, and an unset
// EDITOR leaves the table as it was.
func TestGeneratedLuaEnvCarriesEditorOnlyWhenSet(t *testing.T) {
	p := todaysDefaultParams(t)
	if strings.Contains(GenerateAgencLua(p), "EDITOR") {
		t.Error("EDITOR emitted when unset")
	}
	p.Editor = `ed -s "x"`
	want := `local env = {PATH = "/opt/homebrew/bin:/usr/bin:/bin:/usr/sbin:/sbin", EDITOR = "ed -s \"x\""}`
	if !strings.Contains(GenerateAgencLua(p), want) {
		t.Errorf("EDITOR not emitted as an escaped constant:\n%s", GenerateAgencLua(p))
	}
}

// TestGeneratedLuaSwitchesToNewMissionTab pins the tab switch after a palette
// command creates a mission: the location JSON that dispatch and
// create-mission print is handed to switch_to, which queues session.select
// for the calling app inside a pcall, and only when Rex named a client.
// rex.client.queue is the call proven on a real device to switch the calling
// app's tab; rex.client.perform did not.
func TestGeneratedLuaSwitchesToNewMissionTab(t *testing.T) {
	code := stripLuaComments(GenerateAgencLua(todaysDefaultParams(t)))
	for _, want := range []string{
		`local function switch_to(ctx, stdout)`,
		`if ctx.client_id == nil then`,
		`pcall(rex.client.queue, "session.select", {session_id = data.session_id, window_id = data.window_id})`,
		`if on_remote(ctx) then
    if type(data.tab_index) == "number" and data.tab_index >= 1 then
      pcall(rex.client.queue, "client.tab.goto", {index = data.tab_index})
    end
    return
  end`,
		`local r = run(ctx, argv(ctx, "dispatch", {command}), create_timeout, creates_mission(command))`,
		`switch_to(ctx, r.stdout)`,
	} {
		if !strings.Contains(code, want) {
			t.Errorf("generated Lua lacks %q", want)
		}
	}
	if strings.Contains(code, "rex.client.perform") {
		t.Error("generated Lua uses rex.client.perform, which did not switch the tab")
	}
}

// TestGeneratedLuaNewMissionFlow pins the native New Mission flow: items from
// agenc rex new-mission-items, a rex.ui.pick, a rex.ui.input for a GitHub
// ref, then agenc rex create-mission; the floating layer stays the fallback
// when the items are not native or the app cannot show prompts.
func TestGeneratedLuaNewMissionFlow(t *testing.T) {
	code := stripLuaComments(GenerateAgencLua(todaysDefaultParams(t)))
	for _, want := range []string{
		`local function new_mission(ctx)`,
		`run(ctx, argv(ctx, "new-mission-items"), 10)`,
		`if data.native ~= true then`,
		`dispatch(ctx, "newMission")`,
		`placeholder = "Search repos"`,
		`"New Mission got no answer: "`,
		`error("New Mission returned an unexpected answer", 0)`,
		`if choice == "github" then`,
		`rex.ui.input{title = "Github Repo", placeholder = "owner/repo, or a GitHub URL"}`,
		`table.concat({"github:", ref})`,
		`local r = run(ctx, argv(ctx, "create-mission", {choice}), create_timeout, true)`,
		`if type(data) ~= "table" then`,
		`"AgenC returned an unreadable New Mission list"`,
		`if trimmed(ref) == "" then`,
	} {
		if !strings.Contains(code, want) {
			t.Errorf("generated Lua lacks %q", want)
		}
	}
	// The fallback must come after the silent cancel, and mention only the
	// two reasons that mean the app cannot show a prompt.
	fn := code[strings.Index(code, `local function new_mission(ctx)`):]
	cancelled := strings.Index(fn, `if why == "cancelled" then`)
	fallback := strings.Index(fn, `if why == "unsupported" or why == "no_client" then`)
	if cancelled < 0 || fallback < 0 || cancelled > fallback {
		t.Errorf("new_mission: cancelled=%d fallback=%d, want cancel first", cancelled, fallback)
	}
}

// TestGeneratedLuaRoutesNewMissionNatively: both entry points, the palette's
// pick and a key bound to newMission, go through new_mission.
func TestGeneratedLuaRoutesNewMissionNatively(t *testing.T) {
	code := stripLuaComments(GenerateAgencLua(todaysDefaultParams(t)))
	for _, want := range []string{
		"if choice == \"newMission\" then\n    new_mission(ctx)",
		"if command == \"newMission\" then\n      new_mission(ctx)",
	} {
		if !strings.Contains(code, want) {
			t.Errorf("generated Lua lacks %q", want)
		}
	}
}

// TestGeneratedLuaTimeoutSaysMissionIsStarting: a create that rex.exec
// reports as timed out (its result carries timed_out = true, probed with
// rex do on 2026-12-17) raises the message that tells the person where the
// mission will appear. Any other command that times out raises a generic
// message, because no mission is starting. dispatch asks creates_mission;
// create-mission always creates.
func TestGeneratedLuaTimeoutSaysMissionIsStarting(t *testing.T) {
	code := stripLuaComments(GenerateAgencLua(todaysDefaultParams(t)))
	for _, want := range []string{
		`local function run(ctx, a, timeout, creates)`,
		"if r.timed_out then\n    if type(creates) == \"string\" then\n      error(creates, 0)\n    end\n    if creates then\n      error(\"The mission is still starting; it will appear in the pool. Switch to it with Attach Mission.\", 0)\n    end\n    error(\"AgenC took too long to answer.\", 0)\n  end",
		`local r = run(ctx, argv(ctx, "dispatch", {command}), create_timeout, creates_mission(command))`,
		`local r = run(ctx, argv(ctx, "create-mission", {choice}), create_timeout, true)`,
	} {
		if !strings.Contains(code, want) {
			t.Errorf("generated Lua lacks %q", want)
		}
	}
	if strings.Contains(code, "timeout == create_timeout") {
		t.Error("the starting message is still keyed on the timeout value, which non-create dispatches share")
	}
}

// TestGeneratedLuaListsCreateCommands: the commands that create a mission are
// written as one constant table, every name through luaString, and Open <repo>
// entries are recognised by their fixed name prefix.
func TestGeneratedLuaListsCreateCommands(t *testing.T) {
	p := todaysDefaultParams(t)
	p.CreateCommands = []string{"talkToAgenc", "quickClaude", "we\"ird"}
	code := stripLuaComments(GenerateAgencLua(p))
	for _, want := range []string{
		`local create_commands = {["quickClaude"] = true, ["talkToAgenc"] = true, ["we\"ird"] = true}`,
		`local open_repo_prefix = "open-repo-"`,
		`local function creates_mission(command)`,
		`if create_commands[command] == true then`,
		`return string.sub(command, 1, #open_repo_prefix) == open_repo_prefix`,
	} {
		if !strings.Contains(code, want) {
			t.Errorf("generated Lua lacks %q", want)
		}
	}
	p.CreateCommands = nil
	if !strings.Contains(GenerateAgencLua(p), "local create_commands = {}\n") {
		t.Error("no create commands should give an empty table")
	}
}

// TestGeneratedLuaCreateTimeoutIsOneNamedValue: the create timeout is written
// once; no call or check carries the bare number.
func TestGeneratedLuaCreateTimeoutIsOneNamedValue(t *testing.T) {
	code := stripLuaComments(GenerateAgencLua(todaysDefaultParams(t)))
	if n := strings.Count(code, "local create_timeout = 25"); n != 1 {
		t.Errorf("create_timeout defined %d times, want 1", n)
	}
	if n := strings.Count(code, "25"); n != 1 {
		t.Errorf("the literal 25 appears %d times in the generated Lua, want 1 (the definition)", n)
	}
}

// TestGeneratedLuaAttachMissionFlow pins the native Attach Mission flow
// (#92): items from agenc rex attach-mission-items, a rex.ui.pick that takes
// typed text, a full-text search for that text through --query and a second
// pick of its results, then agenc rex attach-mission with the create timeout
// (a resume can be slow) and the tab switch. The fzf layer stays the
// fallback when the items are not native or no app can show the picker.
func TestGeneratedLuaAttachMissionFlow(t *testing.T) {
	code := stripLuaComments(GenerateAgencLua(todaysDefaultParams(t)))
	for _, want := range []string{
		`local function attach_mission(ctx)`,
		`run(ctx, argv(ctx, "attach-mission-items", nil, flags), 10)`,
		`"AgenC returned an unreadable Attach Mission list"`,
		`if data.native ~= true then`,
		`dispatch(ctx, "switchMission")`,
		`title = "Attach Mission", placeholder = "Filter missions", items = data.items or {}, allow_other = true`,
		`if type(choice) == "table" and type(choice.text) == "string" then`,
		`local query = trimmed(choice.text)`,
		`attach_items(ctx, {table.concat({"--query=", query})})`,
		`error(table.concat({"No missions match ", query, "."}), 0)`,
		`title = "Search results", placeholder = "Filter missions", items = items}`,
		`"Attach Mission got no answer: "`,
		`error("Attach Mission returned an unexpected answer", 0)`,
		`local resume_timeout_message = "The mission is still resuming; its tab will open in this session. Run Attach Mission again to switch to it."`,
		`local r = run(ctx, argv(ctx, "attach-mission", {choice}), create_timeout, resume_timeout_message)`,
	} {
		if !strings.Contains(code, want) {
			t.Errorf("generated Lua lacks %q", want)
		}
	}
	pickAt := strings.Index(code, `local function attach_pick(ctx, spec)`)
	argvAt := strings.Index(code, `local function argv(ctx, sub, args, flags)`)
	if pickAt < 0 || argvAt < 0 {
		t.Fatalf("generated Lua lacks attach_pick (%d) or argv with flags (%d)", pickAt, argvAt)
	}
	fn := code[pickAt:]
	quiet := strings.Index(fn, `if why == "cancelled" or why == "timeout" then`)
	fallback := strings.Index(fn, `if why == "unsupported" or why == "no_client" or why == "busy" then`)
	raise := strings.Index(fn, `error(table.concat(msg), 0)`)
	if quiet < 0 || fallback < 0 || raise < 0 || !(quiet < fallback && fallback < raise) {
		t.Errorf("attach_pick: quiet=%d fallback=%d raise=%d, want quiet, then fallback, then raise", quiet, fallback, raise)
	}
	// Only the first pick takes typed text; the search results are a plain
	// choice.
	if n := strings.Count(code, "allow_other"); n != 1 {
		t.Errorf("allow_other appears %d times, want 1 (the first pick)", n)
	}
	// The flags reach agenc before "--", or cobra would read them as
	// arguments.
	argvFn := code[argvAt:]
	if f, dd := strings.Index(argvFn, `for _, v in ipairs(flags or {}) do`), strings.Index(argvFn, `a[#a + 1] = "--"`); f < 0 || dd < 0 || f > dd {
		t.Errorf("argv: flags at %d, -- at %d, want flags first", f, dd)
	}
}

// TestGeneratedLuaRoutesAttachMissionNatively: both entry points, the
// palette's pick and a key bound to switchMission, go through attach_mission.
func TestGeneratedLuaRoutesAttachMissionNatively(t *testing.T) {
	code := stripLuaComments(GenerateAgencLua(todaysDefaultParams(t)))
	for _, want := range []string{
		"if choice == \"switchMission\" then\n    attach_mission(ctx)",
		"if command == \"switchMission\" then\n      attach_mission(ctx)",
	} {
		if !strings.Contains(code, want) {
			t.Errorf("generated Lua lacks %q", want)
		}
	}
}

// TestGeneratedLuaRunsRemoteSessionsOnTheirHost: Rex for Mac runs every action
// from its own server's configuration, even for a session on a remote host, so
// rex.exec would start agenc on the wrong machine. The choice of host is made
// once, in run, so a remote session takes the same pickers, create and tab
// switch as a local one (#141).
func TestGeneratedLuaRunsRemoteSessionsOnTheirHost(t *testing.T) {
	code := stripLuaComments(GenerateAgencLua(todaysDefaultParams(t)))
	for _, piece := range []string{
		"local function on_remote(ctx)",
		"for _, label in ipairs(rex.servers()) do",
		"local function run_remote(ctx, a, timeout)",
		"if on_remote(ctx) then\n    r, err = run_remote(ctx, a, timeout)\n  else\n    r, err = rex.exec(a, {env = env, timeout = timeout})\n  end",
	} {
		if !strings.Contains(code, piece) {
			t.Errorf("generated Lua lacks %q", piece)
		}
	}
	if n := strings.Count(code, "on_remote(ctx)"); n != 3 {
		t.Errorf("on_remote(ctx) appears %d times, want 3 (its definition, run and switch_to): another branch would skip the pickers or the tab switch", n)
	}
}

// TestGeneratedLuaRemoteRunReadsTheResult: a remote command's exit status and
// output come back, and its hidden block, which Rex keeps after the command
// exits, is closed on every path once it exists.
func TestGeneratedLuaRemoteRunReadsTheResult(t *testing.T) {
	code := stripLuaComments(GenerateAgencLua(todaysDefaultParams(t)))
	start := strings.Index(code, "local function run_remote(ctx, a, timeout)")
	if start < 0 {
		t.Fatal("generated Lua has no run_remote with a timeout")
	}
	fn := code[start:]
	fn = fn[:strings.Index(fn, "\nend")]
	for _, want := range []string{
		"exit = {on_completion = false}",
		`block_method(block, "process")`,
		`block_method(block, "format", {unwrap = true})`,
		"timed_out = true",
		"last_exit.exit_code == 0",
	} {
		if !strings.Contains(fn, want) {
			t.Errorf("run_remote lacks %q", want)
		}
	}
	closeAt := strings.Index(fn, `rex.call("block.close", block)`)
	created := strings.Index(fn, "local block = {")
	if created < 0 || closeAt < created {
		t.Fatalf("run_remote: block at %d, close at %d, want the block closed", created, closeAt)
	}
	if strings.Contains(fn[created:closeAt], "return") || strings.Contains(fn[created:closeAt], "error(") {
		t.Error("run_remote can leave before it closes the block")
	}
}
