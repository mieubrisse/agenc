package rex

import "testing"

func TestTranslateKey(t *testing.T) {
	tests := []struct {
		in      string
		want    string
		literal bool
	}{
		{"Enter", "enter", false},
		{"Escape", "escape", false},
		{"Tab", "tab", false},
		{"BSpace", "backspace", false},
		{"C-c", "ctrl+c", false},
		{"C-d", "ctrl+d", false},
		{"Up", "up", false},
		{"Down", "down", false},
		{"Left", "left", false},
		{"Right", "right", false},
		{"hello", "hello", true},
		{"C-", "C-", true},
		{"", "", true},
	}
	for _, tt := range tests {
		got, literal := translateKey(tt.in)
		if got != tt.want || literal != tt.literal {
			t.Errorf("translateKey(%q) = (%q, %v), want (%q, %v)", tt.in, got, literal, tt.want, tt.literal)
		}
	}
}
