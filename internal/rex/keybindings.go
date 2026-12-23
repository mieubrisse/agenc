package rex

import (
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/odyssey/agenc/internal/config"
)

// validRexKeyPattern is the whole set of binding keys AgenC will write into
// agenc.lua. It is deliberately narrow: lowercase, modifiers spelled out, and
// only punctuation Rex was seen to accept. It is the second gate after
// luaString, so a key that somehow escaped translation still cannot carry
// Lua syntax.
var validRexKeyPattern = regexp.MustCompile(`^((ctrl|alt|shift)\+)*([a-z0-9]|f([1-9]|1[0-2])|enter|escape|tab|space|backspace|delete|insert|home|end|pageup|pagedown|up|down|left|right|['.,;/\\\[\]=` + "`" + `-])$`)

func validRexKey(k string) bool {
	return validRexKeyPattern.MatchString(k)
}

// bareKeyRefusals names why bare enter and tab are never bound. They are
// special because tmux's C-m and C-i are the same keys as Enter and Tab: a
// tmux binding written as either reaches Rex looking like an ordinary key, and
// binding it would take Enter from every prompt or Tab from every shell's
// completion. BindingKey keeps C-m and C-i literal (ctrl+m, ctrl+i), which Rex
// holds apart from enter and tab, so only a binding that names the bare key
// is refused.
var bareKeyRefusals = map[string]string{
	"enter": "would stop prompts being submitted",
	"tab":   "would swallow completion",
}

// bindableRexKey is validRexKey minus bare enter and tab; see bareKeyRefusals.
func bindableRexKey(k string) bool {
	_, refused := bareKeyRefusals[k]
	return validRexKey(k) && !refused
}

const tableBindingsUnsupported = "table bindings are not installed under Rex"

// BindingKey translates a tmux bind-key argument string to a Rex binding key.
// Only root-table bindings ("-n KEY") are accepted. Unlike translateSendKey,
// the translation is literal: C-m stays ctrl+m, because Rex keeps ctrl+m and
// enter apart and binding enter would swallow every submitted prompt.
func BindingKey(tmuxBindArgs string) (string, error) {
	fields := strings.Fields(tmuxBindArgs)
	if len(fields) > 0 && (fields[0] == "-T" || !strings.HasPrefix(fields[0], "-")) {
		return "", fmt.Errorf("%q: %s; only -n KEY bindings are", tmuxBindArgs, tableBindingsUnsupported)
	}
	if len(fields) != 2 || fields[0] != "-n" {
		return "", fmt.Errorf("%q: expected -n KEY", tmuxBindArgs)
	}
	tmuxKey := fields[1]

	key, ok := literalRexKey(tmuxKey)
	if !ok || !validRexKey(key) {
		return "", fmt.Errorf("tmux key %q has no Rex binding equivalent", tmuxKey)
	}
	if reason, refused := bareKeyRefusals[key]; refused {
		return "", fmt.Errorf("tmux key %q binds bare %s, which %s; choose a key with a modifier", tmuxKey, key, reason)
	}
	return key, nil
}

// literalRexKey maps tmux modifiers literally (C- ctrl, M- alt, S- shift),
// named keys through namedKeys, and a single character as itself, lowercased.
// An uppercase letter without ctrl gains shift, because tmux M-A means
// Meta+Shift+a; under ctrl tmux treats the case as the same key.
func literalRexKey(tmuxKey string) (string, bool) {
	ctrl, alt, shift, rest := splitModifiers(tmuxKey)

	var base string
	if k, ok := namedKeys[strings.ToLower(rest)]; ok {
		base = k
	} else if utf8.RuneCountInString(rest) == 1 {
		base = rest
		if rest >= "A" && rest <= "Z" {
			base = strings.ToLower(rest)
			if !ctrl {
				shift = true
			}
		}
	} else {
		return "", false
	}

	var parts []string
	if ctrl {
		parts = append(parts, "ctrl")
	}
	if alt {
		parts = append(parts, "alt")
	}
	if shift && !strings.HasPrefix(base, "shift+") {
		parts = append(parts, "shift")
	}
	return strings.Join(append(parts, base), "+"), true
}

