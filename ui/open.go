package ui

// The conversation opened over the list (package conversation): enter,
// or loomux open, opens it, and back returns to the list. The list goes
// on behind it: its polls, and whatever an action of its own has still
// to answer.

import (
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/Loomux/tui/config/keymap"
	"github.com/Loomux/tui/ui/conversation"
)

// openConversation opens the conversation under the cursor, for enter
// and loomux open.
func (a *App) openConversation() tea.Cmd {
	it, ok := a.home.current()
	switch {
	case !ok || a.signedOut:
		return nil // signed out, the rows aren't shown
	case a.starting != nil && !a.starting.cancelled:
		// It is about to take the terminal, or to ask a question.
		a.notice = "attaching…"
		return nil
	}
	return a.openByID(it.ConversationID, it.workspace)
}

// openByID opens conversation id over the list, named title: loomux open
// may name one the newest page doesn't have (handoff.go fetches it
// first), and the screen fetches it too.
func (a *App) openByID(id, title string) tea.Cmd {
	// The filter's input or the help, opened before the list came in,
	// doesn't wait under the conversation.
	a.filter.Blur()
	a.screen = keymap.ListScreen
	a.convID = id
	a.conv = conversation.New(conversation.Options{
		Client: a.api, ID: id, Profile: a.profile, Title: title,
		Keys: a.keys, Width: a.width, Height: a.conversationHeight(), Now: a.now,
		Work: &a.work, Unshown: &a.unshown,
	})
	return a.conv.Init()
}

// updateConversation gives the open conversation a message.
func (a *App) updateConversation(msg tea.Msg) tea.Cmd {
	if a.conv == nil {
		return nil
	}
	_, cmd := a.conv.Update(msg)
	return cmd
}

// leaveConversation is back: the list again, polled at once (the design:
// "right after any action").
func (a *App) leaveConversation() tea.Cmd {
	if a.conv == nil {
		return nil // a 401 closed it first
	}
	a.closeConversation()
	return Refresh
}

func (a *App) closeConversation() {
	if a.conv != nil {
		a.conv.Close()
		a.conv = nil
	}
}

// nameConversation puts the open conversation's workspace in its header,
// once it is known: loomux open may open one before the names have come,
// and a conversation may get its workspace while it is open.
func (a *App) nameConversation() {
	if a.conv == nil {
		return
	}
	for _, it := range a.home.items {
		if it.ConversationID == a.convID {
			a.conv.SetTitle(it.workspace)
			return
		}
	}
	// loomux open's conversation is outside the list: its workspaces are
	// the ones the fetch saw (handoff.go).
	if a.convID == a.unlisted {
		for _, ws := range a.unlistedWS {
			if name := a.names[ws]; name != "" {
				a.conv.SetTitle(name)
				return
			}
		}
	}
}

// conversationHeight is the conversation's window: the terminal's, less
// the API warning's line when there is one, which conversationView draws
// under its header.
func (a *App) conversationHeight() int {
	h := a.height
	if a.apiWarning != "" {
		h--
	}
	return h
}

// conversationView is the open conversation's window, the API warning
// under its header when the server speaks another version, and the
// list's notice, when there is one, in its footer's place.
func (a *App) conversationView() string {
	view := a.conv.View()
	if view == "" {
		return view
	}
	lines := strings.Split(view, "\n")
	if w := a.warningLine(); w != "" && len(lines) > 1 {
		lines = append(lines[:1], append([]string{w}, lines[1:]...)...)
	}
	if a.notice != "" {
		lines[len(lines)-1] = fit(" "+a.notice, a.width)
	}
	return strings.Join(lines, "\n")
}
