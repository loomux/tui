// Package attach attaches this terminal to a task's tmux session, always
// under a hold (the design in loomux/server,
// docs/design/tui-client-design.md, "Attach to a live agent and detach",
// "Server awareness: holds" and "Attach mechanics"):
//
//	takeover → choose a command → run it → heartbeat → release
//
// Take takes a drive hold on the task and chooses the commands this
// machine can run from the server's attach-info. The session it returns
// renews the hold from then on. Run hands the terminal to the first
// command, offers the next if that one fails fast, and releases the hold
// when the command ends, however it ends.
//
// With Options.Watch it takes a watch hold instead (the design's
// "Watching"): the task's status is left alone, automation keeps typing,
// and the commands are the server's read-only ones (tmux attach -r).
// When the person detaches from a watch, Run can ask whether to drive
// the task now, and Upgrade then takes a drive hold before it gives the
// watch back.
//
// What it never does:
//
//   - run a command without a hold. A server without the takeover route
//     gets its command shown as text (UnsupportedError), not run.
//   - run a command for a watch that the server hasn't confirmed as one:
//     the hold it answers with must be a watch hold, or it is given back
//     at once and nothing runs (WatchUnsupportedError). Nor does a watch
//     run a command that isn't read-only.
//   - run anything through a shell. A command is the server's argv,
//     executed directly, or its line split into words (splitWords).
//   - send keys to the session. The person's own keyboard, through the
//     attach command, is the only input.
//   - keep the command running once the hold is known to be gone.
package attach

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
	"sync/atomic"
	"time"

	"github.com/Loomux/tui/client"
)

// API is the part of the server's API the attach routine calls:
// *client.Client.
type API interface {
	AttachInfo(ctx context.Context, taskID string) (*client.AttachInfo, error)
	Takeover(ctx context.Context, taskID string, r client.TakeoverRequest) (*client.Takeover, error)
	Heartbeat(ctx context.Context, taskID, holdID string) (*client.Hold, error)
	Release(ctx context.Context, taskID, holdID string) (*client.Release, error)
}

// Options are Take's.
type Options struct {
	// Config is the config file's [attach] table.
	Config Config
	// Force takes the task from another session's hold, whose client the
	// server detaches first. Ask the person before setting it. It is for
	// driving: a watch takes nothing from anyone.
	Force bool
	// Watch takes a watch hold: a read-only look at the pane, which
	// changes nothing on the server but the task's watchers.
	Watch bool
}

// The lease's defaults (the design's "Expiry, crashes and restarts"): a
// heartbeat every third of the lease, so two may be lost, and a failed
// one tried again every 5 s while the lease lasts.
const (
	defaultTTL = 45 * time.Second
	retryEvery = 5 * time.Second
	// failFastWindow: a command that exits non-zero within it didn't
	// attach (the design's "Choosing the command").
	failFastWindow = 2 * time.Second
)

// Session is a task held by this client, from Take until Run or Release
// ends it. One of those must be called: until then the session keeps
// renewing the hold, and automation stays out of the task's pane.
type Session struct {
	TaskID string
	// Hold is the hold as taken: a drive hold, or with Options.Watch a
	// watch hold.
	Hold client.Hold
	// Info is the takeover's attach-info, and Plan the commands chosen
	// from it.
	Info client.AttachInfo
	Plan Plan
	// KeptWatch, on a drive Upgrade or UpgradeAsking took from a watch,
	// says the watch's hold couldn't be given back (a *ReleaseError,
	// with when it expires by itself): say so, since the person drives
	// now and nothing else will.
	KeptWatch error

	api API
	// opts are Take's, and tune a test's timers: Upgrade takes the drive
	// hold with them.
	opts Options
	tune func(*Session)

	// every is the heartbeat's interval, retry the wait after one that
	// failed while the lease lasts, and beatTimeout one heartbeat's limit.
	every, retry, beatTimeout time.Duration
	// ttl is the lease's length.
	ttl time.Duration
	// failFast is the window in which a non-zero exit means the command
	// didn't attach.
	failFast time.Duration
	// killWait is how long a command gets to end after its hangup, before
	// it is killed.
	killWait time.Duration
	// A release is tried releaseTries times, releaseTimeout each,
	// releaseWait (doubling) apart.
	releaseTries   int
	releaseTimeout time.Duration
	releaseWait    time.Duration

	beat *heartbeat

	// ran says Run was called, and over is closed when the release
	// starts: a session is one attach, and no command runs once its hold
	// is being given back. running is closed when the command that has
	// the terminal is gone (nil while none has it): the release waits for
	// it, so the hold is never given back with the person still in the
	// pane. mu makes "is it over?" and "a command is starting" one step.
	ran         atomic.Bool
	mu          sync.Mutex
	over        chan struct{}
	running     chan struct{}
	releaseOnce sync.Once
	released    *client.Release
	releaseErr  error
}

