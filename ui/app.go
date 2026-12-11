// Package ui is the terminal client's Bubble Tea screens (the design in
// loomux/server, docs/design/tui-client-design.md, "Main workflows"). So
// far it has the home screen: the attention-first list of conversations,
// with its filter and its ? help, the conversation opened over it
// (open.go, package conversation), attaching to a conversation's agent
// from it (attach.go), and the handoff between clients: o opens a
// conversation on the web, T takes one back from the terminal driving
// it, and Options.Open starts on one (loomux open). n starts a new
// conversation.
//
// The list polls GET /conversations?limit=100 every 5 s, counted from the
// last answer, and at once on Refresh (the design: "right after any
// action"); the cross-conversation stream (L1) replaces polling later. A
// row's workspace is named from GET /workspaces.
package ui

import (
	"context"
	"fmt"
	"strings"
	"time"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/Loomux/tui/auth"
	"github.com/Loomux/tui/client"
	"github.com/Loomux/tui/config/keymap"
	"github.com/Loomux/tui/internal/browser"
	"github.com/Loomux/tui/internal/inflight"
	"github.com/Loomux/tui/ui/conversation"
)

// API is what the screens ask the server. A *client.Client is one.
type API interface {
	Conversations(ctx context.Context, limit int) (*client.ConversationPage, error)
	Workspaces(ctx context.Context) ([]client.Workspace, error)
	// Version is GET /version, the start-up check of the API version:
	// it needs no token.
	Version(ctx context.Context) (*client.Version, error)
	// What an open conversation asks: its messages and stream, a send,
	// a cancel, and Release, which a take back ends holds with. The
	// list's take back asks for a conversation too.
	conversation.API
}

// Options configure the screens.
type Options struct {
	Profile string // the profile's name, shown in the header
	// Warn marks a production profile (the config's warn = true): the
	// header names it in a warning colour, and sending, attaching,
	// watching and taking back ask first (the design's "Production
	// profile"). Reading asks nothing.
	Warn bool
	API  API         // the server
	Keys *keymap.Map // the effective keymap (config.Config.Keymap)
	// Now is the clock rows' ages are counted on: time.Now when nil.
	Now func() time.Time
	// Attach is how the attach key attaches; without it the key says
	// attaching isn't set up.
	Attach *Attach
	// Server is the profile's server URL: o opens a conversation at
	// <Server>/conversations/<id>, the web's page for it.
	Server string
	// Browse opens a link in the browser: browser.Open when nil.
	Browse func(link string) error
	// Open is a conversation to open once the list is in (loomux open).
	Open string
	// Store is where the profile's token is kept, Account whose token it
	// is, and Token the token the API was made with. The API's own 401
	// deletes it from the store (auth.SignedOut).
	Store   auth.Store
	Account auth.Account
	Token   string
}

const (
	pollEvery      = 5 * time.Second  // the design's list polling
	pollLimit      = 100              // GET /conversations?limit=100
	namesEvery     = time.Minute      // at most one GET /workspaces a minute for a name the list lacks
	namesStale     = 5 * time.Minute  // and one every 5 minutes anyway, for a renamed workspace
	requestTimeout = 15 * time.Second // one poll's limit
	minWidth       = 60               // under 60×15 the screen asks for more room
	minHeight      = 15
)

