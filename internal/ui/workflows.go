package ui

import (
	"context"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/hacke-rc/poste/internal/account"
)

type localWorkTick struct{}
type localWorkResult struct {
	sent, failed int
	err          error
	queueStates  map[string]map[string]account.DraftState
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
		result := localWorkResult{queueStates: make(map[string]map[string]account.DraftState), rearm: rearm}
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
			states := make(map[string]account.DraftState, len(records))
			for _, record := range records {
				states[record.ID] = record.State
			}
			result.queueStates[strings.ToLower(key)] = states
		}
		return result
	}
}

// acceptLocalWork drops waiting sends that the worker has since delivered or
// failed, in whichever account view queued them.
func (m *Model) acceptLocalWork(v localWorkResult) tea.Cmd {
	for key, states := range v.queueStates {
		view := m.accountViews[key]
		if strings.EqualFold(key, m.email) {
			view = m
		}
		if view == nil {
			continue
		}
		for id, record := range view.outbox {
			if record.State == account.DraftStateWaiting && states[id] != account.DraftStateWaiting {
				delete(view.outbox, id)
			}
		}
	}
	if v.err != nil {
		m.setStatus("Local background work: "+v.err.Error(), true)
	} else if v.sent > 0 || v.failed > 0 {
		m.setStatus(statusCounts(
			count(v.sent, "queued message sent", "queued messages sent"),
			count(v.failed, "message could not be sent · O shows it", "messages could not be sent · O shows them"),
		), v.failed > 0)
	}
	if v.rearm {
		return localWorkTimer()
	}
	return nil
}

// afterOfflineReplay also refreshes unread counts for the accounts whose
// queued changes reached the provider.
func (m *Model) afterOfflineReplay(v offlineReplayResult) tea.Cmd {
	cmd := m.acceptOfflineReplay(v)
	if v.generation != m.generation {
		return cmd
	}
	var keys []string
	for key, report := range v.reports {
		if len(report.Applied) > 0 {
			keys = append(keys, key)
		}
	}
	if len(keys) == 0 {
		return cmd
	}
	return tea.Batch(cmd, m.invalidateUnreadKeys(keys...))
}

func (m *Model) acceptNotificationPulse(v notificationPulseResult) tea.Cmd {
	if v.err != nil {
		m.setStatus("Notifications: "+v.err.Error(), true)
	}
	return tea.Batch(m.acceptNotificationTarget(v.target), m.resumeNotificationTarget(), m.notificationTimer())
}

func (m *Model) afterConnection(v connected) tea.Cmd {
	cmd := m.acceptConnection(v)
	if v.err != nil {
		return cmd
	}
	m.draftsUnsynced = true
	return tea.Batch(cmd, m.replayOfflineOperations(), m.runLocalWork(false), m.resumeNotificationTarget())
}

func (m *Model) afterPage(v loaded) tea.Cmd {
	notification := m.checkNotificationPage(v)
	shownKey, shown := m.displayedKey, m.messages
	cmd := m.acceptPage(v)
	m.announceArrivals(v, shownKey, shown)
	return tea.Batch(cmd, notification, m.resumeNotificationTarget(), m.listFolders(), m.syncDraftsAfterConnecting())
}
