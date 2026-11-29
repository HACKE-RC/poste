package account

import (
	"errors"
	"os"
	"time"

	"github.com/hacke-rc/poste/internal/mailbox"
)

type ActionRecord struct {
	Title    string
	At       time.Time
	Receipts []mailbox.Receipt
	Undone   bool
	Note     string
}

func LoadHistory(email string) ([]ActionRecord, error) {
	var records []ActionRecord
	err := readJSON(historyFile(email), &records)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return records, err
}

func SaveHistory(email string, records []ActionRecord) error {
	if len(records) > 30 {
		records = records[len(records)-30:]
	}
	return writeJSON(historyFile(email), records)
}
