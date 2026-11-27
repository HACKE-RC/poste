package ui

import tea "charm.land/bubbletea/v2"

const readerLinkLimit = 36

// Link references follow the keys across the top row, then the alphabet. This
// keeps the marker beside a link identical to the key used to open it.
func readerLinkKey(index int) string {
	switch {
	case index >= 0 && index < 9:
		return string(rune('1' + index))
	case index == 9:
		return "0"
	case index >= 10 && index < readerLinkLimit:
		return string(rune('a' + index - 10))
	default:
		return ""
	}
}

func readerLinkIndex(key tea.KeyPressMsg) (int, bool) {
	if key.Mod != tea.ModAlt {
		return 0, false
	}
	r := key.Code
	switch {
	case r >= '1' && r <= '9':
		return int(r - '1'), true
	case r == '0':
		return 9, true
	case r >= 'a' && r <= 'z':
		return 10 + int(r-'a'), true
	default:
		return 0, false
	}
}

func (m Model) readerLinkForKey(key tea.KeyPressMsg) (string, string, bool) {
	index, ok := readerLinkIndex(key)
	if !ok {
		return "", "", false
	}
	label := readerLinkKey(index)
	if index >= len(m.readerLinks) {
		return "", label, true
	}
	return m.readerLinks[index], label, true
}
