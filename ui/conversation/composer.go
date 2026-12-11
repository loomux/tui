package conversation

// The composer (the design's "Chat with a live stream", decided 1): a
// multi-line message under the transcript, sent with enter, a new line
// with alt+enter. Sending is POST /dispatch, asynchronous, with an
// Idempotency-Key made for the message and kept while it is the
// composer's: a send that may not have arrived is sent again with the
// same key, so it never lands twice. A conversation with a turn in
// flight answers conversation_busy, which puts that turn in view instead
// of an error. The turn in flight can be cancelled, after a yes, and T
// takes the conversation's tasks back from the terminal driving them.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"charm.land/bubbles/v2/textarea"
	tea "charm.land/bubbletea/v2"

	"github.com/Loomux/tui/client"
	"github.com/Loomux/tui/config/keymap"
)

const (
	// sendTimeout ends a send that never answers. The client sends it
	// again itself, with the same key, while it may not have arrived.
	sendTimeout = 30 * time.Second
	// actionTimeout bounds a cancel and a take back (whose server
	// detaches the holder's terminal before it answers).
	actionTimeout = 30 * time.Second
	// maxComposerRows is the most lines the composer shows of a message.
	maxComposerRows = 5
)

// composer is the screen's message box and what its sends, cancels and
// take backs have in flight.
type composer struct {
	draft     textarea.Model
	composing bool // keys go to the draft
	// composerShown says the window has room for it.
	composerShown bool
	// hint is the workspace a new conversation was started from, sent
	// with its first message.
	wsHint string

	// last is the request last sent: while the draft is its message, a
	// send sends it again as it was, key and all, so a send that may
	// have landed lands once. A send that succeeds, or one the server
	// says used its key for something else, ends it.
	last *client.SendRequest
	// lastAnswer is the same for a card's answer (cards.go), while it is
	// the card shown.
	lastAnswer *answer
	// textPending is set while the composer's last message may have
	// arrived (no answer came): the dispatches known when it was sent.
	// The cards take no answer meanwhile (cards.go).
	textPending map[string]bool
	// lastKnown is the dispatches known when last was first sent: what
	// textPending is set to.
	lastKnown map[string]bool
	sending   bool
	// sendErr is why the last send failed, and busyNote that it found a
	// turn in flight; both until the next send.
	sendErr  error
	busyNote string
	// sendLines are sendErr or busyNote as drawn.
	sendLines []string

	// asking is a warn profile's question before an action, while it
	// waits for a yes.
	asking *question
	// confirming is the turn whose cancel waits for a yes; cancelling
	// says a cancel is in flight, and takingBack a take back.
	confirming string
	cancelling bool
	takingBack bool
}

func newComposer(hint string) composer {
	t := textarea.New()
	t.ShowLineNumbers = false
	t.Prompt = "> "
	t.MaxContentHeight = 10000 // the server, not the box, limits a message's size
	// The terminal's own colours, as the rest of the screen, and a cursor
	// that doesn't blink: a blink is a timer the screen would have to
	// pass on, for nothing.
	t.SetStyles(textarea.Styles{
		Focused: textarea.StyleState{Placeholder: faint, Prompt: strong, Selection: reverse},
		Blurred: textarea.StyleState{Placeholder: faint, Prompt: faint, Text: faint, Selection: reverse},
		Cursor:  textarea.CursorStyle{Shape: tea.CursorBlock},
	})
	t.SetHeight(1)
	return composer{draft: t, wsHint: hint}
}

// Messages the composer sends the screen.
type (
	// sentMsg is a send's answer. answerKey is the key that sent a
	// card's answer (cards.go), and empty for the composer's message.
	sentMsg struct {
		inst      uint64
		req       client.SendRequest
		d         *client.Dispatch
		err       error
		answerKey string
	}
	// cancelMsg is a cancel's answer.
	cancelMsg struct {
		inst uint64
		err  error
	}
	// takenBackMsg is a take back's answer: the releases, in order,
	// until an error.
	takenBackMsg struct {
		inst     uint64
		released []*client.Release
		err      error
	}
)

