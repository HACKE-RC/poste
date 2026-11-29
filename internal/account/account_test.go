package account

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/hacke-rc/poste/internal/mailbox"
)

func saveLegacyDraft(email string, d mailbox.Draft) error {
	return writeJSON(legacyDraftFile(email), savedDraft{email, d})
}

func TestPrivateAccountScopedDrafts(t *testing.T) {
	root := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", root)
	a := mailbox.Draft{To: "mira@example.com", Body: "Keep this private"}
	b := mailbox.Draft{To: "arjun@example.com", Body: "A separate draft"}
	if err := saveLegacyDraft("a@gmail.com", a); err != nil {
		t.Fatal(err)
	}
	if err := saveLegacyDraft("b@gmail.com", b); err != nil {
		t.Fatal(err)
	}
	got, err := LoadDraft("a@gmail.com")
	if err != nil || !reflect.DeepEqual(got, a) {
		t.Fatalf("load: %#v %v", got, err)
	}
	st, err := os.Stat(filepath.Join(root, "poste", legacyDraftFile("a@gmail.com")))
	if err != nil || st.Mode().Perm() != 0600 {
		t.Fatalf("draft permissions: %v %v", st, err)
	}
	if err = ClearDraft("b@gmail.com"); err != nil {
		t.Fatal(err)
	}
	if _, err = LoadDraft("a@gmail.com"); err != nil {
		t.Fatal("clearing B removed A")
	}
	if NormalizePassword("abcd efgh ijkl mnop\n") != "abcdefghijklmnop" {
		t.Fatal("password paste normalization failed")
	}
}
