package ui

import (
	"context"
	"fmt"
	"html"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/hacke-rc/poste/internal/mailbox"
	"github.com/hacke-rc/poste/internal/terminaltext"
)

// A search result's third line explains why the provider matched it. Gmail
// searches parts Poste never shows (image descriptions, link targets,
// attachment names), so a row whose visible text lacks the term would
// otherwise look irrelevant.
type searchExcerpt struct {
	done, downloadOK bool
	found            bool
	where            string // "", "image", "title", "link" or "attachment"
	// before and after surround the first hit; rendering trims before so the
	// hit stays visible in a narrow list.
	before, hit, after string
}

type searchExcerptResult struct {
	batch     *searchExcerptBatch
	rows      []searchExcerptAnswer
	abandoned bool
}

type searchExcerptAnswer struct {
	key     string
	excerpt searchExcerpt
}

type searchExcerptTarget struct {
	key     string
	message mailbox.Message
}

type searchExcerptBatch struct {
	ctx     context.Context
	targets []searchExcerptTarget
}

type searchExcerptState struct {
	query           string
	view            mailView
	rows            map[string]searchExcerpt
	provisionalMiss map[string]bool
	pending         *searchExcerptBatch
}

// Keep speculative work shorter than a reader interaction. ReadMany retains
// the provider's byte bounds and leaves its normal foreground concurrency free.
const searchExcerptBatchSize = 3

var (
	htmlTag       = regexp.MustCompile(`(?s)<(script|style)\b.*?</(script|style)>|<[^>]*>`)
	htmlAttribute = regexp.MustCompile(`(?i)\b(alt|title|href)\s*=\s*(?:"([^"]*)"|'([^']*)')`)
)

func (m Model) searchExcerptsActive() bool {
	h := searchHighlightsFor(m.query)
	return h != nil && h.body != nil
}

func (m Model) searchExcerptKey(msg mailbox.Message) string {
	account, folder := m.email, m.folderPath()
	if msg.Source != nil {
		account, folder, msg = msg.Source.Account, msg.Source.Folder, msg.Source.Message
	}
	return fmt.Sprintf("%s\x00%s\x00%d\x00%d\x00%s\x00%s\x00%t", account, folder, msg.Validity, msg.UID, msg.RemoteID, msg.GmailID, msg.IsDraft)
}

func (m *Model) stopSearchExcerptBatch() {
	m.excerptRead.stop()
	m.searchExcerpts.pending = nil
}

