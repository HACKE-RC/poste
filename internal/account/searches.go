package account

import "strings"

type SavedSearch struct{ Name, Query string }

// Searches is best effort: a missing, unreadable or corrupt file yields
// whatever could be decoded, usually nothing.
func Searches(email string) []SavedSearch {
	var values []SavedSearch
	_ = readJSON(searchesFile(email), &values)
	return values
}

// RecentSearches is best effort in the same way as Searches.
func RecentSearches(email string) []string {
	var values []string
	_ = readJSON(recentSearchesFile(email), &values)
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
	return writeJSON(recentSearchesFile(email), values)
}

func SaveSearches(email string, values []SavedSearch) error {
	return writeJSON(searchesFile(email), values)
}
