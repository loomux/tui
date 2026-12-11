package ui

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/Loomux/tui/attach"
	"github.com/Loomux/tui/client"
	"github.com/Loomux/tui/config/keymap"
	"github.com/Loomux/tui/ui/conversation"
)

// Attaching from the screens (the design's "Attach to a live agent and
// detach" and "Suspending and resuming the TUI"). The attach key on a
// conversation attaches to its open agent task, in one of two ways:
//
//   - inline: the screens take the hold, hand the terminal to the attach
//     routine (package attach) and come back when it has released the
//     hold. The hold's heartbeat is the routine's own goroutine, so it
//     runs while the screens are suspended.
//   - window, inside tmux: a new tmux window runs `loomux attach --task
//     ID`, which takes, renews and releases the hold on its own. The
//     screens stay up in their window.
//
// The watch key does the same with a watch hold and the read-only
// command (--watch for the window's `loomux attach`). When the person
// detaches from a watch, the attach asks on the terminal whether to
// drive the task now. The attach key on a task the list opened a watch
// window for closes that window first: its read-only client goes before
// a writable one comes.
//
// What can't be attached to is said on screen: who holds the task, with a
// question before it is taken from them; the server's command as text for
// a server that can't attach yet; the commands and why when this machine
// can run none; why a task can't be watched.

// AttachAPI is what attaching asks the server. A *client.Client is one.
type AttachAPI interface {
	attach.API
	Conversation(ctx context.Context, id string, page client.Page) (*client.Conversation, error)
}

// The attach modes: the config's [attach] mode.
const (
	AttachAuto   = "auto"   // a window inside tmux, else inline
	AttachInline = "inline" // always on this terminal
	AttachWindow = "window" // a tmux window; without tmux, inline
)

// Attach is how the attach key attaches.
type Attach struct {
	API AttachAPI
	// Config chooses among the server's attach commands.
	Config attach.Config
	// Mode is AttachAuto (also when empty), AttachInline or AttachWindow.
	Mode string
	// InTmux says the screens run inside tmux: there is a tmux to open a
	// window in.
	InTmux bool
	// Window is the command a tmux window runs to attach, up to the task:
	// this program, "attach" and the profile. "--task ID" is added.
	Window []string
	// WindowEnv are the NAME=value settings of this program's environment
	// that the window's command must have as they are here: a tmux window
	// starts from the tmux server's environment, not from this program's.
	// One that is unset here is given empty, so the tmux server's own
	// value for it isn't used.
	WindowEnv []string
}

// starting is an attach on its way: from the key until the terminal is
// handed over or a window is open. One at a time.
type starting struct {
	// ctx bounds its requests. It is cancelled only when the start has
	// settled, or when Close has waited long enough: a takeover on its
	// way is left to finish, because its answer is the only way to learn
	// the hold to give back.
	ctx    context.Context
	cancel context.CancelFunc
	// cancelled: esc stopped it, and what its request in flight answers
	// is only cleaned up.
	cancelled bool

	conv  string // the conversation
	name  string // its workspace's name: the window's
	ws    string // its conversation's workspace id
	task  string // its task, once known
	force bool   // take the task from the session that holds it
	watch bool   // a watch: a watch hold and the read-only command
	// closeFirst is the list's watch window on the task, which a drive
	// closes before it attaches.
	closeFirst string
	// waitName: attachNow stopped for the names: gotNames goes on with it.
	waitName bool
	// preface is a line for the terminal before the attach's own: why it
	// attaches here and not in a window.
	preface string
}

// held keeps the session of a hold taken and not yet attached with, so
// that whatever ends the screens first can give it back.
type held struct {
	mu   sync.Mutex
	sess *attach.Session
}

func (h *held) put(s *attach.Session) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.sess = s
}

func (h *held) take() *attach.Session {
	h.mu.Lock()
	defer h.mu.Unlock()
	s := h.sess
	h.sess = nil
	return s
}

// opened keeps the id of a tmux window opened and not yet shown as such
// by the list, so that whatever ends the screens first can close it
// again.
type opened struct {
	mu sync.Mutex
	id string
}

func (o *opened) put(id string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.id = id
}

func (o *opened) take() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	id := o.id
	o.id = ""
	return id
}

// closeWatchWindow returns what closes the list's watch window that a
// start's drive replaces, once: nothing if there is none. The window is
// gone already if the person closed it, which is no error: tmux gives no
// window's id twice.
func (a *App) closeWatchWindow(st *starting) func(context.Context) {
	id, closeWindow := st.closeFirst, a.closeWindow
	st.closeFirst = ""
	return func(ctx context.Context) {
		if id != "" {
			_ = closeWindow(ctx, id)
		}
	}
}

