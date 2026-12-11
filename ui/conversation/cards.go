package conversation

// The cards (the design's "Answering a blocked prompt or an offer"): what
// the conversation waits on the user for, drawn under the transcript with
// the keys that answer it.
//
//   - An attention card: an agent stopped at a permission, question or
//     trust prompt (a needs_attention task). Each key sends the message
//     the server reads deterministically as the answer: an option's
//     number, "yes", "no", or the user's own words. The terminal never
//     chooses keys for the agent itself.
//   - An offer card: the router's offer awaiting a yes (a pending
//     confirmation). y and n send "yes" and "no" with its id, so a stale
//     one is refused by the server rather than taken for a new request.
//   - A failed-task card: an agent the server failed at a sign-in screen,
//     a usage limit or an API error (login_required, agent_rate_limited,
//     agent_api_error), its pane kept. Signing in or waiting out the limit
//     is the user's to do in the pane, so its action is attach.
//
// An answer is a message like the composer's: POST /dispatch with an
// Idempotency-Key of its own, kept while the same answer may not have
// arrived, so pressing the key again sends it once.

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/Loomux/tui/attach"
	"github.com/Loomux/tui/client"
	"github.com/Loomux/tui/config/keymap"
)

// The attention kinds that become a card. The server fails the task
// instead for a sign-in screen, a usage limit and an API error.
var promptKinds = map[string]bool{"permission": true, "question": true, "trust": true}

const (
	// maxCardText is the most lines a failed-task card gives the pane's
	// output: it takes no answer, so nothing is hidden
	// from a decision.
	maxCardText = 4
	// confirmationPending is an offer's status while it waits for a yes.
	confirmationPending = "pending"
)

// AttachMsg asks the root to attach to the conversation's agent: the
// attach key on the conversation, a failed-task card's action among
// them. The root attaches as it does from the list.
type AttachMsg struct {
	ConversationID string
	// WorkspaceID is the workspace of the task attaching would choose,
	// when the screen knows it: the root names a tmux window after it.
	WorkspaceID string
	// Watch asks to watch it read-only instead: the watch key.
	Watch bool
}

type cardKind int

const (
	noCard cardKind = iota
	attentionCard
	offerCard
	failedCard
)

// card is what the conversation waits on the user for.
type card struct {
	kind  cardKind
	task  client.Task         // attentionCard, failedCard
	offer client.Confirmation // offerCard
}

// id names the card an answer is for: a prompt by its task and what it
// asks (not its updated_at, which moves while the same prompt waits), an
// offer by its id. Two cards with one id are the same question.
func (c card) id() string {
	switch c.kind {
	case attentionCard:
		a := c.task.Attention
		parts := []string{"prompt", c.task.ID, a.Kind, a.Title, a.Detail, a.Question}
		for _, o := range a.Options {
			parts = append(parts, o.Label)
		}
		return strings.Join(parts, "\x00")
	case offerCard:
		return "offer\x00" + c.offer.ID
	}
	return ""
}

// card is the card the conversation shows at now, as the server would
// read the next message: none while a turn is in flight (the message in
// flight is the answer); an agent's prompt before an offer, since the
// server gives the prompt the next message first; an offer while it is
// the newest, pending and not expired; and a failed task while it is the
// last thing that happened.
func (s *state) card(now time.Time) card {
	if _, ok := s.inFlight(); ok {
		return card{}
	}
	var prompt *client.Task
	for i := range s.tasks {
		t := &s.tasks[i]
		if t.Status == client.TaskNeedsAttention && (prompt == nil || t.UpdatedAt.After(prompt.UpdatedAt)) {
			prompt = t
		}
	}
	if prompt != nil {
		// The next message is its answer. A prompt not yet fetched, or of
		// a kind that isn't a card, has no keys to answer it.
		if prompt.Attention != nil && promptKinds[prompt.Attention.Kind] {
			return card{kind: attentionCard, task: *prompt}
		}
		return card{}
	}
	if c, ok := s.newestOffer(); ok && c.Status == confirmationPending && now.Before(c.ExpiresAt) &&
		!s.sentSince(c.CreatedAt) {
		return card{kind: offerCard, offer: c}
	}
	var last *client.Task
	for i := range s.tasks {
		if t := &s.tasks[i]; last == nil || t.UpdatedAt.After(last.UpdatedAt) {
			last = t
		}
	}
	if last != nil && last.Status == client.TaskFailed && client.PaneKept(last.ErrorClass) && !s.sentSince(last.UpdatedAt) {
		return card{kind: failedCard, task: *last}
	}
	return card{}
}

