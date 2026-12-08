package server

import (
	"strings"
	"testing"

	"localmeetassist/internal/model"
)

func TestNormalizeTranscriptionInfoPreservesRealWarnings(t *testing.T) {
	const system = "removed 24 mass repetitions of a short Whisper hypothesis in the system transcript."
	const mixed = "removed 17 mass repetitions of a short Whisper hypothesis in the mixed transcript."
	const micTokens = "collapsed 4 repeated token runs inside Whisper hypotheses in the microphone transcript."
	const sysTokens = "collapsed 12 repeated token runs inside Whisper hypotheses in the system transcript."
	const mixedTokens = "collapsed 7 repeated token runs inside Whisper hypotheses in the mixed transcript."
	const real = "the system stream was not recognized reliably; the single mixed.wav was used."
	for _, tc := range []struct {
		name, status, message, wantStatus, wantMessage string
		changed                                        int
	}{
		{"system info", "warning", system, "completed", "", 1},
		{"mixed info", "warning", mixed, "completed", "", 1},
		{"microphone token info", "warning", micTokens, "completed", "", 1},
		{"system token info", "warning", sysTokens, "completed", "", 1},
		{"mixed token info", "warning", mixedTokens, "completed", "", 1},
		{"all cleanup infos", "warning", system + "\n" + mixed + "\n" + micTokens + "\n" + sysTokens + "\n" + mixedTokens, "completed", "", 1},
		{"token info with real warning", "warning", micTokens + "\n" + real + "\n" + sysTokens, "warning", real, 1},
		{"do not touch failed token info", "failed", micTokens, "failed", micTokens, 0},
		{"do not touch processing token info", "processing", mixedTokens, "processing", mixedTokens, 0},
		{"do not match embedded token error", "warning", "model failed: " + micTokens, "warning", "model failed: " + micTokens, 0},
		{"both infos", "warning", system + "\n" + mixed, "completed", "", 1},
		{"keep real warning", "warning", system + "\n" + real + "\n" + mixed, "warning", real, 1},
		{"real only", "warning", real, "warning", real, 0},
		{"keep quality warning", "warning", "removed 24 segments of continuous repeated Whisper hallucination in the system transcript.", "warning", "removed 24 segments of continuous repeated Whisper hallucination in the system transcript.", 0},
		{"do not touch failed", "failed", system, "failed", system, 0},
		{"do not touch processing", "processing", system, "processing", system, 0},
		{"do not match embedded error", "warning", "model failed: " + system, "warning", "model failed: " + system, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newI18nTestServer(t, "ru")
			meeting, err := s.store.Meeting("i18n-meeting")
			if err != nil {
				t.Fatal(err)
			}
			meeting.Status, meeting.LastError = tc.status, tc.message
			meeting.Transcript = "unchanged transcript"
			meeting.Metadata = map[string]string{"keep": "value", "transcription_cleanup_info": system}
			if err := s.store.SaveMeeting(meeting); err != nil {
				t.Fatal(err)
			}
			if changed := s.normalizeTranscriptionInfo(); changed != tc.changed {
				t.Fatalf("changed=%d, want %d", changed, tc.changed)
			}
			got, err := s.store.Meeting(meeting.UID)
			if err != nil {
				t.Fatal(err)
			}
			if got.Status != tc.wantStatus || got.LastError != tc.wantMessage || got.Transcript != meeting.Transcript || got.Metadata["keep"] != "value" {
				t.Fatalf("unexpected normalized meeting: %+v", got)
			}
			if tc.changed > 0 {
				if !strings.Contains(got.Metadata["transcription_cleanup_info"], system) || strings.Count(got.Metadata["transcription_cleanup_info"], system) != 1 {
					t.Fatalf("existing information lost or duplicated: %v", got.Metadata)
				}
				for _, info := range []string{system, mixed, micTokens, sysTokens, mixedTokens} {
					if strings.Contains(tc.message, info) && strings.Count(got.Metadata["transcription_cleanup_info"], info) != 1 {
						t.Fatalf("removed notice was lost or duplicated in information: %q, metadata=%v", info, got.Metadata)
					}
				}
			}
			if changed := s.normalizeTranscriptionInfo(); changed != 0 {
				t.Fatal("normalization must be idempotent")
			}
		})
	}
}

func TestNormalizeTranscriptionInfoRunsOnStartup(t *testing.T) {
	for _, info := range []string{
		"removed 24 mass repetitions of a short Whisper hypothesis in the system transcript.",
		"collapsed 4 repeated token runs inside Whisper hypotheses in the microphone transcript.",
		"collapsed 12 repeated token runs inside Whisper hypotheses in the system transcript.",
		"collapsed 7 repeated token runs inside Whisper hypotheses in the mixed transcript.",
	} {
		t.Run(info, func(t *testing.T) {
			s := newI18nTestServer(t, "ru")
			meeting, err := s.store.Meeting("i18n-meeting")
			if err != nil {
				t.Fatal(err)
			}
			meeting.Status, meeting.LastError = "warning", info
			if err := s.store.SaveMeeting(meeting); err != nil {
				t.Fatal(err)
			}
			_ = New(s.config(), s.store, s.logger)
			got, err := s.store.Meeting(meeting.UID)
			if err != nil || got.Status != "completed" || got.LastError != "" {
				t.Fatalf("startup left informational-only warning in meeting: %+v error=%v", got, err)
			}
			if got.Metadata["transcription_cleanup_info"] != info {
				t.Fatalf("startup lost cleanup information: %+v", got.Metadata)
			}
			artifacts, err := s.store.Artifacts(meeting.UID)
			if err != nil || len(artifacts) != 0 {
				t.Fatalf("normalization unexpectedly created artifacts: %v %v", artifacts, err)
			}
		})
	}
}

func TestNormalizeTranscriptionInfoSkipsAnActiveCapture(t *testing.T) {
	s := newBrowserServer(t, "auto")
	meeting := model.Meeting{UID: "active-cleanup", Status: "warning", LastError: "collapsed 4 repeated token runs inside Whisper hypotheses in the microphone transcript."}
	if err := s.store.SaveMeeting(meeting); err != nil {
		t.Fatal(err)
	}
	if _, err := s.recorder.Start(meeting.UID, t.TempDir(), 16000, 1, model.Device{ID: "mic"}, model.Device{ID: "system"}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = s.recorder.Stop(meeting.UID) })
	if changed := s.normalizeTranscriptionInfo(); changed != 0 {
		t.Fatal("normalization must not rewrite a live capture's meeting")
	}
}
