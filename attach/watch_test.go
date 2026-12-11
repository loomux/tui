//go:build unix

package attach

// Watching (the design's "Watching" and "Versions and compatibility"),
// against the pinned server's own watch holds: a watch hold is taken,
// its read-only command run and the hold given back, the task left as it
// was. A watch the server doesn't confirm as one runs nothing.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/Loomux/server/registry"

	"github.com/Loomux/tui/client"
)

// reply makes the front answer requests to paths ending in match with
// status and the API's envelope {error, code}, until the returned func
// is called.
func (w *world) reply(status int, code, message, match string) (restore func()) {
	f := func(r *http.Request) int {
		if strings.HasSuffix(r.URL.Path, match) {
			return status
		}
		return 0
	}
	w.front.Store(&f)
	w.envelope.Store(&envelope{code, message})
	return func() { w.front.Store(nil); w.envelope.Store(nil) }
}

// requests records the method and path of each request the front lets
// through, with a takeover's mode: "POST takeover watch".
type requests struct {
	mu   sync.Mutex
	seen []string
}

func (q *requests) add(s string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.seen = append(q.seen, s)
}

func (q *requests) list() []string {
	q.mu.Lock()
	defer q.mu.Unlock()
	return append([]string(nil), q.seen...)
}

// record makes the front record the takeovers and releases it lets
// through. With dropMode, it also takes the mode out of a takeover's
// body before the server reads it: the server then is one that doesn't
// know the field, as JSON decoding ignores what it doesn't know, and
// grants a drive hold with writable commands.
func (w *world) record(dropMode bool) *requests {
	q := &requests{}
	f := func(r *http.Request) int {
		path := r.URL.Path
		switch {
		case strings.HasSuffix(path, "/takeover"):
			body, _ := io.ReadAll(r.Body)
			var req map[string]any
			_ = json.Unmarshal(body, &req)
			q.add("takeover " + modeOf(req))
			if dropMode {
				delete(req, "mode")
				body, _ = json.Marshal(req)
			}
			r.Body = io.NopCloser(bytes.NewReader(body))
			r.ContentLength = int64(len(body))
		case strings.HasSuffix(path, "/release"):
			body, _ := io.ReadAll(r.Body)
			var req map[string]string
			_ = json.Unmarshal(body, &req)
			q.add("release " + req["hold_id"])
			r.Body = io.NopCloser(bytes.NewReader(body))
		}
		return 0
	}
	w.front.Store(&f)
	return q
}

func modeOf(req map[string]any) string {
	if m, ok := req["mode"].(string); ok {
		return m
	}
	return "drive"
}

// watchHolds are the server's active watch holds on the task.
func (w *world) watchHolds() []*registry.TaskHold { return w.srv.WatchHolds(w.task.ID) }

// A watch takes a watch hold, runs the server's read-only command, gives
// the hold back, and leaves the task's status alone throughout.
func TestWatchRunsTheReadOnlyCommand(t *testing.T) {
	w := newWorld(t)
	w.program("ssh", `printf '%s\n' "$@" > `+w.file("args"))
	before := w.status()

	s, err := take(ctx(t), w.api, w.task.ID, Options{Watch: true}, fast)
	if err != nil {
		t.Fatal(err)
	}
	if !s.Watching() || s.Hold.Mode != client.ModeWatch {
		t.Fatalf("hold = %+v, want a watch hold", s.Hold)
	}
	if h := w.srv.ActiveHold(w.task.ID); h != nil {
		t.Errorf("a watch took a drive hold: %+v", h)
	}
	if hs := w.watchHolds(); len(hs) != 1 || hs[0].ID != s.Hold.ID {
		t.Fatalf("the server's watch holds = %+v, want the session's", hs)
	}
	if st := w.status(); st != before {
		t.Errorf("status while watched = %s, want it left %s", st, before)
	}

	var errOut syncBuffer
	res, err := s.Run(ctx(t), Terminal{Out: io.Discard, Err: &errOut})
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, errOut.String())
	}
	if !res.Attached || res.Drive {
		t.Errorf("result = %+v", res)
	}
	if got := readFile(t, w.file("args")); !strings.Contains(got, "attach -r -t loomux-"+w.task.ID) {
		t.Errorf("ssh ran %q, want the read-only attach", got)
	}
	if !strings.Contains(errOut.String(), "watching box read-only via ssh") {
		t.Errorf("no line saying it watches read-only in %q", errOut.String())
	}
	if hs := w.watchHolds(); len(hs) != 0 {
		t.Errorf("still watched after Run: %+v", hs)
	}
	if st := w.status(); st != before {
		t.Errorf("status after the watch = %s, want it left %s", st, before)
	}
	if r := w.endedReason(s.Hold.ID); r != "released" {
		t.Errorf("the watch hold ended %q, want released", r)
	}
}