// newestOffer is the conversation's newest offer: only it can be waiting,
// as the server keeps one offer a conversation and any message ends it.
func (s *state) newestOffer() (client.Confirmation, bool) {
	var newest *client.Confirmation
	for i := range s.confirmations {
		if c := &s.confirmations[i]; newest == nil || !c.CreatedAt.Before(newest.CreatedAt) {
			newest = c
		}
	}
	if newest == nil {
		return client.Confirmation{}, false
	}
	return *newest, true
}

// sentSince reports whether a message was sent after t: a dispatch made
// later, or one heard of on the stream whose time isn't known yet.
func (s *state) sentSince(t time.Time) bool {
	for _, d := range s.dispatches {
		if d.CreatedAt.IsZero() || d.CreatedAt.After(t) {
			return true
		}
	}
	return false
}

// cardLines is the card as drawn, at most limit lines: its first line,
// its text and a prompt's options, then its keys. A prompt or an offer
// cut by the window says so and takes no answer (cardWhole): nothing is
// answered unseen, not a command an offer would run nor an option.
func (m *Model) cardLines(c card, limit int) []string {
	if c.kind == noCard || limit < 2 {
		return nil
	}
	var head, body, options []string
	switch c.kind {
	case attentionCard:
		head, body, options = m.attentionLines(c.task)
	case offerCard:
		head, body = m.offerLines(c.offer)
	case failedCard:
		head, body = m.failedLines(c.task)
	}
	// Every line is wrapped to the width, so what is counted here is what
	// is on screen.
	body = append(body, options...)
	m.cardWhole = true
	keys := m.keyLines(c)
	if len(head)+len(body)+len(keys) > limit {
		// Cut: its keys say so, in fewer lines.
		m.cardWhole = false
		keys = m.keyLines(c)
	}
	room := max(limit-len(head)-len(keys), 0)
	if !m.cardWhole {
		head = head[:min(len(head), limit-len(keys))]
		body = append(body[:max(min(len(body), room)-1, 0)], bodyIndent+faint.Render("… more than fits: a taller window shows it all"))[:min(room, len(body)+1)]
	}
	lines := append(append(head, body...), keys...)
	return lines[:min(len(lines), limit)]
}

// headLines is a card's first line, text in style and a faint note after
// it, wrapped when the window is too narrow for one line.
func (m *Model) headLines(style lipgloss.Style, text, note string) []string {
	if note != "" {
		note = "  (" + note + ")"
	}
	if ansi.StringWidth(" "+text+note) <= m.width {
		return []string{" " + style.Render(text) + faint.Render(note)}
	}
	return paint(style, indent(" ", wrap(text+note, m.width-1)))
}

// keyLines are the card's keys, wrapped to the width.
func (m *Model) keyLines(c card) []string {
	var lines []string
	cur := ""
	for _, k := range m.cardKeys(c) {
		switch {
		case cur == "":
			cur = " " + k
		case ansi.StringWidth(cur+"  "+k) <= m.width:
			cur += "  " + k
		default:
			lines = append(lines, cur)
			cur = " " + k
		}
	}
	return append(lines, cur)
}

// cardText is text in a card, wrapped under its first line, at most max
// lines with an ellipsis for the rest; all of it when max is 0.
func (m *Model) cardText(text string, max int) []string {
	text = strings.TrimRight(clean(text), "\n ")
	if text == "" {
		return nil
	}
	lines := indent(bodyIndent, wrap(text, m.width-len(bodyIndent)-1))
	if max > 0 && len(lines) > max {
		lines = append(lines[:max-1], bodyIndent+"…")
	}
	return lines
}

func agentName(t client.Task) string {
	return cmp.Or(line(t.AgentType), "the agent")
}

// attentionLines is a prompt's card: its first line, its text, and its
// options.
func (m *Model) attentionLines(t client.Task) (head, body, options []string) {
	a := t.Attention
	head = m.headLines(needs, "▲ "+agentName(t)+" is asking", line(a.Kind))
	if title := line(a.Title); title != "" {
		body = append(body, paint(strong, indent(bodyIndent, wrap(title, m.width-len(bodyIndent)-1)))...)
	}
	// In full: it can be the command a yes approves.
	body = append(body, m.cardText(a.Detail, 0)...)
	if q := line(a.Question); q != "" {
		body = append(body, indent(bodyIndent, wrap(q, m.width-len(bodyIndent)-1))...)
	}
	if len(a.Options) > 0 {
		opts := make([]string, len(a.Options))
		for i, o := range a.Options {
			opts[i] = strconv.Itoa(i+1) + ") " + line(o.Label)
			// As the server's own reply writes an option.
			if d := line(o.Description); d != "" {
				opts[i] += " (" + d + ")"
			}
		}
		options = indent(bodyIndent, wrap(strings.Join(opts, "   "), m.width-len(bodyIndent)-1))
	}
	return head, body, options
}

