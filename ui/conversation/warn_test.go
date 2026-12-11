package conversation

// A warn profile (the design's "Production profile"): the header names
// it in a warning colour, and a message, an answer and a take back each
// ask "on prod: … Continue?" first. Reading asks nothing.

import (
	"slices"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/Loomux/tui/client"
	"github.com/Loomux/tui/config/keymap"
)

// onProd opens conv on profile prod, marked warn.
func onProd(t *testing.T, conv *client.Conversation) *harness {
	t.Helper()
	return opened(t, conv, func(o *Options) { o.Profile, o.Warn = "prod", true })
}

// The header colour per profile: a warn profile's name is drawn as a
// badge in the warning colour, with ⚠; any other profile's plainly.
func TestHeaderColourPerProfile(t *testing.T) {
	h := onProd(t, fixture())
	header := strings.Split(h.m.View(), "\n")[0]
	if !strings.Contains(header, WarnBadge.Render(" ⚠ prod ")) {
		t.Errorf("a warn profile's header = %q, want its name in the warning badge", header)
	}
	h.has("loomux ·  ⚠ prod  · cc-hub")

	h = opened(t, fixture(), func(o *Options) { o.Profile = "test" })
	header = strings.Split(h.m.View(), "\n")[0]
	if strings.Contains(header, "⚠") || strings.Contains(header, WarnBadge.Render(" test ")) {
		t.Errorf("a plain profile's header = %q, want no warning", header)
	}
	h.has("loomux · test · cc-hub")
}

// A message asks before it goes: a no keeps the draft and sends nothing,
// a yes sends it.
func TestWarnAsksBeforeSending(t *testing.T) {
	h := onProd(t, fixture())
	h.api.send = queued("d2")
	h.key("i")
	h.typeText("restart it")
	h.key("enter")
	h.has("on prod: send this message. Continue? y/N")
	if len(h.api.sends) != 0 {
		t.Fatalf("sent before the yes: %v", h.api.sends)
	}
	h.key("n")
	h.has("not sent", "> restart it")
	if len(h.api.sends) != 0 {
		t.Fatalf("sent after a no: %v", h.api.sends)
	}

	h.key("enter")
	h.has("on prod: send this message. Continue?")
	h.key("y")
	if len(h.api.sends) != 1 || h.lastSend().Message != "restart it" {
		t.Errorf("sends = %+v, want the message once", h.api.sends)
	}
}

// While it asks, a key is the answer: it doesn't reach the draft, and a
// paste is dropped.
func TestWarnQuestionTakesTheNextKey(t *testing.T) {
	h := onProd(t, fixture())
	h.key("i")
	h.typeText("hi")
	h.key("enter")
	h.key("x")
	h.has("not sent", "> hi")
	h.lacks("> hix")
}

// Without warn, nothing asks.
func TestNoWarnSendsAtOnce(t *testing.T) {
	h := opened(t, fixture())
	h.api.send = queued("d2")
	h.key("i")
	h.typeText("hi")
	h.key("enter")
	h.lacks("Continue?")
	if len(h.api.sends) != 1 {
		t.Errorf("sends = %v, want one", h.api.sends)
	}
}

// An answer to a card is a message too: it asks, naming the answer.
func TestWarnAsksBeforeAnswering(t *testing.T) {
	h := onProd(t, prompted(permission()))
	answers(h, func() *client.Conversation { return prompted(permission()) })
	h.key("1")
	h.has(`on prod: answer "1". Continue? y/N`)
	h.key("n")
	h.has("not answered")
	if len(h.api.sends) != 0 {
		t.Fatalf("answered after a no: %v", h.api.sends)
	}
	h.key("1")
	h.key("y")
	if len(h.api.sends) != 1 || h.lastSend().Message != "1" {
		t.Errorf("sends = %+v, want 1 once", h.api.sends)
	}

	// An offer's yes asks too.
	h = onProd(t, offered())
	answers(h, offered)
	h.key("y")
	h.has(`on prod: answer "yes" to the offer. Continue?`)
	h.key("y")
	if len(h.api.sends) != 1 || h.lastSend().ConfirmationID != "offer-1" {
		t.Errorf("sends = %+v, want the offer's yes", h.api.sends)
	}
}

