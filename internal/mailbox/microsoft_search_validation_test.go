package mailbox

import "testing"

func TestValidateMicrosoftSearchUsesProviderRequestRules(t *testing.T) {
	for _, tc := range []struct {
		folder, query string
		valid         bool
	}{
		{"graph:all", "", true},
		{"native-inbox-id", "subject:report has:attachment", true},
		{"graph:all", "is:unread", true},
		{"graph:starred", "is:unread", true},
		{"graph:starred", "report", false},
		{"graph:all", "report is:unread", false},
		{"graph:all", "label:Work", false},
		{"graph:all", "has:drive", false},
	} {
		err := ValidateMicrosoftSearch(tc.folder, tc.query)
		if (err == nil) != tc.valid {
			t.Fatalf("validation for %q in %q = %v", tc.query, tc.folder, err)
		}
		_, requestErr := graphListPath(tc.folder, tc.query, 20)
		if (err == nil) != (requestErr == nil) {
			t.Fatal("pre-submit and request validation diverged")
		}
		if err != nil && err.Error() != requestErr.Error() {
			t.Fatal("pre-submit hid provider guidance")
		}
	}
}
