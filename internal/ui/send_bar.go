package ui

import (
	"strings"
	"time"

	"github.com/hacke-rc/poste/internal/account"

	"charm.land/bubbles/v2/progress"
	tea "charm.land/bubbletea/v2"
)

// While a sent message waits out its undo delay, the rule above the footer
// is a bar that springs out full and drains until the message goes.

// sendBarFrame redraws the draining bar. Bubble Tea has no frame clock of
// its own, so the bar asks for each frame while a send is waiting.
type sendBarFrame struct{}

// sendBarTick waits until the bar is about to lose a cell, so a long delay
// on a narrow screen redraws rarely; never more than 15 times a second.
func (m Model) sendBarTick() tea.Cmd {
	every := min(time.Second, max(time.Second/15, m.sendBarDelay/time.Duration(max(1, m.width))))
	return tea.Tick(every, func(time.Time) tea.Msg { return sendBarFrame{} })
}

// startSendBar shows the bar for a message just queued with delay.
func (m *Model) startSendBar(delay time.Duration) tea.Cmd {
	if delay <= 0 {
		return nil
	}
	p := themeStyles()
	m.sendBar = progress.New(progress.WithColors(p.sage, p.brass), progress.WithFillCharacters('━', '─'), progress.WithoutPercentage())
	m.sendBar.EmptyColor = p.line
	m.sendBarDelay = delay
	m.sendBarFlashing = false
	// The spring carries it from empty to full; the frames then drain it.
	return tea.Batch(m.sendBar.SetPercent(1), m.sendBarTick())
}

// sendBarLeft is the share of the undo delay still to run, or false when no
// message is waiting with the bar on.
func (m Model) sendBarLeft() (float64, bool) {
	r, ok := m.pendingSend()
	if !ok || r.State != account.DraftStateQueued || m.sendBarDelay <= 0 {
		return 0, false
	}
	return min(1, max(0, float64(time.Until(r.SendAt))/float64(m.sendBarDelay))), true
}

// sendBarFlashDone ends the flash numbered flash, unless a later one began.
type sendBarFlashDone struct{ flash int }

// endSendBarFlash lets a cancelled send's red bar show for a moment.
func (m *Model) endSendBarFlash() tea.Cmd {
	if !m.sendBarFlashing {
		return nil
	}
	flash := m.sendBarFlash
	return tea.Tick(600*time.Millisecond, func(time.Time) tea.Msg { return sendBarFlashDone{flash} })
}

func (m *Model) acceptSendBarFlashDone(v sendBarFlashDone) {
	if v.flash == m.sendBarFlash {
		m.sendBarFlashing = false
		m.sendBarDelay = 0
	}
}

func (m *Model) acceptSendBarFrame() tea.Cmd {
	if _, ok := m.sendBarLeft(); !ok {
		m.sendBarDelay = 0
		return nil
	}
	return m.sendBarTick()
}

// sendBarView is the bar across width, or false when there is none.
func (m Model) sendBarView(width int) (string, bool) {
	if m.sendBarFlashing {
		// Cancelled: the whole line turns red before it goes.
		return themeStyles().warning.Render(strings.Repeat("━", max(0, width))), true
	}
	left, ok := m.sendBarLeft()
	if !ok {
		return "", false
	}
	bar := m.sendBar
	bar.SetWidth(width)
	if bar.IsAnimating() {
		return bar.View(), true
	}
	return bar.ViewAs(left), true
}
