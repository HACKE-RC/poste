package ui

import (
	"image"
	"strconv"
	"strings"
	"sync/atomic"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
)

// Clickable zones. Each renderer marks where it draws a target as a rectangle
// named after it, in cells relative to the block it returns. The screen places
// those blocks where it draws them, so mouse handlers hit-test the rectangles
// directly instead of redoing the layout.

type zone struct {
	id     string
	bounds image.Rectangle
	z      int
}

// zones are the clickable rectangles of one rendered block.
type zones []zone

// drawnCache holds the most recently rendered frame's zones so FilterMotion
// (which runs concurrently with View) and targetAt can hit-test without
// re-rendering the entire screen when the layout hasn't changed.
type drawnCache struct {
	snap atomic.Pointer[drawnSnapshot]
}

type drawnSnapshot struct {
	key   drawnKey
	zones zones
}

type drawnKey struct {
	width, height             int
	mode                      appMode
	setupProvider             string
	setupReturnToMail         bool
	returnAccount             string
	setupIMAPSecurity         string
	setupSMTPSecurity         string
	microsoftSetup            bool
	browserOAuthSetup         bool
	setupChoosing             bool
	setupChoice               int
	microsoftCode             bool
	microsoftExpectedEmail    string
	browserOAuthReady         bool
	browserOAuthExpectedEmail string
	hideEmailAddresses        bool
	menuKind                  menuKind
	menuCursor                int
	menuFilter                string
	menuAllKeys               bool
	menuEditingNumber         bool
	confirm                   confirmKind
	confirmChoice             int
	themePicker               bool
	themeChoice               int
	folderPicker              bool
	folderChoice              int
	searching                 bool
	searchChoicesLen          int
	spotItemsLen              int
	searchControlLines        int
	readerFullscreen          bool
	mailboxRailHidden         bool
	listWidthPref             int
	compact                   bool
	showUnread                bool
	folder                    int
	foldersLen                int
	messagesLen               int
	cursor                    int
	offset                    int
	focus                     pane
	nextBefore                uint32
	batchSelectionLen         int
	mailRangeActive           bool
	query                     string
	unreadFilter              bool
	threadOpen                bool
	threadActive              int
	threadCount               int
	threadHitRowsLen          int
	threadReading             bool
	attachmentsOpen           bool
	attachmentsFocused        bool
	attachmentsParts          int
	attachmentsReading        bool
	readerFindEditing         bool
	readerFindQuery           string
	viewportYOffset           int
	readerWide                bool
	htmlOriginal              bool
	htmlLoading               bool
	reading                   bool
	hasLetter                 bool
	letterUID                 uint32
	letterSubject             string
	letterStarred             bool
	letterHasHTML             bool
	statusSeq                 int
	statusSeen                int
	status                    string
	failure                   bool
	heldChanges               int
	outboxLen                 int
	toastsLen                 int
	peekVisible               bool
	busy                      bool
	syncing                   bool
	restoring                 bool
	dictationActive           bool
	replyQuoteNonEmpty        bool
	composeChoicesLen         int
	composeCopies             bool
	draftFilesLen             int
	composeChoice             int
	onboardStep               int
	onboardRow                int
	onboardWelcome            int
	onboardProvider           int
	onboardReturnToFinish     bool
	onboardSandboxLen         int
	onboardSandboxCur         int
	onboardSandboxFlags       int
	onboardTheme              string
}