// A task another session drives can be watched, without force and
// without taking it from them.
func TestWatchAHeldTask(t *testing.T) {
	w := newWorld(t)
	w.program("ssh", "exit 0")
	desk := w.client("desk", "")
	theirs, err := desk.Takeover(ctx(t), w.task.ID, client.TakeoverRequest{})
	if err != nil {
		t.Fatal(err)
	}
	s, err := take(ctx(t), w.api, w.task.ID, Options{Watch: true}, fast)
	if err != nil {
		t.Fatalf("watching a held task: %v", err)
	}
	if h := w.srv.ActiveHold(w.task.ID); h == nil || h.ID != theirs.Hold.ID {
		t.Errorf("the drive hold = %+v, want desk's still", h)
	}
	if _, err := s.Run(ctx(t), Terminal{Out: io.Discard, Err: io.Discard}); err != nil {
		t.Fatal(err)
	}
	if h := w.srv.ActiveHold(w.task.ID); h == nil || h.ID != theirs.Hold.ID {
		t.Errorf("after the watch the drive hold = %+v, want desk's still", h)
	}
}

// A watch takes nothing from anyone: force with it is refused before
// anything is asked.
func TestWatchWithForceIsRefused(t *testing.T) {
	w := newWorld(t)
	w.program("ssh", "touch "+w.file("ran"))
	q := w.record(false)
	if _, err := Take(ctx(t), w.api, w.task.ID, Options{Watch: true, Force: true}); err == nil || !strings.Contains(err.Error(), "force") {
		t.Fatalf("err = %v, want force refused", err)
	}
	if got := q.list(); len(got) != 0 {
		t.Errorf("requests = %v, want none", got)
	}
}

// The client's half of "watch needs a positive answer": a server that
// doesn't know the mode grants a drive hold, with writable commands, to
// a request to watch. The hold is given back at once and nothing runs.
func TestWatchGrantedADriveHoldIsGivenBack(t *testing.T) {
	w := newWorld(t)
	w.program("ssh", "touch "+w.file("ran"))
	before := w.status()
	q := w.record(true)

	_, err := take(ctx(t), w.api, w.task.ID, Options{Watch: true}, fast)
	var unsupported *WatchUnsupportedError
	if !errors.As(err, &unsupported) || unsupported.Granted != client.ModeDrive {
		t.Fatalf("err = %v, want a WatchUnsupportedError naming the drive hold", err)
	}
	for _, want := range []string{"can't watch yet", "upgrade it, or attach to drive"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error %q doesn't say %q", err, want)
		}
	}
	got := q.list()
	if len(got) != 2 || got[0] != "takeover watch" || !strings.HasPrefix(got[1], "release ") || got[1] == "release " {
		t.Errorf("requests = %v, want the takeover, then a release of the hold it got", got)
	}
	if h := w.srv.ActiveHold(w.task.ID); h != nil {
		t.Errorf("the drive hold wasn't given back: %+v", h)
	}
	if st := w.status(); st != before {
		t.Errorf("status = %s, want it back to %s", st, before)
	}
	if exists(w.file("ran"))() {
		t.Error("a command ran for a watch the server didn't confirm")
	}
}

