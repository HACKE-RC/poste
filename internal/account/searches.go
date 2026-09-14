package account

import (
	"encoding/json"
	"os"
	"path/filepath"
)

type SavedSearch struct{ Name, Query string }

func Searches(email string) []SavedSearch {
	d, err := dir()
	if err != nil {
		return nil
	}
	b, err := os.ReadFile(filepath.Join(d, "searches-"+draftName(email)))
	if err != nil {
		return nil
	}
	var values []SavedSearch
	_ = json.Unmarshal(b, &values)
	return values
}
func SaveSearches(email string, values []SavedSearch) error {
	b, err := json.Marshal(values)
	if err != nil {
		return err
	}
	return write("searches-"+draftName(email), b)
}