func (m Model) drawnKey() drawnKey {
	k := drawnKey{
		width:                     m.width,
		height:                    m.height,
		mode:                      m.mode,
		setupProvider:             m.setupProvider,
		setupReturnToMail:         m.setupReturnToMail,
		returnAccount:             m.returnAccount,
		setupIMAPSecurity:         m.setupIMAPSecurity,
		setupSMTPSecurity:         m.setupSMTPSecurity,
		microsoftSetup:            m.microsoftSetup,
		browserOAuthSetup:         m.browserOAuthSetup,
		setupChoosing:             m.setupChoosing,
		setupChoice:               m.setupChoice,
		microsoftCode:             m.microsoftLogin != nil,
		microsoftExpectedEmail:    m.privateText(m.microsoftExpectedEmail),
		browserOAuthReady:         m.browserOAuthLogin != nil,
		browserOAuthExpectedEmail: m.privateText(m.browserOAuthExpectedEmail),
		hideEmailAddresses:        m.prefs.HideEmailAddresses,
		menuKind:                  m.menu.kind,
		menuCursor:                m.menu.cursor,
		menuFilter:                m.menu.filter.Value(),
		menuAllKeys:               m.menu.allKeys,
		menuEditingNumber:         m.menu.editingNumber,
		confirm:                   m.confirm,
		confirmChoice:             m.confirmChoice,
		themePicker:               m.themePicker,
		themeChoice:               m.themeChoice,
		folderPicker:              m.folderPicker,
		folderChoice:              m.folderChoice,
		searching:                 m.searching,
		searchChoicesLen:          len(m.searchChoices),
		spotItemsLen:              len(m.spot.page.Messages),
		searchControlLines:        len(m.searchControlLines()),
		readerFullscreen:          m.readerFullscreen,
		mailboxRailHidden:         m.mailboxRailHidden,
		listWidthPref:             m.prefs.ListWidth,
		compact:                   m.prefs.Compact,
		showUnread:                m.prefs.ShowUnreadCounts,
		folder:                    m.folder,
		foldersLen:                len(m.folders),
		messagesLen:               len(m.messages),
		cursor:                    m.cursor,
		offset:                    m.offset,
		focus:                     m.focus,
		nextBefore:                m.nextBefore,
		batchSelectionLen:         len(m.batchSelection),
		mailRangeActive:           m.mailRange.active,
		query:                     m.query,
		unreadFilter:              m.unreadFilter,
		threadOpen:                m.thread.open,
		threadActive:              m.thread.active,
		threadCount:               len(m.thread.entries),
		threadHitRowsLen:          len(m.thread.hitRows),
		threadReading:             m.thread.reading,
		attachmentsOpen:           m.attachments.open,
		attachmentsFocused:        m.attachments.focused,
		attachmentsParts:          len(m.attachments.parts),
		attachmentsReading:        m.attachments.reading,
		readerFindEditing:         m.readerFind.editing,
		readerFindQuery:           m.readerFind.query,
		viewportYOffset:           m.viewport.YOffset(),
		readerWide:                m.readerWide,
		htmlOriginal:              m.html.original,
		htmlLoading:               m.html.loading,
		reading:                   m.reading,
		statusSeq:                 m.statusSeq,
		statusSeen:                m.statusSeen,
		status:                    m.status,
		failure:                   m.failure,
		heldChanges:               m.heldChanges,
		outboxLen:                 len(m.outbox),
		toastsLen:                 len(m.toasts),
		peekVisible:               m.peek.shown,
		busy:                      m.busy,
		syncing:                   m.syncing,
		restoring:                 m.restoring,
		dictationActive:           m.dictation != nil || m.spaceHold != nil,
		composeCopies:             m.composeCopiesShown(),
		draftFilesLen:             len(m.draftFiles),
		replyQuoteNonEmpty:        m.replyQuote != "",
		composeChoicesLen:         len(m.composeChoices),
		composeChoice:             m.composeChoice,
		onboardStep:               m.onboarding.step,
		onboardRow:                m.onboarding.row,
		onboardWelcome:            m.onboarding.welcomeChoice,
		onboardProvider:           m.onboarding.providerRow,
		onboardReturnToFinish:     m.onboarding.returnToFinish,
		onboardSandboxLen:         len(m.onboardingVisibleSandbox()),
		onboardSandboxCur:         m.onboarding.sandboxCursor,
		onboardTheme:              themeStyles().theme.ID,
	}
	if m.onboarding.triedMove {
		k.onboardSandboxFlags |= 1
	}
	if m.onboarding.triedStar {
		k.onboardSandboxFlags |= 2
	}
	if m.onboarding.triedRead {
		k.onboardSandboxFlags |= 8
	}
	if m.onboarding.triedArchive {
		k.onboardSandboxFlags |= 4
	}
	if l := m.visibleLetter(); l != nil {
		k.hasLetter = true
		k.letterUID = l.UID
		k.letterSubject = l.Subject
		k.letterStarred = l.Starred
		k.letterHasHTML = l.HTML != ""
	}
	return k
}

// Stacking: a pane holds its rows, a row may hold buttons, and a popup covers
// the screen.
const (
	zPane = iota
	zRow
	zButton
	zPopup
	zPopupRow
)

// add marks w×h cells at (x, y) as the target id. A zone with no cells is
// left out.
func (zs *zones) add(id string, x, y, w, h, z int) {
	if w <= 0 || h <= 0 {
		return
	}
	*zs = append(*zs, zone{id: id, bounds: image.Rect(x, y, x+w, y+h), z: z})
}

// place moves a block's zones by (x, y) and adds them to zs.
func (zs *zones) place(x, y int, block zones) {
	if len(block) == 0 {
		return
	}
	pt := image.Pt(x, y)
	for _, z := range block {
		*zs = append(*zs, zone{id: z.id, bounds: z.bounds.Add(pt), z: z.z})
	}
}

// zone records a target of the block being drawn, in the block's own cells.
func (m Model) zone(id string, x, y, w, h, z int) {
	if m.hits != nil {
		m.hits.add(id, x, y, w, h, z)
	}
}

