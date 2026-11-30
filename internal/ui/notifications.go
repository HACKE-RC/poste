package ui

import (
	"context"
	"errors"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/hacke-rc/poste/internal/account"
	"github.com/hacke-rc/poste/internal/mailbox"
	"github.com/hacke-rc/poste/internal/notify"
)

type notificationTick struct{}

type notificationPulseResult struct {
	target *notify.Target
	err    error
}

type notificationCheckResult struct{ err error }

type notificationReadResult struct {
	accountID, folder string
	token             int
	letter            mailbox.Letter
	err               error
}

func (m Model) notificationTimer() tea.Cmd {
	if m.demo {
		return nil
	}
	return tea.Tick(2*time.Second, func(time.Time) tea.Msg { return notificationTick{} })
}

func (m Model) notificationPulse() tea.Cmd {
	if m.demo {
		return nil
	}
	consume := m.notificationTarget == nil && !m.notificationOpening && !m.busy && m.mode != modeCompose && m.mode != modeSetup && m.mode != modeOnboarding
	allowed := make([]string, 0, len(m.identities)+1)
	for _, identity := range m.identities {
		allowed = append(allowed, identity.Key())
	}
	if m.email != "" && m.email != allAccountsKey {
		allowed = append(allowed, m.email)
	}
	return func() tea.Msg {
		if err := notify.Pulse(); err != nil {
			return notificationPulseResult{err: err}
		}
		if !consume {
			return nil
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		target, err := notify.PollOpen(ctx, allowed)
		if target == nil && err == nil {
			return nil
		}
		return notificationPulseResult{target: target, err: err}
	}
}

// A live first-page Inbox result triggers a boundary scan. Unified rows cannot
// supply a native first page, so each account is scanned through its own service.
func (m Model) checkNotificationPage(v loaded) tea.Cmd {
	if m.demo || !m.online || m.email == "" || v.err != nil || v.token == 0 || v.token != m.loadToken || v.request.anchor.before != 0 || v.request.query != "" || (m.email != allAccountsKey && v.page.Notice != "") {
		return nil
	}
	inbox := false
	for _, folder := range m.folders {
		if folder.Path == v.request.folder && folder.Role == mailbox.FolderInbox {
			inbox = true
			break
		}
	}
	if !inbox {
		return nil
	}
	accountID, folder, prefs, root := m.email, v.request.folder, m.prefs, m.service
	initial := v.page
	keys := make([]string, 0, len(m.identities))
	for _, identity := range m.identities {
		keys = append(keys, identity.Key())
	}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if accountID != allAccountsKey {
			_, err := notify.CheckInbox(ctx, accountID, folder, root, &initial, account.NotificationOptions(prefs, accountID))
			return notificationCheckResult{err: err}
		}
		unified, ok := mailbox.As[mailbox.NativeOperationResolver](root)
		if !ok {
			return notificationCheckResult{err: errors.New("unified mailbox cannot resolve native notification accounts")}
		}
		var failures []error
		for _, key := range keys {
			service, err := unified.NativeOperationService(key)
			if err != nil {
				failures = append(failures, err)
				continue
			}
			folders, err := service.Folders()
			if err != nil {
				failures = append(failures, err)
				continue
			}
			for _, native := range folders {
				if native.Role != mailbox.FolderInbox {
					continue
				}
				_, err = notify.CheckInbox(ctx, key, native.Path, service, nil, account.NotificationOptions(prefs, key))
				if err != nil {
					failures = append(failures, err)
				}
				break
			}
		}
		return notificationCheckResult{err: errors.Join(failures...)}
	}
}

func (m *Model) acceptNotificationTarget(target *notify.Target) tea.Cmd {
	if target == nil || m.demo {
		return nil
	}
	if m.mode == modeCompose || m.busy {
		m.notificationTarget = target
		m.setStatus("Notification ready · finish the current action to open it", false)
		return nil
	}
	if !strings.EqualFold(m.email, target.AccountID) {
		cmd := m.switchAccount(target.AccountID)
		if !strings.EqualFold(m.email, target.AccountID) {
			return cmd
		}
		// switchAccount replaces the Model; set pending state afterwards.
		m.notificationTarget = target
		m.notificationOpening = false
		return tea.Batch(cmd, m.resumeNotificationTarget())
	}
	m.notificationTarget = target
	return m.resumeNotificationTarget()
}

