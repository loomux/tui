package ui

// Handing work between clients (the design's workflow 5): o opens the
// conversation on the web, T takes it back from the terminal driving it,
// and loomux open <id> starts on a conversation.

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/Loomux/tui/client"
	"github.com/Loomux/tui/config/keymap"
	"github.com/Loomux/tui/internal/browser"
	"github.com/Loomux/tui/ui/conversation"
)

// takeBackTimeout bounds a take back: the server detaches the holder's
// terminal before it answers.
const takeBackTimeout = 30 * time.Second

// browsedMsg is how opening a link in the browser went.
type browsedMsg struct {
	link string
	err  error
}

// takeBackMsg is a take back's answer: the releases, in order, until an
// error.
type takeBackMsg struct {
	who      string // the holder, as the row named it
	released []*client.Release
	err      error
}

// webLink is a conversation's page on the web.
func webLink(server, id string) string {
	return server + "/conversations/" + url.PathEscape(id)
}

// browse opens the conversation under the cursor in the browser.
func (a *App) browse() tea.Cmd {
	it, ok := a.home.current()
	if !ok {
		return nil
	}
	link, open := webLink(a.server, it.ConversationID), a.browseFn
	return func() tea.Msg { return browsedMsg{link, open(link)} }
}

// gotBrowsed says how it went, the link first, so a narrow footer cuts
// the words rather than the link to copy.
func (a *App) gotBrowsed(msg browsedMsg) {
	switch {
	case msg.err == nil:
		a.notice = msg.link + "  opened in the browser"
	case errors.Is(msg.err, browser.ErrNoBrowser):
		a.notice = msg.link + "  (no browser here: copy the link)"
	default:
		a.notice = msg.link + "  (couldn't open a browser: " + clean(msg.err.Error()) + ")"
	}
}

// openedMsg is the answer to fetching a conversation the newest page
// doesn't have, for loomux open.
type openedMsg struct {
	id   string
	conv *client.Conversation
	err  error
}

// openAtStart opens the conversation loomux open named, once the first
// list is in. A conversation outside the newest page is fetched
// directly (the design: loomux open <id> jumps straight to it), rather
// than reported as missing from the list.
func (a *App) openAtStart() tea.Cmd {
	id := a.opening
	a.opening = ""
	if a.home.selectID(id) {
		return a.openConversation()
	}
	api, parent := a.api, a.reqCtx
	a.work.Start()
	return func() tea.Msg {
		defer a.work.Done()
		ctx, cancel := context.WithTimeout(parent, requestTimeout)
		defer cancel()
		conv, err := api.Conversation(ctx, id, client.Page{Limit: 1})
		a.keep401(err)
		return openedMsg{id: id, conv: conv, err: err}
	}
}

// gotOpened opens the fetched conversation, or says on the list why it
// couldn't.
func (a *App) gotOpened(msg openedMsg) tea.Cmd {
	a.unshown.Said(msg.err) // handled here, whether it says it now or signs out with it
	if a.signOutOn401(msg.err) {
		return nil
	}
	if msg.err != nil {
		a.notice = fmt.Sprintf("couldn't open %q: %s", clean(msg.id), clean(msg.err.Error()))
		return nil
	}
	// The fetch can take a request's time: the user may have opened a
	// conversation, started an attach, typed a filter, opened the help
	// or signed out since. What they chose then wins; the fetch's answer
	// doesn't replace it.
	switch {
	case a.signedOut, a.dialog != nil:
		return nil
	case a.conv != nil:
		if a.conv.ID() != msg.id {
			a.notice = fmt.Sprintf("didn't open %q: another conversation is open", clean(msg.id))
		}
		return nil
	case a.starting != nil && !a.starting.cancelled:
		return nil // starting an attach already said so
	case a.screen == keymap.FilterScreen:
		// Opening would blur the input, and the keys still to come
		// would reach the conversation as its own (q quits there).
		a.notice = fmt.Sprintf("didn't open %q: a filter is being typed", clean(msg.id))
		return nil
	case a.screen != keymap.ListScreen:
		a.notice = fmt.Sprintf("didn't open %q: the help is open", clean(msg.id))
		return nil
	}
	a.unlisted, a.unlistedWS = msg.id, workspaceIDs(msg.conv)
	return a.openByID(msg.id, a.openedTitle(msg.conv))
}

// workspaceIDs are the workspaces a fetched conversation's tasks belong
// to, for naming it once the names come (nameConversation).
func workspaceIDs(conv *client.Conversation) []string {
	var out []string
	seen := map[string]bool{}
	for _, t := range conv.Tasks {
		if t.WorkspaceID != "" && !seen[t.WorkspaceID] {
			seen[t.WorkspaceID] = true
			out = append(out, t.WorkspaceID)
		}
	}
	return out
}

