package server

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"localmeetassist/internal/model"
)

func TestProcessingArtifactsBackfillFinalizedSources(t *testing.T) {
	s := newI18nTestServer(t, "ru")
	m, err := s.store.Meeting("i18n-meeting")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	m.Status, m.FinishedAt = "processing", &now
	if err := s.store.SaveMeeting(m); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"microphone.wav", "system.wav"} {
		writeReconcileTestWAV(t, filepath.Join(s.meetingDir(m), "audio", file))
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := s.liveArtifacts(m.UID); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	artifacts, err := s.liveArtifacts(m.UID)
	if err != nil || len(artifacts) != 2 {
		t.Fatalf("artifacts=%+v error=%v", artifacts, err)
	}
	for _, a := range artifacts {
		if (a.Type != "mic_wav" && a.Type != "system_wav") || a.MIMEType != "audio/wav" || a.SHA256 == "" || a.SizeBytes <= 44 {
			t.Fatalf("bad audio artifact: %+v", a)
		}
		w := httptest.NewRecorder()
		s.artifactDownload(w, httptest.NewRequest(http.MethodGet, "/", nil), m.UID, a.UID)
		if w.Code != http.StatusOK || w.Body.Len() != int(a.SizeBytes) {
			t.Fatalf("download: %d bytes=%d", w.Code, w.Body.Len())
		}
		denied := httptest.NewRecorder()
		s.artifactDownload(denied, httptest.NewRequest(http.MethodGet, "/", nil), "another-meeting", a.UID)
		if denied.Code != http.StatusNotFound {
			t.Fatalf("cross-meeting download=%d", denied.Code)
		}
	}
	again, err := s.liveArtifacts(m.UID)
	if err != nil || len(again) != len(artifacts) {
		t.Fatalf("repeated listing: %v %v", again, err)
	}
	for i := range artifacts {
		if artifacts[i].UID != again[i].UID {
			t.Fatal("artifact URL changed on listing")
		}
	}
}

func TestProcessingArtifactsDoNotExposeUnfinalizedSources(t *testing.T) {
	for _, status := range []string{"recording", "starting", "processing"} {
		t.Run(status, func(t *testing.T) {
			s := newI18nTestServer(t, "ru")
			m, _ := s.store.Meeting("i18n-meeting")
			m.Status, m.FinishedAt = status, nil
			if err := s.store.SaveMeeting(m); err != nil {
				t.Fatal(err)
			}
			writeReconcileTestWAV(t, filepath.Join(s.meetingDir(m), "audio", "microphone.wav"))
			artifacts, err := s.liveArtifacts(m.UID)
			if err != nil || len(artifacts) != 0 {
				t.Fatalf("unfinalized artifacts=%v error=%v", artifacts, err)
			}
		})
	}
}

func TestProcessingArtifactsSkipActiveCaptureDespiteStoredState(t *testing.T) {
	s := newBrowserServer(t, "auto")
	now := time.Now()
	m := model.Meeting{UID: "active-source-artifacts", StartedAt: now, Status: "processing", FinishedAt: &now}
	if err := s.store.SaveMeeting(m); err != nil {
		t.Fatal(err)
	}
	if _, err := s.recorder.Start(m.UID, s.meetingDir(m), 16000, 1, model.Device{ID: "mic"}, model.Device{ID: "system"}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = s.recorder.Stop(m.UID) })
	artifacts, err := s.liveArtifacts(m.UID)
	if err != nil || len(artifacts) != 0 {
		t.Fatalf("live writer artifacts=%v error=%v", artifacts, err)
	}
}

func TestProcessingArtifactsRejectEscapingSymlink(t *testing.T) {
	s := newI18nTestServer(t, "ru")
	m, _ := s.store.Meeting("i18n-meeting")
	now := time.Now()
	m.Status, m.FinishedAt = "processing", &now
	if err := s.store.SaveMeeting(m); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "outside.wav")
	writeReconcileTestWAV(t, outside)
	dir := filepath.Join(s.meetingDir(m), "audio")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "microphone.wav")); err != nil {
		t.Fatal(err)
	}
	artifacts, err := s.liveArtifacts(m.UID)
	if err != nil || len(artifacts) != 0 {
		t.Fatalf("escaped artifacts=%v error=%v", artifacts, err)
	}
	if _, err := os.Stat(outside); err != nil {
		t.Fatalf("source data changed: %v", err)
	}
}