// compose puts the keys in the composer: not once signed out, when the
// server takes nothing more from this token.
func (m *Model) compose() tea.Cmd {
	if m.signedOut {
		return nil
	}
	m.composing = true
	m.updateComposer()
	m.render()
	return m.draft.Focus()
}

// updateComposer sets the composer's placeholder from the keymap: what
// writes a message, and while writing, what sends one.
func (m *Model) updateComposer() {
	if m.composing {
		m.draft.Placeholder = fmt.Sprintf("%s sends, %s adds a line, %s stops writing",
			m.keyOn(keymap.ComposerScreen, keymap.Send), m.keyOn(keymap.ComposerScreen, keymap.Newline), m.keyOn(keymap.ComposerScreen, keymap.Back))
	} else {
		m.draft.Placeholder = first(m.keys, keymap.Compose) + " writes a message"
	}
}

func (m *Model) onComposerKey(msg tea.KeyPressMsg) tea.Cmd {
	if action, _, ok := m.keys.Lookup(keymap.ComposerScreen, msg.String()); ok {
		switch action {
		case keymap.Send:
			return m.submit()
		case keymap.Newline:
			m.draft.InsertString("\n")
			m.render()
			return nil
		case keymap.Cancel:
			m.askCancel()
			return nil
		case keymap.Back:
			m.composing = false
			m.draft.Blur()
			m.updateComposer()
			m.render()
			return nil
		}
	}
	var cmd tea.Cmd
	m.draft, cmd = m.draft.Update(msg)
	m.render()
	return cmd
}

// onPaste puts pasted text in the draft while writing.
func (m *Model) onPaste(msg tea.PasteMsg) tea.Cmd {
	if !m.composing || m.confirming != "" || m.asking != nil {
		return nil
	}
	var cmd tea.Cmd
	m.draft, cmd = m.draft.Update(msg)
	m.render()
	return cmd
}

// submit sends the draft. The same message as the last send goes again
// as that send went: its key, and its conversation (none for a new
// conversation's first message, as the server asks of a retry).
func (m *Model) submit() tea.Cmd { return m.submitAsked(false) }

// submitAsked is submit; asked says a warn profile's question was
// answered yes, so it doesn't ask again. Every check runs again after
// the yes: the conversation may have moved on while it was asked.
func (m *Model) submitAsked(asked bool) tea.Cmd {
	// The message goes as typed: whitespace only decides whether there is
	// one (an indented snippet keeps its first line's indentation).
	text := m.draft.Value()
	switch {
	case strings.TrimSpace(text) == "":
		return nil
	case m.sending:
		m.notice = "sending…"
		return nil
	}
	// A yes to the offer the last turn ended on carries its id, shown or
	// not, waiting or not: one the server no longer waits on, or a newer
	// one, runs nothing, and the yes isn't taken as a request.
	var confirms string
	if o, ok := m.st.lastOffer(); ok && confirmsOffer(text, o) {
		confirms = o.ID
	}
	if m.st.promptAwaited() {
		// The message would answer a prompt not on screen yet.
		m.notice = "the agent is at a new prompt: answer once it shows"
		return nil
	}
	if c := m.st.card(m.now()); c.kind != noCard {
		// A card's answer that may have arrived: this message would be
		// the prompt's next answer beside it.
		if l := m.pendingAnswer(); l != nil && l.card == c.id() {
			m.notice = l.uncertainNote()
			return nil
		}
		// Any message answers a prompt, and a yes an offer: nothing is
		// answered unseen.
		if (c.kind == attentionCard || (c.kind == offerCard && confirms == c.offer.ID)) && (len(m.cardShown) == 0 || !m.cardWhole) {
			m.notice = "the window is too short to show what it asks: make it taller to answer"
			return nil
		}
	}
	if m.warn && !asked {
		return m.ask("send this message", "not sent", func() tea.Cmd { return m.submitAsked(true) })
	}
	m.textPending = nil
	var req client.SendRequest
	if m.last != nil && m.last.Message == text && m.last.ConfirmationID == confirms {
		req = *m.last
	} else {
		req = client.SendRequest{ConversationID: m.id, Message: text, ConfirmationID: confirms, IdempotencyKey: client.NewIdempotencyKey()}
		// Taken now, not when an answer fails to come: the message's own
		// dispatch can be heard of on the stream before then.
		m.lastKnown = m.st.dispatchIDs()
		if m.id == "" {
			req.WorkspaceHint = m.wsHint
		}
		m.last = &req
	}
	m.sending, m.sendErr, m.busyNote = true, nil, ""
	m.render()
	parent, api, inst := m.ctx, m.api, m.inst
	m.work.Start()
	return func() tea.Msg {
		defer m.work.Done()
		ctx, cancel := context.WithTimeout(parent, sendTimeout)
		defer cancel()
		d, err := api.Send(ctx, req)
		m.keep401(err)
		return sentMsg{inst: inst, req: req, d: d, err: err}
	}
}

