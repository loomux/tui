//go:build unix

package main

// `loomux attach` on a warn profile asks before it takes anything
// (the design's "Production profile"); --yes is for a caller that asked
// already, as the list does before it opens a window.

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Loomux/tui/config"
)

// warn marks the env's profile warn = true.
func (e *attachEnv) warn() {
	e.t.Helper()
	path := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "loomux", "config.toml")
	b, err := os.ReadFile(path)
	if err != nil {
		e.t.Fatal(err)
	}
	if err := os.WriteFile(path, append(b, []byte("warn = true\n")...), 0o600); err != nil {
		e.t.Fatal(err)
	}
}

func TestAttachOnAWarnProfileAsks(t *testing.T) {
	e := newAttachEnv(t)
	e.warn()
	e.ssh("touch " + e.file("ran"))
	for _, typed := range []string{"n\n", "\n", ""} {
		e.stdin(typed)
		code, _, stderr := loomux("attach", "--task", e.task.ID)
		if code != 1 || !strings.Contains(stderr, "On test: attach to the agent. Continue? [y/N]") ||
			!strings.Contains(stderr, "not attached: nothing was taken") {
			t.Errorf("answer %q: exit %d, stderr:\n%s", typed, code, stderr)
		}
		if e.ran("ran") || e.srv.ActiveHold(e.task.ID) != nil {
			t.Fatalf("answer %q: attached", typed)
		}
	}
	e.stdin("y\n")
	if code, _, stderr := loomux("attach", "--task", e.task.ID); code != 0 || !e.ran("ran") {
		t.Fatalf("answer y: exit %d, stderr:\n%s", code, stderr)
	}

	// --yes: asked already.
	os.Remove(e.file("ran"))
	e.stdin("")
	code, _, stderr := loomux("attach", "--yes", "--task", e.task.ID)
	if code != 0 || strings.Contains(stderr, "Continue?") || !e.ran("ran") {
		t.Errorf("--yes: exit %d, stderr:\n%s", code, stderr)
	}
}

// A watch asks as an attach does, and its drive question names the
// profile: on a warn profile it is that profile's question before a
// drive.
func TestWatchOnAWarnProfileAsks(t *testing.T) {
	e := newAttachEnv(t)
	e.warn()
	e.ssh(`printf '%s\n' "$@" >> ` + e.file("args"))
	e.stdinFile("n\n")
	code, _, stderr := loomux("attach", "--watch", "--task", e.task.ID)
	if code != 1 || !strings.Contains(stderr, "On test: watch the agent, read-only. Continue?") || e.ran("args") {
		t.Fatalf("a no: exit %d, stderr:\n%s", code, stderr)
	}
	e.stdinFile("y\n\n")
	code, _, stderr = loomux("attach", "--watch", "--task", e.task.ID)
	if code != 0 || !strings.Contains(stderr, "On test: drive it now?") {
		t.Errorf("a yes: exit %d, stderr:\n%s", code, stderr)
	}
}

// Without warn nothing asks: the other attach tests answer nothing.
func TestAttachOnAPlainProfileAsksNothing(t *testing.T) {
	e := newAttachEnv(t)
	e.ssh("exit 0")
	code, _, stderr := loomux("attach", "--task", e.task.ID)
	if code != 0 || strings.Contains(stderr, "Continue?") {
		t.Errorf("exit %d, stderr:\n%s", code, stderr)
	}
}

// The list's window runs `loomux attach --yes` on a warn profile, since
// the list asked before it opened it, and without it on any other.
func TestAttachFromListWindowOnAWarnProfile(t *testing.T) {
	cfg := &config.Config{}
	warn := attachFromList(nil, cfg, config.Profile{Name: "prod", Warn: true})
	plain := attachFromList(nil, cfg, config.Profile{Name: "test"})
	if len(warn.Window) == 0 || len(plain.Window) == 0 {
		t.Skip("no executable path here: no window command")
	}
	if !slices.Contains(warn.Window, "--yes") {
		t.Errorf("warn profile's window = %q, want --yes", warn.Window)
	}
	if slices.Contains(plain.Window, "--yes") {
		t.Errorf("plain profile's window = %q, want no --yes", plain.Window)
	}
}
