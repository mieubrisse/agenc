package rex

import (
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/odyssey/agenc/internal/terminal"
)

// sendItem is one unit for `rex send-key` (key) or `rex send` (text). Exactly
// one field is set.
type sendItem struct {
	key  string
	text string
}

// namedKeys maps lowercase tmux key names to Rex key names. tmux matches
// names case-insensitively, so lookups lowercase first.
var namedKeys = map[string]string{
	"enter": "enter", "escape": "escape", "tab": "tab", "btab": "shift+tab",
	"bspace": "backspace", "space": "space",
	"up": "up", "down": "down", "left": "left", "right": "right",
	"home": "home", "end": "end",
	"ic": "insert", "insert": "insert", "dc": "delete", "delete": "delete",
	"ppage": "pageup", "pageup": "pageup", "pgup": "pageup",
	"npage": "pagedown", "pagedown": "pagedown", "pgdn": "pagedown",
	"kpenter": "[NumpadEnter]",
	"kp/":     "[NumpadDivide]", "kp*": "[NumpadMultiply]", "kp-": "[NumpadSubtract]",
	"kp+": "[NumpadAdd]", "kp.": "[NumpadDecimal]",
}

func init() {
	for i := 1; i <= 12; i++ {
		namedKeys[fmt.Sprintf("f%d", i)] = fmt.Sprintf("f%d", i)
	}
	for i := 0; i <= 9; i++ {
		namedKeys[fmt.Sprintf("kp%d", i)] = fmt.Sprintf("[Numpad%d]", i)
	}
}

// functionKeyShape matches tmux function keys. Only F1-F12 have a Rex name, so
// the rest are refused. It is case-sensitive so a lowercase word stays text.
var functionKeyShape = regexp.MustCompile(`^F[0-9]+$`)

func unsupportedKey(name string) error {
	return fmt.Errorf("%w %q: Rex cannot send it; use a different key, or send the characters as text", terminal.ErrUnsupportedKey, name)
}

// translateSendKey converts a tmux key name to what Rex must be given to
// produce the same bytes tmux would send. That differs from binding syntax:
// tmux C-m is Enter, but Rex keeps ctrl+m distinct from enter, so it becomes
// "enter". A tmux-shaped name Rex cannot send is an error wrapping
// terminal.ErrUnsupportedKey; any other string is text.
func translateSendKey(tmuxName string) (sendItem, error) {
	if k, ok := namedKeys[strings.ToLower(tmuxName)]; ok {
		return sendItem{key: k}, nil
	}
	if functionKeyShape.MatchString(tmuxName) {
		return sendItem{}, unsupportedKey(tmuxName)
	}

	ctrl, alt, shift, rest := splitModifiers(tmuxName)
	if !ctrl && !alt && !shift {
		return sendItem{text: tmuxName}, nil
	}
	if rest == "" {
		return sendItem{}, unsupportedKey(tmuxName)
	}

	var base string
	if k, ok := namedKeys[strings.ToLower(rest)]; ok {
		base = k
		if base == "shift+tab" { // BTab is already Shift-Tab: S-BTab must not say shift twice
			base, shift = "tab", true
		}
	} else if utf8.RuneCountInString(rest) == 1 {
		if shift {
			return sendItem{}, unsupportedKey(tmuxName)
		}
		if !ctrl {
			return sendItem{text: "\x1b" + rest}, nil // M-<char>
		}
		r, _ := utf8.DecodeRuneInString(rest)
		ck, ok := ctrlChar(r)
		if !ok {
			return sendItem{}, unsupportedKey(tmuxName)
		}
		base, ctrl = ck.base, ck.ctrl
	} else {
		// A modifier prefix on something that is not a key ("C-style") is text,
		// as tmux types it.
		return sendItem{text: tmuxName}, nil
	}

	var parts []string
	if ctrl {
		parts = append(parts, "ctrl")
	}
	if alt {
		parts = append(parts, "alt")
	}
	if shift {
		parts = append(parts, "shift")
	}
	return sendItem{key: strings.Join(append(parts, base), "+")}, nil
}

// splitModifiers strips leading tmux modifier prefixes (C-, M-, S- in any
// order, or ^x as C-x) and returns what remains.
func splitModifiers(name string) (ctrl, alt, shift bool, rest string) {
	rest = name
	if len(rest) == 2 && rest[0] == '^' {
		ctrl, rest = true, rest[1:]
	}
	for len(rest) >= 2 && rest[1] == '-' && strings.ContainsRune("CMS", rune(rest[0])) {
		switch rest[0] {
		case 'C':
			ctrl = true
		case 'M':
			alt = true
		case 'S':
			shift = true
		}
		rest = rest[2:]
	}
	return ctrl, alt, shift, rest
}

type ctrlKey struct {
	base string
	ctrl bool // false when the control byte is another named key
}

// ctrlChar maps the character in tmux C-<char> to the Rex key producing the
// same byte.
func ctrlChar(c rune) (ctrlKey, bool) {
	if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' {
		l := strings.ToLower(string(c))
		switch l {
		case "m":
			return ctrlKey{"enter", false}, true
		case "i":
			return ctrlKey{"tab", false}, true
		}
		return ctrlKey{l, true}, true
	}
	switch c {
	case '[':
		return ctrlKey{"escape", false}, true
	case '?':
		return ctrlKey{"backspace", false}, true
	case '@', '2':
		return ctrlKey{"space", true}, true
	case '\\', ']':
		return ctrlKey{string(c), true}, true
	case '_', '/':
		return ctrlKey{"/", true}, true
	case '^', '6':
		return ctrlKey{"6", true}, true
	}
	return ctrlKey{}, false
}