// App is the root model: the list, its filter's input and its help, and
// the conversation opened over them.
type App struct {
	profile  string
	warn     bool
	api      API
	keys     *keymap.Map
	now      func() time.Time
	server   string
	browseFn func(string) error
	store    auth.Store
	account  auth.Account
	token    string
	// tick is tea.Tick; tests replace it.
	tick func(time.Duration, func(time.Time) tea.Msg) tea.Cmd

	width, height int
	screen        keymap.Screen // the list, its filter's input or the help
	home          home
	filter        textinput.Model
	helpOffset    int
	notice        string // a line in the footer's place until the next key
	apiWarning    string // a line under the header while the server's API version differs
	quitting      bool
	opening       string // the conversation to open once the list is in
	takingBack    bool   // a take back is in flight
	// unlisted is the conversation loomux open fetched because the list
	// didn't have it, and unlistedWS the workspaces its tasks belong to,
	// so the header can be named once the names come (nameConversation).
	unlisted   string
	unlistedWS []string
	// conv is the conversation shown over the list, while one is open.
	// Its id is conv.ID(): empty for a new conversation (n) until the
	// server makes it with the first message, the server's id after.
	conv *conversation.Model

	poller

	// Attaching (attach.go). exec is tea.Exec, newWindow opens a tmux
	// window and returns its id, and closeWindow closes one; tests
	// replace them.
	attach      *Attach
	exec        func(tea.ExecCommand, tea.ExecCallback) tea.Cmd
	newWindow   func(ctx context.Context, name string, env, argv []string) (id string, err error)
	closeWindow func(ctx context.Context, id string) error
	starting    *starting // the attach on its way, if one is
	dialog      *dialog   // its question or text, in the list's place
	later       []*dialog // text to read that came while a question was up (App.show)
	laterNotice string    // and what a question refused then says
	held        held      // a hold taken and not yet attached with
	window      opened    // a tmux window opened and not yet shown as such
	// watchWindows are the watch windows the list opened, by task: a
	// drive of the task closes its window first.
	watchWindows map[string]string
	unshown      inflight.Errors // releases that failed and requests' 401s, not yet said
	// work counts the list's and its conversation's requests in flight:
	// Close waits for them, for a 401.
	work inflight.Group

	// closeWait bounds how long Close waits for work; tests shorten it.
	closeWait time.Duration

	// reqCtx is what the list's own requests run under. Close cancels it
	// once closeWait has passed, so a hung request doesn't hold the
	// screens open, as it cancels the attach's context.
	reqCtx    context.Context
	reqCancel context.CancelFunc
}

// New returns the screens for a profile's server.
func New(o Options) *App {
	now := o.Now
	if now == nil {
		now = time.Now
	}
	keys := o.Keys
	if keys == nil {
		keys = keymap.Default()
	}
	browse := o.Browse
	if browse == nil {
		browse = browser.Open
	}
	in := textinput.New()
	in.Prompt = "/"
	in.SetVirtualCursor(false) // the terminal's own cursor, placed by View
	reqCtx, reqCancel := context.WithCancel(context.Background())
	return &App{
		profile:  o.Profile,
		warn:     o.Warn,
		api:      o.API,
		keys:     keys,
		now:      now,
		server:   o.Server,
		browseFn: browse,
		store:    o.Store,
		account:  o.Account,
		token:    o.Token,
		opening:  o.Open,
		tick:     tea.Tick,
		screen:   keymap.ListScreen,
		filter:   in,
		poller:   poller{names: map[string]string{}},

		attach:      o.Attach,
		exec:        tea.Exec,
		newWindow:   tmuxNewWindow,
		closeWindow: tmuxKillWindow,

		watchWindows: map[string]string{},
		closeWait:    closeWait,
		reqCtx:       reqCtx,
		reqCancel:    reqCancel,
	}
}

// Init loads the list, the workspaces' names, and the server's API
// version.
func (a *App) Init() tea.Cmd {
	return tea.Batch(a.poll(), a.fetchNames(), a.checkVersion())
}

