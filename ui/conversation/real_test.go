package conversation_test

// The screen as a root model would run it: in a real Bubble Tea program
// (keys read as bytes from its input, its commands run by its loop),
// with the real client, against a real api.Server from the pinned
// server module (api/apitest). The other tests feed the screen its
// messages by hand; this one checks that the pieces meet.

import (
	"bytes"
	"context"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/Loomux/server/api/apitest"
	"github.com/Loomux/server/registry"
	"github.com/charmbracelet/x/ansi"

	"github.com/Loomux/tui/client"
	"github.com/Loomux/tui/ui/conversation"
)

// root is the least a root model does with the screen: it uses only what
// the package exports.
type root struct {
	screen *conversation.Model

	mu        sync.Mutex
	view      string
	left      bool
	signedOut error
	// signedOutC carries the SignedOutMsg's error: a test waits for the
	// message itself, not for the frame the model drew before it.
	signedOutC chan error
}

func (r *root) Init() tea.Cmd { return r.screen.Init() }

func (r *root) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case conversation.BackMsg:
		r.screen.Close()
		r.mu.Lock()
		r.left = true
		r.mu.Unlock()
		return r, tea.Quit
	case conversation.SignedOutMsg:
		r.mu.Lock()
		r.signedOut = msg.Err
		r.mu.Unlock()
		select {
		case r.signedOutC <- msg.Err:
		default:
		}
		return r, nil
	}
	_, cmd := r.screen.Update(msg)
	return r, cmd
}

func (r *root) View() tea.View {
	s := r.screen.View()
	r.mu.Lock()
	r.view = ansi.Strip(s)
	r.mu.Unlock()
	v := tea.NewView(s)
	v.AltScreen = true
	return v
}

func (r *root) shown() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.view
}

// program is a running program and the pipe its keys are typed into.
type program struct {
	t    *testing.T
	root *root
	keys io.Writer
	done chan error
	// exited closes once p.Run has returned (done carries its error once).
	exited chan struct{}
}

// run starts the screen of conversation id at 80x24 and stops it when
// the test ends.
func run(t *testing.T, c *client.Client, id string) *program {
	t.Helper()
	r := &root{signedOutC: make(chan error, 1), screen: conversation.New(conversation.Options{Client: c, ID: id, Profile: "test", Title: "apitest", Width: 80, Height: 24})}
	in, keys := io.Pipe()
	p := tea.NewProgram(r, tea.WithInput(in), tea.WithOutput(&bytes.Buffer{}), tea.WithWindowSize(80, 24), tea.WithoutSignals())
	pr := &program{t: t, root: r, keys: keys, done: make(chan error, 1), exited: make(chan struct{})}
	go func() {
		_, err := p.Run()
		pr.done <- err
		close(pr.exited)
	}()
	t.Cleanup(func() {
		// Kill cancels the program but doesn't wait for its event loop: the
		// screen is closed only once Run has returned, so Close can't race
		// an Update still reading the model.
		p.Kill()
		keys.Close()
		select {
		case <-pr.exited:
			r.screen.Close()
		case <-time.After(20 * time.Second):
			// Not closed: an event loop that is only stalled could still
			// resume and race Close.
			t.Error("the program didn't stop; the screen is left open")
		}
	})
	return pr
}

