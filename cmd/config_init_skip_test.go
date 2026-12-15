package cmd

import "testing"

func TestShouldSkipSetup(t *testing.T) {
	tests := []struct {
		name  string
		value string
		want  bool
	}{
		{"unset", "", false},
		{"one", "1", true},
		{"zero", "0", false},
		{"true word", "true", false},
		{"padded", " 1", false},
		{"two", "2", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := shouldSkipSetup(func(key string) string {
				if key != "AGENC_SKIP_SETUP" {
					t.Fatalf("looked up unexpected variable %q", key)
				}
				return tt.value
			})
			if got != tt.want {
				t.Errorf("shouldSkipSetup(%q) = %v, want %v", tt.value, got, tt.want)
			}
		})
	}
}