// luaString returns s as a double-quoted Lua string literal made only of
// printable ASCII. Printable bytes other than `"` and `\` are copied; those two
// are backslash-escaped; every other byte (controls, NUL, DEL, and each byte
// of UTF-8 or invalid UTF-8) becomes \ddd with exactly three digits, so a
// following digit can never extend the escape. No long brackets are ever
// emitted, so "]]" in the input is inert. This is the only way any value
// reaches agenc.lua.
func luaString(s string) string {
	var sb strings.Builder
	sb.Grow(len(s) + 2)
	sb.WriteByte('"')
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '"' || c == '\\':
			sb.WriteByte('\\')
			sb.WriteByte(c)
		case c >= 0x20 && c <= 0x7e:
			sb.WriteByte(c)
		default:
			fmt.Fprintf(&sb, "\\%03d", c)
		}
	}
	sb.WriteByte('"')
	return sb.String()
}

// LuaBinding is one key in agenc.lua. An empty Command binds the palette.
type LuaBinding struct {
	RexKey  string
	Command string
}

// LuaParams are the constants written into agenc.lua.
type LuaParams struct {
	AgencPath    string
	PATH         string
	AgencDirpath string
	// TestEnv carries AGENC_TEST_ENV into the actions' environment, so a
	// command dispatched from Rex in the test environment runs with the
	// test-env guard.
	TestEnv bool
	// Editor is the EDITOR of the shell that ran agenc rex inject, empty when
	// it had none. Side Draft opens it under Rex, whose splits do not carry
	// the user's EDITOR.
	Editor   string
	Bindings []LuaBinding
	// CreateCommands names the palette commands whose Rex plan creates a
	// mission (see CreateCommandNames). Only a timeout of one of these, or of
	// create-mission, tells the person the mission is still starting.
	CreateCommands []string
}

// CreateCommandNames returns, sorted, the names of the resolved palette
// commands whose Rex plan creates a mission. "Open <repo>" entries come from
// the repo library rather than the config, so agenc.lua recognises them by
// their name prefix instead.
func CreateCommandNames(resolved []config.ResolvedPaletteCommand) []string {
	var names []string
	for _, cmd := range resolved {
		if PlanFor(cmd).Kind == PlanCreateMission {
			names = append(names, cmd.Name)
		}
	}
	sort.Strings(names)
	return names
}