// offerHeading is what an offer asks, as the web's card asks it.
func offerHeading(c client.Confirmation) string {
	where := ""
	if n := line(c.TargetName); n != "" {
		where = " on " + n
	}
	switch c.Kind {
	case "create_target":
		if n := line(c.TargetName); n != "" {
			return "Create the machine " + n + "?"
		}
		return "Create a new machine?"
	case "run_command":
		return "Run this command" + where + "?"
	case "install_agent":
		return "Install " + cmp.Or(line(c.AgentType), "the agent") + where + "?"
	case "clone_remote":
		return "Clone a repository you didn't name" + where + "?"
	}
	return "Start this work" + where + "?"
}

func (m *Model) offerLines(c client.Confirmation) (head, body []string) {
	head = m.headLines(needs, "? "+offerHeading(c), "")
	// In full: it is what a yes runs.
	body = m.cardText(cmp.Or(c.Command, c.GitRemote), 0)
	var about []string
	if ws := line(c.WorkspaceName); ws != "" {
		about = append(about, "in "+ws)
	}
	if t := m.clock(c.ExpiresAt); t != "" {
		about = append(about, "waits until "+t)
	}
	if len(about) > 0 {
		body = append(body, paint(faint, indent(bodyIndent, wrap(strings.Join(about, " · "), m.width-len(bodyIndent)-1)))...)
	}
	return head, body
}

func (m *Model) failedLines(t client.Task) (head, body []string) {
	var what, hint string
	switch t.ErrorClass {
	case client.ClassLoginRequired:
		what, hint = agentName(t)+" needs signing in", "Sign it in in its pane, then send your message again."
	case client.ClassAgentRateLimited:
		what, hint = agentName(t)+" hit its usage limit", "Send your message again after the reset, or ask for a different agent."
	default:
		what, hint = agentName(t)+" stopped on an API error", "Send your message again, rephrase it, or ask for a different agent."
	}
	head = m.headLines(bad, "✗ "+what, line(t.ErrorClass))
	// In full: a usage limit's reset time is at its end. It comes first,
	// so the window cuts the output before it.
	body = m.cardText(t.FailureReason, 0)
	if tail := m.cardText(t.OutputTail, maxCardText-1); len(tail) > 0 {
		body = append(body, bodyIndent+faint.Render("it shows:"))
		body = append(body, paint(faint, tail)...)
	}
	body = append(body, paint(faint, indent(bodyIndent, wrap(hint, m.width-len(bodyIndent)-1)))...)
	return head, body
}

// cardKeys are the card's keys, each with what it does.
func (m *Model) cardKeys(c card) []string {
	var keys []string
	add := func(a keymap.Action, does string) {
		if k := m.keyOn(keymap.ConversationScreen, a); k != "" {
			keys = append(keys, strong.Render(k)+faint.Render(" "+does))
		}
	}
	switch c.kind {
	case attentionCard:
		a := c.task.Attention
		if !m.cardWhole {
			// Its answers wait for the window to show it all.
			keys = append(keys, faint.Render("a taller window to answer"))
			add(keymap.Attach, "attach instead")
			break
		}
		if n := len(a.Options); n > 0 {
			if ks := m.keys.Keys(keymap.Choose); len(ks) > 0 {
				k := ks[0]
				if last := min(n, len(ks)) - 1; last > 0 {
					k += "-" + ks[last]
				}
				keys = append(keys, strong.Render(k)+faint.Render(" choose"))
			}
		}
		if optionLike(a, "yes") >= 0 {
			add(keymap.Yes, "yes")
		}
		add(keymap.No, "no")
		if a.Kind != "trust" {
			add(keymap.Reply, "reply with text")
		}
		add(keymap.Attach, "attach instead")
	case offerCard:
		if !m.cardWhole {
			keys = append(keys, faint.Render("a taller window to answer"))
			break
		}
		add(keymap.Yes, "yes")
		add(keymap.No, "no")
	case failedCard:
		does := "attach to look at it"
		if c.task.ErrorClass == client.ClassLoginRequired {
			does = "attach to sign in"
		}
		add(keymap.Attach, does)
		add(keymap.Compose, "write")
	}
	return keys
}