// placeZones records a nested block's zones, drawn at (x, y) in this block.
func (m Model) placeZones(x, y int, block zones) {
	if m.hits != nil {
		m.hits.place(x, y, block)
	}
}

// collect draws a block and returns the zones it recorded.
func (m Model) collect(draw func(Model) string) (string, zones) {
	var block zones
	m.hits = &block
	text := draw(m)
	return text, block
}

// cursorZone records where the terminal cursor goes: c is a focused input's
// cursor, relative to the input drawn at (x, y) in this block. Unfocused
// inputs have no cursor.
func (m Model) cursorZone(c *tea.Cursor, x, y int) {
	if m.hits != nil {
		m.hits.cursor(c, x, y)
	}
}

func (zs *zones) cursor(c *tea.Cursor, x, y int) {
	if c != nil {
		zs.add("cursor", x+c.X, y+c.Y, 1, 1, zPane)
	}
}

// terminalCursor is the terminal's own cursor, where the focused input put
// its zone. In the Vim composer its shape shows the mode, as in Neovim: a
// steady block in Normal and Visual, an underline while r waits for the
// replacement, and a bar in Insert, like every other text field.
func (m Model) terminalCursor(all zones) *tea.Cursor {
	for _, z := range all {
		if z.id != "cursor" {
			continue
		}
		c := tea.NewCursor(z.bounds.Min.X, z.bounds.Min.Y)
		c.Color, c.Shape, c.Blink = themeStyles().paper, tea.CursorBar, true
		if m.mode == modeCompose && m.prefs.VimBindings && m.menu.kind == menuNone {
			switch {
			case m.vim.pending == "r":
				c.Shape, c.Blink = tea.CursorUnderline, false
			case m.vim.normal || m.vim.visual != "":
				c.Shape, c.Blink = tea.CursorBlock, false
			}
		}
		return c
	}
	return nil
}

// target is what a mouse event landed on: the topmost zone, and the pane
// under it for scrolling and focus.
type target struct {
	kind   string // the zone's name, such as "message" or "key"
	index  int    // the item a numbered zone names, such as a message's row
	value  string // the text after the colon, such as a key hint's key
	pane   string // the pane under the point, such as "list"
	bounds image.Rectangle
}

// targetAt hit-tests the screen as the current state draws it, reusing the
// last rendered frame's zones whenever the layout state has not changed.
func (m Model) targetAt(x, y int) target {
	if m.drawn != nil {
		if snap := m.drawn.snap.Load(); snap != nil && snap.key == m.drawnKey() {
			return snap.zones.hit(x, y)
		}
	}
	_, all := m.screen()
	return all.hit(x, y)
}

func (all zones) hit(x, y int) target {
	var t target
	bestIdx, bestZ := -1, -1
	paneIdx, paneZ := -1, -1
	for i := range all {
		z := &all[i]
		if x < z.bounds.Min.X || x >= z.bounds.Max.X || y < z.bounds.Min.Y || y >= z.bounds.Max.Y {
			continue
		}
		if z.id == "cursor" {
			continue
		}
		if bestIdx < 0 || z.z >= bestZ {
			bestIdx, bestZ = i, z.z
		}
		if strings.HasPrefix(z.id, "pane:") && (paneIdx < 0 || z.z >= paneZ) {
			paneIdx, paneZ = i, z.z
		}
	}
	if bestIdx >= 0 {
		z := all[bestIdx]
		t.kind, t.value, _ = strings.Cut(z.id, ":")
		t.index, _ = strconv.Atoi(t.value)
		t.bounds = z.bounds
	}
	if paneIdx >= 0 {
		t.pane = strings.TrimPrefix(all[paneIdx].id, "pane:")
	}
	return t
}

// hintKey is the key press a footer hint names, such as "^K" or "e". Hints
// that describe a gesture or a pair of keys, such as "drag" or "j/k", are not
// buttons.
func hintKey(hint string) (tea.KeyPressMsg, bool) {
	switch hint {
	case "Esc":
		return tea.KeyPressMsg{Code: tea.KeyEscape}, true
	case "Space":
		return tea.KeyPressMsg{Code: tea.KeySpace, Text: " "}, true
	case "Enter":
		return tea.KeyPressMsg{Code: tea.KeyEnter}, true
	case "Tab":
		return tea.KeyPressMsg{Code: tea.KeyTab}, true
	}
	if letter, ok := strings.CutPrefix(hint, "^"); ok && len(letter) == 1 {
		return tea.KeyPressMsg{Code: rune(strings.ToLower(letter)[0]), Mod: tea.ModCtrl}, true
	}
	if utf8.RuneCountInString(hint) == 1 {
		return textKey(hint), true
	}
	return tea.KeyPressMsg{}, false
}