// dialog is text in the list's place: what an attach has to say that a
// footer line can't hold. With yes it is a question: the yes key answers
// it, any other key is a no. Without, it is text to read: the list's
// movement keys scroll it when it doesn't fit, and any other key closes
// it.
type dialog struct {
	lines []string
	yes   func() tea.Cmd
	no    func()
	// does and doesnt are the footer's words for the yes and the no:
	// "take it over" and "leave it" when empty.
	does, doesnt string
	// offset is the first of its wrapped lines on screen.
	offset int
}

type (
	// taskMsg is the conversation's task, found.
	taskMsg struct {
		st   *starting
		task client.Task
		ok   bool
		err  error
	}
	// windowMsg is tmux's answer to the new window. Its id is in
	// App.window.
	windowMsg struct {
		st  *starting
		err error
	}
	// takenMsg is the takeover's answer. The session is in App.held.
	takenMsg struct {
		st  *starting
		err error
	}
	// gaveBackMsg is the release of a hold taken for an attach that isn't
	// happening: err, the whole release outcome (its release failure and
	// any 401 the heartbeat saw), also kept in App.unshown until said,
	// after lead.
	gaveBackMsg struct {
		err  error
		lead string
	}
	// attachedMsg is the attach, over: the terminal is the screens' again.
	attachedMsg struct {
		res attach.Result
		err error
		// sig is the signal that ended it, if one did.
		sig os.Signal
		// notRun: the terminal couldn't be handed over, so the attach
		// didn't run (err says why), and its hold is still held.
		notRun bool
		// watch: the attach that ended was a watch; upgrade: the watch
		// ended for a drive, which err says couldn't be had.
		watch, upgrade bool
	}
)

// startAttach is the attach key on the list, and with watch its watch
// key.
func (a *App) startAttach(watch bool) tea.Cmd {
	it, ok := a.home.current()
	if !ok {
		return nil
	}
	return a.startAttachTo(it.ConversationID, it.WorkspaceID, it.workspace, watch)
}

// startAttachTo attaches to conversation conv's agent, or with watch
// watches it: the attach and watch keys on the list, and a
// conversation's (conversation.AttachMsg). ws is the conversation's
// workspace, if known, and name what the screens call it.
func (a *App) startAttachTo(conv, ws, name string, watch bool) tea.Cmd {
	if name == "" && ws != "" {
		name = workspaceName(ws, a.names)
	}
	switch {
	case conv == "":
		return nil
	case a.attach == nil || a.attach.API == nil:
		a.notice = "attaching isn't set up"
		return nil
	case a.starting != nil:
		return nil // one at a time
	}
	ctx, cancel := context.WithCancel(context.Background())
	st := &starting{ctx: ctx, cancel: cancel, conv: conv, name: name, ws: ws, watch: watch}
	a.starting = st
	a.notice = st.doing() + "…"
	api := a.attach.API
	a.work.Start()
	return func() tea.Msg {
		defer a.work.Done()
		ctx, cancel := context.WithTimeout(st.ctx, requestTimeout)
		defer cancel()
		conv, err := api.Conversation(ctx, st.conv, client.Page{Limit: 1})
		if err != nil {
			a.keep401(err)
			return taskMsg{st: st, err: err}
		}
		task, ok := attach.TaskOf(conv.Tasks)
		return taskMsg{st: st, task: task, ok: ok}
	}
}

// doing is what a start does, in words.
func (st *starting) doing() string {
	if st.watch {
		return "watching"
	}
	return "attaching"
}

// settle ends a start: another may begin.
func (a *App) settle(st *starting) {
	if a.starting == st {
		a.starting = nil
	}
	st.cancel()
}

// signOutOnAttach401 is signOutOn401 for an attach's error: a release
// failure it carries stays the footer's warning, since its hold may be
// held until the lease runs out.
func (a *App) signOutOnAttach401(err error) bool {
	if !client.Unauthorized(err) {
		return false
	}
	var rel *attach.ReleaseError
	if errors.As(err, &rel) {
		a.notice = "signed out, but " + clean(rel.Error())
	}
	a.signOut(err)
	return true
}

// attachUpdate handles the attach's own messages.
func (a *App) attachUpdate(msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case taskMsg:
		return a.gotTask(msg)
	case windowMsg:
		return a.gotWindow(msg)
	case takenMsg:
		return a.gotTaken(msg)
	case attachedMsg:
		return a.gotAttached(msg)
	case gaveBackMsg:
		if msg.err != nil {
			a.unshown.Said(msg.err)
			a.notice = msg.lead + clean(msg.err.Error())
			a.signOutOnAttach401(msg.err)
		}
	}
	return nil
}

