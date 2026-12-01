package conversation

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/Loomux/tui/client"
	"github.com/Loomux/tui/config/keymap"
)

// says checks the screen says text, whatever lines it is wrapped over.
func (h *harness) says(text string) {
	h.t.Helper()
	flat := strings.Join(strings.Fields(h.screen()), " ")
	if !strings.Contains(flat, strings.Join(strings.Fields(text), " ")) {
		h.t.Errorf("the screen doesn't say %q:\n%s", text, h.screen())
	}
}

// typeText types s into the screen, a key a character.
func (h *harness) typeText(s string) {
	for _, r := range s {
		h.send(press(string(r)))
	}
}

// queued answers a send as the server does: the dispatch, queued, in the
// conversation the request named (conv-9 for a new one).
func queued(id string) func(client.SendRequest) (*client.Dispatch, error) {
	return func(m client.SendRequest) (*client.Dispatch, error) {
		conv := m.ConversationID
		if conv == "" {
			conv = "conv-9"
		}
		return &client.Dispatch{DispatchID: id, ConversationID: conv, Status: client.DispatchQueued, CreatedAt: at(9 * time.Minute)}, nil
	}
}

// holdAfter answers a send with answer, and holds what the screen asks
// next: the fetch after the send.
func holdAfter(h *harness, answer func(client.SendRequest) (*client.Dispatch, error)) func(client.SendRequest) (*client.Dispatch, error) {
	return func(m client.SendRequest) (*client.Dispatch, error) {
		h.hold()
		return answer(m)
	}
}

// withTurn is c with a message sent at 12:09, its turn queued.
func withTurn(c *client.Conversation, message, dispatch string) *client.Conversation {
	c.Messages = append(c.Messages, userMsg("m-"+dispatch, dispatch, message, 9*time.Minute))
	c.Dispatches = append(c.Dispatches, client.Dispatch{DispatchID: dispatch, Status: client.DispatchQueued, CreatedAt: at(9 * time.Minute)})
	return c
}

// inFlight is the fixture with a turn in flight: d2, running.
func inFlight() *client.Conversation {
	c := fixture()
	c.Messages = append(c.Messages, userMsg("m3", "d2", "and the nightly?", 5*time.Minute))
	c.Dispatches = append(c.Dispatches, client.Dispatch{DispatchID: "d2", Status: client.DispatchRunning, CreatedAt: at(5 * time.Minute)})
	return c
}

func (h *harness) lastSend() client.SendRequest {
	h.t.Helper()
	if len(h.api.sends) == 0 {
		h.t.Fatal("nothing was sent")
	}
	return h.api.sends[len(h.api.sends)-1]
}

// i writes, enter sends: the message, to this conversation, with a key
// of its own, and its turn is in the transcript at once.
func TestComposerSendsWithEnter(t *testing.T) {
	h := opened(t, fixture())
	h.api.send = queued("d2")
	h.has("i writes a message", "i write")

	h.key("i")
	h.has("enter sends, alt+enter adds a line, esc stops writing", "enter send", "alt+enter new line")
	h.typeText("hello there")
	h.has("> hello there")
	fetches := h.fetches()
	// The fetch after the send waits, so the screen shows what the send's
	// answer said.
	h.api.conv = func(client.Page) (*client.Conversation, error) { return withTurn(fixture(), "hello there", "d2"), nil }
	h.api.send = holdAfter(h, queued("d2"))
	h.key("enter")
	h.has("◐ queued…")
	h.lacks("hello there", "sending…", "⚠")

	got := h.lastSend()
	if got.ConversationID != "conv-1" || got.Message != "hello there" || got.WorkspaceHint != "" || got.IdempotencyKey == "" {
		t.Errorf("sent %+v", got)
	}
	h.release() // the fetch
	if h.fetches() == fetches {
		t.Error("no fetch after the send: the message itself comes with the page")
	}
	h.has("you · 12:09", "hello there", "◐ queued…")
	if !h.m.composing {
		t.Error("the composer lost the keys after a send")
	}
	if len(h.out) != 0 {
		t.Errorf("the send told the root %v", h.out)
	}
}

