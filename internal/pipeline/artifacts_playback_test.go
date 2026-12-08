package pipeline

import (
	"context"
	"testing"
	"time"

	"localmeetassist/internal/model"
)

type playbackBlockingTranscriber struct{ entered, release chan struct{} }

func (b *playbackBlockingTranscriber) Transcribe(ctx context.Context, _ string, source string) ([]model.Segment, error) {
	select {
	case b.entered <- struct{}{}:
	default:
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-b.release:
	}
	return []model.Segment{{Source: source, StartMS: 0, EndMS: 100, Text: "Speech"}}, nil
}

func TestOriginalArtifactsRegisteredBeforeAsyncTranscription(t *testing.T) {
	r, m, _ := newWhisperCleanupStatusRunner(t, "microphone")
	m.Status = "processing"
	now := time.Now()
	m.FinishedAt = &now
	if err := r.store.SaveMeeting(m); err != nil {
		t.Fatal(err)
	}
	b := &playbackBlockingTranscriber{entered: make(chan struct{}, 1), release: make(chan struct{})}
	done := make(chan error, 1)
	go func() { done <- r.runWithTranscriber(context.Background(), m.UID, runPlan{transcription: true}, b) }()
	defer func() {
		close(b.release)
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("pipeline did not finish")
		}
	}()
	select {
	case <-b.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("ASR did not start")
	}
	artifacts, err := r.store.Artifacts(m.UID)
	if err != nil || len(artifacts) != 2 {
		t.Fatalf("originals unavailable during ASR: %+v error=%v", artifacts, err)
	}
	for _, a := range artifacts {
		if a.Type != "mic_wav" && a.Type != "system_wav" {
			t.Fatalf("unexpected artifact: %+v", a)
		}
	}
	if err := r.RegisterSourceArtifacts(m.UID); err != nil {
		t.Fatal(err)
	}
	again, err := r.store.Artifacts(m.UID)
	if err != nil || len(again) != 2 {
		t.Fatalf("duplicates: %+v error=%v", again, err)
	}
	for i := range artifacts {
		if artifacts[i].UID != again[i].UID {
			t.Fatal("registration rotated artifact URL")
		}
	}
}

func TestSourceArtifactsRestoredMixedIsNotSeparateAudio(t *testing.T) {
	r, m, _ := newWhisperCleanupStatusRunner(t, "mixed")
	m.Metadata["audio_restored_from_mixed"] = "true"
	if err := r.store.SaveMeeting(m); err != nil {
		t.Fatal(err)
	}
	if err := r.RegisterSourceArtifacts(m.UID); err != nil {
		t.Fatal(err)
	}
	artifacts, err := r.store.Artifacts(m.UID)
	if err != nil || len(artifacts) != 1 || artifacts[0].Type != "mixed_wav" {
		t.Fatalf("synthetic tracks mislabeled: %+v %v", artifacts, err)
	}
}