func (a *App) gotTask(msg taskMsg) tea.Cmd {
	st := msg.st
	// A 401 is the token's whatever became of the start: an answer can
	// arrive after it was cancelled. It is applied here, or, if the
	// screens end first, by Close.
	if a.signOutOnAttach401(msg.err) {
		a.unshown.Said(msg.err)
		a.settle(st)
		return nil
	}
	if st != a.starting {
		return nil
	}
	switch {
	case st.cancelled:
		a.settle(st)
		return nil
	case msg.err != nil:
		a.settle(st)
		a.notice = "couldn't " + verb(st) + ": " + clean(msg.err.Error())
		return nil
	case !msg.ok:
		a.settle(st)
		a.notice = "no agent to attach to: none of this conversation's agents is open"
		if st.watch {
			a.notice = "no agent to watch: none of this conversation's agents is open"
		}
		return nil
	}
	st.task = msg.task.ID
	// On a warn profile, now that there is something to attach to, the
	// profile's question.
	what, no := "attach to the agent", "not attached"
	if st.watch {
		what, no = "watch the agent, read-only", "not watched"
	}
	if st.name != "" {
		what += " of " + st.name
	}
	return a.ask(what, func() {
		a.settle(st)
		a.notice = no
	}, func() tea.Cmd {
		if st != a.starting || st.cancelled {
			return nil
		}
		if !st.watch {
			// A watch window the list opened on the task goes first.
			st.closeFirst = a.watchWindows[st.task]
			delete(a.watchWindows, st.task)
		}
		return a.attachNow(st)
	})
}

// ask runs do at once on a profile without warn. On a warn profile it
// asks first, in the list's place (the design's "Production profile":
// "on prod: continue? [y/N]"). The yes key runs do; any other key runs
// no.
func (a *App) ask(what string, no func(), do func() tea.Cmd) tea.Cmd {
	if !a.warn {
		return do()
	}
	a.show(&dialog{
		lines: []string{
			fmt.Sprintf("On %s: %s. Continue?", a.profile, what),
			"",
			fmt.Sprintf("%s is a warn profile: sending, attaching, watching and taking back ask first.", a.profile),
		},
		yes:    do,
		no:     no,
		does:   "continue",
		doesnt: "stop",
	})
	return nil
}

// show puts d up in the list's place, unless a question is already on
// screen (the list's, or the open conversation's): its answer is meant
// for that one, and must never go to d. d's own question is then
// refused, as a no that says why; d's text waits until the screen has
// no question.
//
// A question is put up as an answer arrives (a task found, a takeover
// answered), so it can come while the person reads another one: an
// attach's "continue?" over a take back's, a "take it over?" over a
// conversation's "send this?".
func (a *App) show(d *dialog) {
	if !a.questionUp() {
		if a.dialog == nil {
			a.dialog = d
			return
		}
		if d.yes == nil {
			a.later = append(a.later, d)
			return
		}
		a.later = append([]*dialog{a.dialog}, a.later...) // text waits behind a question
		a.dialog = d
		return
	}
	if d.yes == nil {
		a.later = append(a.later, d)
		return
	}
	// Refused, as a no. What it says waits too: shown now, it would
	// take the footer that asks the question on screen.
	before := a.notice
	d.no()
	said := a.notice
	a.notice = before
	a.laterNotice = joinNotice(a.laterNotice, cmp.Or(said, "not done")+": another question was up; answer it, then try again")
}

func joinNotice(a, b string) string {
	if a == "" {
		return b
	}
	return a + "; " + b
}

// questionUp reports whether the screen asks something: the next key is
// its answer.
func (a *App) questionUp() bool {
	return (a.dialog != nil && a.dialog.yes != nil) || (a.conv != nil && a.conv.Asking())
}

// showLater puts up the text that waited behind a question, once none
// is up.
func (a *App) showLater() {
	if a.questionUp() {
		return
	}
	if a.laterNotice != "" {
		a.notice, a.laterNotice = joinNotice(a.notice, a.laterNotice), ""
	}
	if a.dialog == nil && len(a.later) > 0 {
		a.dialog, a.later = a.later[0], a.later[1:]
	}
}

// verb is a start's verb: "attach", or "watch".
func verb(st *starting) string {
	if st.watch {
		return "watch"
	}
	return "attach"
}