// A server between holds and watch holds refuses the mode (400
// unsupported_mode), and one without the takeover route answers 404:
// both are a server that can't watch yet. Nothing is held, nothing runs,
// and a drive's writable commands aren't offered instead.
func TestWatchOnAServerThatCantWatch(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		code   string
	}{
		{"unsupported_mode", http.StatusBadRequest, client.CodeUnsupportedMode},
		{"no takeover route", http.StatusNotFound, client.CodeNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorld(t)
			w.program("ssh", "touch "+w.file("ran"))
			w.reply(tc.status, tc.code, "no", "/takeover")
			_, err := Take(ctx(t), w.api, w.task.ID, Options{Watch: true})
			var unsupported *WatchUnsupportedError
			if !errors.As(err, &unsupported) || unsupported.Server != "" || unsupported.Granted != "" {
				t.Fatalf("err = %#v, want a WatchUnsupportedError", err)
			}
			if err.Error() != "this server can't watch yet: upgrade it, or attach to drive" {
				t.Errorf("err = %q", err)
			}
			var old *UnsupportedError
			if errors.As(err, &old) {
				t.Error("a watch offered the drive's commands as text")
			}
			if hs := w.watchHolds(); len(hs) != 0 || w.srv.ActiveHold(w.task.ID) != nil {
				t.Errorf("held: %+v", hs)
			}
			if exists(w.file("ran"))() {
				t.Error("a command ran")
			}
		})
	}
}

// 409 watch_unsupported: the task's machine has no read-only command.
// The server's own text is said, since it names the plugin and what to
// do (upgrade it, or start it).
func TestWatchUnsupportedByThePlugin(t *testing.T) {
	w := newWorld(t)
	w.program("ssh", "touch "+w.file("ran"))
	const text = "the kubernetes plugin (0.3.9) has no read-only attach command; upgrade the plugin, or attach to drive"
	w.reply(http.StatusConflict, client.CodeWatchUnsupported, text, "/takeover")
	_, err := Take(ctx(t), w.api, w.task.ID, Options{Watch: true})
	var unsupported *WatchUnsupportedError
	if !errors.As(err, &unsupported) || unsupported.Server != text {
		t.Fatalf("err = %#v, want a WatchUnsupportedError with the server's text", err)
	}
	if err.Error() != "can't watch: "+text {
		t.Errorf("err = %q", err)
	}
	if exists(w.file("ran"))() {
		t.Error("a command ran")
	}
}

// A drive's takeover answered with a 404 is still a server without the
// route, whose commands are shown as text: a watch's handling doesn't
// leak into it.
func TestDriveOnAServerWithoutTakeoverStillShowsTheCommand(t *testing.T) {
	w := newWorld(t)
	w.program("ssh", "exit 0")
	w.reply(http.StatusNotFound, client.CodeNotFound, "no", "/takeover")
	var old *UnsupportedError
	if _, err := Take(ctx(t), w.api, w.task.ID, Options{}); !errors.As(err, &old) {
		t.Errorf("err = %v, want an UnsupportedError", err)
	}
}

