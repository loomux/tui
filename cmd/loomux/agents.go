package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/Loomux/tui/client"
)

// loomux agents (LOOM-344): the agent CLIs on the server's machines and
// their sign-in, and an agent's sign-in itself (server LOOM-316,
// LOOM-317). The same calls, words and wait as the server's own
// `loomuxd agents`, from a terminal signed in with loomux login.

const agentsUsage = `usage: loomux agents [--profile NAME] [status] [--target NAME|ID] [--refresh]
       loomux agents [--profile NAME] sign-in --target NAME|ID --agent TYPE [--restart] [--wait DURATION]

  status    the agent CLIs on each machine and whether they are signed in
            (what the last check found; --refresh checks again)
  sign-in   open an agent's own sign-in on a machine, then say how to
            finish it: the login URL to open or copy, the commands to
            attach, and the command that prints the sign-in screen again.
            Then wait for it to finish (--wait 0 doesn't)

  --target NAME|ID  the machine (status: every machine)
  --refresh         status: check the agents again now
  --agent TYPE      the agent, as status names it (claude-code, codex)
  --restart         sign-in: open a fresh one, also for a signed-in agent
                    (to sign in to another account)
  --wait DURATION   sign-in: how long to wait for it to finish (default 3m)
`

// defaultSignInWait is how long sign-in waits by default: enough to
// attach, approve in the browser and paste the code.
const defaultSignInWait = 3 * time.Minute

// signInPoll is the gap between checks while waiting. A variable so tests
// needn't wait seconds.
var signInPoll = 5 * time.Second

// agentsMain runs `loomux agents args…` for profile (--profile before
// agents; one after it wins) and returns the exit status: 0, 1 for a
// failure, 2 for a usage error. Flags may come before the subcommand
// (`loomux agents --profile prod sign-in …`) or after it.
func agentsMain(profile string, args []string, stdout, stderr io.Writer) int {
	sub := "status"
	fs := flag.NewFlagSet("agents", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&profile, "profile", profile, "")
	target := fs.String("target", "", "")
	refresh := fs.Bool("refresh", false, "")
	agent := fs.String("agent", "", "")
	restart := fs.Bool("restart", false, "")
	wait := fs.Duration("wait", defaultSignInWait, "")
	err := fs.Parse(args)
	if err == nil && fs.NArg() > 0 {
		// The flag package stops at the first word: the subcommand, whose
		// own flags follow it.
		sub = fs.Arg(0)
		err = fs.Parse(fs.Args()[1:])
	}
	if err != nil || fs.NArg() != 0 {
		fmt.Fprint(stderr, agentsUsage)
		return 2
	}
	set := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { set[f.Name] = true })
	switch {
	case sub == "status" && !set["agent"] && !set["restart"] && !set["wait"]:
	case sub == "sign-in" && !set["refresh"]:
		if *target == "" || *agent == "" {
			fmt.Fprintln(stderr, "loomux agents sign-in: --target and --agent are required")
			fmt.Fprint(stderr, agentsUsage)
			return 2
		}
	default:
		fmt.Fprint(stderr, agentsUsage)
		return 2
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	s, err := signIn(profile, stderr)
	if err == nil {
		if sub == "status" {
			err = agentsStatus(ctx, s.client, *target, *refresh, stdout)
		} else {
			err = agentSignIn(ctx, s.client, *target, *agent, *restart, *wait, stdout)
		}
		// The API's own 401 drops the stored token and says to sign in
		// again.
		err = s.signedOut(err)
	}
	if err != nil {
		explain(stderr, err)
		return 1
	}
	return 0
}

// targetsMatching lists the server's targets, only the one with that name
// or id when want is set (none such is an error).
func targetsMatching(ctx context.Context, c *client.Client, want string) ([]client.Target, error) {
	list, err := c.Targets(ctx)
	if err != nil {
		return nil, err
	}
	if want == "" {
		return list, nil
	}
	for _, t := range list {
		if t.ID == want || t.Name == want {
			return []client.Target{t}, nil
		}
	}
	return nil, fmt.Errorf("no machine named %q: loomux agents lists them", want)
}

// agentState is the agent's one word for the table.
func agentState(a client.TargetAgent) string {
	switch {
	case !a.Available:
		return "not installed"
	case a.Auth == nil || a.Auth.State == "":
		return "-"
	}
	return a.Auth.State
}

// attachLines are the ways to attach to s, the plain tmux command on the
// target last.
func attachLines(s *client.AgentSignInSession) []string {
	var lines []string
	for _, c := range s.AttachCommands {
		lines = append(lines, c.Via+": "+c.Command)
	}
	return append(lines, "on the machine: "+s.AttachCommand)
}