// wait waits until the screen shows every one of texts and none of
// gone.
func (p *program) wait(texts []string, gone ...string) {
	p.t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for {
		s := p.root.shown()
		ok := true
		for _, text := range texts {
			ok = ok && strings.Contains(s, text)
		}
		for _, text := range gone {
			ok = ok && !strings.Contains(s, text)
		}
		if ok {
			return
		}
		if time.Now().After(deadline) {
			p.t.Fatalf("the screen never showed %q without %q:\n%s", texts, gone, s)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (p *program) typeKeys(keys string) {
	p.t.Helper()
	if _, err := io.WriteString(p.keys, keys); err != nil {
		p.t.Fatal(err)
	}
}

func signedIn(t *testing.T, srv *apitest.Server) *client.Client {
	t.Helper()
	c, err := client.New(srv.URL, srv.SeedLinkedSession("laptop", registry.SessionKindTUI))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestScreenAgainstARealServer(t *testing.T) {
	srv := apitest.New(t)
	c := signedIn(t, srv)
	task := srv.SeedConversation("", "fix the flaky test", "I fixed **two** things.")
	srv.SeedTurn(task, "fix the flaky test", "Fixed.", "$ go test ./...\nok")
	p := run(t, c, task.ConversationID)

	// The conversation, fetched, and the stream, connected.
	p.wait([]string{"loomux · test · apitest", "● live", "fix the flaky test", "I fixed two things.", "awaiting input"}, "**two**", "loading")

	// A message sent from another client: its turn in flight, then the
	// reply, as the stream reports them.
	release := srv.Dispatcher.Block()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if _, err := c.Send(ctx, client.SendRequest{ConversationID: task.ConversationID, Message: "and the nightly?"}); err != nil {
		t.Fatal(err)
	}
	p.wait([]string{"and the nightly?", "◐ working"})
	release()
	p.wait([]string{"and the nightly?", "loomux ·", "ok"}, "◐ working", "◐ queued")
	if n := strings.Count(p.root.shown(), "and the nightly?"); n != 1 {
		t.Errorf("the message shows %d times:\n%s", n, p.root.shown())
	}

	// A task stopping at a prompt.
	srv.SetTaskStatus(task.ID, registry.TaskStatusNeedsAttention, &registry.Attention{Kind: "permission", Title: "Bash command", Question: "Do you want to proceed?"})
	p.wait([]string{"▲ needs attention", "Bash command"}, "awaiting input")

	// The keys, typed: the task's transcript, the help over it, back to
	// the transcript, back to the conversation.
	p.typeKeys("p")
	p.wait([]string{"transcript of", "$ go test ./...", "Fixed."}, "p transcript")
	p.typeKeys("?")
	p.wait([]string{"Keys in a transcript"}, "$ go test ./...")
	p.typeKeys("?")
	p.wait([]string{"$ go test ./..."}, "Keys in a transcript")
	p.typeKeys("\x1b")
	p.wait([]string{"p transcript", "I fixed two things."}, "$ go test ./...")

	// Back leaves the screen: the root is told, and quits here.
	p.typeKeys("\x1b")
	select {
	case err := <-p.done:
		if err != nil {
			t.Errorf("the program ended with %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("back didn't leave the screen")
	}
	p.root.mu.Lock()
	defer p.root.mu.Unlock()
	if !p.root.left || p.root.signedOut != nil {
		t.Errorf("left = %v, signedOut = %v, want the root told BackMsg only", p.root.left, p.root.signedOut)
	}
}

// The composer against the server: a message sent with enter, a second
// one refused while the first is in flight (and kept), the first
// cancelled after a yes, then the second sent again.
func TestComposerAgainstARealServer(t *testing.T) {
	srv := apitest.New(t)
	c := signedIn(t, srv)
	task := srv.SeedConversation("", "fix the flaky test", "Done.")
	p := run(t, c, task.ConversationID)
	p.wait([]string{"● live", "Done."})

	release := srv.Dispatcher.Block()
	defer release()
	p.typeKeys("i")
	p.wait([]string{"enter sends"})
	p.typeKeys("first\x1b\rquestion\r") // alt+enter between the lines
	p.wait([]string{"first", "question", "◐ "}, "sending…")

	p.typeKeys("second\r")
	p.wait([]string{"not sent: a turn is in flight", "> second"})

	p.typeKeys("\x03") // ctrl+c, while writing
	p.wait([]string{"cancel the turn in flight? y/N"})
	p.typeKeys("y")
	p.wait([]string{"✗ the turn failed"}, "◐ ")

	release()
	p.typeKeys("\r")
	p.wait([]string{"you ·", "second", "loomux ·", "ok"}, "◐ ", "> second", "not sent")

	var got []string
	for _, d := range srv.Dispatcher.Dispatches() {
		got = append(got, d.Message)
	}
	if want := []string{"first\nquestion", "second"}; strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("the server ran %q, want %q", got, want)
	}
}

// A new conversation: the screen has no id until its first message, and
// then follows the conversation the server made.
func TestNewConversationAgainstARealServer(t *testing.T) {
	srv := apitest.New(t)
	c := signedIn(t, srv)
	p := run(t, c, "")
	p.wait([]string{"new conversation", "A new conversation", "enter sends"})
	p.typeKeys("hello\r")
	p.wait([]string{"● live", "you ·", "hello", "loomux ·", "ok"}, "A new conversation")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	page, err := c.Conversations(ctx, 0)
	if err != nil || len(page.Conversations) != 1 {
		t.Fatalf("the server's conversations: %+v, %v; want the new one", page, err)
	}
	conv, err := c.Conversation(ctx, page.Conversations[0].ConversationID, client.Page{})
	if err != nil || len(conv.Messages) != 2 || conv.Messages[0].Content != "hello" {
		t.Errorf("the server's conversation: %+v, %v", conv, err)
	}
}

// Logging out elsewhere ends the session: its stream ends, the reconnect
// is refused with the 401, and the root hears SignedOutMsg.
func TestScreenIsSignedOutWhenItsSessionEnds(t *testing.T) {
	srv := apitest.New(t)
	c := signedIn(t, srv)
	task := srv.SeedConversation("", "fix the flaky test", "Done.")
	p := run(t, c, task.ConversationID)
	p.wait([]string{"● live", "Done."})

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := c.Logout(ctx); err != nil {
		t.Fatal(err)
	}
	p.wait([]string{"signed out", "loomux login", "Done."})
	select {
	case err := <-p.root.signedOutC:
		if !client.Unauthorized(err) {
			t.Errorf("the root heard %v, want SignedOutMsg with the 401", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the root never heard SignedOutMsg")
	}
}

// An older page, against the server's own paging: more messages than one
// fetch asks for, and the first of them reached by scrolling up.
func TestScreenPagesBackThroughARealConversation(t *testing.T) {
	srv := apitest.New(t)
	c := signedIn(t, srv)
	task := srv.SeedConversation("", "the very first message", "the first reply")
	for i := 0; i < 60; i++ {
		srv.SeedMessage(task.ConversationID, registry.MessageRoleAssistant, "a later message", task)
	}
	p := run(t, c, task.ConversationID)
	p.wait([]string{"● live", "a later message"}, "the very first message")

	// g goes to the top of what is loaded and asks for the page before
	// it; once that has arrived, g again reaches the first message.
	p.typeKeys("g")
	p.wait([]string{"↓ more below"}, "scroll up for older messages", "loading older messages")
	p.typeKeys("g")
	p.wait([]string{"the very first message", "the first reply"})
}

// dispatched waits until the server has run n dispatches and returns
// them.
func dispatched(t *testing.T, srv *apitest.Server, n int) []apitest.Dispatch {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if ds := srv.Dispatcher.Dispatches(); len(ds) >= n {
			return ds
		}
		if time.Now().After(deadline) {
			t.Fatalf("the server ran %d dispatches, want %d", len(srv.Dispatcher.Dispatches()), n)
		}
	}
}

// The cards against the server: a prompt answered by its option's
// number, an offer accepted with its id, and a failed task's card from
// the server's own fields.
func TestCardsAgainstARealServer(t *testing.T) {
	srv := apitest.New(t)
	c := signedIn(t, srv)

	prompt := srv.SeedPrompt("", registry.Attention{})
	p := run(t, c, prompt.ConversationID)
	p.wait([]string{"● live", "is asking  (permission)", "rm -rf build/", "1) Yes   2) No", "1-2 choose  y yes  n no"})
	p.typeKeys("2")
	if d := dispatched(t, srv, 1)[0]; d.Message != "2" || d.ConversationID != prompt.ConversationID || d.ConfirmationID != "" {
		t.Errorf("the server ran %+v, want the answer 2 in the prompt's conversation", d)
	}

	task := srv.SeedConversation("", "restart the web server", "I'd run a command for that.")
	offer := srv.SeedOffer(registry.Confirmation{ConversationID: task.ConversationID, Command: "systemctl restart nginx", TargetName: "box-1"})
	p = run(t, c, task.ConversationID)
	p.wait([]string{"● live", "? Run this command on box-1?", "systemctl restart nginx", "y yes  n no"})
	p.typeKeys("y")
	if d := dispatched(t, srv, 2)[1]; d.Message != "yes" || d.ConfirmationID != offer.ID || d.ConversationID != task.ConversationID {
		t.Errorf("the server ran %+v, want yes to offer %s", d, offer.ID)
	}
	p.wait([]string{"yes", "loomux ·", "ok"}, "Run this command")

	gone := srv.SeedFailedTask("", registry.ErrorClassLoginRequired, `agent "claude-code" on apitest isn't signed in`)
	p = run(t, c, gone.ConversationID)
	p.wait([]string{"● live", "needs signing in  (login_required)", `isn't signed in`, "a attach to sign in"})
}
