package ui

import (
	"slices"
	"testing"
)

func TestSearchTokenizersConsistentAcrossConsumers(t *testing.T) {
	for _, tc := range []struct {
		name           string
		query          string
		wantTerms      []string
		wantHighlights []string
		cursorPrefix   string // substring from start to cursor
		wantToken      string // full token under cursor
		wantPrefix     string // prefix of token before cursor
	}{
		{
			name:           "escaped quote inside field value",
			query:          `subject:"one \"two" budget`,
			wantTerms:      []string{`subject:"one \"two"`, "budget"},
			wantHighlights: []string{`subject:"one \"two"`, "budget"},
			cursorPrefix:   `subject:"one \"two`,
			wantToken:      `subject:"one \"two"`,
			wantPrefix:     `subject:"one \"two`,
		},
		{
			name:           "escaped backslash before closing quote",
			query:          `subject:"dir\\" budget`,
			wantTerms:      []string{`subject:"dir\\"`, "budget"},
			wantHighlights: []string{`subject:"dir\\"`, "budget"},
			cursorPrefix:   `subject:"dir\\" bud`,
			wantToken:      "budget",
			wantPrefix:     "bud",
		},
		{
			name:           "grouped expression with quoted phrase",
			query:          `नमस्ते (from:a OR subject:"two words") {label:"Work \"Q3\"" is:unread}`,
			wantTerms:      []string{"नमस्ते", `(from:a OR subject:"two words")`, `{label:"Work \"Q3\"" is:unread}`},
			wantHighlights: []string{"नमस्ते", "from:a", "OR", `subject:"two words"`, `label:"Work \"Q3\""`, "is:unread"},
			cursorPrefix:   `नमस्ते (from:a OR subject:"two`,
			wantToken:      `subject:"two words"`,
			wantPrefix:     `subject:"two`,
		},
		{
			name:           "quoted phrase containing grouping and colon",
			query:          `"alpha (beta:gamma)" from:me`,
			wantTerms:      []string{`"alpha (beta:gamma)"`, "from:me"},
			wantHighlights: []string{`"alpha (beta:gamma)"`, "from:me"},
			cursorPrefix:   `"alpha (beta`,
			wantToken:      `"alpha (beta:gamma)"`,
			wantPrefix:     `"alpha (beta`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runes := []rune(tc.query)

			// 1. searchTerms (top-level grouped spans)
			var gotTerms []string
			for _, term := range searchTerms(tc.query) {
				gotTerms = append(gotTerms, string(runes[term.start:term.end]))
			}
			if !slices.Equal(gotTerms, tc.wantTerms) {
				t.Errorf("searchTerms = %q; want %q", gotTerms, tc.wantTerms)
			}

			// 2. searchHighlightTokens (atomic word tokens)
			if got := searchHighlightTokens(tc.query); !slices.Equal(got, tc.wantHighlights) {
				t.Errorf("searchHighlightTokens = %q; want %q", got, tc.wantHighlights)
			}

			// 3. searchToken (cursor-inside-token completion)
			cursor := len([]rune(tc.cursorPrefix))
			start, end, prefix := searchToken(tc.query, cursor)
			gotToken := string(runes[start:end])
			if gotToken != tc.wantToken || prefix != tc.wantPrefix {
				t.Errorf("searchToken(cursor=%d) = (%q, prefix=%q); want (%q, prefix=%q)", cursor, gotToken, prefix, tc.wantToken, tc.wantPrefix)
			}

			// 4. Verify byte/rune span invariants from scanSearchTokens
			for _, tok := range scanSearchTokens(tc.query) {
				if got := tc.query[tok.start:tok.end]; got != tok.raw {
					t.Errorf("byte span %q != raw %q", got, tok.raw)
				}
				if got := string(runes[tok.runeStart:tok.runeEnd]); got != tok.raw {
					t.Errorf("rune span %q != raw %q", got, tok.raw)
				}
			}
		})
	}
}

func TestUnquoteSearchValue(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{`plain`, `plain`},
		{`"two words"`, `two words`},
		{`"one \"two"`, `one "two`},
		{`"a\\b"`, `a\b`},
		{`"dir\\"`, `dir\`},
		{`"unclosed`, `unclosed`},
		{`a\b`, `a\b`},
	} {
		if got := unquoteSearchValue(tc.in); got != tc.want {
			t.Errorf("unquoteSearchValue(%q) = %q; want %q", tc.in, got, tc.want)
		}
	}
}
