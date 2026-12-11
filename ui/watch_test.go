//go:build unix

package ui

// Watching from the list and from a conversation (the design's
// "Watching"), against a real api.Server: the watch hold and its
// read-only command are the server's own.

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Loomux/server/registry"
)

// typeFile answers the terminal's questions from a file, as typed.
func (w *attachWorld) typeFile(typed string) {
	w.t.Helper()
	path := filepath.Join(w.t.TempDir(), "typed")
	if err := os.WriteFile(path, []byte(typed), 0o600); err != nil {
		w.t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		w.t.Fatal(err)
	}
	w.t.Cleanup(func() { f.Close() })
	w.typedFile = f
}

// w on a row watches it here: the read-only command runs under a watch
// hold, the task's status is left alone, and the hold is given back.
func TestWatchInline(t *testing.T) {
	w := newAttachWorld(t, "inline", false)
	w.ssh(`printf '%s\n' "$@" > ` + w.file("args"))
	w.typeFile("\n")
	before := w.status()
	polls := w.polls.Load()
	w.key("w")

	args, err := os.ReadFile(w.file("args"))
	if err != nil {
		t.Fatalf("the watch command didn't run: %v\n%s", err, w.frame())
	}
	if !strings.Contains(string(args), "attach -r -t loomux-"+w.task.ID+"\n") {
		t.Errorf("ssh ran with %q, want the read-only attach", args)
	}
	out := w.out.String()
	for _, want := range []string{"watching", "read-only via ssh", "Drive it now?"} {
		if !strings.Contains(out, want) {
			t.Errorf("the terminal has no %q: %q", want, out)
		}
	}
	if hs := w.srv.WatchHolds(w.task.ID); len(hs) != 0 || w.srv.ActiveHold(w.task.ID) != nil {
		t.Errorf("still held: %+v", hs)
	}
	if st := w.status(); st != before {
		t.Errorf("status = %s, want it left %s", st, before)
	}
	if f := w.footer(); !strings.Contains(f, "stopped watching") {
		t.Errorf("the footer doesn't say the watch ended: %q", f)
	}
	if w.polls.Load() <= polls {
		t.Error("the list wasn't polled after the watch")
	}
}

// Detached from a watch, a yes drives the task on the same terminal: the
// drive hold is taken, the watch given back, and the writable command
// runs.
func TestWatchInlineThenDrive(t *testing.T) {
	w := newAttachWorld(t, "inline", false)
	w.ssh(`printf '%s\n' "$@" >> ` + w.file("args") + `; echo --- >> ` + w.file("args"))
	w.typeFile("y\n")
	w.key("w")

	args, _ := os.ReadFile(w.file("args"))
	runs := strings.Split(strings.TrimSuffix(string(args), "---\n"), "---\n")
	if len(runs) != 2 || !strings.Contains(runs[0], "attach -r -t") || !strings.Contains(runs[1], "attach -t") {
		t.Fatalf("ssh runs = %q, want the read-only attach, then the writable one\n%s", runs, w.out.String())
	}
	if hs := w.srv.WatchHolds(w.task.ID); len(hs) != 0 || w.srv.ActiveHold(w.task.ID) != nil {
		t.Errorf("still held: %+v", hs)
	}
	if st := w.status(); st != registry.TaskStatusAwaitingInput {
		t.Errorf("status = %s, want it handed back", st)
	}
	if f := w.footer(); !strings.Contains(f, "detached: the hold is released") {
		t.Errorf("the footer doesn't say the drive ended: %q", f)
	}
}

