package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/yharuto0917/hanaakari"
)

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) {
	return 0, errors.New("write failed")
}

func TestRun(t *testing.T) {
	t.Parallel()

	t.Run("version flag prints harness name and version", func(t *testing.T) {
		t.Parallel()

		var stdout, stderr bytes.Buffer
		if err := run([]string{"-version"}, &stdout, &stderr); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		want := hanaakari.Name + " " + version + "\n"
		if stdout.String() != want {
			t.Fatalf("stdout = %q, want %q", stdout.String(), want)
		}
		if stderr.Len() != 0 {
			t.Fatalf("expected empty stderr, got %q", stderr.String())
		}
	})

	t.Run("help flag prints usage to stdout", func(t *testing.T) {
		t.Parallel()

		var stdout, stderr bytes.Buffer
		if err := run([]string{"-help"}, &stdout, &stderr); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		if !strings.Contains(stdout.String(), "Usage of "+hanaakari.Name) {
			t.Fatalf("expected usage in stdout, got %q", stdout.String())
		}
		if stderr.Len() != 0 {
			t.Fatalf("expected empty stderr, got %q", stderr.String())
		}
	})

	t.Run("no arguments prints usage to stderr", func(t *testing.T) {
		t.Parallel()

		var stdout, stderr bytes.Buffer
		if err := run(nil, &stdout, &stderr); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		if stdout.Len() != 0 {
			t.Fatalf("expected empty stdout, got %q", stdout.String())
		}
		if !strings.Contains(stderr.String(), "Usage of "+hanaakari.Name) {
			t.Fatalf("expected usage in stderr, got %q", stderr.String())
		}
	})

	t.Run("unknown flag returns parse error", func(t *testing.T) {
		t.Parallel()

		var stdout, stderr bytes.Buffer
		err := run([]string{"-unknown"}, &stdout, &stderr)
		if err == nil {
			t.Fatal("expected error, got nil")
		}
		if !strings.Contains(err.Error(), "parse flags") {
			t.Fatalf("error = %q, want prefix containing %q", err.Error(), "parse flags")
		}
	})

	t.Run("unexpected positional arguments returns error", func(t *testing.T) {
		t.Parallel()

		for _, args := range [][]string{{"unknown"}, {"-version", "extra"}} {
			var stdout, stderr bytes.Buffer
			err := run(args, &stdout, &stderr)
			if err == nil {
				t.Fatalf("args=%v: expected error, got nil", args)
			}
			if !strings.Contains(err.Error(), "unexpected arguments") {
				t.Fatalf("args=%v: error = %q, want message containing %q", args, err.Error(), "unexpected arguments")
			}
		}
	})

	t.Run("write error is propagated", func(t *testing.T) {
		t.Parallel()

		var stderr bytes.Buffer
		err := run([]string{"-version"}, failingWriter{}, &stderr)
		if err == nil {
			t.Fatal("expected error, got nil")
		}
		if !strings.Contains(err.Error(), "write version") {
			t.Fatalf("error = %q, want message containing %q", err.Error(), "write version")
		}
	})

	t.Run("write usage error is propagated", func(t *testing.T) {
		t.Parallel()

		var buf bytes.Buffer
		if err := run([]string{"-help"}, failingWriter{}, &buf); err == nil || !strings.Contains(err.Error(), "write usage header") {
			t.Fatalf("help write error = %v, want message containing %q", err, "write usage header")
		}
		if err := run(nil, &buf, failingWriter{}); err == nil || !strings.Contains(err.Error(), "write usage header") {
			t.Fatalf("default usage write error = %v, want message containing %q", err, "write usage header")
		}
	})
}
