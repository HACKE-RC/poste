package ui

import (
	"errors"
	"fmt"
	"sort"

	tea "charm.land/bubbletea/v2"
	"github.com/hacke-rc/poste/internal/mailbox"
)

type conversationView struct {
	open, loading, reading          bool
	token, readToken, active, total int
	folder, id                      string
	before, validity                uint32
	entries                         []mailbox.ThreadEntry
	letter                          *mailbox.Letter
	hitRows                         map[int]int
	links                           []mailbox.ReplyLink
	activeRow                       int
}
type threadResult struct {
	token  int
	older  bool
	thread mailbox.Thread
	err    error
}
type threadReadResult struct {
	token  int
	letter mailbox.Letter
	err    error
}

func (m Model) visibleLetter() *mailbox.Letter {
	if m.thread.open {
		return m.thread.letter
	}
	return m.letter
}
func (m *Model) resetThread() {
	m.resetHTML()
	m.resetAttachments()
	t := m.thread
	m.thread = conversationView{token: t.token + 1, readToken: t.readToken + 1}
	m.showQuotes = m.prefs.ExpandQuotes
}
func sameMessage(a, b mailbox.Message) bool {
	if a.Source != nil && b.Source != nil && a.Source.Account != b.Source.Account {
		return false
	}
	if a.RemoteID != "" && b.RemoteID != "" {
		return a.RemoteID == b.RemoteID
	}
	if a.GmailID != "" && b.GmailID != "" {
		return a.GmailID == b.GmailID
	}
	return a.MessageID != "" && a.MessageID == b.MessageID
}
func (m *Model) openThread() tea.Cmd {
	if m.letter == nil {
		return nil
	}
	item, ok := m.selected()
	if !ok {
		return nil
	}
	if item.ThreadID == "" {
		m.setStatus("Refresh with R to load conversation details", false)
		return nil
	}
	m.clearReaderFind()
	m.resetThread()
	t := &m.thread
	t.open = true
	t.id = item.ThreadID
	t.folder = m.folderPath()
	role := m.folders[m.folder].Role
	if role != mailbox.FolderTrash && role != mailbox.FolderSpam {
		for _, f := range m.folders {
			if f.Role == mailbox.FolderAll {
				t.folder = f.Path
				break
			}
		}
	}
	t.entries = []mailbox.ThreadEntry{{Folder: m.folderPath(), Message: item}}
	t.links = mailbox.ReplyLinks(t.entries)
	t.letter = m.letter
	t.total = 1
	m.focus = paneReader
	if m.store != nil {
		if cached, err := m.store.Thread(t.folder, t.id, 0); err == nil {
			m.mergeThread(cached, false)
		}
	}
	m.updateBody()
	m.viewport.GotoTop()
	m.viewport.SetXOffset(0)
	return m.fetchThread(false)
}
func (m *Model) fetchThread(older bool) tea.Cmd {
	t := &m.thread
	if !m.online {
		if older && t.before != 0 && m.store != nil {
			if cached, err := m.store.Thread(t.folder, t.id, t.before); err == nil && cached.Validity == t.validity {
				m.mergeThread(cached, true)
				m.updateBody()
			}
		}
		m.setStatus("Cached conversation · reconnect with R to refresh", false)
		return nil
	}
	if t.loading || (older && t.before == 0) {
		return nil
	}
	s, ok := mailbox.As[mailbox.Threader](m.service)
	if !ok {
		m.setStatus(mailbox.ErrThreadUnavailable.Error(), false)
		return nil
	}
	before, validity := uint32(0), uint32(0)
	if older {
		before, validity = t.before, t.validity
	}
	t.loading = true
	t.token++
	token, folder, id := t.token, t.folder, t.id
	return func() tea.Msg {
		result, err := s.Thread(folder, id, before, validity)
		return threadResult{token, older, result, err}
	}
}
func (m *Model) mergeThread(v mailbox.Thread, older bool) {
	t := &m.thread
	active := t.entries[t.active]
	entries := append([]mailbox.ThreadEntry(nil), v.Entries...)
	if older {
		entries = append(entries, t.entries...)
	}
	found := false
	for _, e := range entries {
		if sameMessage(e.Message, active.Message) {
			found = true
			break
		}
	}
	if !found {
		entries = append(entries, active)
	}
	unique := make([]mailbox.ThreadEntry, 0, len(entries))
	for _, e := range entries {
		duplicate := false
		for _, seen := range unique {
			if sameMessage(e.Message, seen.Message) || (e.Folder == seen.Folder && e.UID == seen.UID && e.Validity == seen.Validity) {
				duplicate = true
				break
			}
		}
		if !duplicate {
			unique = append(unique, e)
		}
	}
	sort.SliceStable(unique, func(i, j int) bool { return unique[i].Date.Before(unique[j].Date) })
	t.entries = unique
	t.links = mailbox.ReplyLinks(unique)
	t.total = max(v.Total, len(unique))
	t.before, t.validity = v.NextBefore, v.Validity
	for i, e := range unique {
		if sameMessage(e.Message, active.Message) {
			t.active = i
			break
		}
	}
}
func (m *Model) acceptThread(v threadResult) tea.Cmd {
	if !m.thread.open || v.token != m.thread.token {
		return nil
	}
	m.thread.loading = false
	if v.err != nil {
		if v.older && errors.Is(v.err, mailbox.ErrMailboxChanged) {
			return m.fetchThread(false)
		}
		m.setStatus("Conversation: "+v.err.Error(), true)
		return nil
	}
	m.mergeThread(v.thread, v.older)
	m.updateBody()
	m.viewport.SetYOffset(max(0, m.thread.activeRow-4))
	m.setStatus(fmt.Sprintf("Conversation · %d messages · {/} previous/next · t close", m.thread.total), false)
	return nil
}
func (m *Model) threadMessage(index int) tea.Cmd {
	t := &m.thread
	index = max(0, min(index, len(t.entries)-1))
	if t.reading || (index == t.active && t.letter != nil) {
		return nil
	}
	m.clearReaderFind()
	m.resetAttachments()
	m.resetHTML()
	t.active = index
	t.readToken++
	t.reading = true
	t.letter = nil
	m.resetImages()
	e, token, s := t.entries[index], t.readToken, m.service
	ctx := m.threadRead.begin(token)
	return func() tea.Msg {
		l, err := s.Read(ctx, e.Folder, e.Message)
		return threadReadResult{token, l, err}
	}
}
func (m *Model) acceptThreadRead(v threadReadResult) tea.Cmd {
	if !m.thread.open || v.token != m.thread.readToken {
		return nil
	}
	m.thread.reading = false
	if v.err != nil {
		m.setStatus(v.err.Error(), true)
		return nil
	}
	m.thread.letter = &v.letter
	m.applyPendingFlags(m.thread.letter)
	m.updateBody()
	m.viewport.SetYOffset(max(0, m.thread.activeRow-4))
	return m.renderImages()
}
func (m *Model) closeThread() tea.Cmd {
	m.clearReaderFind()
	m.resetThread()
	m.updateBody()
	m.viewport.GotoTop()
	m.viewport.SetXOffset(0)
	return m.renderImages()
}
func (m *Model) threadKey(k tea.KeyPressMsg) tea.Cmd {
	switch k.String() {
	case "t", "esc":
		return m.closeThread()
	case "{":
		return m.threadMessage(m.thread.active - 1)
	case "}":
		return m.threadMessage(m.thread.active + 1)
	case "g", "home":
		return m.threadMessage(0)
	case "G", "end":
		return m.threadMessage(len(m.thread.entries) - 1)
	case "o":
		return m.fetchThread(true)
	case "P":
		link := m.thread.links[m.thread.active]
		if link.Parent >= 0 {
			return m.threadMessage(link.Parent)
		}
		if len(m.directReplies(m.thread.active)) > 0 {
			m.setStatus("No earlier message linked · click a Replied by link to follow a reply", false)
			return nil
		}
		m.setStatus("Reply target is not available in this view · o loads older replies", false)
		return nil
	case "v":
		m.showQuotes = !m.showQuotes
		m.updateBody()
		if m.html.original {
			return m.renderHTML()
		}
		return nil
	case "r":
		return m.startCompose(true)
	case "c", "s", "u", "e", "#", "delete":
		if (k.String() == "s" || k.String() == "u") && m.thread.active >= 0 && m.thread.active < len(m.thread.entries) {
			active := m.thread.entries[m.thread.active]
			if selected, ok := m.selected(); !ok || !sameMessage(active.Message, selected) {
				if k.String() == "s" {
					return m.threadFlag(mailbox.FlagStarred, !active.Starred)
				}
				return m.threadFlag(mailbox.FlagSeen, active.Unread)
			}
		}
		cmd := m.mailKey(k)
		if (k.String() == "s" || k.String() == "u") && m.thread.open {
			m.syncThreadSelectedFlags()
		}
		return cmd
	case "D":
		return m.saveLetterAttachments()
	case "/":
		return m.startReaderFind()
	case "R", "ctrl+n", "ctrl+p", "[", "]", "b", "left", "right":
		clear := m.closeThread()
		return tea.Batch(clear, m.mailKey(k))
	case "q", "ctrl+c", "j", "k", "up", "down", "pgup", "pgdown", "ctrl+f", "ctrl+b", "<", ">":
		m.focus = paneReader
		return m.mailKey(k)
	}
	return nil
}