// openedTitle is the workspace's name for a conversation the list
// doesn't have, when the names have come.
func (a *App) openedTitle(conv *client.Conversation) string {
	for _, ws := range workspaceIDs(conv) {
		if name := a.names[ws]; name != "" {
			return name
		}
	}
	return ""
}

// isHeld reports whether a row is driven from a terminal: the server says
// who holds it (S6), or, from a server that doesn't, its status says it
// is taken over.
func isHeld(it item) bool {
	return it.HeldBy != nil || it.Status == client.TaskHumanTakeover
}

// takeBack takes the conversation under the cursor back from the
// terminal driving it: each of its held tasks is released without a hold
// id, which is the API's Take back. The server detaches the holder's
// terminal and hands the task back.
func (a *App) takeBack() tea.Cmd {
	it, ok := a.home.current()
	switch {
	case !ok:
		return nil
	case a.takingBack:
		a.notice = "taking it back…"
		return nil
	case !isHeld(it):
		a.notice = "nothing to take back: it isn't driven from a terminal"
		return nil
	}
	what := "take it back"
	if who := holderName(it.HeldBy); who != "" {
		what += " from " + who
	}
	return a.ask(what, func() { a.notice = "not taken back" }, func() tea.Cmd { return a.beginTakeBack(it) })
}

// beginTakeBack is takeBack once asked.
func (a *App) beginTakeBack(it item) tea.Cmd {
	if a.takingBack {
		a.notice = "taking it back…"
		return nil
	}
	a.takingBack = true
	a.notice = "taking it back…"
	api, id, who, parent := a.api, it.ConversationID, holderName(it.HeldBy), a.reqCtx
	a.work.Start()
	return func() tea.Msg {
		defer a.work.Done()
		ctx, cancel := context.WithTimeout(parent, takeBackTimeout)
		defer cancel()
		conv, err := api.Conversation(ctx, id, client.Page{Limit: 1})
		if err != nil {
			a.keep401(err)
			return takeBackMsg{who: who, err: err}
		}
		msg := takeBackMsg{who: who}
		for _, t := range conversation.HeldTasks(conv.Tasks) {
			r, err := api.Release(ctx, t.ID, "")
			if err != nil {
				a.keep401(err)
				msg.err = err
				break
			}
			msg.released = append(msg.released, r)
		}
		return msg
	}
}

// gotTakeBack says how the take back went and polls the list at once.
func (a *App) gotTakeBack(msg takeBackMsg) tea.Cmd {
	a.unshown.Said(msg.err) // handled here, whether it says it now or signs out with it
	a.takingBack = false
	if a.signOutOn401(msg.err) {
		return nil
	}
	switch {
	case msg.err != nil:
		a.notice = "couldn't take it back: " + clean(msg.err.Error())
	case len(msg.released) == 0:
		a.notice = "nothing to take back: it has been given back already"
	default:
		last := msg.released[len(msg.released)-1]
		who := msg.who
		if last.Hold != nil {
			if n := holderName(&client.Holder{ClientKind: last.Hold.ClientKind, ClientLabel: last.Hold.ClientLabel}); n != "" {
				who = n
			}
		}
		a.notice = "took it back"
		if who != "" {
			a.notice += " from " + who
		}
		_, words := status(client.ConversationSummary{Status: last.Status})
		if n := len(msg.released); n > 1 {
			a.notice += fmt.Sprintf(": %d tasks, the last %s", n, words)
		} else {
			a.notice += ": the task is " + words
		}
	}
	if a.signedOut {
		return nil
	}
	return a.poll()
}

// heldSince is when a hold began, in now's time zone: the time today,
// the date and time before.
func heldSince(since, now time.Time) string {
	if since.IsZero() {
		return ""
	}
	since = since.In(now.Location())
	if y, m, d := since.Date(); y == now.Year() && m == now.Month() && d == now.Day() {
		return "since " + since.Format("15:04")
	}
	return "since " + since.Format("Jan 2 15:04")
}

// takeBackHint is the footer's lead on a held row: the key, from whom,
// and since when.
func (a *App) takeBackHint(it item) string {
	k := a.firstKey(keymap.TakeBack)
	if k == "" {
		return ""
	}
	hint := bold.Render(k) + " take back"
	if it.HeldBy == nil {
		return hint
	}
	if who := holderName(it.HeldBy); who != "" {
		hint += " from " + who
	}
	if s := heldSince(it.HeldBy.Since, a.now()); s != "" {
		hint += " (" + s + ")"
	}
	return hint
}
