package profilegenerator

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/fleetdm/fleet/v4/pkg/profilegenerator/internal/jsjson"
)

func TestZZWindowsParity(t *testing.T) {
	in := os.Getenv("PARITY_IN")
	if in == "" {
		t.Skip()
	}
	raw, err := os.ReadFile(in)
	if err != nil {
		t.Fatal(err)
	}
	all, err := jsjson.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	corpus, _ := all.Get("corpus")
	reference, err := loadWindowsReference()
	if err != nil {
		t.Fatal(err)
	}
	type setting struct {
		Name  string `json:"name"`
		Value string `json:"value"`
	}
	type result struct {
		Profile          string    `json:"profile"`
		SettingsEnforced []setting `json:"settingsEnforced"`
		DeliveryNotes    []string  `json:"deliveryNotes"`
		UnusableCommands []string  `json:"unusableCommands"`
	}
	var out []result
	for _, entry := range corpus.Items {
		commands, _ := entry.Get("commands")
		atomic, _ := entry.Get("atomic")
		built := buildWindowsProfileFromCommands(reference, commands.Items, atomic.Kind == jsjson.Bool && atomic.Bool)
		r := result{Profile: built.Profile, DeliveryNotes: built.DeliveryNotes, UnusableCommands: built.UnusableCommands, SettingsEnforced: []setting{}}
		for _, s := range built.SettingsEnforced {
			r.SettingsEnforced = append(r.SettingsEnforced, setting(s))
		}
		if r.DeliveryNotes == nil {
			r.DeliveryNotes = []string{}
		}
		if r.UnusableCommands == nil {
			r.UnusableCommands = []string{}
		}
		out = append(out, r)
	}
	b, _ := json.Marshal(out)
	if err := os.WriteFile(os.Getenv("PARITY_OUT"), b, 0o600); err != nil {
		t.Fatal(err)
	}
}