// ErrOver is Run's error for a session whose attach is over: it ran, or
// its hold was released. Take the task again to attach again.
var ErrOver = errors.New("this attach is over and its hold released: take the task again")

// Take takes a hold on the task, a drive hold or with o.Watch a watch
// hold, and chooses how to attach to it. The session it returns is
// already renewing the hold: call Run, or Release.
//
// Before taking anything it asks the server for the task's attach-info
// and checks that this machine can run one of its commands, so a running
// turn isn't ended (a takeover ends it) for an attach that can't happen.
//
// Its errors: the API's own (*client.Error: client.CodeTaskHeld with the
// holder's hold, to ask about Force; client.CodeTaskInactive;
// client.CodeDetachFailed; a 404 for an unknown task), a
// *NoCommandError, and an *UnsupportedError from a server without the
// takeover route. A watch's are a *WatchUnsupportedError for any answer
// but a watch hold with read-only commands to run, and the API's own
// (never task_held: a held task can be watched). In every case nothing is held when it returns one,
// unless a hold it took and gave back couldn't be released: its error is
// then also a *ReleaseError, and that hold ends when its lease runs out.
func Take(ctx context.Context, api API, taskID string, o Options) (*Session, error) {
	return take(ctx, api, taskID, o, nil)
}

// take is Take; tune, a test's, adjusts the session's timers before its
// heartbeat starts.
func take(ctx context.Context, api API, taskID string, o Options, tune func(*Session)) (*Session, error) {
	mode := client.ModeDrive
	if o.Watch {
		mode = client.ModeWatch
		if o.Force {
			return nil, errors.New("a watch takes the task from nobody: force is only for driving it")
		}
	}
	ch := newChooser()
	info, err := api.AttachInfo(ctx, taskID)
	if err != nil {
		return nil, err
	}
	// Attach-info's commands are the writable ones, even for a watch: they
	// only tell whether this machine has the programs to attach with.
	plan := ch.plan(ctx, info, o.Config, false)
	if len(plan.Commands) == 0 {
		return nil, &NoCommandError{Info: *info, Skipped: plan.Skipped}
	}

	tk, err := api.Takeover(ctx, taskID, client.TakeoverRequest{Mode: mode, Force: o.Force})
	var apiErr *client.Error
	switch {
	case o.Watch && client.Is(err, client.CodeWatchUnsupported) && errors.As(err, &apiErr):
		// The task's machine has no read-only command: the server's text
		// names its plugin and what to do (upgrade it, or start it).
		return nil, &WatchUnsupportedError{Server: apiErr.Message}
	case o.Watch && (client.Is(err, client.CodeUnsupportedMode) || client.Is(err, client.CodeNotFound)):
		// A server from before watch holds, or before holds at all. Its
		// writable commands aren't offered as text, as a drive's are:
		// they aren't a way to watch.
		return nil, &WatchUnsupportedError{}
	case client.Is(err, client.CodeNotFound):
		// Attach-info knew the task, so what the server doesn't have is
		// the route: it is from before holds (the design's "Versions and
		// compatibility").
		return nil, &UnsupportedError{Info: *info, Plan: plan}
	case err != nil:
		return nil, err
	}
	if tk.Hold == nil || tk.Hold.ID == "" {
		return nil, errors.New("the server answered the takeover without a hold: nothing was attached")
	}

	s := &Session{
		TaskID: taskID, Hold: *tk.Hold, Info: tk.Attach, api: api, opts: o, tune: tune, over: make(chan struct{}),
		ttl:      time.Duration(tk.Hold.TTLSeconds) * time.Second,
		retry:    retryEvery,
		failFast: failFastWindow, killWait: 3 * time.Second,
		releaseTries: 3, releaseTimeout: 5 * time.Second, releaseWait: 300 * time.Millisecond,
	}
	if s.ttl <= 0 {
		s.ttl = defaultTTL
	}
	s.every = s.ttl / 3
	s.beatTimeout = min(s.every, 10*time.Second)
	if tune != nil {
		tune(s)
	}

	// The hold must be the one asked for: whatever else the server
	// granted isn't what the person is about to do in the pane, so it is
	// given back before anything runs. For a watch that is the guard the
	// design asks of the client: a server that didn't know the mode would
	// grant a drive hold and writable commands to someone asking to look.
	// Only a watch hold says the server watches; a drive may meet a hold
	// that names no mode.
	if m := tk.Hold.Mode; m != mode && (o.Watch || m != "") {
		if o.Watch {
			return nil, errors.Join(&WatchUnsupportedError{Granted: cmp.Or(Clean(m), "modeless")}, s.Release(ctx))
		}
		answered := "the server answered a request to drive with a " + Clean(m) + " hold"
		if err := s.Release(ctx); err != nil {
			return nil, errors.Join(errors.New(answered+": nothing was attached"), err)
		}
		return nil, errors.New(answered + ": it was given back and nothing was attached")
	}
	// The commands to run are the ones the hold came with: for a watch,
	// only those that are read-only.
	s.Plan = ch.plan(ctx, &s.Info, o.Config, o.Watch)
	if len(s.Plan.Commands) == 0 {
		return nil, errors.Join(&NoCommandError{Info: s.Info, Skipped: s.Plan.Skipped}, s.Release(ctx))
	}
	s.startHeartbeat()
	return s, nil
}

