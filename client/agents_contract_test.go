package client_test

// Contract tests for agent sign-in (LOOM-344): the client's calls against
// the pinned server's real API handlers, with the sign-in and probe
// behind them faked (the server's own api.AgentSignIns and
// api.TargetProber), since apitest runs no agents.

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Loomux/server/api"
	"github.com/Loomux/server/api/apitest"
	"github.com/Loomux/server/registry"
	"github.com/Loomux/server/targets"

	"github.com/Loomux/tui/client"
)

const testLoginURL = "https://claude.ai/oauth/authorize?code=true&client_id=00000000-0000-4000-8000-000000000000&response_type=code&code_challenge=example-challenge&code_challenge_method=S256&state=example-state"

// fakeSignIns is the server side of a sign-in: what PrepareAgentSignIn
// answers, and the agents a probe finds.
type fakeSignIns struct {
	mu       sync.Mutex
	result   *api.AgentSignInResult
	err      error
	restarts []bool
	probe    []*registry.TargetAgent
}

func (f *fakeSignIns) PrepareAgentSignIn(_ context.Context, targetID, _ string, restart bool) (*api.AgentSignInResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.restarts = append(f.restarts, restart)
	if f.err != nil {
		return nil, f.err
	}
	f.result.Agent.TargetID = targetID
	return f.result, nil
}

func (f *fakeSignIns) CloseAgentSignIn(context.Context, string, string) error { return nil }

func (f *fakeSignIns) ProbeTarget(_ context.Context, targetID string) (*registry.TargetHealth, []*registry.TargetAgent, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, a := range f.probe {
		a.TargetID = targetID
	}
	return &registry.TargetHealth{TargetID: targetID, Reachable: true, ProbedAt: time.Now()}, f.probe, nil
}

func signedOutAgent(open bool) *registry.TargetAgent {
	now := time.Now().Add(-time.Minute)
	a := &registry.TargetAgent{AgentType: apitest.DefaultAgentType, Available: true, Version: "2.1.332 (Claude Code)",
		AuthStatus: registry.AgentAuthLoggedOut, CheckedAt: now}
	if open {
		a.SignInSession, a.SignInStartedAt = "loomux-signin-claude-code", &now
	}
	return a
}

func signInServer(t *testing.T, f *fakeSignIns) (*apitest.Server, *client.Client, *registry.Target) {
	t.Helper()
	srv := apitest.New(t, apitest.WithAPIOptions(api.WithAgentSignIns(f), api.WithTargetProber(f)))
	target := srv.SeedTarget("build")
	return srv, newClient(t, srv), target
}

func TestContractTargets(t *testing.T) {
	_, c, target := signInServer(t, &fakeSignIns{})
	list, err := c.Targets(ctx(t))
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].ID != target.ID || list[0].Name != "build" || list[0].Kind != "remote" ||
		list[0].Host != "build.test" || list[0].User != "loomux" {
		t.Fatalf("targets = %+v, want %s", list, target.ID)
	}
}

