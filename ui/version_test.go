package ui

// The start-up GET /version check (the design's "Versions and
// compatibility"): a different api_version is a persistent warning, and
// anything else about it is not.

import (
	"context"
	"errors"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/Loomux/tui/client"
)

// Version is GET /version: this client's API version unless a test sets
// another.
func (f *fakeAPI) Version(context.Context) (*client.Version, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.verErr != nil {
		return nil, f.verErr
	}
	if f.version == nil {
		return &client.Version{APIVersion: client.APIVersion}, nil
	}
	return f.version, nil
}

// warningFits checks the warning's line is paid for: the screen is the
// window's height, with the footer as its last line.
func warningFits(t *testing.T, h *harness, height int, footer string) {
	t.Helper()
	lines := h.lines()
	if len(lines) != height {
		t.Fatalf("%d lines, want %d:\n%s", len(lines), height, h.frame())
	}
	if last := lines[len(lines)-1]; !strings.Contains(last, footer) {
		t.Errorf("last line %q, want the footer (%q)", last, footer)
	}
}

// A server whose api_version isn't the one this client speaks gets a
// warning, and it stays: a key that isn't about it doesn't take it away.
func TestVersionMismatchWarns(t *testing.T) {
	api := openable()
	api.version = &client.Version{APIVersion: "v2", ServerVersion: "9.9.9"}
	h := newHarnessOpts(t, api, 100, 24, Options{})
	h.flush()
	if f := h.frame(); !strings.Contains(f, "speaks API v2") || !strings.Contains(f, "this client expects v1") {
		t.Fatalf("no API version warning:\n%s", f)
	}
	warningFits(t, h, 24, "filter")
	h.key("j")
	if f := h.frame(); !strings.Contains(f, "speaks API v2") {
		t.Errorf("the warning went after a key:\n%s", f)
	}
	warningFits(t, h, 24, "filter")
}

// At the smallest window, with a filter kept that leaves more rows than
// the body has lines, and the cursor on the bottom row, the warning's
// line still doesn't push the footer off, nor the cursor's row: the
// list scrolls to it.
func TestWarningPaysForItsLine(t *testing.T) {
	api := openable()
	api.version = &client.Version{APIVersion: "v2"}
	h := newHarnessOpts(t, api, 60, 15, Options{})
	h.flush()
	h.key("/")
	h.typed("conv") // every row: more than the 10 lines of the body
	h.key("enter")  // keep the filter
	h.key("G")      // the bottom row
	if f := h.frame(); !strings.Contains(f, "speaks API v2") {
		t.Fatalf("no API version warning:\n%s", f)
	}
	warningFits(t, h, 15, "attach") // a hint only the footer has
	if h.selected() != "conv-gone" {
		t.Fatalf("the cursor is on %q, want the bottom row (conv-gone)", h.selected())
	}
	if f := h.frame(); strings.Contains(f, "NEEDS YOU") {
		t.Errorf("the list didn't scroll:\n%s", f)
	}
	var row string
	for _, l := range h.lines() {
		if strings.HasPrefix(strings.TrimSpace(l), "›") {
			row = l
		}
	}
	if !strings.Contains(row, "(no message yet)") { // conv-gone's preview
		t.Errorf("the cursor's row %q isn't conv-gone's:\n%s", row, h.frame())
	}
}

// The API version this client speaks is no warning.
func TestVersionMatches(t *testing.T) {
	api := openable()
	api.version = &client.Version{APIVersion: client.APIVersion, ServerVersion: "0.4.3"}
	h := newHarnessOpts(t, api, 100, 24, Options{})
	h.flush()
	if f := h.frame(); strings.Contains(f, "speaks API") {
		t.Errorf("a matching api_version warns:\n%s", f)
	}
}

// A check that fails is not a warning: the warning is about a server
// that answered with another version, and the list goes on.
func TestVersionCheckFails(t *testing.T) {
	api := openable()
	api.verErr = errors.New("connection refused")
	h := newHarnessOpts(t, api, 100, 24, Options{})
	h.flush()
	if f := h.frame(); strings.Contains(f, "speaks API") || !strings.Contains(f, "NEEDS YOU") {
		t.Errorf("a failed check changed the list:\n%s", f)
	}
}

// An answer without an api_version says no more than a failed check: no
// "speaks API ;" warning with no version in it.
func TestVersionEmpty(t *testing.T) {
	api := openable()
	api.version = &client.Version{ServerVersion: "0.4.3"}
	h := newHarnessOpts(t, api, 100, 24, Options{})
	h.flush()
	if f := h.frame(); strings.Contains(f, "speaks API") {
		t.Errorf("an empty api_version warns:\n%s", f)
	}
}

// The warning is on the conversation screen too, not only the list, and
// the screen stays the window's height: the usual order, GET /version
// answered before the conversation opens, and a resize while both are
// up.
func TestVersionMismatchOnTheConversation(t *testing.T) {
	api := openable()
	api.version = &client.Version{APIVersion: "v2"}
	h := newHarnessOpts(t, api, 100, 24, Options{Server: server, Open: "conv-done"})
	for i, m := range h.out {
		if v, ok := m.(versionMsg); ok {
			h.out = append(h.out[:i], h.out[i+1:]...)
			h.send(v) // before the list, so before the conversation opens
			break
		}
	}
	if h.app.apiWarning == "" || h.app.conv != nil {
		t.Fatalf("want the warning up before the conversation (warning %q, open %v)", h.app.apiWarning, h.app.conv != nil)
	}
	h.flush()
	h.wantConversation("conv-done", "notes")
	if f := h.frame(); !strings.Contains(f, "speaks API v2") {
		t.Errorf("the warning isn't on the conversation:\n%s", f)
	}
	warningFits(t, h, 24, "esc back")
	h.send(tea.WindowSizeMsg{Width: 80, Height: 20})
	warningFits(t, h, 20, "esc back")
}

// Enter opens a conversation under a warning that is already up, and it
// fits too.
func TestVersionMismatchThenEnter(t *testing.T) {
	api := openable()
	api.version = &client.Version{APIVersion: "v2"}
	h := handoff(t, api, Options{})
	h.to("conv-await")
	h.key("enter")
	h.wantConversation("conv-await", "notes")
	warningFits(t, h, 24, "esc back")
	h.send(tea.WindowSizeMsg{Width: 70, Height: 16})
	warningFits(t, h, 16, "esc back")
}

// A check answered after the conversation opened takes its line then:
// the conversation is resized, and gives the line back when it goes.
func TestVersionMismatchAfterTheConversation(t *testing.T) {
	h := handoff(t, openable(), Options{Open: "conv-done"})
	h.wantConversation("conv-done", "notes")
	h.send(versionMsg{version: &client.Version{APIVersion: "v2"}})
	if f := h.frame(); !strings.Contains(f, "speaks API v2") {
		t.Fatalf("the warning didn't take its line:\n%s", f)
	}
	warningFits(t, h, 24, "esc back")
	h.send(versionMsg{version: &client.Version{APIVersion: client.APIVersion}})
	if f := h.frame(); strings.Contains(f, "speaks API") {
		t.Errorf("the warning stayed after a matching answer:\n%s", f)
	}
	warningFits(t, h, 24, "esc back")
}