// agencLuaPrelude is the fixed body of agenc.lua after the constants. It holds
// no generated text. Every value known only at run time (block, session, the
// chosen command) travels as an argv element of rex.exec, or as a table value
// of a Rex API call; the source never concatenates strings.
const agencLuaPrelude = `
-- argv builds a fixed argument vector: agenc rex SUB, the caller's block and
-- session when Rex supplies them, the entries of flags, then -- and the
-- entries of args. Flags must come before --, or agenc reads them as
-- arguments.
local function argv(ctx, sub, args, flags)
  local a = {agenc, "rex", sub}
  local caller = {{"--block", ctx.block_id}, {"--session", ctx.session_id}}
  for _, flag in ipairs(caller) do
    if flag[2] ~= nil and flag[2] ~= "" then
      a[#a + 1] = flag[1]
      a[#a + 1] = flag[2]
    end
  end
  for _, v in ipairs(flags or {}) do
    a[#a + 1] = v
  end
  a[#a + 1] = "--"
  for _, v in ipairs(args or {}) do
    a[#a + 1] = v
  end
  return a
end

local function trimmed(s)
  return (string.gsub(tostring(s or ""), "^%s*(.-)%s*$", "%1"))
end

-- create_timeout is how long dispatch and create-mission may run, in seconds.
-- A palette command may create a mission, so dispatch gets as long as a create;
-- both use this one value, so they cannot drift.
local create_timeout = 25

-- resume_timeout_message is what an Attach Mission that outlasts
-- create_timeout says. The server still finishes the attach and links the
-- mission's tab into the caller's session, so the tab opens here, not in the
-- pool.
local resume_timeout_message = "The mission is still resuming; its tab will open in this session. Run Attach Mission again to switch to it."

-- creates_mission reports whether the palette command named command creates a
-- mission: one inject listed in create_commands, or an Open <repo> entry.
local function creates_mission(command)
  if create_commands[command] == true then
    return true
  end
  return string.sub(command, 1, #open_repo_prefix) == open_repo_prefix
end

-- on_remote reports whether the action's session lives on another Rex server.
-- Rex for Mac runs every action from its own server's configuration, even for
-- a session on a remote host, so rex.exec there would start agenc on this
-- machine, which does not hold that session's missions. ctx.server names the
-- session's server, and rex.servers lists the other servers this one connects
-- to; the value is only compared, never placed in an argument.
local function on_remote(ctx)
  local server = ctx.server
  if server == nil then
    return false
  end
  for _, label in ipairs(rex.servers()) do
    if label == server then
      return true
    end
  end
  return false
end

-- block_method calls one of a terminal block's own methods.
local function block_method(block, method, args)
  return rex.call("block.method", {session_id = block.session_id, block_id = block.block_id, method = method, args = args})
end

-- run_remote is rex.exec for the session's own host: it runs argv there,
-- waits up to timeout seconds and returns the same kind of result. API calls
-- from an action go to the server that owns its session, so the command runs
-- in a terminal block on that server, which no window ever shows. Rex's docs
-- describe rex.exec.session for this, but Rex 1.0.1 does not have it, and an
-- action has no rex.wait, so this asks for the exit status until there is one.
-- The block outlives its command so that its output can be read, which is why
-- every path below reaches block.close. A terminal mixes stdout, stderr and
-- anything the login shell prints, so stdout is the last line that looks like
-- the JSON AgenC prints. It assumes agenc and PATH sit at the same places on
-- both hosts.
local function run_remote(ctx, a, timeout)
  local b, err = rex.call("session.new_block", {session_id = ctx.session_id, flavor = "com.superlogical.terminal.shell", label = "agenc", options = {command = a, env = env, exit = {on_completion = false}}})
  if b == nil then
    return nil, err
  end
  local block = {session_id = ctx.session_id, block_id = b.block_id}
  local deadline = os.time() + timeout
  local result = {ok = false, timed_out = true}
  while os.time() < deadline do
    local p, perr = block_method(block, "process")
    if p == nil then
      result, err = nil, perr
      break
    end
    if p.last_exit ~= nil then
      local f, ferr = block_method(block, "format", {unwrap = true})
      if f == nil then
        result, err = nil, ferr
        break
      end
      result = {ok = p.last_exit.exit_code == 0, stdout = "", stderr = f.content}
      for line in string.gmatch(tostring(f.content), "[^\r\n]+") do
        if string.sub(line, 1, 1) == "{" then
          result.stdout = line
        end
      end
      break
    end
    rex.exec({"/bin/sleep", "0.1"})
  end
  rex.call("block.close", block)
  return result, err
end

-- run executes argv on the host that owns the action's session and raises its
-- trimmed stderr when it fails, so Rex shows the reason to whoever pressed the
-- key.
local function run(ctx, a, timeout, creates)
  local r, err
  if on_remote(ctx) then
    r, err = run_remote(ctx, a, timeout)
  else
    r, err = rex.exec(a, {env = env, timeout = timeout})
  end
  if r == nil then
    error(trimmed(err), 0)
  end
  -- When Rex stops a command at its limit, its result says timed_out. If the
  -- command creates a mission (creates is true), the server is still starting
  -- it, so say where it will appear rather than "failed". A caller whose
  -- mission lands somewhere else passes its own message as creates instead.
  -- Any other command started no mission, so say only that AgenC was too slow.
  if r.timed_out then
    if type(creates) == "string" then
      error(creates, 0)
    end
    if creates then
      error("The mission is still starting; it will appear in the pool. Switch to it with Attach Mission.", 0)
    end
    error("AgenC took too long to answer.", 0)
  end
  if not r.ok then
    local msg = trimmed(r.stderr)
    if msg == "" then
      msg = "agenc failed"
    end
    error(msg, 0)
  end
  return r
end

-- switch_to moves the app that ran the action to the window a create just
-- reported, from one line of JSON {"session_id": ..., "window_id": ...,
-- "tab_index": ...}. session.select looks for the session on the app's own
-- server only, so for a session on another server the app goes to the tab by
-- its place in the session it is showing, which is the one the tab opened in.
-- Anything else (no output, bad JSON, an empty id, no calling app) leaves
-- the app where it is. The ids travel only as table values. rex.client.queue
-- runs after this action returns, and raises when no app can be asked, so it
-- sits in a pcall: the mission exists either way.
local function switch_to(ctx, stdout)
  if trimmed(stdout) == "" then
    return
  end
  local data = rex.json.decode(stdout)
  if type(data) ~= "table" then
    return
  end
  if type(data.session_id) ~= "string" or data.session_id == "" then
    return
  end
  if type(data.window_id) ~= "string" or data.window_id == "" then
    return
  end
  if ctx.client_id == nil then
    return
  end
  if on_remote(ctx) then
    if type(data.tab_index) == "number" and data.tab_index >= 1 then
      pcall(rex.client.queue, "client.tab.goto", {index = data.tab_index})
    end
    return
  end
  pcall(rex.client.queue, "session.select", {session_id = data.session_id, window_id = data.window_id})
end

local function dispatch(ctx, command)
  local r = run(ctx, argv(ctx, "dispatch", {command}), create_timeout, creates_mission(command))
  switch_to(ctx, r.stdout)
end

-- new_mission shows New Mission as a native picker when agenc says the
-- caller can have one, then creates the chosen mission and switches to it.
-- When the items are not native, or the app cannot show prompts, it opens
-- the fzf New Mission layer instead. A cancel at either prompt is silent.
local function new_mission(ctx)
  local items = run(ctx, argv(ctx, "new-mission-items"), 10)
  local data, err = rex.json.decode(items.stdout)
  if data == nil then
    error(trimmed(err), 0)
  end
  if type(data) ~= "table" then
    error("AgenC returned an unreadable New Mission list", 0)
  end
  if data.native ~= true then
    dispatch(ctx, "newMission")
    return
  end
  local choice, why, detail = rex.ui.pick{title = data.title or "New Mission", placeholder = "Search repos", items = data.items or {}}
  if choice == nil then
    if why == "cancelled" then
      return
    end
    if why == "unsupported" or why == "no_client" then
      dispatch(ctx, "newMission")
      return
    end
    local msg = {"New Mission got no answer: ", tostring(why)}
    if detail ~= nil then
      msg[#msg + 1] = ": "
      msg[#msg + 1] = tostring(detail)
    end
    error(table.concat(msg), 0)
  end
  if type(choice) ~= "string" then
    error("New Mission returned an unexpected answer", 0)
  end
  if choice == "github" then
    local ref, why, detail = rex.ui.input{title = "Github Repo", placeholder = "owner/repo, or a GitHub URL"}
    if ref == nil then
      if why == "cancelled" then
        return
      end
      local msg = {"New Mission got no answer: ", tostring(why)}
      if detail ~= nil then
        msg[#msg + 1] = ": "
        msg[#msg + 1] = tostring(detail)
      end
      error(table.concat(msg), 0)
    end
    if trimmed(ref) == "" then
      return
    end
    choice = table.concat({"github:", ref})
  end
  local r = run(ctx, argv(ctx, "create-mission", {choice}), create_timeout, true)
  switch_to(ctx, r.stdout)
end

-- attach_items runs agenc rex attach-mission-items with flags and returns
-- its decoded answer: {native = ..., items = {...}}.
local function attach_items(ctx, flags)
  local r = run(ctx, argv(ctx, "attach-mission-items", nil, flags), 10)
  local data, err = rex.json.decode(r.stdout)
  if data == nil then
    error(trimmed(err), 0)
  end
  if type(data) ~= "table" then
    error("AgenC returned an unreadable Attach Mission list", 0)
  end
  return data
end

-- attach_pick shows one Attach Mission picker and returns the answer, or nil
-- when there is nothing more to do: the person cancelled or let it time out
-- (silent), or no app can show the picker and the fzf layer opened instead.
-- Any other reason is raised. It must not run inside a pcall, where
-- rex.ui.pick does not work.
local function attach_pick(ctx, spec)
  local choice, why, detail = rex.ui.pick(spec)
  if choice ~= nil then
    return choice
  end
  if why == "cancelled" or why == "timeout" then
    return nil
  end
  if why == "unsupported" or why == "no_client" or why == "busy" then
    dispatch(ctx, "switchMission")
    return nil
  end
  local msg = {"Attach Mission got no answer: ", tostring(why)}
  if detail ~= nil then
    msg[#msg + 1] = ": "
    msg[#msg + 1] = tostring(detail)
  end
  error(table.concat(msg), 0)
end

-- attach_mission shows Attach Mission as a native picker of the person's
-- missions. Text typed and submitted instead of a choice runs AgenC's
-- full-text search, whose results are a second picker. The chosen mission is
-- attached into the caller's session, resuming it if needed, and the app
-- switches to its tab. When the items are not native (switchMission was
-- overridden) or no app can show the picker, the fzf layer opens instead.
local function attach_mission(ctx)
  local data = attach_items(ctx)
  if data.native ~= true then
    dispatch(ctx, "switchMission")
    return
  end
  local choice = attach_pick(ctx, {title = "Attach Mission", placeholder = "Filter missions", items = data.items or {}, allow_other = true})
  if choice == nil then
    return
  end
  if type(choice) == "table" and type(choice.text) == "string" then
    local query = trimmed(choice.text)
    if query == "" then
      return
    end
    local found = attach_items(ctx, {table.concat({"--query=", query})})
    local items = found.items or {}
    if #items == 0 then
      error(table.concat({"No missions match ", query, "."}), 0)
    end
    choice = attach_pick(ctx, {title = "Search results", placeholder = "Filter missions", items = items})
    if choice == nil then
      return
    end
  end
  if type(choice) ~= "string" then
    error("Attach Mission returned an unexpected answer", 0)
  end
  -- Attaching a stopped or archived mission resumes it, which can take as
  -- long as a create, so it gets the create limit and, on a timeout, the
  -- still-resuming message. Rex gives the whole action 30 seconds, not
  -- counting time spent in a picker: the items call, an optional search and
  -- this attach share that budget. The first two are normally fast, so the
  -- attach gets almost all of it.
  local r = run(ctx, argv(ctx, "attach-mission", {choice}), create_timeout, resume_timeout_message)
  switch_to(ctx, r.stdout)
end

local function palette(ctx)
  local r = run(ctx, argv(ctx, "palette-items"), 10)
  local data, err = rex.json.decode(r.stdout)
  if data == nil then
    error(trimmed(err), 0)
  end
  -- rex.ui.pick returns the chosen item's id, or nil, a reason and, for
  -- "failed" only, a detail. A cancel is the person's own choice and stays
  -- silent; unsupported and no_client fall back to an fzf layer; any other
  -- reason (timeout, busy, failed) is raised so whoever pressed the key sees
  -- why nothing happened.
  local choice, why, detail = rex.ui.pick{title = data.title or "AgenC", placeholder = "Search AgenC commands", items = data.items or {}}
  if choice == nil then
    if why == "cancelled" then
      return
    end
    -- The client that ran the action cannot show prompts ("rex do" from the
    -- CLI is one). Open an fzf picker in a floating layer instead; every
    -- other reason is still raised below.
    if why == "unsupported" or why == "no_client" then
      run(ctx, argv(ctx, "palette"), 10)
      return
    end
    local msg = {"AgenC palette got no answer: ", tostring(why)}
    if detail ~= nil then
      msg[#msg + 1] = ": "
      msg[#msg + 1] = tostring(detail)
    end
    error(table.concat(msg), 0)
  end
  -- Items are single-choice with no allow_other, so the answer is an id
  -- string; anything else must not reach dispatch as a command name.
  if type(choice) ~= "string" then
    error("AgenC palette returned an unexpected answer", 0)
  end
  if choice == "newMission" then
    new_mission(ctx)
    return
  end
  if choice == "switchMission" then
    attach_mission(ctx)
    return
  end
  dispatch(ctx, choice)
end

rex.action{
  name = "agenc_palette",
  title = "AgenC: Command Palette",
  run = function(ctx, args)
    palette(ctx)
  end,
}

rex.action{
  name = "agenc_run",
  title = "AgenC: Run Command",
  args = {command = "string?"},
  run = function(ctx, args)
    local command = args and args.command
    if command == nil or command == "" then
      palette(ctx)
      return
    end
    if command == "newMission" then
      new_mission(ctx)
      return
    end
    if command == "switchMission" then
      attach_mission(ctx)
      return
    end
    dispatch(ctx, command)
  end,
}
`

