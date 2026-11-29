package htmlmail

import (
	"math"
	"testing"
)

func TestSnapshotSelectTallHeadingAndEmptyMargins(t *testing.T) {
	// 60 columns over 600px => cell is 10x20px.
	// Centered 44px-tall two-line heading:
	//   "See what's new" at x=200..400, y=200..244 (rows 10..11)
	//   "on Instagram"   at x=210..390, y=248..292 (rows 12..14)
	snap := Snapshot{
		Columns:   60,
		PageWidth: 600,
		Row:       20,
		Runs: []TextRun{
			{Text: "See what's new", Box: Box{X: 200, Y: 200, W: 200, H: 44}},
			{Text: "on Instagram", Box: Box{X: 210, Y: 248, W: 180, H: 44}},
		},
	}

	// Dragging diagonally from top half (row 10, col 20) to bottom half (row 11, col 33)
	// stays on the single visual line "See what's new" and produces ONE tight 44px box.
	sel := snap.Select(Cell{Row: 10, Col: 20}, Cell{Row: 11, Col: 33})
	if sel.Text != "See what's" {
		t.Fatalf("diagonal drag inside tall heading = %q, want %q", sel.Text, "See what's")
	}
	if len(sel.Boxes) != 1 {
		t.Fatalf("expected 1 tight box, got %d: %+v", len(sel.Boxes), sel.Boxes)
	}
	b := sel.Boxes[0]
	if b.X < 199 || b.X+b.W > 350 || math.Abs(b.Y-200) > 0.1 || math.Abs(b.H-44) > 0.1 {
		t.Fatalf("box did not hug the tall heading text: %+v", b)
	}

	// Dragging up-right within the same tall heading selects the same horizontal span.
	upRight := snap.Select(Cell{Row: 11, Col: 20}, Cell{Row: 10, Col: 33})
	if upRight.Text != "See what's" {
		t.Fatalf("up-right drag inside tall heading = %q, want %q", upRight.Text, "See what's")
	}

	// Dragging purely inside the top half (row 10) still selects the full heading text.
	topHalf := snap.Select(Cell{Row: 10, Col: 20}, Cell{Row: 10, Col: 40})
	if topHalf.Text != "See what's new" || len(topHalf.Boxes) != 1 || math.Abs(topHalf.Boxes[0].H-44) > 0.1 {
		t.Fatalf("top-half drag = %+v", topHalf)
	}

	// Dragging in the empty dark margin beside the heading selects nothing.
	if empty := snap.Select(Cell{Row: 10, Col: 2}, Cell{Row: 11, Col: 15}); empty.Text != "" || len(empty.Boxes) != 0 {
		t.Fatalf("empty margin drag selected %+v", empty)
	}

	// Multi-line drag across both heading lines returns two tight boxes with no margin bars.
	both := snap.Select(Cell{Row: 10, Col: 26}, Cell{Row: 13, Col: 29})
	if both.Text != "what's new\non Inst" {
		t.Fatalf("two-line heading drag = %q, want %q", both.Text, "what's new\non Inst")
	}
	if len(both.Boxes) != 2 {
		t.Fatalf("expected 2 tight boxes, got %d: %+v", len(both.Boxes), both.Boxes)
	}
	if both.Boxes[0].X < 250 || both.Boxes[0].X+both.Boxes[0].W > 401 {
		t.Fatalf("first line box bled into margin: %+v", both.Boxes[0])
	}
	if both.Boxes[1].X < 209 || both.Boxes[1].X+both.Boxes[1].W > 305 {
		t.Fatalf("second line box bled into margin: %+v", both.Boxes[1])
	}
}

func TestSnapshotSelectMergesInlineRunsAndKeepsColumnsSeparate(t *testing.T) {
	snap := Snapshot{
		Columns:   60,
		PageWidth: 600,
		Row:       20,
		Runs: []TextRun{
			{Text: "See ", Box: Box{X: 100, Y: 40, W: 36, H: 20}},
			{Text: "new", Box: Box{X: 136, Y: 40, W: 34, H: 20}},
			{Text: "Right", Box: Box{X: 400, Y: 40, W: 50, H: 20}},
		},
	}
	sel := snap.Select(Cell{Row: 2, Col: 0}, Cell{Row: 2, Col: 59})
	if sel.Text != "See new Right" {
		t.Fatalf("text = %q, want %q", sel.Text, "See new Right")
	}
	if len(sel.Boxes) != 2 {
		t.Fatalf("expected 2 boxes (inline merged, distant column separate), got %d: %+v", len(sel.Boxes), sel.Boxes)
	}
	if math.Abs(sel.Boxes[0].X-100) > 0.1 || math.Abs(sel.Boxes[0].W-70) > 0.1 {
		t.Fatalf("inline runs did not merge cleanly: %+v", sel.Boxes[0])
	}
	if math.Abs(sel.Boxes[1].X-400) > 0.1 || math.Abs(sel.Boxes[1].W-50) > 0.1 {
		t.Fatalf("distant column box = %+v", sel.Boxes[1])
	}
}

func TestSnapshotSelectWordAndLine(t *testing.T) {
	snap := Snapshot{
		Columns:   60,
		PageWidth: 600,
		Row:       20,
		Runs: []TextRun{
			{Text: "See what's new", Box: Box{X: 200, Y: 200, W: 200, H: 44}},
			{Text: "on Instagram", Box: Box{X: 210, Y: 248, W: 180, H: 44}},
		},
	}
	word := snap.SelectWord(Cell{Row: 10, Col: 29}) // inside "what's"
	if word.Text != "what's" || len(word.Boxes) != 1 {
		t.Fatalf("SelectWord = %+v, want %q", word, "what's")
	}
	line := snap.SelectLine(Cell{Row: 11, Col: 5}) // same tall heading line via row 11
	if line.Text != "See what's new" || len(line.Boxes) != 1 {
		t.Fatalf("SelectLine = %+v, want %q", line, "See what's new")
	}
	if miss := snap.SelectWord(Cell{Row: 10, Col: 2}); miss.Text != "" {
		t.Fatalf("SelectWord in empty margin returned %+v", miss)
	}
}

func TestSnapshotSelectStackedSmallPrint(t *testing.T) {
	// Two 10px lines inside terminal row 5 (y=100..120).
	snap := Snapshot{
		Columns:   60,
		PageWidth: 600,
		Row:       20,
		Runs: []TextRun{
			{Text: "tiny top", Box: Box{X: 0, Y: 100, W: 80, H: 10}, Monospace: true},
			{Text: "tiny bot", Box: Box{X: 0, Y: 110, W: 80, H: 10}, Monospace: true},
		},
	}
	sel := snap.Select(Cell{Row: 5, Col: 0}, Cell{Row: 5, Col: 7})
	if sel.Text != "tiny top\ntiny bot" || len(sel.Boxes) != 2 {
		t.Fatalf("small print selection = %+v", sel)
	}
}
