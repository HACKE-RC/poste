package ui

import (
	"testing"

	"github.com/hacke-rc/poste/internal/account"
)

// Background replay speaks only when something happened: a change held for
// review is announced once, not on every pass, and counts that are zero
// are left out.
func TestQueuedChangeStatusSaysOnlyWhatHappened(t *testing.T) {
	m := fixture(t)
	replay := func(report account.ReplayReport) string {
		m.status, m.failure = "", false
		m.acceptOfflineReplay(offlineReplayResult{generation: m.generation, reports: map[string]account.ReplayReport{"a": report}})
		return m.status
	}
	if got := replay(account.ReplayReport{NeedsReview: 1}); got != "" {
		t.Errorf("a change already held for review was announced again: %q", got)
	}
	if got := replay(account.ReplayReport{NeedsReview: 1, NewReviews: 1}); got != "1 queued change needs review · Z shows it" || !m.failure {
		t.Errorf("new review: %q, alert %v", got, m.failure)
	}
	two := account.ReplayReport{Applied: []account.Operation{{}, {}}, Pending: 1}
	if replay(two); m.connectionNotice != "2 queued changes synced · 1 still queued" || m.failure {
		got := m.connectionNotice
		t.Errorf("synced: %q, alert %v", got, m.failure)
	}
	m.connectionNotice = ""
	if got := replay(account.ReplayReport{Pending: 3}); got != "" {
		t.Errorf("changes still waiting were announced: %q", got)
	}
}
