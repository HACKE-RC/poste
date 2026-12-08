package ui

import (
	"context"
	"errors"
	"strings"
	"time"

	"charm.land/bubbles/v2/progress"
	"charm.land/bubbles/v2/spinner"
	"charm.land/bubbles/v2/textarea"
	"charm.land/bubbles/v2/textinput"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"github.com/hacke-rc/poste/internal/account"
	"github.com/hacke-rc/poste/internal/mailbox"
	"github.com/hacke-rc/poste/internal/notify"
)

// Model is one account's mail screen and everything layered on it: popups,
// the composer and account setup. App shows one Model and keeps another for
// each account the user has switched away from.
type Model struct {
	// Account session.
	generation          uint64 // scopes async results to this view; see App
	demo                bool
	email               string // account key; mailAddress supplies the sender address
	identities          []account.Identity
	accountViews        map[string]*Model
	returnAccount       string // account to return to when setup is cancelled
	service             mailbox.Service
	store               *mailbox.Store
	prefs               account.Preferences
	online              bool
	restoring           bool
	syncing             bool
	hasSnapshot         bool
	setupReturnToMail   bool
	authPromptDismissed bool
	authExpiredReason   string
	connectionNotice    string
	history             []account.ActionRecord
	unread              *unreadState
	reminders           reminderState

	// Screen.
	width, height int
	hits          *zones      // where the block being drawn records its clickable zones; nil when nobody asks
	drawn         *drawnCache // the last frame's zones, shared safely across copies for FilterMotion & targetAt
	pointer       screenPoint // where the mouse pointer last moved
	pointerIn     bool        // the pointer is over the window
	pointerShape  string      // the pointer's shape as last set, "" for never
	resizing      bool        // the list's border is being dragged
	mode          appMode
	onboarding    onboardingState
	menu          overlay
	confirm       confirmKind
	confirmChoice int
	status        string
	failure       bool
	statusSeq     int
	statusAt      time.Time // when the status was set
	statusSeen    int       // the statusSeq a key press last dismissed
	heldChanges   int       // queued changes held for review, shown as ⚠
	peek          peekState // the card for the message under the pointer
	busy          bool
	spin          spinner.Model
	spinIdle      bool // the spinner stopped ticking because nothing showed it
	quitting      bool // the user quit; the last frame withdraws the resume command
	windowBlurred bool
	refreshEpoch  int
	themePicker   bool
	themeChoice   int
	themeBefore   string
	folderPicker  bool
	folderChoice  int

	// Mailbox list.
	folders           []mailbox.Folder
	foldersRemembered bool // folders are those of an earlier session; list them after the next page
	listingFolders    bool // that listing is on its way
	draftsUnsynced    bool // online since the provider's drafts were last fetched; fetch them after the next page
	folder            int
	messages          []mailbox.Message
	total             int
	cursor, offset    int
	focus             pane
	mailboxRailHidden bool
	unreadFilter      bool
	mailRange         mailRange
	batchSelection    map[uint32]bool
	pendingFlagValues map[pendingFlag]bool
	pendingMoves      map[uint32]pendingMove
	saveProgressFrame int

	// Paging.
	loadToken, pageIndex     int
	anchors                  []pageAnchor
	nextBefore, pageValidity uint32
	displayedKey, pendingKey string
	restoreUID               uint32
	preloaded                map[string]mailbox.Page
	prefetchingKey           string
	searchListing            abandonable[int]      // the page requests of the search for loadToken
	lookahead                abandonable[mailView] // speculative reads ahead in the direction of travel
	lookaheadDirection       int                   // -1 for upward movement; otherwise downward

	// Mailbox search.
	query             string
	search            textinput.Model
	searching         bool
	spot              spotlightState // the search spotlight's cached matches
	searchClearArmed  bool           // one Esc pressed on applied results; the next clears them
	searchChoices     []searchCompletion
	searchChoice      int
	searchChoiceMoved bool // ↑/↓ picked searchChoice since the last edit
	searchExcerpts    searchExcerptState
	excerptRead       abandonable[mailView] // the message reads behind the visible search excerpts
	searchAddresses   []string
	recentSearches    []string
	searchUI          searchUIState
	searchPreview     localSearchPreviewState

	// Reader.
	letter                      *mailbox.Letter
	reading                     bool
	previewToken                int
	previewRead                 abandonable[readTarget] // the read filling the reader with the selected message
	threadRead                  abandonable[int]        // the read of the conversation message for thread.readToken
	viewport                    viewport.Model
	readerFullscreen            bool
	readerPreviousFocus         pane
	selection                   readerSelection
	lastClickAt                 time.Time
	lastClickPos                screenPoint
	lastClickCount              int
	misspelled                  map[string]bool // body words the spell checker did not know
	fullKeys                    bool            // the terminal tells Shift+Enter from Enter and Ctrl+I from Tab
	readerWide                  bool            // the reader has lines wider than itself, so < and > scroll
	readerAtEndHint             bool            // user tried scrolling past the end of the opened message
	readerFind                  readerFind
	readerLinks                 []string
	showQuotes                  bool
	thread                      conversationView
	attachments                 attachmentView
	html                        htmlView
	imageToken                  int
	imageContent, imageProtocol string
	graphics                    *graphicsState // last Kitty graphics transmitted, shared across copies
	readerLines                 []string       // pre-split lines currently in viewport
	readerLineWidths            []int          // cached display width per readerLines entry
	notificationTarget          *notify.Target
	notificationOpening         bool
	notificationLookup          abandonable[int] // the mailbox scan locating a clicked notification's message

	// Account setup form.
	inputs                    []textinput.Model
	field                     int
	remember                  bool
	microsoftSetup            bool
	browserOAuthSetup         bool
	setupProvider             string // the setup provider; "" is Gmail
	setupChoosing             bool   // the provider list shows instead of a form
	setupChoice               int    // the provider list's highlighted row
	setupIMAPSecurity         string // "tls" or "starttls" for CustomProvider
	setupSMTPSecurity         string // "tls" or "starttls" for CustomProvider
	setupIMAPSecurityManual   bool
	setupSMTPSecurityManual   bool
	microsoftLogin            *account.MicrosoftLogin
	cancelMicrosoft           context.CancelFunc
	microsoftAttempt          uint64
	microsoftExpectedEmail    string // set only when reconnecting a Microsoft identity
	browserOAuthLogin         browserLogin
	cancelBrowserOAuth        context.CancelFunc
	browserOAuthAttempt       uint64
	browserOAuthExpectedEmail string // set only when reconnecting a browser OAuth identity

	// Composer.
	compose             []textinput.Model
	body                textarea.Model
	composeField        int
	composeCopies       bool // the Cc and Bcc rows show though both are empty
	composeToken        int
	composeContacts     []recipientChoice
	composeChoices      []recipientChoice
	composeChoice       int
	replyID             string
	refreshedAt         time.Time // when the list last came back from the provider
	replyQuote          string    // the original, quoted, for Alt+E to add below a reply
	replyQuoteFrom      string    // who wrote it and when, for the Quote row
	draftReplyTo        string
	draftID             string
	draftBaseGeneration uint64
	draftOriginal       *mailbox.Draft // saved content when an existing draft was opened; nil for new mail
	draftFiles          []mailbox.Attachment
	draftRecords        []account.DraftRecord
	demoDrafts          map[string]account.DraftRecord
	outbox              map[string]account.DraftRecord
	sendBar             progress.Model // the undo-send countdown; see send_bar.go
	sendBarDelay        time.Duration
	sendBarFlash        int // nonzero while the bar flashes for a cancelled send; counts flashes
	sendBarFlashing     bool
	toasts              []toast // newest first; see toasts.go
	toastSeq            int
	toastTicking        bool
	vim                 composerVim

	// Dictation.
	dictation        *dictationSession
	dictationRuntime *dictationRuntime
	dictationClosing bool
	dictationPhase   dictationPhase
	spaceHold        *spaceHoldState
}