// requestSearchExcerpts reevaluates the viewport after every interaction, not
// after draining a page-long queue. The selection gets its own read first;
// subsequent batches contain only rows the list actually displays.
func (m *Model) requestSearchExcerpts() tea.Cmd {
	if !m.searchExcerptsActive() || m.service == nil || m.mode != modeMail {
		m.stopSearchExcerptBatch()
		if !m.searchExcerptsActive() && len(m.searchExcerpts.rows) > 0 {
			m.searchExcerpts = searchExcerptState{}
		}
		return nil
	}
	view := m.mailView()
	if m.searchExcerpts.query != m.query || m.searchExcerpts.view != view || m.searchExcerpts.rows == nil {
		m.stopSearchExcerptBatch()
		m.searchExcerpts = searchExcerptState{query: m.query, view: view, rows: make(map[string]searchExcerpt)}
	}
	capacity := m.listCapacity()
	start := max(0, min(m.offset, max(0, len(m.messages)-capacity)))
	end := min(len(m.messages), start+capacity)
	var visible [pageSize + 1]searchExcerptTarget
	targets := visible[:0]
	selected, haveSelected := m.selected()
	if haveSelected {
		targets = append(targets, searchExcerptTarget{m.searchExcerptKey(selected), selected})
	}
	for i := start; i < end; i++ {
		if i == m.cursor {
			continue
		}
		key := m.searchExcerptKey(m.messages[i])
		duplicate := false
		for _, target := range targets {
			if target.key == key {
				duplicate = true
				break
			}
		}
		if !duplicate {
			targets = append(targets, searchExcerptTarget{key, m.messages[i]})
		}
	}
	provisional := m.localSearchPreviewVisible()
	if pending := m.searchExcerpts.pending; pending != nil {
		allVisible, selectedPending := true, false
		for _, queued := range pending.targets {
			visible := false
			for _, target := range targets {
				if target.key == queued.key {
					visible = true
					if haveSelected && target.key == targets[0].key {
						selectedPending = true
					}
					break
				}
			}
			allVisible = allVisible && visible
		}
		selectedMissing := haveSelected && !m.searchExcerpts.rows[targets[0].key].done
		if pending.ctx.Err() == nil && !provisional && allVisible && (!selectedMissing || selectedPending) {
			return nil
		}
		// A newly selected row must not wait behind an obsolete batch. Only
		// this speculative caller leaves; normal cache readers stay attached.
		m.stopSearchExcerptBatch()
	}
	pattern := searchHighlightsFor(m.query).body
	if !provisional && len(m.searchExcerpts.provisionalMiss) > 0 {
		m.searchExcerpts.provisionalMiss = nil
	}
	for _, target := range targets {
		if m.searchExcerpts.rows[target.key].done || m.demo {
			continue
		}
		if provisional && m.searchExcerpts.provisionalMiss[target.key] {
			continue
		}
		// cachedLetter never connects an account. Skip its demo-only Read
		// shortcut here: provisional results must remain strictly local.
		if letter, ok := m.cachedLetter(target.message); ok {
			excerpt := findSearchExcerpt(letter, pattern)
			excerpt.done, excerpt.downloadOK = true, true
			m.searchExcerpts.rows[target.key] = excerpt
		} else if provisional {
			if m.searchExcerpts.provisionalMiss == nil {
				m.searchExcerpts.provisionalMiss = make(map[string]bool)
			}
			m.searchExcerpts.provisionalMiss[target.key] = true
		}
	}
	if provisional {
		return nil
	}
	selectedMissing := haveSelected && !m.searchExcerpts.rows[targets[0].key].done
	limit := searchExcerptBatchSize
	if selectedMissing {
		limit = 1
	}
	waiting := targets[:0]
	for _, target := range targets {
		if !m.searchExcerpts.rows[target.key].done {
			waiting = append(waiting, target)
			if len(waiting) == limit {
				break
			}
		}
	}
	if len(waiting) == 0 {
		return nil
	}
	batch := &searchExcerptBatch{
		ctx:     m.excerptRead.begin(view),
		targets: append([]searchExcerptTarget(nil), waiting...),
	}
	m.searchExcerpts.pending = batch
	service, folder := m.service, m.folderPath()
	return func() tea.Msg {
		result := searchExcerptResult{batch: batch}
		if batch.ctx.Err() != nil {
			result.abandoned = true
			return result
		}
		var reads []mailbox.ReadResult
		if selectedMissing {
			// A foreground reader can join this cache-owned single read
			// without losing it if the snippet caller is later canceled.
			letter, err := service.Read(batch.ctx, folder, batch.targets[0].message)
			reads = []mailbox.ReadResult{{Letter: letter, Err: err}}
		} else {
			messages := make([]mailbox.Message, len(batch.targets))
			for i, target := range batch.targets {
				messages[i] = target.message
			}
			reads = mailbox.ReadMany(batch.ctx, service, folder, messages)
		}
		if batch.ctx.Err() != nil {
			result.abandoned = true
			return result
		}
		result.rows = make([]searchExcerptAnswer, len(reads))
		for i, read := range reads {
			excerpt := searchExcerpt{done: true}
			if read.Err == nil {
				excerpt = findSearchExcerpt(read.Letter, pattern)
				excerpt.done, excerpt.downloadOK = true, true
			}
			result.rows[i] = searchExcerptAnswer{batch.targets[i].key, excerpt}
		}
		return result
	}
}

func (m *Model) acceptSearchExcerpt(v searchExcerptResult) {
	if v.batch == nil || m.searchExcerpts.pending != v.batch {
		return
	}
	m.searchExcerpts.pending = nil
	if v.abandoned || v.batch.ctx.Err() != nil || m.searchExcerpts.query != m.query || m.searchExcerpts.view != m.mailView() || m.mode != modeMail {
		return
	}
	for _, row := range v.rows {
		m.searchExcerpts.rows[row.key] = row.excerpt
	}
}

// findSearchExcerpt looks where a reader would: the text body first, then
// the HTML's visible text, then the hidden parts Gmail also indexes.
func findSearchExcerpt(letter mailbox.Letter, pattern *regexp.Regexp) searchExcerpt {
	if excerpt, ok := excerptAround(letter.Body, pattern); ok {
		return excerpt
	}
	if letter.HTML != "" {
		if excerpt, ok := excerptAround(mailbox.Clean(html.UnescapeString(htmlTag.ReplaceAllString(letter.HTML, " "))), pattern); ok {
			return excerpt
		}
		labels := map[string]string{"alt": "image", "title": "title", "href": "link"}
		attributes := htmlAttribute.FindAllStringSubmatch(letter.HTML, -1)
		for _, want := range []string{"alt", "title", "href"} {
			for _, attr := range attributes {
				if strings.ToLower(attr[1]) != want {
					continue
				}
				if excerpt, ok := excerptAround(mailbox.Clean(html.UnescapeString(attr[2]+attr[3])), pattern); ok {
					excerpt.where = labels[want]
					return excerpt
				}
			}
		}
	}
	for _, attachment := range letter.Attachments {
		if excerpt, ok := excerptAround(attachment.Name, pattern); ok {
			excerpt.where = "attachment"
			return excerpt
		}
	}
	return searchExcerpt{}
}