// Update handles one message.
func (a *App) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmd tea.Cmd
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		a.width, a.height = msg.Width, msg.Height
		a.filter.SetWidth(max(1, a.width-3))
		cmd = a.updateConversation(tea.WindowSizeMsg{Width: a.width, Height: a.conversationHeight()})
	case conversation.BackMsg:
		cmd = a.leaveConversation()
	case conversation.AttachMsg:
		// Only from the conversation still open: a key's message can
		// arrive after the screen it was pressed on was left.
		if a.conv != nil && a.conv.ID() == msg.ConversationID {
			cmd = a.startAttachTo(msg.ConversationID, msg.WorkspaceID, "", msg.Watch)
		}
	case conversation.SignedOutMsg:
		a.signOut(msg.Err)
	case pageMsg:
		cmd = a.gotPage(msg)
	case namesMsg:
		cmd = a.gotNames(msg)
	case versionMsg:
		had := a.apiWarning != ""
		a.gotVersion(msg)
		if a.conv != nil && (a.apiWarning != "") != had {
			// The warning's line is the conversation's to give: it opens
			// with one line less when it is there, and gives the line
			// back when it goes.
			cmd = a.updateConversation(tea.WindowSizeMsg{Width: a.width, Height: a.conversationHeight()})
		}
	case openedMsg:
		cmd = a.gotOpened(msg)
	case browsedMsg:
		a.gotBrowsed(msg)
	case takeBackMsg:
		cmd = a.gotTakeBack(msg)
	case pollMsg:
		if msg.gen == a.gen && !a.signedOut {
			cmd = a.poll()
		}
	case refreshMsg:
		if !a.signedOut {
			cmd = a.poll()
		}
	case tea.KeyPressMsg:
		a.notice = ""
		if handled, c := a.attachKey(msg); handled {
			cmd = c
			break
		}
		if a.conv != nil {
			cmd = a.updateConversation(msg)
			break
		}
		switch a.screen {
		case keymap.FilterScreen:
			cmd = a.filterKey(msg)
		case keymap.HelpScreen:
			cmd = a.helpKey(msg)
		default:
			cmd = a.listKey(msg)
		}
	case tea.PasteMsg:
		switch {
		case a.conv != nil:
			cmd = a.updateConversation(msg)
		case a.screen == keymap.FilterScreen:
			cmd = a.typeFilter(msg)
		}
	default:
		// The API's 401 is the token's whatever became of the view that
		// asked: an answer can arrive after its screen or transcript was
		// left or closed, when nothing is left to apply the rule.
		if err := conversation.Unauthorized(msg); err != nil {
			a.unshown.Said(err)
			a.signOut(err)
		}
		// An attach's own message or the open conversation's. Both are
		// asked, as an attach may still be settling behind a
		// conversation; each ignores what isn't its own.
		cmd = tea.Batch(a.attachUpdate(msg), a.updateConversation(msg))
	}
	if _, ok := msg.(tea.KeyPressMsg); ok {
		a.showLater()
	}
	a.home.scroll(a.bodyHeight())
	return a, cmd
}

func (a *App) listKey(msg tea.KeyPressMsg) tea.Cmd {
	act, _, ok := a.keys.Lookup(keymap.ListScreen, msg.String())
	if !ok {
		return nil
	}
	page := max(1, a.bodyHeight()-1)
	switch act {
	case keymap.Up:
		a.home.move(-1)
	case keymap.Down:
		a.home.move(1)
	case keymap.PageUp:
		a.home.move(-page)
	case keymap.PageDown:
		a.home.move(page)
	case keymap.Top:
		a.home.move(-len(a.home.visible))
	case keymap.Bottom:
		a.home.move(len(a.home.visible))
	case keymap.Back:
		a.home.setQuery("")
	case keymap.Filter:
		a.screen = keymap.FilterScreen
		a.filter.SetValue(a.home.query)
		a.filter.CursorEnd()
		return a.filter.Focus()
	case keymap.NextGroup:
		a.home.setView(a.home.view.next())
	case keymap.Help:
		a.screen = keymap.HelpScreen
		a.helpOffset = 0
	case keymap.Attach:
		return a.startAttach(false)
	case keymap.Watch:
		return a.startAttach(true)
	case keymap.Open:
		return a.openConversation()
	case keymap.Browser:
		return a.browse()
	case keymap.TakeBack:
		return a.takeBack()
	case keymap.NewConversation:
		return a.newConversation()
	case keymap.Quit, keymap.Exit:
		a.quitting = true
		return tea.Quit
	}
	return nil
}