func (m Model) Init() tea.Cmd { return tea.Batch(m.initialCommands(), m.refreshTimer()) }

// Update applies one message. Whichever handler ran, provider work it made
// obsolete is abandoned here, and search result rows that became visible get
// their excerpt read started.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	return m.updateWithUI(msg, true)
}

func (m Model) updateWithUI(msg tea.Msg, visible bool) (Model, tea.Cmd) {
	priorGeneration, priorEmail := m.generation, m.email
	priorExcerpts, priorLocalSearch := m.excerptRead, m.searchPreview.work
	cmd := m.update(msg)
	if visible {
		if toasts := m.startToasts(); toasts != nil {
			cmd = tea.Batch(cmd, toasts)
		}
		if spot := m.requestSpotlight(); spot != nil {
			cmd = tea.Batch(cmd, spot)
		}
	}
	if priorGeneration != m.generation || priorEmail != m.email {
		priorExcerpts.stop()
		priorLocalSearch.stop()
	}
	m.abandonSuperseded()
	m.abandonSearchPreview()
	if visible {
		if excerpts := m.requestSearchExcerpts(); excerpts != nil {
			cmd = tea.Batch(cmd, excerpts)
		}
		if m.spinIdle && m.spinnerShown() {
			m.spinIdle = false
			cmd = tea.Batch(cmd, m.spin.Tick)
		}
		if gfx := m.syncGraphics(); gfx != nil {
			cmd = tea.Batch(cmd, gfx)
		}
	}
	return m, cmd
}

