package ui

import (
	"context"
	"testing"
)

func TestVisualEmailRangeExtendsShrinksAndKeepsSelection(t *testing.T) {
	m := fixture(t)
	m.cursor = 2
	m.batchSelection = map[uint32]bool{m.messages[7].UID: true}
	m, _ = key(m, "V")
	for _, k := range []string{"j", "j"} {
		m, _ = key(m, k)
	}
	if !m.mailRange.active || len(m.batchSelection) != 4 {
		t.Fatal("range did not include anchor through cursor and previous selection")
	}
	m, _ = key(m, "k")
	if len(m.batchSelection) != 3 || m.batchSelection[m.messages[4].UID] {
		t.Fatal("shrinking range left old endpoint selected")
	}
	for _, k := range []string{"k", "k"} {
		m, _ = key(m, k)
	}
	if len(m.batchSelection) != 3 || !m.batchSelection[m.messages[1].UID] || !m.batchSelection[m.messages[2].UID] {
		t.Fatal("reverse range is wrong")
	}
	m, _ = key(m, "enter")
	if m.mailRange.active || len(m.batchSelection) != 3 || m.menu.kind != menuSelection {
		t.Fatal("enter did not open actions for the selection")
	}
	m, _ = key(m, "esc")
	if len(m.batchSelection) != 3 || m.menu.kind != menuNone {
		t.Fatal("closing actions should preserve selection")
	}
	m, _ = key(m, "esc")
	if len(m.batchSelection) != 0 {
		t.Fatal("escape did not clear selection")
	}
}

func TestRangeMovementDoesNotMarkReadAndBatchUsesRange(t *testing.T) {
	t.Setenv("POSTE_NO_IMAGES", "1")
	m := fixture(t)
	m.prefs.MarkRead = true
	m, _ = key(m, "V")
	m, _ = key(m, "j")
	l, err := m.service.Read(context.Background(), m.folderPath(), m.messages[m.cursor])
	if err != nil {
		t.Fatal(err)
	}
	l.Unread = true
	next, cmd := m.Update(readResult{token: m.previewToken, letter: l})
	m = next.(Model)
	if m.busy || cmd != nil {
		t.Fatal("range preview initiated a read-state mutation")
	}
	m, _ = key(m, "V")
	m, cmd = key(m, "u")
	if cmd == nil {
		t.Fatal("range action missing")
	}
	r := batchResultFrom(t, cmd)
	if len(r.results) != 2 {
		t.Fatal("bulk action did not use selected range")
	}
}

func TestVisualRangeExitsFullscreenAndStopsAtPageBoundary(t *testing.T) {
	m := fixture(t)
	m, _ = key(m, "F")
	m, _ = key(m, "V")
	if m.readerFullscreen || m.focus != paneList || !m.mailRange.active {
		t.Fatal("range selection did not reveal email list")
	}
	m, _ = key(m, "G")
	if len(m.batchSelection) != len(m.messages) {
		t.Fatal("G did not extend to last email")
	}
	m.resetPages()
	if m.mailRange.active || len(m.batchSelection) != 0 {
		t.Fatal("selection leaked to another page")
	}
}
