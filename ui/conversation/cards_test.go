package conversation

import (
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/Loomux/tui/client"
	"github.com/Loomux/tui/config/keymap"
)

// permission is a prompt as Claude Code shows one: three options, the
// first two a yes.
func permission() *client.Attention {
	return &client.Attention{Kind: "permission", Title: "Bash command", Detail: "kubectl rollout restart deploy/api -n demo",
		Question: "Do you want to proceed?", Options: []client.AttentionOption{
			{Label: "Yes"}, {Label: "Yes, and don't ask again for kubectl"}, {Label: "No"}}}
}

// prompted is the fixture with its agent stopped at a at 12:05.
func prompted(a *client.Attention) *client.Conversation {
	c := fixture()
	c.Tasks[0].Status, c.Tasks[0].Attention, c.Tasks[0].UpdatedAt = client.TaskNeedsAttention, a, at(5*time.Minute)
	return c
}

// offered is the fixture with an offer made at 12:04 that waits until
// 12:19.
func offered() *client.Conversation {
	c := fixture()
	c.Confirmations = []client.Confirmation{{ID: "offer-1", Kind: "run_command", Status: "pending",
		Command: "systemctl restart nginx", TargetName: "box-1", WorkspaceName: "web",
		DispatchID: "d1", CreatedAt: at(4 * time.Minute), ExpiresAt: at(19 * time.Minute)}}
	return c
}

// failed is the fixture with its agent failed at 12:05 with class.
func failed(class, reason, tail string) *client.Conversation {
	c := fixture()
	t := &c.Tasks[0]
	t.Status, t.ErrorClass, t.FailureReason, t.OutputTail, t.UpdatedAt = client.TaskFailed, class, reason, tail, at(5*time.Minute)
	t.WorkspaceID = "ws-1"
	return c
}

// answers answers a send as the server does: its turn is queued, and the
// fetches from then on have it, in the conversation base gives.
func answers(h *harness, base func() *client.Conversation) {
	h.api.send = func(m client.SendRequest) (*client.Dispatch, error) {
		h.api.conv = func(client.Page) (*client.Conversation, error) { return withTurn(base(), m.Message, "d2"), nil }
		return queued("d2")(m)
	}
}

// A permission prompt is a card: who asks, its title, detail, question
// and options, and the keys that answer it.
func TestAttentionCard(t *testing.T) {
	h := opened(t, prompted(permission()))
	h.has("▲ claude-code is asking  (permission)", "Bash command", "kubectl rollout restart deploy/api -n demo",
		"Do you want to proceed?", "1) Yes   2) Yes, and don't ask again for kubectl   3) No",
		"1-3 choose  y yes  n no  r reply with text  a attach instead")
	// The card is above the task's line, the transcript above it.
	if card, task, reply := h.rowOf("is asking"), h.rowOf("▲ needs attention"), h.rowOf("I fixed"); !(reply < card && card < task) {
		t.Errorf("the reply, card and task line are at rows %d, %d, %d:\n%s", reply, card, task, h.screen())
	}
}

// Each key sends the message the server reads as that answer, with a key
// of its own, and the card goes while the answer's turn runs.
func TestAttentionCardKeysSendTheAnswer(t *testing.T) {
	for key, want := range map[string]string{"1": "1", "2": "2", "3": "3", "y": "yes", "n": "no"} {
		h := opened(t, prompted(permission()))
		answers(h, func() *client.Conversation { return prompted(permission()) })
		h.key(key)
		got := h.lastSend()
		if got.Message != want || got.ConversationID != "conv-1" || got.ConfirmationID != "" || got.IdempotencyKey == "" {
			t.Errorf("%s sent %+v, want %q", key, got, want)
		}
		h.has(`answered "`+want+`"`, "◐ queued…")
		h.lacks("is asking")
		if h.m.composing || h.m.draft.Value() != "" {
			t.Errorf("%s touched the composer", key)
		}
		if len(h.out) != 0 {
			t.Errorf("%s told the root %v", key, h.out)
		}
	}
}

