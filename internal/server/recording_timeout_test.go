package server

import (
	"context"
	"errors"
	"io"
	"log"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"localmeetassist/internal/model"
	"localmeetassist/internal/nativeaudio"
	"localmeetassist/internal/recording"
)

// A health check may be stuck inside an OS audio API even though capture is
// still running. Files here are synthetic; no real microphone is opened.
type stuckHealthBackend struct {
	serverSyntheticBackend
	healthStarted chan struct{}
	healthRelease chan struct{}
	starts        atomic.Int32
}

func (b *stuckHealthBackend) Start(request nativeaudio.StartRequest) (nativeaudio.Session, error) {
	if _, err := b.serverSyntheticBackend.Start(request); err != nil {
		return nil, err
	}
	b.starts.Add(1)
	return &stuckHealthSession{backend: b}, nil
}

type gatedStopBackend struct {
	serverSyntheticBackend
	started chan struct{}
	release chan struct{}
	stops   atomic.Int32
}

func (b *gatedStopBackend) Start(request nativeaudio.StartRequest) (nativeaudio.Session, error) {
	if _, err := b.serverSyntheticBackend.Start(request); err != nil {
		return nil, err
	}
	return &gatedStopSession{backend: b}, nil
}

type gatedStopSession struct {
	noopNativeSession
	backend *gatedStopBackend
}

func (s *gatedStopSession) Stop() error {
	s.backend.stops.Add(1)
	close(s.backend.started)
	<-s.backend.release
	return nil
}

func TestRecordingStopConcurrentRequestsKeepFinalizedState(t *testing.T) {
	s := newBrowserServer(t, "auto")
	backend := &gatedStopBackend{started: make(chan struct{}), release: make(chan struct{})}
	s.recorder = recording.NewManagerWithBackend(s.config().Audio, log.New(io.Discard, "", 0), backend)
	meeting, err := s.startMeetingRecording(context.Background(), model.RecordingStart{Title: "Dion"}, "browser", nil)
	if err != nil {
		t.Fatal(err)
	}
	var release sync.Once
	t.Cleanup(func() { release.Do(func() { close(backend.release) }); _, _ = s.recorder.StopActive() })
	results := make(chan error, 2)
	go func() { _, err := s.stopMeetingRecording(meeting.UID); results <- err }()
	select {
	case <-backend.started:
	case <-time.After(5 * time.Second):
		t.Fatal("native Stop was not called")
	}
	go func() { _, err := s.stopMeetingRecording(meeting.UID); results <- err }()
	release.Do(func() { close(backend.release) })
	for range 2 {
		select {
		case err := <-results:
			if err != nil {
				t.Fatalf("concurrent Stop: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("concurrent Stop did not finish")
		}
	}
	if backend.stops.Load() != 1 {
		t.Fatalf("native Stop called %d times", backend.stops.Load())
	}
	stored, err := s.store.Meeting(meeting.UID)
	if err != nil || stored.FinishedAt == nil || stored.Status == "recording" || strings.Contains(stored.LastError, "recording session was lost") {
		t.Fatalf("duplicate Stop corrupted the finalized meeting: %+v error=%v", stored, err)
	}
}

type stuckHealthSession struct {
	noopNativeSession
	backend *stuckHealthBackend
	once    sync.Once
}

func (s *stuckHealthSession) SystemHealth() nativeaudio.SystemHealth {
	s.once.Do(func() { close(s.backend.healthStarted) })
	<-s.backend.healthRelease
	return nativeaudio.SystemOK
}

func TestRecordingStopTimeoutKeepsCaptureAndBrowserStateActive(t *testing.T) {
	s := newBrowserServer(t, "auto")
	backend := &stuckHealthBackend{healthStarted: make(chan struct{}), healthRelease: make(chan struct{})}
	s.recorder = recording.NewManagerWithBackend(s.config().Audio, log.New(io.Discard, "", 0), backend)
	var release sync.Once
	t.Cleanup(func() {
		release.Do(func() { close(backend.healthRelease) })
		_, _ = s.recorder.StopActive()
	})
	s.handleBrowserTabs("owner", []string{"https://zoom.us/wc/1"}, 1, "")
	meeting, err := s.activeRecording()
	if err != nil || meeting == nil {
		t.Fatalf("no browser recording: meeting=%+v error=%v", meeting, err)
	}
	select {
	case <-backend.healthStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("health watcher did not start")
	}
	_, initialRevision := s.recordingValues()
	stopped, err := s.stopMeetingRecording(meeting.UID)
	if !errors.Is(err, recording.ErrStopTimeout) {
		t.Fatalf("stop error=%v, want ErrStopTimeout", err)
	}
	if stopped.Status != "recording" || stopped.FinishedAt != nil || !strings.Contains(stopped.LastError, "may still be recording") {
		t.Fatalf("timeout claimed a finalized meeting: %+v", stopped)
	}
	stored, err := s.store.Meeting(meeting.UID)
	if err != nil || stored.Status != "recording" || stored.FinishedAt != nil {
		t.Fatalf("persisted timeout state=%+v, error=%v", stored, err)
	}
	if !s.recorder.Active(meeting.UID) || !s.recorder.AnyActive() {
		t.Fatal("timed-out capture was forgotten")
	}
	if active, revision := s.recordingValues(); !active || revision != initialRevision {
		t.Fatalf("timeout published a false recording transition: active=%v revision=%d want=%d", active, revision, initialRevision)
	}
	if browserScenario(s) != scenarioRecording || browserOwner(s) != "owner" {
		t.Fatal("timeout released the browser owner while capture may still run")
	}
	active, err := s.activeRecording()
	if err != nil || active == nil || active.UID != meeting.UID {
		t.Fatalf("recording status lost timed-out meeting: %+v %v", active, err)
	}
	if _, err := s.startMeetingRecording(context.Background(), model.RecordingStart{Title: "must not overlap"}, "browser", nil); err == nil {
		t.Fatal("a second meeting started over a timed-out capture")
	}
	meetings, listErr := s.store.ListMeetings(nil, nil)
	if listErr != nil || len(meetings) != 1 {
		t.Fatalf("rejected start created another calendar card: meetings=%d error=%v", len(meetings), listErr)
	}
	if backend.starts.Load() != 1 {
		t.Fatalf("native capture was started %d times", backend.starts.Load())
	}
	// Once the native health call returns, a retry can safely close the original
	// capture. Only then may active/revision and browser ownership transition.
	release.Do(func() { close(backend.healthRelease) })
	finished, err := s.stopMeetingRecording(meeting.UID)
	if err != nil {
		t.Fatalf("retry after native health recovered: %v", err)
	}
	if finished.FinishedAt == nil || finished.Status != "processing" || finished.LastError != "" {
		t.Fatalf("retry did not finalize the meeting: %+v", finished)
	}
	if s.recorder.AnyActive() {
		t.Fatal("successful retry kept capture active")
	}
	if active, revision := s.recordingValues(); active || revision != initialRevision+1 {
		t.Fatalf("successful retry transition: active=%v revision=%d", active, revision)
	}
	if browserScenario(s) != scenarioIdle || browserOwner(s) != "" {
		t.Fatal("successful retry did not release browser ownership")
	}
}
