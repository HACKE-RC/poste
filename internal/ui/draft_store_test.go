package ui

import (
	"testing"
	"time"

	"github.com/hacke-rc/poste/internal/account"
)

func TestDemoDraftStoreRecordsSortedDeterministically(t *testing.T) {
	m := fixture(t)
	m.demo = true
	now := time.Date(2026, time.May, 1, 12, 0, 0, 0, time.UTC)
	m.demoDrafts = map[string]account.DraftRecord{
		"d-older":  {ID: "d-older", Email: m.email, Updated: now.Add(-time.Hour)},
		"d-tie-b":  {ID: "d-tie-b", Email: m.email, Updated: now},
		"d-tie-a":  {ID: "d-tie-a", Email: m.email, Updated: now},
		"d-newest": {ID: "d-newest", Email: m.email, Updated: now.Add(time.Hour)},
	}
	want := []string{"d-newest", "d-tie-a", "d-tie-b", "d-older"}
	for run := 0; run < 20; run++ {
		got, err := m.draftStoreFor(m.email).records()
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != len(want) {
			t.Fatalf("run %d: got %d records, want %d", run, len(got), len(want))
		}
		for i, id := range want {
			if got[i].ID != id {
				t.Fatalf("run %d: records[%d].ID = %q, want %q (full order: %v)", run, i, got[i].ID, id, got)
			}
		}
	}
}
