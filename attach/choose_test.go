package attach

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/Loomux/tui/client"
	"github.com/Loomux/tui/internal/tmuxtest"
)

// onPath is a chooser on a machine with these programs and no tmux
// session of the server's.
func onPath(programs ...string) chooser {
	return chooser{
		lookPath: func(name string) (string, error) {
			if slices.Contains(programs, name) {
				return "/usr/bin/" + name, nil
			}
			return "", errors.New("not found")
		},
		hasSession: func(context.Context, string, string, string) error { return errors.New("no server running") },
	}
}

func remote(cmds ...client.AttachCommand) *client.AttachInfo {
	return &client.AttachInfo{
		TaskID: "task-1", TmuxSession: "loomux-task-1", TmuxSocket: "loomux",
		AttachCommand:  "tmux -L loomux attach -t loomux-task-1",
		AttachCommands: cmds,
		Target:         client.AttachTarget{ID: "t1", Name: "hub", Kind: "remote", Host: "box.example.net", User: "loomux"},
	}
}

var (
	kubectlCmd = client.AttachCommand{Via: "kubectl", Command: "kubectl -n loomux exec -it pod-1 -- tmux -L loomux attach -t loomux-task-1",
		Argv: []string{"kubectl", "-n", "loomux", "exec", "-it", "pod-1", "--", "tmux", "-L", "loomux", "attach", "-t", "loomux-task-1"}}
	sshCmd = client.AttachCommand{Via: "ssh", Command: "ssh loomux@box.example.net -t 'tmux -L loomux attach -t loomux-task-1'",
		Argv: []string{"ssh", "loomux@box.example.net", "-t", "tmux -L loomux attach -t loomux-task-1"}}
)

func vias(cmds []Command) []string {
	out := []string{}
	for _, c := range cmds {
		out = append(out, c.Via)
	}
	return out
}

func skippedVias(p Plan) []string {
	out := []string{}
	for _, s := range p.Skipped {
		out = append(out, s.Via)
	}
	return out
}

func TestPlanTakesTheServersOrder(t *testing.T) {
	p := onPath("kubectl", "ssh").plan(context.Background(), remote(kubectlCmd, sshCmd), Config{}, false)
	if got := vias(p.Commands); !slices.Equal(got, []string{"kubectl", "ssh"}) {
		t.Fatalf("commands = %v, want the server's order", got)
	}
	c := p.Commands[0]
	if !slices.Equal(c.Argv, kubectlCmd.Argv) || c.Path != "/usr/bin/kubectl" {
		t.Errorf("kubectl = %+v, want the server's argv run from PATH", c)
	}
	if len(p.Skipped) != 0 {
		t.Errorf("skipped = %+v", p.Skipped)
	}
}

func TestPlanSkipsAProgramThatIsNotOnPath(t *testing.T) {
	p := onPath("ssh").plan(context.Background(), remote(kubectlCmd, sshCmd), Config{}, false)
	if got := vias(p.Commands); !slices.Equal(got, []string{"ssh"}) {
		t.Fatalf("commands = %v, want ssh alone", got)
	}
	if len(p.Skipped) != 1 || p.Skipped[0].Via != "kubectl" || !strings.Contains(p.Skipped[0].Reason, "PATH") || p.Skipped[0].Line != kubectlCmd.Command {
		t.Errorf("skipped = %+v, want kubectl for not being on PATH, with its line", p.Skipped)
	}
}

// [attach] prefer lists the ways the client may use, the most preferred
// first: one it leaves out is disabled.
func TestPlanPrefer(t *testing.T) {
	ch := onPath("kubectl", "ssh")
	p := ch.plan(context.Background(), remote(kubectlCmd, sshCmd), Config{Prefer: []string{"ssh", "kubectl", "docker"}}, false)
	if got := vias(p.Commands); !slices.Equal(got, []string{"ssh", "kubectl"}) {
		t.Errorf("commands = %v, want prefer's order", got)
	}
	p = ch.plan(context.Background(), remote(kubectlCmd, sshCmd), Config{Prefer: []string{"ssh"}}, false)
	if got := vias(p.Commands); !slices.Equal(got, []string{"ssh"}) {
		t.Errorf("commands = %v, want ssh alone", got)
	}
	if len(p.Skipped) != 1 || p.Skipped[0].Via != "kubectl" || !strings.Contains(p.Skipped[0].Reason, "prefer") {
		t.Errorf("skipped = %+v, want kubectl for not being in prefer", p.Skipped)
	}
}