func (m *Model) resumeNotificationTarget() tea.Cmd {
	target := m.notificationTarget
	if target == nil || m.notificationOpening || m.busy || m.restoring || m.mode == modeCompose || m.mode == modeSetup || m.mode == modeOnboarding || m.service == nil {
		return nil
	}
	if !strings.EqualFold(m.email, target.AccountID) {
		return m.acceptNotificationTarget(target)
	}
	folderIndex := -1
	for index, folder := range m.folders {
		if folder.Path == target.Folder {
			folderIndex = index
			break
		}
	}
	if folderIndex < 0 {
		m.notificationTarget = nil
		m.setStatus("The notification mailbox is no longer available", true)
		return nil
	}
	m.notificationOpening = true
	m.folder = folderIndex
	m.query = ""
	m.search.SetValue("")
	m.unreadFilter = false
	m.mode = modeMail
	m.menu = overlay{}
	m.clearReaderFind()
	m.selection = readerSelection{}
	m.resetThread() // also cancels and resets attachment, HTML, and remote-image work
	m.viewport.GotoTop()
	m.resetPages()
	m.loadToken++ // invalidate outstanding lists before showing the clicked message
	m.previewToken++
	m.letter = nil
	m.messages = nil
	m.total = 0
	m.reading = true
	m.resetImages()
	service, token := m.service, m.previewToken
	ctx := m.notificationLookup.begin(token)
	copy := *target
	return func() tea.Msg {
		letter, err := readNotificationMessage(ctx, service, copy)
		return notificationReadResult{accountID: copy.AccountID, folder: copy.Folder, token: token, letter: letter, err: err}
	}
}

// Read trusts its envelope argument; private activation tokens intentionally
// contain IDs only. Resolve metadata first, never substituting a same-number UID
// from a different UIDVALIDITY epoch or comparing provider-synthetic UID values.
// The scan has no page limit, so it ends as soon as ctx does.
func readNotificationMessage(ctx context.Context, service mailbox.Service, target notify.Target) (mailbox.Letter, error) {
	var before, validity uint32
	seen := map[pageAnchor]bool{}
	for {
		if err := ctx.Err(); err != nil {
			return mailbox.Letter{}, err
		}
		page, err := service.ListPage(ctx, target.Folder, "", before, validity, mailbox.PageSize)
		if err != nil {
			return mailbox.Letter{}, err
		}
		for _, message := range page.Messages {
			if sameNotificationMessage(target.Message, message) {
				return service.Read(ctx, target.Folder, message)
			}
		}
		if page.NextBefore == 0 {
			return mailbox.Letter{}, errors.New("message is no longer in this mailbox; refresh to locate it")
		}
		anchor := pageAnchor{before: page.NextBefore, validity: page.Validity}
		if seen[anchor] {
			return mailbox.Letter{}, errors.New("mailbox repeated a page while locating the notification")
		}
		seen[anchor] = true
		before, validity = page.NextBefore, page.Validity
	}
}

func sameNotificationMessage(target, message mailbox.Message) bool {
	if target.RemoteID != "" {
		return target.RemoteID == message.RemoteID
	}
	if target.GmailID != "" {
		return target.GmailID == message.GmailID
	}
	return target.UID != 0 && target.Validity != 0 && target.UID == message.UID && target.Validity == message.Validity
}

func (m *Model) acceptNotificationRead(result notificationReadResult) tea.Cmd {
	if result.token != m.previewToken || !strings.EqualFold(result.accountID, m.email) || result.folder != m.folderPath() {
		m.notificationOpening = false
		return nil
	}
	m.notificationLookup.stop()
	m.reading, m.notificationOpening = false, false
	m.notificationTarget = nil
	if result.err != nil {
		m.setStatus("Could not open notification · "+result.err.Error(), true)
		return m.load()
	}
	m.messages = []mailbox.Message{result.letter.Message}
	m.cursor, m.offset, m.total = 0, 0, 1
	m.displayedKey, m.pendingKey = "", ""
	m.readerFullscreen = true
	m.setStatus("Opened notification · R returns to the mailbox", false)
	return m.showLetter(result.letter)
}