// A key the prompt can't take says why, and sends nothing.
func TestAttentionCardRefusesWhatThePromptCantTake(t *testing.T) {
	h := opened(t, prompted(permission()))
	h.key("5")
	h.has("there's no option 5: choose one from 1 to 3")

	// No option to approve: no y.
	a := permission()
	a.Options = []client.AttentionOption{{Label: "Allow once"}, {Label: "Deny"}}
	h = opened(t, prompted(a))
	h.has("1-2 choose  n no")
	h.lacks("y yes")
	h.key("y")
	h.has("this prompt has no option to approve: choose one by its number")

	// A question's "type something" option is answered with text.
	q := &client.Attention{Kind: "question", Question: "Which database?", Options: []client.AttentionOption{
		{Label: "Postgres"}, {Label: "SQLite"}, {Label: "Type something."}}}
	h = opened(t, prompted(q))
	h.key("3")
	h.has("type your answer instead: r writes it")

	// A trust prompt takes a yes or a no only.
	trust := &client.Attention{Kind: "trust", Title: "Do you trust the files in this folder?",
		Options: []client.AttentionOption{{Label: "Yes, proceed"}, {Label: "No, exit"}}}
	h = opened(t, prompted(trust))
	h.has("▲ claude-code is asking  (trust)", "1-2 choose  y yes  n no  a attach instead")
	h.lacks("r reply")
	h.key("r")
	h.has("this prompt takes a yes or a no")
	if h.m.composing {
		t.Error("r opened the composer on a trust prompt")
	}

	if len(h.api.sends) != 0 {
		t.Errorf("sent %+v", h.api.sends)
	}
}

// r writes the answer in the composer: the server reads the next message
// as the prompt's answer.
func TestAttentionCardReplyWritesTheAnswer(t *testing.T) {
	h := opened(t, prompted(permission()))
	h.api.send = queued("d2")
	h.key("r")
	if !h.m.composing {
		t.Fatal("r didn't open the composer")
	}
	h.typeText("use kubectl rollout status instead")
	h.key("enter")
	if got := h.lastSend(); got.Message != "use kubectl rollout status instead" || got.ConfirmationID != "" {
		t.Errorf("sent %+v", got)
	}
}

// A prompt of a kind that isn't a card (or not yet fetched) has no keys:
// the next message is still its answer, so no offer's card shows either.
func TestNoCardForAPromptThatIsntOne(t *testing.T) {
	c := offered()
	c.Tasks[0].Status, c.Tasks[0].Attention, c.Tasks[0].UpdatedAt = client.TaskNeedsAttention, &client.Attention{Kind: "something_new"}, at(5*time.Minute)
	h := opened(t, c)
	h.lacks("is asking", "Run this command")
	h.key("y")
	h.has("nothing to answer")
	if len(h.api.sends) != 0 {
		t.Errorf("sent %+v", h.api.sends)
	}
}

// The server gives an agent's prompt the next message before an offer.
func TestAPromptComesBeforeAnOffer(t *testing.T) {
	c := offered()
	c.Tasks[0].Status, c.Tasks[0].Attention, c.Tasks[0].UpdatedAt = client.TaskNeedsAttention, permission(), at(5*time.Minute)
	h := opened(t, c)
	h.api.send = queued("d2")
	h.has("is asking")
	h.lacks("Run this command")
	h.key("y")
	if got := h.lastSend(); got.ConfirmationID != "" {
		t.Errorf("the prompt's yes went with the offer's id: %+v", got)
	}
}

// An offer is a card: what it would do, where, until when, and y/n,
// which send yes and no with its id.
func TestOfferCard(t *testing.T) {
	for key, want := range map[string]string{"y": "yes", "n": "no"} {
		h := opened(t, offered())
		answers(h, offered)
		h.has("? Run this command on box-1?", "systemctl restart nginx", "in web · waits until 12:19", "y yes  n no")
		h.lacks("choose", "reply")
		h.key(key)
		got := h.lastSend()
		if got.Message != want || got.ConfirmationID != "offer-1" || got.ConversationID != "conv-1" || got.IdempotencyKey == "" {
			t.Errorf("%s sent %+v", key, got)
		}
		h.lacks("Run this command")
	}
	h := opened(t, offered())
	h.key("2")
	h.has("an offer takes a yes or a no")
	if len(h.api.sends) != 0 {
		t.Errorf("sent %+v", h.api.sends)
	}
}

// Each kind of offer asks its own question.
func TestOfferHeadings(t *testing.T) {
	for _, c := range []struct {
		offer client.Confirmation
		want  string
	}{
		{client.Confirmation{Kind: "install_agent", AgentType: "codex", TargetName: "box-1"}, "Install codex on box-1?"},
		{client.Confirmation{Kind: "clone_remote", GitRemote: "https://example.net/a.git"}, "Clone a repository you didn't name?"},
		{client.Confirmation{Kind: "create_target", TargetName: "lab-3"}, "Create the machine lab-3?"},
		{client.Confirmation{Kind: "create_target"}, "Create a new machine?"},
		{client.Confirmation{Kind: "policy", TargetName: "prod"}, "Start this work on prod?"},
		{client.Confirmation{Kind: "run_command"}, "Run this command?"},
	} {
		if got := offerHeading(c.offer); got != c.want {
			t.Errorf("%s: %q, want %q", c.offer.Kind, got, c.want)
		}
	}
}

