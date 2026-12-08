package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"localmeetassist/internal/model"
)

// Fixtures use real persisted cards and UUID-shaped IDs, not just segments:
// the regression was the difference between GET cards and the PATCH lookup.
func mergedFragmentSource(t *testing.T, s *Server, uid string, start time.Time) model.Meeting {
	t.Helper()
	meeting := model.Meeting{UID: uid, Title: "Fragments", StartedAt: start, DurationMS: 15000, Status: "completed", Source: "recorded", CreatedAt: start, UpdatedAt: start}
	segments := []model.Segment{
		{ID: "01a255e6-611e-716c-9322-4016942d3bf9", StartMS: 0, EndMS: 12000, SpeakerID: "SPEAKER_00", Source: "system", Text: "First participant"},
		{ID: "01a255e6-611e-716c-9322-4016942d3bfa", StartMS: 12000, EndMS: 13500, SpeakerID: "SPEAKER_01", Source: "system", Text: "Second participant"},
		{ID: "01a255e6-611e-716c-9322-4016942d3bfb", StartMS: 13500, EndMS: 15000, SpeakerID: "microphone_owner", Source: "microphone", Text: "Owner"},
	}
	previous := map[string]model.Speaker{
		"SPEAKER_00":       {ID: "SPEAKER_00", DisplayName: "Alice", Source: "system", PersonID: "person-alice", NameSource: "manual", MatchScore: .9},
		"SPEAKER_01":       {ID: "SPEAKER_01", DisplayName: "Bob", Source: "system"},
		"microphone_owner": {ID: "microphone_owner", DisplayName: "Owner", Source: "microphone"},
	}
	cards := buildSpeakersFromSegments(uid, segments, previous, s.ownerName())
	names := map[string]string{"SPEAKER_00": "Alice", "SPEAKER_01": "Bob", "microphone_owner": "Owner"}
	meeting.Transcript = formatMeetingTranscript(segments, names)
	if err := s.store.SaveMeeting(meeting); err != nil {
		t.Fatal(err)
	}
	if err := s.store.ReplaceSpeakerState(meeting, segments, cards); err != nil {
		t.Fatal(err)
	}
	return meeting
}

func mergeFragmentMeetings(t *testing.T, s *Server, sources ...model.Meeting) model.Meeting {
	t.Helper()
	uids := make([]string, len(sources))
	for i, source := range sources {
		uids[i] = source.UID
	}
	body, err := json.Marshal(map[string]any{"meeting_uids": uids})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/meetings/merge", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Meeting-Token", s.token)
	rr := httptest.NewRecorder()
	s.Handler().ServeHTTP(rr, req)
	if rr.Code != http.StatusCreated {
		t.Fatalf("merge: %d %s", rr.Code, rr.Body.String())
	}
	var meeting model.Meeting
	if err := json.Unmarshal(rr.Body.Bytes(), &meeting); err != nil {
		t.Fatal(err)
	}
	return meeting
}

func getFragmentCards(t *testing.T, s *Server, uid string) []model.Speaker {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/meetings/"+uid+"/speakers", nil)
	req.Header.Set("X-Meeting-Token", s.token)
	rr := httptest.NewRecorder()
	s.Handler().ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET cards: %d %s", rr.Code, rr.Body.String())
	}
	var cards []model.Speaker
	if err := json.Unmarshal(rr.Body.Bytes(), &cards); err != nil {
		t.Fatal(err)
	}
	return cards
}

func assertCanonicalFragmentCards(t *testing.T, s *Server, meeting model.Meeting) {
	t.Helper()
	segments, err := s.store.TranscriptSegments(meeting.UID)
	if err != nil {
		t.Fatal(err)
	}
	byID := make(map[string]model.Segment, len(segments))
	for _, segment := range segments {
		byID[segment.ID] = segment
	}
	count := 0
	for _, card := range getFragmentCards(t, s, meeting.UID) {
		if card.DisplayName == "Alice" && (card.PersonID != "person-alice" || card.NameSource != "manual" || card.MatchScore != .9) {
			t.Fatalf("voice link lost: %+v", card)
		}
		for _, fragment := range card.Fragments {
			segment, ok := byID[fragment.ID]
			if !ok || segment.SpeakerID != card.ID || segment.StartMS != fragment.StartMS || segment.EndMS != fragment.EndMS || segment.Source != fragment.Source || segment.Text != fragment.Text {
				t.Fatalf("noncanonical fragment: %+v; segment=%+v", fragment, segment)
			}
			count++
		}
		for _, sample := range card.Samples {
			segment, ok := byID[sample.ID]
			if !ok || segment.SpeakerID != card.ID || sample.EndMS-sample.StartMS > 10000 {
				t.Fatalf("noncanonical or unclipped sample: %+v", sample)
			}
		}
	}
	if count != len(segments) {
		t.Fatalf("fragments=%d segments=%d", count, len(segments))
	}
}

