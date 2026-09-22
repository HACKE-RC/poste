package ui

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"poste/internal/account"
	"poste/internal/htmlmail"
	"poste/internal/mailbox"
)

type Model struct {
	otp                 otpState
	mailRange           mailRange
	pendingFlagValues   map[pendingFlag]bool
	pendingMoves        map[uint32]pendingMove
	saveProgressFrame   int
	mailboxRailHidden   bool
	readerFullscreen    bool
	readerPreviousFocus int
	unreadFilter        bool
	draftID             string
	composeToken        int
	draftFiles          []mailbox.Attachment
	draftRecords        []account.DraftRecord
	demoDrafts          map[string]account.DraftRecord
	outbox              map[string]account.DraftRecord
	history             []account.ActionRecord
	batchSelection      map[uint32]bool
	generation          uint64
	accountViews        map[string]*Model
	identities          []account.Identity
	returnAccount       string
	menu                overlay
	prefs               account.Preferences
	refreshEpoch        int
	windowBlurred       bool

	themePicker                             bool
	themeChoice                             int
	themeBefore                             string
	selection                               readerSelection
	readerFind                              readerFind
	readerLinks                             []string
	remoteImages                            remoteImageView
	html                                    htmlView
	htmlRenderer                            *htmlmail.Renderer
	attachments                             attachmentView
	thread                                  conversationView
	showQuotes                              bool
	preloaded                               map[string]mailbox.Page
	prefetchingKey                          string
	store                                   *mailbox.Store
	online, restoring, syncing, hasSnapshot bool
	loadToken, pageIndex                    int
	anchors                                 []pageAnchor
	nextBefore, pageValidity                uint32
	displayedKey, pendingKey                string
	restoreUID                              uint32
	folderPicker                            bool
	folderChoice                            int
	resumedDraft                            bool
	imageToken                              int
	imageContent, imageProtocol             string
	connectionNotice                        string
	service                                 mailbox.Service
	demo                                    bool
	email                                   string // account key; mailAddress supplies the sender address
	width, height                           int
	mode                                    string
	status                                  string
	failure                                 bool
	busy, reading                           bool
	spin                                    spinner.Model
	folders                                 []mailbox.Folder
	folder, cursor, offset, focus           int
	messages                                []mailbox.Message
	total                                   int
	query                                   string
	search                                  textinput.Model
	searching                               bool
	searchChoices                           []searchCompletion
	searchChoice                            int
	searchAddresses                         []string
	recentSearches                          []string
	letter                                  *mailbox.Letter
	viewport                                viewport.Model
	previewToken                            int
	inputs                                  []textinput.Model
	microsoftSetup                          bool
	microsoftLogin                          *account.MicrosoftLogin
	cancelMicrosoft                         context.CancelFunc
	microsoftAttempt                        uint64
	field                                   int
	remember                                bool
	compose                                 []textinput.Model
	body                                    textarea.Model
	composeField                            int
	replyID                                 string
	confirm                                 string
	help                                    bool
}
type connected struct {
	identity       account.Identity
	signInRequired bool
	service        mailbox.Service
	email          string
	folders        []mailbox.Folder
	notice         string
	err            error
}
type loaded struct {
	token    int
	page     mailbox.Page
	err      error
	prefetch bool
	request  pageRequest
}
type pageRetry struct {
	prefetch bool
	request  pageRequest
}
type previewTick int

const previewDelay = 60 * time.Millisecond

type readResult struct {
	token  int
	letter mailbox.Letter
	err    error
}
type actionResult struct {
	receipt    *mailbox.Receipt
	uid        uint32
	kind, flag string
	value      bool
	before     bool
	err        error
}
type pendingFlag struct {
	uid  uint32
	flag string
}
type pendingMove struct {
	message mailbox.Message
	folder  string
	index   int
}
type sent struct{ err error }
type backgroundServiceResult struct {
	installed bool
	err       error
}