func (m *Model) onSent(msg sentMsg) tea.Cmd {
	m.unshown.Said(msg.err) // taken here, whether it says it now or signs out with it
	m.sending = false
	if client.Unauthorized(msg.err) {
		return m.signOut(msg.err)
	}
	if msg.answerKey != "" {
		return m.onAnswered(msg)
	}
	var busyErr *client.Error
	switch {
	case msg.err == nil:
		m.last = nil
		m.textPending = nil
		// Cleared only if it still holds exactly what was sent: an edit made
		// while the send was in flight, whitespace included, is kept.
		if m.draft.Value() == msg.req.Message {
			m.draft.Reset()
		}
		m.follow = true
		var start tea.Cmd
		if m.id == "" {
			// The server has made the conversation: from now on this is
			// its screen.
			m.id, m.wsHint = msg.d.ConversationID, ""
			start = m.start()
		}
		m.st.sent(*msg.d)
		m.render()
		if start != nil {
			return start
		}
		return m.fetch()
	case client.Is(msg.err, client.CodeConversationBusy) && errors.As(msg.err, &busyErr):
		// Not an error: the turn already in flight is what to look at.
		// The message stays in the composer, to send once it ends.
		m.st.inView(busyErr.DispatchID)
		m.follow = true
		cancelKey := m.keyOn(keymap.ConversationScreen, keymap.Cancel)
		if m.composing {
			cancelKey = m.keyOn(keymap.ComposerScreen, keymap.Cancel)
		}
		m.busyNote = "not sent: a turn is in flight (" + cancelKey + " cancels it); send again once it ends"
		m.render()
		return m.fetch()
	case client.Is(msg.err, client.CodeIdempotencyConflict):
		// The key went with another message: the next send makes a new
		// one.
		m.last = nil
		m.sendErr = fmt.Errorf("not sent: %s; sending again uses a new key", clean(msg.err.Error()))
	case definite(msg.err):
		m.sendErr = fmt.Errorf("not sent: %s", clean(msg.err.Error()))
	default:
		// It may have arrived: sent again, it goes with the same key,
		// so the server runs it once.
		m.textPending = m.lastKnown
		m.sendErr = fmt.Errorf("maybe not sent: %s; %s sends it again, and it can't land twice",
			clean(msg.err.Error()), m.keyOn(keymap.ComposerScreen, keymap.Send))
	}
	m.render()
	return nil
}

// definite reports whether a send's error is the server's refusal, so
// nothing was sent: an API error under 500. Anything else (no answer, a
// 5xx, a proxy's page) may have come after the message arrived.
func definite(err error) bool {
	var e *client.Error
	return errors.As(err, &e) && e.Status < http.StatusInternalServerError
}