// Reproduce the historical writer exactly, including nested merge prefixes.
// This changes only temporary test fixtures, never application/user data.
func legacyFragmentMerge(t *testing.T, s *Server, sources ...model.Meeting) model.Meeting {
	t.Helper()
	var oldCards [][]model.Speaker
	for _, source := range sources {
		oldCards = append(oldCards, getFragmentCards(t, s, source.UID))
	}
	merged := mergeFragmentMeetings(t, s, sources...)
	cards := getFragmentCards(t, s, merged.UID)
	for i := range cards {
		cards[i].Fragments = nil
		cards[i].Samples = nil
		for sourceIndex, sourceCards := range oldCards {
			for _, old := range sourceCards {
				if old.Source == cards[i].Source && old.DisplayName == cards[i].DisplayName {
					offset := sources[sourceIndex].StartedAt.Sub(merged.StartedAt).Milliseconds()
					prefix := fmt.Sprintf("%d-", sourceIndex)
					cards[i].Fragments = append(cards[i].Fragments, offsetSamples(old.Fragments, offset, prefix)...)
					cards[i].Samples = append(cards[i].Samples, offsetSamples(old.Samples, offset, prefix)...)
				}
			}
		}
		if err := s.store.SaveSpeaker(cards[i]); err != nil {
			t.Fatal(err)
		}
	}
	return merged
}

func moveFirstMergedFragment(t *testing.T, s *Server, meeting model.Meeting) {
	t.Helper()
	cards := getFragmentCards(t, s, meeting.UID)
	var fragment, target string
	for _, card := range cards {
		if card.DisplayName == "Alice" {
			fragment = card.Fragments[0].ID
		}
		if card.DisplayName == "Bob" {
			target = card.ID
		}
	}
	segments, err := s.store.TranscriptSegments(meeting.UID)
	if err != nil {
		t.Fatal(err)
	}
	canonical := segments[0].ID
	rr := patchSpeakers(t, s, meeting.UID, fmt.Sprintf(`{"assignments":{%q:%q}}`, fragment, target))
	if rr.Code != http.StatusOK {
		t.Fatalf("move GET fragment %s: %d %s", fragment, rr.Code, rr.Body.String())
	}
	after, err := s.store.TranscriptSegments(meeting.UID)
	if err != nil {
		t.Fatal(err)
	}
	if after[0].ID != canonical || after[0].SpeakerID != target || after[0].Text != segments[0].Text {
		t.Fatalf("wrong moved segment: before=%+v after=%+v", segments[0], after[0])
	}
	if !strings.Contains(rr.Body.String(), "Bob: First participant") {
		t.Fatalf("transcript not updated: %s", rr.Body.String())
	}
	assertCanonicalFragmentCards(t, s, meeting)
}

func TestMergedFragmentsGETThenMove(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		t.Run(fmt.Sprintf("legacy=%t", legacy), func(t *testing.T) {
			s, _ := newIntegrationServer(t)
			start := time.Date(2026, 10, 13, 9, 0, 0, 0, time.UTC)
			a := mergedFragmentSource(t, s, "a", start)
			b := mergedFragmentSource(t, s, "b", start.Add(time.Minute))
			var merged model.Meeting
			if legacy {
				merged = legacyFragmentMerge(t, s, a, b)
			} else {
				merged = mergeFragmentMeetings(t, s, a, b)
				assertCanonicalFragmentCards(t, s, merged)
			}
			moveFirstMergedFragment(t, s, merged)
		})
	}
}

func TestNestedMergedFragmentsGETThenMove(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		t.Run(fmt.Sprintf("legacy=%t", legacy), func(t *testing.T) {
			s, _ := newIntegrationServer(t)
			start := time.Date(2026, 10, 13, 9, 0, 0, 0, time.UTC)
			merged := mergedFragmentSource(t, s, "first", start)
			for depth := 1; depth <= 3; depth++ {
				next := mergedFragmentSource(t, s, fmt.Sprintf("next-%d", depth), start.Add(time.Duration(depth)*time.Minute))
				if legacy {
					merged = legacyFragmentMerge(t, s, merged, next)
				} else {
					merged = mergeFragmentMeetings(t, s, merged, next)
					assertCanonicalFragmentCards(t, s, merged)
				}
			}
			moveFirstMergedFragment(t, s, merged)
		})
	}
}

func TestNewMergeOfLegacyMergedFragments(t *testing.T) {
	s, _ := newIntegrationServer(t)
	start := time.Date(2026, 10, 13, 9, 0, 0, 0, time.UTC)
	a := mergedFragmentSource(t, s, "a", start)
	b := mergedFragmentSource(t, s, "b", start.Add(time.Minute))
	old := legacyFragmentMerge(t, s, a, b)
	c := mergedFragmentSource(t, s, "c", start.Add(2*time.Minute))
	merged := mergeFragmentMeetings(t, s, old, c)
	assertCanonicalFragmentCards(t, s, merged)
	moveFirstMergedFragment(t, s, merged)
}