// Terminal is what Run hands to the attach command.
type Terminal struct {
	// In, Out and Err are the command's standard streams: the terminal's
	// own files for a real attach. Run's own lines go to Err.
	In       io.Reader
	Out, Err io.Writer
	// Offer asks the person whether to try next after failed failed fast.
	// It is called with the hold still held, and must return when its
	// context ends (Ask does): the question is moot then. Without one,
	// the next command is tried.
	Offer func(ctx context.Context, failed Attempt, next Command) bool
	// Drive asks the person, when they have detached from a watch,
	// whether to drive the task now. It is asked with the watch hold
	// still held and, like Offer, must return when its context ends.
	// Without one, a watch just ends.
	Drive func(ctx context.Context) bool
}

func (t Terminal) say(format string, args ...any) {
	if t.Err != nil {
		fmt.Fprintf(t.Err, format+"\n", args...)
	}
}

// Attempt is one command run and how it ended.
type Attempt struct {
	Command Command
	// Started is false when the command couldn't be started at all.
	Started bool
	// Err is why it couldn't start, or how it ended: nil for exit
	// status 0, else an *exec.ExitError.
	Err      error
	Duration time.Duration
}

// String is the attempt's failure in words: "kubectl: exit status 1".
func (a Attempt) String() string {
	prog := Clean(a.Command.Argv[0])
	switch {
	case !a.Started:
		return fmt.Sprintf("%s couldn't be started: %v", prog, a.Err)
	case a.Err != nil:
		return fmt.Sprintf("%s: %v", prog, a.Err)
	}
	return prog + ": exit status 0"
}