// alt+enter adds a line; esc stops writing and keeps the draft; an empty
// or blank message isn't sent.
func TestComposerIsMultiLine(t *testing.T) {
	h := opened(t, fixture())
	h.api.send = queued("d2")
	h.key("i", "enter")
	h.typeText("   ")
	h.key("enter")
	if len(h.api.sends) != 0 {
		t.Fatalf("a blank message was sent: %+v", h.api.sends)
	}

	h.typeText("first")
	h.key("alt+enter")
	h.typeText("second")
	h.has(">    first", "> second")
	h.key("esc")
	if h.m.composing {
		t.Fatal("esc didn't stop writing")
	}
	// Keys are the conversation's again: j scrolls rather than typing.
	h.key("j")
	h.key("i", "enter")
	// Sent as typed: the spaces before "first" stay (only an all-blank draft isn't sent).
	if got := h.lastSend().Message; got != "   first\nsecond" {
		t.Errorf("sent %q, want the two lines as typed", got)
	}
}

// The message goes exactly as typed: an indented snippet keeps its first
// line's indentation and its trailing newline (#41 review).
func TestComposerSendsTheDraftAsTyped(t *testing.T) {
	h := opened(t, fixture())
	h.api.send = queued("d2")
	h.key("i")
	h.typeText("    if x {")
	h.key("alt+enter")
	h.typeText("        y()")
	h.key("alt+enter")
	h.key("enter")
	if got := h.lastSend().Message; got != "    if x {\n        y()\n" {
		t.Errorf("sent %q, want the snippet as typed", got)
	}
}

// In a short pane the send's result still shows: it comes before the
// composer's extra lines and, if need be, one of the transcript's (#41
// review). The window is still filled exactly.
func TestComposerSendResultShowsInAShortPane(t *testing.T) {
	for _, hgt := range []int{7, 8} {
		for _, multi := range []bool{false, true} {
			h := opened(t, fixture())
			h.api.send = func(client.SendRequest) (*client.Dispatch, error) {
				return nil, &client.Error{Status: 400, Code: "bad_request", Message: "refused"}
			}
			h.send(tea.WindowSizeMsg{Width: 80, Height: hgt})
			h.key("i")
			h.typeText("hi")
			if multi {
				h.key("alt+enter")
				h.typeText("there")
			}
			h.key("enter")
			view := h.m.View()
			if !strings.Contains(view, "not sent") {
				t.Errorf("height %d multi=%v: the send result isn't shown:\n%s", hgt, multi, view)
			}
			if n := len(strings.Split(view, "\n")); n != hgt {
				t.Errorf("height %d multi=%v: %d lines", hgt, multi, n)
			}
		}
	}
}

// A whitespace edit made while the send is in flight isn't lost when the
// send succeeds: the draft is cleared only if it still holds what went.
func TestComposerKeepsAnEditMadeDuringTheSend(t *testing.T) {
	h := opened(t, fixture())
	h.api.send = queued("d2")
	h.key("i")
	h.typeText("hi")
	h.hold()
	h.key("enter")
	h.has("sending…")
	h.typeText(" ")
	h.release()
	if got := h.m.draft.Value(); got != "hi " {
		t.Errorf("draft after the send = %q, want the edit kept", got)
	}
}