func (m *Model) update(msg tea.Msg) tea.Cmd {
	if mouse, ok := asMouse(msg); ok {
		msg = mouse
	}
	switch v := msg.(type) {
	case tea.KeyPressMsg:
		return m.keyPressed(v)
	case tea.KeyReleaseMsg:
		if v.Code == tea.KeySpace && m.spaceHold != nil {
			return m.acceptSpaceHold(spaceHoldPoll{hold: m.spaceHold})
		}
		return nil
	case tea.KeyboardEnhancementsMsg:
		keyReleases.Store(v.SupportsEventTypes())
		m.fullKeys = v.SupportsKeyDisambiguation()
		return nil
	case mouseMsg:
		if cmd, handled := m.mouseEvent(v); handled {
			return cmd
		}
	case tea.PasteMsg:
		if cmd, dropped := m.dropFiles(v); dropped {
			return cmd
		}
	case tea.WindowSizeMsg:
		return m.resize(v)
	case tea.BlurMsg:
		m.windowBlurred = true
		m.pointerIn = false
		m.selection = readerSelection{}
		m.hidePeek()
		return nil
	case tea.FocusMsg:
		return m.windowFocused()
	case statusFade:
		return nil
	case peekDue:
		return m.acceptPeekDue(v)
	case peekLoaded:
		m.acceptPeekLoaded(v)
		return nil
	case spotlightDue:
		return m.acceptSpotlightDue(v)
	case editorDone:
		return m.acceptEditor(v)
	case spotlightResult:
		m.acceptSpotlightResult(v)
		return nil
	case spinner.TickMsg:
		if !m.spinnerShown() {
			// Let the tick chain end: every tick repaints the whole screen.
			m.spinIdle = true
			return nil
		}
		if m.savingMail() {
			m.saveProgressFrame = (m.saveProgressFrame + 1) % 14
		}
		var cmd tea.Cmd
		m.spin, cmd = m.spin.Update(v)
		return cmd
	case refreshDue:
		return m.acceptRefreshDue(v)

	// Connecting.
	case connected:
		return m.afterConnection(v)
	case microsoftCode:
		return m.acceptMicrosoftCode(v)
	case microsoftConnected:
		return m.acceptMicrosoftConnected(v)
	case browserOAuthReady:
		return m.acceptBrowserOAuthReady(v)
	case browserOAuthConnected:
		return m.acceptBrowserOAuthConnected(v)
	case backgroundServiceResult:
		return m.acceptBackgroundService(v)

	// Mailbox pages and counts.
	case loaded:
		return m.afterPage(v)
	case pageRetry:
		return m.resumePage(v)
	case unreadResult:
		return m.acceptUnread(v)
	case searchExcerptResult:
		m.acceptSearchExcerpt(v)
		return nil
	case localSearchPreviewResult:
		m.acceptLocalSearchPreview(v)
		return nil
	case labelsResult:
		return m.acceptLabels(v)
	case foldersListed:
		return m.acceptFolders(v)

	// Reading.
	case previewTick:
		return m.acceptPreviewTick(v)
	case readResult:
		return m.acceptRead(v)
	case threadResult:
		return m.acceptThread(v)
	case threadReadResult:
		return m.acceptThreadRead(v)
	case imageResult:
		return m.acceptImage(v)
	case htmlResult:
		return m.acceptHTML(v)
	case attachmentResult:
		m.acceptAttachment(v)
		return nil
	case savedAttachments:
		return m.acceptSavedAttachments(v)
	case readingActionResult:
		return m.acceptReadingAction(v)

	// Changing mail.
	case batchResult:
		return tea.Batch(m.acceptBatch(v), m.invalidateUnread())
	case undoResult:
		return tea.Batch(m.acceptUndo(v), m.invalidateUnread())
	case offlineMutationResult:
		return tea.Batch(m.acceptOfflineMutation(v), m.invalidateUnread())
	case offlineReplayResult:
		return m.afterOfflineReplay(v)
	case offlineUndoResult:
		return tea.Batch(m.acceptOfflineUndo(v), m.invalidateUnread())

	// Drafts and sending.
	case autosaveDue:
		return m.acceptAutosave(v)
	case spellChecked:
		m.acceptSpelling(v)
		return nil
	case editDraftResult:
		return m.acceptEditDraft(v)
	case draftSyncResult:
		return m.finishDraftSync(v)
	case draftSyncDue:
		if !strings.EqualFold(v.email, m.email) {
			return nil
		}
		return m.syncDraftCmd(v.id)
	case sendDue:
		return m.beginDelivery(v)
	case sendBarFrame:
		return m.acceptSendBarFrame()
	case toastFrame:
		return m.acceptToastFrame()
	case sendBarFlashDone:
		m.acceptSendBarFlashDone(v)
		return nil
	case progress.FrameMsg:
		var cmd tea.Cmd
		m.sendBar, cmd = m.sendBar.Update(v)
		return cmd
	case deliveryResult:
		return tea.Batch(m.finishDelivery(v), m.syncDraftCmd(v.id))

	// Background timers.
	case localWorkTick:
		return tea.Batch(m.runLocalWork(true), m.replayOfflineOperations())
	case localWorkResult:
		return m.acceptLocalWork(v)
	case reminderTick:
		return m.acceptReminderTick(v)
	case notificationTick:
		return tea.Batch(m.notificationPulse(), m.resumeNotificationTarget(), m.notificationTimer())
	case notificationPulseResult:
		return m.acceptNotificationPulse(v)
	case notificationCheckResult:
		if v.err != nil && !errors.Is(v.err, notify.ErrIncompleteSnapshot) {
			m.setStatus("Notifications: "+v.err.Error(), true)
		}
		return nil
	case notificationReadResult:
		return m.acceptNotificationRead(v)

	// Dictation.
	case dictationEvent:
		return m.acceptDictation(v)
	case spaceHoldPoll:
		return m.acceptSpaceHold(v)
	}
	return m.forwardToInput(msg)
}