// askCancel asks for a yes before cancelling the turn in flight.
func (m *Model) askCancel() {
	d, ok := m.st.inFlight()
	switch {
	case !ok:
		m.notice = "no turn in flight to cancel"
		if k := first(m.keys, keymap.Quit); k != "" && !m.composing {
			m.notice += " (" + k + " quits)"
		}
	case m.cancelling:
		m.notice = "cancelling the turn…"
	default:
		m.confirming = d.DispatchID
	}
	m.render()
}

// question is a warn profile's question before an action (the design's
// "Production profile"): what the action does, what to say on a no, and
// the action.
type question struct {
	what, no string
	yes      func() tea.Cmd
}

// ask runs do at once on a profile without warn. On a warn profile it
// asks first, in the footer: "on prod: send this message. Continue?".
// The yes key runs do; any other key is a no.
func (m *Model) ask(what, no string, do func() tea.Cmd) tea.Cmd {
	if !m.warn {
		return do()
	}
	m.asking = &question{what: what, no: no, yes: do}
	m.render()
	return nil
}

// onAskKey answers a warn profile's question.
func (m *Model) onAskKey(msg tea.KeyPressMsg) tea.Cmd {
	q := m.asking
	m.asking = nil
	if Confirms(m.keys, msg.String()) {
		return q.yes()
	}
	m.notice = q.no
	m.render()
	return nil
}

// onConfirmKey answers the cancel's question: the yes key cancels, any
// other key doesn't.
func (m *Model) onConfirmKey(msg tea.KeyPressMsg) tea.Cmd {
	id := m.confirming
	m.confirming = ""
	if Confirms(m.keys, msg.String()) {
		return m.cancelTurn(id)
	}
	m.notice = "not cancelled"
	m.render()
	return nil
}

// cancelTurn is POST /dispatches/{id}/cancel. The turn ends failed (its
// class cancelled), which the stream reports.
func (m *Model) cancelTurn(id string) tea.Cmd {
	m.cancelling = true
	m.notice = "cancelling the turn…"
	m.render()
	parent, api, inst := m.ctx, m.api, m.inst
	m.work.Start()
	return func() tea.Msg {
		defer m.work.Done()
		ctx, cancel := context.WithTimeout(parent, actionTimeout)
		defer cancel()
		_, err := api.CancelDispatch(ctx, id)
		m.keep401(err)
		return cancelMsg{inst: inst, err: err}
	}
}

func (m *Model) onCancelled(msg cancelMsg) tea.Cmd {
	m.unshown.Said(msg.err) // taken here, whether it says it now or signs out with it
	m.cancelling = false
	if client.Unauthorized(msg.err) {
		return m.signOut(msg.err)
	}
	switch {
	case msg.err == nil:
		m.notice = "cancelled: the turn is stopping"
	case client.Is(msg.err, client.CodeConflict):
		m.notice = "nothing to cancel: the turn has ended"
	case client.Is(msg.err, client.CodeNotFound):
		m.notice = "nothing to cancel: the server doesn't know the turn"
	default:
		m.notice = "couldn't cancel the turn: " + clean(msg.err.Error())
	}
	m.render()
	// The stream says how the turn ended; a fetch says it too while the
	// stream is down.
	return m.fetch()
}

// takeBack takes the conversation back from the terminal driving it:
// each of its held tasks is released without a hold id, the API's Take
// back. The server detaches the holder's terminal and hands the task
// back.
func (m *Model) takeBack() tea.Cmd { return m.takeBackAsked(false) }