// Upgrading: the person detaches from the watch and says to drive. The
// drive hold is taken first and the watch given back after; then the
// drive runs the writable command, and its release hands the task back.
func TestWatchUpgradedToADrive(t *testing.T) {
	w := newWorld(t)
	w.program("ssh", `printf '%s\n' "$@" >> `+w.file("args")+`; echo --- >> `+w.file("args"))
	q := w.record(false)

	watch, err := take(ctx(t), w.api, w.task.ID, Options{Watch: true}, fast)
	if err != nil {
		t.Fatal(err)
	}
	asked := 0
	res, err := watch.Run(ctx(t), Terminal{Out: io.Discard, Err: io.Discard,
		Drive: func(context.Context) bool { asked++; return true }})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Drive || asked != 1 {
		t.Fatalf("result = %+v after %d questions, want Drive after one", res, asked)
	}
	// The watch hold is held until the drive hold is.
	if hs := w.watchHolds(); len(hs) != 1 || hs[0].ID != watch.Hold.ID {
		t.Fatalf("watch holds = %+v, want the watch kept until the upgrade", hs)
	}

	drive, err := watch.Upgrade(ctx(t), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if drive.Watching() || drive.Hold.Mode != client.ModeDrive {
		t.Errorf("upgraded hold = %+v, want a drive hold", drive.Hold)
	}
	if h := w.srv.ActiveHold(w.task.ID); h == nil || h.ID != drive.Hold.ID {
		t.Errorf("drive hold = %+v, want the upgrade's", h)
	}
	if hs := w.watchHolds(); len(hs) != 0 {
		t.Errorf("watch holds after the upgrade = %+v, want none", hs)
	}
	if st := w.status(); st != registry.TaskStatusHumanTakeover {
		t.Errorf("status = %s, want human-takeover", st)
	}
	want := []string{"takeover watch", "takeover drive", "release " + watch.Hold.ID}
	if got := q.list(); len(got) != 3 || !equal(got, want) {
		t.Errorf("requests = %v, want %v: the drive taken before the watch is given back", got, want)
	}

	if _, err := drive.Run(ctx(t), Terminal{Out: io.Discard, Err: io.Discard}); err != nil {
		t.Fatal(err)
	}
	runs := strings.Split(strings.TrimSuffix(readFile(t, w.file("args")), "---\n"), "---\n")
	if len(runs) != 2 || !strings.Contains(runs[0], "attach -r -t") || strings.Contains(runs[1], "attach -r") ||
		!strings.Contains(runs[1], "attach -t") {
		t.Errorf("the commands run = %q, want the read-only one, then the writable one", runs)
	}
	if st := w.status(); st != registry.TaskStatusAwaitingInput {
		t.Errorf("status after the drive = %s, want awaiting-input", st)
	}
}

func equal(a, b []string) bool { return strings.Join(a, "\n") == strings.Join(b, "\n") }

// Said no to driving, a watch ends as any other: its hold given back.
func TestWatchNotUpgraded(t *testing.T) {
	w := newWorld(t)
	w.program("ssh", "exit 0")
	s, err := take(ctx(t), w.api, w.task.ID, Options{Watch: true}, fast)
	if err != nil {
		t.Fatal(err)
	}
	res, err := s.Run(ctx(t), Terminal{Out: io.Discard, Err: io.Discard, Drive: func(context.Context) bool { return false }})
	if err != nil || res.Drive {
		t.Fatalf("Run = %+v, %v", res, err)
	}
	if hs := w.watchHolds(); len(hs) != 0 {
		t.Errorf("still watched: %+v", hs)
	}
}

// A drive is only asked about once the person detached from the watch:
// a watch that couldn't attach doesn't ask.
func TestWatchThatFailedDoesntAskToDrive(t *testing.T) {
	w := newWorld(t)
	w.program("ssh", "exit 255")
	s, err := take(ctx(t), w.api, w.task.ID, Options{Watch: true}, fast)
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.Run(ctx(t), Terminal{Out: io.Discard, Err: io.Discard,
		Drive: func(context.Context) bool { t.Error("asked to drive"); return true }})
	var failed *FailedError
	if !errors.As(err, &failed) {
		t.Errorf("err = %v, want a FailedError", err)
	}
}

// An upgrade to a task another session drives is refused as any drive
// is (task_held, to ask about force), and the watch is given back
// anyway: the person has left it.
func TestWatchUpgradeOfAHeldTask(t *testing.T) {
	w := newWorld(t)
	w.program("ssh", "exit 0")
	desk := w.client("desk", "")
	if _, err := desk.Takeover(ctx(t), w.task.ID, client.TakeoverRequest{}); err != nil {
		t.Fatal(err)
	}
	watch, err := take(ctx(t), w.api, w.task.ID, Options{Watch: true}, fast)
	if err != nil {
		t.Fatal(err)
	}
	if res, err := watch.Run(ctx(t), Terminal{Out: io.Discard, Err: io.Discard,
		Drive: func(context.Context) bool { return true }}); err != nil || !res.Drive {
		t.Fatalf("Run = %+v, %v", res, err)
	}
	_, err = watch.Upgrade(ctx(t), Options{})
	if !client.Is(err, client.CodeTaskHeld) {
		t.Fatalf("err = %v, want task_held", err)
	}
	if hs := w.watchHolds(); len(hs) != 0 {
		t.Errorf("watch holds = %+v, want the watch given back", hs)
	}
	// Forced, it is the person's.
	drive, err := watch.Upgrade(ctx(t), Options{Force: true})
	if err != nil {
		t.Fatalf("a forced upgrade: %v", err)
	}
	if h := w.srv.ActiveHold(w.task.ID); h == nil || h.ID != drive.Hold.ID {
		t.Errorf("drive hold = %+v, want the laptop's", h)
	}
	if err := drive.Release(ctx(t)); err != nil {
		t.Fatal(err)
	}
}

// One watch hold per session and task: another terminal of the same
// session that stops watching releases it for both. The watch still
// running learns it from its heartbeat, ends, and says how.
func TestWatchReleasedByAnotherTerminalOfTheSession(t *testing.T) {
	w := newWorld(t)
	w.program("ssh", "touch "+w.file("attached")+"; sleep 30")
	s, err := take(ctx(t), w.api, w.task.ID, Options{Watch: true}, fast)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := s.Run(ctx(t), Terminal{Out: io.Discard, Err: io.Discard})
		done <- err
	}()
	waitFor(t, "the watch to start", exists(w.file("attached")))
	if _, err := w.api.Release(ctx(t), w.task.ID, s.Hold.ID); err != nil {
		t.Fatal(err)
	}
	err = <-done
	var ended *EndedError
	if !errors.As(err, &ended) || ended.Reason != "released" || ended.Mode != client.ModeWatch {
		t.Fatalf("err = %#v, want the watch ended as released", err)
	}
	if !strings.Contains(err.Error(), "watch was released from another terminal") {
		t.Errorf("err = %q", err)
	}
}

