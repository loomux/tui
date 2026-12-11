//go:build unix

package ui

// A warn profile on the list (the design's "Production profile"): the
// header names it in a warning colour, and attaching, watching and
// taking back ask "On prod: … Continue?" first, over the list or over
// the conversation they come from.

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/Loomux/server/registry"

	"github.com/Loomux/tui/client"
	"github.com/Loomux/tui/config/keymap"
	"github.com/Loomux/tui/ui/conversation"
)

// The header colour per profile: a warn profile's name is drawn as the
// warning badge, any other's plainly.
func TestListHeaderColourPerProfile(t *testing.T) {
	h := loaded(t, 80, 24)
	h.app.profile, h.app.warn = "prod", true
	header := strings.Split(h.app.View().Content, "\n")[0]
	if !strings.Contains(header, conversation.WarnBadge.Render(" ⚠ prod ")) {
		t.Errorf("a warn profile's header = %q, want its name in the warning badge", header)
	}

	h = loaded(t, 80, 24)
	header = strings.Split(h.app.View().Content, "\n")[0]
	if strings.Contains(header, "⚠") {
		t.Errorf("a plain profile's header = %q, want no warning", header)
	}
}

// a asks first: a no takes nothing and runs nothing, a yes attaches.
func TestWarnAsksBeforeAttaching(t *testing.T) {
	w := newAttachWorld(t, "inline", false)
	w.app.warn = true
	w.ssh("touch " + w.file("ran"))
	w.key("a")
	f := w.frame()
	for _, want := range []string{"On test: attach to the agent", "Continue?", "test is a warn profile"} {
		if !strings.Contains(f, want) {
			t.Errorf("the question has no %q:\n%s", want, f)
		}
	}
	if footer := w.footer(); !strings.Contains(footer, "y continue") || !strings.Contains(footer, "n stop") {
		t.Errorf("footer = %q", footer)
	}
	w.key("n")
	if footer := w.footer(); !strings.Contains(footer, "not attached") {
		t.Errorf("footer after a no = %q", footer)
	}
	if w.ran("ran") || w.srv.ActiveHold(w.task.ID) != nil {
		t.Fatal("attached after a no")
	}

	w.key("a")
	w.key("y")
	if !w.ran("ran") {
		t.Fatalf("not attached after a yes:\n%s", w.frame())
	}
	if f := w.footer(); !strings.Contains(f, "detached") {
		t.Errorf("footer = %q", f)
	}
}

// w asks too, naming the watch.
func TestWarnAsksBeforeWatching(t *testing.T) {
	w := newAttachWorld(t, "inline", false)
	w.app.warn = true
	w.ssh(`printf '%s\n' "$@" > ` + w.file("args"))
	w.typeFile("\n")
	w.key("w")
	if f := w.frame(); !strings.Contains(f, "On test: watch the agent, read-only") {
		t.Errorf("the question:\n%s", f)
	}
	w.key("n")
	if w.ran("args") || len(w.srv.WatchHolds(w.task.ID)) != 0 {
		t.Fatal("watched after a no")
	}
	w.key("w")
	w.key("y")
	if !w.ran("args") {
		t.Fatalf("not watched after a yes:\n%s", w.frame())
	}
	// The drive question after the watch names the profile: on a warn
	// profile it is that profile's question before a drive.
	if out := w.out.String(); !strings.Contains(out, "On test: drive it now?") {
		t.Errorf("the terminal got %q", out)
	}
}

// Inside tmux the list asks, then opens the window: the window's
// `loomux attach` runs with --yes (main adds it to Attach.Window on a
// warn profile), and nothing is opened after a no.
func TestWarnAsksBeforeOpeningAWindow(t *testing.T) {
	w := newAttachWorld(t, "auto", true)
	w.app.warn = true
	w.key("a")
	w.key("n")
	if len(w.windows) != 0 {
		t.Fatalf("a window opened after a no: %+v", w.windows)
	}
	w.key("a")
	w.key("y")
	if len(w.windows) != 1 {
		t.Fatalf("windows = %+v, want one after the yes", w.windows)
	}
}

// T on a held row asks before taking it back from its holder.
func TestWarnAsksBeforeTakingBack(t *testing.T) {
	w := newAttachWorld(t, "inline", false)
	w.app.warn = true
	desk := w.other("desk")
	if _, err := desk.Takeover(bg(t), w.task.ID, client.TakeoverRequest{}); err != nil {
		t.Fatal(err)
	}
	w.send(refreshMsg{})
	w.flush()
	w.key("T")
	if f := w.frame(); !strings.Contains(f, "On test: take it back from desk. Continue?") {
		t.Fatalf("the question:\n%s", f)
	}
	w.key("n")
	if f := w.footer(); !strings.Contains(f, "not taken back") {
		t.Errorf("footer = %q", f)
	}
	if h := w.srv.ActiveHold(w.task.ID); h == nil {
		t.Fatal("taken back after a no")
	}
	w.key("T")
	w.key("y")
	if h := w.srv.ActiveHold(w.task.ID); h != nil {
		t.Errorf("still held after a yes: %+v", h)
	}
	if st := w.status(); st != registry.TaskStatusAwaitingInput {
		t.Errorf("status = %s, want it handed back", st)
	}
}

