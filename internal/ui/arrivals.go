package ui

import (
	"fmt"

	"github.com/hacke-rc/poste/internal/mailbox"
)

// announceArrivals shows a toast for mail that a refresh of the open Inbox
// brought in: messages newer than everything the list showed before. The
// desktop notifier keeps its own ledger, shared with the background worker,
// so the toast follows what this screen shows instead.
func (m *Model) announceArrivals(v loaded, shownKey string, shown []mailbox.Message) {
	if !m.prefs.MailToasts || v.err != nil || v.prefetch || v.request.anchor.before != 0 || v.request.query != "" ||
		len(shown) == 0 || shownKey == "" || m.displayedKey != shownKey || m.pageIndex != 0 || !m.inboxOpen() {
		return
	}
	newest := shown[0].Date
	seen := make(map[[2]string]bool, len(shown))
	for _, msg := range shown {
		if msg.Date.After(newest) {
			newest = msg.Date
		}
		seen[arrivalID(msg)] = true
	}
	var arrived []mailbox.Message
	for _, msg := range m.messages {
		if msg.Date.After(newest) && !seen[arrivalID(msg)] {
			arrived = append(arrived, msg)
		}
	}
	switch {
	case len(arrived) == 0:
	case len(arrived) > 1:
		m.toast(fmt.Sprintf("%d new messages", len(arrived)), toastMail)
	case m.prefs.HideEmailAddresses:
		m.toast("New mail", toastMail)
	default:
		from := oneLine(arrived[0].From)
		if from == "" {
			from = "New mail"
		}
		m.toast(from+" · "+oneLine(arrived[0].Subject), toastMail)
	}
	if len(arrived) == 1 {
		m.toasts[0].arrival = &arrived[0]
	}
}

func arrivalID(msg mailbox.Message) [2]string {
	return [2]string{msg.RemoteID + msg.GmailID, fmt.Sprint(msg.Validity, ":", msg.UID)}
}

// inboxOpen reports whether the list shows an Inbox.
func (m Model) inboxOpen() bool {
	return m.folder < len(m.folders) && m.folders[m.folder].Role == mailbox.FolderInbox
}
