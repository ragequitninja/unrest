package fakehost

import (
	"testing"

	"github.com/ragequitninja/unrest/internal/apps"
)

// TestDefinitions: a backup of each of the server's apps can be restored on
// another, asking for its extra parameters, and plex for its device.
func TestDefinitions(t *testing.T) {
	for _, a := range containers {
		asks, err := apps.Asks(apps.Definition{App: []byte(a.definition()), Boot: map[string][]byte{a.template(): []byte(a.templateText())}})
		want := 1
		if a.name == "plex" {
			want = 2
		}
		if err != nil || len(asks) != want {
			t.Errorf("%s asks for %q, %v", a.name, asks, err)
		}
	}
	for _, s := range stacks {
		asks, err := apps.Asks(apps.Definition{App: []byte(s.definition()), Boot: map[string][]byte{s.project() + "/docker-compose.yml": []byte(s.composeText())}})
		if err != nil || len(asks) != 1 {
			t.Errorf("%s asks for %q, %v", s.name, asks, err)
		}
	}
}