// Result is what Run did.
type Result struct {
	// Attempts are the commands run, in order.
	Attempts []Attempt
	// Attached reports whether a command got as far as attaching: it ran
	// without failing fast.
	Attached bool
	// Status is the task's status after the release, "" if unknown.
	Status string
	// Drive says the person, done watching, asked to drive the task: the
	// watch hold is still held, for Upgrade (or Release) to end.
	Drive bool
}

// Run attaches: it runs the plan's first command on the terminal, and,
// when a command fails fast (it can't be started, exits non-zero within
// two seconds, or is ssh exiting 255), offers the next. When the command
// ends it releases the hold. It returns once the hold is released or
// known to be gone, with nil only if the person was attached and the
// hold released as their own.
//
// The command is ended, with a hangup and then a kill, when ctx is
// cancelled (give it a context a signal cancels) and when a heartbeat
// learns that the hold is gone: taken back or over from another client,
// expired, or the session signed out. The hold is released on every path
// but those where the server already ended it.
//
// A watch the person detached from asks t.Drive whether to drive the
// task now. On a yes Run returns at once with Result.Drive, the watch
// hold still held: Upgrade takes the drive hold and gives it back, or
// Release does.
//
// Its errors: a *FailedError (no command attached), an *EndedError (the
// hold ended some other way than this release), a *ReleaseError (the
// release didn't reach the server), the heartbeat's *client.Error (a 401:
// signed out), ctx's, and ErrOver for a session that already ran or was
// released: a session is one attach.
func (s *Session) Run(ctx context.Context, t Terminal) (Result, error) {
	var res Result
	if s.ran.Swap(true) || s.isOver() {
		return res, ErrOver
	}
	commands := s.Plan.Commands
	// detached: the last command ended by itself, having attached. For a
	// watch that is the person's detach.
	detached := false
	for i, c := range commands {
		// Cancelled, or the hold gone, before the command got the
		// terminal: it doesn't get it.
		if ctx.Err() != nil || s.beat.goneErr() != nil || s.isOver() {
			break
		}
		t.say("%s", s.attachingLine(c))
		a, how := s.attempt(ctx, c, t)
		if how == notRun {
			break
		}
		res.Attempts = append(res.Attempts, a)
		if how != endedItself {
			res.Attached = a.Started
			break
		}
		if !s.failedFast(a) {
			res.Attached, detached = true, true
			if a.Err != nil {
				t.say("%s", a)
			}
			break
		}
		// An ssh that was up for a while and then exited 255 lost its
		// connection: the person was attached, and may want the next way
		// in.
		res.Attached = res.Attached || (a.Started && a.Duration >= s.failFast)
		t.say("%s", a)
		if i+1 == len(commands) || !s.offer(ctx, t, a, commands[i+1]) {
			break
		}
	}

	if detached && s.Watching() && t.Drive != nil && s.ask(ctx, t.Drive) {
		// The read-only client is gone, and the watch hold stays until
		// the drive hold is taken (Upgrade).
		res.Drive = true
		return res, nil
	}

	rel, relErr := s.release(ctx)
	if rel != nil {
		res.Status = rel.Status
	}
	switch gone := s.beat.goneErr(); {
	case gone != nil:
		return res, goneError(gone)
	case ctx.Err() != nil:
		return res, errors.Join(ctx.Err(), relErr)
	case relErr != nil:
		return res, relErr
	case rel.Hold != nil && rel.Hold.EndedReason != "" && rel.Hold.EndedReason != endedReleased:
		// The server had ended the hold before this release: say how.
		return res, endedError(rel.Hold, rel.Hold.EndedReason)
	case len(res.Attempts) == 0:
		return res, ErrOver // released before a command got the terminal
	case !res.Attached:
		return res, &FailedError{Attempts: res.Attempts}
	}
	return res, nil
}