func New(demo bool) Model { return newModel(demo, "") }
func blankModel(demo bool) Model {
	s := spinner.New()
	s.Spinner = spinner.Dot
	s.Style = themeStyles().accent
	search := textinput.New()
	search.Placeholder = "Search this mailbox…"
	search.Prompt = "/ "
	search.CharLimit = 250
	readerSearch := textinput.New()
	readerSearch.Placeholder = "Find in this email…"
	readerSearch.Prompt = "/ "
	readerSearch.CharLimit = 250
	inputs := []textinput.Model{textinput.New(), textinput.New()}
	inputs[0].Placeholder = "you@gmail.com"
	inputs[1].Placeholder = "16-letter Google app password"
	inputs[1].EchoMode = textinput.EchoPassword
	inputs[1].EchoCharacter = '•'
	inputs[0].Focus()
	inputs[0].CharLimit = 254
	inputs[1].CharLimit = 64
	fields := []textinput.Model{textinput.New(), textinput.New(), textinput.New(), textinput.New()}
	fields[2].Placeholder = "Cc (optional)"
	fields[3].Placeholder = "Bcc (optional)"
	fields[0].Placeholder = "name@example.com"
	fields[1].Placeholder = "Subject"
	fields[0].CharLimit = 1000
	fields[1].CharLimit = 500
	body := textarea.New()
	body.Placeholder = "Write something worth sending."
	body.CharLimit = 100000
	body.ShowLineNumbers = false
	m := Model{generation: generation.Add(1), demo: demo, width: 120, height: 36, mode: "setup", spin: s, search: search, readerFind: readerFind{input: readerSearch, current: -1}, inputs: inputs, remember: true, compose: fields, body: body, viewport: viewport.New(60, 20), focus: 1, anchors: []pageAnchor{{}}}
	var prefsErr error
	m.prefs, prefsErr = account.LoadPreferences()
	if prefsErr != nil {
		m.prefs = account.DefaultPreferences()
	}
	m.showQuotes = m.prefs.ExpandQuotes
	m.refreshTheme()
	return m
}
func newModel(demo bool, accountOverride string) Model {
	m := blankModel(demo)
	r, _ := account.Accounts()
	m.identities = r.Accounts
	if demo {
		m.service = mailbox.NewDemo()
		m.online = true
		m.email = "you@gmail.com"
		if accountOverride != "" {
			m.email = accountOverride
		}
		m.identities = []account.Identity{{Email: "you@gmail.com", Name: "Personal · demo"}, {Email: "work@gmail.com", Name: "Work · demo"}}
		m.mode = "mail"
		m.busy = true
		m.status = "Opening sample inbox…"
	}
	if !demo {
		if c, err := account.Load(); err == nil && c.Email != "" {
			key := c.AccountKey
			if m.prefs.Startup == "default" && r.Default != "" && accountOverride == "" {
				key = r.Default
			}
			if accountOverride != "" {
				key = accountOverride
			}
			m.mode = "connecting"
			m.email = key
			m.inputs[0].Blur()
			m.busy = true
			m.inputs[0].SetValue(m.mailAddress())
			m.restoring = true
			m.syncing = true
			m.store, _ = mailbox.OpenStore(key)
			m.setStatus("Opening your inbox…", false)
			m.hydrate()
		}
	}
	if !m.demo && m.email != "" {
		m.history, _ = account.LoadHistory(m.email)
	}
	m.showQuotes = m.prefs.ExpandQuotes
	if m.store != nil {
		m.store.SetBudget(m.prefs.CacheMB)
	}
	m.refreshTheme()
	return m
}
func (m Model) Init() tea.Cmd { return tea.Batch(m.initialCommands(), m.refreshTimer()) }
func (m Model) initialCommands() tea.Cmd {
	if m.demo {
		s := m.service
		return tea.Batch(m.spin.Tick, func() tea.Msg { f, e := s.Folders(); return connected{service: s, email: m.email, folders: f, err: e} })
	}
	if m.restoring {
		return tea.Batch(m.spin.Tick, restoreAccount(m.email))
	}
	return tea.Batch(textinput.Blink, m.spin.Tick)
}
func (m *Model) setStatus(s string, fail bool) { m.status = mailbox.Clean(s); m.failure = fail }
func (m Model) folderPath() string {
	if m.folder >= len(m.folders) {
		return ""
	}
	return m.folders[m.folder].Path
}
func (m Model) selected() (mailbox.Message, bool) {
	if m.cursor < 0 || m.cursor >= len(m.messages) {
		return mailbox.Message{}, false
	}
	return m.messages[m.cursor], true
}

func (m *Model) preview() tea.Cmd {
	m.clearReaderFind()
	m.resetThread()
	selected, ok := m.selected()
	same := ok && m.letter != nil && m.letter.UID == selected.UID && m.letter.Validity == selected.Validity
	if !same {
		m.viewport.GotoTop()
	}
	m.previewToken++
	m.letter = nil
	m.resetRemoteImages()
	m.imageToken++
	m.imageContent = ""
	m.imageProtocol = ClearImages()
	m.reading = false
	if !ok {
		return nil
	}
	if service, ok := m.service.(*mailbox.Unified); ok {
		if cached, err := service.CachedLetter(selected); err == nil && cached.HTMLKnown {
			return tea.Batch(m.showLetter(cached), m.prefetchMessages())
		}
	}
	if m.store != nil {
		if cached, err := m.store.Letter(m.folderPath(), selected); err == nil && cached.HTMLKnown {
			m.reading = false
			return tea.Batch(m.showLetter(cached), m.prefetchMessages())
		}
	}
	if m.demo {
		if letter, err := m.service.Read(m.folderPath(), selected); err == nil {
			m.reading = false
			return tea.Batch(m.showLetter(letter), m.prefetchMessages())
		}
	}
	m.reading = true
	t := m.previewToken
	return tea.Tick(previewDelay, func(time.Time) tea.Msg { return previewTick(t) })
}