func TestLegacyMergedFragmentValidationLeavesStateUntouched(t *testing.T) {
	for _, name := range []string{"unknown", "suffix only", "unexposed alias", "wrong target", "cross stream", "conflicting aliases", "metadata mismatch", "ambiguous alias", "duplicate canonical"} {
		t.Run(name, func(t *testing.T) {
			s, _ := newIntegrationServer(t)
			start := time.Date(2026, 10, 13, 9, 0, 0, 0, time.UTC)
			a := mergedFragmentSource(t, s, "a", start)
			b := mergedFragmentSource(t, s, "b", start.Add(time.Minute))
			merged := legacyFragmentMerge(t, s, a, b)
			cards := getFragmentCards(t, s, merged.UID)
			var alice model.Speaker
			var target, mic string
			for _, card := range cards {
				switch card.DisplayName {
				case "Alice":
					alice = card
				case "Bob":
					target = card.ID
				case "Owner":
					mic = card.ID
				}
			}
			segments, err := s.store.TranscriptSegments(merged.UID)
			if err != nil {
				t.Fatal(err)
			}
			fragment := alice.Fragments[0].ID
			assignments := map[string]string{fragment: target}
			switch name {
			case "unknown":
				assignments["0-missing"] = target
			case "suffix only":
				assignments["01a255e6-611e-716c-9322-4016942d3bf9"] = target
			case "unexposed alias":
				alice.Fragments = alice.Fragments[1:]
				if err := s.store.SaveSpeaker(alice); err != nil {
					t.Fatal(err)
				}
			case "wrong target":
				assignments[fragment] = "missing"
			case "cross stream":
				assignments[fragment] = mic
			case "conflicting aliases":
				assignments[segments[0].ID] = alice.ID
			case "metadata mismatch":
				alice.Fragments[0].Text = "not this segment"
				if err := s.store.SaveSpeaker(alice); err != nil {
					t.Fatal(err)
				}
			case "ambiguous alias", "duplicate canonical":
				duplicate := segments[0]
				if name == "ambiguous alias" {
					duplicate.ID = "0-99-01a255e6-611e-716c-9322-4016942d3bf9"
				} else {
					assignments = map[string]string{duplicate.ID: target}
				}
				segments = append(segments, duplicate)
				if err := s.store.SaveTranscriptSegments(merged.UID, segments); err != nil {
					t.Fatal(err)
				}
			}
			beforeMeeting, err := s.store.Meeting(merged.UID)
			if err != nil {
				t.Fatal(err)
			}
			beforeCards := getFragmentCards(t, s, merged.UID)
			beforeArtifacts, err := s.store.Artifacts(merged.UID)
			if err != nil {
				t.Fatal(err)
			}
			files := make(map[string][]byte)
			for _, artifact := range beforeArtifacts {
				data, err := os.ReadFile(artifact.Path)
				if err != nil {
					t.Fatal(err)
				}
				files[artifact.Path] = data
			}
			body, err := json.Marshal(map[string]any{"names": map[string]string{target: "Not saved"}, "assignments": assignments, "create": []speakerCreate{{ID: "NEW", DisplayName: "Not saved", Source: "system"}}})
			if err != nil {
				t.Fatal(err)
			}
			rr := patchSpeakers(t, s, merged.UID, string(body))
			if rr.Code != http.StatusBadRequest {
				t.Fatalf("invalid move: %d %s", rr.Code, rr.Body.String())
			}
			afterMeeting, err := s.store.Meeting(merged.UID)
			if err != nil {
				t.Fatal(err)
			}
			afterSegments, err := s.store.TranscriptSegments(merged.UID)
			if err != nil {
				t.Fatal(err)
			}
			afterArtifacts, err := s.store.Artifacts(merged.UID)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(beforeMeeting, afterMeeting) || !reflect.DeepEqual(segments, afterSegments) || !reflect.DeepEqual(beforeCards, getFragmentCards(t, s, merged.UID)) || !reflect.DeepEqual(beforeArtifacts, afterArtifacts) {
				t.Fatal("rejected batch changed persisted state")
			}
			for path, before := range files {
				after, err := os.ReadFile(path)
				if err != nil || !bytes.Equal(before, after) {
					t.Fatalf("artifact changed: %s: %v", path, err)
				}
			}
		})
	}
}

func TestLegacyAliasesRestrictedToMergedMeetings(t *testing.T) {
	segment := model.Segment{ID: "0-0-original", SpeakerID: "speaker", Source: "system", StartMS: 1, EndMS: 2, Text: "Text"}
	card := model.Speaker{ID: "speaker", Source: "system", Fragments: []model.Sample{{ID: "0-original", Source: "system", StartMS: 1, EndMS: 2, Text: "Text"}}}
	for _, source := range []string{"", "recorded", "imported"} {
		index := speakerFragmentIndex(model.Meeting{Source: source}, []model.Segment{segment}, []model.Speaker{card})
		if _, ok := index["0-original"]; ok {
			t.Fatalf("legacy alias accepted for source %q", source)
		}
	}
}
