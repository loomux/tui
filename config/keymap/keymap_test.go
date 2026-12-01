package keymap

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
)

// The design's keybindings (decided 1) are the defaults.
func TestDefaults(t *testing.T) {
	m := Default()
	want := map[Action][]string{
		Up:              {"k", "up"},
		Down:            {"j", "down"},
		Top:             {"g", "home"},
		Bottom:          {"G", "end"},
		Filter:          {"/"},
		Open:            {"enter"},
		Back:            {"esc"},
		NewConversation: {"n"},
		Attach:          {"a"},
		Watch:           {"w"},
		Yes:             {"y"},
		No:              {"n"},
		Cancel:          {"x", "ctrl+c"},
		Browser:         {"o"},
		TakeBack:        {"T"},
		Transcript:      {"p"},
		Help:            {"?"},
		Send:            {"enter"},
		Newline:         {"alt+enter"},
		Choose:          {"1", "2", "3", "4", "5", "6", "7", "8", "9"},
		Reply:           {"r"},
		NextGroup:       {"tab"},
		Apply:           {"enter"},
		Compose:         {"i"},
		Quit:            {"q"},
		Exit:            {"ctrl+c"},
	}
	for a, keys := range want {
		if got := m.Keys(a); !slices.Equal(got, keys) {
			t.Errorf("%s: keys %q, want %q", a, got, keys)
		}
	}
	for _, a := range Actions() {
		if len(m.Keys(a)) == 0 {
			t.Errorf("%s has no default key", a)
		}
	}
}