// Only the newest offer can be waiting, while it is pending, before its
// deadline, and no message has been sent since.
func TestOfferCardOnlyWhileItWaits(t *testing.T) {
	cases := map[string]func(*client.Conversation){
		"expired": func(c *client.Conversation) { c.Confirmations[0].ExpiresAt = at(9 * time.Minute) },
		"approved": func(c *client.Conversation) {
			c.Confirmations[0].Status = "approved"
		},
		"a newer one resolved": func(c *client.Conversation) {
			c.Confirmations = append(c.Confirmations, client.Confirmation{ID: "offer-2", Kind: "run_command", Status: "denied",
				CreatedAt: at(6 * time.Minute), ExpiresAt: at(21 * time.Minute)})
		},
		"a message sent since": func(c *client.Conversation) {
			c.Messages = append(c.Messages, userMsg("m3", "d2", "something else", 7*time.Minute))
			c.Dispatches = append(c.Dispatches, client.Dispatch{DispatchID: "d2", Status: client.DispatchSucceeded, CreatedAt: at(7 * time.Minute)})
		},
		"a turn in flight": func(c *client.Conversation) {
			c.Dispatches = append(c.Dispatches, client.Dispatch{DispatchID: "d2", Status: client.DispatchRunning, CreatedAt: at(7 * time.Minute)})
		},
	}
	for name, change := range cases {
		c := offered()
		change(c)
		h := opened(t, c)
		h.lacks("Run this command")
		h.key("y")
		if len(h.api.sends) != 0 {
			t.Errorf("%s: y sent %+v", name, h.api.sends)
		}
		want := "nothing to answer"
		if name == "a turn in flight" {
			want = "nothing to answer while a turn is in flight"
		}
		h.has(want)
	}
}

// A task failed at a sign-in, a usage limit or an API error is a card:
// what happened, the server's reason (with the reset time), what the
// pane shows, what to do, and attach.
func TestFailedTaskCards(t *testing.T) {
	for _, c := range []struct {
		class, reason string
		want          []string
	}{
		{client.ClassLoginRequired, `agent "claude-code" on box-1 isn't signed in`, []string{
			"✗ claude-code needs signing in  (login_required)", `agent "claude-code" on box-1 isn't signed in`,
			"it shows:", "Please run /login", "Sign it in in its pane, then send your message again.", "a attach to sign in  i write"}},
		{client.ClassAgentRateLimited, `agent "claude-code" on box-1 hit its usage limit, resets 5pm (Europe/Paris)`, []string{
			"✗ claude-code hit its usage limit  (agent_rate_limited)", "resets 5pm (Europe/Paris)",
			"Send your message again after the reset, or ask for a different agent.", "a attach to look at it"}},
		{client.ClassAgentAPIError, `agent "claude-code" on box-1 stopped on an API error`, []string{
			"✗ claude-code stopped on an API error  (agent_api_error)", "stopped on an API error",
			"Send your message again, rephrase it, or ask for a different agent.", "a attach to look at it"}},
	} {
		h := opened(t, failed(c.class, c.reason, "Please run /login"))
		for _, w := range c.want {
			h.says(w)
		}
		h.key("a")
		if len(h.out) != 1 || h.out[0] != (AttachMsg{ConversationID: "conv-1", WorkspaceID: "ws-1"}) {
			t.Errorf("%s: a told the root %v, want AttachMsg for conv-1 in ws-1", c.class, h.out)
		}
		h.key("y")
		h.has("nothing to answer")
		if len(h.api.sends) != 0 {
			t.Errorf("%s: sent %+v", c.class, h.api.sends)
		}
	}
}

// The failed-task card is for the last thing that happened: not once a
// later task has moved on or a message has been sent since, nor for a
// failure of another class.
func TestFailedTaskCardOnlyWhileItIsTheLatest(t *testing.T) {
	cases := map[string]func(*client.Conversation){
		"another class": func(c *client.Conversation) { c.Tasks[0].ErrorClass = "send_failed" },
		"a later task": func(c *client.Conversation) {
			c.Tasks = append(c.Tasks, client.Task{ID: "t2", Kind: "agent", AgentType: "codex", Status: client.TaskCompleted,
				CreatedAt: at(6 * time.Minute), UpdatedAt: at(7 * time.Minute)})
		},
		"a message sent since": func(c *client.Conversation) {
			c.Dispatches = append(c.Dispatches, client.Dispatch{DispatchID: "d2", Status: client.DispatchFailed, CreatedAt: at(6 * time.Minute)})
		},
	}
	for name, change := range cases {
		c := failed(client.ClassLoginRequired, "not signed in", "")
		change(c)
		h := opened(t, c)
		if h.rowOf("needs signing in") >= 0 {
			t.Errorf("%s: the card shows:\n%s", name, h.screen())
		}
	}
}