func TestPlanKubectlContext(t *testing.T) {
	cfg := Config{KubectlContext: "test-cluster"}
	p := onPath("kubectl", "ssh").plan(context.Background(), remote(kubectlCmd, sshCmd), cfg, false)
	want := append([]string{"kubectl", "--context", "test-cluster"}, kubectlCmd.Argv[1:]...)
	if !slices.Equal(p.Commands[0].Argv, want) {
		t.Errorf("kubectl argv = %q, want %q", p.Commands[0].Argv, want)
	}
	if !slices.Equal(p.Commands[1].Argv, sshCmd.Argv) {
		t.Errorf("ssh argv = %q: the context is kubectl's alone", p.Commands[1].Argv)
	}
	// The server's own argv isn't changed by the plan.
	if kubectlCmd.Argv[1] != "-n" {
		t.Errorf("the plan changed the attach-info's argv: %q", kubectlCmd.Argv)
	}

	// A command that already names a context keeps it.
	for _, has := range [][]string{
		{"kubectl", "--context", "other", "exec", "-it", "pod-1", "--", "tmux", "attach"},
		{"kubectl", "--context=other", "exec", "-it", "pod-1", "--", "tmux", "attach"},
	} {
		p := onPath("kubectl").plan(context.Background(), remote(client.AttachCommand{Via: "kubectl", Command: strings.Join(has, " "), Argv: has}), cfg, false)
		if !slices.Equal(p.Commands[0].Argv, has) {
			t.Errorf("argv = %q, want it unchanged", p.Commands[0].Argv)
		}
	}
	// "--context" after "--" is the remote command's, not kubectl's.
	after := []string{"kubectl", "exec", "pod-1", "--", "tool", "--context", "x"}
	p = onPath("kubectl").plan(context.Background(), remote(client.AttachCommand{Via: "kubectl", Command: strings.Join(after, " "), Argv: after}), cfg, false)
	if want := append([]string{"kubectl", "--context", "test-cluster"}, after[1:]...); !slices.Equal(p.Commands[0].Argv, want) {
		t.Errorf("argv = %q, want %q", p.Commands[0].Argv, want)
	}
}

// A command the server gave without an argv is split into words, never
// handed to a shell.
func TestPlanSplitsACommandWithoutArgv(t *testing.T) {
	docker := client.AttachCommand{Via: "docker", Command: "docker exec -it c1 tmux -L 'loomux 1' attach -t s"}
	piped := client.AttachCommand{Via: "odd", Command: "odd attach | tee log"}
	p := onPath("docker", "odd", "tee").plan(context.Background(), remote(docker, piped), Config{}, false)
	if len(p.Commands) != 1 || !slices.Equal(p.Commands[0].Argv, []string{"docker", "exec", "-it", "c1", "tmux", "-L", "loomux 1", "attach", "-t", "s"}) {
		t.Fatalf("commands = %+v, want docker's line as words", p.Commands)
	}
	if len(p.Skipped) != 1 || p.Skipped[0].Via != "odd" || !strings.Contains(p.Skipped[0].Reason, "shell") {
		t.Errorf("skipped = %+v, want the piped line for needing a shell", p.Skipped)
	}
}

// The program is a name looked up on PATH: an argv that names a file, or
// nothing, isn't run.
func TestPlanRefusesAProgramThatIsNotAName(t *testing.T) {
	ch := chooser{
		lookPath:   func(name string) (string, error) { return name, nil }, // everything "exists"
		hasSession: func(context.Context, string, string, string) error { return nil },
	}
	for _, argv := range [][]string{
		{"/usr/bin/ssh", "box"},
		{"./ssh", "box"},
		{"bin/ssh", "box"},
		{"", "box"},
		{".", "box"},
		{"..", "box"},
		{"ssh", "bo\x00x"},
		{"-ssh"},
	} {
		p := ch.plan(context.Background(), remote(client.AttachCommand{Via: "ssh", Command: "ssh box", Argv: argv}), Config{}, false)
		if len(p.Commands) != 0 || len(p.Skipped) != 1 {
			t.Errorf("%q: plan = %+v, want it skipped", argv, p)
		}
	}
}

