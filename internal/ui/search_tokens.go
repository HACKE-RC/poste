package ui

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

type searchTokenKind uint8

const (
	searchTokenWord searchTokenKind = iota
	searchTokenGroupOpen
	searchTokenGroupClose
)

// searchQueryToken is a single scanned span in a search query. Byte offsets
// slice query directly (raw == query[start:end]); rune offsets match the
// textinput cursor. depth is the grouping nesting level immediately after this
// token.
type searchQueryToken struct {
	kind      searchTokenKind
	start     int
	end       int
	runeStart int
	runeEnd   int
	raw       string
	depth     int
}

// scanSearchTokens walks query once, respecting double-quoted segments,
// backslash escapes inside quotes (\" and \\), and grouping delimiters
// ('(', ')', '{', '}').
func scanSearchTokens(query string) []searchQueryToken {
	var tokens []searchQueryToken
	wordStart, wordRuneStart := -1, 0
	depth, runeIdx := 0, 0
	quoted, escaped := false, false

	flush := func(byteEnd, runeEnd int) {
		if wordStart < 0 {
			return
		}
		tokens = append(tokens, searchQueryToken{
			kind:      searchTokenWord,
			start:     wordStart,
			end:       byteEnd,
			runeStart: wordRuneStart,
			runeEnd:   runeEnd,
			raw:       query[wordStart:byteEnd],
			depth:     depth,
		})
		wordStart = -1
	}

	for i, r := range query {
		nextByte := i + utf8.RuneLen(r)
		if escaped {
			escaped = false
			runeIdx++
			continue
		}
		if quoted {
			if r == '\\' {
				escaped = true
			} else if r == '"' {
				quoted = false
			}
			runeIdx++
			continue
		}
		switch {
		case unicode.IsSpace(r):
			flush(i, runeIdx)
		case r == '(' || r == '{':
			flush(i, runeIdx)
			depth++
			tokens = append(tokens, searchQueryToken{
				kind:      searchTokenGroupOpen,
				start:     i,
				end:       nextByte,
				runeStart: runeIdx,
				runeEnd:   runeIdx + 1,
				raw:       query[i:nextByte],
				depth:     depth,
			})
		case r == ')' || r == '}':
			flush(i, runeIdx)
			if depth > 0 {
				depth--
			}
			tokens = append(tokens, searchQueryToken{
				kind:      searchTokenGroupClose,
				start:     i,
				end:       nextByte,
				runeStart: runeIdx,
				runeEnd:   runeIdx + 1,
				raw:       query[i:nextByte],
				depth:     depth,
			})
		default:
			if wordStart < 0 {
				wordStart = i
				wordRuneStart = runeIdx
			}
			if r == '"' {
				quoted = true
			}
		}
		runeIdx++
	}
	flush(len(query), runeIdx)
	return tokens
}

// unquoteSearchValue removes double quotes and unescapes \" and \\ inside
// quoted segments, matching scanSearchTokens's quote grammar.
func unquoteSearchValue(s string) string {
	if !strings.ContainsRune(s, '"') {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	quoted, escaped := false, false
	for _, r := range s {
		if escaped {
			b.WriteRune(r)
			escaped = false
			continue
		}
		if quoted && r == '\\' {
			escaped = true
			continue
		}
		if r == '"' {
			quoted = !quoted
			continue
		}
		b.WriteRune(r)
	}
	if escaped {
		b.WriteByte('\\')
	}
	return b.String()
}