// a asks the root to attach, with the workspace of the task it would
// choose; a new conversation has nothing to attach to yet.
func TestAttachKeyAsksTheRoot(t *testing.T) {
	c := fixture()
	c.Tasks[0].WorkspaceID = "ws-1"
	h := opened(t, c)
	h.key("a")
	if len(h.out) != 1 || h.out[0] != (AttachMsg{ConversationID: "conv-1", WorkspaceID: "ws-1"}) {
		t.Errorf("a told the root %v", h.out)
	}

	h = opened(t, fixture(), func(o *Options) { o.ID = "" })
	h.key("esc", "a")
	h.has("nothing to attach to yet")
	if len(h.out) != 0 {
		t.Errorf("a on a new conversation told the root %v", h.out)
	}
}

// An answer that may not have arrived goes again with the same key when
// its key is pressed again, and another answer to the same card is
// refused meanwhile: it could land beside the first. One the server
// refused ends it.
func TestAnAnswerIsSentOnce(t *testing.T) {
	h := opened(t, prompted(permission()))
	h.api.send = func(client.SendRequest) (*client.Dispatch, error) { return nil, errors.New("connection reset") }
	h.key("1")
	h.says("maybe not answered: connection reset; 1 answers again, and it can't land twice")
	h.has("is asking")
	first := h.lastSend().IdempotencyKey
	h.key("1")
	if again := h.lastSend().IdempotencyKey; again != first {
		t.Errorf("sent again with key %q, want the first's %q", again, first)
	}
	for _, other := range []string{"2", "y", "n"} {
		h.key(other)
		h.says(`"1" may have arrived: 1 sends it again (it can't land twice)`)
	}
	if n := len(h.api.sends); n != 2 {
		t.Fatalf("%d sends, want 2: another answer went beside the uncertain one", n)
	}

	h.api.send = func(client.SendRequest) (*client.Dispatch, error) {
		return nil, &client.Error{Status: http.StatusBadRequest, Code: client.CodeInvalidRequest, Message: "bad message"}
	}
	h.key("1")
	h.has("not answered: bad message")
	h.key("2")
	if got := h.lastSend(); got.Message != "2" || got.IdempotencyKey == first {
		t.Errorf("after the refusal sent %+v, want 2 with a new key", got)
	}
}

// An answer whose outcome isn't known keeps its key while its card is
// the one shown, even as the task's updated_at moves; if the first had
// landed, the server answers with its dispatch, and the screen says so.
func TestAnAnswerKeepsItsKeyUntilItsOutcomeIsKnown(t *testing.T) {
	h := opened(t, prompted(permission()))
	h.api.send = func(client.SendRequest) (*client.Dispatch, error) { return nil, errors.New("connection reset") }
	h.key("1")
	first := h.lastSend().IdempotencyKey
	h.api.conv = func(client.Page) (*client.Conversation, error) {
		c := prompted(permission())
		c.Tasks[0].UpdatedAt = at(8 * time.Minute)
		return c, nil
	}
	h.event(client.StreamEvent{Type: client.EventMessageAdded, Message: &client.MessageAdded{MessageID: "m9"}})
	h.api.send = func(client.SendRequest) (*client.Dispatch, error) {
		return &client.Dispatch{DispatchID: "d2", ConversationID: "conv-1", Status: client.DispatchSucceeded, CreatedAt: at(6 * time.Minute)}, nil
	}
	h.key("1")
	if h.lastSend().IdempotencyKey != first {
		t.Error("the answer went again with a new key after the task's updated_at moved")
	}
	h.says(`"1" had already been answered; answer again if the card still asks`)
	if h.m.lastAnswer != nil {
		t.Error("the answer is still kept once its outcome is known")
	}
}

// Another card is a new question: an answer to it is a new message with
// a new key, whatever became of the last answer, and isn't refused.
func TestAnAnswerToAnotherCardIsNew(t *testing.T) {
	h := opened(t, prompted(permission()))
	h.api.send = func(client.SendRequest) (*client.Dispatch, error) { return nil, errors.New("connection reset") }
	h.key("1")
	first := h.lastSend().IdempotencyKey
	h.api.conv = func(client.Page) (*client.Conversation, error) {
		a := permission()
		a.Title, a.Detail = "Edit file", "src/main.go"
		c := prompted(a)
		c.Tasks[0].UpdatedAt = at(8 * time.Minute)
		return c, nil
	}
	h.event(client.StreamEvent{Type: client.EventMessageAdded, Message: &client.MessageAdded{MessageID: "m9"}})
	h.has("Edit file")
	h.key("2")
	if got := h.lastSend(); got.Message != "2" || got.IdempotencyKey == first {
		t.Errorf("sent %+v, want 2 with a new key", got)
	}
	h.key("1")
	if got := h.lastSend(); got.Message != "2" {
		t.Errorf("a second answer went beside the uncertain 2 on the new card: %+v", got)
	}
}

