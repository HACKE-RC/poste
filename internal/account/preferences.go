package account

import (
	"encoding/json"
	"os"
	"path/filepath"
)

type Preferences struct {
	Theme string `json:"theme"`
}

func LoadPreferences() (Preferences, error) {
	d, err := dir()
	if err != nil {
		return Preferences{}, err
	}
	b, err := os.ReadFile(filepath.Join(d, "preferences.json"))
	if os.IsNotExist(err) {
		return Preferences{Theme: "poste"}, nil
	}
	if err != nil {
		return Preferences{}, err
	}
	var p Preferences
	err = json.Unmarshal(b, &p)
	if p.Theme == "" {
		p.Theme = "poste"
	}
	return p, err
}

func SavePreferences(p Preferences) error {
	b, err := json.Marshal(p)
	if err != nil {
		return err
	}
	return write("preferences.json", b)
}