// The yes answers the card it was asked about: if another prompt shows
// by then, nothing is sent.
func TestWarnAnswerGoesOnlyToTheCardAsked(t *testing.T) {
	h := onProd(t, prompted(permission()))
	answers(h, func() *client.Conversation { return prompted(permission()) })
	h.key("1")
	h.has(`answer "1"`)
	other := permission()
	other.Title, other.Detail = "Write file", "/etc/hosts"
	h.api.conv = func(client.Page) (*client.Conversation, error) { return prompted(other), nil }
	h.event(client.StreamEvent{Type: client.EventMessageAdded})
	h.has("Write file")
	h.key("y")
	if len(h.api.sends) != 0 {
		t.Errorf("sent %v to a prompt that wasn't asked about", h.api.sends)
	}
	h.has("what it asks changed while you confirmed")
}

// A take back asks; a no takes nothing back.
func TestWarnAsksBeforeTakingBack(t *testing.T) {
	held := fixture()
	held.Tasks[0].Status = client.TaskHumanTakeover
	held.Tasks[0].Hold = &client.Hold{ID: "h1", TaskID: "t1", Mode: client.ModeDrive}
	h := onProd(t, held)
	h.api.release = func(id string) (*client.Release, error) {
		return &client.Release{TaskID: id, Status: client.TaskAwaitingInput}, nil
	}
	h.key("T")
	h.has("on prod: take it back from the terminal driving it. Continue? y/N")
	h.key("n")
	h.has("not taken back")
	if len(h.api.releases) != 0 {
		t.Fatalf("released %v after a no", h.api.releases)
	}
	h.key("T")
	h.key("y")
	if !slices.Equal(h.api.releases, []string{"t1"}) {
		t.Errorf("released %v, want t1", h.api.releases)
	}
}

// A question longer than the window is cut to it, never wrapped into
// another line.
func TestWarnQuestionFitsTheWidth(t *testing.T) {
	h := opened(t, fixture(), func(o *Options) { o.Profile, o.Warn, o.Width = "production-eu-west-1", true, 40 })
	h.key("i")
	h.typeText("hi")
	h.key("enter")
	lines := h.lines()
	if last := lines[len(lines)-1]; !strings.HasPrefix(last, " on production-eu-west-1") || ansi.StringWidth(last) > 40 {
		t.Errorf("footer = %q, want the question cut to 40 columns", last)
	}
}

// Enter bound to yes never confirms: the send's question comes up on
// enter, and a second enter (or space, or tab) must not send (the review
// of #55). The question's yes is then y, and says so.
func TestWarnEnterNeverConfirms(t *testing.T) {
	keys, err := keymap.New(map[string][]string{"yes": {"enter", "space"}})
	if err != nil {
		t.Fatal(err)
	}
	h := opened(t, fixture(), func(o *Options) { o.Profile, o.Warn, o.Keys = "prod", true, keys })
	h.api.send = queued("d2")
	h.key("i")
	h.typeText("restart it")
	for _, k := range []string{"enter", "space", "tab"} {
		h.key("enter")
		h.has("on prod: send this message. Continue? y/N")
		h.key(k)
		if len(h.api.sends) != 0 {
			t.Fatalf("%s sent: %v", k, h.api.sends)
		}
		h.has("not sent")
	}
	h.key("enter")
	h.key("y")
	if len(h.api.sends) != 1 {
		t.Errorf("y didn't send: %v", h.api.sends)
	}
}

func TestConfirmKeys(t *testing.T) {
	for _, tc := range []struct {
		yes  []string
		want []string
	}{
		{nil, []string{"y"}},
		{[]string{"y"}, []string{"y"}},
		{[]string{"Y", "z"}, []string{"Y", "z"}},
		{[]string{"enter"}, []string{"y"}},
		{[]string{"enter", "Z"}, []string{"Z"}},
		{[]string{"space", "tab", "ctrl+y", "alt+y", "f1"}, []string{"y"}},
	} {
		keys := keymap.Default()
		if tc.yes != nil {
			var err error
			if keys, err = keymap.New(map[string][]string{"yes": tc.yes}); err != nil {
				t.Fatalf("%v: %v", tc.yes, err)
			}
		}
		if got := ConfirmKeys(keys); !slices.Equal(got, tc.want) {
			t.Errorf("yes = %q: ConfirmKeys = %q, want %q", tc.yes, got, tc.want)
		}
	}
}

// With nothing to take back there is nothing to ask.
func TestWarnTakeBackOfNothingAsksNothing(t *testing.T) {
	h := onProd(t, fixture())
	h.key("T")
	h.has("nothing to take back")
	h.lacks("Continue?")
}

// Reading asks nothing: scrolling, the transcript and the help work as
// on any profile.
func TestWarnReadingAsksNothing(t *testing.T) {
	h := onProd(t, fixture())
	for _, k := range []string{"k", "j", "?", "esc"} {
		h.key(k)
		h.lacks("Continue?")
	}
}
