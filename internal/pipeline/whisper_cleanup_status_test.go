package pipeline

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"localmeetassist/internal/config"
	"localmeetassist/internal/model"
	"localmeetassist/internal/store"
)

// scriptedCleanupTranscriber exercises the real orchestration, filters, artifact
// persistence and final status without loading Whisper or native model runtimes.
type scriptedCleanupTranscriber struct {
	segments map[string][]model.Segment
	errors   map[string]error
	calls    []string
}

func (s *scriptedCleanupTranscriber) Transcribe(_ context.Context, _ string, source string) ([]model.Segment, error) {
	s.calls = append(s.calls, source)
	return append([]model.Segment(nil), s.segments[source]...), s.errors[source]
}

func newWhisperCleanupStatusRunner(t *testing.T, source string) (*Runner, model.Meeting, *bytes.Buffer) {
	t.Helper()
	cfg := config.Defaults()
	cfg.App.DataDir = t.TempDir()
	cfg.Storage.DatabasePath = filepath.Join(cfg.App.DataDir, "database", "meetings.db")
	cfg.Storage.AudioAfterProcessing = "wav"
	cfg.Transcription.Engine = "mock"
	cfg.Transcription.SourceMode = "auto"
	cfg.Transcription.MixedFallbackEnabled = true
	cfg.Audio.EchoCancellation = "off"
	cfg.Diarization.RememberSpeakers = false
	st, err := store.Open(cfg.Storage.DatabasePath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	started := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	meeting := model.Meeting{
		UID: "whisper-cleanup-status", Title: "Whisper cleanup", StartedAt: started,
		Status: "warning", LastError: "previous processing warning", CreatedAt: started, UpdatedAt: started,
		Metadata: map[string]string{"audio_import_sources": source},
	}
	if source == "mixed" {
		cfg.Transcription.SourceMode = "mixed"
	}
	if err := st.SaveMeeting(meeting); err != nil {
		t.Fatal(err)
	}
	var diagnostics bytes.Buffer
	runner := NewWithLogger(cfg, st, log.New(&diagnostics, "", 0))
	createTestWAVs(t, filepath.Join(runner.meetingDir(meeting), "audio"))
	return runner, meeting, &diagnostics
}

func massRepetitionSegments(source string, unique int) []model.Segment {
	segments := make([]model.Segment, 0, 26+unique)
	for index := 0; index < 26; index++ {
		start := int64(index * 1000)
		segments = append(segments, model.Segment{StartMS: start, EndMS: start + 900, Source: source, Text: "Корректор субтитров"})
	}
	for index := 0; index < unique; index++ {
		start := int64(30000 + index*1000)
		segments = append(segments, model.Segment{StartMS: start, EndMS: start + 900, Source: source, Text: fmt.Sprintf("Обсуждаем уникальный пункт %d", index)})
	}
	return segments
}

func assertNoMassRepetitionWarning(t *testing.T, meeting model.Meeting) {
	t.Helper()
	if strings.Contains(meeting.LastError, "mass repetitions") || strings.Contains(meeting.LastError, "previous processing warning") {
		t.Fatalf("informational cleanup or stale warning leaked into LastError: %q", meeting.LastError)
	}
}

func TestPipelineMassRepetitionCleanupIsInformational(t *testing.T) {
	for _, source := range []string{"system", "mixed"} {
		t.Run(source, func(t *testing.T) {
			runner, meeting, diagnostics := newWhisperCleanupStatusRunner(t, source)
			transcriber := &scriptedCleanupTranscriber{segments: map[string][]model.Segment{source: massRepetitionSegments(source, 30)}}
			if err := runner.runWithTranscriber(context.Background(), meeting.UID, runPlan{transcription: true}, transcriber); err != nil {
				t.Fatal(err)
			}
			got, err := runner.store.Meeting(meeting.UID)
			if err != nil {
				t.Fatal(err)
			}
			if got.Status != "completed" || got.ProcessingStage != "completed" || got.LastError != "" {
				t.Fatalf("successful cleanup must not degrade meeting status: %+v", got)
			}
			if strings.Count(got.Transcript, "Корректор субтитров") != 2 || !strings.Contains(got.Transcript, "Обсуждаем уникальный пункт 29") {
				t.Fatalf("cleanup changed the wrong transcript content: %q", got.Transcript)
			}
			if strings.Join(transcriber.calls, ",") != source {
				t.Fatalf("unexpected transcription/fallback calls: %v", transcriber.calls)
			}
			wantLog := fmt.Sprintf("transcription repeated hallucinations removed uid=%s source=%s dropped=24", meeting.UID, source)
			if !strings.Contains(diagnostics.String(), wantLog) || !strings.Contains(diagnostics.String(), "status=completed speakers=1 warnings=0") {
				t.Fatalf("cleanup diagnostics were lost or promoted to warning: %s", diagnostics.String())
			}
			jobs, err := runner.store.Jobs(meeting.UID)
			if err != nil {
				t.Fatal(err)
			}
			transcriptionCompleted := false
			for _, job := range jobs {
				if job.Stage == "transcribing" {
					transcriptionCompleted = job.Status == "completed" && job.LastError == ""
				}
			}
			if !transcriptionCompleted {
				t.Fatalf("transcription job retained an informational error: %+v", jobs)
			}
			artifacts, err := runner.store.Artifacts(meeting.UID)
			if err != nil {
				t.Fatal(err)
			}
			rawFound, metadataFound := false, false
			for _, artifact := range artifacts {
				switch artifact.Type {
				case source + "_transcript_json":
					rawFound = true
					data, err := os.ReadFile(artifact.Path)
					if err != nil {
						t.Fatal(err)
					}
					var raw struct{ Segments []model.Segment }
					if err := json.Unmarshal(data, &raw); err != nil {
						t.Fatal(err)
					}
					if len(raw.Segments) != 32 {
						t.Fatalf("cleaned raw transcript segments=%d, want 32", len(raw.Segments))
					}
				case "metadata":
					metadataFound = true
					data, err := os.ReadFile(artifact.Path)
					if err != nil {
						t.Fatal(err)
					}
					var saved model.Meeting
					if err := json.Unmarshal(data, &saved); err != nil {
						t.Fatal(err)
					}
					if saved.Status != "completed" || saved.LastError != "" {
						t.Fatalf("metadata would restore a false warning: %+v", saved)
					}
				}
			}
			if !rawFound || !metadataFound {
				t.Fatalf("pipeline artifacts missing: raw=%t metadata=%t", rawFound, metadataFound)
			}
		})
	}
}

func TestPipelineMassRepetitionCleanupDoesNotHideQualityWarnings(t *testing.T) {
	for _, source := range []string{"system", "mixed"} {
		t.Run(source, func(t *testing.T) {
			runner, meeting, diagnostics := newWhisperCleanupStatusRunner(t, source)
			segments := massRepetitionSegments(source, 30)
			// Removing a whole run of degenerate segments still signals a real
			// quality problem, unlike repairing tokens inside one hypothesis.
			for index := 0; index < 4; index++ {
				start := int64(70000 + index*1000)
				segments = append(segments, model.Segment{StartMS: start, EndMS: start + 900, Source: source, Text: "у у продолжение"})
			}
			transcriber := &scriptedCleanupTranscriber{segments: map[string][]model.Segment{source: segments}}
			if err := runner.runWithTranscriber(context.Background(), meeting.UID, runPlan{transcription: true}, transcriber); err != nil {
				t.Fatal(err)
			}
			got, err := runner.store.Meeting(meeting.UID)
			if err != nil {
				t.Fatal(err)
			}
			if got.Status != "warning" || !strings.Contains(got.LastError, "removed 4 segments of continuous repeated Whisper hallucination") {
				t.Fatalf("real segment-removal quality warning was hidden: %+v", got)
			}
			assertNoMassRepetitionWarning(t, got)
			if !strings.Contains(diagnostics.String(), "source="+source+" dropped=24") {
				t.Fatalf("mass cleanup diagnostics missing alongside real warning: %s", diagnostics.String())
			}
		})
	}
}

func TestPipelineTokenRepetitionCleanupIsInformational(t *testing.T) {
	for _, source := range []string{"microphone", "system", "mixed"} {
		t.Run(source, func(t *testing.T) {
			runner, meeting, diagnostics := newWhisperCleanupStatusRunner(t, source)
			runner.cfg.Transcription.MixedFallbackEnabled = false
			transcriber := &scriptedCleanupTranscriber{segments: map[string][]model.Segment{source: {
				{StartMS: 0, EndMS: 1000, Source: source, Text: "у у у у у у продолжение"},
				{StartMS: 2000, EndMS: 3000, Source: source, Text: "Решили сохранить результат"},
			}}}
			if err := runner.runWithTranscriber(context.Background(), meeting.UID, runPlan{transcription: true}, transcriber); err != nil {
				t.Fatal(err)
			}
			got, err := runner.store.Meeting(meeting.UID)
			if err != nil {
				t.Fatal(err)
			}
			if got.Status != "completed" || got.ProcessingStage != "completed" || got.LastError != "" {
				t.Fatalf("successful token cleanup must not degrade meeting status: %+v", got)
			}
			if !strings.Contains(got.Transcript, "у у продолжение") || strings.Contains(got.Transcript, "у у у") || !strings.Contains(got.Transcript, "Решили сохранить результат") {
				t.Fatalf("token cleanup damaged the transcript: %q", got.Transcript)
			}
			if strings.Join(transcriber.calls, ",") != source {
				t.Fatalf("unexpected transcription/fallback calls: %v", transcriber.calls)
			}
			wantLog := fmt.Sprintf("transcription repeated tokens collapsed uid=%s source=%s dropped_tokens=4", meeting.UID, source)
			if !strings.Contains(diagnostics.String(), wantLog) {
				t.Fatalf("informational cleanup diagnostics missing: %s", diagnostics.String())
			}
			jobs, err := runner.store.Jobs(meeting.UID)
			if err != nil {
				t.Fatal(err)
			}
			for _, job := range jobs {
				if job.Stage == "transcribing" && (job.Status != "completed" || job.LastError != "") {
					t.Fatalf("transcription job retained a cleanup warning: %+v", job)
				}
			}
			artifacts, err := runner.store.Artifacts(meeting.UID)
			if err != nil {
				t.Fatal(err)
			}
			rawFound, metadataFound := false, false
			for _, artifact := range artifacts {
				if artifact.Type != source+"_transcript_json" && artifact.Type != "metadata" {
					continue
				}
				data, err := os.ReadFile(artifact.Path)
				if err != nil {
					t.Fatal(err)
				}
				if artifact.Type == "metadata" {
					metadataFound = true
					var saved model.Meeting
					if err := json.Unmarshal(data, &saved); err != nil {
						t.Fatal(err)
					}
					if saved.Status != "completed" || saved.LastError != "" {
						t.Fatalf("metadata retained a false warning: %+v", saved)
					}
				} else {
					rawFound = true
					var raw struct{ Segments []model.Segment }
					if err := json.Unmarshal(data, &raw); err != nil {
						t.Fatal(err)
					}
					if len(raw.Segments) != 2 || raw.Segments[0].Text != "у у продолжение" {
						t.Fatalf("raw transcript was not cleaned correctly: %+v", raw.Segments)
					}
				}
			}
			if !rawFound || !metadataFound {
				t.Fatalf("pipeline artifacts missing: raw=%t metadata=%t", rawFound, metadataFound)
			}
		})
	}
}

func TestPipelineTokenRepetitionCleanupKeepsRealErrors(t *testing.T) {
	runner, meeting, diagnostics := newWhisperCleanupStatusRunner(t, "microphone")
	runner.cfg.Transcription.SourceMode = "separate"
	runner.cfg.Transcription.MixedFallbackEnabled = false
	delete(meeting.Metadata, "audio_import_sources")
	if err := runner.store.SaveMeeting(meeting); err != nil {
		t.Fatal(err)
	}
	transcriber := &scriptedCleanupTranscriber{
		segments: map[string][]model.Segment{"microphone": {{StartMS: 0, EndMS: 1000, Source: "microphone", Text: "у у у у у у продолжение"}}},
		errors:   map[string]error{"system": errors.New("ASR backend unavailable")},
	}
	if err := runner.runWithTranscriber(context.Background(), meeting.UID, runPlan{transcription: true}, transcriber); err != nil {
		t.Fatal(err)
	}
	got, err := runner.store.Meeting(meeting.UID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "warning" || got.LastError != "system audio transcription failed: ASR backend unavailable" {
		t.Fatalf("real ASR failure was hidden or token cleanup leaked into warnings: %+v", got)
	}
	if !strings.Contains(diagnostics.String(), "source=microphone dropped_tokens=4") {
		t.Fatalf("microphone cleanup diagnostics were lost: %s", diagnostics.String())
	}
}

func TestPipelineMassRepetitionCleanupKeepsUnreliableSystemFallbackWarning(t *testing.T) {
	runner, meeting, diagnostics := newWhisperCleanupStatusRunner(t, "system")
	transcriber := &scriptedCleanupTranscriber{segments: map[string][]model.Segment{
		"system": massRepetitionSegments("system", 1), // Repetition dominates: auto fallback is still warranted.
		"mixed":  {{StartMS: 0, EndMS: 1000, Source: "mixed", Text: "Распознанная речь из общего потока"}},
	}}
	if err := runner.runWithTranscriber(context.Background(), meeting.UID, runPlan{transcription: true}, transcriber); err != nil {
		t.Fatal(err)
	}
	got, err := runner.store.Meeting(meeting.UID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "warning" || !strings.Contains(got.LastError, "the system stream was not recognized reliably") {
		t.Fatalf("fallback quality warning was hidden: %+v", got)
	}
	assertNoMassRepetitionWarning(t, got)
	if strings.Join(transcriber.calls, ",") != "system,mixed" || !strings.Contains(diagnostics.String(), "source=system dropped=24") {
		t.Fatalf("unexpected fallback calls or diagnostics: calls=%v logs=%s", transcriber.calls, diagnostics.String())
	}
}

func TestPipelineMassRepetitionCleanupKeepsTranscriptionFailures(t *testing.T) {
	runner, meeting, _ := newWhisperCleanupStatusRunner(t, "system")
	runner.cfg.Transcription.MixedFallbackEnabled = false
	transcriber := &scriptedCleanupTranscriber{errors: map[string]error{"system": errors.New("ASR backend unavailable")}}
	if err := runner.runWithTranscriber(context.Background(), meeting.UID, runPlan{transcription: true}, transcriber); err != nil {
		t.Fatal(err)
	}
	got, err := runner.store.Meeting(meeting.UID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "warning" || got.LastError != "system audio transcription failed: ASR backend unavailable" {
		t.Fatalf("real ASR failure was hidden: %+v", got)
	}
}