// printSignInHelp prints what goes beside the attach commands (LOOM-317):
// that the CLI hides the pasted code, and where to read the whole login
// screen again when the URL has scrolled off.
func printSignInHelp(w io.Writer, s *client.AgentSignInSession) {
	fmt.Fprintln(w, "The code won't echo as you type it: paste it once, then press Enter.")
	if s.CaptureCommand != "" {
		fmt.Fprintf(w, "If the login URL scrolls off, print the whole screen on the machine:\n  %s\n", s.CaptureCommand)
	}
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func agentsStatus(ctx context.Context, c *client.Client, target string, refresh bool, stdout io.Writer) error {
	list, err := targetsMatching(ctx, c, target)
	if err != nil {
		return err
	}
	tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "MACHINE\tAGENT\tSTATE\tMETHOD\tPLAN\tEXPIRES\tCHECKED\tNOTE")
	type open struct {
		target, agent string
		session       *client.AgentSignInSession
	}
	var opens []open
	var failed []string
	for _, t := range list {
		var agents []client.TargetAgent
		if refresh {
			agents, err = c.ProbeTarget(ctx, t.ID)
		} else {
			agents, err = c.TargetAgents(ctx, t.ID)
		}
		if client.Unauthorized(err) {
			return err
		}
		if err != nil {
			fmt.Fprintf(tw, "%s\t-\t%s\t\t\t\t\t\n", t.Name, "error: "+err.Error())
			failed = append(failed, t.Name)
			continue
		}
		for _, a := range agents {
			method, plan, expires, note := "", "", "", ""
			if a.Auth != nil {
				method, plan = a.Auth.Method, a.Auth.Plan
				if a.Auth.ExpiresAt != nil {
					expires = a.Auth.ExpiresAt.Local().Format("2006-01-02")
				}
				if a.Auth.Problem != nil {
					note = "a turn saw: " + a.Auth.Problem.Kind
				}
				if a.Auth.SignIn != nil {
					note = strings.TrimPrefix(note+"; sign-in open", "; ")
					opens = append(opens, open{t.Name, a.AgentType, a.Auth.SignIn})
				}
			}
			checked := ""
			if !a.CheckedAt.IsZero() {
				checked = a.CheckedAt.Local().Format("01-02 15:04")
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", t.Name, a.AgentType, agentState(a),
				dash(method), dash(plan), dash(expires), dash(checked), note)
		}
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	for _, o := range opens {
		fmt.Fprintf(stdout, "\nSign-in open for %s on %s; attach and finish the login:\n", o.agent, o.target)
		for _, l := range attachLines(o.session) {
			fmt.Fprintln(stdout, "  "+l)
		}
		printSignInHelp(stdout, o.session)
		fmt.Fprintf(stdout, "For the login URL itself: loomux agents sign-in --target %s --agent %s --wait 0\n", o.target, o.agent)
	}
	// Every machine's row is printed; one that couldn't be checked still
	// fails the command, so a script can tell.
	if len(failed) > 0 {
		return fmt.Errorf("couldn't check %s: see the table", strings.Join(failed, ", "))
	}
	return nil
}

// agentSignIn opens agent's sign-in on target and says how to finish it,
// then waits for it (wait 0: doesn't). The login URL is printed for the
// person and kept nowhere else.
func agentSignIn(ctx context.Context, c *client.Client, target, agent string, restart bool, wait time.Duration, stdout io.Writer) error {
	list, err := targetsMatching(ctx, c, target)
	if err != nil {
		return err
	}
	t := list[0]
	resp, err := c.SignInAgent(ctx, t.ID, agent, restart)
	if err != nil {
		return signInError(err, agent, t.Name)
	}
	session := (*client.AgentSignInSession)(nil)
	if resp.Agent.Auth != nil {
		session = resp.Agent.Auth.SignIn
	}
	if session == nil {
		how := ""
		if resp.Agent.Auth != nil && resp.Agent.Auth.Method != "" {
			how = " (" + resp.Agent.Auth.Method + ")"
		}
		fmt.Fprintf(stdout, "%s on %s is already signed in%s: nothing to open. Use --restart to sign in again.\n", agent, t.Name, how)
		return nil
	}
	verb := "Loomux opened"
	if resp.Reused {
		verb = "Already open:"
	}
	fmt.Fprintf(stdout, "%s the sign-in for %s on %s.\n", verb, agent, t.Name)
	if session.LoginURL != "" {
		fmt.Fprintf(stdout, "The login URL, to open or copy without attaching:\n  %s\n", session.LoginURL)
	} else {
		fmt.Fprintln(stdout, "Loomux couldn't read the login URL yet: the capture command below shows it.")
	}
	fmt.Fprintln(stdout, "Attach and finish the login there:")
	for _, l := range attachLines(session) {
		fmt.Fprintln(stdout, "  "+l)
	}
	printSignInHelp(stdout, session)
	if wait <= 0 {
		fmt.Fprintf(stdout, "Then check: loomux agents --target %s --refresh\n", t.Name)
		return nil
	}
	return waitForSignIn(ctx, c, t, agent, resp.Agent, wait, stdout)
}

// signInError says what a refused sign-in means, in this command's words.
func signInError(err error, agent, target string) error {
	switch {
	case client.Is(err, client.CodeAgentUnavailable):
		return fmt.Errorf("%s isn't installed on %s", agent, target)
	case client.Is(err, client.CodeNoSignIn):
		return fmt.Errorf("%s has no sign-in Loomux can open", agent)
	case client.Is(err, client.CodeTargetUnreachable):
		return fmt.Errorf("%s couldn't be reached: %w", target, err)
	case client.Is(err, client.CodeNotImplemented):
		return errors.New("this server can't open agent sign-ins")
	case client.Is(err, client.CodeNotFound):
		return fmt.Errorf("no agent %q on %s: loomux agents --target %s lists them", agent, target, target)
	}
	return err
}

// waitForSignIn re-probes agent on t until the sign-in shows or wait runs
// out, and reports what happened: the change the hidden code input
// otherwise never shows. "Still waiting" is not an error; a sign-in the
// agent reports as failed is. initial is the agent as the sign-in call
// answered: only a change from it counts, so a problem or an expiry that
// was the reason for signing in isn't taken for a new failure, and an
// agent signed in already (--restart to switch accounts) isn't reported
// signed in before the new login finishes. Every sleep and request is
// bounded by the wait; ctrl+c stops waiting.
func waitForSignIn(ctx context.Context, c *client.Client, t client.Target, agent string, initial client.TargetAgent, wait time.Duration, stdout io.Writer) error {
	again := fmt.Sprintf("loomux agents sign-in --restart --wait 0 --target %s --agent %s", t.Name, agent)
	if initial.SignedIn() {
		fmt.Fprintf(stdout, "\n%s on %s was already signed in when this sign-in opened, so Loomux can't tell when the new login finishes. "+
			"When it has, check with `loomux agents --target %s --refresh`.\n", agent, t.Name, t.Name)
		return nil
	}
	fmt.Fprintf(stdout, "\nWaiting up to %s for the sign-in to finish; attach in another terminal (ctrl+c to stop waiting).\n", wait)
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	state := agentState(initial)
	var lastErr error
	for {
		select {
		case <-ctx.Done():
		case <-time.After(signInPoll):
		}
		if ctx.Err() != nil {
			break
		}
		agents, err := c.ProbeTarget(ctx, t.ID)
		if client.Unauthorized(err) {
			return err
		}
		if err != nil {
			if ctx.Err() == nil {
				lastErr = err
			}
			continue
		}
		var a *client.TargetAgent
		for i := range agents {
			if agents[i].AgentType == agent {
				a = &agents[i]
				break
			}
		}
		if a == nil {
			continue
		}
		state = agentState(*a)
		switch outcome, problem := judgeSignIn(initial, *a); outcome {
		case signInFailed:
			return fmt.Errorf("the sign-in for %s on %s failed: the agent reports %q; run `%s` and try again", agent, t.Name, problem, again)
		case signInDone:
			fmt.Fprintf(stdout, "\nSigned in: %s on %s is %s now.\n", agent, t.Name, state)
			return nil
		case signInClosed:
			return fmt.Errorf("the sign-in session for %s on %s closed while the agent is still %s; run `%s` to open it again", agent, t.Name, state, again)
		}
	}
	note := ""
	if lastErr != nil {
		note = " (the last check failed: " + lastErr.Error() + ")"
	}
	if errors.Is(context.Cause(ctx), context.Canceled) {
		fmt.Fprintf(stdout, "\nStopped waiting: %s on %s is %s%s. Check again with `loomux agents --target %s --refresh`.\n",
			agent, t.Name, state, note, t.Name)
		return nil
	}
	fmt.Fprintf(stdout, "\nStill waiting: %s on %s is %s%s. Check again with `loomux agents --target %s --refresh`.\n",
		agent, t.Name, state, note, t.Name)
	return nil
}

type signInOutcome int

const (
	signInWaiting signInOutcome = iota
	signInDone
	signInFailed
	signInClosed
)

// judgeSignIn compares current, a probe's agent, with initial, the agent
// as the sign-in call answered, as `loomuxd agents sign-in -wait` does.
// A problem counts only if it's new: another kind, or seen again after
// the one the sign-in started with. A newly expired sign-in is a failure
// too. Signed in is checked after both, so a CLI that says logged in on
// an expired sign-in is never reported signed in. The session gone while
// still signed out means the CLI's login ended without one.
func judgeSignIn(initial, current client.TargetAgent) (signInOutcome, string) {
	var was *client.AgentSignInProblem
	if initial.Auth != nil {
		was = initial.Auth.Problem
	}
	if p := current.Auth; p != nil && p.Problem != nil &&
		(was == nil || p.Problem.Kind != was.Kind || p.Problem.ObservedAt.After(was.ObservedAt)) {
		return signInFailed, p.Problem.Kind
	}
	initialExpired := initial.Auth != nil && initial.Auth.State == "expired"
	if current.Auth != nil && current.Auth.State == "expired" && !initialExpired {
		return signInFailed, "expired"
	}
	if current.SignedIn() {
		return signInDone, ""
	}
	if initial.Auth != nil && initial.Auth.SignIn != nil && (current.Auth == nil || current.Auth.SignIn == nil) {
		return signInClosed, ""
	}
	return signInWaiting, ""
}
