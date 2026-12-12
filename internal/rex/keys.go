package rex

import "strings"

var namedKeys = map[string]string{
	"Enter":  "enter",
	"Escape": "escape",
	"Tab":    "tab",
	"BSpace": "backspace",
	"Up":     "up",
	"Down":   "down",
	"Left":   "left",
	"Right":  "right",
}

// translateKey converts a tmux key name to Rex binding syntax. A string that is
// not a known tmux key name is literal text, returned unchanged with
// literal true.
func translateKey(tmuxName string) (rexName string, literal bool) {
	if name, ok := namedKeys[tmuxName]; ok {
		return name, false
	}
	if rest, ok := strings.CutPrefix(tmuxName, "C-"); ok && rest != "" {
		return "ctrl+" + strings.ToLower(rest), false
	}
	return tmuxName, true
}