// attachNow goes on with a start whose task is known: in a window of its
// own, if one can be opened, or here.
func (a *App) attachNow(st *starting) tea.Cmd {
	at := a.attach
	switch {
	case at.Mode == AttachInline || (at.Mode != AttachWindow && !at.InTmux):
	case !at.InTmux:
		st.preface = "not inside tmux, so there is no window to open: " + st.doing() + " here"
	case len(at.Window) == 0:
		st.preface = "no command for a tmux window: " + st.doing() + " here"
	default:
		// The names may have answered since a was pressed: the window
		// takes the name the list has now, not the stale one it had.
		if st.ws != "" {
			st.name = workspaceName(st.ws, a.names)
		}
		// If the names are still on their way (the list asked for them),
		// wait for that answer rather than name the window after the
		// start of the id; when none is coming, the id's start stands.
		if st.ws != "" && a.names[st.ws] == "" && a.namesBusy {
			st.waitName = true
			return nil
		}
		return a.openWindow(st)
	}
	return a.take(st)
}

// openWindow opens the attach's own tmux window.
func (a *App) openWindow(st *starting) tea.Cmd {
	name := st.name
	argv := append([]string(nil), a.attach.Window...)
	if st.watch {
		argv = append(argv, "--watch")
	}
	argv = append(argv, "--task", st.task)
	env, open, closeFirst := a.attach.WindowEnv, a.newWindow, a.closeWatchWindow(st)
	a.work.Start()
	return func() tea.Msg {
		defer a.work.Done()
		ctx, cancel := context.WithTimeout(st.ctx, requestTimeout)
		defer cancel()
		closeFirst(ctx)
		id, err := open(ctx, name, env, argv)
		if err == nil {
			a.window.put(id)
		}
		return windowMsg{st, err}
	}
}

func (a *App) gotWindow(msg windowMsg) tea.Cmd {
	st := msg.st
	if st != a.starting {
		return nil
	}
	switch {
	case st.cancelled:
		a.settle(st)
		// It may have opened all the same. Closed again, its `loomux
		// attach` is hung up, and gives back the hold if it had taken
		// it: nothing attaches after the list said the attach was
		// cancelled.
		id, closeWindow := a.window.take(), a.closeWindow
		if id == "" {
			return nil
		}
		a.work.Start()
		return func() tea.Msg {
			defer a.work.Done()
			ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
			defer cancel()
			_ = closeWindow(ctx, id)
			return nil
		}
	case msg.err != nil:
		// Not the end of the attach: here, then. The watch window, if
		// there was one, is closed already.
		st.preface = "couldn't open a tmux window (" + clean(msg.err.Error()) + "): " + st.doing() + " here"
		return a.take(st)
	}
	// The window is the person's from here: it is shown as open.
	id := a.window.take()
	a.settle(st)
	if st.watch {
		if id != "" {
			a.watchWindows[st.task] = id
		}
		a.notice = "watching in a new tmux window, read-only; detach there to stop, or to drive it"
		return Refresh
	}
	a.notice = "attaching in a new tmux window; it hands the agent back when you detach"
	return Refresh
}

// windowName is a workspace's name as tmux new-window's -n takes it. tmux
// reads -n as a format, and a format can run a shell command: #(command).
// The name is the server's text, so every # is doubled, which tmux reads
// as the character itself. It is cut to 40 characters: a window's name is
// a label.
func windowName(name string) string {
	if name == "" {
		name = "loomux"
	}
	if r := []rune(name); len(r) > 40 {
		name = string(r[:40])
	}
	return strings.ReplaceAll(name, "#", "##")
}

// tmuxNewWindow opens a window of the tmux this program runs in, named
// name, running argv directly (tmux runs several arguments without a
// shell, and reads neither them nor the environment as formats) with env
// set in its environment. It returns the window's id.
func tmuxNewWindow(ctx context.Context, name string, env, argv []string) (string, error) {
	args := []string{"new-window", "-P", "-F", "#{window_id}", "-n", windowName(name)}
	for _, kv := range env {
		args = append(args, "-e", kv)
	}
	args = append(append(args, "--"), argv...)
	out, err := tmux(ctx, args...)
	return strings.TrimSpace(out), err
}

// tmuxKillWindow closes the window with id, as tmuxNewWindow returned
// it.
func tmuxKillWindow(ctx context.Context, id string) error {
	_, err := tmux(ctx, "kill-window", "-t", id)
	return err
}

