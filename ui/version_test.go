package ui

// The start-up GET /version check (the design's "Versions and
// compatibility"): a different api_version is a persistent warning, and
// anything else about it is not.

import (
	"context"
	"errors"
	"strings"
	"testing"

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
	h.key("j")
	if f := h.frame(); !strings.Contains(f, "speaks API v2") {
		t.Errorf("the warning went after a key:\n%s", f)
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