// Inside tmux, w opens a window running `loomux attach --watch`. The
// attach key on the same task then closes that window before it opens
// the drive's: the read-only client goes first.
func TestWatchWindowThenAttach(t *testing.T) {
	w := newAttachWorld(t, "auto", true)
	w.ssh("exit 0")
	var events []string
	open, closeWindow := w.app.newWindow, w.app.closeWindow
	w.app.newWindow = func(ctx context.Context, name string, env, argv []string) (string, error) {
		events = append(events, "open "+strings.Join(argv[len(windowCommand):], " "))
		return open(ctx, name, env, argv)
	}
	w.app.closeWindow = func(ctx context.Context, id string) error {
		events = append(events, "close "+id)
		return closeWindow(ctx, id)
	}

	w.key("w")
	if f := w.footer(); !strings.Contains(f, "watching in a new tmux window") {
		t.Errorf("footer = %q", f)
	}
	w.key("a")
	want := []string{"open --watch --task " + w.task.ID, "close @7", "open --task " + w.task.ID}
	if !slices.Equal(events, want) {
		t.Errorf("windows = %q, want %q", events, want)
	}
	if hs := w.srv.WatchHolds(w.task.ID); len(hs) != 0 || w.srv.ActiveHold(w.task.ID) != nil {
		t.Error("the list took a hold itself: the windows take them")
	}

	// The watch window is closed once: a second attach doesn't close it
	// again.
	events = nil
	w.key("a")
	if slices.Contains(events, "close @7") {
		t.Errorf("windows = %q: the watch window was closed twice", events)
	}
}

// A watch the server can't give says why, with the server's text for
// watch_unsupported, and runs nothing.
func TestWatchUnsupportedSaysWhy(t *testing.T) {
	w := newAttachWorld(t, "inline", false)
	w.ssh("touch " + w.file("ran"))
	body := `{"error":"the kubernetes plugin (0.3.9) has no read-only attach command; upgrade the plugin, or attach to drive","code":"watch_unsupported"}`
	w.envelope.Store(&body)
	refuse := func(r *http.Request) int {
		if strings.HasSuffix(r.URL.Path, "/takeover") {
			return http.StatusConflict
		}
		return 0
	}
	w.refuse.Store(&refuse)
	w.key("w")
	f := w.frame()
	for _, want := range []string{"Can't watch: the kubernetes plugin (0.3.9) has no read-only attach command", "attach to drive"} {
		if !strings.Contains(f, want) {
			t.Errorf("the screen has no %q:\n%s", want, f)
		}
	}
	if w.ran("ran") {
		t.Error("a command ran")
	}
	w.key("j") // any key closes it
	if f := w.frame(); strings.Contains(f, "Can't watch") {
		t.Errorf("the text outlived a key:\n%s", f)
	}
}

// A server from before watch holds: the fixed text, and nothing runs.
func TestWatchOnAnOldServer(t *testing.T) {
	w := newAttachWorld(t, "inline", false)
	w.ssh("touch " + w.file("ran"))
	body := `{"error":"unsupported mode","code":"unsupported_mode"}`
	w.envelope.Store(&body)
	refuse := func(r *http.Request) int {
		if strings.HasSuffix(r.URL.Path, "/takeover") {
			return http.StatusBadRequest
		}
		return 0
	}
	w.refuse.Store(&refuse)
	w.key("w")
	if f := w.frame(); !strings.Contains(f, "This server can't watch yet: upgrade it, or attach to drive.") {
		t.Errorf("the screen doesn't say the server can't watch:\n%s", f)
	}
	if w.ran("ran") {
		t.Error("a command ran")
	}
}

// w on a conversation watches its agent, as on the list.
func TestWatchFromAConversation(t *testing.T) {
	r := newLiveApp(t)
	task := r.srv.SeedConversation("", "fix the build", "on it")
	args := filepath.Join(t.TempDir(), "args")
	r.attachable(task.ConversationID, `printf '%s\n' "$@" > `+args)
	r.wait("● live", "fix the build")
	r.press("w")
	r.wait("stopped watching")
	got, err := os.ReadFile(args)
	if err != nil {
		t.Fatalf("the watch command didn't run: %v", err)
	}
	if !strings.Contains(string(got), "attach -r -t loomux-"+task.ID+"\n") {
		t.Errorf("ssh ran with %q, want the read-only attach", got)
	}
}