// A send that may not have arrived keeps the message, and sending it
// again sends the same request with the same key: the server runs it
// once. A new message after a success gets a new key, and so does an
// edited one.
func TestComposerRetrySendsTheSameKey(t *testing.T) {
	h := opened(t, fixture())
	fail := true
	h.api.send = func(m client.SendRequest) (*client.Dispatch, error) {
		if fail {
			return nil, errors.New("Post \"https://loomux.example.net/api/v1/dispatch\": context deadline exceeded")
		}
		return queued("d2")(m)
	}
	h.key("i")
	h.typeText("deploy it")
	h.key("enter")
	h.says("⚠ maybe not sent: Post \"https://loomux.example.net/api/v1/dispatch\": context deadline exceeded; enter sends it again, and it can't land twice")
	h.has("> deploy it")

	h.key("enter")
	if len(h.api.sends) != 2 || h.api.sends[0] != h.api.sends[1] {
		t.Fatalf("the retry wasn't the same request: %+v", h.api.sends)
	}

	fail = false
	h.key("enter")
	if h.api.sends[2] != h.api.sends[0] {
		t.Fatalf("the retry that went through wasn't the same request: %+v", h.api.sends)
	}
	h.lacks("maybe not sent", "> deploy it")

	// The same words again are a new message.
	h.typeText("deploy it")
	h.key("enter")
	if k := h.lastSend().IdempotencyKey; k == h.api.sends[0].IdempotencyKey || k == "" {
		t.Errorf("a new message reused the key %q", k)
	}

	// An edited message is a new one too.
	fail = true
	h.typeText("roll back")
	h.key("enter")
	key := h.lastSend().IdempotencyKey
	h.typeText("!")
	h.key("enter")
	if got := h.lastSend(); got.IdempotencyKey == key || got.Message != "roll back!" {
		t.Errorf("the edited message went as %+v, with the key %q of the one before", got, key)
	}
}

// The server's refusal says nothing was sent.
func TestComposerShowsARefusal(t *testing.T) {
	h := opened(t, fixture())
	h.api.send = func(client.SendRequest) (*client.Dispatch, error) {
		return nil, &client.Error{Status: 413, Code: client.CodeTooLarge, Message: "the message is 40 KiB, over the 36 KiB Loomux takes"}
	}
	h.key("i")
	h.typeText("a long one")
	h.key("enter")
	h.has("⚠ not sent: the message is 40 KiB", "> a long one")
	h.lacks("maybe")
}

// conversation_busy isn't an error: the turn it names is put in view,
// and the message stays, to send once the turn ends.
func TestComposerBusyShowsTheTurnInFlight(t *testing.T) {
	conv := fixture()
	for i := 0; i < 30; i++ {
		conv.Messages = append([]client.Message{userMsg("old"+string(rune('a'+i)), "", "an older message", 0)}, conv.Messages...)
	}
	h := opened(t, conv)
	h.api.send = holdAfter(h, func(client.SendRequest) (*client.Dispatch, error) {
		return nil, &client.Error{Status: 409, Code: client.CodeConversationBusy, Message: "conversation has a dispatch in flight", DispatchID: "d7"}
	})
	h.key("g") // away from the newest message
	h.key("i")
	h.typeText("and now?")
	fetches := h.fetches()
	h.key("enter")

	h.has("◐ working…", "not sent: a turn is in flight (ctrl+c cancels it)", "> and now?")
	h.lacks("⚠")
	if !h.m.body.AtBottom() {
		t.Error("the turn in flight isn't in view")
	}
	if len(h.held) == 0 || h.fetches() != fetches {
		t.Error("no fetch asked for: the busy turn's message and status come with the page")
	}
	if d, ok := h.m.st.inFlight(); !ok || d.DispatchID != "d7" {
		t.Errorf("in flight = %+v, %v; want d7", d, ok)
	}
}

// The busy turn, once fetched, is the server's: its message and status.
func TestComposerBusyTurnIsFetched(t *testing.T) {
	h := opened(t, fixture())
	h.api.send = func(client.SendRequest) (*client.Dispatch, error) {
		return nil, &client.Error{Status: 409, Code: client.CodeConversationBusy, Message: "busy", DispatchID: "d7"}
	}
	h.api.conv = func(client.Page) (*client.Conversation, error) {
		return withTurn(fixture(), "sent from the web", "d7"), nil
	}
	h.key("i")
	h.typeText("and now?")
	h.key("enter")
	h.has("sent from the web", "◐ queued…", "> and now?")
}

