package server

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"localmeetassist/internal/model"
	"localmeetassist/internal/voice"
)

func prepareEnrollmentDiagnostics(t *testing.T, s *Server, meeting model.Meeting, artifact diarizationArtifact, audio bool) {
	t.Helper()
	cfg := s.config()
	cfg.Diarization.RememberSpeakers = true
	s.setConfig(cfg)
	path := filepath.Join(s.meetingDir(meeting), "transcript", "diarization.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(artifact)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.store.SaveArtifact(model.Artifact{UID: "diagnostic-diarization", MeetingUID: meeting.UID, Type: "diarization_json", Path: path}); err != nil {
		t.Fatal(err)
	}
	if audio {
		path := filepath.Join(s.meetingDir(meeting), "audio", "system.wav")
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		// These paths either select no samples, fail before decoding, or exercise
		// a rejected invalid WAV; no model/runtime dependency is needed.
		if err := os.WriteFile(path, make([]byte, 45), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestVoiceEnrollmentWarningDetailsKeepEverySpeakerAndCode(t *testing.T) {
	codes := []string{
		voice.WarnNoCleanSamples, voice.WarnSomeSamplesRejected,
		voice.WarnProfileNeedsQualifier, voice.WarnAlreadyEnoughSamples,
		voice.WarnInconsistentSamples, "enrollment_failed",
	}
	var summary voiceEnrollmentSummary
	for _, id := range []string{"SPEAKER_00", "SPEAKER_01"} {
		// Same names must not collapse diagnostics for different IDs.
		speaker := model.Speaker{ID: id, DisplayName: "  Иван  "}
		summary.addSpeakerWarnings(speaker, codes...)
		summary.addSpeakerWarnings(speaker, codes...)
	}
	summary.Warnings = uniqueStrings(summary.Warnings)
	if !reflect.DeepEqual(summary.Warnings, codes) {
		t.Fatalf("legacy codes=%v, want %v", summary.Warnings, codes)
	}
	if len(summary.WarningDetails) != 2*len(codes) {
		t.Fatalf("details=%+v", summary.WarningDetails)
	}
	for i, detail := range summary.WarningDetails {
		id := []string{"SPEAKER_00", "SPEAKER_01"}[i/len(codes)]
		if detail.SpeakerID != id || detail.SpeakerName != "Иван" || detail.Code != codes[i%len(codes)] {
			t.Fatalf("detail[%d]=%+v", i, detail)
		}
	}
	data, err := json.Marshal(summary)
	if err != nil {
		t.Fatal(err)
	}
	var payload struct {
		Warnings       []string            `json:"warnings"`
		WarningDetails []map[string]string `json:"warning_details"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(payload.Warnings, codes) || len(payload.WarningDetails[0]) != 3 || !reflect.DeepEqual(payload.WarningDetails[0], map[string]string{"speaker_id": "SPEAKER_00", "speaker_name": "Иван", "code": codes[0]}) {
		t.Fatalf("unexpected wire format: %s", data)
	}
}

func TestVoiceEnrollmentResponseIncludesSpeakerWarningDetails(t *testing.T) {
	s, _, meeting := newSpeakerServer(t)
	prepareEnrollmentDiagnostics(t, s, meeting, diarizationArtifact{AudioSource: "system"}, true)
	rr := patchSpeakers(t, s, meeting.UID, `{"names":{"SPEAKER_00":"Иван"},"create":[{"id":"SPEAKER_01","display_name":"Иван","source":"system"}],"confirm":["SPEAKER_01"]}`)
	if rr.Code != 200 {
		t.Fatalf("status=%d: %s", rr.Code, rr.Body.String())
	}
	var payload struct {
		Summary voiceEnrollmentSummary `json:"voice_enrollment"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	want := []voiceEnrollmentWarningDetail{
		{SpeakerID: "SPEAKER_00", SpeakerName: "Иван", Code: voice.WarnNoCleanSamples},
		{SpeakerID: "SPEAKER_01", SpeakerName: "Иван", Code: voice.WarnNoCleanSamples},
	}
	if !reflect.DeepEqual(payload.Summary.WarningDetails, want) || !reflect.DeepEqual(payload.Summary.Warnings, []string{voice.WarnNoCleanSamples}) {
		t.Fatalf("unexpected enrollment response: %s", rr.Body.String())
	}
	jobs, err := s.store.Jobs(meeting.UID)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, job := range jobs {
		if job.Stage == "enrolling" {
			found = true
			for _, detail := range want {
				if !strings.Contains(job.LastError, detail.SpeakerID+" — "+detail.SpeakerName) {
					t.Fatalf("job message lost speaker context: %q", job.LastError)
				}
			}
		}
	}
	if !found {
		t.Fatal("enrollment job was not recorded")
	}
}

func TestVoiceEnrollmentFailureIncludesSpeakerContext(t *testing.T) {
	s, _, meeting := newSpeakerServer(t)
	prepareEnrollmentDiagnostics(t, s, meeting, diarizationArtifact{AudioSource: "system", Candidates: []model.VoiceCandidate{{SpeakerID: "SPEAKER_00", StartMS: 0, EndMS: 4000}}}, true)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	result := s.enrollSpeakers(ctx, meeting, nil, []model.Speaker{{MeetingUID: meeting.UID, ID: "SPEAKER_00", DisplayName: "Иван"}}, map[string]bool{"SPEAKER_00": true}, nil, nil)
	want := []voiceEnrollmentWarningDetail{{SpeakerID: "SPEAKER_00", SpeakerName: "Иван", Code: "enrollment_failed"}}
	if !reflect.DeepEqual(result.Summary.WarningDetails, want) || !reflect.DeepEqual(result.Summary.Warnings, []string{"enrollment_failed"}) {
		t.Fatalf("failed enrollment lost context: %+v", result.Summary)
	}
}

func TestVoiceEnrollmentRejectedSamplesIncludeSpeakerContext(t *testing.T) {
	s, _, meeting := newSpeakerServer(t)
	prepareEnrollmentDiagnostics(t, s, meeting, diarizationArtifact{AudioSource: "system", Candidates: []model.VoiceCandidate{{SpeakerID: "SPEAKER_00", StartMS: 0, EndMS: 4000}}}, true)
	result := s.enrollSpeakers(context.Background(), meeting, nil, []model.Speaker{{MeetingUID: meeting.UID, ID: "SPEAKER_00", DisplayName: "Иван"}}, map[string]bool{"SPEAKER_00": true}, nil, nil)
	want := []voiceEnrollmentWarningDetail{
		{SpeakerID: "SPEAKER_00", SpeakerName: "Иван", Code: voice.WarnSomeSamplesRejected},
		{SpeakerID: "SPEAKER_00", SpeakerName: "Иван", Code: voice.WarnNoCleanSamples},
	}
	if !reflect.DeepEqual(result.Summary.WarningDetails, want) {
		t.Fatalf("rejected sample warnings lost context: %+v", result.Summary)
	}
}

func TestVoiceEnrollmentArchivedAudioRemainsMeetingWide(t *testing.T) {
	s, _, meeting := newSpeakerServer(t)
	prepareEnrollmentDiagnostics(t, s, meeting, diarizationArtifact{AudioSource: "system"}, false)
	rr := patchSpeakers(t, s, meeting.UID, `{"names":{"SPEAKER_00":"Иван"}}`)
	if rr.Code != 200 {
		t.Fatalf("status=%d: %s", rr.Code, rr.Body.String())
	}
	var payload struct {
		Summary voiceEnrollmentSummary `json:"voice_enrollment"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if !payload.Summary.Skipped || payload.Summary.Reason != "audio_archived" || !reflect.DeepEqual(payload.Summary.Warnings, []string{voice.WarnAudioUnavailable}) || len(payload.Summary.WarningDetails) != 0 {
		t.Fatalf("archived audio must be meeting-wide: %s", rr.Body.String())
	}
	if strings.Contains(rr.Body.String(), "warning_details") {
		t.Fatalf("empty warning details should be omitted: %s", rr.Body.String())
	}
}

func TestVoiceEnrollmentJobMessageKeepsContextAlongsideGlobalWarnings(t *testing.T) {
	var summary voiceEnrollmentSummary
	summary.addSpeakerWarnings(model.Speaker{ID: "SPEAKER_00", DisplayName: "Иван"}, voice.WarnInconsistentSamples, "enrollment_failed", voice.WarnAudioUnavailable)
	summary.Skipped = true
	summary.Reason = "audio_archived"
	message := voiceEnrollmentJobMessage(summary)
	want := "audio is archived; voice enrollment is unavailable, inconsistent_samples (speaker: SPEAKER_00 — Иван), enrollment_failed (speaker: SPEAKER_00 — Иван)"
	if message != want || len(summary.WarningDetails) != 2 {
		t.Fatalf("message=%q, details=%+v", message, summary.WarningDetails)
	}
	if got := voiceEnrollmentJobMessage(voiceEnrollmentSummary{Warnings: []string{"legacy_warning"}}); got != "legacy_warning" {
		t.Fatalf("legacy-only job message=%q", got)
	}
}