// GenerateAgencLua returns the content of agenc.lua. The output depends only
// on p, so the same input gives byte-identical output. Every constant goes
// through luaString; a binding whose key is not bindable is dropped.
func GenerateAgencLua(p LuaParams) string {
	var sb strings.Builder
	sb.WriteString("-- AgenC keybindings for Rex\n")
	sb.WriteString("-- Generated by: agenc rex inject. Do not edit; re-run agenc rex inject after upgrading AgenC.\n")
	sb.WriteString("\n")
	fmt.Fprintf(&sb, "local agenc = %s\n", luaString(p.AgencPath))
	fmt.Fprintf(&sb, "local env = {PATH = %s", luaString(p.PATH))
	if p.AgencDirpath != "" {
		fmt.Fprintf(&sb, ", AGENC_DIRPATH = %s", luaString(p.AgencDirpath))
	}
	if p.TestEnv {
		fmt.Fprintf(&sb, ", %s = %s", config.TestEnvVar, luaString("1"))
	}
	if p.Editor != "" {
		fmt.Fprintf(&sb, ", EDITOR = %s", luaString(p.Editor))
	}
	sb.WriteString("}\n")
	names := slices.Clone(p.CreateCommands)
	sort.Strings(names)
	sb.WriteString("local create_commands = {")
	for i, name := range names {
		if i > 0 {
			sb.WriteString(", ")
		}
		fmt.Fprintf(&sb, "[%s] = true", luaString(name))
	}
	sb.WriteString("}\n")
	fmt.Fprintf(&sb, "local open_repo_prefix = %s\n", luaString(openRepoPrefix))
	sb.WriteString(agencLuaPrelude)
	sb.WriteString("\n")
	for _, b := range p.Bindings {
		// Second gate: BuildLuaBindings already refuses these keys with a
		// reason the user sees. This silent drop exists for bindings that
		// reach the generator any other way, so no key outside the
		// validRexKey grammar (or a bare enter or tab) is ever written into
		// agenc.lua, whatever the caller did.
		if !bindableRexKey(b.RexKey) {
			continue
		}
		if b.Command == "" {
			fmt.Fprintf(&sb, "rex.bind(%s, \"agenc_palette\")\n", luaString(b.RexKey))
		} else {
			fmt.Fprintf(&sb, "rex.bind(%s, \"agenc_run\", {command = %s})\n", luaString(b.RexKey), luaString(b.Command))
		}
	}
	return sb.String()
}