// Upgrade is for a watch.
func TestUpgradeOfADrive(t *testing.T) {
	w := newWorld(t)
	w.program("ssh", "exit 0")
	s, err := take(ctx(t), w.api, w.task.ID, Options{}, fast)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Release(ctx(t))
	if _, err := s.Upgrade(ctx(t), Options{}); err == nil {
		t.Error("a drive was upgraded")
	}
}

// An upgrade whose watch couldn't be given back says so on every path
// (the review of #53: UpgradeAsking dropped it when the task was held):
// declined, the error isn't only "no drive was taken"; forced and
// failed, it is joined; forced and taken, it is the drive's KeptWatch.
func TestWatchUpgradeOfAHeldTaskWhoseWatchWontRelease(t *testing.T) {
	for _, tc := range []struct {
		name       string
		yes        bool
		forceFails bool
	}{
		{"declined", false, false},
		{"forced, and the drive failed", true, true},
		{"forced, and the drive taken", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorld(t)
			w.program("ssh", "exit 0")
			desk := w.client("desk", "")
			if _, err := desk.Takeover(ctx(t), w.task.ID, client.TakeoverRequest{}); err != nil {
				t.Fatal(err)
			}
			watch, err := take(ctx(t), w.api, w.task.ID, Options{Watch: true}, fast)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := watch.Run(ctx(t), Terminal{Out: io.Discard, Err: io.Discard,
				Drive: func(context.Context) bool { return true }}); err != nil {
				t.Fatal(err)
			}
			// From here a release is refused (not transient: no retry),
			// and with forceFails so is a forced takeover.
			f := func(r *http.Request) int {
				switch {
				case strings.HasSuffix(r.URL.Path, "/release"):
					return http.StatusForbidden
				case tc.forceFails && strings.HasSuffix(r.URL.Path, "/takeover"):
					body, _ := io.ReadAll(r.Body)
					r.Body = io.NopCloser(bytes.NewReader(body))
					if bytes.Contains(body, []byte(`"force":true`)) {
						return http.StatusForbidden
					}
				}
				return 0
			}
			w.envelope.Store(&envelope{"forbidden", "not now"})
			w.front.Store(&f)
			asked := 0
			drive, err := watch.UpgradeAsking(ctx(t), func(*client.Hold) bool { asked++; return tc.yes })
			w.front.Store(nil)
			if asked != 1 {
				t.Fatalf("asked %d times", asked)
			}
			var rel *ReleaseError
			switch {
			case !tc.yes:
				if !errors.Is(err, ErrLeftWithHolder) || !errors.As(err, &rel) {
					t.Errorf("err = %v, want left with the holder, and the watch's release error", err)
				}
			case tc.forceFails:
				if drive != nil || err == nil || !errors.As(err, &rel) {
					t.Errorf("drive %v, err = %v: want the drive's error with the watch's release error", drive, err)
				}
			default:
				if err != nil || drive == nil || !errors.As(drive.KeptWatch, &rel) {
					t.Fatalf("drive %+v, err %v: want the drive, with the watch's release error kept on it", drive, err)
				}
				_ = drive.Release(ctx(t))
			}
			if rel != nil && !strings.Contains(rel.Error(), "expires by itself") {
				t.Errorf("release error = %q, want when the hold expires", rel)
			}
			if len(w.watchHolds()) != 1 {
				t.Errorf("watch holds = %d, want the one that wasn't released", len(w.watchHolds()))
			}
		})
	}
}