// excerptAround finds the first hit and keeps some context on each side,
// collapsed onto one line. Trimmed ends carry an ellipsis.
func excerptAround(text string, pattern *regexp.Regexp) (searchExcerpt, bool) {
	text = mailbox.Clean(text)
	loc := pattern.FindStringIndex(text)
	if loc == nil {
		return searchExcerpt{}, false
	}
	const beforeRunes, afterRunes = 40, 80
	beforeStart := loc[0]
	count := 0
	for beforeStart > 0 && count < beforeRunes {
		_, size := utf8.DecodeLastRuneInString(text[:beforeStart])
		beforeStart -= size
		count++
	}
	lead := ""
	if beforeStart > 0 {
		lead = "…"
	}
	afterEnd := loc[1]
	count = 0
	for afterEnd < len(text) && count < afterRunes {
		_, size := utf8.DecodeRuneInString(text[afterEnd:])
		afterEnd += size
		count++
	}
	tail := ""
	if afterEnd < len(text) {
		tail = "…"
	}
	return searchExcerpt{
		found:  true,
		before: lead + collapseSpace(text[beforeStart:loc[0]]),
		hit:    collapseSpace(text[loc[0]:loc[1]]),
		after:  collapseSpace(text[loc[1]:afterEnd]) + tail,
	}, true
}

// collapseSpace folds whitespace runs into single spaces, keeping one at
// either edge so words on both sides of the hit stay separated.
func collapseSpace(s string) string {
	out := strings.Join(strings.Fields(s), " ")
	if out == "" {
		if s != "" {
			return " "
		}
		return ""
	}
	if strings.TrimLeftFunc(s, unicode.IsSpace) != s {
		out = " " + out
	}
	if strings.TrimRightFunc(s, unicode.IsSpace) != s {
		out += " "
	}
	return out
}

func (m Model) searchExcerptRow(msg mailbox.Message, width int, base, quiet func(string) string) string {
	excerpt, requested := m.searchExcerpts.rows[m.searchExcerptKey(msg)]
	if !excerpt.found {
		// A highlighted header already explains this row. Do not imply a
		// hidden-content match just because the body has no matching text.
		h := searchHighlightsFor(m.query)
		if h != nil && (h.subject != nil && h.subject.MatchString(msg.Subject) || h.sender != nil && (h.sender.MatchString(msg.From) || h.sender.MatchString(msg.Address))) {
			return ""
		}
	}
	switch {
	case m.localSearchPreviewVisible() && (m.searchExcerpts.query != m.query || !requested || !excerpt.done):
		return quiet("match not cached · waiting for live results")
	case m.searchExcerpts.query != m.query || !requested || !excerpt.done:
		return quiet("finding the match…")
	case !excerpt.downloadOK:
		return quiet("not downloaded · open to see the match")
	case !excerpt.found:
		return quiet("matched in a part Poste doesn't show")
	}
	label := ""
	if excerpt.where != "" {
		label = excerpt.where + ": "
	}
	text := m.searchExcerptText(excerpt, max(1, width-terminaltext.Width(label)))
	return quiet(label) + highlightSearch(base(text), searchHighlightsFor(m.query).body)
}

// Keep the hit visible in both list excerpts and the reader note.
func (m Model) searchExcerptText(excerpt searchExcerpt, width int) string {
	// Leading context gets at most half the room left after the hit, cut at
	// a word boundary, so the hit and what follows it stay visible.
	before := excerpt.before
	if keep := max(0, (width-terminaltext.Width(excerpt.hit))/2); len([]rune(before)) > keep {
		tail := []rune(before)
		tail = tail[len(tail)-keep:]
		if i := strings.IndexByte(string(tail), ' '); i >= 0 {
			before = "…" + string(tail)[i+1:]
		} else {
			before = "…"
		}
		if keep == 0 {
			before = ""
		}
	}
	return m.clip(strings.TrimLeft(before, " ")+excerpt.hit+excerpt.after, width)
}

// The note uses the reader's existing spacer, not the message body: scrolling,
// selection, copying and link coordinates keep referring to the original mail.
func (m Model) readerSearchMatchNote(width int) string {
	letter := m.visibleLetter()
	if letter == nil || width <= 0 || m.query == "" || m.searchExcerpts.query != m.query {
		return ""
	}
	excerpt := m.searchExcerpts.rows[m.searchExcerptKey(letter.Message)]
	if !excerpt.done || !excerpt.downloadOK || !excerpt.found {
		return ""
	}
	highlights := searchHighlightsFor(m.query)
	if highlights == nil || highlights.body == nil {
		return ""
	}
	label, compact := "Search match: ", "Match: "
	switch excerpt.where {
	case "image":
		label, compact = "Matched in image description: ", "Image match: "
	case "title":
		label, compact = "Matched in HTML title: ", "Title match: "
	case "link":
		label, compact = "Matched in link target: ", "Link match: "
	case "attachment":
		label, compact = "Matched in attachment name: ", "File match: "
	}
	if terminaltext.Width(label)+terminaltext.Width(excerpt.hit)+4 > width {
		label = compact
	}
	if terminaltext.Width(label)+terminaltext.Width(excerpt.hit) > width {
		label = ""
	}
	text := m.searchExcerptText(excerpt, width-terminaltext.Width(label))
	p := themeStyles()
	return p.quiet.Render(label) + highlightSearch(p.normal.Render(text), highlights.body)
}
