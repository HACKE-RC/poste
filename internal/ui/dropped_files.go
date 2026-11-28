package ui

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	tea "charm.land/bubbletea/v2"
)

// Dropping files on the terminal pastes their paths. In the composer, a
// paste made only of paths to existing files attaches those files instead
// of typing the paths.

// dropFiles attaches the files a paste names, and reports whether the paste
// was a file drop at all.
func (m *Model) dropFiles(paste tea.PasteMsg) (tea.Cmd, bool) {
	if m.mode != modeCompose || m.menu.kind != menuNone || m.dictation != nil {
		return nil, false
	}
	paths := droppedPaths(paste.Content)
	if len(paths) == 0 {
		return nil, false
	}
	start := len(m.draftFiles)
	var cmd tea.Cmd
	for _, path := range paths {
		before := len(m.draftFiles)
		if cmd = m.attachFile(path); len(m.draftFiles) == before {
			break // attachFile put the reason in the status line
		}
	}
	switch added := m.draftFiles[start:]; len(added) {
	case 0:
	case 1:
		m.setStatus("Attached "+added[0].Name, false)
	default:
		m.setStatus(fmt.Sprintf("Attached %d files", len(added)), false)
	}
	return cmd, true
}

// droppedPaths splits a paste into the files it names, or returns nil when
// any part is not a regular file. Terminals paste a drop as file:// URIs,
// one per line, or as shell words: quoted, or with spaces escaped.
func droppedPaths(text string) []string {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	var words []string
	if strings.HasPrefix(text, "file://") {
		for _, line := range strings.Fields(text) {
			u, err := url.Parse(line)
			if err != nil || u.Scheme != "file" || (u.Host != "" && u.Host != "localhost") {
				return nil
			}
			words = append(words, u.Path)
		}
	} else {
		var ok bool
		if words, ok = shellWords(text); !ok {
			return nil
		}
	}
	for i, word := range words {
		if strings.HasPrefix(word, "~/") {
			home, err := os.UserHomeDir()
			if err != nil {
				return nil
			}
			word = filepath.Join(home, word[2:])
		}
		if !filepath.IsAbs(word) {
			return nil
		}
		if info, err := os.Stat(word); err != nil || !info.Mode().IsRegular() {
			return nil
		}
		words[i] = word
	}
	return words
}

// shellWords splits text the way a shell would: single quotes keep
// everything, double quotes and backslashes escape. It fails on an
// unclosed quote.
func shellWords(text string) ([]string, bool) {
	var words []string
	var word strings.Builder
	inWord := false
	var quote rune
	escaped := false
	for _, r := range text {
		switch {
		case escaped:
			word.WriteRune(r)
			escaped = false
		case quote == '\'':
			if r == '\'' {
				quote = 0
			} else {
				word.WriteRune(r)
			}
		case r == '\\':
			escaped, inWord = true, true
		case quote == '"':
			if r == '"' {
				quote = 0
			} else {
				word.WriteRune(r)
			}
		case r == '\'' || r == '"':
			quote, inWord = r, true
		case r == ' ' || r == '\t' || r == '\n' || r == '\r':
			if inWord {
				words = append(words, word.String())
				word.Reset()
				inWord = false
			}
		default:
			word.WriteRune(r)
			inWord = true
		}
	}
	if quote != 0 || escaped {
		return nil, false
	}
	if inWord {
		words = append(words, word.String())
	}
	return words, true
}