// Reading asks nothing: opening a conversation, the filter, the help,
// moving.
func TestWarnReadingAsksNothing(t *testing.T) {
	h := loaded(t, 80, 24)
	h.app.warn = true
	for _, k := range []string{"j", "k", "tab", "?", "esc"} {
		h.key(k)
		if f := h.frame(); strings.Contains(f, "Continue?") {
			t.Errorf("%s asked:\n%s", k, f)
		}
	}
	if h.app.dialog != nil {
		t.Error("a dialog is open")
	}
}

// With no agent to attach to there is nothing to ask: the list says so.
func TestWarnNothingToAttachToAsksNothing(t *testing.T) {
	w := newAttachWorld(t, "inline", false)
	w.app.warn = true
	w.srv.SetTaskStatus(w.task.ID, registry.TaskStatusCompleted, nil)
	w.key("a")
	if f := w.frame(); strings.Contains(f, "Continue?") || !strings.Contains(w.footer(), "no agent to attach to") {
		t.Errorf("the screen:\n%s", f)
	}
}

// A question that comes up as an answer arrives never takes the place of
// one already on screen, whose answer the person is about to give (the
// review of #55): a's task lookup answering while T's take back is
// asked. The attach is dropped, and says why; the y goes to the take
// back.
func TestWarnAttachQuestionWaitsForTheOneOnScreen(t *testing.T) {
	for _, answer := range []string{"n", "y"} {
		w := newAttachWorld(t, "inline", false)
		w.app.warn = true
		w.ssh("touch " + w.file("ran"))
		desk := w.other("desk")
		if _, err := desk.Takeover(bg(t), w.task.ID, client.TakeoverRequest{}); err != nil {
			t.Fatal(err)
		}
		w.send(refreshMsg{})
		w.flush()

		w.send(keyPress("a")) // its task lookup's answer, held back
		lookup := w.harness.out
		w.harness.out = nil
		w.key("T")
		if f := w.frame(); !strings.Contains(f, "On test: take it back from desk. Continue?") {
			t.Fatalf("the take back's question:\n%s", f)
		}
		w.harness.out = lookup
		w.flush()
		f := w.frame()
		if !strings.Contains(f, "take it back from desk") || strings.Contains(f, "attach to the agent") {
			t.Fatalf("the attach's question took the take back's place:\n%s", f)
		}
		if footer := w.footer(); !strings.Contains(footer, "y continue") {
			t.Errorf("footer = %q, want the take back's question still asked", footer)
		}

		w.key(answer)
		held := w.srv.ActiveHold(w.task.ID) != nil
		if w.ran("ran") {
			t.Errorf("%s attached", answer)
		}
		switch answer {
		case "y":
			if held {
				t.Error("still held: the y didn't take it back")
			}
		case "n":
			if !held {
				t.Error("taken back after a no")
			}
			// Then, with no question up, why the attach didn't happen.
			if footer := w.footer(); !strings.Contains(footer, "not taken back; not attached: another question was up") {
				t.Errorf("footer = %q, want the no, then the attach dropped and why", footer)
			}
		}
	}
}

// Text to read that comes while a question is up waits behind it: the
// question keeps its place and its answer.
func TestWarnTextWaitsBehindAQuestion(t *testing.T) {
	w := newAttachWorld(t, "inline", false)
	w.app.warn = true
	answered := false
	w.app.show(&dialog{lines: []string{"take it?"}, yes: func() tea.Cmd { answered = true; return nil }, no: func() {}})
	w.app.show(&dialog{lines: []string{"something to read"}})
	if f := w.frame(); !strings.Contains(f, "take it?") || strings.Contains(f, "something to read") {
		t.Fatalf("screen:\n%s", f)
	}
	w.key("y")
	if !answered {
		t.Error("the y didn't answer the question")
	}
	if f := w.frame(); !strings.Contains(f, "something to read") {
		t.Errorf("the text didn't follow the question:\n%s", f)
	}
}

// Enter, bound to yes in the keymap, never answers a question yes: the
// question comes up as enter is pressed, and a second one must not
// confirm it (the review of #55). The yes is y, and the footer says so.
func TestWarnEnterNeverConfirms(t *testing.T) {
	keys, err := keymap.New(map[string][]string{"yes": {"enter"}})
	if err != nil {
		t.Fatal(err)
	}
	w := newAttachWorld(t, "inline", false)
	w.app.warn, w.app.keys = true, keys
	w.ssh("touch " + w.file("ran"))
	w.key("a")
	if footer := w.footer(); !strings.Contains(footer, "y continue") {
		t.Errorf("footer = %q, want y as the yes", footer)
	}
	w.key("enter")
	if w.ran("ran") || w.srv.ActiveHold(w.task.ID) != nil {
		t.Fatal("enter attached")
	}
	if footer := w.footer(); !strings.Contains(footer, "not attached") {
		t.Errorf("footer = %q", footer)
	}
	w.key("a")
	w.key("y")
	if !w.ran("ran") {
		t.Errorf("y didn't attach:\n%s", w.frame())
	}
}
