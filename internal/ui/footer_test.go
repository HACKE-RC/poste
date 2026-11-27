package ui

import (
	"testing"

	"charm.land/bubbles/v2/spinner"
)

func TestSpinnerStopsTickingWhileIdleAndResumesForWork(t *testing.T) {
	m := New(true)
	m.busy, m.syncing = false, false
	next, cmd := m.Update(m.spin.Tick())
	if _, ticking := messageFrom[spinner.TickMsg](cmd); ticking {
		t.Fatal("idle spinner kept repainting the screen")
	}
	m = next.(Model)
	m.busy = true
	type unrelated struct{}
	_, cmd = m.Update(unrelated{})
	if _, ticking := messageFrom[spinner.TickMsg](cmd); !ticking {
		t.Fatal("spinner did not resume when work started")
	}
}
