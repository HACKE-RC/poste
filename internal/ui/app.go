package ui

import (
	"go/token"
	"reflect"
	"strings"
	"sync/atomic"
	"time"

	tea "charm.land/bubbletea/v2"
)

var generation atomic.Uint64

var teaPackage = reflect.TypeOf(tea.QuitMsg{}).PkgPath()

type scopedMessage struct {
	generation uint64
	value      tea.Msg
}

// App scopes every async response, including nested batches. Model stays easy
// to exercise without a running terminal; the runtime boundary enforces account
// isolation before any response reaches it.
type App struct{ Model }

func NewApp(demo bool) App {
	m := New(demo)
	m.unreadRegistry()
	return App{m}
}
func (a App) Init() tea.Cmd {
	return tea.Batch(scopeCommand(a.generation, a.Model.Init()), a.notificationTimer(), a.reminderTimer(), localWorkTimer())
}
func (a App) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	target := &a.Model
	email := ""
	switch v := msg.(type) {
	case sendDue:
		email = v.email
	case deliveryResult:
		email = v.email
	case draftSyncResult:
		email = v.email
	case draftSyncDue:
		email = v.email
	}
	if email != "" {
		if !strings.EqualFold(email, a.email) {
			target = a.accountViews[strings.ToLower(email)]
		}
		if target == nil {
			return a, nil
		}
	} else if scoped, ok := msg.(scopedMessage); ok {
		if scoped.generation != a.generation {
			if discardScopedMessage(scoped.value) {
				return a, nil
			}
			for _, saved := range a.accountViews {
				if saved.generation == scoped.generation && !strings.EqualFold(saved.email, a.email) {
					return a, scopeCommand(saved.generation, saved.acceptHiddenMessage(scoped.value))
				}
			}
			return a, nil
		}
		msg = scoped.value
	}
	popup, heading, status := a.menu.kind != menuNone, a.headingPlace(), a.statusSeq
	next, cmd := target.updateWithUI(msg, target == &a.Model)
	*target = next
	cmd = scopeCommand(target.generation, cmd)
	if popup != (a.menu.kind != menuNone) || heading != "" && heading != a.headingPlace() {
		// Kitty keeps a scaled heading through the blank cells Bubble Tea
		// erases over it. When a popup opens or closes, or the heading leaves
		// its place, the screen is repainted from scratch.
		cmd = tea.Batch(cmd, tea.ClearScreen)
	}
	if a.statusSeq != status && a.status != "" && !a.failure {
		// Repaint once the new status has had its time, so it clears.
		cmd = tea.Batch(cmd, tea.Tick(statusLife+50*time.Millisecond, func(time.Time) tea.Msg { return statusFade{} }))
	}
	return a, cmd
}

// discardScopedMessage releases resources when App drops a departed view's result.
func discardScopedMessage(msg tea.Msg) bool {
	if discardBrowserOAuthMessage(msg) {
		return true
	}
	switch v := msg.(type) {
	case microsoftConnected:
		if v.connected.service != nil {
			closeMailboxService(v.connected.service)
		}
		return true
	case connected:
		if v.service != nil {
			closeMailboxService(v.service)
		}
		return true
	}
	return false
}

// Hidden accounts accept only their in-flight work. Reader previews and
// mark-read commands stay paused until the account becomes visible again.
func (m *Model) acceptHiddenMessage(msg tea.Msg) tea.Cmd {
	switch v := msg.(type) {
	case toastFrame:
		return m.acceptToastFrame()
	case searchExcerptResult:
		m.acceptSearchExcerpt(v)
	case offlineMutationResult:
		return m.acceptOfflineMutation(v)
	case offlineUndoResult:
		return m.acceptOfflineUndo(v)
	case offlineReplayResult:
		return m.acceptOfflineReplay(v)
	case foldersListed:
		return m.acceptFolders(v)
	case notificationReadResult:
		m.notificationOpening = false
		m.reading = false
		// Keep its target retryable when that account is foregrounded.
	case loaded:
		if v.token != 0 && v.token == m.loadToken && (m.syncing || v.prefetch) {
			visible := !v.prefetch || v.request.key == m.pendingKey
			cmd := m.acceptPage(v)
			m.reading = false
			// Hidden accounts may still finish warming their next pages.
			if v.prefetch && !visible {
				return cmd
			}
		}
	case pageRetry:
		if v.request.token != 0 && v.request.token == m.loadToken {
			return m.resumePage(v)
		}
	case readResult:
		if v.token != 0 && v.token == m.previewToken && m.reading {
			m.reading = false
			if v.err == nil {
				m.letter = &v.letter
			}
		}
	}
	return nil
}
func scopeCommand(id uint64, cmd tea.Cmd) tea.Cmd {
	if cmd == nil {
		return nil
	}
	return func() tea.Msg {
		msg := cmd()
		switch value := msg.(type) {
		case nil:
			return nil
		case sendDue, deliveryResult, draftSyncResult, draftSyncDue, unreadResult, notificationTick, notificationPulseResult, reminderTick, localWorkTick, localWorkResult:
			return value
		case tea.QuitMsg, tea.RawMsg:
			return value
		case tea.BatchMsg:
			batch := make(tea.BatchMsg, len(value))
			for i, c := range value {
				batch[i] = scopeCommand(id, c)
			}
			return batch
		}
		// Unexported Bubble Tea messages, such as tea.SetClipboard's, instruct
		// the program itself and never reach a model, so they must stay unwrapped.
		if t := reflect.TypeOf(msg); t.PkgPath() == teaPackage && !token.IsExported(t.Name()) {
			return msg
		}
		return scopedMessage{id, msg}
	}
}