// forwardToInput hands a message no handler claimed, such as a cursor blink,
// to the text input being typed into.
func (m *Model) forwardToInput(msg tea.Msg) tea.Cmd {
	var cmd tea.Cmd
	if m.menu.kind != menuNone {
		if m.menu.editingNumber {
			m.menu.numberInput, cmd = m.menu.numberInput.Update(msg)
			return cmd
		}
		m.menu.filter, cmd = m.menu.filter.Update(msg)
		return cmd
	}
	if m.mode == modeSetup && m.field >= 0 && m.field < len(m.inputs) {
		m.inputs[m.field], cmd = m.inputs[m.field].Update(msg)
	}
	if m.mode == modeMail && m.searching {
		m.search, cmd = m.search.Update(msg)
	}
	if m.mode == modeMail && m.readerFind.editing {
		m.readerFind.input, cmd = m.readerFind.input.Update(msg)
	}
	if m.mode == modeCompose && m.dictation == nil {
		cmd = m.updateComposeField(msg)
	}
	return cmd
}

func (m *Model) resize(v tea.WindowSizeMsg) tea.Cmd {
	m.width = v.Width
	m.height = v.Height
	m.search.SetWidth(max(1, m.listWidth()-7))
	m.ensureVisible()
	m.updateBody()
	m.resizeCompose()
	m.resizeSetup()
	if m.attachments.open {
		return m.loadAttachment()
	}
	return m.renderImages()
}

func (m *Model) setStatus(s string, fail bool) {
	m.status, m.failure = mailbox.Clean(s), fail
	m.statusSeq++
	m.statusAt = time.Now()
}

// statusLife is how long an ordinary status stays in the footer.
const statusLife = 4 * time.Second

// statusFade repaints the footer once an ordinary status has had its time.
type statusFade struct{}

// statusShown reports whether the footer still shows the status: an
// ordinary one for statusLife, or while work runs; a failure until the
// next key press.
func (m Model) statusShown() bool {
	switch {
	case m.status == "":
		return false
	case m.failure:
		return m.statusSeq != m.statusSeen
	}
	return m.busy || time.Since(m.statusAt) < statusLife
}

func (m Model) folderPath() string {
	if m.folder < 0 || m.folder >= len(m.folders) {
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

func oneLine(s string) string { return strings.Join(strings.Fields(mailbox.Clean(s)), " ") }