// idempotency_conflict is a clear error, and the next send makes a new
// key.
func TestComposerIdempotencyConflict(t *testing.T) {
	h := opened(t, fixture())
	h.api.send = func(client.SendRequest) (*client.Dispatch, error) {
		return nil, &client.Error{Status: 422, Code: client.CodeIdempotencyConflict, Message: "dispatch: idempotency key was already used for a different request"}
	}
	h.key("i")
	h.typeText("once")
	h.key("enter")
	h.says("⚠ not sent: dispatch: idempotency key was already used for a different request; sending again uses a new key")
	h.key("enter")
	if a, b := h.api.sends[0].IdempotencyKey, h.api.sends[1].IdempotencyKey; a == b {
		t.Errorf("the send after the conflict reused the key %q", a)
	}
}

// One send at a time: enter while one is in flight sends nothing more.
func TestComposerSendsOneAtATime(t *testing.T) {
	h := opened(t, fixture())
	h.api.send = queued("d2")
	h.key("i")
	h.typeText("hi")
	h.hold()
	h.key("enter")
	h.has("sending…")
	h.key("enter")
	h.has("sending…")
	h.release()
	if len(h.api.sends) != 1 {
		t.Errorf("sent %d times", len(h.api.sends))
	}
}

// A 401 to a send signs out, as any other request's.
func TestComposerSendSignsOutOn401(t *testing.T) {
	h := opened(t, fixture())
	unauthorized := &client.Error{Status: 401, Code: client.CodeUnauthorized, Message: "invalid or expired session"}
	h.api.send = func(client.SendRequest) (*client.Dispatch, error) { return nil, unauthorized }
	h.key("i")
	h.typeText("hi")
	h.key("enter")
	if len(h.out) != 1 {
		t.Fatalf("the root heard %v, want SignedOutMsg", h.out)
	}
	if so, ok := h.out[0].(SignedOutMsg); !ok || !client.Unauthorized(so.Err) {
		t.Errorf("the root heard %v", h.out[0])
	}
	if err := Unauthorized(sentMsg{err: unauthorized}); err == nil {
		t.Error("Unauthorized doesn't see a send's 401")
	}
	// Signed out, nothing more is written or sent.
	h.key("i")
	h.typeText("again")
	h.key("enter")
	if h.m.composing || len(h.api.sends) != 1 {
		t.Errorf("signed out, composing = %v and %d sends", h.m.composing, len(h.api.sends))
	}
}

// Pasted text goes into the draft while writing, and nowhere otherwise.
func TestComposerTakesAPaste(t *testing.T) {
	h := opened(t, fixture())
	h.api.send = queued("d2")
	h.send(tea.PasteMsg{Content: "not now"})
	h.key("i")
	h.send(tea.PasteMsg{Content: "line one\nline two"})
	h.key("enter")
	if got := h.lastSend().Message; got != "line one\nline two" {
		t.Errorf("sent %q", got)
	}
}

// A new conversation opens on the composer and fetches nothing: the
// server makes it with the first message, sent with no conversation and
// the workspace it was started from. Its answer names the conversation,
// which the screen then fetches and follows.
func TestNewConversation(t *testing.T) {
	h := newHarness(t, fixture(), func(o *Options) { o.ID, o.Title, o.WorkspaceHint = "", "", "ws-1" })
	var opened []string
	h.m.open = func(id string) eventStream { opened = append(opened, id); return h.stream }
	fail := true
	h.api.send = func(m client.SendRequest) (*client.Dispatch, error) {
		if fail {
			return nil, errors.New("connection reset by peer")
		}
		return queued("d1")(m)
	}
	h.open()
	if h.fetches() != 0 || len(opened) != 0 {
		t.Fatalf("a new conversation fetched %v and opened %v", h.api.convIDs, opened)
	}
	h.has("loomux · test · new conversation", "new", "A new conversation: its first message starts it.", "enter sends")
	h.lacks("connecting…", "loading")
	if !h.m.composing {
		t.Fatal("a new conversation doesn't open on the composer")
	}

	h.typeText("start a branch")
	h.key("enter")
	h.key("enter") // a retry, after the first may have landed
	fail = false
	h.key("enter")
	for i, m := range h.api.sends {
		if m.ConversationID != "" || m.WorkspaceHint != "ws-1" || m.Message != "start a branch" || m.IdempotencyKey != h.api.sends[0].IdempotencyKey {
			t.Errorf("send %d = %+v", i, m)
		}
	}
	if h.m.ID() != "conv-9" {
		t.Fatalf("ID() = %q, want the server's conv-9", h.m.ID())
	}
	if !slices.Equal(opened, []string{"conv-9"}) || !slices.Contains(h.api.convIDs, "conv-9") {
		t.Errorf("opened %v and fetched %v, want conv-9", opened, h.api.convIDs)
	}

	// Its next message goes to it, without the hint.
	h.typeText("and test it")
	h.key("enter")
	if got := h.lastSend(); got.ConversationID != "conv-9" || got.WorkspaceHint != "" {
		t.Errorf("the second message went as %+v", got)
	}
}

