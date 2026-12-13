//go:build rexlive

package rex

import (
	"encoding/json"
	"os/exec"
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