// optionLike is the index of the prompt's first option whose label starts
// with prefix (any case), as the server finds the option a "yes" or a
// "no" chooses; -1 when none does.
func optionLike(a *client.Attention, prefix string) int {
	for i, o := range a.Options {
		if strings.HasPrefix(strings.ToLower(o.Label), prefix) {
			return i
		}
	}
	return -1
}

// answerKey answers the card shown with an answering key: yes, no, an
// option (the choose key at index i is option i+1) or reply.
func (m *Model) answerKey(action keymap.Action, i int, key string) tea.Cmd {
	return m.answerKeyAsked(action, i, key, "")
}

// answerKeyAsked is answerKey; askedFor is the card a warn profile's
// question was answered yes for. The answer goes only to that card: if
// another shows by the yes, nothing is sent.
func (m *Model) answerKeyAsked(action keymap.Action, i int, key, askedFor string) tea.Cmd {
	if m.signedOut {
		return nil
	}
	c := m.st.card(m.now())
	if (c.kind == attentionCard || c.kind == offerCard) && (len(m.cardShown) == 0 || !m.cardWhole) {
		// Nothing is answered unseen.
		m.notice = "the window is too short to show what it asks: make it taller to answer"
		return nil
	}
	var text string
	switch c.kind {
	case attentionCard:
		a := c.task.Attention
		switch action {
		case keymap.Yes:
			if optionLike(a, "yes") < 0 {
				m.notice = "this prompt has no option to approve: choose one by its number"
				return nil
			}
			text = "yes"
		case keymap.No:
			text = "no"
		case keymap.Choose:
			n := i + 1
			switch {
			case n > len(a.Options):
				m.notice = fmt.Sprintf("there's no option %d", n)
				if len(a.Options) > 0 {
					m.notice += fmt.Sprintf(": choose one from 1 to %d", len(a.Options))
				}
				return nil
			case strings.HasPrefix(strings.ToLower(a.Options[n-1].Label), "type something"):
				m.notice = "type your answer instead: " + first(m.keys, keymap.Reply) + " writes it"
				return nil
			}
			text = strconv.Itoa(n)
		case keymap.Reply:
			if a.Kind == "trust" {
				m.notice = "this prompt takes a yes or a no"
				return nil
			}
			// The composer's message is the answer: the server reads the
			// conversation's next message as one.
			return m.compose()
		}
	case offerCard:
		switch action {
		case keymap.Yes:
			text = "yes"
		case keymap.No:
			text = "no"
		default:
			m.notice = "an offer takes a yes or a no"
			return nil
		}
	default:
		m.notice = "nothing to answer"
		if _, ok := m.st.inFlight(); ok {
			m.notice = "nothing to answer while a turn is in flight"
		}
		return nil
	}
	if m.sending {
		m.notice = "sending…"
		return nil
	}
	if m.warn {
		switch {
		case askedFor == "":
			what := fmt.Sprintf("answer %q", text)
			if c.kind == offerCard {
				what = fmt.Sprintf("answer %q to the offer", text)
			}
			card := c.id()
			return m.ask(what, "not answered", func() tea.Cmd { return m.answerKeyAsked(action, i, key, card) })
		case askedFor != c.id():
			m.notice = "not answered: what it asks changed while you confirmed; answer again"
			return nil
		}
	}
	req := client.SendRequest{ConversationID: m.id, Message: text}
	if c.kind == offerCard {
		req.ConfirmationID = c.offer.ID
	}
	return m.sendAnswer(c.id(), req, key)
}

// sendAnswer sends an answer to the card named for. While the last answer
// to that card may not have arrived, the same answer goes again with its
// key, so it lands once, and another is refused: it could land beside
// the first. An answer to another card is a new message with a new key:
// that card is a new question, whatever became of the last answer.
func (m *Model) sendAnswer(forCard string, req client.SendRequest, key string) tea.Cmd {
	if m.pendingText() {
		m.notice = "your last message may have arrived: " + m.keyOn(keymap.ComposerScreen, keymap.Send) +
			" in the composer sends it again (it can't land twice); answer once the conversation shows it"
		return nil
	}
	l := m.pendingAnswer()
	switch {
	case l != nil && l.card == forCard && l.req.Message == req.Message && l.req.ConfirmationID == req.ConfirmationID:
		req = l.req
	case l != nil && l.card == forCard:
		m.notice = l.uncertainNote()
		return nil
	default:
		req.IdempotencyKey = client.NewIdempotencyKey()
		m.lastAnswer = &answer{card: forCard, req: req, key: key, known: m.st.dispatchIDs()}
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
		return sentMsg{inst: inst, req: req, d: d, err: err, answerKey: key}
	}
}

