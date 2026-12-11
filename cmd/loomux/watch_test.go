//go:build unix

package main

// `loomux attach --watch` against a real api.Server from the pinned
// server module (api/apitest): the watch hold is the server's own.

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Loomux/server/registry"

	"github.com/Loomux/tui/client"
)

// stdinFile is what the person types, as a file: the attach command
// shares it rather than having it copied to it, so an answer typed for
// a question after the command is still there for the question.
func (e *attachEnv) stdinFile(typed string) {
	e.t.Helper()
	path := filepath.Join(e.t.TempDir(), "typed")
	if err := os.WriteFile(path, []byte(typed), 0o600); err != nil {
		e.t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() { f.Close() })
	old := stdin
	stdin = f
	e.t.Cleanup(func() { stdin = old })
}

// --watch takes a watch hold, runs the read-only command and gives the
// hold back: the task's status is never touched. Not asked to drive, it
// ends there.
func TestAttachWatch(t *testing.T) {
	e := newAttachEnv(t)
	e.ssh(`printf '%s\n' "$@" > ` + e.file("args"))
	e.stdinFile("\n")
	code, _, stderr := loomux("attach", "--watch", "--task", e.task.ID)
	if code != 0 {
		t.Fatalf("exit %d, stderr:\n%s", code, stderr)
	}
	args, _ := os.ReadFile(e.file("args"))
	if !strings.Contains(string(args), "attach -r -t loomux-"+e.task.ID+"\n") {
		t.Errorf("ssh ran with %q, want the read-only attach", args)
	}
	for _, want := range []string{"watching box read-only via ssh", "Drive it now?", "stopped watching", "awaiting_input"} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr has no %q:\n%s", want, stderr)
		}
	}
	if hs := e.srv.WatchHolds(e.task.ID); len(hs) != 0 || e.srv.ActiveHold(e.task.ID) != nil {
		t.Errorf("still held: %+v", hs)
	}
	if st := e.srv.Task(e.task.ID).Status; st != registry.TaskStatusAwaitingInput {
		t.Errorf("status = %s, want it left awaiting-input", st)
	}
}

// A watch of a task another terminal drives asks nothing of it, and
// leaves it its hold.
func TestAttachWatchAHeldTask(t *testing.T) {
	e := newAttachEnv(t)
	e.ssh("touch " + e.file("ran"))
	desk := e.other("desk")
	theirs, err := desk.Takeover(attachCtx(t), e.task.ID, client.TakeoverRequest{})
	if err != nil {
		t.Fatal(err)
	}
	e.stdinFile("")
	code, _, stderr := loomux("attach", "--watch", "--task", e.task.ID)
	if code != 0 || strings.Contains(stderr, "Take it over") {
		t.Fatalf("exit %d, stderr:\n%s", code, stderr)
	}
	if !e.ran("ran") {
		t.Error("the watch didn't run")
	}
	if h := e.srv.ActiveHold(e.task.ID); h == nil || h.ID != theirs.Hold.ID {
		t.Errorf("the drive hold = %+v, want desk's still", h)
	}
}

// Detached from the watch, a yes drives the task: the writable command
// runs under a drive hold, which is released at its end.
func TestAttachWatchThenDrive(t *testing.T) {
	e := newAttachEnv(t)
	e.ssh(`printf '%s\n' "$@" >> ` + e.file("args") + `; echo --- >> ` + e.file("args"))
	e.stdinFile("y\n")
	code, _, stderr := loomux("attach", "--watch", "--task", e.task.ID)
	if code != 0 {
		t.Fatalf("exit %d, stderr:\n%s", code, stderr)
	}
	args, _ := os.ReadFile(e.file("args"))
	runs := strings.Split(strings.TrimSuffix(string(args), "---\n"), "---\n")
	if len(runs) != 2 || !strings.Contains(runs[0], "attach -r -t") || !strings.Contains(runs[1], "attach -t") {
		t.Fatalf("ssh runs = %q, want the read-only attach, then the writable one", runs)
	}
	for _, want := range []string{"watching box read-only", "attaching to box via ssh", "detached: the hold is released"} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr has no %q:\n%s", want, stderr)
		}
	}
	if hs := e.srv.WatchHolds(e.task.ID); len(hs) != 0 || e.srv.ActiveHold(e.task.ID) != nil {
		t.Errorf("still held: %+v", hs)
	}
	if st := e.srv.Task(e.task.ID).Status; st != registry.TaskStatusAwaitingInput {
		t.Errorf("status = %s, want it handed back", st)
	}
}

// Upgrading to a task another terminal drives asks before taking it from
// them, as attaching does.
func TestAttachWatchThenDriveAHeldTask(t *testing.T) {
	e := newAttachEnv(t)
	e.ssh(`printf '%s\n' "$@" >> ` + e.file("args"))
	desk := e.other("desk")
	if _, err := desk.Takeover(attachCtx(t), e.task.ID, client.TakeoverRequest{}); err != nil {
		t.Fatal(err)
	}
	e.stdinFile("y\nn\n")
	code, _, stderr := loomux("attach", "--watch", "--task", e.task.ID)
	if code != 1 || !strings.Contains(stderr, "desk") || !strings.Contains(stderr, "left with its holder") {
		t.Fatalf("exit %d, stderr:\n%s", code, stderr)
	}
	if hs := e.srv.WatchHolds(e.task.ID); len(hs) != 0 {
		t.Errorf("still watched: %+v", hs)
	}
	if h := e.srv.ActiveHold(e.task.ID); h == nil || h.ClientLabel != "desk" {
		t.Errorf("the drive hold = %+v, want desk's", h)
	}
}

// What a server that can't watch answers is said, and nothing runs: the
// server's own text for watch_unsupported, the fixed one for the rest.
func TestAttachWatchUnsupported(t *testing.T) {
	for _, tc := range []struct {
		name     string
		status   int
		envelope string
		want     string
	}{
		{"unsupported_mode", http.StatusBadRequest, `{"error":"mode watch isn't supported","code":"unsupported_mode"}`,
			"this server can't watch yet: upgrade it, or attach to drive"},
		{"watch_unsupported", http.StatusConflict, `{"error":"the docker plugin isn't running; start it and try again","code":"watch_unsupported"}`,
			"can't watch: the docker plugin isn't running; start it and try again"},
		{"no takeover", http.StatusNotFound, "", "this server can't watch yet"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newAttachEnv(t)
			e.ssh("touch " + e.file("ran"))
			e.envelope = tc.envelope
			e.refuse = func(r *http.Request) int {
				if strings.HasSuffix(r.URL.Path, "/takeover") {
					return tc.status
				}
				return 0
			}
			code, _, stderr := loomux("attach", "--watch", "--task", e.task.ID)
			if code != 1 || !strings.Contains(stderr, tc.want) {
				t.Errorf("exit %d, stderr %q, want %q", code, stderr, tc.want)
			}
			if strings.Contains(stderr, "attach by hand") {
				t.Errorf("a watch offered the writable command as text:\n%s", stderr)
			}
			if e.ran("ran") {
				t.Error("a command ran")
			}
		})
	}
}
