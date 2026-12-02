package server

import (
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"localmeetassist/internal/model"
)

func TestBatchSpeakerValidationIncludesContext(t *testing.T) {
	cases := []struct {
		name     string
		body     string
		reason   string
		contexts []string
	}{
		{"empty name", `{"names":{"SPEAKER_00":"  "}}`, "the speaker name cannot be empty", []string{"speaker: SPEAKER_00 — Анна"}},
		{"unknown rename", `{"names":{"missing":"Борис"}}`, "unknown speaker: missing", []string{"speaker: missing — Борис"}},
		{"duplicate creation", `{"create":[{"id":"SPEAKER_00","display_name":"Другая"}]}`, "speaker already exists: SPEAKER_00", []string{"speaker: SPEAKER_00 — Анна"}},
		{"invalid creation", `{"create":[{"id":"../invalid","display_name":"Борис"}]}`, "invalid new speaker id", []string{"speaker: ../invalid — Борис"}},
		{"empty creation id", `{"create":[{"id":"  ","display_name":"Борис"}]}`, "invalid new speaker id", []string{"speaker: <empty> — Борис"}},
		{"unknown source", `{"create":[{"id":"SPEAKER_01","display_name":"Борис","source":"bogus"}]}`, "unknown speaker source: bogus", []string{"speaker: SPEAKER_01 — Борис"}},
		{"unknown merge source", `{"merges":{"missing":"SPEAKER_00"}}`, "unknown speaker in the merge operation", []string{"from speaker: missing", "into speaker: SPEAKER_00 — Анна"}},
		{"unknown merge target", `{"merges":{"SPEAKER_00":"missing"}}`, "unknown speaker in the merge operation", []string{"from speaker: SPEAKER_00 — Анна", "into speaker: missing"}},
		{"merge streams", `{"merges":{"SPEAKER_00":"microphone_owner"}}`, "microphone and system streams cannot be merged", []string{"from speaker: SPEAKER_00 — Анна", "into speaker: microphone_owner — Владелец"}},
		{"merge cycle", `{"merges":{"SPEAKER_00":"SPEAKER_00"}}`, "speaker merge cycle detected", []string{"from speaker: SPEAKER_00 — Анна", "into speaker: SPEAKER_00 — Анна"}},
		{"unknown fragment", `{"assignments":{"missing-fragment":"SPEAKER_00"}}`, "unknown fragment or target speaker", []string{"fragment: missing-fragment", "into speaker: SPEAKER_00 — Анна"}},
		{"unknown fragment target", `{"assignments":{"fragment-1":"missing"}}`, "unknown fragment or target speaker", []string{"fragment: fragment-1", "into speaker: missing"}},
		{"fragment streams", `{"assignments":{"fragment-1":"microphone_owner"}}`, "fragments cannot be moved between microphone and system streams", []string{"fragment: fragment-1", "from speaker: SPEAKER_00 — Анна", "into speaker: microphone_owner — Владелец"}},
		{"pending name in merge", `{"names":{"SPEAKER_00":"Новое имя"},"merges":{"SPEAKER_00":"missing"}}`, "unknown speaker in the merge operation", []string{"from speaker: SPEAKER_00 — Новое имя", "into speaker: missing"}},
		{"unknown person speaker", `{"person_ids":{"missing":"person-1"}}`, "unknown speaker: missing", []string{"speaker: missing"}},
		{"unknown confirm", `{"confirm":["missing"]}`, "unknown speaker: missing", []string{"speaker: missing"}},
		{"unknown reject", `{"reject":["missing"]}`, "unknown speaker: missing", []string{"speaker: missing"}},
		{"unknown person", `{"person_ids":{"SPEAKER_00":"missing"}}`, "unknown person for speaker: SPEAKER_00", []string{"speaker: SPEAKER_00 — Анна"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, st, meeting := newSpeakerServer(t)
			if err := st.SaveSpeaker(model.Speaker{MeetingUID: meeting.UID, ID: "microphone_owner", DisplayName: "Владелец", Source: "microphone"}); err != nil {
				t.Fatal(err)
			}
			before, err := st.Speakers(meeting.UID)
			if err != nil {
				t.Fatal(err)
			}
			rr := patchSpeakers(t, s, meeting.UID, tc.body)
			if rr.Code != http.StatusBadRequest {
				t.Fatalf("status=%d: %s", rr.Code, rr.Body.String())
			}
			var payload map[string]string
			if err := json.Unmarshal(rr.Body.Bytes(), &payload); err != nil {
				t.Fatal(err)
			}
			want := tc.reason + " (" + strings.Join(tc.contexts, "; ") + ")"
			if len(payload) != 1 || payload["error"] != want {
				t.Fatalf("response=%v, want {error: %q}", payload, want)
			}
			after, err := st.Speakers(meeting.UID)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(before, after) {
				t.Fatalf("invalid edit changed speakers: before=%+v after=%+v", before, after)
			}
		})
	}
}

func TestBatchSpeakerValidationReasonStaysEnglish(t *testing.T) {
	for _, language := range []string{"en", "ru"} {
		t.Run(language, func(t *testing.T) {
			s, _, meeting := newSpeakerServer(t)
			cfg := s.config()
			cfg.App.Language = language
			s.setConfig(cfg)
			rr := patchSpeakers(t, s, meeting.UID, `{"names":{"SPEAKER_00":""}}`)
			var payload map[string]string
			if err := json.Unmarshal(rr.Body.Bytes(), &payload); err != nil {
				t.Fatal(err)
			}
			if rr.Code != http.StatusBadRequest || payload["error"] != "the speaker name cannot be empty (speaker: SPEAKER_00 — Анна)" {
				t.Fatalf("language=%s: %d %s", language, rr.Code, rr.Body.String())
			}
		})
	}
}
