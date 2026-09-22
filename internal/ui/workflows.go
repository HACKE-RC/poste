package ui

import (
	"context"
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"poste/internal/account"
)

type localWorkTick struct{}
type localWorkResult struct {
	sent, failed int
	err          error
	queueStates  map[string]map[string]string
	rearm        bool
}

func localWorkTimer() tea.Cmd {
	return tea.Tick(15*time.Second, func(time.Time) tea.Msg { return localWorkTick{} })
}

func (m Model) runLocalWork(rearm bool) tea.Cmd {
	if m.demo {
		return func() tea.Msg { return localWorkResult{rearm: rearm} }
	}
	targets := m.operationTargets()
	return func() tea.Msg {
		result := localWorkResult{queueStates: make(map[string]map[string]string), rearm: rearm}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if _, err := account.DeliverDueReminders(ctx, time.Now()); err != nil {
			result.err = err
		}
		for _, target := range targets {
			key := target.key
			service, openErr := target.open()
			if openErr != nil {
				result.err = openErr
				continue
			}
			report, err := account.FlushWaitingSends(key, service)
			result.sent += report.Sent
			result.failed += report.Failed
			if err != nil {
				result.err = err
			}
			records, loadErr := account.DraftRecords(key)
			if loadErr != nil {
				result.err = loadErr
				continue
			}
			states := make(map[string]string, len(records))
			for _, record := range records {
				states[record.ID] = record.State
			}
			result.queueStates[strings.ToLower(key)] = states
		}
		return result
	}
}

// Feature messages terminate here instead of growing the core reader reducer.
// Account-keyed asynchronous results never depend on the currently focused pane.
func (m *Model) workflowMessage(msg tea.Msg) (tea.Cmd, bool) {
	switch v := msg.(type) {
	case unreadResult:
		return m.acceptUnread(v), true
	case editDraftResult:
		return m.acceptEditDraft(v), true
	case draftSyncResult:
		return m.finishDraftSync(v), true
	case draftSyncDue:
		if !strings.EqualFold(v.email, m.email) {
			return nil, true
		}
		return m.syncDraftCmd(v.id), true
	case offlineMutationResult:
		return tea.Batch(m.acceptOfflineMutation(v), m.invalidateUnread()), true
	case offlineReplayResult:
		cmd := m.acceptOfflineReplay(v)
		var counts tea.Cmd
		if v.generation == m.generation {
			var keys []string
			for key, report := range v.reports {
				if len(report.Applied) > 0 {
					keys = append(keys, key)
				}
			}
			if len(keys) > 0 {
				counts = m.invalidateUnreadKeys(keys...)
			}
		}
		return tea.Batch(cmd, counts), true
	case offlineUndoResult:
		return tea.Batch(m.acceptOfflineUndo(v), m.invalidateUnread()), true
	case reminderTick:
		return m.acceptReminderTick(v), true
	case notificationTick:
		return m.notificationPulse(), true
	case notificationPulseResult:
		if v.err != nil {
			m.setStatus("Notifications: "+v.err.Error(), true)
		}
		return tea.Batch(m.acceptNotificationTarget(v.target), m.resumeNotificationTarget(), m.notificationTimer()), true
	case notificationCheckResult:
		if v.err != nil {
			m.setStatus("Notifications: "+v.err.Error(), true)
		}
		return nil, true
	case notificationReadResult:
		return m.acceptNotificationRead(v), true
	case localWorkTick:
		return tea.Batch(m.runLocalWork(true), m.replayOfflineOperations()), true
	case localWorkResult:
		for key, states := range v.queueStates {
			view := m.accountViews[key]
			if strings.EqualFold(key, m.email) {
				view = m
			}
			if view == nil {
				continue
			}
			for id, record := range view.outbox {
				if record.State == "waiting" && states[id] != "waiting" {
					delete(view.outbox, id)
				}
			}
		}
		if v.err != nil {
			m.setStatus("Local background work: "+v.err.Error(), true)
		} else if v.sent > 0 || v.failed > 0 {
			m.setStatus(fmt.Sprintf("Outbox: %d sent · %d need review", v.sent, v.failed), v.failed > 0)
		}
		if v.rearm {
			return localWorkTimer(), true
		}
		return nil, true
	}
	return nil, false
}

func (m *Model) afterConnection(v connected) tea.Cmd {
	cmd := m.acceptConnection(v)
	if v.err != nil {
		return cmd
	}
	return tea.Batch(cmd, m.replayOfflineOperations(), m.refreshDraftsCmd(), m.runLocalWork(false), m.resumeNotificationTarget())
}

func (m *Model) afterPage(v loaded) tea.Cmd {
	notification := m.checkNotificationPage(v)
	cmd := m.acceptPage(v)
	return tea.Batch(cmd, notification, m.resumeNotificationTarget())
}
