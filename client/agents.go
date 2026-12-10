package client

import (
	"context"
	"net/http"
	"time"
)

// Target is a machine agents run on, as GET /targets lists it: only what
// this client shows or looks one up by.
type Target struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Kind string `json:"kind"`
	Host string `json:"host"`
	User string `json:"user"`
}

// TargetAgent is an agent CLI on a target, as its last probe found it
// (server LOOM-71, LOOM-86), with its sign-in (LOOM-316).
type TargetAgent struct {
	AgentType string `json:"agent_type"`
	Available bool   `json:"available"`
	Version   string `json:"version"`
	// AuthStatus is what the CLI's own check said: logged_in, logged_out
	// or unknown. Auth.State is the word to show.
	AuthStatus string    `json:"auth_status"`
	CheckedAt  time.Time `json:"checked_at"`
	// Auth is nil when the CLI isn't installed or has no auth check.
	Auth *AgentAuth `json:"auth"`
}

// AgentAuth is an agent's sign-in on a target (server LOOM-316).
type AgentAuth struct {
	// State is logged_in, logged_out, expired, rate_limited or unknown.
	State     string     `json:"state"`
	Method    string     `json:"method"`
	Plan      string     `json:"plan"`
	ExpiresAt *time.Time `json:"expires_at"`
	// Problem is the sign-in screen a turn last stopped at.
	Problem *AgentSignInProblem `json:"problem"`
	// SignIn is the session Loomux opened for a person to sign the CLI
	// in, while it is open.
	SignIn *AgentSignInSession `json:"sign_in"`
}

// AgentSignInProblem is a sign-in screen a turn stopped at.
type AgentSignInProblem struct {
	// Kind is expired, invalid_credentials or signed_out.
	Kind       string    `json:"kind"`
	ObservedAt time.Time `json:"observed_at"`
}

// AgentSignInSession is an open sign-in session (server LOOM-316,
// LOOM-317).
type AgentSignInSession struct {
	TmuxSession string    `json:"tmux_session"`
	StartedAt   time.Time `json:"started_at"`
	// AttachCommand is tmux on the target itself; AttachCommands the
	// ways to get there and run it, as attach-info's (none for a local
	// target).
	AttachCommand  string          `json:"attach_command"`
	AttachCommands []AttachCommand `json:"attach_commands"`
	// CaptureCommand prints the whole sign-in pane, scrollback included,
	// on the target: where to read the login URL again (LOOM-317).
	CaptureCommand string `json:"capture_command"`
	// LoginURL is the URL the agent's CLI printed, only in the answer to
	// the sign-in call that just read it (LOOM-317). The server never
	// stores or logs it; neither does this client.
	LoginURL string `json:"login_url"`
}

// AgentSignIn is POST /targets/{id}/agents/{agent_type}/sign-in's answer.
type AgentSignIn struct {
	Agent TargetAgent `json:"agent"`
	// Opened: a session was opened now. Reused: the one open was handed
	// back. Neither: the agent is signed in.
	Opened bool `json:"opened"`
	Reused bool `json:"reused"`
}

// SignedIn says the agent is signed in as the server derives it:
// Auth.State logged_in with no sign-in problem (an expiry or a problem
// wins over the CLI's own word), or rate_limited while the CLI itself
// says logged_in (a usage limit outranks logged_in in the derived state,
// but the agent is signed in). Without Auth, the CLI's AuthStatus.
func (a *TargetAgent) SignedIn() bool {
	if a.Auth == nil {
		return a.AuthStatus == "logged_in"
	}
	if a.Auth.Problem != nil {
		return false
	}
	return a.Auth.State == "logged_in" || (a.Auth.State == "rate_limited" && a.AuthStatus == "logged_in")
}

// Targets is GET /targets.
func (c *Client) Targets(ctx context.Context) ([]Target, error) {
	var out struct {
		Targets []Target `json:"targets"`
	}
	err := c.do(ctx, request{method: http.MethodGet, path: "/targets", ok: []int{200}, out: &out})
	return out.Targets, err
}

// TargetAgents is GET /targets/{id}/agents: the agent CLIs as the last
// probe found them.
func (c *Client) TargetAgents(ctx context.Context, targetID string) ([]TargetAgent, error) {
	var out struct {
		Agents []TargetAgent `json:"agents"`
	}
	err := c.do(ctx, request{method: http.MethodGet, path: "/targets/" + seg(targetID) + "/agents", ok: []int{200}, out: &out})
	return out.Agents, err
}

// ProbeTarget is POST /targets/{id}/probe: the target's health and agent
// CLIs checked again now, sign-ins included. Only its agents are kept.
func (c *Client) ProbeTarget(ctx context.Context, targetID string) ([]TargetAgent, error) {
	var out struct {
		Agents []TargetAgent `json:"agents"`
	}
	err := c.do(ctx, request{method: http.MethodPost, path: "/targets/" + seg(targetID) + "/probe", ok: []int{200}, out: &out})
	return out.Agents, err
}

// SignInAgent is POST /targets/{id}/agents/{agent_type}/sign-in: opens
// the agent CLI's own login in a tmux session on the target for a person
// to attach to, or hands back the one open; a signed-in agent opens
// nothing unless restart, which also replaces one open. Errors: 404 no
// such target or agent type, CodeAgentUnavailable, CodeNoSignIn,
// CodeTargetUnreachable, 501 a server without sign-ins.
func (c *Client) SignInAgent(ctx context.Context, targetID, agentType string, restart bool) (*AgentSignIn, error) {
	var s AgentSignIn
	err := c.do(ctx, request{method: http.MethodPost, path: "/targets/" + seg(targetID) + "/agents/" + seg(agentType) + "/sign-in",
		body: map[string]bool{"restart": restart}, ok: []int{200}, out: &s})
	return ok(&s, err)
}
