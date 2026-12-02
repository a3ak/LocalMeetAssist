package server

import (
	"bytes"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"localmeetassist/internal/audio"
	"localmeetassist/internal/config"
	"localmeetassist/internal/model"
	"localmeetassist/internal/recording"
	"localmeetassist/internal/store"
)

func newSplitEligibilityServer(t *testing.T, status string, finished bool) (*Server, model.Meeting) {
	t.Helper()
	cfg := config.Defaults()
	cfg.App.DataDir = t.TempDir()
	cfg.Storage.DatabasePath = filepath.Join(cfg.App.DataDir, "database", "meetings.db")
	st, err := store.Open(cfg.Storage.DatabasePath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	started := time.Now().Add(-3 * time.Minute)
	meeting := model.Meeting{UID: "split-eligibility", Title: "Finalized recording", StartedAt: started,
		DurationMS: 180000, Status: status, ProcessingStage: "queued", Transcript: "[00:00] SPEAKER_00: hello",
		CreatedAt: started, UpdatedAt: started}
	if finished {
		at := started.Add(3 * time.Minute)
		meeting.FinishedAt = &at
	}
	if err := st.SaveMeeting(meeting); err != nil {
		t.Fatal(err)
	}
	return New(cfg, st, log.New(io.Discard, "", 0)), meeting
}

func splitEligibilityRequest(t *testing.T, s *Server, uid, endpoint string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/meetings/"+uid+"/"+endpoint, bytes.NewBufferString(`{"split_ms":90000}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Meeting-Token", s.token)
	rr := httptest.NewRecorder()
	s.Handler().ServeHTTP(rr, req)
	return rr
}