func (m *Model) showLetter(letter mailbox.Letter) tea.Cmd {
	m.letter = &letter
	// A flag mutation may still be syncing while navigation reads the same
	// message. Keep the already-visible optimistic state authoritative until
	// that mutation either succeeds or rolls back.
	m.applyPendingFlags(m.letter)
	m.updateBody()
	render := m.renderImages()
	remote := m.loadRemoteImages(false)
	if m.prefs.OriginalHTML && m.letter.HTML != "" && kittyEnabled() {
		render = m.toggleHTML()
		remote = nil
	}
	if m.prefs.MarkRead && !m.mailRange.active && len(m.batchSelection) == 0 && m.letter.Unread && m.online {
		return tea.Batch(render, remote, m.flag(`\Seen`, true))
	}
	return tea.Batch(render, remote)
}
func (m *Model) updateBody() {
	m.selection = readerSelection{}
	l := m.visibleLetter()
	m.updateOTPHint(l)
	if l == nil {
		return
	}
	m.viewport.Width = m.readerWidth() - 6
	m.viewport.Height = m.readerBodyHeight()
	body := m.styledBody(l)
	if !m.prefs.HideEmailAddresses && m.html.original && m.html.content != "" {
		body = m.html.content
	}
	text := ""
	if m.thread.open {
		rows := m.threadRows(m.viewport.Width, false)
		text = threadRowsText(rows) + "\n\n"
		m.thread.hitRows = make(map[int]int)
		for i, row := range rows {
			if row.target >= 0 {
				m.thread.hitRows[i] = row.target
			}
			if row.active {
				m.thread.activeRow = i
			}
		}
	}
	// Browser image placeholders have exact cell positions; wrapping them would
	// corrupt the image. Styled text and thread rows are already width-limited.
	text += body
	if len(l.Attachments) > 0 && m.attachmentSidebarWidth() == 0 {
		text += "\n\n" + readerDivider(m.viewport.Width) + "\n" + themeStyles().strong.Render("Attachments") + "\n"
		for _, a := range l.Attachments {
			text += m.wrap("  ↳ "+themeStyles().strong.Render(m.privateText(oneLine(a.Name)))+themeStyles().quiet.Render(fmt.Sprintf("  ·  %d KB", max(1, len(a.Data)/1024))), m.viewport.Width) + "\n"
		}
		text += "\n" + wrap("a preview attachments · D save all to Downloads/poste.", m.viewport.Width)
	}
	offset := m.viewport.YOffset
	if !m.prefs.HideEmailAddresses {
		text += m.imageContent
	}
	if m.thread.open {
		start := strings.Count(text, "\n") + 2
		rows := m.threadRows(m.viewport.Width, true)
		for i, row := range rows {
			if row.target >= 0 {
				m.thread.hitRows[start+i] = row.target
			}
		}
		text += "\n\n" + threadRowsText(rows)
	}
	m.readerFind.source = text
	m.rebuildReaderFind()
	m.viewport.SetYOffset(offset)
}
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmd tea.Cmd
	switch v := msg.(type) {
	case labelsResult:
		m.busy = false
		if v.err != nil {
			m.setStatus(v.err.Error(), true)
		} else {
			m.folders = v.folders
			m.folder = min(m.folder, max(0, len(m.folders)-1))
			m.menu = overlay{}
			if v.op == "create" && len(m.batchSelection) > 0 {
				return m.with(m.applyBatch(mailbox.Mutation{Kind: "label", Label: v.name, Value: true}))
			}
			m.setStatus(v.notice(), false)
		}
		return m, nil
	case autosaveDue:
		if m.mode == "compose" && m.confirm == "" && v.token == m.composeToken && v.id == m.draftID {
			if err := m.persistDraft("draft"); err != nil {
				m.setStatus("Autosave failed: "+err.Error(), true)
			} else {
				m.setStatus("Draft saved", false)
			}
		}
		return m, nil
	case sendDue:
		return m.with(m.beginDelivery(v))
	case deliveryResult:
		m.finishDelivery(v)
		return m, nil
	case backgroundServiceResult:
		m.busy = false
		if v.err != nil {
			m.setStatus("Background sync: "+v.err.Error(), true)
		} else if v.installed {
			m.setStatus("Background mail sync installed and running", false)
		} else {
			m.setStatus("Background mail sync removed", false)
		}
		return m, nil
	case tea.BlurMsg:
		m.windowBlurred = true
		return m, nil
	case tea.FocusMsg:
		if !m.windowBlurred {
			return m, nil
		}
		m.windowBlurred = false
		if m.mode == "mail" && !m.busy && !m.syncing && !m.reading && m.online {
			return m, m.load()
		}
		return m, nil
	case refreshDue:
		if int(v) != m.refreshEpoch {
			return m, nil
		}
		if m.mode == "mail" && !m.busy && !m.syncing && !m.reading && m.online {
			return m, tea.Batch(m.load(), m.refreshTimer())
		}
		return m, m.refreshTimer()
	case readingActionResult:
		if v.err != nil {
			m.setStatus("Could not complete action: "+v.err.Error(), true)
		} else {
			m.setStatus(v.action, false)
		}
		return m, nil
	case otpResult:
		return m.with(m.acceptOTP(v))
	case tea.WindowSizeMsg:
		remoteWasLoaded := m.remoteImages.loadedOnce
		m.width = v.Width
		m.height = v.Height
		m.search.Width = max(1, m.listWidth()-7)
		m.ensureVisible()
		m.updateBody()
		m.resizeCompose()
		if m.attachments.open {
			return m.with(m.loadAttachment())
		}
		return m.with(tea.Batch(m.renderImages(), m.reloadRemoteImages(remoteWasLoaded)))
	case spinner.TickMsg:
		if m.savingMail() || m.otp.busy {
			m.saveProgressFrame = (m.saveProgressFrame + 1) % 14
		}
		m.spin, cmd = m.spin.Update(msg)
		return m, cmd
	case connected:
		return m.with(m.acceptConnection(v))
	case microsoftCode:
		return m.with(m.acceptMicrosoftCode(v))
	case microsoftConnected:
		if v.attempt != m.microsoftAttempt {
			return m, nil
		}
		if m.cancelMicrosoft != nil {
			m.cancelMicrosoft()
			m.cancelMicrosoft = nil
		}
		m.microsoftLogin = nil
		return m.with(m.acceptConnection(v.connected))
	case loaded:
		return m.with(m.acceptPage(v))
	case pageRetry:
		return m.with(m.resumePage(v))
	case threadResult:
		return m.with(m.acceptThread(v))
	case threadReadResult:
		return m.with(m.acceptThreadRead(v))
	case previewTick:
		if int(v) != m.previewToken {
			return m, nil
		}
		selected, ok := m.selected()
		if !ok {
			return m, nil
		}
		s, f, t := m.service, m.folderPath(), m.previewToken
		return m, tea.Batch(func() tea.Msg { l, e := s.Read(f, selected); return readResult{t, l, e} }, m.prefetchMessages())
	case readResult:
		if v.token != m.previewToken {
			return m, nil
		}
		m.reading = false
		if v.err != nil {
			m.setStatus(v.err.Error(), true)
			return m, nil
		}
		return m.with(m.showLetter(v.letter))
	case imageResult:
		if m.prefs.HideEmailAddresses || !m.prefs.RenderImages || v.token != m.imageToken {
			return m, nil
		}
		m.imageContent = v.content
		m.imageProtocol = v.protocol
		m.updateBody()
		if v.err != nil {
			m.setStatus(v.err.Error(), true)
		}
		return m, nil
	case remoteImageResult:
		if m.prefs.HideEmailAddresses || !m.prefs.RenderImages || v.token != m.remoteImages.token {
			return m, nil
		}
		m.remoteImages.loading = false
		m.remoteImages.loadedOnce = v.loaded > 0
		m.remoteImages.rendered = v.rendered
		m.remoteImages.protocol = v.protocol
		m.updateBody()
		if v.err != nil {
			m.setStatus(v.notice+" · "+v.err.Error(), true)
		} else {
			m.setStatus(v.notice, false)
		}
		return m, nil
	case attachmentResult:
		m.acceptAttachment(v)
		return m, nil
	case htmlResult:
		return m.with(m.acceptHTML(v))
	case batchResult:
		return m.with(m.acceptBatch(v))
	case undoResult:
		return m.with(m.acceptUndo(v))
	case actionResult:
		refreshAfterFlag := m.syncing && v.kind == "flag" && v.err == nil
		m.busy = false
		if v.err != nil {
			if v.kind == "flag" {
				m.setLocalFlag(v.uid, v.flag, v.before)
				m.finishPendingFlag(v.uid, v.flag)
				m.saveVisiblePage()
				m.setStatus("Could not save; restored previous state: "+v.err.Error(), true)
			} else if v.kind == "move" {
				m.restorePendingMove(v.uid)
				m.setStatus("Could not move; restored message: "+v.err.Error(), true)
			} else {
				m.setStatus(v.err.Error(), true)
			}
			return m, nil
		}
		var historyErr error
		if v.receipt != nil {
			historyErr = m.recordAction(mutationTitle(v.receipt.Mutation), []mailbox.Receipt{*v.receipt})
		}
		notice := func(title string) {
			status := actionNotice(title, v.receipt)
			if historyErr != nil {
				status += " · history not saved: " + historyErr.Error()
			}
			m.setStatus(status, historyErr != nil)
		}
		if v.kind == "move" {
			for i, item := range m.messages {
				if item.UID == v.uid {
					m.finishPendingMove(v.uid)
					m.messages = append(m.messages[:i], m.messages[i+1:]...)
					m.total--
					m.cursor = min(m.cursor, max(0, len(m.messages)-1))
					m.saveVisiblePage()
					notice("Message moved")
					return m.with(m.preview())
				}
			}
			m.finishPendingMove(v.uid)
			m.saveVisiblePage()
			notice("Message moved")
			return m, nil
		}
		m.setLocalFlag(v.uid, v.flag, v.value)
		m.finishPendingFlag(v.uid, v.flag)
		m.saveVisiblePage()
		notice("Saved")
		if m.demo {
			notice("Updated sample inbox")
		}
		if refreshAfterFlag {
			return m.with(m.load())
		}
		return m, nil
	case sent:
		m.busy = false
		if v.err != nil {
			m.confirm = ""
			m.setStatus(v.err.Error(), true)
			return m, nil
		}
		m.mode = "mail"
		m.confirm = ""
		m.setStatus("Message sent", false)
		if m.demo {
			m.setStatus("Demo message saved to sample Sent — nothing was sent", false)
		} else if m.resumedDraft {
			if err := account.ClearDraft(m.email); err != nil {
				m.setStatus("Sent, but could not clear local draft: "+err.Error(), true)
			}
		}
		return m, nil
	case savedAttachments:
		if v.err != nil {
			m.setStatus(v.err.Error(), true)
		} else {
			m.setStatus(fmt.Sprintf("Saved %d attachments to %s", v.count, v.path), false)
		}
		return m, nil
	case tea.KeyMsg:
		if (v.String() == "ctrl+k" || v.String() == "ctrl+p") && (m.mode == "mail" || m.mode == "compose") {
			if m.menu.kind == "commands" {
				m.menu = overlay{}
				return m.with(m.renderImages())
			}
			m.openMenu("commands")
			return m, textinput.Blink
		}
		if m.menu.kind != "" {
			return m.with(m.menuKey(v))
		}
		m.selection = readerSelection{}
		if m.themePicker {
			return m.with(m.themeKey(v))
		}
		if v.String() == "ctrl+a" && m.mode != "compose" && len(m.identities) > 0 {
			m.openMenu("accounts")
			return m, nil
		}
		if m.mode == "connecting" {
			return m.connectingKey(v)
		}
		if m.mode == "setup" {
			return m.setupKey(v)
		}
		if m.mode == "compose" {
			next, cmd := m.composeKey(v)
			n := next.(Model)
			return n, tea.Batch(cmd, n.autosaveTimer())
		}
		if m.mode == "mail" && !m.readerFind.editing && !m.searching && m.confirm == "" && len(m.remoteImages.refs) > 0 {
			switch v.String() {
			case "i":
				return m.with(m.loadRemoteImages(true))
			case "I":
				return m.with(m.toggleTrustedImageSender())
			}
		}
		if m.mode == "mail" && !m.readerFind.editing && !m.searching && m.confirm == "" {
			if href, label, matched := m.readerLinkForKey(v); matched {
				if href == "" {
					m.setStatus("No link ["+label+"] in this email", false)
					return m, nil
				}
				m.setStatus("Opening link ["+label+"]", false)
				return m.with(openLink(href))
			}
		}
		if m.readerFind.editing {
			return m.with(m.readerFindKey(v))
		}
		if m.readerFind.query != "" && v.String() == "esc" {
			m.clearReaderFind()
			m.updateBody()
			m.setStatus("Find cleared", false)
			return m, nil
		}
		if m.readerFind.query != "" && (m.focus == 2 || m.readerFullscreen) {
			switch v.String() {
			case "n":
				m.moveReaderFind(1)
				return m, nil
			case "N":
				m.moveReaderFind(-1)
				return m, nil
			}
		}
		if v.String() == "F" && m.mode == "mail" && !m.searching && !m.help && !m.folderPicker && m.confirm == "" {
			return m.with(m.toggleReaderFullscreen())
		}
		if v.String() == "V" && m.mode == "mail" && !m.searching && !m.help && !m.folderPicker && m.confirm == "" {
			return m.with(m.toggleMailRange())
		}
		if m.attachments.open && (m.attachmentSidebarWidth() == 0 || m.attachments.focused) {
			return m.with(m.attachmentKey(v))
		}
		if m.confirm != "" {
			return m.confirmKey(v)
		}
		if m.folderPicker {
			return m.with(m.folderKey(v))
		}
		if m.help {
			if v.String() == "?" || v.String() == "esc" || v.String() == "q" {
				m.help = false
			}
			return m, nil
		}
		if m.searching {
			switch v.String() {
			case "tab":
				m.completeSearch()
				return m, nil
			case "up", "down", "shift+tab":
				if count := len(m.searchChoices); count > 0 {
					delta := 1
					if v.String() != "down" {
						delta = -1
					}
					m.searchChoice = (m.searchChoice + delta + count) % count
				}
				return m, nil
			case "esc":
				m.searching = false
				m.search.Blur()
				return m, nil
			case "enter":
				m.searching = false
				m.search.Blur()
				m.query = strings.TrimSpace(m.search.Value())
				m.rememberSearch(m.query)
				m.cursor = 0
				m.resetPages()
				return m.with(m.load())
			case "ctrl+c":
				return m, tea.Quit
			}
			m.search, cmd = m.search.Update(v)
			m.refreshSearchCompletions()
			m.ensureVisible()
			return m, cmd
		}
		if m.readerFullscreen && (v.String() == "esc" || v.String() == "tab" || v.String() == "shift+tab") {
			return m.with(m.toggleReaderFullscreen())
		}
		if m.selectionToolbarVisible() && v.String() == "enter" {
			return m.with(m.selectionAction("actions"))
		}
		if len(m.batchSelection) > 0 && v.String() == "u" {
			return m.with(m.selectionAction("read"))
		}
		if len(m.batchSelection) > 0 && v.String() == "s" {
			return m.with(m.selectionAction("star"))
		}
		if m.mailRange.active && (v.String() == "tab" || v.String() == "shift+tab") {
			m.mailRange = mailRange{}
			return m, nil
		}
		if v.String() == "z" {
			if m.cancelPendingSend() {
				return m, nil
			}
			return m.with(m.undoAction(-1))
		}
		if v.String() == "U" {
			m.unreadFilter = !m.unreadFilter
			m.resetPages()
			return m.with(m.load())
		}
		if v.String() == "S" {
			m.saveSearchPrompt()
			return m, nil
		}
		if v.String() == "B" {
			m.openMenu("searches")
			return m, nil
		}
		if v.String() == "O" {
			m.openDraftList(true)
			return m, nil
		}
		if v.String() == "d" {
			m.openDraftList(false)
			return m, nil
		}
		if v.String() == "f" {
			return m.with(m.startForward())
		}
		if v.String() == "alt+R" {
			return m.with(m.replyAll())
		}
		if v.String() == "Z" {
			m.openMenu("history")
			return m, nil
		}
		if v.String() == " " || v.String() == "*" {
			m.toggleSelection(v.String() == "*")
			return m, nil
		}
		if v.String() == "esc" && len(m.batchSelection) > 0 {
			m.mailRange = mailRange{}
			m.batchSelection = nil
			m.setStatus("Selection cleared", false)
			return m, nil
		}
		if v.String() == "m" {
			m.openMenu("move")
			return m, nil
		}
		if v.String() == "l" {
			m.openMenu("labels")
			return m, nil
		}
		if v.String() == "," {
			m.openMenu("settings")
			return m, nil
		}
		if v.String() == "ctrl+a" {
			m.openMenu("accounts")
			return m, nil
		}
		if v.String() == "?" {
			m.openMenu("help")
			return m, nil
		}
		if v.String() == "A" || v.String() == "a" {
			if m.attachments.open {
				m.attachments.focused = true
				return m, nil
			}
			return m.with(m.openAttachments())
		}
		if v.String() == "T" {
			m.openThemes()
			return m, nil
		}
		if v.String() == "y" {
			return m.with(m.copyMessage())
		}
		if v.String() == "Y" {
			return m.with(m.copyOTP())
		}
		if v.String() == "H" {
			return m.with(m.toggleHTML())
		}
		if v.String() == "q" || v.String() == "ctrl+c" {
			m.resetHTML()
		}
		if m.thread.open {
			return m.with(m.threadKey(v))
		}
		return m.with(m.mailKey(v))
	case tea.MouseMsg:
		if m.mode == "mail" && m.searching && m.menu.kind == "" {
			m.searchCompletionMouse(v)
			return m, nil
		}
		if m.menu.kind != "" {
			return m.with(m.menuMouse(v))
		}
		if m.themePicker {
			return m.with(m.themeMouse(v))
		}
		if m.mode == "mail" && !m.folderPicker && !m.searching && !m.help && m.confirm == "" && m.attachmentSidebarWidth() > 0 && v.X >= m.attachmentLeft() {
			return m.with(m.attachmentSidebarMouse(v))
		}
		if m.attachments.open {
			if m.attachmentSidebarWidth() > 0 && v.X < m.attachmentLeft() && v.Action == tea.MouseActionPress {
				m.attachments.focused = false
			}
			return m.with(m.attachmentMouse(v))
		}
		if m.mode == "mail" && !m.help && !m.folderPicker && !m.searching && m.confirm == "" {
			return m.with(m.mouse(v))
		}

	}
	if m.menu.kind != "" {
		m.menu.filter, cmd = m.menu.filter.Update(msg)
		return m, cmd
	}
	if m.mode == "setup" {
		m.inputs[m.field], cmd = m.inputs[m.field].Update(msg)
	}
	if m.mode == "mail" && m.searching {
		m.search, cmd = m.search.Update(msg)
	}
	if m.mode == "mail" && m.readerFind.editing {
		m.readerFind.input, cmd = m.readerFind.input.Update(msg)
	}
	if m.mode == "compose" {
		if m.composeField == 2 {
			m.body, cmd = m.body.Update(msg)
		} else {
			index := m.composeInputIndex()
			m.compose[index], cmd = m.compose[index].Update(msg)
		}
	}
	return m, cmd
}
func (m *Model) mailKey(v tea.KeyMsg) tea.Cmd {
	key := v.String()
	if key == "q" || key == "ctrl+c" {
		return tea.Quit
	}
	if key == "ctrl+b" {
		return m.toggleMailboxRail()
	}
	if key == "b" {
		m.folderPicker = true
		m.folderChoice = m.folder
		return nil
	}
	if key == "?" {
		m.openMenu("help")
		return nil
	}
	if key == "tab" {
		if m.mailboxRailHidden {
			if m.focus == 1 {
				m.focus = 2
			} else {
				m.focus = 1
			}
			return nil
		}
		m.focus = (m.focus + 1) % 3
		return nil
	}
	if key == "shift+tab" {
		if m.mailboxRailHidden {
			if m.focus == 2 {
				m.focus = 1
			} else {
				m.focus = 2
			}
			return nil
		}
		m.focus = (m.focus + 2) % 3
		return nil
	}
	if key == "esc" {
		if m.query != "" && !m.busy {
			m.query = ""
			m.search.SetValue("")
			m.resetPages()
			return m.load()
		}
		m.focus = 1
		return nil
	}
	if key == "j" || key == "down" || key == "k" || key == "up" {
		delta := 1
		if key == "k" || key == "up" {
			delta = -1
		}
		if m.focus == 0 && !m.busy {
			next := max(0, min(len(m.folders)-1, m.folder+delta))
			if next != m.folder {
				m.folder = next
				m.cursor = 0
				m.resetPages()
				m.query = ""
				m.search.SetValue("")
				return m.load()
			}
		}
		if m.focus == 1 {
			next := max(0, min(len(m.messages)-1, m.cursor+delta))
			if next != m.cursor {
				m.cursor = next
				m.ensureVisible()
				return m.preview()
			}
		}
		if m.focus == 2 {
			if delta > 0 {
				m.viewport.LineDown(1)
			} else {
				m.viewport.LineUp(1)
			}
		}
		return nil
	}
	if key == "pgdown" || key == "ctrl+f" {
		if key == "pgdown" && m.focus == 1 {
			return m.turnPage(1)
		}
		m.viewport.HalfViewDown()
		return nil
	}
	if key == "pgup" {
		if key == "pgup" && m.focus == 1 {
			return m.turnPage(-1)
		}
		m.viewport.HalfViewUp()
		return nil
	}
	if m.busy {
		return nil
	}
	if key == "[" || key == "]" {
		delta := 1
		if key == "[" {
			delta = -1
		}
		next := max(0, min(len(m.messages)-1, m.cursor+delta))
		if next != m.cursor {
			m.cursor = next
			m.ensureVisible()
			return m.preview()
		}
		return nil
	}
	switch key {
	case "t":
		return m.openThread()
	case "/":
		if m.focus == 2 && m.visibleLetter() != nil {
			return m.startReaderFind()
		}
		return m.startSearch()
	case "g":
		m.cursor = 0
		m.ensureVisible()
		return m.preview()
	case "G":
		m.cursor = max(0, len(m.messages)-1)
		m.ensureVisible()
		return m.preview()
	case "R":
		return m.load()
	case "n", "right":
		return m.turnPage(1)
	case "p", "left":
		return m.turnPage(-1)
	case "L":
		return m.turnPage(1)
	case "i":
		if !m.online {
			m.microsoftSetup = account.IdentityFor(m.email).Provider == account.MicrosoftProvider
			m.mode = "setup"
			m.busy = false
			m.inputs[0].SetValue(m.mailAddress())
			m.field = 1
			m.inputs[0].Blur()
			m.inputs[1].Focus()
			return textinput.Blink
		}
	case "c":
		return m.startCompose(false)
	case "r":
		return m.startCompose(true)
	case "d":
		if m.demo {
			m.setStatus("Local drafts are available after connecting Gmail", false)
			return nil
		}
		d, e := account.LoadDraft(m.email)
		if e != nil {
			m.setStatus("No local draft for this account", false)
			return nil
		}
		m.openDraft(d)
		m.resumedDraft = true
		return textarea.Blink
	case "enter":
		m.focus = 2
		if !m.online {
			return nil
		}
		if item, ok := m.selected(); ok && item.Unread {
			return m.flag(`\Seen`, true)
		}
	case "s":
		if item, ok := m.selected(); ok {
			return m.flag(`\Flagged`, !item.Starred)
		}
	case "u":
		if item, ok := m.selected(); ok {
			return m.flag(`\Seen`, item.Unread)
		}
	case "e":
		if m.folder < len(m.folders) && m.folders[m.folder].Role != "inbox" {
			m.setStatus("Archive is available in Inbox", false)
			return nil
		}
		return m.move("all")
	case "#", "delete":
		if _, ok := m.selected(); ok {
			m.confirm = "trash"
		}
	case "D":
		if m.letter != nil && len(m.letter.Attachments) > 0 {
			a := append([]mailbox.Attachment(nil), m.letter.Attachments...)
			return func() tea.Msg { return saveAttachments(a) }
		}
	}
	return nil
}
func (m *Model) flag(flag string, value bool) tea.Cmd {
	if len(m.batchSelection) > 0 {
		return m.applyBatch(mailbox.Mutation{Kind: "flag", Flag: flag, Value: value})
	}
	if !m.online {
		m.setStatus("Wait for Gmail to reconnect before changing mail", false)
		return nil
	}
	item, ok := m.selected()
	if !ok {
		return nil
	}
	before := messageFlagValue(item, flag)
	m.beginPendingFlag(item.UID, flag, value)
	m.setStatus("", false)
	s, f := m.service, m.folderPath()
	return func() tea.Msg {
		r, err := mailbox.Apply(s, mailbox.Mutation{Kind: "flag", Folder: f, Message: item, Flag: flag, Value: value})
		return actionResult{uid: item.UID, kind: "flag", flag: flag, value: value, before: before, receipt: &r, err: err}
	}
}
func (m *Model) move(role string) tea.Cmd {
	if !m.online {
		m.setStatus("Wait for Gmail to reconnect before moving mail", false)
		return nil
	}
	if _, ok := m.selected(); !ok {
		return nil
	}
	dest := ""
	for _, f := range m.folders {
		if f.Role == role {
			dest = f.Path
			break
		}
	}
	if dest == "" {
		m.setStatus("Gmail did not expose that mailbox through IMAP", true)
		return nil
	}
	if dest == m.folderPath() {
		m.setStatus("Already in that mailbox", false)
		return nil
	}
	return m.applyBatch(mailbox.Mutation{Kind: "move", Destination: dest})
}
func (m Model) confirmKey(v tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch v.String() {
	case "esc", "n":
		m.confirm = ""
	case "y", "enter":
		m.confirm = ""
		return m.with(m.move("trash"))
	}
	return m, nil
}
func oneLine(s string) string { return strings.Join(strings.Fields(mailbox.Clean(s)), " ") }

func (m *Model) with(cmd tea.Cmd) (tea.Model, tea.Cmd) { return *m, cmd }