// Watching reports whether the session's hold is a watch hold.
func (s *Session) Watching() bool { return s.Hold.Mode == client.ModeWatch }

// Upgrade drives the task this session watches, once Run has answered
// with Result.Drive: it takes a drive hold with the options the watch
// was taken with (Force from o), then gives the watch hold back,
// whatever the takeover answered. The watch's read-only client is
// already gone: the person detached from it. The drive's session it
// returns is Run as Take's is.
//
// Its errors are Take's for a drive (client.CodeTaskHeld among them, to
// ask about o.Force and call Take), joined with the watch's release
// failure when both failed. A release that fails after the drive hold
// was taken isn't one: the watch hold ends when its lease runs out, and
// that expiry detaches nobody.
func (s *Session) Upgrade(ctx context.Context, o Options) (*Session, error) {
	if !s.Watching() {
		return nil, errors.New("only a watch is upgraded to a drive")
	}
	d, err, relErr := s.upgrade(ctx, o.Force)
	return d, withKept(d, err, relErr)
}

// upgrade takes the drive, then gives the watch back: the drive's
// error, and the release's.
func (s *Session) upgrade(ctx context.Context, force bool) (d *Session, err, relErr error) {
	opts := s.opts
	opts.Watch, opts.Force = false, force
	d, err = take(ctx, s.api, s.TaskID, opts, s.tune)
	return d, err, s.Release(ctx)
}

// withKept is an upgrade's error, with relErr, the watch's release's:
// joined to a drive that failed, or else on the drive as KeptWatch.
func withKept(d *Session, err, relErr error) error {
	switch {
	case relErr == nil:
	case err != nil:
		err = errors.Join(err, relErr)
	case d != nil:
		d.KeptWatch = relErr
	}
	return err
}

// ErrLeftWithHolder is UpgradeAsking's error when the person chose not
// to take the task from the session that drives it: no drive is held.
// Joined to a *ReleaseError when the watch couldn't be given back.
var ErrLeftWithHolder = errors.New("left with its holder: no drive was taken")

// UpgradeAsking is Upgrade with the question a drive asks first: when
// another session drives the task, takeOver is asked (with that
// session's hold) whether to take it from them, which detaches their
// client. A yes takes it with force; a no is ErrLeftWithHolder. The
// watch is given back either way, and a release that failed is never
// left out: joined to the error, or else the drive's KeptWatch.
func (s *Session) UpgradeAsking(ctx context.Context, takeOver func(*client.Hold) bool) (*Session, error) {
	d, err, relErr := s.upgrade(ctx, false)
	var held *client.Error
	if err == nil || !errors.As(err, &held) || held.Code != client.CodeTaskHeld {
		return d, withKept(d, err, relErr)
	}
	if !takeOver(held.Hold) {
		if relErr != nil {
			// Not "nothing is held": the watch may be, until it expires.
			return nil, errors.Join(ErrLeftWithHolder, relErr)
		}
		return nil, ErrLeftWithHolder
	}
	opts := s.opts
	opts.Watch, opts.Force = false, true
	d, err = take(ctx, s.api, s.TaskID, opts, s.tune)
	return d, withKept(d, err, relErr)
}

// Release gives the hold back without attaching, and ends the heartbeat.
// It is safe to call again, and after Run. Called while Run has a command
// on the terminal, it ends that command first and waits until it is
// gone: nothing runs without the hold.
func (s *Session) Release(ctx context.Context) error {
	_, err := s.release(ctx)
	return err
}

func (s *Session) isOver() bool {
	select {
	case <-s.over:
		return true
	default:
		return false
	}
}

