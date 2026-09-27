package ui

import (
	tea "github.com/charmbracelet/bubbletea"
	"strings"
	"sync/atomic"
)

var generation atomic.Uint64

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
		target := &a.Model
		if !strings.EqualFold(email, a.email) {
			target = a.accountViews[strings.ToLower(email)]
		}
		if target == nil {
			return a, nil
		}
		next, cmd := target.Update(msg)
		*target = next.(Model)
		return a, scopeCommand(target.generation, cmd)
	}
	if scoped, ok := msg.(scopedMessage); ok {
		if scoped.generation != a.generation {
			// Keep completed reads with their inactive account. Do not run the
			// returned preview/mark-read commands while that account is hidden.
			for _, saved := range a.accountViews {
				if saved.generation != scoped.generation || strings.EqualFold(saved.email, a.email) {
					continue
				}
				switch v := scoped.value.(type) {
				case searchExcerptResult:
					// Finish this read, but leave further reads paused until return.
					saved.acceptSearchExcerpt(v)
				case offlineMutationResult:
					return a, scopeCommand(saved.generation, saved.acceptOfflineMutation(v))
				case offlineUndoResult:
					return a, scopeCommand(saved.generation, saved.acceptOfflineUndo(v))
				case offlineReplayResult:
					return a, scopeCommand(saved.generation, saved.acceptOfflineReplay(v))
				case notificationReadResult:
					saved.notificationOpening = false
					saved.reading = false
					// Keep its target retryable when that account is foregrounded.
				case loaded:
					if v.token != 0 && v.token == saved.loadToken && (saved.syncing || v.prefetch) {
						visible := !v.prefetch || v.request.key == saved.pendingKey
						cmd := saved.acceptPage(v)
						saved.reading = false
						// A hidden account may finish warming its next pages. Reader
						// previews stay paused until the account becomes visible again.
						if v.prefetch && !visible {
							return a, scopeCommand(saved.generation, cmd)
						}
					}
				case pageRetry:
					if v.request.token != 0 && v.request.token == saved.loadToken {
						return a, scopeCommand(saved.generation, saved.resumePage(v))
					}
				case readResult:
					if v.token != 0 && v.token == saved.previewToken && saved.reading {
						saved.reading = false
						if v.err == nil {
							saved.letter = &v.letter
						}
					}
				}
				break
			}
			return a, nil
		}
		msg = scoped.value
	}
	next, cmd := a.Model.Update(msg)
	a.Model = next.(Model)
	return a, scopeCommand(a.generation, cmd)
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
		case tea.QuitMsg:
			return value
		case tea.BatchMsg:
			batch := make(tea.BatchMsg, len(value))
			for i, c := range value {
				batch[i] = scopeCommand(id, c)
			}
			return batch
		default:
			return scopedMessage{id, msg}
		}
	}
}
