package account

import (
	"encoding/json"
	"os"
	"path/filepath"
)

func Contacts(email string) []string {
	d, err := dir()
	if err != nil {
		return nil
	}
	b, err := os.ReadFile(filepath.Join(d, "contacts-"+draftName(email)))
	if err != nil {
		return nil
	}
	var values []string
	_ = json.Unmarshal(b, &values)
	return values
}
func SaveContacts(email string, values []string) error {
	if len(values) > 500 {
		values = values[:500]
	}
	b, err := json.Marshal(values)
	if err != nil {
		return err
	}
	return write("contacts-"+draftName(email), b)
}