// x, or ctrl+c, on a turn in flight asks first; y cancels it, anything
// else doesn't.
func TestCancelAsksFirst(t *testing.T) {
	for _, key := range []string{"x", "ctrl+c"} {
		h := opened(t, inFlight())
		h.api.cancel = func(string) error { return nil }
		h.has("x cancel  esc back")

		h.key(key)
		h.has("cancel the turn in flight? y/N")
		h.key("n")
		h.has("not cancelled")
		if len(h.api.cancels) != 0 {
			t.Fatalf("%s: n cancelled %v", key, h.api.cancels)
		}

		h.key(key, "y")
		if !slices.Equal(h.api.cancels, []string{"d2"}) {
			t.Errorf("%s: cancelled %v, want d2", key, h.api.cancels)
		}
		h.has("cancelled: the turn is stopping")
		if len(h.out) != 0 {
			t.Errorf("%s told the root %v", key, h.out)
		}
	}
}

// While writing, ctrl+c cancels too, and the answer isn't typed.
func TestCancelFromTheComposer(t *testing.T) {
	h := opened(t, inFlight())
	h.api.cancel = func(string) error { return nil }
	h.key("i")
	h.typeText("wait")
	h.has("ctrl+c cancel the turn")
	h.key("ctrl+c")
	h.has("cancel the turn in flight? y/N")
	h.key("y")
	if !slices.Equal(h.api.cancels, []string{"d2"}) {
		t.Errorf("cancelled %v, want d2", h.api.cancels)
	}
	if got := h.m.draft.Value(); got != "wait" {
		t.Errorf("the draft is %q, want it untouched by the answer", got)
	}
	if !h.m.composing {
		t.Error("the cancel took the keys from the composer")
	}
}

// A cancel that fails says why: the turn has ended, the server doesn't
// know it, or the server's error.
func TestCancelFailure(t *testing.T) {
	for _, c := range []struct {
		err  error
		want string
	}{
		{&client.Error{Status: 409, Code: client.CodeConflict, Message: "the dispatch isn't running"}, "nothing to cancel: the turn has ended"},
		{&client.Error{Status: 404, Code: client.CodeNotFound, Message: "no such dispatch"}, "nothing to cancel: the server doesn't know the turn"},
		{&client.Error{Status: 500, Code: client.CodeInternal, Message: "could not cancel dispatch"}, "couldn't cancel the turn: could not cancel dispatch"},
		{errors.New("connection refused"), "couldn't cancel the turn: connection refused"},
	} {
		h := opened(t, inFlight())
		h.api.cancel = func(string) error { return c.err }
		fetches := h.fetches()
		h.key("x", "y")
		h.has(c.want)
		if h.fetches() == fetches {
			t.Errorf("%v: no fetch after the cancel", c.err)
		}
		if h.m.cancelling {
			t.Errorf("%v: still cancelling", c.err)
		}
	}
}

// With nothing in flight there is nothing to confirm.
func TestCancelWithNothingInFlight(t *testing.T) {
	h := opened(t, fixture())
	h.key("ctrl+c")
	h.has("no turn in flight to cancel (q quits)")
	h.lacks("y/N", "x cancel")
	h.key("y") // answers nothing
	if len(h.api.cancels) != 0 || len(h.out) != 0 {
		t.Errorf("cancelled %v, told the root %v", h.api.cancels, h.out)
	}
}

