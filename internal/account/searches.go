package account

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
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

func RecentSearches(email string) []string {
	d, err := dir()
	if err != nil {
		return nil
	}
	b, err := os.ReadFile(filepath.Join(d, "recent-searches-"+draftName(email)))
	if err != nil {
		return nil
	}
	var values []string
	_ = json.Unmarshal(b, &values)
	return values
}

func WithRecentSearch(values []string, query string) []string {
	query = strings.TrimSpace(query)
	if query == "" {
		return values
	}
	result := []string{query}
	for _, value := range values {
		if value != query && len(result) < 20 {
			result = append(result, value)
		}
	}
	return result
}

func SaveRecentSearches(email string, values []string) error {
	b, err := json.Marshal(values)
	if err != nil {
		return err
	}
	return write("recent-searches-"+draftName(email), b)
}
func SaveSearches(email string, values []SavedSearch) error {
	b, err := json.Marshal(values)
	if err != nil {
		return err
	}
	return write("searches-"+draftName(email), b)
}