// tmux runs a command of the tmux this program runs in. Its error is
// tmux's own first line.
func tmux(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "tmux", args...)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if line, _, _ := strings.Cut(strings.TrimSpace(stderr.String()), "\n"); line != "" {
			return "", fmt.Errorf("tmux %s: %s", args[0], line)
		}
		return "", fmt.Errorf("tmux %s: %w", args[0], err)
	}
	return string(out), nil
}

// take takes the hold. The session waits in a.held for gotTaken, where
// Close finds it if the screens end first. So does a hold Take took and
// couldn't give back, in a.unshown.
func (a *App) take(st *starting) tea.Cmd {
	at, force, watch, closeFirst := a.attach, st.force, st.watch, a.closeWatchWindow(st)
	a.work.Start()
	return func() tea.Msg {
		defer a.work.Done()
		ctx, cancel := context.WithTimeout(st.ctx, requestTimeout)
		defer cancel()
		closeFirst(ctx)
		sess, err := attach.Take(ctx, at.API, st.task, attach.Options{Config: at.Config, Force: force, Watch: watch})
		if err == nil {
			a.held.put(sess)
		}
		// Keep the whole error, not just a release failure: a 401 in it
		// must reach Close if the screens stop before the message does.
		var rel *attach.ReleaseError
		if client.Unauthorized(err) || errors.As(err, &rel) {
			a.unshown.Put(err)
		}
		return takenMsg{st, err}
	}
}

func (a *App) gotTaken(msg takenMsg) tea.Cmd {
	st := msg.st
	// A 401 is the token's whatever became of the start; a release
	// failure beside it stays the footer's warning.
	if a.signOutOnAttach401(msg.err) {
		a.unshown.Said(msg.err)
		a.settle(st)
		return nil
	}
	if st != a.starting {
		return nil // a failed release in it is Close's to say
	}
	// This handler takes the error from here, whether it says it now or
	// signs out with it.
	a.unshown.Said(msg.err)
	// A hold the takeover took and couldn't give back is said here: in
	// the footer after a cancel, else with the rest of the error.
	if st.cancelled {
		a.settle(st)
		var rel *attach.ReleaseError
		if errors.As(msg.err, &rel) {
			a.notice = "attach cancelled, but " + clean(rel.Error())
		}
		return a.giveBack("attach cancelled, but ")
	}
	if msg.err != nil {
		var held *client.Error
		if errors.As(msg.err, &held) && held.Code == client.CodeTaskHeld && !st.force {
			a.askHeld(st, held.Hold)
			return nil
		}
		a.settle(st)
		a.showAttachError(msg.err)
		return nil
	}
	// The terminal goes to the attach routine, which takes the session
	// from a.held when it starts: until then the hold is Close's to give
	// back.
	e := &attachExec{held: &a.held, preface: st.preface, profile: a.profile, warn: a.warn}
	return a.exec(e, func(err error) tea.Msg {
		if err != nil && e.done.err == nil {
			e.done.err = err // the terminal couldn't be released or restored
		}
		// Bubble Tea skips Run when it can't release the terminal.
		e.done.notRun = !e.ran
		return e.done
	})
}

// giveBack releases a hold taken for an attach that isn't happening. A
// release that fails is said in the footer, after lead.
func (a *App) giveBack(lead string) tea.Cmd {
	sess := a.held.take()
	if sess == nil {
		return nil
	}
	a.work.Start()
	return func() tea.Msg {
		defer a.work.Done()
		ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
		defer cancel()
		err := sess.Release(ctx)
		if err != nil {
			a.unshown.Put(err) // for the footer, or for Close if the screens end first
		}
		return gaveBackMsg{err: err, lead: lead}
	}
}

// askHeld puts the question about a task another session holds: taking
// it detaches that client, so it is the person's call.
func (a *App) askHeld(st *starting, hold *client.Hold) {
	a.show(&dialog{
		lines: []string{
			sentence(attach.HeldLine(hold)),
			"",
			"Take it over? That client is detached, and the agent is yours to drive.",
		},
		yes: func() tea.Cmd {
			st.force = true
			a.notice = "attaching…"
			return a.take(st)
		},
		no: func() {
			a.settle(st)
			a.notice = "left with its holder"
		},
	})
}