// takeBackAsked is takeBack; asked says a warn profile's question was
// answered yes. It asks only when there is something to take back, and
// looks again after the yes.
func (m *Model) takeBackAsked(asked bool) tea.Cmd {
	tasks := HeldTasks(m.st.tasks)
	switch {
	case m.takingBack:
		m.notice = "taking it back…"
		return nil
	case len(tasks) == 0:
		m.notice = "nothing to take back: it isn't driven from a terminal"
		return nil
	case m.warn && !asked:
		return m.ask("take it back from the terminal driving it", "not taken back", func() tea.Cmd { return m.takeBackAsked(true) })
	}
	m.takingBack = true
	m.notice = "taking it back…"
	parent, api, inst := m.ctx, m.api, m.inst
	m.work.Start()
	return func() tea.Msg {
		defer m.work.Done()
		ctx, cancel := context.WithTimeout(parent, actionTimeout)
		defer cancel()
		msg := takenBackMsg{inst: inst}
		for _, t := range tasks {
			r, err := api.Release(ctx, t.ID, "")
			if err != nil {
				m.keep401(err)
				msg.err = err
				break
			}
			msg.released = append(msg.released, r)
		}
		return msg
	}
}

func (m *Model) onTakenBack(msg takenBackMsg) tea.Cmd {
	m.unshown.Said(msg.err) // taken here, whether it says it now or signs out with it
	m.takingBack = false
	if client.Unauthorized(msg.err) {
		return m.signOut(msg.err)
	}
	switch {
	case msg.err != nil:
		m.notice = "couldn't take it back: " + clean(msg.err.Error())
	default:
		last := msg.released[len(msg.released)-1]
		m.notice = "took it back: the task is " + strings.ReplaceAll(line(last.Status), "_", " ")
		if n := len(msg.released); n > 1 {
			m.notice = fmt.Sprintf("took it back: %d tasks, the last %s", n, strings.ReplaceAll(line(last.Status), "_", " "))
		}
	}
	m.render()
	return m.fetch()
}

// HeldTasks are the tasks a take back releases: those with a drive hold,
// or, from a server that sends no holds (before S6), those in
// human_takeover. A watch hold isn't taken back.
func HeldTasks(tasks []client.Task) []client.Task {
	var out []client.Task
	holds := false
	for _, t := range tasks {
		if t.Hold != nil {
			holds = true
			if t.Hold.Mode != client.ModeWatch {
				out = append(out, t)
			}
		}
	}
	if holds {
		return out
	}
	for _, t := range tasks {
		if t.Status == client.TaskHumanTakeover {
			out = append(out, t)
		}
	}
	return out
}

// signedOutComposer stops what the composer had going.
func (m *Model) signedOutComposer() {
	m.sending, m.cancelling, m.takingBack, m.confirming, m.asking = false, false, false, "", nil
	m.composing = false
	m.draft.Blur()
}

// first is an action's first key, or "" when it has none.
// Asking reports whether the screen has a question up (a warn
// profile's, or the cancel's): the next key is its answer, so nothing
// else may put a question over it.
func (m *Model) Asking() bool { return m.asking != nil || m.confirming != "" }

// ConfirmKeys are the keys that answer yes to a question (send this?
// attach? take it over? cancel the turn?): the keymap's yes keys that are
// one printable character. A key that also sends, ends or goes on with
// typing (enter, space, tab, a ctrl or alt chord) never is, whatever the
// keymap binds: the question comes up as enter is pressed, and a second
// enter, or the next key typed, must not answer it yes. With no such key
// bound, it is y.
func ConfirmKeys(keys *keymap.Map) []string {
	var out []string
	for _, k := range keys.Keys(keymap.Yes) {
		if r, n := utf8.DecodeRuneInString(k); n == len(k) && r != utf8.RuneError && unicode.IsPrint(r) && !unicode.IsSpace(r) {
			out = append(out, k)
		}
	}
	if len(out) == 0 {
		return []string{"y"}
	}
	return out
}

// Confirms reports whether key answers a question yes (ConfirmKeys).
func Confirms(keys *keymap.Map, key string) bool {
	return slices.Contains(ConfirmKeys(keys), key)
}

func first(keys *keymap.Map, a keymap.Action) string {
	if k := keys.Keys(a); len(k) > 0 {
		return k[0]
	}
	return ""
}
