package ui

import (
	"regexp"
	"sort"
	"strings"
	"sync/atomic"
	"unicode"

	"github.com/charmbracelet/lipgloss"
	"poste/internal/terminaltext"
)

// searchHighlights holds the patterns that mark an applied mailbox query in
// the places each term can match: free text anywhere, from: in senders,
// subject: in subjects and body: in message bodies. Negated terms, boolean
// keywords and filters such as is:, has:, label: or dates are never shown.
type searchHighlights struct {
	query                 string
	sender, subject, body *regexp.Regexp
}

// Rendering runs every frame, so reuse the patterns for the applied query.
var searchHighlightCache atomic.Pointer[searchHighlights]

func searchHighlightsFor(query string) *searchHighlights {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil
	}
	if cached := searchHighlightCache.Load(); cached != nil && cached.query == query {
		return cached
	}
	var text, sender, subject, body []string
	for _, token := range searchHighlightTokens(query) {
		if strings.HasPrefix(token, "-") || token == "OR" || token == "AND" || token == "NOT" || strings.HasPrefix(token, "AROUND") {
			continue
		}
		field, value, hasField := strings.Cut(strings.TrimPrefix(token, "+"), ":")
		if !hasField {
			field, value = "", field
		}
		value = strings.Trim(value, `"`)
		if strings.TrimSpace(value) == "" {
			continue
		}
		switch strings.ToLower(field) {
		case "":
			text = append(text, value)
		case "from":
			sender = append(sender, value)
		case "subject":
			subject = append(subject, value)
		case "body":
			body = append(body, value)
		}
	}
	h := &searchHighlights{
		query:   query,
		sender:  searchHighlightPattern(text, sender),
		subject: searchHighlightPattern(text, subject),
		body:    searchHighlightPattern(text, body),
	}
	searchHighlightCache.Store(h)
	return h
}

// Split like the provider syntax: whitespace and grouping separate tokens,
// while quoted phrases (including field:"two words") stay whole.
func searchHighlightTokens(query string) []string {
	var tokens []string
	var word strings.Builder
	quoted := false
	flush := func() {
		if word.Len() > 0 {
			tokens = append(tokens, word.String())
			word.Reset()
		}
	}
	for _, r := range query {
		switch {
		case r == '"':
			quoted = !quoted
			word.WriteRune(r)
		case !quoted && (unicode.IsSpace(r) || strings.ContainsRune("(){}", r)):
			flush()
		default:
			word.WriteRune(r)
		}
	}
	flush()
	return tokens
}
func searchHighlightPattern(shared, specific []string) *regexp.Regexp {
	terms := append(append([]string(nil), shared...), specific...)
	if len(terms) == 0 {
		return nil
	}
	// Longest first so a phrase wins over a word it contains.
	sort.SliceStable(terms, func(i, j int) bool { return len(terms[i]) > len(terms[j]) })
	quoted := make([]string, len(terms))
	for i, term := range terms {
		quoted[i] = regexp.QuoteMeta(term)
	}
	return regexp.MustCompile("(?i)" + strings.Join(quoted, "|"))
}

func searchHitStyle() lipgloss.Style {
	p := themeStyles()
	return lipgloss.NewStyle().Background(p.brass).Foreground(p.ink).Bold(true)
}

// highlightSearch marks every match in an already styled row. Matching runs
// on visible text and cuts by terminal cells, so existing styles, links and
// shaped scripts outside a hit are preserved.
func highlightSearch(row string, pattern *regexp.Regexp) string {
	if pattern == nil || row == "" {
		return row
	}
	locs := pattern.FindAllStringIndex(terminaltext.Plain(row), -1)
	if len(locs) == 0 {
		return row
	}
	hit := searchHitStyle()
	var out strings.Builder
	cursor := 0
	for _, loc := range locs {
		start, end := readerFindCells(row, loc[0], loc[1])
		if end <= start || start < cursor {
			continue
		}
		out.WriteString(cutCells(row, cursor, start))
		out.WriteString(hit.Render(readerFindText(cutCells(row, start, end))))
		cursor = end
	}
	out.WriteString(cutCells(row, cursor, terminaltext.Width(row)))
	return out.String()
}

// highlightSearchLines applies highlightSearch to each line of a block.
func highlightSearchLines(block string, pattern *regexp.Regexp) string {
	if pattern == nil {
		return block
	}
	lines := strings.Split(block, "\n")
	for i, line := range lines {
		lines[i] = highlightSearch(line, pattern)
	}
	return strings.Join(lines, "\n")
}