func (m *Model) threadFlag(flag mailbox.Flag, value bool) tea.Cmd {
	if m.busy || m.thread.active < 0 || m.thread.active >= len(m.thread.entries) {
		return nil
	}
	entry := m.thread.entries[m.thread.active]
	folder := entry.Folder
	if folder == "" {
		folder = m.thread.folder
	}
	if folder == "" {
		folder = m.folderPath()
	}
	change := mailbox.Mutation{
		Kind:   mailbox.MutationFlag,
		Folder: folder,
		Flag:   flag,
		Value:  value,
	}
	m.mailRange = mailRange{}
	if m.pendingFlagValues == nil {
		m.pendingFlagValues = make(map[pendingFlag]bool)
	}
	m.pendingFlagValues[pendingFlag{uid: entry.UID, flag: flag}] = value
	for i := range m.thread.entries {
		if i == m.thread.active || sameMessage(m.thread.entries[i].Message, entry.Message) {
			mailbox.SetMessageFlag(&m.thread.entries[i].Message, flag, value)
		}
	}
	if m.thread.letter != nil && (sameMessage(m.thread.letter.Message, entry.Message) || m.thread.letter.UID == entry.UID) {
		mailbox.SetMessageFlag(&m.thread.letter.Message, flag, value)
	}
	for i := range m.messages {
		if sameMessage(m.messages[i], entry.Message) {
			mailbox.SetMessageFlag(&m.messages[i], flag, value)
		}
	}
	if m.letter != nil && sameMessage(m.letter.Message, entry.Message) {
		mailbox.SetMessageFlag(&m.letter.Message, flag, value)
	}
	m.updateBody()
	selected := []mailbox.Message{entry.Message}
	if !m.demo {
		m.setStatus("Saving local operation…", false)
		return m.offlineMutationCmd(change, selected)
	}
	m.setStatus("", false)
	return m.batchMutationCmd(m.service, change, selected)
}

func (m *Model) syncThreadSelectedFlags() {
	item, ok := m.selected()
	if !ok {
		return
	}
	for i := range m.thread.entries {
		if sameMessage(m.thread.entries[i].Message, item) {
			m.thread.entries[i].Starred = item.Starred
			m.thread.entries[i].Unread = item.Unread
		}
	}
	m.updateBody()
}
func (m Model) threadBanner() string {
	t := m.thread
	label := fmt.Sprintf("Conversation · %d of %d · {/} replies", t.active+1, len(t.entries))
	if t.before != 0 {
		label += " · o older"
	}
	return label
}
