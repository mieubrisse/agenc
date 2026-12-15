package cmd

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

// failingReader fails the test if anything reads from it.
type failingReader struct{ t *testing.T }

func (r failingReader) Read([]byte) (int, error) {
	r.t.Helper()
	r.t.Fatal("stdin was read, but it must not be")
	return 0, errors.New("unreachable")
}

func TestResolveSendKeys(t *testing.T) {
	t.Run("keys without a dash never touch stdin", func(t *testing.T) {
		got, err := resolveSendKeys([]string{"hello", "Enter"}, failingReader{t}, false)
		if err != nil {
			t.Fatal(err)
		}
		if want := []string{"hello", "Enter"}; !reflect.DeepEqual(got, want) {
			t.Fatalf("got %q, want %q", got, want)
		}
	})

	t.Run("no keys reads stdin", func(t *testing.T) {
		got, err := resolveSendKeys(nil, strings.NewReader("fix the bug\n\n"), false)
		if err != nil {
			t.Fatal(err)
		}
		if want := []string{"fix the bug"}; !reflect.DeepEqual(got, want) {
			t.Fatalf("got %q, want %q", got, want)
		}
	})

	t.Run("no keys and a terminal returns no keys without reading", func(t *testing.T) {
		got, err := resolveSendKeys(nil, failingReader{t}, true)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 0 {
			t.Fatalf("got %q, want none", got)
		}
	})

	t.Run("a dash is replaced in place", func(t *testing.T) {
		got, err := resolveSendKeys([]string{"a", "-", "Enter"}, strings.NewReader("text\n"), false)
		if err != nil {
			t.Fatal(err)
		}
		if want := []string{"a", "text", "Enter"}; !reflect.DeepEqual(got, want) {
			t.Fatalf("got %q, want %q", got, want)
		}
	})

	t.Run("two dashes is an error", func(t *testing.T) {
		_, err := resolveSendKeys([]string{"-", "-"}, strings.NewReader("x"), false)
		if err == nil || !strings.Contains(err.Error(), "more than one") {
			t.Fatalf("want a double-dash error, got %v", err)
		}
	})

	t.Run("a dash with a terminal is an error", func(t *testing.T) {
		_, err := resolveSendKeys([]string{"-", "Enter"}, failingReader{t}, true)
		if err == nil || !strings.Contains(err.Error(), "stdin is a terminal") {
			t.Fatalf("want a terminal error, got %v", err)
		}
	})

	t.Run("empty stdin at a dash is dropped", func(t *testing.T) {
		got, err := resolveSendKeys([]string{"-", "Enter"}, strings.NewReader("\n"), false)
		if err != nil {
			t.Fatal(err)
		}
		if want := []string{"Enter"}; !reflect.DeepEqual(got, want) {
			t.Fatalf("got %q, want %q", got, want)
		}
	})

	t.Run("oversized stdin is an error", func(t *testing.T) {
		_, err := resolveSendKeys(nil, strings.NewReader(strings.Repeat("a", maxSendKeysStdinBytes+1)), false)
		if err == nil || !strings.Contains(err.Error(), "maximum size") {
			t.Fatalf("want a size error, got %v", err)
		}
	})
}