// A turn in flight takes the answer's place: it comes into view.
func TestAnAnswerFindsATurnInFlight(t *testing.T) {
	h := opened(t, prompted(permission()))
	h.api.send = func(client.SendRequest) (*client.Dispatch, error) {
		return nil, &client.Error{Status: http.StatusConflict, Code: client.CodeConversationBusy, Message: "busy", DispatchID: "d7"}
	}
	h.api.conv = func(client.Page) (*client.Conversation, error) {
		c := prompted(permission())
		c.Dispatches = append(c.Dispatches, client.Dispatch{DispatchID: "d7", Status: client.DispatchRunning, CreatedAt: at(6 * time.Minute)})
		return c, nil
	}
	h.key("y")
	h.has("not answered: a turn is in flight; answer once it ends", "◐ ")
	h.lacks("is asking")
}

// One send at a time: an answer waits for the send in flight.
func TestAnAnswerWhileSending(t *testing.T) {
	h := opened(t, prompted(permission()))
	h.hold()
	h.api.send = queued("d2")
	h.key("1")
	h.key("2")
	h.has("sending…")
	h.release()
	if n := len(h.api.sends); n != 1 {
		t.Errorf("%d sends, want 1: %+v", n, h.api.sends)
	}
}

// A 401 on an answer signs out, as the composer's does.
func TestAnAnswerSignedOut(t *testing.T) {
	h := opened(t, prompted(permission()))
	h.api.send = func(client.SendRequest) (*client.Dispatch, error) {
		return nil, &client.Error{Status: http.StatusUnauthorized, Code: client.CodeUnauthorized, Message: "unauthorized"}
	}
	h.key("y")
	if !slices.ContainsFunc(h.out, func(m tea.Msg) bool { _, ok := m.(SignedOutMsg); return ok }) {
		t.Errorf("the root heard %v, want SignedOutMsg", h.out)
	}
	h.key("y")
	if n := len(h.api.sends); n != 1 {
		t.Errorf("%d sends after the 401, want 1", n)
	}
}

// The card's keys are the keymap's: an override shows and works.
func TestCardKeysFollowTheKeymap(t *testing.T) {
	keys, err := keymap.New(map[string][]string{"yes": {"Y"}, "choose": {"F1", "F2", "F3"}})
	if err != nil {
		t.Fatal(err)
	}
	h := opened(t, prompted(permission()), func(o *Options) { o.Keys = keys })
	h.api.send = queued("d2")
	h.has("f1-f3 choose  Y yes")
	h.send(tea.KeyPressMsg{Code: tea.KeyF2})
	if got := h.lastSend().Message; got != "2" {
		t.Errorf("f2 sent %q, want 2", got)
	}
}

// lost answers a send as a connection that drops does: it may have
// arrived.
func lost(client.SendRequest) (*client.Dispatch, error) { return nil, errors.New("connection reset") }

// A text reply and a card's key never both go while either may have
// arrived: each would be the prompt's next answer.
func TestATextReplyAndACardAnswerDontBothGo(t *testing.T) {
	// A card's answer first: the composer then sends nothing.
	h := opened(t, prompted(permission()))
	h.api.send = lost
	h.key("1")
	h.key("r")
	h.typeText("do it another way")
	h.key("enter")
	h.says(`"1" may have arrived: 1 sends it again (it can't land twice)`)
	if n := len(h.api.sends); n != 1 {
		t.Fatalf("%d sends, want 1: the text went beside the uncertain answer", n)
	}

	// A text reply first: the card's keys then send nothing.
	h = opened(t, prompted(permission()))
	h.api.send = lost
	h.key("r")
	h.typeText("do it another way")
	h.key("enter", "esc", "1")
	h.says("your last message may have arrived: enter in the composer sends it again")
	if n := len(h.api.sends); n != 1 {
		t.Fatalf("%d sends, want 1: the answer went beside the uncertain text", n)
	}
}

// Once a message has run since an uncertain answer (its own, or another
// client's), the conversation has moved on: the same prompt again is a
// new one, answered with a new key, and nothing is refused.
func TestAnAnswerIsLetGoOnceTheConversationMovesOn(t *testing.T) {
	h := opened(t, prompted(permission()))
	h.api.send = lost
	h.key("1")
	first := h.lastSend().IdempotencyKey
	h.api.conv = func(client.Page) (*client.Conversation, error) {
		c := prompted(permission())
		c.Tasks[0].UpdatedAt = at(8 * time.Minute)
		c.Messages = append(c.Messages, userMsg("m5", "d5", "1", 6*time.Minute))
		c.Dispatches = append(c.Dispatches, client.Dispatch{DispatchID: "d5", Status: client.DispatchSucceeded, CreatedAt: at(6 * time.Minute)})
		return c, nil
	}
	h.event(client.StreamEvent{Type: client.EventMessageAdded, Message: &client.MessageAdded{MessageID: "m5"}})
	h.has("is asking")
	h.key("2")
	if got := h.lastSend(); got.Message != "2" || got.IdempotencyKey == first {
		t.Errorf("sent %+v, want 2 with a new key", got)
	}
}

