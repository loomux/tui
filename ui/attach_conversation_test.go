//go:build unix

package ui

// Attaching from a conversation (its attach key, and a failed-task card's
// action), in a real program against a real api.Server: the same start
// as the list's, and its question drawn over the conversation.

import (
	"bytes"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/Loomux/server/registry"

	"github.com/Loomux/tui/client"
)

// attachable starts r on conversation conv with inline attaching, the
// fake ssh body on PATH, and the terminal handed over to the test's own
// streams at once. setup, if any, is the test's own, run before the
// program starts.
func (r *liveApp) attachable(conv, ssh string, setup ...func(*App)) {
	r.t.Helper()
	bin := r.t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "ssh"), []byte("#!/bin/sh\nPATH=/usr/bin:/bin\n"+ssh+"\n"), 0o755); err != nil {
		r.t.Fatal(err)
	}
	r.t.Setenv("PATH", bin)
	r.start(Options{Open: conv, Attach: &Attach{API: r.api, Mode: AttachInline}}, append([]func(*App){func(a *App) {
		a.exec = func(c tea.ExecCommand, fn tea.ExecCallback) tea.Cmd {
			return func() tea.Msg {
				var out bytes.Buffer
				c.SetStdin(strings.NewReader(""))
				c.SetStdout(&out)
				c.SetStderr(&out)
				return fn(c.Run())
			}
		}
	}}, setup...)...)
}

// a on a failed-task card attaches to the task whose pane the server
// kept, and the conversation is back after the detach.
func TestAttachFromAFailedTaskCard(t *testing.T) {
	r := newLiveApp(t)
	task := r.srv.SeedFailedTask("", registry.ErrorClassLoginRequired, `agent "claude-code" on apitest isn't signed in`)
	args := filepath.Join(t.TempDir(), "args")
	r.attachable(task.ConversationID, `printf '%s\n' "$@" > `+args)
	r.wait("● live", "needs signing in", "a attach to sign in")
	r.press("a")
	r.wait("detached: the hold is released", "needs signing in")
	got, err := os.ReadFile(args)
	if err != nil {
		t.Fatalf("the attach command didn't run: %v", err)
	}
	if !strings.Contains(string(got), "attach -t loomux-"+task.ID+"\n") {
		t.Errorf("ssh ran with %q, want the failed task's session", got)
	}
	if h := r.srv.ActiveHold(task.ID); h != nil {
		t.Errorf("still held after the attach: %+v", h)
	}
}

// A task another terminal drives: the question is asked over the
// conversation, and a no gives the conversation back untouched.
func TestAttachFromAConversationAsksOverIt(t *testing.T) {
	r := newLiveApp(t)
	task := r.srv.SeedConversation("", "fix the build", "on it")
	desk, err := client.New(r.srv.URL, r.srv.SeedLinkedSession("desk", registry.SessionKindTUI))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := desk.Takeover(bg(t), task.ID, client.TakeoverRequest{}); err != nil {
		t.Fatal(err)
	}
	ran := filepath.Join(t.TempDir(), "ran")
	r.attachable(task.ConversationID, "touch "+ran)
	r.wait("● live", "on it")
	r.press("a")
	r.wait("loomux · test", "driven from the terminal on desk", "Take it over?", "y take it over")
	if s := r.app.shown(); strings.Contains(s, "on it") || len(strings.Split(s, "\n")) != 24 {
		t.Errorf("the question isn't drawn in the conversation's place:\n%s", s)
	}
	r.press("n")
	r.wait("● live", "on it")
	if _, err := os.Stat(ran); err == nil {
		t.Error("the command ran after a no")
	}
}

// An attach asked for on a conversation, whose task lookup answers while
// the conversation asks "send this message?", never puts its question
// over that one: the answer typed is the send's (the review of #55).
func TestWarnAttachWaitsForTheConversationsQuestion(t *testing.T) {
	r := newLiveApp(t)
	task := r.srv.SeedConversation("", "fix the build", "on it")
	ran := filepath.Join(t.TempDir(), "ran")
	release := make(chan struct{})
	held := make(chan struct{}, 1)
	gate := func(req *http.Request) {
		// The attach's lookup asks for the newest message only.
		if req.URL.Query().Get("limit") == "1" && strings.HasSuffix(req.URL.Path, "/conversations/"+task.ConversationID) {
			select {
			case held <- struct{}{}:
				<-release
			default:
			}
		}
	}
	r.gate.Store(&gate)
	dropped := false
	r.attachable(task.ConversationID, "touch "+ran, func(a *App) { a.warn = true })
	r.app.mu.Lock()
	r.app.probe = func(a *App) { dropped = dropped || a.laterNotice != "" }
	r.app.mu.Unlock()
	r.wait("● live", "fix the build")
	r.press("a")
	<-held
	r.press("i")
	r.press("hello")
	r.press("\r")
	r.wait("send this message. Continue?")
	close(release)
	// The lookup's answer is in once its takeover never comes: the
	// attach is settled, with nothing taken.
	r.until("the attach dropped", func() bool { return r.app.saw(func() bool { return dropped }) })
	if s := r.app.shown(); !strings.Contains(s, "send this message. Continue?") || strings.Contains(s, "attach to the agent") {
		t.Fatalf("the attach's question took the send's place:\n%s", s)
	}
	r.press("n")
	r.wait("not attached: another question was up")
	if _, err := os.Stat(ran); err == nil {
		t.Error("attached")
	}
	if h := r.srv.ActiveHold(task.ID); h != nil {
		t.Errorf("held: %+v", h)
	}
}