func assertSplitDetailRecordingActive(t *testing.T, s *Server, uid string, want bool) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/meetings/"+uid, nil)
	req.Header.Set("X-Meeting-Token", s.token)
	rr := httptest.NewRecorder()
	s.Handler().ServeHTTP(rr, req)
	var detail struct {
		RecordingActive *bool `json:"recording_active"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if rr.Code != http.StatusOK || detail.RecordingActive == nil || *detail.RecordingActive != want {
		t.Fatalf("detail recording_active must be %t: %d %s", want, rr.Code, rr.Body.String())
	}
}

func addSplitEligibilityPreviewAudio(t *testing.T, s *Server, meeting model.Meeting) {
	t.Helper()
	path := filepath.Join(s.meetingDir(meeting), "audio", "mixed.wav")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	writer, err := audio.NewWAVWriter(path, 16000, 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := writer.WritePCM16(make([]byte, 320)); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestSplitEligibilityAcceptsFinalizedRecordingIndependentOfPipelineStatus(t *testing.T) {
	for _, endpoint := range []string{"split", "preview-audio"} {
		for _, status := range []string{"completed", "warning", "failed", "canceled", "processing", "queued"} {
			t.Run(endpoint+"/"+status, func(t *testing.T) {
				s, meeting := newSplitEligibilityServer(t, status, true)
				assertSplitDetailRecordingActive(t, s, meeting.UID, false)
				if endpoint == "preview-audio" {
					addSplitEligibilityPreviewAudio(t, s, meeting)
				}
				rr := splitEligibilityRequest(t, s, meeting.UID, endpoint)
				if rr.Code != http.StatusOK {
					t.Fatalf("finalized %s recording rejected: %d %s", status, rr.Code, rr.Body.String())
				}
				if endpoint == "split" {
					var parts struct{ First, Second model.Meeting }
					if err := json.Unmarshal(rr.Body.Bytes(), &parts); err != nil {
						t.Fatal(err)
					}
					if parts.First.DurationMS != 90000 || parts.Second.DurationMS != 90000 || parts.First.FinishedAt == nil || parts.Second.FinishedAt == nil {
						t.Fatalf("unexpected split result: %+v", parts)
					}
				}
			})
		}
	}
}

func TestSplitEligibilityKeepsLegacyTerminalMeetingsWithoutFinishedAt(t *testing.T) {
	for _, status := range []string{"completed", "warning"} {
		s, meeting := newSplitEligibilityServer(t, status, false)
		if err := s.splitMeetingEligibility(meeting); err != nil {
			t.Fatalf("legacy %s meeting rejected: %v", status, err)
		}
	}
}

func TestSplitEligibilityRejectsUnfinishedOrInvalidFinalization(t *testing.T) {
	for _, endpoint := range []string{"split", "preview-audio"} {
		for _, status := range []string{"created", "failed", "processing", "queued", "starting", "recording"} {
			t.Run(endpoint+"/"+status, func(t *testing.T) {
				// Even a spurious FinishedAt must not authorize recording/starting.
				s, meeting := newSplitEligibilityServer(t, status, status == "starting" || status == "recording")
				rr := splitEligibilityRequest(t, s, meeting.UID, endpoint)
				if rr.Code != http.StatusConflict || !strings.Contains(rr.Body.String(), "only finished recordings can be split") {
					t.Fatalf("unfinished %s: %d %s", status, rr.Code, rr.Body.String())
				}
				stored, err := s.store.Meeting(meeting.UID)
				if err != nil || stored.Status != status {
					t.Fatalf("rejected request changed original: %+v %v", stored, err)
				}
				artifacts, err := s.store.Artifacts(meeting.UID)
				if err != nil || len(artifacts) != 0 {
					t.Fatalf("rejected request wrote artifacts: %+v %v", artifacts, err)
				}
			})
		}
	}
	s, meeting := newSplitEligibilityServer(t, "failed", true)
	for _, finished := range []time.Time{{}, meeting.StartedAt.Add(-time.Millisecond)} {
		meeting.FinishedAt = &finished
		if err := s.splitMeetingEligibility(meeting); err == nil {
			t.Fatalf("invalid FinishedAt authorized split: %+v", meeting)
		}
	}
}

func TestSplitEligibilityRejectsActiveCaptureDespiteFinalizedStoredStatus(t *testing.T) {
	s, meeting := newSplitEligibilityServer(t, "failed", true)
	s.recorder = recording.NewManagerWithBackend(s.config().Audio, log.New(io.Discard, "", 0), serverSyntheticBackend{})
	if _, err := s.recorder.Start(meeting.UID, t.TempDir(), 16000, 1, model.Device{ID: "mic"}, model.Device{ID: "system"}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = s.recorder.Stop(meeting.UID) })
	assertSplitDetailRecordingActive(t, s, meeting.UID, true)
	for _, endpoint := range []string{"split", "preview-audio"} {
		rr := splitEligibilityRequest(t, s, meeting.UID, endpoint)
		if rr.Code != http.StatusConflict || !strings.Contains(rr.Body.String(), "meeting is being recorded") {
			t.Fatalf("active capture accepted by %s: %d %s", endpoint, rr.Code, rr.Body.String())
		}
	}
	if _, err := s.recorder.Stop(meeting.UID); err != nil {
		t.Fatal(err)
	}
	assertSplitDetailRecordingActive(t, s, meeting.UID, false)
}

func TestSplitEligibilityRejectsRunningPipelineIncludingPreview(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(entered)
		select {
		case <-release:
		case <-r.Context().Done():
		}
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"summary"}}]}`)
	}))
	t.Cleanup(llm.Close)
	s, meeting := newSplitEligibilityServer(t, "completed", true)
	cfg := s.config()
	cfg.Summary.Engine = config.EngineOpenAI
	cfg.Summary.BaseURL = llm.URL + "/v1"
	cfg.Summary.Model = "test-model"
	if err := s.pipeline.UpdateConfig(cfg); err != nil {
		t.Fatal(err)
	}
	if err := s.pipeline.StartStage(meeting.UID, "summarizing"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		s.pipeline.Cancel(meeting.UID)
		close(release)
		waitForPipeline(t, s, meeting.UID)
	})
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("summary request did not start")
	}
	for _, endpoint := range []string{"split", "preview-audio"} {
		rr := splitEligibilityRequest(t, s, meeting.UID, endpoint)
		if rr.Code != http.StatusConflict || !strings.Contains(rr.Body.String(), "meeting is being processed") {
			t.Fatalf("running pipeline accepted by %s: %d %s", endpoint, rr.Code, rr.Body.String())
		}
	}
}