// filterKey handles a key while the filter is typed: enter keeps it, esc
// drops it, and anything else edits it, narrowing the list at once.
func (a *App) filterKey(msg tea.KeyPressMsg) tea.Cmd {
	if act, _, ok := a.keys.Lookup(keymap.FilterScreen, msg.String()); ok {
		switch act {
		case keymap.Apply:
			a.home.setQuery(strings.TrimSpace(a.filter.Value()))
		case keymap.Back:
			a.home.setQuery("")
		}
		a.filter.Blur()
		a.screen = keymap.ListScreen
		return nil
	}
	return a.typeFilter(msg)
}

func (a *App) typeFilter(msg tea.Msg) tea.Cmd {
	var cmd tea.Cmd
	a.filter, cmd = a.filter.Update(msg)
	a.home.setQuery(a.filter.Value())
	return cmd
}

func (a *App) helpKey(msg tea.KeyPressMsg) tea.Cmd {
	act, _, ok := a.keys.Lookup(keymap.HelpScreen, msg.String())
	if !ok {
		return nil
	}
	page := max(1, a.bodyHeight()-1)
	switch act {
	case keymap.Back, keymap.Help:
		a.screen = keymap.ListScreen
	case keymap.Quit, keymap.Exit:
		a.quitting = true
		return tea.Quit
	case keymap.Up:
		a.helpOffset--
	case keymap.Down:
		a.helpOffset++
	case keymap.PageUp:
		a.helpOffset -= page
	case keymap.PageDown:
		a.helpOffset += page
	case keymap.Top:
		a.helpOffset = 0
	case keymap.Bottom:
		a.helpOffset = len(a.helpLines())
	}
	a.helpOffset = max(0, min(a.helpOffset, len(a.helpLines())-a.bodyHeight()))
	return nil
}

// filterShown reports whether the filter's line is on screen: while it's
// typed, and while one is kept.
func (a *App) filterShown() bool {
	return a.screen == keymap.FilterScreen || (a.screen == keymap.ListScreen && a.home.query != "")
}

// bodyHeight is the lines between the header and the footer.
func (a *App) bodyHeight() int {
	h := a.height - 2
	if a.filterShown() {
		h--
	}
	if a.apiWarning != "" {
		h-- // its line under the header
	}
	return max(1, h)
}

// View draws the screen.
func (a *App) View() tea.View {
	var v tea.View
	v.AltScreen = true
	switch {
	case a.width == 0 || a.quitting:
		return v
	case a.width < minWidth || a.height < minHeight:
		v.SetContent(ansi.Truncate(fmt.Sprintf("loomux needs at least %d×%d (this is %d×%d)", minWidth, minHeight, a.width, a.height), a.width, "…"))
		return v
	case a.conv != nil:
		v.SetContent(a.conversationView())
		return v
	}
	lines := []string{a.header()}
	if w := a.warningLine(); w != "" {
		lines = append(lines, w)
	}
	switch {
	case a.dialog != nil:
		lines = append(lines, a.dialogBody()...)
	case a.screen == keymap.HelpScreen:
		lines = append(lines, a.helpBody()...)
	default:
		lines = append(lines, a.listBody()...)
	}
	if a.filterShown() {
		if a.screen == keymap.FilterScreen {
			lines = append(lines, fit(" "+a.filter.View(), a.width))
			if c := a.filter.Cursor(); c != nil {
				c.X++ // the line's margin
				c.Y = len(lines) - 1
				v.Cursor = c
			}
		} else {
			lines = append(lines, fit(fmt.Sprintf(" filter: %s  (%s clears)", clean(a.home.query), a.firstKey(keymap.Back)), a.width))
		}
	}
	lines = append(lines, a.footer())
	v.SetContent(strings.Join(lines, "\n"))
	return v
}

func (a *App) firstKey(act keymap.Action) string {
	if k := a.keys.Keys(act); len(k) > 0 {
		return k[0]
	}
	return ""
}