// The sign-in answer carries the login URL, the capture command and the
// ways to attach; the stored list and a probe carry the session, never
// the URL.
func TestContractSignInAgent(t *testing.T) {
	f := &fakeSignIns{result: &api.AgentSignInResult{Agent: signedOutAgent(true), Opened: true, LoginURL: testLoginURL}}
	srv, c, target := signInServer(t, f)

	got, err := c.SignInAgent(ctx(t), target.ID, apitest.DefaultAgentType, false)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Opened || got.Reused || got.Agent.AgentType != apitest.DefaultAgentType || got.Agent.SignedIn() {
		t.Fatalf("sign-in = %+v", got)
	}
	auth := got.Agent.Auth
	if auth == nil || auth.State != "logged_out" || auth.SignIn == nil {
		t.Fatalf("auth = %+v, want logged_out with a sign-in open", auth)
	}
	s := auth.SignIn
	if s.LoginURL != testLoginURL {
		t.Errorf("login_url = %q, want %q", s.LoginURL, testLoginURL)
	}
	if s.TmuxSession != "loomux-signin-claude-code" || s.StartedAt.IsZero() {
		t.Errorf("session = %+v", s)
	}
	if !strings.Contains(s.AttachCommand, "attach -t loomux-signin-claude-code") ||
		!strings.Contains(s.CaptureCommand, "capture-pane -p -J -S - -t loomux-signin-claude-code") {
		t.Errorf("attach_command = %q, capture_command = %q", s.AttachCommand, s.CaptureCommand)
	}
	if len(s.AttachCommands) == 0 || s.AttachCommands[0].Via != "ssh" || !strings.Contains(s.AttachCommands[0].Command, "loomux@build.test") ||
		len(s.AttachCommands[0].Argv) == 0 {
		t.Errorf("attach_commands = %+v, want the ssh form first", s.AttachCommands)
	}

	// Stored: the session, not the URL.
	if err := srv.Store.SetTargetAgent(context.Background(), &registry.TargetAgent{TargetID: target.ID, AgentType: apitest.DefaultAgentType,
		Available: true, AuthStatus: registry.AgentAuthLoggedOut, CheckedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if err := srv.Store.SetAgentSignInSession(context.Background(), target.ID, apitest.DefaultAgentType, "loomux-signin-claude-code", time.Now()); err != nil {
		t.Fatal(err)
	}
	agents, err := c.TargetAgents(ctx(t), target.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(agents) != 1 || agents[0].Auth == nil || agents[0].Auth.SignIn == nil || agents[0].Auth.SignIn.LoginURL != "" ||
		agents[0].Auth.SignIn.CaptureCommand == "" {
		t.Fatalf("agents = %+v, want the open sign-in without its URL", agents)
	}

	// The restart goes through.
	if _, err := c.SignInAgent(ctx(t), target.ID, apitest.DefaultAgentType, true); err != nil {
		t.Fatal(err)
	}
	if f.restarts[0] || !f.restarts[1] {
		t.Errorf("restarts = %v, want [false true]", f.restarts)
	}
}

func TestContractSignInAgentSignedIn(t *testing.T) {
	expires := time.Now().Add(24 * time.Hour)
	a := &registry.TargetAgent{AgentType: apitest.DefaultAgentType, Available: true, AuthStatus: registry.AgentAuthLoggedIn,
		AuthMethod: "claude.ai", AuthPlan: "max", AuthExpiresAt: &expires, CheckedAt: time.Now()}
	_, c, target := signInServer(t, &fakeSignIns{result: &api.AgentSignInResult{Agent: a}})
	got, err := c.SignInAgent(ctx(t), target.ID, apitest.DefaultAgentType, false)
	if err != nil {
		t.Fatal(err)
	}
	if got.Opened || got.Reused || !got.Agent.SignedIn() || got.Agent.Auth.SignIn != nil || got.Agent.Auth.Method != "claude.ai" ||
		got.Agent.Auth.Plan != "max" || got.Agent.Auth.ExpiresAt == nil {
		t.Fatalf("sign-in = %+v (auth %+v), want signed in, nothing opened", got, got.Agent.Auth)
	}
}

func TestContractSignInAgentErrors(t *testing.T) {
	for _, tc := range []struct {
		err  error
		code string
	}{
		{api.ErrAgentNotInstalled, client.CodeAgentUnavailable},
		{api.ErrNoAgentSignIn, client.CodeNoSignIn},
		{targets.ErrUnreachable, client.CodeTargetUnreachable},
		{registry.ErrNotFound, client.CodeNotFound},
	} {
		_, c, target := signInServer(t, &fakeSignIns{err: tc.err})
		_, err := c.SignInAgent(ctx(t), target.ID, apitest.DefaultAgentType, false)
		if !client.Is(err, tc.code) {
			t.Errorf("%v: err = %v, want %s", tc.err, err, tc.code)
		}
	}
	// A server without sign-ins.
	srv := apitest.New(t)
	_, err := newClient(t, srv).SignInAgent(ctx(t), srv.SeedTarget("build").ID, apitest.DefaultAgentType, false)
	if !client.Is(err, client.CodeNotImplemented) {
		t.Errorf("err = %v, want not_implemented", err)
	}
}

func TestContractProbeTarget(t *testing.T) {
	problemAt := time.Now()
	failed := signedOutAgent(true)
	failed.SignInProblem, failed.SignInProblemAt = registry.AgentSignInInvalid, &problemAt
	_, c, target := signInServer(t, &fakeSignIns{probe: []*registry.TargetAgent{failed}})
	agents, err := c.ProbeTarget(ctx(t), target.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(agents) != 1 {
		t.Fatalf("agents = %+v", agents)
	}
	a := agents[0]
	if a.Auth == nil || a.Auth.Problem == nil || a.Auth.Problem.Kind != "invalid_credentials" || a.Auth.Problem.ObservedAt.IsZero() ||
		a.Auth.SignIn == nil || a.Auth.SignIn.LoginURL != "" || a.SignedIn() {
		t.Fatalf("agent = %+v (auth %+v), want the problem and the open sign-in, no URL", a, a.Auth)
	}
}
