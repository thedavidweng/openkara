package sourcehost

import (
	"encoding/json"
	"testing"
)

func TestSessionOfflineRights(t *testing.T) {
	for raw, want := range map[string]string{
		`{"limit":5,"valid_until":"2030-01-31T10:00:00Z"}`: `{"limit":5,"valid_until":"2030-01-31T10:00:00Z"}`,
		`{"limit":5,"valid_until":null}`:                   `{"limit":5,"valid_until":null}`,
		`{"limit":5,"valid_until":"someday"}`:              `null`,
		`{"limit":0,"valid_until":null}`:                   `null`,
		`null`:                                             `null`,
	} {
		var session pluginSession
		if err := json.Unmarshal([]byte(`{"state":"signed_in","account":{"id":"7"},"offline":`+raw+`}`), &session); err != nil {
			t.Fatal(err)
		}
		model := sessionModel("songs", &session)
		if got, _ := json.Marshal(model.Offline); string(got) != want || model.AccountID != "7" {
			t.Errorf("%s: %s", raw, got)
		}
	}
}