// A newer update of a task at a prompt may be a new prompt: the old card
// goes until the fetch brings the new one, and stays gone if it fails.
func TestANewerPromptUpdateHidesTheCardUntilFetched(t *testing.T) {
	h := opened(t, prompted(permission()))
	h.hold()
	h.event(client.StreamEvent{Type: client.EventTaskUpdate, Task: &client.TaskUpdate{TaskID: "t1", Status: client.TaskNeedsAttention, UpdatedAt: at(8 * time.Minute)}})
	h.lacks("is asking")
	h.key("1")
	h.has("nothing to answer")
	if len(h.api.sends) != 0 {
		t.Fatalf("sent %+v before the new prompt was fetched", h.api.sends)
	}
	a := permission()
	a.Title = "Edit file"
	h.api.conv = func(client.Page) (*client.Conversation, error) {
		c := prompted(a)
		c.Tasks[0].UpdatedAt = at(8 * time.Minute)
		return c, nil
	}
	h.release()
	h.has("is asking", "Edit file")

	h = opened(t, prompted(permission()))
	h.api.conv = func(client.Page) (*client.Conversation, error) { return nil, errors.New("connection reset") }
	h.event(client.StreamEvent{Type: client.EventTaskUpdate, Task: &client.TaskUpdate{TaskID: "t1", Status: client.TaskNeedsAttention, UpdatedAt: at(8 * time.Minute)}})
	h.lacks("is asking")
	h.key("1")
	if len(h.api.sends) != 0 {
		t.Errorf("sent %+v after the fetch failed", h.api.sends)
	}
}

// A message whose answer is lost but whose dispatch was heard of on the
// stream meanwhile has moved the conversation on: the cards answer.
func TestATextHeardOfBeforeItsLostAnswerDoesntBlockTheCards(t *testing.T) {
	h := opened(t, prompted(permission()))
	h.api.send = lost
	h.key("i")
	h.typeText("use kubectl rollout status instead")
	h.hold()
	h.key("enter") // the send waits
	h.api.conv = func(client.Page) (*client.Conversation, error) {
		c := prompted(permission())
		c.Tasks[0].UpdatedAt = at(8 * time.Minute)
		c.Dispatches = append(c.Dispatches, client.Dispatch{DispatchID: "d2", Status: client.DispatchSucceeded, CreatedAt: at(6 * time.Minute)})
		return c, nil
	}
	h.event(dispatchUpdate("d2", client.DispatchRunning, "", ""))
	h.release() // the send fails without an answer, then the fetch
	h.says("maybe not sent")
	h.api.send = queued("d3")
	h.key("esc", "1")
	if got := h.lastSend(); got.Message != "1" {
		t.Errorf("the card's 1 wasn't sent: last send %+v", got)
	}
}

// A window too short to draw the card answers nothing: nothing is
// answered unseen.
func TestNoAnswerWhenTheCardIsntShown(t *testing.T) {
	for name, conv := range map[string]func() *client.Conversation{"prompt": func() *client.Conversation { return prompted(permission()) }, "offer": offered} {
		h := opened(t, conv())
		h.send(tea.WindowSizeMsg{Width: 60, Height: 8})
		if len(h.m.cardShown) != 0 {
			t.Fatalf("%s: the card fits at 60x8; the test needs a shorter window:\n%s", name, h.screen())
		}
		h.key("y")
		h.has("the window is too short to show what it asks")
		if len(h.api.sends) != 0 {
			t.Errorf("%s: y sent %+v with the card hidden", name, h.api.sends)
		}
		answers(h, conv)
		h.send(tea.WindowSizeMsg{Width: 80, Height: 24})
		h.key("y")
		if len(h.api.sends) != 1 {
			t.Errorf("%s: y sent nothing once the card was shown", name)
		}
	}
}

// An option's description is drawn after its label, as the server's own
// reply writes it.
func TestOptionDescriptions(t *testing.T) {
	q := &client.Attention{Kind: "question", Question: "Which database?", Options: []client.AttentionOption{
		{Label: "Postgres", Description: "the cluster's, shared"}, {Label: "SQLite", Description: "a file in the workspace"}}}
	h := opened(t, prompted(q))
	h.says("1) Postgres (the cluster's, shared)   2) SQLite (a file in the workspace)")
	h.has("1-2 choose")
}

