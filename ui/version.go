package ui

// The design's "Versions and compatibility": on start the client asks
// GET /version, and a server whose api_version is another one gets a
// persistent warning, not a refusal. Features are detected, not version
// checked, so the screens go on either way.

import (
	"context"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/Loomux/tui/client"
)

// apiWarningStyle is the warning's line, yellow as the web's banner is
// amber.
var apiWarningStyle = lipgloss.NewStyle().Foreground(lipgloss.Yellow)

// versionMsg is GET /version's answer.
type versionMsg struct {
	version *client.Version
	err     error
}

// checkVersion asks the server which API version it speaks, once, on
// start. The request carries the token like every request the screens
// make; the answer says nothing about the token.
func (a *App) checkVersion() tea.Cmd {
	api, parent := a.api, a.reqCtx
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(parent, requestTimeout)
		defer cancel()
		v, err := api.Version(ctx)
		return versionMsg{v, err}
	}
}

// gotVersion keeps the warning a different api_version makes. A check
// that failed says nothing: the warning is about a server that answered
// with another version, and a server that can't be reached is the list's
// own error to show. An answer without an api_version says no more than
// a failed one.
func (a *App) gotVersion(msg versionMsg) {
	if msg.err != nil || msg.version == nil || msg.version.APIVersion == "" ||
		msg.version.APIVersion == client.APIVersion {
		a.apiWarning = ""
		return
	}
	a.apiWarning = "the server speaks API " + clean(msg.version.APIVersion) +
		"; this client expects " + client.APIVersion + ", so some things may not work"
}

// warningLine is the persistent warning under the header, while the
// server's api_version differs.
func (a *App) warningLine() string {
	if a.apiWarning == "" {
		return ""
	}
	return apiWarningStyle.Render(fit(" ⚠ "+a.apiWarning, a.width))
}
