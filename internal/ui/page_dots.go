package ui

import (
	"strings"

	"charm.land/bubbles/v2/paginator"
)

// maxDots is the most places pageDots draws as dots; more read as "3/40".
const maxDots = 10

// pageDots shows where page (from 0) sits among total, as "○ ● ○" with a
// space between dots so each is a target of its own, or as "2/14" when
// there are too many to count by eye.
func pageDots(page, total int) string {
	p := paginator.New(paginator.WithTotalPages(max(1, total)))
	p.Page = min(max(0, page), p.TotalPages-1)
	if total > maxDots {
		return p.View()
	}
	p.Type = paginator.Dots
	p.ActiveDot, p.InactiveDot = "● ", "○ "
	return strings.TrimSuffix(p.View(), " ")
}
