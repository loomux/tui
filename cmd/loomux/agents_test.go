package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Loomux/tui/client"
)

// The server's own answers, recorded at v0.4.7
// (testdata/agent-sign-in/README.md).
func fixture(t *testing.T, name string) (int, []byte) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "agent-sign-in", name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		Status int             `json:"status"`
		Body   json.RawMessage `json:"body"`
	}
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	return f.Status, f.Body
}

const loginURL = "https://claude.ai/oauth/authorize?code=true&client_id=00000000-0000-4000-8000-000000000000&response_type=code&redirect_uri=https%3A%2F%2Fplatform.claude.com%2Foauth%2Fcode%2Fcallback&scope=user%3Ainference&code_challenge=example-challenge&code_challenge_method=S256&state=example-state"

type agentsServer struct {
	mu    sync.Mutex
	calls []string
	// bodies are the sign-in requests' bodies.
	bodies []string
	auth   []string
}

// serveAgents is a server answering with the recorded fixtures: the
// target list, the stored agents, the probes in turn (the last repeats)
// and the sign-in answers in turn; status 401 answers everything with
// the API's 401.
func serveAgents(t *testing.T, probes, signIns []string) (*agentsServer, string) {
	t.Helper()
	s := &agentsServer{}
	var p, si int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.calls = append(s.calls, r.Method+" "+r.URL.Path)
		s.auth = append(s.auth, r.Header.Get("Authorization"))
		var name string
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v1/targets":
			name = "targets"
		case "GET /api/v1/targets/t-build/agents":
			name = "agents-list"
		case "POST /api/v1/targets/t-build/probe":
			name = probes[min(p, len(probes)-1)]
			p++
		case "POST /api/v1/targets/t-build/agents/claude-code/sign-in":
			var b bytes.Buffer
			_, _ = b.ReadFrom(r.Body)
			s.bodies = append(s.bodies, b.String())
			name = signIns[min(si, len(signIns)-1)]
			si++
		default:
			http.Error(w, `{"error":"not found","code":"not_found"}`, http.StatusNotFound)
			return
		}
		if name == "401" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"unauthorized","code":"unauthorized"}`))
			return
		}
		status, body := fixture(t, name)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	setup(t, "default_profile = \"test\"\ntoken_store = \"file\"\n\n[profiles.test]\nserver = \""+srv.URL+"\"\n", "test")
	old := signInPoll
	signInPoll = 5 * time.Millisecond
	t.Cleanup(func() { signInPoll = old })
	return s, srv.URL
}

func (s *agentsServer) probes() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, c := range s.calls {
		if strings.HasSuffix(c, "/probe") {
			n++
		}
	}
	return n
}

func runAgents(t *testing.T, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errb bytes.Buffer
	code = run(append([]string{"agents"}, args...), &out, &errb)
	// Not the file store's warning about the test token.
	var kept []string
	for _, l := range strings.SplitAfter(errb.String(), "\n") {
		if !strings.HasPrefix(l, "warning: the token for profile") {
			kept = append(kept, l)
		}
	}
	return code, out.String(), strings.Join(kept, "")
}

// row is the status table's row for agent, its columns.
func row(t *testing.T, out, agent string) []string {
	t.Helper()
	for _, l := range strings.Split(out, "\n") {
		if f := strings.Fields(l); len(f) > 1 && f[1] == agent {
			return f
		}
	}
	t.Fatalf("no row for %s:\n%s", agent, out)
	return nil
}

func wantLines(t *testing.T, out string, lines ...string) {
	t.Helper()
	for _, l := range lines {
		if !strings.Contains(out, l) {
			t.Errorf("output lacks %q:\n%s", l, out)
		}
	}
}

func TestAgentsSignInSignedIn(t *testing.T) {
	s, _ := serveAgents(t, []string{"probe-waiting", "probe-signed-in"}, []string{"signin-opened"})
	code, out, stderr := runAgents(t, "sign-in", "--target", "build", "--agent", "claude-code")
	if code != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	wantLines(t, out,
		"Loomux opened the sign-in for claude-code on build.\n",
		"The login URL, to open or copy without attaching:\n  "+loginURL+"\n",
		"Attach and finish the login there:\n"+
			"  ssh: ssh dev@build.example.net -t 'tmux -L loomux-apitest attach -t loomux-signin-claude-code'\n"+
			"  on the machine: tmux -L loomux-apitest attach -t loomux-signin-claude-code\n",
		"The code won't echo as you type it: paste it once, then press Enter.\n",
		"If the login URL scrolls off, print the whole screen on the machine:\n  tmux -L loomux-apitest capture-pane -p -J -S - -t loomux-signin-claude-code\n",
		"Waiting up to 3m0s for the sign-in to finish",
		"\nSigned in: claude-code on build is logged_in now.\n",
	)
	if s.probes() != 2 {
		t.Errorf("%d probes, want 2: %v", s.probes(), s.calls)
	}
	if len(s.bodies) != 1 || s.bodies[0] != `{"restart":false}` {
		t.Errorf("sign-in bodies = %q", s.bodies)
	}
	for _, a := range s.auth {
		if a != "Bearer token-test" {
			t.Errorf("Authorization = %q, want the profile's token", a)
		}
	}
	if stderr != "" {
		t.Errorf("stderr = %q", stderr)
	}
}

func TestAgentsSignInLocalTarget(t *testing.T) {
	serveAgents(t, []string{"probe-waiting"}, []string{"signin-opened-local"})
	code, out, _ := runAgents(t, "sign-in", "--target", "t-build", "--agent", "claude-code", "--wait", "0")
	if code != 0 {
		t.Fatalf("exit %d", code)
	}
	wantLines(t, out, "Attach and finish the login there:\n  on the machine: tmux -L loomux-apitest attach -t loomux-signin-claude-code\nThe code",
		"Then check: loomux agents --target build --refresh\n")
	if strings.Contains(out, "Waiting") {
		t.Errorf("--wait 0 waited:\n%s", out)
	}
}

func TestAgentsSignInFailed(t *testing.T) {
	serveAgents(t, []string{"probe-failed"}, []string{"signin-opened"})
	code, _, stderr := runAgents(t, "sign-in", "--target", "build", "--agent", "claude-code", "--restart")
	if code != 1 {
		t.Fatalf("exit %d, want 1", code)
	}
	wantLines(t, stderr, `loomux: the sign-in for claude-code on build failed: the agent reports "invalid_credentials"; `+
		"run `loomux agents sign-in --restart --wait 0 --target build --agent claude-code` and try again\n")
}

func TestAgentsSignInRestart(t *testing.T) {
	s, _ := serveAgents(t, []string{"probe-waiting"}, []string{"signin-opened"})
	if code, _, stderr := runAgents(t, "sign-in", "--target", "build", "--agent", "claude-code", "--restart", "--wait", "0"); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	if len(s.bodies) != 1 || s.bodies[0] != `{"restart":true}` {
		t.Errorf("sign-in bodies = %q", s.bodies)
	}
}

func TestAgentsSignInClosed(t *testing.T) {
	serveAgents(t, []string{"probe-closed"}, []string{"signin-opened"})
	code, _, stderr := runAgents(t, "sign-in", "--target", "build", "--agent", "claude-code")
	if code != 1 {
		t.Fatalf("exit %d, want 1", code)
	}
	wantLines(t, stderr, "the sign-in session for claude-code on build closed while the agent is still logged_out")
}

func TestAgentsSignInStillWaiting(t *testing.T) {
	_, _ = serveAgents(t, []string{"probe-waiting"}, []string{"signin-opened"})
	// Whether a probe fits in the wait depends on the machine's speed, so
	// only the report is checked here; the other wait tests count probes.
	code, out, _ := runAgents(t, "sign-in", "--target", "build", "--agent", "claude-code", "--wait", "60ms")
	if code != 0 {
		t.Fatalf("exit %d", code)
	}
	wantLines(t, out, "\nStill waiting: claude-code on build is logged_out. Check again with `loomux agents --target build --refresh`.\n")
	if strings.Contains(out, "Signed in") || strings.Contains(out, "Stopped waiting") {
		t.Errorf("stdout:\n%s", out)
	}
}

// --profile (and the other flags) may come before the subcommand or after
// it, as the usage shows, and before agents itself.
func TestAgentsProfilePlacement(t *testing.T) {
	serveAgents(t, []string{"probe-waiting"}, []string{"signin-opened"})
	for _, args := range [][]string{
		{"agents", "--profile", "test", "sign-in", "--target", "build", "--agent", "claude-code", "--wait", "0"},
		{"agents", "sign-in", "--profile", "test", "--target", "build", "--agent", "claude-code", "--wait", "0"},
		{"--profile", "test", "agents", "sign-in", "--target", "build", "--agent", "claude-code", "--wait", "0"},
		{"agents", "--target", "build", "sign-in", "--agent", "claude-code", "--wait", "0"},
	} {
		var out, errb bytes.Buffer
		if code := run(args, &out, &errb); code != 0 || !strings.Contains(out.String(), "Loomux opened the sign-in for claude-code on build.") {
			t.Errorf("%q: exit %d, stdout %q, stderr %q", args, code, out.String(), errb.String())
		}
	}
	// An unknown profile is that profile's error, not a usage error.
	var out, errb bytes.Buffer
	if code := run([]string{"agents", "--profile", "nope", "sign-in", "--target", "build", "--agent", "claude-code"}, &out, &errb); code != 1 {
		t.Errorf("unknown profile: exit %d, stderr %q", code, errb.String())
	}
}

func TestAgentsSignInNoURL(t *testing.T) {
	serveAgents(t, nil, []string{"signin-reused-no-url"})
	code, out, _ := runAgents(t, "sign-in", "--target", "build", "--agent", "claude-code", "--wait", "0")
	if code != 0 {
		t.Fatalf("exit %d", code)
	}
	wantLines(t, out, "Already open: the sign-in for claude-code on build.\n",
		"Loomux couldn't read the login URL yet: the capture command below shows it.\n",
		"capture-pane -p -J -S - -t loomux-signin-claude-code")
	if strings.Contains(out, "https://") {
		t.Errorf("a URL printed:\n%s", out)
	}
}

func TestAgentsSignInAlreadySignedIn(t *testing.T) {
	serveAgents(t, nil, []string{"signin-already-signed-in"})
	code, out, _ := runAgents(t, "sign-in", "--target", "build", "--agent", "claude-code")
	if code != 0 {
		t.Fatalf("exit %d", code)
	}
	if out != "claude-code on build is already signed in (claude.ai): nothing to open. Use --restart to sign in again.\n" {
		t.Errorf("stdout = %q", out)
	}
}

func TestAgentsSignInRefused(t *testing.T) {
	for _, tc := range []struct{ fixture, want string }{
		{"signin-not-installed", "loomux: claude-code isn't installed on build\n"},
		{"signin-unreachable", "loomux: build couldn't be reached: the target couldn't be reached\n"},
	} {
		serveAgents(t, nil, []string{tc.fixture})
		code, _, stderr := runAgents(t, "sign-in", "--target", "build", "--agent", "claude-code")
		if code != 1 || stderr != tc.want {
			t.Errorf("%s: exit %d, stderr %q, want %q", tc.fixture, code, stderr, tc.want)
		}
	}
}

func TestAgentsNoSuchMachine(t *testing.T) {
	serveAgents(t, nil, nil)
	code, _, stderr := runAgents(t, "sign-in", "--target", "nope", "--agent", "claude-code")
	if code != 1 || stderr != "loomux: no machine named \"nope\": loomux agents lists them\n" {
		t.Errorf("exit %d, stderr %q", code, stderr)
	}
}

// The API's 401 drops the stored token, as everywhere else.
func TestAgentsUnauthorized(t *testing.T) {
	serveAgents(t, nil, []string{"401"})
	code, _, stderr := runAgents(t, "sign-in", "--target", "build", "--agent", "claude-code")
	if code != 1 || !strings.Contains(stderr, "loomux login") {
		t.Errorf("exit %d, stderr %q, want the sign-in-again message", code, stderr)
	}
	code, _, stderr = runAgents(t)
	if code != 1 || !strings.Contains(stderr, "not signed in to profile") {
		t.Errorf("after the 401: exit %d, stderr %q, want the token gone", code, stderr)
	}
}

func TestAgentsStatus(t *testing.T) {
	s, _ := serveAgents(t, []string{"probe-signed-in"}, nil)
	code, out, stderr := runAgents(t)
	if code != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	lines := strings.Split(out, "\n")
	if !strings.HasPrefix(lines[0], "MACHINE  AGENT        STATE          METHOD") {
		t.Errorf("header = %q", lines[0])
	}
	if r := row(t, out, "claude-code"); r[0] != "build" || r[2] != "logged_out" || strings.Join(r[len(r)-2:], " ") != "sign-in open" {
		t.Errorf("claude-code row = %q", r)
	}
	if r := row(t, out, "codex"); r[2]+" "+r[3] != "not installed" {
		t.Errorf("codex row = %q", r)
	}
	wantLines(t, out,
		"\nSign-in open for claude-code on build; attach and finish the login:\n"+
			"  ssh: ssh dev@build.example.net -t 'tmux -L loomux-apitest attach -t loomux-signin-claude-code'\n",
		"The code won't echo as you type it: paste it once, then press Enter.\n",
		"For the login URL itself: loomux agents sign-in --target build --agent claude-code --wait 0\n")
	if s.probes() != 0 {
		t.Errorf("status probed without --refresh: %v", s.calls)
	}

	code, out, _ = runAgents(t, "status", "--target", "build", "--refresh")
	if code != 0 || s.probes() != 1 {
		t.Fatalf("--refresh: exit %d, %d probes", code, s.probes())
	}
	_, body := fixture(t, "probe-signed-in")
	var probed struct {
		Agents []client.TargetAgent `json:"agents"`
	}
	if err := json.Unmarshal(body, &probed); err != nil || probed.Agents[0].Auth.ExpiresAt == nil {
		t.Fatalf("fixture: %v", err)
	}
	expires := probed.Agents[0].Auth.ExpiresAt.Local().Format("2006-01-02")
	if r := row(t, out, "claude-code"); strings.Join(r[2:6], " ") != "logged_in claude.ai max "+expires {
		t.Errorf("claude-code row = %q", r)
	}
	if strings.Contains(out, "Sign-in open") {
		t.Errorf("a signed-in agent's sign-in shown:\n%s", out)
	}
}

// A machine that couldn't be checked is in the table, and fails the
// command.
func TestAgentsStatusFailure(t *testing.T) {
	serveAgents(t, []string{"signin-unreachable"}, nil)
	code, out, stderr := runAgents(t, "--target", "build", "--refresh")
	if code != 1 || stderr != "loomux: couldn't check build: see the table\n" {
		t.Errorf("exit %d, stderr %q", code, stderr)
	}
	if r := row(t, out, "-"); r[0] != "build" || r[2] != "error:" {
		t.Errorf("row = %q", r)
	}
}

// The 401 rule holds inside the status and wait loops too: the token is
// dropped and the command says to sign in again.
func TestAgentsUnauthorizedInLoops(t *testing.T) {
	for _, args := range [][]string{
		{"--refresh"},
		{"sign-in", "--target", "build", "--agent", "claude-code"},
	} {
		serveAgents(t, []string{"401"}, []string{"signin-opened"})
		code, _, stderr := runAgents(t, args...)
		if code != 1 || !strings.Contains(stderr, "loomux login") {
			t.Errorf("%q: exit %d, stderr %q", args, code, stderr)
		}
		if code, _, stderr := runAgents(t); code != 1 || !strings.Contains(stderr, "not signed in to profile") {
			t.Errorf("%q: after the 401, exit %d, stderr %q, want the token gone", args, code, stderr)
		}
	}
}

func TestAgentsUsage(t *testing.T) {
	serveAgents(t, nil, nil)
	for _, args := range [][]string{
		{"sign-in", "--target", "build"},
		{"sign-in", "--agent", "claude-code"},
		{"sign-in", "--target", "build", "--agent", "claude-code", "--refresh"},
		{"status", "--restart"},
		{"--wait", "1m"},
		{"nope"},
		{"status", "extra"},
		{"--help"},
	} {
		code, out, stderr := runAgents(t, args...)
		if code != 2 || out != "" || !strings.Contains(stderr, "usage: loomux agents") {
			t.Errorf("%q: exit %d, stdout %q, stderr %q", args, code, out, stderr)
		}
	}
}

func TestJudgeSignIn(t *testing.T) {
	at := func(m int) time.Time { return time.Date(2026, 12, 10, 12, m, 0, 0, time.UTC) }
	open := &client.AgentSignInSession{TmuxSession: "loomux-signin-claude-code"}
	agent := func(state, status string, problem *client.AgentSignInProblem, s *client.AgentSignInSession) client.TargetAgent {
		return client.TargetAgent{AgentType: "claude-code", Available: true, AuthStatus: status,
			Auth: &client.AgentAuth{State: state, Problem: problem, SignIn: s}}
	}
	expired := &client.AgentSignInProblem{Kind: "expired", ObservedAt: at(0)}
	for _, tc := range []struct {
		name             string
		initial, current client.TargetAgent
		want             signInOutcome
		problem          string
	}{
		{"still signed out", agent("logged_out", "logged_out", nil, open), agent("logged_out", "logged_out", nil, open), signInWaiting, ""},
		{"signed in", agent("logged_out", "logged_out", nil, open), agent("logged_in", "logged_in", nil, nil), signInDone, ""},
		{"usage limit, the CLI signed in", agent("logged_out", "logged_out", nil, open), agent("rate_limited", "logged_in", nil, nil), signInDone, ""},
		{"a new problem", agent("logged_out", "logged_out", nil, open),
			agent("logged_out", "logged_out", &client.AgentSignInProblem{Kind: "invalid_credentials", ObservedAt: at(1)}, open), signInFailed, "invalid_credentials"},
		{"the problem it started with", agent("expired", "logged_in", expired, open), agent("expired", "logged_in", expired, open), signInWaiting, ""},
		{"that problem seen again", agent("expired", "logged_in", expired, open),
			agent("expired", "logged_in", &client.AgentSignInProblem{Kind: "expired", ObservedAt: at(5)}, open), signInFailed, "expired"},
		{"newly expired", agent("logged_out", "logged_out", nil, open), agent("expired", "logged_in", nil, open), signInFailed, "expired"},
		{"expired from the start", agent("expired", "logged_in", nil, open), agent("expired", "logged_in", nil, open), signInWaiting, ""},
		{"expired, though the CLI says signed in", agent("logged_out", "logged_out", nil, open), agent("expired", "logged_in", nil, nil), signInFailed, "expired"},
		{"closed while signed out", agent("logged_out", "logged_out", nil, open), agent("logged_out", "logged_out", nil, nil), signInClosed, ""},
	} {
		got, problem := judgeSignIn(tc.initial, tc.current)
		if got != tc.want || problem != tc.problem {
			t.Errorf("%s: judgeSignIn = %v %q, want %v %q", tc.name, got, problem, tc.want, tc.problem)
		}
	}
}
