package ui

import (
	"github.com/hacke-rc/poste/internal/mailbox"
	"net/mail"
	"strconv"
	"strings"
	"unicode"
)

type searchCompletion struct{ value, description string }

var searchOperators = []searchCompletion{
	{"is:unread", "Unread messages"}, {"is:starred", "Starred messages"},
	{"has:attachment", "With attachments"}, {"from:", "Sender address"},
	{"to:", "Recipient address"}, {"subject:", "Subject contains"},
	{"label:", "Gmail label"}, {"in:", "Mailbox"},
	{"is:read", "Read messages"}, {"is:important", "Important messages"},
	{"is:muted", "Muted conversations"},
	{"cc:", "Copied recipient"}, {"bcc:", "Blind copied recipient"},
	{"filename:", "Attachment name or extension"},
	{"after:", "After YYYY/MM/DD"}, {"before:", "Before YYYY/MM/DD"},
	{"newer_than:", "Age: 7d, 1m, 1y"}, {"older_than:", "Age: 7d, 1m, 1y"},
	{"larger:", "Size, e.g. 10M"}, {"smaller:", "Size, e.g. 1M"},
	{"category:", "Gmail category"}, {"list:", "Mailing list address"},
	{"deliveredto:", "Delivery address"},
}

// Only separators are shared with highlighting; completion also tracks escaped
// quotes and rune offsets so it can replace the token under the cursor.
func searchTokenSeparator(r rune) bool {
	return unicode.IsSpace(r) || strings.ContainsRune("(){}", r)
}

// Work in rune offsets, matching textinput's cursor. Quoted label names and
// surrounding boolean groups remain intact when replacing a single token.
func searchToken(value string, cursor int) (start, end int, prefix string) {
	runes := []rune(value)
	cursor = max(0, min(cursor, len(runes)))
	start = 0
	quoted, escaped := false, false
	for i, r := range runes {
		boundary := !quoted && searchTokenSeparator(r)
		if boundary {
			if i >= cursor {
				return start, i, string(runes[start:cursor])
			}
			start = i + 1
		}
		if escaped {
			escaped = false
			continue
		}
		if r == '\\' && quoted {
			escaped = true
			continue
		}
		if r == '"' {
			quoted = !quoted
		}
	}
	return start, len(runes), string(runes[start:cursor])
}