// BuildLuaBindings turns the palette key and resolved palette commands into
// bindings, palette first. Commands without a key are ignored. A command Rex
// cannot run, a key with no Rex equivalent, and a key already bound are
// skipped; each skip reads "NAME (KEY): reason". A nil rexSupported treats
// every command as supported.
func BuildLuaBindings(paletteKey string, resolved []config.ResolvedPaletteCommand, rexSupported func(config.ResolvedPaletteCommand) bool) (bindings []LuaBinding, skipped []string) {
	boundTo := map[string]string{}
	add := func(name, tmuxKey, command string) {
		key, err := BindingKey(tmuxKey)
		if err != nil {
			skipped = append(skipped, fmt.Sprintf("%s (%q): %v", name, tmuxKey, err))
			return
		}
		if owner, ok := boundTo[key]; ok {
			skipped = append(skipped, fmt.Sprintf("%s (%q): %s is already bound to %s", name, tmuxKey, key, owner))
			return
		}
		boundTo[key] = name
		bindings = append(bindings, LuaBinding{RexKey: key, Command: command})
	}

	if paletteKey != "" {
		add("palette", paletteKey, "")
	}
	for _, cmd := range resolved {
		if cmd.TmuxKeybinding == "" {
			continue
		}
		if rexSupported != nil && !rexSupported(cmd) {
			skipped = append(skipped, fmt.Sprintf("%s (%q): not supported under Rex", cmd.Name, cmd.TmuxKeybinding))
			continue
		}
		add(cmd.Name, cmd.TmuxKeybinding, cmd.Name)
	}
	return bindings, skipped
}