// A prompt or an offer the window cuts takes no answer: it says a taller
// window shows it all, its keys line offers none, and the keys answer
// nothing, so no command and no option is chosen unseen. The transcript
// keeps its fewest lines. Taller, it is whole and answers again.
func TestACardCutByTheWindowTakesNoAnswer(t *testing.T) {
	long := offered()
	long.Confirmations[0].Command = strings.Repeat("a long part of the command ", 30)
	many := permission()
	for i := 0; i < 6; i++ {
		many.Options = append(many.Options, client.AttentionOption{Label: "another rather long option label to wrap the line"})
	}
	detail := permission()
	detail.Detail = strings.Repeat("a line of a long command\n", 20)
	for name, conv := range map[string]func() *client.Conversation{
		"a long command": func() *client.Conversation { return long },
		"many options":   func() *client.Conversation { return prompted(many) },
		"a long detail":  func() *client.Conversation { return prompted(detail) },
		"a short window": func() *client.Conversation { return prompted(permission()) },
	} {
		h := opened(t, conv())
		height := 15
		if name == "a short window" {
			height = 12
		}
		h.send(tea.WindowSizeMsg{Width: 60, Height: height})
		h.has("a taller window shows it all", "a taller window to answer")
		h.lacks("y yes", "choose")
		if card := h.rowOf("a taller window shows it all"); card < 1+minBody {
			t.Errorf("%s: the transcript has fewer than %d lines:\n%s", name, minBody, h.screen())
		}
		for _, k := range []string{"y", "n", "1", "r"} {
			h.key(k)
			h.has("the window is too short to show what it asks")
		}
		if len(h.api.sends) != 0 || h.m.composing {
			t.Errorf("%s: answered a card cut by the window: %+v", name, h.api.sends)
		}
		answers(h, conv)
		h.send(tea.WindowSizeMsg{Width: 120, Height: 60})
		h.lacks("a taller window")
		h.key("y")
		if len(h.api.sends) != 1 {
			t.Errorf("%s: y sent nothing once the card was whole:\n%s", name, h.screen())
		}
	}
}

// A long title, heading or key line is wrapped, not cut by the window:
// what the card counts as on screen is.
func TestLongCardLinesAreWrapped(t *testing.T) {
	a := permission()
	a.Title = "Bash command with a title long enough to need more than one line at sixty columns"
	h := opened(t, prompted(a))
	h.send(tea.WindowSizeMsg{Width: 60, Height: 40})
	h.says(a.Title)
	h.says("1-3 choose y yes n no r reply with text a attach instead")
	h.key("y")
	if len(h.api.sends) != 1 {
		t.Errorf("the whole card answered nothing:\n%s", h.screen())
	}

	c := offered()
	c.Confirmations[0].TargetName = "a-machine-with-a-name-long-enough-to-wrap-the-heading"
	h = opened(t, c)
	h.send(tea.WindowSizeMsg{Width: 60, Height: 40})
	// A name without spaces is broken where the window ends: all of it
	// is on screen.
	nospace := func(s string) string { return strings.Join(strings.Fields(s), "") }
	if want := "?Runthiscommandona-machine-with-a-name-long-enough-to-wrap-the-heading?"; !strings.Contains(nospace(h.screen()), want) {
		t.Errorf("the heading isn't all on screen:\n%s", h.screen())
	}
	for _, l := range h.lines() {
		if ansi.StringWidth(l) > 60 {
			t.Errorf("a line wider than the window: %q", l)
		}
	}
}

// A yes typed while an offer is shown answers that offer, by its id: one
// the server no longer waits on, or a newer one, runs nothing. Any other
// message goes without one, as a message.
func TestATypedYesAnswersTheOfferShown(t *testing.T) {
	for text, want := range map[string]bool{"yes": true, " Yes, please! ": true, "run it": true, "Install it": false, "yes but not now": false, "deploy the app": false} {
		h := opened(t, offered())
		id := h.m.st.confirmations[0].ID
		h.api.send = queued("d2")
		h.key("i")
		h.typeText(text)
		h.key("enter")
		got := h.lastSend()
		if got.Message != text || (got.ConfirmationID == id) != want || (!want && got.ConfirmationID != "") {
			t.Errorf("%q sent %+v, want the offer's id %v", text, got, want)
		}
	}
}

