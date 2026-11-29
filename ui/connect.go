// TUI wiring for the connect keys: `x` (shell access — ssh / gcloud compute
// ssh) and `X` (AWS Session Manager). The provider prepares the command; the
// UI prompts for login name and key path when needed, keeps the preparation
// off the UI thread, then hands the terminal over with tea.ExecProcess.
package ui

import (
	"context"
	"fmt"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"clouds/cloud"
)

// beginConnect starts the `x` flow: prompt for a login name and key path
// when the method wants them, otherwise connect right away.
func (m *Model) beginConnect(r cloud.Resource, c *cloud.Connect) tea.Cmd {
	if c == nil {
		m.setStat("no connect method for this resource", true)
		return nil
	}
	if !c.NeedAuth {
		return m.connect(r, c, "", "")
	}
	m.pendingConnect = r
	m.pendingMethod = c
	m.mode = modeSshUser
	m.input.Prompt = "ssh login name (empty = ssh default, ctrl+u clears): "
	m.input.Placeholder = "e.g. ec2-user, ubuntu, admin"
	m.input.SetValue(m.sshUser)
	return m.input.Focus()
}

// continueSshPrompt moves from the login-name prompt to the key-path prompt.
func (m *Model) continueSshPrompt(user string) tea.Cmd {
	m.sshUser = user
	m.mode = modeSshKey
	m.input.Prompt = "ssh key path (empty = agent/ssh config, ctrl+u clears): "
	m.input.Placeholder = "~/.ssh/id_ed25519"
	m.input.SetValue(m.sshKey)
	return m.input.Focus()
}

// finishSshPrompt remembers the prompted defaults and starts the connection.
func (m *Model) finishSshPrompt(key string) tea.Cmd {
	m.sshKey = key
	r := m.pendingConnect
	c := m.pendingMethod
	m.pendingConnect, m.pendingMethod = cloud.Resource{}, nil
	if r.Kind == "" || c == nil {
		return nil
	}
	if err := cloud.SaveSshDefaults(m.sshUser, m.sshKey, m.opts.ConfigPath); err != nil {
		m.setStat(fmt.Sprintf("could not save ssh defaults: %v", err), true)
		return nil
	}
	return m.connect(r, c, m.sshUser, m.sshKey)
}

// connect runs the provider's prepare step off the UI thread — the SSM
// StartSession call is real network I/O — and returns the resulting command
// to the renderer via execMsg. Errors become the reason the connection
// cannot start, shown verbatim in the status bar.
func (m *Model) connect(r cloud.Resource, c *cloud.Connect, user, key string) tea.Cmd {
	m.setStat(fmt.Sprintf("starting %s session for %s …", c.Label, cloud.Trunc(r.Name, 30)), false)
	prepare := c.Prepare
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		spec, err := prepare(ctx, user, key)
		if err != nil {
			return statusMsg{msg: err.Error(), isErr: true}
		}
		return execMsg{spec: *spec, label: c.Label}
	}
}