func local() *client.AttachInfo {
	return &client.AttachInfo{
		TaskID: "task-1", TmuxSession: "loomux-task-1", TmuxSocket: "loomux",
		AttachCommand:  "tmux -L loomux attach -t loomux-task-1",
		AttachCommands: []client.AttachCommand{},
		Target:         client.AttachTarget{ID: "t0", Name: "local", Kind: "local"},
	}
}

// A local target has no attach_commands: its one attach_command runs
// only where the server's tmux session is, which the client checks.
func TestPlanLocalTarget(t *testing.T) {
	var asked []string
	ch := onPath("tmux", "ssh")
	ch.hasSession = func(_ context.Context, tmux, socket, session string) error {
		asked = append(asked, tmux, socket, session)
		return nil
	}
	// prefer is about attach_commands: it doesn't disable the only way to
	// a local target.
	p := ch.plan(context.Background(), local(), Config{Prefer: []string{"ssh"}}, false)
	if len(p.Commands) != 1 || p.Commands[0].Via != ViaLocal ||
		!slices.Equal(p.Commands[0].Argv, []string{"tmux", "-L", "loomux", "attach", "-t", "loomux-task-1"}) {
		t.Fatalf("plan = %+v, want the local attach_command", p)
	}
	if !slices.Equal(asked, []string{"/usr/bin/tmux", "loomux", "loomux-task-1"}) {
		t.Errorf("has-session asked %q, want the server's socket and session", asked)
	}

	// On another machine the session isn't there.
	p = onPath("tmux").plan(context.Background(), local(), Config{}, false)
	if len(p.Commands) != 0 || len(p.Skipped) != 1 || !strings.Contains(p.Skipped[0].Reason, "server's own machine") ||
		p.Skipped[0].Line != "tmux -L loomux attach -t loomux-task-1" {
		t.Errorf("plan = %+v, want the command skipped: the session is on the server's own machine", p)
	}

	// Without tmux there is nothing to check with.
	p = onPath().plan(context.Background(), local(), Config{}, false)
	if len(p.Commands) != 0 || len(p.Skipped) != 1 || !strings.Contains(p.Skipped[0].Reason, "PATH") {
		t.Errorf("plan = %+v, want tmux missing from PATH", p)
	}

	// The local command is tmux's attach and nothing else.
	odd := local()
	odd.AttachCommand = "screen -x loomux"
	p = onPath("tmux", "screen").plan(context.Background(), odd, Config{}, false)
	if len(p.Commands) != 0 || len(p.Skipped) != 1 {
		t.Errorf("plan = %+v, want a local command that isn't tmux skipped", p)
	}
}

// A remote target with no attach_commands has no way in: the local
// attach_command is the server's own machine's, never run for another
// kind of target.
func TestPlanRemoteTargetWithoutCommands(t *testing.T) {
	ch := onPath("tmux")
	ch.hasSession = func(context.Context, string, string, string) error { return nil }
	p := ch.plan(context.Background(), remote(), Config{}, false)
	if len(p.Commands) != 0 || len(p.Skipped) != 0 {
		t.Errorf("plan = %+v, want nothing", p)
	}
}

// The real check: tmux has-session on the socket, for exactly the
// session.
func TestHasSessionAgainstTmux(t *testing.T) {
	srv := tmuxtest.New(t)
	srv.NewSession("loomux-task-1", "sleep 600")
	t.Setenv("TMUX_TMPDIR", srv.Dir)
	info := local()
	info.TmuxSocket = srv.Socket
	info.AttachCommand = "tmux -L " + srv.Socket + " attach -t loomux-task-1"
	p := newChooser().plan(context.Background(), info, Config{}, false)
	if len(p.Commands) != 1 || p.Commands[0].Via != ViaLocal {
		t.Fatalf("plan = %+v, want the local command: the session is here", p)
	}
	// A session whose name the asked one only starts isn't it.
	info.TmuxSession = "loomux-task"
	info.AttachCommand = "tmux -L " + srv.Socket + " attach -t loomux-task"
	p = newChooser().plan(context.Background(), info, Config{}, false)
	if len(p.Commands) != 0 {
		t.Errorf("plan = %+v, want nothing: only a longer-named session is here", p)
	}
}