// The defaults are valid: New with no overrides is Default, without an
// error (in particular, no two actions share a key on one screen).
func TestDefaultsValid(t *testing.T) {
	m, err := New(nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range Actions() {
		if !slices.Equal(m.Keys(a), Default().Keys(a)) {
			t.Errorf("%s: New(nil) %q, Default %q", a, m.Keys(a), Default().Keys(a))
		}
	}
}

func TestLookup(t *testing.T) {
	m := Default()
	cases := []struct {
		screen Screen
		key    string
		want   Action
		index  int
		ok     bool
	}{
		{ListScreen, "n", NewConversation, 0, true},
		{ConversationScreen, "n", No, 0, true}, // the same key, another screen
		{ListScreen, "j", Down, 0, true},
		{ListScreen, "down", Down, 1, true},
		{ListScreen, "G", Bottom, 0, true},
		{ListScreen, "g", Top, 0, true},
		{ListScreen, "enter", Open, 0, true},
		{ComposerScreen, "enter", Send, 0, true},
		{ComposerScreen, "alt+enter", Newline, 0, true},
		{ConversationScreen, "3", Choose, 2, true}, // option 3
		{ConversationScreen, "ctrl+c", Cancel, 1, true},
		{ComposerScreen, "ctrl+c", Cancel, 1, true},
		// In the composer a key that types text types it.
		{ComposerScreen, "x", "", 0, false},
		{ComposerScreen, "n", "", 0, false},
		{ComposerScreen, "?", "", 0, false},
		{ListScreen, "p", "", 0, false}, // transcript is a conversation action
		{TranscriptScreen, "q", Quit, 0, true},
		{HelpScreen, "?", Help, 0, true},
		{ListScreen, "nope", "", 0, false},
		// Bubble Tea v1 reports the space bar as " ".
		{ListScreen, " ", "", 0, false},
		// The filter's input is a text input too: enter keeps the
		// filter, esc drops it, and a key that types text types it.
		{FilterScreen, "enter", Apply, 0, true},
		{FilterScreen, "esc", Back, 0, true},
		{FilterScreen, "q", "", 0, false},
		{FilterScreen, "j", "", 0, false},
		{FilterScreen, "?", "", 0, false},
		{FilterScreen, "/", "", 0, false},
		{ListScreen, "esc", Back, 0, true},
		// Take back works on the list and in a conversation.
		{ListScreen, "T", TakeBack, 0, true},
		{ConversationScreen, "T", TakeBack, 0, true},
		{ComposerScreen, "T", "", 0, false},
		// ctrl+c quits where it cancels nothing (the list and the help)
		// and cancels the turn in flight on a conversation and in the
		// composer: one key, an action a screen.
		{ListScreen, "ctrl+c", Exit, 0, true},
		{HelpScreen, "ctrl+c", Exit, 0, true},
		{TranscriptScreen, "ctrl+c", "", 0, false},
		{ListScreen, "q", Quit, 0, true},
		{ConversationScreen, "q", Quit, 0, true},
		// i writes a message on a conversation, and types an i in the
		// composer.
		{ConversationScreen, "i", Compose, 0, true},
		{ComposerScreen, "i", "", 0, false},
		{ListScreen, "i", "", 0, false},
	}
	for _, c := range cases {
		a, i, ok := m.Lookup(c.screen, c.key)
		if a != c.want || i != c.index || ok != c.ok {
			t.Errorf("Lookup(%s, %q) = %q, %d, %v; want %q, %d, %v", c.screen, c.key, a, i, ok, c.want, c.index, c.ok)
		}
	}
}

func TestOverride(t *testing.T) {
	m, err := New(map[string][]string{
		"attach": {"A"},
		"send":   {"ctrl+s"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := m.Keys(Attach); !slices.Equal(got, []string{"A"}) {
		t.Errorf("attach = %q", got)
	}
	// An override replaces the defaults: "a" no longer attaches.
	if a, _, ok := m.Lookup(ListScreen, "a"); ok {
		t.Errorf(`"a" on the list is still %s`, a)
	}
	if a, _, ok := m.Lookup(ConversationScreen, "A"); !ok || a != Attach {
		t.Errorf(`"A" in a conversation = %q, %v`, a, ok)
	}
	if a, _, ok := m.Lookup(ComposerScreen, "ctrl+s"); !ok || a != Send {
		t.Errorf(`"ctrl+s" in the composer = %q, %v`, a, ok)
	}
	if _, _, ok := m.Lookup(ComposerScreen, "enter"); ok {
		t.Error(`"enter" still sends`)
	}
	// Overrides don't change the defaults.
	if got := Default().Keys(Attach); !slices.Equal(got, []string{"a"}) {
		t.Errorf("Default attach = %q after an override", got)
	}
}

// Swapping two keys is fine: the clash check runs on the effective map.
func TestOverrideSwap(t *testing.T) {
	m, err := New(map[string][]string{"watch": {"a"}, "attach": {"w"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []Screen{ListScreen, ConversationScreen} {
		if a, _, _ := m.Lookup(s, "a"); a != Watch {
			t.Errorf(`%s: "a" = %q, want watch`, s, a)
		}
		if a, _, _ := m.Lookup(s, "w"); a != Attach {
			t.Errorf(`%s: "w" = %q, want attach`, s, a)
		}
	}
}

// Overriding choose sets the keys for options 1, 2, … in order.
func TestOverrideChoose(t *testing.T) {
	m, err := New(map[string][]string{"choose": {"&", "é", "\""}})
	if err != nil {
		t.Fatal(err)
	}
	if a, i, ok := m.Lookup(ConversationScreen, "é"); !ok || a != Choose || i != 1 {
		t.Errorf(`"é" = %q, %d, %v; want choose, 1 (option 2)`, a, i, ok)
	}
	if _, _, ok := m.Lookup(ConversationScreen, "1"); ok {
		t.Error(`"1" still chooses`)
	}
}

func TestNewErrors(t *testing.T) {
	cases := []struct {
		name      string
		overrides map[string][]string
		want      []string // substrings of the error
	}{
		{"unknown action", map[string][]string{"atach": {"A"}},
			[]string{`keys.atach: unknown action`, "attach"}},
		{"clash on one screen", map[string][]string{"new": {"a"}},
			[]string{`"a"`, "attach", "new", "list"}},
		{"clash with a global action", map[string][]string{"transcript": {"q"}},
			[]string{`"q"`, "quit", "transcript", "conversation"}},
		{"clash within the composer", map[string][]string{"newline": {"enter"}},
			[]string{`"enter"`, "newline", "send", "composer"}},
		{"bad key", map[string][]string{"attach": {"ctrl+"}},
			[]string{"keys.attach", `"ctrl+"`}},
		{"no key", map[string][]string{"attach": {}},
			[]string{"keys.attach", "no key"}},
		{"empty key", map[string][]string{"attach": {""}},
			[]string{"keys.attach", "no key"}},
		{"composer action typing text", map[string][]string{"send": {"s"}},
			[]string{"keys.send", `"s"`, "types text"}},
		// cancel and back work in the composer too: a key that types text
		// can't be their only one.
		{"cancel typing text in the composer", map[string][]string{"cancel": {"x"}},
			[]string{"keys.cancel", `"x"`, "types text"}},
		{"back typing text in the composer", map[string][]string{"back": {"h", "space"}},
			[]string{"keys.back", `"h", "space"`, "types text"}},
		// The filter's input types text as the composer does.
		{"apply typing text in the filter", map[string][]string{"apply": {"a"}},
			[]string{"keys.apply", `"a"`, "types text in the filter", "apply works"}},
		{"clash within the filter", map[string][]string{"apply": {"esc"}},
			[]string{`"esc"`, "apply", "back", "filter"}},
		{"shift with a character", map[string][]string{"attach": {"shift+a"}},
			[]string{"keys.attach", `"A"`}},
		{"several problems", map[string][]string{"atach": {"A"}, "watch": {"ctrl+"}},
			[]string{"keys.atach", "keys.watch"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := New(c.overrides)
			if err == nil {
				t.Fatal("no error")
			}
			for _, w := range c.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("error %q doesn't mention %s", err, w)
				}
			}
		})
	}
}

// Keys are written as Bubble Tea names them (ctrl+s, alt+enter, esc,
// pgup), and read leniently: the modifiers in any order, "-" or "+",
// and the names in any case.
func TestCanonical(t *testing.T) {
	ok := map[string]string{
		"a":           "a",
		"A":           "A",
		"?":           "?",
		"-":           "-",
		"+":           "+",
		"é":           "é",
		" ":           "space",
		"space":       "space",
		"Space":       "space",
		"enter":       "enter",
		"Return":      "enter",
		"escape":      "esc",
		"ESC":         "esc",
		"ctrl+s":      "ctrl+s",
		"ctrl-s":      "ctrl+s",
		"Ctrl+S":      "ctrl+s",
		"ctrl++":      "ctrl++",
		"ctrl+-":      "ctrl+-",
		"alt+enter":   "alt+enter",
		"alt-enter":   "alt+enter",
		"alt+ctrl+x":  "ctrl+alt+x",
		"alt+A":       "alt+A",
		"shift+tab":   "shift+tab",
		"shift+up":    "shift+up",
		"pageup":      "pgup",
		"pgdown":      "pgdown",
		"del":         "delete",
		"f5":          "f5",
		"F12":         "f12",
		"ctrl+alt+up": "ctrl+alt+up",
		// Bubble Tea writes alt with the space bar as "alt+ ".
		"alt+ ":     "alt+space",
		"alt+space": "alt+space",
		// A terminal sends these as tab, enter and esc.
		"ctrl+i":     "tab",
		"ctrl+I":     "tab",
		"ctrl+m":     "enter",
		"ctrl+[":     "esc",
		"alt+ctrl+i": "alt+tab",
		// and ctrl+space as NUL, which Bubble Tea names ctrl+@.
		"ctrl+@":     "ctrl+space",
		"ctrl+space": "ctrl+space",
	}
	for in, want := range ok {
		got, err := Canonical(in)
		if err != nil || got != want {
			t.Errorf("Canonical(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "ctrl+", "ctrl", "foo", "ab", "ctrl+ctrl+a", "shift+a", "shift+1", " a", "a ", "alt+ a", "alt+a ", "f0", "f21", "\t", "\x00", "hyper+a"} {
		if got, err := Canonical(bad); err == nil {
			t.Errorf("Canonical(%q) = %q, want an error", bad, got)
		}
	}
}

// A control-key alias of a named key clashes with it.
func TestAliasClash(t *testing.T) {
	_, err := New(map[string][]string{"newline": {"ctrl+m"}})
	if err == nil || !strings.Contains(err.Error(), `"enter" is both send and newline`) {
		t.Errorf("newline = ctrl+m: %v, want a clash with send on enter", err)
	}
	m := Default()
	if a, _, ok := m.Lookup(ListScreen, "ctrl+i"); !ok || a != NextGroup {
		t.Errorf(`"ctrl+i" on the list = %q, %v; want next_group (tab)`, a, ok)
	}
}

// A binding to alt+space fires on the key Bubble Tea reports for it.
func TestLookupAltSpace(t *testing.T) {
	m, err := New(map[string][]string{"filter": {"alt+space"}})
	if err != nil {
		t.Fatal(err)
	}
	if a, _, ok := m.Lookup(ListScreen, "alt+ "); !ok || a != Filter {
		t.Errorf(`"alt+ " on the list = %q, %v; want filter`, a, ok)
	}
}

// A binding to ctrl+space fires on the key Bubble Tea reports for it.
func TestLookupCtrlSpace(t *testing.T) {
	m, err := New(map[string][]string{"filter": {"ctrl+space"}})
	if err != nil {
		t.Fatal(err)
	}
	if a, _, ok := m.Lookup(ListScreen, "ctrl+@"); !ok || a != Filter {
		t.Errorf(`"ctrl+@" on the list = %q, %v; want filter`, a, ok)
	}
}

// Two spellings of one key are one key.
func TestOverrideDedup(t *testing.T) {
	m, err := New(map[string][]string{"cancel": {"ctrl+c", "Ctrl-C", "x"}})
	if err != nil {
		t.Fatal(err)
	}
	if got := m.Keys(Cancel); !slices.Equal(got, []string{"ctrl+c", "x"}) {
		t.Errorf("cancel = %q", got)
	}
}

// Every action has a help line, and the help for a screen lists the
// actions active on it, in the keymap's order, with their effective keys.
func TestHelp(t *testing.T) {
	m, err := New(map[string][]string{"attach": {"A"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range Screens() {
		for _, b := range m.Help(s) {
			if b.Help == "" {
				t.Errorf("%s: %s has no help", s, b.Action)
			}
		}
	}
	list := m.Help(ListScreen)
	var names []Action
	for _, b := range list {
		names = append(names, b.Action)
		if b.Action == Attach && !slices.Equal(b.Keys, []string{"A"}) {
			t.Errorf("help shows attach as %q, want the override", b.Keys)
		}
	}
	for _, a := range []Action{Up, Down, Open, Back, NewConversation, Attach, Watch, Filter, NextGroup, Browser, TakeBack, Help, Quit} {
		if !slices.Contains(names, a) {
			t.Errorf("list help lacks %s: %v", a, names)
		}
	}
	for _, a := range []Action{Send, Yes, No, Choose, Transcript} {
		if slices.Contains(names, a) {
			t.Errorf("list help has %s", a)
		}
	}
	text := m.HelpText(ConversationScreen)
	for _, w := range []string{"1-9", "k/up", "A ", "x/ctrl+c"} {
		if !strings.Contains(text, w) {
			t.Errorf("conversation help lacks %q:\n%s", w, text)
		}
	}
}

// The composer's help shows only the keys that work there: a key that
// types text isn't one.
func TestHelpComposer(t *testing.T) {
	text := Default().HelpText(ComposerScreen)
	if !strings.Contains(text, "ctrl+c") || strings.Contains(text, "x/") {
		t.Errorf("composer help:\n%s", text)
	}
	for _, w := range []string{"enter", "alt+enter", "esc"} {
		if !strings.Contains(text, w) {
			t.Errorf("composer help lacks %q:\n%s", w, text)
		}
	}
}

// quit and exit share the help's line on the screens where both work.
func TestHelpQuitAndExit(t *testing.T) {
	m := Default()
	for _, c := range []struct {
		s    Screen
		want string
	}{{ListScreen, "q/ctrl+c"}, {HelpScreen, "q/ctrl+c"}, {ConversationScreen, "q "}} {
		text := m.HelpText(c.s)
		if strings.Count(text, "quit") != 1 || !strings.Contains(text, c.want) {
			t.Errorf("%s help:\n%s", c.s, text)
		}
	}
}

// The filter's help shows the keys that work while typing a filter.
func TestHelpFilter(t *testing.T) {
	var names []Action
	for _, b := range Default().Help(FilterScreen) {
		names = append(names, b.Action)
	}
	if !slices.Equal(names, []Action{Back, Apply}) {
		t.Errorf("filter help = %v, want back and apply", names)
	}
}

// The filter is a screen, so [keys] overrides reach it.
func TestScreensHasFilter(t *testing.T) {
	if !slices.Contains(Screens(), FilterScreen) {
		t.Errorf("Screens() = %v lacks the filter", Screens())
	}
}

// The README's table of actions is the keymap's: every action, its
// default keys and its screens, in order.
func TestREADMETable(t *testing.T) {
	data, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	want := readmeTable()
	if !strings.Contains(string(data), want) {
		t.Errorf("README.md lacks the keymap's table; it is:\n\n%s", want)
	}
}

func readmeTable() string {
	var sb strings.Builder
	sb.WriteString("| Action | Default keys | Screens | What it does |\n|---|---|---|---|\n")
	for _, d := range defs {
		keys := make([]string, len(d.keys))
		for i, k := range d.keys {
			keys[i] = "`" + k + "`"
		}
		k := strings.Join(keys, " ")
		if len(d.keys) >= 3 && isRun(d.keys) {
			k = "`" + KeysText(d.keys) + "`"
		}
		screens := make([]string, len(d.screens))
		for i, s := range d.screens {
			screens[i] = string(s)
		}
		fmt.Fprintf(&sb, "| `%s` | %s | %s | %s |\n", d.action, k, strings.Join(screens, ", "), d.help)
	}
	return sb.String()
}
