package ui

import (
	"fmt"
	"html"
	"regexp"
	"strings"
	"unicode"

	tea "github.com/charmbracelet/bubbletea"
	"poste/internal/mailbox"
	"poste/internal/terminaltext"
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
	query, key string
	excerpt    searchExcerpt
	// abandoned marks a read given up because its results left the screen. It
	// says nothing about the message, which is asked for again when needed.
	abandoned bool
}

type searchExcerptState struct {
	query   string
	rows    map[string]searchExcerpt
	pending string
}

var (
	htmlTag       = regexp.MustCompile(`(?s)<(script|style)\b.*?</(script|style)>|<[^>]*>`)
	htmlAttribute = regexp.MustCompile(`(?i)\b(alt|title|href)\s*=\s*(?:"([^"]*)"|'([^']*)')`)
)

func (m Model) searchExcerptsActive() bool {
	h := searchHighlightsFor(m.query)
	return h != nil && h.body != nil
}

func (m Model) searchExcerptKey(msg mailbox.Message) string {
	source := ""
	if msg.Source != nil {
		source = msg.Source.Account
	}
	return fmt.Sprintf("%s\x00%s\x00%s\x00%d\x00%d\x00%s", m.email, source, m.folderPath(), msg.Validity, msg.UID, msg.RemoteID)
}

// requestSearchExcerpts starts the next missing excerpt. Its completion starts
// the next read through Update, keeping each command account-scoped without
// hiding Bubble Tea's internal sequence message inside a scoped response.
func (m *Model) requestSearchExcerpts() tea.Cmd {
	if !m.searchExcerptsActive() || m.service == nil {
		return nil
	}
	if m.searchExcerpts.query != m.query || m.searchExcerpts.rows == nil {
		m.searchExcerpts = searchExcerptState{query: m.query, rows: make(map[string]searchExcerpt)}
	}
	if m.searchExcerpts.pending != "" {
		return nil
	}
	pattern := searchHighlightsFor(m.query).body
	service, folder, query := m.service, m.folderPath(), m.query
	for _, msg := range m.messages {
		key := m.searchExcerptKey(msg)
		if _, requested := m.searchExcerpts.rows[key]; requested {
			continue
		}
		m.searchExcerpts.rows[key] = searchExcerpt{}
		m.searchExcerpts.pending = key
		ctx := m.excerptRead.during(m.mailView())
		return func() tea.Msg {
			letter, err := service.Read(ctx, folder, msg)
			if ctx.Err() != nil {
				return searchExcerptResult{query: query, key: key, abandoned: true}
			}
			if err != nil {
				return searchExcerptResult{query: query, key: key, excerpt: searchExcerpt{done: true}}
			}
			excerpt := findSearchExcerpt(letter, pattern)
			excerpt.done, excerpt.downloadOK = true, true
			return searchExcerptResult{query: query, key: key, excerpt: excerpt}
		}
	}
	return nil
}

func (m *Model) acceptSearchExcerpt(v searchExcerptResult) {
	if m.searchExcerpts.query != v.query || m.searchExcerpts.pending != v.key || m.searchExcerpts.rows == nil {
		return
	}
	// Release a completed read even if the user cleared the search meanwhile.
	// Only the current results can schedule more work or display this excerpt.
	m.searchExcerpts.pending = ""
	if v.abandoned {
		delete(m.searchExcerpts.rows, v.key)
		return
	}
	m.searchExcerpts.rows[v.key] = v.excerpt
}

// findSearchExcerpt looks where a reader would: the text body first, then
// the HTML's visible text, then the hidden parts Gmail also indexes.
func findSearchExcerpt(letter mailbox.Letter, pattern *regexp.Regexp) searchExcerpt {
	if excerpt, ok := excerptAround(letter.Body, pattern); ok {
		return excerpt
	}
	if letter.HTML != "" {
		if excerpt, ok := excerptAround(html.UnescapeString(htmlTag.ReplaceAllString(letter.HTML, " ")), pattern); ok {
			return excerpt
		}
		labels := map[string]string{"alt": "image", "title": "title", "href": "link"}
		attributes := htmlAttribute.FindAllStringSubmatch(letter.HTML, -1)
		for _, want := range []string{"alt", "title", "href"} {
			for _, attr := range attributes {
				if strings.ToLower(attr[1]) != want {
					continue
				}
				if excerpt, ok := excerptAround(html.UnescapeString(attr[2]+attr[3]), pattern); ok {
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
	loc := pattern.FindStringIndex(text)
	if loc == nil {
		return searchExcerpt{}, false
	}
	const beforeRunes, afterRunes = 40, 80
	before, after := []rune(text[:loc[0]]), []rune(text[loc[1]:])
	lead, tail := "", ""
	if len(before) > beforeRunes {
		before, lead = before[len(before)-beforeRunes:], "…"
	}
	if len(after) > afterRunes {
		after, tail = after[:afterRunes], "…"
	}
	return searchExcerpt{
		found:  true,
		before: lead + collapseSpace(string(before)),
		hit:    collapseSpace(text[loc[0]:loc[1]]),
		after:  collapseSpace(string(after)) + tail,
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
	switch {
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