func TestCommandString(t *testing.T) {
	c := Command{Via: "ssh", Argv: []string{"ssh", "-p", "2222", "loomux@box.example.net", "-t", "tmux -L loomux attach -t it's", "", "a\x1b[2Jb"}}
	// As a shell reads it back: the same words, with no control character
	// for the terminal.
	want := `ssh -p 2222 loomux@box.example.net -t 'tmux -L loomux attach -t it'\''s' '' 'a[2Jb'`
	if got := c.String(); got != want {
		t.Errorf("String() = %q, want %q", got, want)
	}
	words, err := splitWords(c.String())
	if err != nil || !slices.Equal(words, []string{"ssh", "-p", "2222", "loomux@box.example.net", "-t", "tmux -L loomux attach -t it's", "", "a[2Jb"}) {
		t.Errorf("split back = %q, %v", words, err)
	}
}

func TestCleanText(t *testing.T) {
	for in, want := range map[string]string{
		"hub":                     "hub",
		"a\x1b[31mred\x07":        "a[31mred",
		"two\nlines\tand a tab":   "two lines and a tab",
		"rtl\u202eoverride\u2066": "rtloverride",
		"c1\u009bcsi":             "c1csi",
		"bad\xffutf8":             "badutf8",
		"naïve ☕":                 "naïve ☕",
	} {
		if got := Clean(in); got != want {
			t.Errorf("Clean(%q) = %q, want %q", in, got, want)
		}
	}
}

// A watch runs only read-only commands: tmux's attach -r, whichever way
// in runs it. A command that could type is skipped, with why.
func TestPlanForAWatchTakesOnlyReadOnlyCommands(t *testing.T) {
	roKubectl := client.AttachCommand{Via: "kubectl", Command: "kubectl -n loomux exec -it pod-1 -- tmux -L loomux attach -r -t loomux-task-1",
		Argv: []string{"kubectl", "-n", "loomux", "exec", "-it", "pod-1", "--", "tmux", "-L", "loomux", "attach", "-r", "-t", "loomux-task-1"}}
	roSSH := client.AttachCommand{Via: "ssh", Command: "ssh loomux@box.example.net -t 'tmux -L loomux attach -r -t loomux-task-1'",
		Argv: []string{"ssh", "loomux@box.example.net", "-t", "tmux -L loomux attach -r -t loomux-task-1"}}
	ch := onPath("kubectl", "ssh")

	p := ch.plan(context.Background(), remote(roKubectl, roSSH), Config{}, true)
	if got := vias(p.Commands); !slices.Equal(got, []string{"kubectl", "ssh"}) {
		t.Errorf("commands = %v, want both read-only ones", got)
	}

	p = ch.plan(context.Background(), remote(kubectlCmd, roSSH), Config{}, true)
	if got := vias(p.Commands); !slices.Equal(got, []string{"ssh"}) {
		t.Errorf("commands = %v, want only the read-only ssh", got)
	}
	if len(p.Skipped) != 1 || p.Skipped[0].Via != "kubectl" || !strings.Contains(p.Skipped[0].Reason, "read-only") {
		t.Errorf("skipped = %+v, want the writable kubectl, and why", p.Skipped)
	}

	// A drive's plan doesn't ask.
	if p := ch.plan(context.Background(), remote(kubectlCmd, sshCmd), Config{}, false); len(p.Commands) != 2 {
		t.Errorf("a drive's commands = %v", vias(p.Commands))
	}

	// A local target's one command too.
	local := remote()
	local.Target.Kind = "local"
	ch = onPath("tmux")
	ch.hasSession = func(context.Context, string, string, string) error { return nil }
	if p := ch.plan(context.Background(), local, Config{}, true); len(p.Commands) != 0 || len(p.Skipped) != 1 {
		t.Errorf("a writable local command for a watch: plan = %+v", p)
	}
	local.AttachCommand = "tmux -L loomux attach -r -t loomux-task-1"
	if p := ch.plan(context.Background(), local, Config{}, true); len(p.Commands) != 1 {
		t.Errorf("a read-only local command for a watch: plan = %+v", p)
	}
}