// attachingLine is the line each run prints first.
func (s *Session) attachingLine(c Command) string {
	name := Clean(s.Info.Target.Name)
	if name == "" {
		name = "the task"
	}
	detach := "detach with <prefix> d (C-b d by default)"
	if os.Getenv("TMUX") != "" {
		// Inside the person's own tmux its prefix goes to that tmux:
		// pressed twice, it reaches the agent's.
		detach = "detach with <prefix> <prefix> d from inside your own tmux (C-b C-b d by default)"
	}
	if s.Watching() {
		return fmt.Sprintf("watching %s read-only via %s (keys don't reach the agent), %s", name, c.Via, detach)
	}
	return fmt.Sprintf("attaching to %s via %s, %s", name, c.Via, detach)
}

// how an attempt ended.
type ending int

const (
	endedItself ending = iota // the command exited, or couldn't start
	endedByStop               // ctx was cancelled, or the hold released
	endedByHold               // the hold is gone
	notRun                    // the session was over before it started
)

// attempt runs one command on the terminal until it ends, ctx is
// cancelled or the hold is gone, and leaves the terminal as it found it.
func (s *Session) attempt(ctx context.Context, c Command, t Terminal) (Attempt, ending) {
	a := Attempt{Command: c}
	// From here until this returns, a release waits: see Session.running.
	s.mu.Lock()
	if s.isOver() {
		s.mu.Unlock()
		return a, notRun
	}
	gone := make(chan struct{})
	s.running = gone
	s.mu.Unlock()
	defer close(gone)

	restore := saveTerminal(t)
	start := time.Now()
	p, err := startProcess(c, t)
	if err != nil {
		a.Err = err
		restore(false)
		return a, endedItself
	}
	a.Started = true
	how := endedItself
	select {
	case <-p.done:
	case <-s.beat.gone:
		how = endedByHold
		p.end(s.killWait)
	case <-ctx.Done():
		how = endedByStop
		p.end(s.killWait)
	case <-s.over:
		how = endedByStop
		p.end(s.killWait)
	}
	a.Err, a.Duration = p.err, time.Since(start)
	// A command that didn't end cleanly may have left the terminal's
	// modes as the remote tmux set them.
	restore(a.Err != nil || how != endedItself)
	return a, how
}

// failedFast reports whether the command didn't attach (the design's
// "Choosing the command"): it couldn't start, it exited non-zero within
// the window, or it is ssh exiting 255, its own failure whenever it
// comes.
func (s *Session) failedFast(a Attempt) bool {
	if !a.Started {
		return true
	}
	if a.Err == nil {
		return false
	}
	var exit *exec.ExitError
	if a.Command.Argv[0] == "ssh" && errors.As(a.Err, &exit) && exit.ExitCode() == 255 {
		return true
	}
	return a.Duration < s.failFast
}

// offer asks whether to try next; ctx cancelled, the hold gone or the
// session released meanwhile is a no.
func (s *Session) offer(ctx context.Context, t Terminal, failed Attempt, next Command) bool {
	if t.Offer == nil {
		return ctx.Err() == nil && s.beat.goneErr() == nil && !s.isOver()
	}
	return s.ask(ctx, func(ctx context.Context) bool { return t.Offer(ctx, failed, next) })
}

// ask puts a question while the hold is held; ctx cancelled, the hold
// gone or the session released meanwhile is a no.
func (s *Session) ask(ctx context.Context, question func(context.Context) bool) bool {
	if ctx.Err() != nil || s.beat.goneErr() != nil || s.isOver() {
		return false
	}
	// The question's own context ends when the question is moot, and the
	// question is waited for: nothing is left reading the terminal when
	// Run returns.
	asking, moot := context.WithCancel(ctx)
	defer moot()
	answer := make(chan bool, 1)
	go func() { answer <- question(asking) }()
	select {
	case yes := <-answer:
		return yes && ctx.Err() == nil && s.beat.goneErr() == nil && !s.isOver()
	case <-ctx.Done():
	case <-s.beat.gone:
	case <-s.over:
	}
	moot()
	<-answer
	return false
}