// What the composer sends answers a prompt, and a yes an offer: neither
// goes while the window cuts the card. A message that only declines an
// offer still goes.
func TestATypedAnswerToACardCutByTheWindowWaits(t *testing.T) {
	longPrompt := func() *client.Conversation {
		a := permission()
		a.Detail = strings.Repeat("a line of a long command\n", 20)
		return prompted(a)
	}
	longOffer := func() *client.Conversation {
		c := offered()
		c.Confirmations[0].Command = strings.Repeat("a long part of the command ", 30)
		return c
	}
	for _, tc := range []struct {
		name, text string
		conv       func() *client.Conversation
		sent       bool
	}{
		{"prompt", "use kubectl rollout status instead", longPrompt, false},
		{"offer yes", "yes", longOffer, false},
		{"offer other", "deploy the app", longOffer, true},
	} {
		h := opened(t, tc.conv())
		h.api.send = queued("d2")
		h.key("i")
		h.typeText(tc.text)
		h.send(tea.WindowSizeMsg{Width: 60, Height: 15})
		if h.m.cardWhole {
			t.Fatalf("%s: the card is whole at 60x15; the test needs it cut:\n%s", tc.name, h.screen())
		}
		h.key("enter")
		if sent := len(h.api.sends) == 1; sent != tc.sent {
			t.Errorf("%s: sent %v (%+v), want %v", tc.name, sent, h.api.sends, tc.sent)
		}
		if !tc.sent {
			h.says("the window is too short to show what it asks")
		}
	}
}

// A typed message waits while the agent is at a prompt the client hasn't
// fetched: it would answer it unseen. It goes once the prompt shows.
func TestATypedMessageWaitsForANewPrompt(t *testing.T) {
	h := opened(t, prompted(permission()))
	h.api.send = queued("d2")
	h.key("r")
	h.typeText("use kubectl rollout status instead")
	h.hold()
	h.event(client.StreamEvent{Type: client.EventTaskUpdate, Task: &client.TaskUpdate{TaskID: "t1", Status: client.TaskNeedsAttention, UpdatedAt: at(8 * time.Minute)}})
	h.key("enter")
	h.says("the agent is at a new prompt: answer once it shows")
	if len(h.api.sends) != 0 {
		t.Fatalf("sent %+v before the new prompt was fetched", h.api.sends)
	}
	h.api.conv = func(client.Page) (*client.Conversation, error) {
		c := prompted(permission())
		c.Tasks[0].UpdatedAt = at(8 * time.Minute)
		return c, nil
	}
	h.release()
	h.has("is asking")
	h.key("enter")
	if got := h.lastSend(); got.Message != "use kubectl rollout status instead" {
		t.Errorf("sent %+v once the prompt showed", got)
	}
}

// A yes to the offer the last turn ended on carries its id even once the
// offer has expired, so the server says so rather than take the yes as a
// request. After another message, a yes is just a message.
func TestATypedYesKeepsTheOfferItAnswers(t *testing.T) {
	for name, want := range map[string]bool{"expired": true, "a message sent since": false} {
		c := offered()
		id := c.Confirmations[0].ID
		if want {
			c.Confirmations[0].ExpiresAt = at(9 * time.Minute)
			c.Confirmations[0].Status = "expired"
		} else {
			c.Messages = append(c.Messages, userMsg("m3", "d2", "something else", 7*time.Minute))
			c.Dispatches = append(c.Dispatches, client.Dispatch{DispatchID: "d2", Status: client.DispatchSucceeded, CreatedAt: at(7 * time.Minute)})
		}
		h := opened(t, c)
		h.lacks("Run this command")
		h.api.send = queued("d3")
		h.key("i")
		h.typeText("yes")
		h.key("enter")
		if got := h.lastSend(); (got.ConfirmationID == id) != want {
			t.Errorf("%s: sent %+v, want the offer's id %v", name, got, want)
		}
	}
}

// Whole means every line of it on screen, its keys too when they wrap:
// at any height a card that answers is drawn in full.
func TestAWholeCardHasAllItsKeys(t *testing.T) {
	for height := 15; height <= 40; height++ {
		h := opened(t, prompted(permission()))
		h.send(tea.WindowSizeMsg{Width: 50, Height: height})
		if !h.m.cardWhole {
			continue
		}
		var keys []string
		for _, l := range h.m.cardShown {
			keys = append(keys, strings.TrimSpace(ansi.Strip(l)))
		}
		if got := strings.Join(keys, " "); !strings.Contains(got, "a attach instead") || !strings.Contains(got, "1-3 choose") {
			t.Errorf("at 50x%d the card answers but its keys are cut:\n%s", height, strings.Join(h.m.cardShown, "\n"))
		}
	}
}

// A usage limit's reason is drawn in full: its reset time is at the end,
// after names that can be long, and comes before the pane's output.
func TestAUsageLimitShowsItsResetTime(t *testing.T) {
	reason := `agent "claude-code" on build-machine-with-a-rather-long-name-in-the-lab hit its usage limit, resets 5pm (Europe/Amsterdam)`
	c := failed(client.ClassAgentRateLimited, reason, strings.Repeat("a line of the pane\n", 10))
	h := opened(t, c)
	h.send(tea.WindowSizeMsg{Width: 60, Height: 15})
	h.says("resets 5pm (Europe/Amsterdam)")
}
