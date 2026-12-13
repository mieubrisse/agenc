package rex

import (
	"errors"
	"strings"
	"testing"

	"github.com/odyssey/agenc/internal/terminal"
)

func TestTranslateSendKeyByteEquivalents(t *testing.T) {
	key := func(k string) sendItem { return sendItem{key: k} }
	text := func(s string) sendItem { return sendItem{text: s} }
	tests := []struct {
		in   string
		want sendItem
	}{
		// Named keys.
		{"Enter", key("enter")}, {"enter", key("enter")}, {"ENTER", key("enter")},
		{"Escape", key("escape")}, {"Tab", key("tab")}, {"BTab", key("shift+tab")},
		{"BSpace", key("backspace")}, {"Space", key("space")},
		{"Up", key("up")}, {"Down", key("down")}, {"Left", key("left")}, {"Right", key("right")},
		{"Home", key("home")}, {"End", key("end")},
		{"IC", key("insert")}, {"Insert", key("insert")},
		{"DC", key("delete")}, {"Delete", key("delete")},
		{"PPage", key("pageup")}, {"PageUp", key("pageup")}, {"PgUp", key("pageup")},
		{"NPage", key("pagedown")}, {"PageDown", key("pagedown")}, {"PgDn", key("pagedown")},
		{"F1", key("f1")}, {"F12", key("f12")}, {"f5", key("f5")},
		{"KP0", key("[Numpad0]")}, {"KP9", key("[Numpad9]")}, {"KPEnter", key("[NumpadEnter]")},
		{"KP/", key("[NumpadDivide]")}, {"KP*", key("[NumpadMultiply]")},
		{"KP-", key("[NumpadSubtract]")}, {"KP+", key("[NumpadAdd]")}, {"KP.", key("[NumpadDecimal]")},
		// Ctrl letters, with the three that collide with other keys.
		{"C-c", key("ctrl+c")}, {"C-C", key("ctrl+c")}, {"^c", key("ctrl+c")}, {"^C", key("ctrl+c")},
		{"C-d", key("ctrl+d")}, {"C-a", key("ctrl+a")}, {"C-z", key("ctrl+z")},
		{"C-m", key("enter")}, {"C-i", key("tab")}, {"C-[", key("escape")},
		{"^m", key("enter")}, {"^[", key("escape")},
		// Ctrl punctuation.
		{"C-Space", key("ctrl+space")}, {"C-@", key("ctrl+space")}, {"C-2", key("ctrl+space")},
		{"C-\\", key("ctrl+\\")}, {"C-]", key("ctrl+]")},
		{"C-_", key("ctrl+/")}, {"C-/", key("ctrl+/")},
		{"C-^", key("ctrl+6")}, {"C-6", key("ctrl+6")},
		{"C-?", key("backspace")},
		// Meta.
		{"M-x", text("\x1bx")}, {"M-X", text("\x1bX")}, {"M-é", text("\x1bé")}, {"M-.", text("\x1b.")}, {"M-1", text("\x1b1")},
		{"C-M-x", key("ctrl+alt+x")}, {"M-C-x", key("ctrl+alt+x")}, {"C-M-X", key("ctrl+alt+x")},
		// Modifiers with named keys.
		{"C-Left", key("ctrl+left")}, {"M-Left", key("alt+left")}, {"S-Up", key("shift+up")},
		{"M-Enter", key("alt+enter")}, {"C-M-Left", key("ctrl+alt+left")},
		{"S-M-C-Right", key("ctrl+alt+shift+right")}, {"S-F5", key("shift+f5")},
		{"S-BTab", key("shift+tab")}, {"C-BTab", key("ctrl+shift+tab")}, {"M-S-BTab", key("alt+shift+tab")},
		{"C-PPage", key("ctrl+pageup")}, {"C-Enter", key("ctrl+enter")},
		// Text.
		{"hello", text("hello")}, {"ls -la", text("ls -la")}, {"", text("")}, {"^", text("^")},
		{"fix the bug", text("fix the bug")}, {"x", text("x")}, {"kpis", text("kpis")},
		{"f13", text("f13")}, {"c-c", text("c-c")},
		// Modifier-looking or KP-looking words that are not keys are text, as in tmux.
		{"C-style", text("C-style")}, {"S-Mart", text("S-Mart")}, {"M-foo", text("M-foo")},
		{"KPI", text("KPI")}, {"KPIs", text("KPIs")}, {"KPMG", text("KPMG")}, {"KPfoo", text("KPfoo")},
	}
	for _, tt := range tests {
		got, err := translateSendKey(tt.in)
		if err != nil {
			t.Errorf("translateSendKey(%q) error: %v", tt.in, err)
			continue
		}
		if got != tt.want {
			t.Errorf("translateSendKey(%q) = %+v, want %+v", tt.in, got, tt.want)
		}
	}
}

func TestTranslateSendKeyRefusesInexpressible(t *testing.T) {
	for _, in := range []string{"C-'", "C-.", "C--", "S-a", "F13", "F24", "C-", "M-", "S-", "C-M-", "C-0"} {
		_, err := translateSendKey(in)
		if !errors.Is(err, terminal.ErrUnsupportedKey) {
			t.Errorf("translateSendKey(%q) error = %v, want ErrUnsupportedKey", in, err)
			continue
		}
		if !strings.Contains(err.Error(), `"`+in+`"`) {
			t.Errorf("translateSendKey(%q) message %q does not quote the name", in, err.Error())
		}
		if !strings.Contains(err.Error(), "Rex cannot send it; use a different key, or send the characters as text") {
			t.Errorf("translateSendKey(%q) message %q lacks the remedy", in, err.Error())
		}
	}
}