// release ends the heartbeat and releases the hold, once. The hold is
// released even when ctx is cancelled: a signal is when it matters most.
func (s *Session) release(ctx context.Context) (*client.Release, error) {
	s.releaseOnce.Do(func() {
		// No command starts from here on, and one that has the terminal
		// is ended (attempt watches over) and waited for: the server may
		// type into the pane the moment the hold is released.
		s.mu.Lock()
		close(s.over)
		running := s.running
		s.mu.Unlock()
		if running != nil {
			<-running
		}
		s.beat.stop()
		if s.beat.goneErr() != nil {
			return // the server ended it: there is nothing to release
		}
		ctx := context.WithoutCancel(ctx)
		for try := 1; ; try++ {
			rctx, cancel := context.WithTimeout(ctx, s.releaseTimeout)
			rel, err := s.api.Release(rctx, s.TaskID, s.Hold.ID)
			cancel()
			if err == nil {
				s.released = rel
				return
			}
			if try >= s.releaseTries || !transient(err) {
				s.releaseErr = &ReleaseError{Err: err, Expires: s.beat.expiry(s.Hold.ExpiresAt)}
				return
			}
			time.Sleep(s.releaseWait << (try - 1))
		}
	})
	// A 401 the heartbeat saw while this release cancelled it is part of
	// the outcome: the token is refused whether or not the release
	// worked.
	switch refused := s.beat.unauthorizedErr(); {
	case refused == nil:
		return s.released, s.releaseErr
	case s.releaseErr == nil:
		return s.released, refused
	default:
		return s.released, errors.Join(s.releaseErr, refused)
	}
}

// transient reports whether a request that failed with err may work if
// sent again: it didn't reach the server, or reached one that couldn't
// take it.
func transient(err error) bool {
	var e *client.Error
	if errors.As(err, &e) {
		return e.Status >= 500 || e.Status == 429
	}
	var ie *client.InterceptedError
	return !errors.As(err, &ie)
}

// The reasons a hold ends (the hold's ended_reason).
const (
	endedReleased       = "released"
	endedExpired        = "expired"
	endedTakenBack      = "taken_back"
	endedTakenOver      = "taken_over"
	endedSessionRevoked = "session_revoked"
	endedTaskEnded      = "task_ended"
)

// EndedError says the hold ended some other way than this client's
// release: the server (or another client through it) ended it, and
// detached this terminal.
type EndedError struct {
	// Reason is the hold's ended_reason: expired, taken_back, taken_over,
	// session_revoked, task_ended, released (by another terminal of this
	// session, which shares its hold), or one a later server adds.
	Reason string
	// At is when, zero if the server didn't say.
	At time.Time
	// Mode is the hold's: client.ModeWatch for a watch, which the server
	// ends without detaching anyone (this client ended it).
	Mode string
}

func (e *EndedError) Error() string {
	at := ""
	if !e.At.IsZero() {
		at = " at " + e.At.Local().Format("15:04")
	}
	if e.Mode == client.ModeWatch {
		switch e.Reason {
		case endedReleased:
			// A session has one watch hold per task, which its terminals
			// share: another one released it.
			return "this session's watch was released from another terminal" + at + "; the watch was ended"
		case endedExpired:
			return "your watch hold expired" + at + "; the watch was ended"
		case endedSessionRevoked:
			return "this session was signed out" + at + "; the watch was ended. Sign in again with loomux login"
		case endedTaskEnded:
			return "the task ended" + at
		}
		return "your watch hold ended" + at + " (" + Clean(e.Reason) + "); the watch was ended"
	}
	switch e.Reason {
	case endedReleased:
		// A session's terminals share its hold: another one released it.
		return "this session's hold was released from another terminal" + at + "; the attach was ended"
	case endedExpired:
		return "your hold expired" + at + "; the session was detached"
	case endedTakenBack:
		return "the task was taken back from another client" + at + "; the session was detached"
	case endedTakenOver:
		return "another session took the task over" + at + "; the session was detached"
	case endedSessionRevoked:
		return "this session was signed out" + at + "; the session was detached. Sign in again with loomux login"
	case endedTaskEnded:
		return "the task ended" + at
	}
	return "your hold ended" + at + " (" + Clean(e.Reason) + ")"
}

