package ui

// Starting a conversation from the list (n), and the keys that quit.

import (
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

func (f *fakeAPI) sent() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, m := range f.sends {
		out = append(out, m.ConversationID+"|"+m.WorkspaceHint+"|"+m.Message)
	}
	return out
}

func quits(out []tea.Msg) bool {
	return slices.ContainsFunc(out, func(m tea.Msg) bool { _, ok := m.(tea.QuitMsg); return ok })
}

// n opens a new conversation on its composer. Its first message goes
// with no conversation, and the screen is then the server's new one.
func TestNewConversationFromTheList(t *testing.T) {
	h := handoff(t, openable(), Options{})
	h.key("n")
	if f := h.frame(); !strings.Contains(f, "loomux · test · new conversation") || !strings.Contains(f, "A new conversation") {
		t.Fatalf("n didn't open a new conversation:\n%s", f)
	}
	if got := h.api.asked(); len(got) != 0 {
		t.Errorf("a new conversation fetched %q", got)
	}
	h.typed("start the release")
	h.key("enter")
	if got := h.api.sent(); !slices.Equal(got, []string{"||start the release"}) {
		t.Errorf("sent %q, want the message with no conversation and no hint", got)
	}
	if h.app.conv == nil || h.app.conv.ID() != "conv-new" {
		t.Fatalf("the screen isn't the new conversation's")
	}
	if got := h.api.asked(); !slices.Contains(got, "conv-new") {
		t.Errorf("fetched %q, want conv-new", got)
	}
	if f := h.frame(); !strings.Contains(f, "start the release") {
		t.Errorf("the message isn't shown:\n%s", f)
	}
	// esc stops writing, esc again is back to the list.
	h.key("esc", "esc")
	h.wantList()
}

// Started with the list's filter kept on a workspace's name, the first
// message names that workspace to the router. A filter that isn't a
// workspace's name sends no hint.
func TestNewConversationHintsTheFilteredWorkspace(t *testing.T) {
	h := handoff(t, openable(), Options{})
	h.key("/")
	h.typed("Notes")
	h.key("enter", "n")
	if l := h.lines()[0]; !strings.Contains(l, "new conversation in notes") {
		t.Errorf("header %q", l)
	}
	h.typed("tidy up")
	h.key("enter")
	if got := h.api.sent(); !slices.Equal(got, []string{"|" + wsNotes + "|tidy up"}) {
		t.Errorf("sent %q, want the notes workspace as the hint", got)
	}

	h = handoff(t, openable(), Options{})
	h.key("/")
	h.typed("note")
	h.key("enter", "n")
	h.typed("tidy up")
	h.key("enter")
	if got := h.api.sent(); !slices.Equal(got, []string{"||tidy up"}) {
		t.Errorf("sent %q, want no hint", got)
	}
}

// A paste goes into the composer.
func TestPasteReachesTheComposer(t *testing.T) {
	h := handoff(t, openable(), Options{})
	h.key("n")
	h.send(tea.PasteMsg{Content: "pasted\ntext"})
	h.key("enter")
	if got := h.api.sent(); !slices.Equal(got, []string{"||pasted\ntext"}) {
		t.Errorf("sent %q", got)
	}
}

// ctrl+c quits on the list and its help, as q does. On a conversation
// it is cancel's: with no turn in flight it says so, and quits nothing.
func TestCtrlCQuitsTheListAndItsHelp(t *testing.T) {
	for _, keys := range [][]string{{"ctrl+c"}, {"?", "ctrl+c"}} {
		h := loaded(t, 80, 24)
		for _, k := range keys {
			h.send(keyPress(k))
		}
		if !quits(h.out) {
			t.Errorf("%v didn't quit: %v", keys, h.out)
		}
	}

	h := handoff(t, openable(), Options{})
	h.key("enter")
	h.send(keyPress("ctrl+c"))
	if quits(h.out) {
		t.Error("ctrl+c on a conversation quit")
	}
	h.flush()
	if f := h.frame(); !strings.Contains(f, "no turn in flight to cancel (q quits)") {
		t.Errorf("ctrl+c on a conversation:\n%s", f)
	}
}
