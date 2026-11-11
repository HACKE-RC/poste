package account

// Contacts is best effort: a missing, unreadable or corrupt file yields
// whatever could be decoded, usually nothing.
func Contacts(email string) []string {
	var values []string
	_ = readJSON(contactsFile(email), &values)
	return values
}

func SaveContacts(email string, values []string) error {
	if len(values) > 500 {
		values = values[:500]
	}
	return writeJSON(contactsFile(email), values)
}
