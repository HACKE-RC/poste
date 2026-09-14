package account

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"poste/internal/mailbox"
	"sort"
	"strings"
	"time"
)

type DraftRecord struct {
	ID, Email string
	Updated   time.Time
	Draft     mailbox.Draft
	State     string // draft, queued, sending, failed, uncertain
	SendAt    time.Time
	Error     string
}

func NewDraftID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}
func draftPrefix(email string) string {
	return "compose-" + strings.TrimSuffix(draftName(email), ".json") + "-"
}
func recordName(email, id string) (string, error) {
	if b, err := hex.DecodeString(id); err != nil || len(b) != 16 {
		return "", fmt.Errorf("invalid draft ID")
	}
	return draftPrefix(email) + id + ".json", nil
}
func SaveDraftRecord(r DraftRecord) error {
	name, err := recordName(r.Email, r.ID)
	if err != nil {
		return err
	}
	r.Updated = time.Now()
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	if len(b) > 40<<20 {
		return fmt.Errorf("draft too large")
	}
	return write(name, b)
}
func DraftRecords(email string) ([]DraftRecord, error) {
	d, err := dir()
	if err != nil {
		return nil, err
	}
	files, err := os.ReadDir(d)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var records []DraftRecord
	for _, f := range files {
		if f.IsDir() || !strings.HasPrefix(f.Name(), draftPrefix(email)) {
			continue
		}
		b, err := os.ReadFile(filepath.Join(d, f.Name()))
		if err != nil {
			return nil, err
		}
		var r DraftRecord
		if err = json.Unmarshal(b, &r); err != nil {
			return nil, err
		}
		if !strings.EqualFold(r.Email, email) {
			return nil, fmt.Errorf("draft account mismatch")
		}
		records = append(records, r)
	}
	sort.Slice(records, func(i, j int) bool { return records[i].Updated.After(records[j].Updated) })
	return records, nil
}
func DeleteDraftRecord(email, id string) error {
	d, err := dir()
	if err != nil {
		return err
	}
	name, err := recordName(email, id)
	if err != nil {
		return err
	}
	err = os.Remove(filepath.Join(d, name))
	if os.IsNotExist(err) {
		return nil
	}
	return err
}
