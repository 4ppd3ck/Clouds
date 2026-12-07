// TUI wiring for the action key: `a` runs one confirmed mutation on the
// selected resource — EC2 start/stop, Cloud Run restart. The status bar
// names the exact target and the user must type the verb to confirm; the
// provider does the work off the UI thread and the result lands in the
// status bar.
package ui

import (
	"context"
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"clouds/cloud"
)

// beginAction opens the type-to-confirm prompt for r's action.
func (m *Model) beginAction(r cloud.Resource) tea.Cmd {
	if r.Action == nil {
		m.setStat("no action for this resource — a offers EC2 start/stop and Cloud Run restart", true)
		return nil
	}
	m.pendingAction = r
	m.pendingAct = r.Action
	m.mode = modeAction
	m.input.Prompt = fmt.Sprintf("type %s to confirm %s of %s (esc cancels): ",
		r.Action.Verb, r.Action.Verb, cloud.Trunc(r.Name, 24))
	m.input.Placeholder = r.Action.Verb
	m.input.SetValue("")
	return m.input.Focus()
}

// confirmAction runs the pending action when the typed word matches the
// verb; anything else — including a mistype — cancels without changes.
func (m *Model) confirmAction(text string) tea.Cmd {
	r, act := m.pendingAction, m.pendingAct
	m.pendingAction, m.pendingAct = cloud.Resource{}, nil
	if r.Kind == "" || act == nil {
		return nil
	}
	if strings.TrimSpace(text) != act.Verb {
		m.setStat("cancelled — no changes made", false)
		return nil
	}
	return m.runAction(r, act)
}

// cancelAction drops the pending prompt.
func (m *Model) cancelAction() {
	m.pendingAction, m.pendingAct = cloud.Resource{}, nil
}

// runAction executes the provider's mutation off the UI thread, mirroring
// the connect flow: preparation is real network I/O, so it never runs on
// the render loop.
func (m *Model) runAction(r cloud.Resource, act *cloud.Action) tea.Cmd {
	m.setStat(fmt.Sprintf("%s %s …", act.Verb, cloud.Trunc(r.Name, 30)), false)
	run, verb, opts := act.Run, act.Verb, m.opts
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		msg, err := run(ctx, opts)
		if err != nil {
			return statusMsg{msg: fmt.Sprintf("%s failed: %v", verb, err), isErr: true}
		}
		return statusMsg{msg: msg}
	}
}