// showAttachError says why an attach didn't start: the server's commands
// as text where the person may want to run one by hand, and a hold taken
// and not given back with when it runs out; else a line.
func (a *App) showAttachError(err error) {
	var (
		old  *attach.UnsupportedError
		none *attach.NoCommandError
		rel  *attach.ReleaseError
		ro   *attach.WatchUnsupportedError
	)
	switch {
	case errors.As(err, &ro):
		// Nothing ran. The server's text for watch_unsupported can be
		// longer than the footer, and a hold of the wrong mode that
		// couldn't be given back is said too.
		var lines []string
		for _, e := range joined(err) {
			lines = append(lines, sentence(clean(e.Error())), "")
		}
		a.show(&dialog{lines: lines})
	case errors.As(err, &old):
		lines := []string{
			"This server can't attach yet (it has no takeover): upgrade it.",
			"",
			"Until then, to attach by hand (Loomux won't know someone is in the pane, and may type into it):",
			"",
		}
		for _, c := range old.Plan.Commands {
			lines = append(lines, "  "+c.String(), "")
		}
		a.show(&dialog{lines: lines})
	case errors.As(err, &none) && len(none.Skipped) > 0:
		lines := []string{"No attach command can be run from this machine. Nothing was taken.", ""}
		if errors.As(err, &rel) {
			// The commands came with a hold, which couldn't be given back.
			lines = []string{"No attach command can be run from this machine.", "", sentence(clean(rel.Error())), ""}
		}
		for _, s := range none.Skipped {
			lines = append(lines, "  "+s.Line, "    "+s.Reason, "")
		}
		a.show(&dialog{lines: lines})
	case errors.As(err, &rel):
		// A hold taken and not given back (attach.Take joins the two): more
		// than the footer holds.
		var lines []string
		for _, e := range joined(err) {
			text := e.Error()
			if e != error(rel) {
				text = "couldn't attach: " + text
			}
			lines = append(lines, sentence(clean(text)), "")
		}
		a.show(&dialog{lines: lines})
	default:
		a.notice = "couldn't attach: " + clean(err.Error())
	}
}

// joined is err's errors one by one, for an error that joins several
// (errors.Join), else err.
func joined(err error) []error {
	if j, ok := err.(interface{ Unwrap() []error }); ok {
		return j.Unwrap()
	}
	return []error{err}
}

// sentence is s as a sentence of its own: a capital first letter and a
// full stop.
func sentence(s string) string {
	if s == "" {
		return s
	}
	r, n := utf8.DecodeRuneInString(s)
	s = string(unicode.ToUpper(r)) + s[n:]
	if !strings.HasSuffix(s, ".") {
		s += "."
	}
	return s
}

func (a *App) gotAttached(msg attachedMsg) tea.Cmd {
	if st := a.starting; st != nil {
		a.settle(st)
	}
	if msg.notRun {
		// The terminal stayed the screens': the hold taken for the attach
		// is given back.
		a.notice = "couldn't attach: the terminal couldn't be handed over"
		if msg.err != nil {
			a.notice = "couldn't attach: " + clean(msg.err.Error())
		}
		return a.giveBack("couldn't attach, and ")
	}
	// A signal while the attach had the terminal ended the attach, which
	// released the hold on its way out, or says why it couldn't. An
	// interrupt is the person's ctrl+c at the command (ssh asking for a
	// password): the list is back. Any other told the client itself to
	// stop.
	var rel *attach.ReleaseError
	if msg.sig != nil && msg.sig != os.Interrupt {
		// A release that failed on the way out is said once the screens
		// have ended: Close returns it. A 401 in it still drops the token.
		if errors.As(msg.err, &rel) {
			a.unshown.Put(rel)
		}
		a.signOutOn401(msg.err)
		a.quitting = true
		return tea.Quit
	}
	if a.signOutOnAttach401(msg.err) {
		return nil
	}
	switch {
	case msg.sig != nil && errors.As(msg.err, &rel):
		// The release after the interrupt didn't reach the server: the
		// hold stays until its lease runs out.
		a.notice = "attach interrupted: " + clean(rel.Error())
	case msg.sig != nil && msg.err != nil && !errors.Is(msg.err, context.Canceled):
		// Something else ended it too, such as the hold ending another way.
		a.notice = "attach interrupted: " + clean(msg.err.Error())
	case msg.sig != nil:
		a.notice = "attach interrupted: the hold is released"
	case msg.upgrade:
		a.notice = "stopped watching, and couldn't drive it: " + clean(msg.err.Error())
	case msg.err != nil:
		a.notice = clean(msg.err.Error())
	case msg.watch && msg.res.Status != "":
		a.notice = "stopped watching: the watch hold is released, and the task is " + clean(msg.res.Status)
	case msg.watch:
		a.notice = "stopped watching: the watch hold is released"
	case msg.res.Status != "":
		a.notice = "detached: the hold is released and the task is " + clean(msg.res.Status)
	default:
		a.notice = "detached: the hold is released"
	}
	return Refresh
}

