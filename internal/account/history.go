package account

import (
	"encoding/json"
	"os"
	"path/filepath"
	"poste/internal/mailbox"
	"time"
)

type ActionRecord struct {
	Title    string
	At       time.Time
	Receipts []mailbox.Receipt
	Undone   bool
	Note     string
}

func historyName(email string) string { return "history-" + draftName(email) }
func LoadHistory(email string) ([]ActionRecord, error) {
	d, err := dir()
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(filepath.Join(d, historyName(email)))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var records []ActionRecord
	err = json.Unmarshal(b, &records)
	return records, err
}
func SaveHistory(email string, records []ActionRecord) error {
	if len(records) > 30 {
		records = records[len(records)-30:]
	}
	b, err := json.Marshal(records)
	if err != nil {
		return err
	}
	return write(historyName(email), b)
}