func endedError(hold *client.Hold, reason string) *EndedError {
	e := &EndedError{Reason: reason}
	if hold != nil {
		e.Mode = hold.Mode
		if e.Reason == "" {
			e.Reason = hold.EndedReason
		}
		if hold.EndedAt != nil {
			e.At = *hold.EndedAt
		}
	}
	return e
}

// goneError is Run's error for a heartbeat answer that ended the attach.
func goneError(err error) error {
	var e *client.Error
	if errors.As(err, &e) {
		switch {
		case e.Code == client.CodeHoldEnded:
			return endedError(e.Hold, e.EndedReason)
		case client.Unauthorized(err):
			return fmt.Errorf("this session was signed out (%w); the attach was ended. Sign in again with loomux login", err)
		}
	}
	return fmt.Errorf("the hold can't be renewed (%w); the attach was ended", err)
}

// ReleaseError says the release didn't reach the server. The hold is
// still held, and ends by itself when its lease runs out.
type ReleaseError struct {
	Err error
	// Expires is when the lease runs out if nothing renews it.
	Expires time.Time
}

func (e *ReleaseError) Error() string {
	return fmt.Sprintf("couldn't release the hold (%v): it expires by itself at %s, and the server then hands the task back",
		e.Err, e.Expires.Local().Format("15:04:05"))
}

func (e *ReleaseError) Unwrap() error { return e.Err }

// FailedError says no command attached: each failed fast, or the next
// one was declined. The hold was released.
type FailedError struct {
	Attempts []Attempt
}

func (e *FailedError) Error() string {
	why := make([]string, len(e.Attempts))
	for i, a := range e.Attempts {
		why[i] = a.String()
	}
	return "couldn't attach (" + strings.Join(why, "; ") + "); the hold was released"
}

// NoCommandError says this machine can run none of the server's attach
// commands. Nothing is held.
type NoCommandError struct {
	Info client.AttachInfo
	// Skipped are the commands and why each can't be used; empty when the
	// server gave none.
	Skipped []Skipped
}

func (e *NoCommandError) Error() string {
	if len(e.Skipped) == 0 {
		return "the server gave no command to attach with"
	}
	why := make([]string, len(e.Skipped))
	for i, s := range e.Skipped {
		why[i] = s.Via + ": " + s.Reason
	}
	return "no attach command can be run from this machine (" + strings.Join(why, "; ") + ")"
}

// WatchUnsupportedError says the task can't be watched, and nothing was
// run: the server can't watch yet (it answered unsupported_mode, has no
// takeover route, or granted a hold of another mode, given back at once),
// or the task's machine has no read-only command (watch_unsupported).
// Nothing is held, unless giving back a hold of the wrong mode failed:
// it is then joined with a *ReleaseError, and that hold ends when its
// lease runs out.
type WatchUnsupportedError struct {
	// Server is the server's text for watch_unsupported: it names the
	// plugin and what to do, which may be to upgrade it or to start it.
	Server string
	// Granted is the mode of the hold the server answered a watch with,
	// when it answered with one: "drive", or "modeless" for none named.
	Granted string
}

func (e *WatchUnsupportedError) Error() string {
	if e.Server != "" {
		return "can't watch: " + Clean(e.Server)
	}
	if e.Granted != "" {
		return "this server can't watch yet (it answered with a " + e.Granted + " hold, given back at once): upgrade it, or attach to drive"
	}
	return "this server can't watch yet: upgrade it, or attach to drive"
}

// UnsupportedError says the server has no takeover route: it is from
// before holds, and can't attach yet. Plan has its commands, to show as
// text: they are never run without a hold.
type UnsupportedError struct {
	Info client.AttachInfo
	Plan Plan
}

func (e *UnsupportedError) Error() string {
	return "this server can't attach yet (it has no takeover): upgrade it"
}