// attachKey handles a key the attach has first call on: a dialog's
// answer, and esc while an attach is starting.
func (a *App) attachKey(msg tea.KeyPressMsg) (handled bool, cmd tea.Cmd) {
	if d := a.dialog; d != nil {
		if d.yes == nil {
			if a.scrollDialog(msg) {
				return true, nil
			}
			a.dialog = nil
			return true, nil
		}
		a.dialog = nil
		// The yes key is the keymap's, as on a conversation's cards, but
		// never one that types or sends (conversation.ConfirmKeys).
		if conversation.Confirms(a.keys, msg.String()) {
			return true, d.yes()
		}
		d.no()
		return true, nil
	}
	if st := a.starting; st != nil && !st.cancelled {
		if act, _, ok := a.keys.Lookup(keymap.ListScreen, msg.String()); ok && act == keymap.Back {
			// Its request in flight is left to finish (see starting.ctx);
			// what it answers is cleaned up.
			st.cancelled = true
			a.notice = "attach cancelled"
			if st.waitName {
				// Nothing is in flight but the names, and their answer
				// only updates the list: settle now, so a later attach
				// key starts another start instead of being ignored.
				a.settle(st)
			}
			return true, nil
		}
	}
	return false, nil
}

// dialogLines is the dialog's text, wrapped to the width.
func (a *App) dialogLines() []string {
	lines := []string{""}
	for _, l := range a.dialog.lines {
		indent := len(l) - len(strings.TrimLeft(l, " "))
		for _, w := range strings.Split(ansi.Wrap(l, max(8, a.width-2-indent), ""), "\n") {
			lines = append(lines, " "+strings.Repeat(" ", indent)+strings.TrimLeft(w, " "))
		}
	}
	return lines
}

// dialogOverflow is how many of the dialog's lines don't fit the screen:
// how far it scrolls.
func (a *App) dialogOverflow() int {
	return max(0, len(a.dialogLines())-a.dialogHeight())
}

// dialogHeight is the lines the dialog has: the list's, or over a
// conversation, its window's between its header and its footer.
func (a *App) dialogHeight() int {
	if a.conv != nil {
		return max(1, a.conversationHeight()-2)
	}
	return a.bodyHeight()
}

// dialogBody is the part of the dialog's lines on screen, in the list's
// place, or the conversation's.
func (a *App) dialogBody() []string {
	height := a.dialogHeight()
	lines := a.dialogLines()
	a.dialog.offset = max(0, min(a.dialog.offset, a.dialogOverflow()))
	lines = lines[a.dialog.offset:]
	for len(lines) < height {
		lines = append(lines, "")
	}
	return lines[:height]
}

// scrollDialog scrolls a text that doesn't fit by the list's movement
// keys. It reports false for any other key, and for a text that fits:
// that key closes it.
func (a *App) scrollDialog(msg tea.KeyPressMsg) bool {
	over := a.dialogOverflow()
	if over == 0 {
		return false
	}
	act, _, ok := a.keys.Lookup(keymap.ListScreen, msg.String())
	if !ok {
		return false
	}
	d, page := a.dialog, max(1, a.dialogHeight()-1)
	switch act {
	case keymap.Up:
		d.offset--
	case keymap.Down:
		d.offset++
	case keymap.PageUp:
		d.offset -= page
	case keymap.PageDown:
		d.offset += page
	case keymap.Top:
		d.offset = 0
	case keymap.Bottom:
		d.offset = over
	default:
		return false
	}
	d.offset = max(0, min(d.offset, over))
	return true
}

func (a *App) dialogFooter() string {
	key := func(act keymap.Action) string {
		if k := a.keys.Keys(act); len(k) > 0 {
			return k[0]
		}
		return "?"
	}
	switch {
	case a.dialog.yes != nil:
		does, doesnt := cmp.Or(a.dialog.does, "take it over"), cmp.Or(a.dialog.doesnt, "leave it")
		return faint.Render(fit(" "+bold.Render(conversation.ConfirmKeys(a.keys)[0])+" "+does+"  "+bold.Render(key(keymap.No))+" "+doesnt, a.width))
	case a.dialogOverflow() > 0:
		return faint.Render(fit(" "+bold.Render(key(keymap.Down))+"/"+bold.Render(key(keymap.Up))+" more  any other key closes this", a.width))
	}
	return faint.Render(fit(" any key closes this", a.width))
}

// closeWait is how long Close lets a request on its way finish before
// giving up on it.
const closeWait = 5 * time.Second