// A cancel's 401 signs out.
func TestCancelSignsOutOn401(t *testing.T) {
	h := opened(t, inFlight())
	h.api.cancel = func(string) error { return &client.Error{Status: 401, Code: client.CodeUnauthorized} }
	h.key("x", "y")
	if len(h.out) != 1 {
		t.Fatalf("the root heard %v, want SignedOutMsg", h.out)
	}
	if _, ok := h.out[0].(SignedOutMsg); !ok {
		t.Errorf("the root heard %v", h.out[0])
	}
}

// T takes the conversation back from the terminal driving it: its held
// tasks are released with no hold id, the API's Take back.
func TestTakeBackFromTheConversation(t *testing.T) {
	held := func() *client.Conversation {
		c := fixture()
		c.Tasks[0].Status = client.TaskHumanTakeover
		c.Tasks[0].Hold = &client.Hold{ID: "h1", TaskID: "t1", Mode: client.ModeDrive}
		return c
	}
	h := opened(t, held())
	h.api.release = func(id string) (*client.Release, error) {
		return &client.Release{TaskID: id, Status: client.TaskAwaitingInput}, nil
	}
	fetches := h.fetches()
	h.key("T")
	if !slices.Equal(h.api.releases, []string{"t1"}) {
		t.Errorf("released %v, want t1", h.api.releases)
	}
	h.has("took it back: the task is awaiting input")
	if h.fetches() == fetches {
		t.Error("no fetch after the take back")
	}

	h = opened(t, held())
	h.api.release = func(string) (*client.Release, error) {
		return nil, &client.Error{Status: 502, Code: client.CodeDetachFailed, Message: "couldn't detach the terminal"}
	}
	h.key("T")
	h.has("couldn't take it back: couldn't detach the terminal")

	h = opened(t, fixture())
	h.key("T")
	h.has("nothing to take back: it isn't driven from a terminal")
	if len(h.api.releases) != 0 {
		t.Errorf("released %v", h.api.releases)
	}
}

// A watch hold isn't taken back; without holds (a server before S6) a
// task in human_takeover is.
func TestHeldTasks(t *testing.T) {
	watch := []client.Task{{ID: "a", Hold: &client.Hold{Mode: client.ModeWatch}}, {ID: "b", Status: client.TaskHumanTakeover}}
	if got := HeldTasks(watch); len(got) != 0 {
		t.Errorf("held = %v, want none: the server sends holds, and the only one is a watch", got)
	}
	old := []client.Task{{ID: "a", Status: client.TaskRunning}, {ID: "b", Status: client.TaskHumanTakeover}}
	if got := HeldTasks(old); len(got) != 1 || got[0].ID != "b" {
		t.Errorf("held = %v, want b", got)
	}
}

// The help lists the composer's key, and ctrl+c, there and in the
// conversation, is cancel's.
func TestComposerKeysInTheHelp(t *testing.T) {
	h := opened(t, fixture())
	h.key("?")
	h.has("write a message", "cancel the turn in flight", "x/ctrl+c")
	h.key("ctrl+c") // on the help it quits
	if len(h.out) != 1 || h.out[0] != tea.Quit() {
		t.Errorf("ctrl+c on the help told the root %v, want quit", h.out)
	}
}

// The composer's keys are the keymap's.
func TestComposerKeysAreTheKeymaps(t *testing.T) {
	keys, err := keymap.New(map[string][]string{"compose": {"c"}, "send": {"ctrl+s"}})
	if err != nil {
		t.Fatal(err)
	}
	h := opened(t, fixture(), func(o *Options) { o.Keys = keys })
	h.api.send = queued("d2")
	h.has("c writes a message")
	h.key("c")
	h.typeText("one")
	h.key("enter") // not send now: a new line
	h.typeText("two")
	h.key("ctrl+s")
	if got := h.lastSend().Message; got != "one\ntwo" {
		t.Errorf("sent %q", got)
	}
	if !strings.Contains(h.screen(), "ctrl+s send") {
		t.Errorf("the footer doesn't name ctrl+s:\n%s", h.screen())
	}
}
