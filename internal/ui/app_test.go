package ui

import (
	"testing"
	"time"
)

func TestHiddenAccountToastTickingNotStuck(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m := fixture(t)
	firstEmail := m.email
	m.switchAccount("work@gmail.com")
	a := App{m}

	hidden := a.accountViews[firstEmail]
	if hidden == nil {
		t.Fatal("expected hidden account view")
	}
	hidden.toastTicking = false
	hidden.toasts = nil

	// Updating a hidden view via deliveryResult must not leave toastTicking stuck true.
	next, _ := a.Update(deliveryResult{email: firstEmail, id: "missing"})
	a = next.(App)
	if a.accountViews[firstEmail].toastTicking {
		t.Fatal("hidden view left toastTicking=true after background deliveryResult")
	}

	// If a toastFrame arrives for a hidden view, acceptHiddenMessage drains expired toasts and clears toastTicking.
	hidden = a.accountViews[firstEmail]
	hidden.toasts = []toast{{id: 1, text: "Sent", kind: toastDone, born: time.Now().Add(-time.Minute)}}
	hidden.toastTicking = true
	next, _ = a.Update(scopedMessage{generation: hidden.generation, value: toastFrame{}})
	a = next.(App)
	if a.accountViews[firstEmail].toastTicking || len(a.accountViews[firstEmail].toasts) != 0 {
		t.Fatalf("acceptHiddenMessage did not clear expired toast: ticking=%v len=%d", a.accountViews[firstEmail].toastTicking, len(a.accountViews[firstEmail].toasts))
	}
}