// Close ends what an attach left behind when the screens end: it gives
// back a hold taken and not yet attached with, and closes a tmux window
// opened and not yet shown as such. It also closes a conversation still
// open. Call it once the program has stopped.
//
// A request in flight is waited for, closeWait at most: a takeover on its
// way is so because its answer is the only way to learn the hold to give
// back, and any of them, the conversation's included, may answer with the
// API's 401, which Close applies even though no message handler is left
// to. One still unanswered then is abandoned with the attach's context
// and the list's; a hold it did take ends by itself when its lease runs
// out. A command the program stopped before running keeps its count: the
// wait gives up on it rather than hang.
//
// Its error is what the screens had no chance to say: a release that
// didn't reach the server (an *attach.ReleaseError), its own or that of
// an attach a signal ended, and a request's API 401. That hold stays
// until its lease runs out.
func (a *App) Close() error {
	// The conversation's requests end with it, and their answers arrive
	// before the wait below, if they were on their way.
	a.closeConversation()
	if !a.work.Wait(a.closeWait) {
		// What is still on its way is left to answer: its 401, if one
		// had come, is already kept; one not answered by now isn't
		// waited for any longer.
		a.reqCancel()
		if st := a.starting; st != nil {
			st.cancel()
		}
	}
	if st := a.starting; st != nil {
		a.settle(st)
	}
	errs := []error{a.unshown.Take()}
	if sess := a.held.take(); sess != nil {
		ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
		defer cancel()
		errs = append(errs, sess.Release(ctx))
	}
	// A tmux window that opened and that the list never got to show:
	// closed again, like an attach cancelled while it opened.
	if id := a.window.take(); id != "" {
		ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
		defer cancel()
		_ = a.closeWindow(ctx, id)
	}
	err := errors.Join(errs...)
	// A cleanup release's 401 is the stored token's 401 too: drop it
	// before the screens end. The release failure is still returned.
	a.signOutOn401(err)
	return err
}

// attachExec is the attach routine as Bubble Tea runs it with the
// terminal released: takeover done, it runs the command, renews the hold
// and releases it (attach.Session.Run).
type attachExec struct {
	held    *held
	preface string
	// profile and warn word the drive question after a watch.
	profile string
	warn    bool

	in        io.Reader
	out, errw io.Writer
	// ran: Bubble Tea handed the terminal over and called Run.
	ran bool
	// done is what the screens are told when they resume.
	done attachedMsg
}

func (e *attachExec) SetStdin(r io.Reader)  { e.in = r }
func (e *attachExec) SetStdout(w io.Writer) { e.out = w }
func (e *attachExec) SetStderr(w io.Writer) { e.errw = w }

// Run attaches. Bubble Tea doesn't act on signals while it runs, so the
// attach watches them itself: one ends the command and releases the hold.
// Its error travels in done, never as Run's: the screens resume either
// way.
func (e *attachExec) Run() error {
	e.ran = true
	sess := e.held.take()
	if sess == nil {
		e.done = attachedMsg{err: errors.New("the attach was stopped before it started")}
		return nil
	}
	ctx, signalled, stop := attach.Signals(context.Background())
	defer stop()
	if e.preface != "" {
		fmt.Fprintln(e.errw, e.preface)
	}
	t := attach.Terminal{In: e.in, Out: e.out, Err: e.errw,
		Offer: func(ctx context.Context, _ attach.Attempt, next attach.Command) bool {
			return attach.Ask(ctx, e.in, e.errw, fmt.Sprintf("Try %s (%s)?", next.Via, next), true)
		},
		Drive: func(ctx context.Context) bool {
			return attach.Ask(ctx, e.in, e.errw, attach.DriveQuestion(e.profile, e.warn), false)
		}}
	for {
		res, err := sess.Run(ctx, t)
		e.done = attachedMsg{res: res, err: err, sig: signalled(), watch: sess.Watching()}
		if err != nil || !res.Drive {
			return nil
		}
		// Done watching, the person drives, here on the terminal: the
		// drive hold is taken, then the watch given back.
		drive, err := sess.UpgradeAsking(ctx, func(h *client.Hold) bool {
			fmt.Fprintln(e.errw, attach.HeldLine(h))
			return attach.Ask(ctx, e.in, e.errw, "Take it over? That client is detached.", false)
		})
		if err != nil {
			e.done = attachedMsg{err: err, sig: signalled(), watch: true, upgrade: true}
			return nil
		}
		if drive.KeptWatch != nil {
			fmt.Fprintln(e.errw, "the watch you left: "+drive.KeptWatch.Error())
		}
		sess = drive
	}
}