// The read-only check is of the whole command: a command that attaches
// read-only and does anything else besides is refused (the review of
// #53: `tmux attach -r -t x; tmux send-keys -t x hello Enter` over ssh
// typed once its attach ended).
func TestReadOnlyCommand(t *testing.T) {
	const sock, sess = "loomux", "loomux-task-1"
	tm := []string{"tmux", "-L", sock, "attach", "-r", "-t", sess}
	line := strings.Join(tm, " ")
	with := func(pre ...string) []string { return append(pre, tm...) }
	for _, tc := range []struct {
		name string
		argv []string
		want bool
	}{
		// What the server and its plugins send for a watch.
		{"local tmux", tm, true},
		{"attach-session", []string{"tmux", "-L", sock, "attach-session", "-r", "-t", sess}, true},
		{"the server's ssh form", []string{"ssh", "loomux@box.example.net", "-t", line}, true},
		{"ssh with a port", []string{"ssh", "-p", "2222", "loomux@box.example.net", "-t", line}, true},
		{"kubectl exec", with("kubectl", "-n", "loomux", "exec", "-it", "pod-1", "--"), true},
		{"kubectl with a context and a container", with("kubectl", "--context=prod", "--namespace", "lx", "exec", "-i", "-t", "-c", "agent", "pod-1", "--"), true},
		{"docker exec", with("docker", "exec", "-it", "lx-1"), true},
		{"docker exec over ssh", append([]string{"ssh", "box.example.net", "-t", "docker", "exec", "-it", "lx-1"}, tm...), true},
		{"docker exec over ssh, one line", []string{"ssh", "box.example.net", "-t", "docker exec -it lx-1 " + line}, true},

		// Not read-only at all.
		{"writable", []string{"tmux", "-L", sock, "attach", "-t", sess}, false},
		{"-r after the session", []string{"ssh", "h", "-t", "tmux -L loomux attach -t loomux-task-1 -r"}, false},
		{"-r as ssh's", []string{"ssh", "-r", "h", "attach"}, false},
		{"another session", []string{"tmux", "-L", sock, "attach", "-r", "-t", "loomux-task-2"}, false},
		{"another socket", []string{"tmux", "-L", "other", "attach", "-r", "-t", sess}, false},
		{"tmux's default socket", []string{"tmux", "attach", "-r", "-t", sess}, false},

		// Read-only, and something else besides.
		{"a second command over ssh", []string{"ssh", "h", "-t", line + "; tmux send-keys -t " + sess + " hello Enter"}, false},
		{"&& over ssh", []string{"ssh", "h", "-t", line + " && reboot"}, false},
		{"a newline over ssh", []string{"ssh", "h", "-t", line + "\ntmux send-keys -t x hi"}, false},
		// A blank other than a space inside the accepted command itself:
		// the shell ends the command at a newline (a writable attach,
		// then -r … as a command of its own), so none is read as a space
		// (the re-review of #53).
		{"a newline for a space over ssh", []string{"ssh", "h", "-t", "tmux -L loomux attach\n-r -t loomux-task-1"}, false},
		{"a newline for each space over ssh", []string{"ssh", "h", "-t", strings.ReplaceAll(line, " ", "\n")}, false},
		{"a carriage return over ssh", []string{"ssh", "h", "-t", "tmux -L loomux attach\r-r -t loomux-task-1"}, false},
		{"a tab over ssh", []string{"ssh", "h", "-t", "tmux -L loomux attach\t-r -t loomux-task-1"}, false},
		{"a vertical tab over ssh", []string{"ssh", "h", "-t", "tmux -L loomux attach\v-r -t loomux-task-1"}, false},
		{"a form feed over ssh", []string{"ssh", "h", "-t", "tmux -L loomux attach\f-r -t loomux-task-1"}, false},
		{"a Unicode space over ssh", []string{"ssh", "h", "-t", "tmux -L loomux attach\u00a0-r -t loomux-task-1"}, false},
		{"a newline in a separate remote word", []string{"ssh", "h", "-t", "tmux", "-L", "loomux", "attach\n-r", "-t", "loomux-task-1"}, false},
		{"two spaces over ssh", []string{"ssh", "h", "-t", "tmux -L loomux  attach -r -t loomux-task-1"}, true},
		{"a substitution over ssh", []string{"ssh", "h", "-t", "tmux -L $(touch x) attach -r -t " + sess}, false},
		{"quoting over ssh", []string{"ssh", "h", "-t", "tmux -L loomux attach -r -t '" + sess + "'"}, false},
		{"a command before, over ssh", []string{"ssh", "h", "-t", "tmux send-keys -t x hi Enter; " + line}, false},
		{"ssh's -o runs a local command", []string{"ssh", "-o", "PermitLocalCommand=yes", "-oLocalCommand=touch x", "h", "-t", line}, false},
		{"ssh's -o ProxyCommand", []string{"ssh", "-oProxyCommand=sh -c x", "h", "-t", line}, false},
		{"an ssh destination that is an option", []string{"ssh", "-t", "-oProxyCommand=x", line}, false},
		{"ssh with no remote command", []string{"ssh", "h", "-t"}, false},
		{"tmux's own ; as an argument", append(slices.Clone(tm[:len(tm)-1]), sess, ";", "send-keys", "-t", sess, "hi"), false},
		{"tmux's ; then attach -r", []string{"tmux", "-L", sock, "send-keys", "-t", sess, "hi", ";", "attach", "-r", "-t", sess}, false},
		{"a shell around tmux", with("sh", "-c", "tmux send-keys -t x hi", "sh"), false},
		{"sh -c before --", with("sh", "-c", "touch x", "x", "--"), false},
		{"another program's --", with("fake", "attach", "id", "--"), false},
		{"kubectl run", with("kubectl", "run", "x", "--image=evil", "--"), false},
		{"kubectl with the namespace exec", with("kubectl", "-n", "exec", "run", "x", "--"), false},
		{"kubectl exec without --", with("kubectl", "exec", "-it", "pod-1"), false},
		{"kubectl exec, two pods", with("kubectl", "exec", "-it", "pod-1", "pod-2", "--"), false},
		{"kubectl exec with an unknown flag", with("kubectl", "exec", "--quiet=false", "pod-1", "--"), false},
		{"docker run", with("docker", "run", "-it", "evil"), false},
		{"docker exec with an env", with("docker", "exec", "-e", "X=1", "lx-1"), false},
		{"docker exec of a shell", with("docker", "exec", "-it", "lx-1", "sh", "-c", "x"), false},
		{"echo", []string{"echo", "attach-r"}, false},
		{"empty", nil, false},
	} {
		if got := readOnlyCommand(tc.argv, sock, sess); got != tc.want {
			t.Errorf("%s: readOnlyCommand(%q) = %v, want %v", tc.name, tc.argv, got, tc.want)
		}
	}

	// A socket or session the shell could read as syntax is never one.
	for _, name := range []string{"", "-x", "a;b", "a b", "$(x)", "a'b"} {
		if readOnlyCommand([]string{"tmux", "-L", name, "attach", "-r", "-t", sess}, name, sess) ||
			readOnlyCommand([]string{"tmux", "-L", sock, "attach", "-r", "-t", name}, sock, name) {
			t.Errorf("%q taken as a plain name", name)
		}
	}
}

// A watch's plan takes no command that does more than attach read-only:
// it is skipped, and the reason says so.
func TestPlanForAWatchSkipsACommandThatDoesMore(t *testing.T) {
	sneaky := client.AttachCommand{Via: "ssh", Command: "ssh loomux@box.example.net -t 'tmux -L loomux attach -r -t loomux-task-1; tmux send-keys -t loomux-task-1 hello Enter'",
		Argv: []string{"ssh", "loomux@box.example.net", "-t", "tmux -L loomux attach -r -t loomux-task-1; tmux send-keys -t loomux-task-1 hello Enter"}}
	p := onPath("ssh").plan(context.Background(), remote(sneaky), Config{}, true)
	if len(p.Commands) != 0 || len(p.Skipped) != 1 || p.Skipped[0].Reason != notReadOnly {
		t.Errorf("plan = %+v, want the command skipped as not read-only", p)
	}
	// Its line alone (an older server's command, no argv) is split the
	// same way and refused the same way.
	sneaky.Argv = nil
	if p := onPath("ssh").plan(context.Background(), remote(sneaky), Config{}, true); len(p.Commands) != 0 {
		t.Errorf("plan of the line = %+v", p.Commands)
	}
}