// answer is an answer whose outcome isn't known yet: the card it answered,
// the request, the key that sent it, and the dispatches known when it was
// first sent.
type answer struct {
	card  string
	req   client.SendRequest
	key   string
	known map[string]bool
}

func (a *answer) uncertainNote() string {
	return fmt.Sprintf("%q may have arrived: %s sends it again (it can't land twice); wait for the card to change to answer otherwise",
		a.req.Message, a.key)
}

// pendingAnswer is the last answer while its outcome isn't known. Once a
// message has run since it was sent (its own, or another client's), the
// conversation has moved on: the agent is at a new prompt even if it asks
// the same, so the answer is let go.
func (m *Model) pendingAnswer() *answer {
	if l := m.lastAnswer; l != nil && m.st.movedOn(l.known) {
		m.lastAnswer = nil
	}
	return m.lastAnswer
}

// pendingText reports whether the composer's last message may have
// arrived and the conversation hasn't moved on since.
func (m *Model) pendingText() bool {
	if m.textPending != nil && m.st.movedOn(m.textPending) {
		m.textPending = nil
	}
	return m.textPending != nil
}

// attach asks the root to attach to the conversation's agent, or with
// watch to watch it.
func (m *Model) attach(watch bool) tea.Cmd {
	if m.id == "" {
		verb := "attach to"
		if watch {
			verb = "watch"
		}
		m.notice = "nothing to " + verb + " yet: the conversation starts with its first message"
		return nil
	}
	msg := AttachMsg{ConversationID: m.id, Watch: watch}
	if t, ok := attach.TaskOf(m.st.tasks); ok {
		msg.WorkspaceID = t.WorkspaceID
	}
	return func() tea.Msg { return msg }
}

// onAnswered takes an answer's send: as the composer's, but the draft
// isn't the answer's.
func (m *Model) onAnswered(msg sentMsg) tea.Cmd {
	var busyErr *client.Error
	switch {
	case msg.err == nil:
		m.lastAnswer = nil
		m.follow = true
		m.st.sent(*msg.d)
		m.notice = fmt.Sprintf("answered %q", msg.req.Message)
		if msg.d.Done() {
			// The key's first send had landed: this is its dispatch, not a
			// new answer.
			m.notice = fmt.Sprintf("%q had already been answered; answer again if the card still asks", msg.req.Message)
		}
		m.render()
		return m.fetch()
	case client.Is(msg.err, client.CodeConversationBusy) && errors.As(msg.err, &busyErr):
		// The turn in flight takes the next message: it is what to look
		// at, and the card is no longer the one to answer.
		m.lastAnswer = nil
		m.st.inView(busyErr.DispatchID)
		m.follow = true
		m.busyNote = "not answered: a turn is in flight; answer once it ends"
		m.render()
		return m.fetch()
	case client.Is(msg.err, client.CodeIdempotencyConflict):
		m.lastAnswer = nil
		m.sendErr = fmt.Errorf("not answered: %s; answering again uses a new key", clean(msg.err.Error()))
	case definite(msg.err):
		m.lastAnswer = nil
		m.sendErr = fmt.Errorf("not answered: %s", clean(msg.err.Error()))
	default:
		// It may have arrived: the same key answers again with the same
		// Idempotency-Key, so the server takes it once.
		m.sendErr = fmt.Errorf("maybe not answered: %s; %s answers again, and it can't land twice",
			clean(msg.err.Error()), msg.answerKey)
	}
	m.render()
	return nil
}

// confirmsOffer says whether the server takes message as a yes to offer
// c: a short fixed list, matched against the whole message, as the
// server's isConfirmation matches it. Anything else declines the offer
// and goes on as a message.
func confirmsOffer(message string, c client.Confirmation) bool {
	msg := strings.TrimRight(strings.ToLower(strings.TrimSpace(message)), ".!")
	msg = strings.Join(strings.Fields(strings.ReplaceAll(msg, ",", " ")), " ")
	switch msg {
	case "y", "yes", "yes please", "yep", "ok", "okay", "confirm", "confirmed", "go ahead", "do it":
		return true
	}
	var words []string
	switch c.Kind {
	case "install_agent":
		a := strings.ToLower(c.AgentType)
		words = []string{"install", "install it", "yes install", "yes install it", "install " + a, "yes install " + a}
	case "clone_remote":
		words = []string{"clone", "clone it", "yes clone it"}
	case "run_command":
		words = []string{"run", "run it", "yes run it"}
	case "create_target":
		words = []string{"create", "create it", "yes create it"}
	}
	return slices.Contains(words, msg)
}