func (m *Model) refreshSearchCompletions() {
	m.searchChoices = nil
	m.searchChoice = 0
	m.searchChoiceMoved = false
	if !m.searching {
		return
	}
	whole := strings.ToLower(strings.TrimSpace(m.search.Value()))
	for _, query := range m.recentSearches {
		if strings.Contains(strings.ToLower(query), whole) && query != m.search.Value() {
			m.searchChoices = append(m.searchChoices, searchCompletion{query, "Recent search"})
		}
	}
	_, _, prefix := searchToken(m.search.Value(), m.search.Position())
	negative := strings.HasPrefix(prefix, "-")
	prefix = strings.TrimPrefix(strings.ToLower(prefix), "-")
	candidates := append([]searchCompletion(nil), searchOperators...)
	if !m.hasLabels() && !m.isMicrosoft() {
		// What plainSearchCriteria understands on any IMAP server.
		candidates = []searchCompletion{{"from:", "Sender contains"}, {"to:", "Recipient contains"}, {"cc:", "Copied recipient"}, {"subject:", "Subject contains"}, {"is:unread", "Unread messages"}, {"is:read", "Read messages"}, {"is:starred", "Starred messages"}}
	}
	if m.isMicrosoft() {
		candidates = []searchCompletion{{"from:", "Sender address"}, {"to:", "Recipient address"}, {"subject:", "Subject contains"}, {"has:attachment", "With attachments"}, {"is:unread", "Unread messages (use alone)"}, {"is:read", "Read messages (use alone)"}, {"is:starred", "Starred messages (use alone)"}, {"received:", "Outlook received date"}, {"body:", "Body contains"}, {"cc:", "Copied recipient"}, {"bcc:", "Blind copied recipient"}}
	}
	op, value, hasColon := strings.Cut(prefix, ":")
	if hasColon {
		add := func(v, detail string) { candidates = append(candidates, searchCompletion{op + ":" + v, detail}) }
		switch op {
		case "in":
			if !m.hasLabels() && !m.isMicrosoft() {
				break
			}
			for _, v := range []string{"inbox", "sent", "drafts", "archive", "spam", "trash", "anywhere", "snoozed"} {
				add(v, "Mailbox")
			}
		case "has":
			if !m.hasLabels() {
				break
			}
			for _, v := range []string{"drive", "document", "spreadsheet", "presentation", "youtube", "userlabels", "nouserlabels"} {
				add(v, "Has "+v)
			}
		case "category":
			if !m.hasLabels() && !m.isMicrosoft() {
				break
			}
			for _, v := range []string{"primary", "social", "promotions", "updates", "forums", "reservations", "purchases"} {
				add(v, "Category")
			}
		case "label":
			for _, f := range m.folders {
				if f.Role != mailbox.FolderLabel {
					continue
				}
				name := f.Path
				if strings.ContainsAny(name, " \t\"\\(){}") {
					name = strconv.Quote(name)
				}
				// Match a space-containing label even before the opening quote is typed.
				if strings.HasPrefix(strings.ToLower(f.Path), strings.TrimPrefix(value, "\"")) {
					candidates = append(candidates, searchCompletion{op + ":" + name, f.Name})
				}
			}
		case "from", "to", "cc", "bcc", "deliveredto":
			if !m.hasLabels() {
				add(m.mailAddress(), "Your address")
			} else {
				add("me", "Your address")
			}
			for _, address := range m.searchAddresses {
				if parsed, err := mail.ParseAddress(address); err == nil {
					add(parsed.Address, parsed.Name)
				}
			}
		}
	}
	seen := map[string]bool{}
	for _, candidate := range candidates {
		lower := strings.ToLower(candidate.value)
		match := strings.HasPrefix(lower, prefix)
		if hasColon && op == "label" {
			match = strings.HasPrefix(lower, "label:") && strings.HasPrefix(strings.TrimPrefix(strings.TrimPrefix(lower, "label:"), "\""), strings.TrimPrefix(value, "\""))
		}
		if !match || lower == prefix || seen[lower] {
			continue
		}
		seen[lower] = true
		if negative {
			candidate.value = "-" + candidate.value
		}
		m.searchChoices = append(m.searchChoices, candidate)
	}
}

func (m Model) searchChoiceRange() (int, int) {
	if !m.searching || m.searchUI.filterFocus {
		return 0, 0
	}
	count := min(len(m.searchChoices), m.spotlightRows())
	start := max(0, min(m.searchChoice-count+1, len(m.searchChoices)-count))
	return start, start + count
}

// Enter only accepts a recent query deliberately selected with the arrows.
// Merely painting a suggestion never changes the literal submitted input.
func (m Model) enterRecentSearch() (string, bool) {
	if len(m.searchChoices) == 0 {
		return "", false
	}
	item := m.searchChoices[min(m.searchChoice, len(m.searchChoices)-1)]
	if item.description != "Recent search" {
		return "", false
	}
	if m.searchChoiceMoved {
		return item.value, true
	}
	return "", false
}

func (m *Model) completeSearch() {
	if len(m.searchChoices) == 0 {
		return
	}
	item := m.searchChoices[min(m.searchChoice, len(m.searchChoices)-1)]
	choice := item.value
	if item.description == "Recent search" {
		m.search.SetValue(choice)
		m.search.CursorEnd()
		m.refreshSearchCompletions()
		m.ensureVisible()
		return
	}
	start, end, _ := searchToken(m.search.Value(), m.search.Position())
	runes := []rune(m.search.Value())
	suffix := string(runes[end:])
	if !strings.HasSuffix(choice, ":") && (suffix == "" || (!unicode.IsSpace([]rune(suffix)[0]) && !strings.ContainsRune(")}", []rune(suffix)[0]))) {
		choice += " "
	}
	completed := string(runes[:start]) + choice + suffix
	if m.search.CharLimit > 0 && len([]rune(completed)) > m.search.CharLimit {
		m.setStatus("Completion would exceed the search length limit", false)
		return
	}
	m.search.SetValue(completed)
	m.search.SetCursor(start + len([]rune(choice)))
	m.refreshSearchCompletions()
	m.ensureVisible()
}
