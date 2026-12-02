package server

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"localmeetassist/internal/audio"
	"localmeetassist/internal/model"
)

func writeSplitDurationSource(t *testing.T, path string, durationMS, markerMS int64) {
	t.Helper()
	writer, err := audio.NewWAVWriter(path, 16000, 1)
	if err != nil {
		t.Fatal(err)
	}
	pcm := make([]byte, durationMS*32)
	if markerMS >= 0 {
		binary.LittleEndian.PutUint16(pcm[markerMS*32:], 12345)
	}
	if err := writer.WritePCM16(pcm); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestSplitDurationPreservesAudioBeyondFailedStopDuration(t *testing.T) {
	s, meeting := newSplitEligibilityServer(t, "failed", true) // metadata is 180 seconds
	path := filepath.Join(s.meetingDir(meeting), "audio", "system.wav")
	writeSplitDurationSource(t, path, 240000, 230000)
	rr := splitEligibilityRequest(t, s, meeting.UID, "split") // split at 90 seconds
	if rr.Code != http.StatusOK {
		t.Fatalf("split failed: %d %s", rr.Code, rr.Body.String())
	}
	var parts struct{ First, Second model.Meeting }
	if err := json.Unmarshal(rr.Body.Bytes(), &parts); err != nil {
		t.Fatal(err)
	}
	if parts.First.DurationMS != 90000 || parts.Second.DurationMS != 150000 {
		t.Fatalf("split truncated retained audio: first=%d second=%d", parts.First.DurationMS, parts.Second.DurationMS)
	}
	secondPath := filepath.Join(s.meetingDir(parts.Second), "audio", "system.wav")
	if actual, err := audio.PCM16WAVDurationMS(secondPath); err != nil || actual != 150000 {
		t.Fatalf("second audio duration=%d, error=%v", actual, err)
	}
	file, err := os.Open(secondPath)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	info, err := audio.ReadWAVInfo(file)
	if err != nil {
		t.Fatal(err)
	}
	var sample [2]byte
	if _, err := file.ReadAt(sample[:], info.DataOffset+(230000-90000)*32); err != nil {
		t.Fatal(err)
	}
	if got := binary.LittleEndian.Uint16(sample[:]); got != 12345 {
		t.Fatalf("audio tail was lost: sample=%d, want 12345", got)
	}
}

func TestSplitDurationPreviewReportsFullSourceWithoutChangingMetadata(t *testing.T) {
	for _, source := range []string{"system_wav", "imported_mixed_wav"} {
		t.Run(source, func(t *testing.T) {
			s, meeting := newSplitEligibilityServer(t, "failed", true)
			path := filepath.Join(s.meetingDir(meeting), "audio", "system.wav")
			if source == "imported_mixed_wav" {
				// Exercise artifact resolution and the existing-mixed early return.
				path = filepath.Join(s.meetingDir(meeting), "sources", "imported.wav")
			}
			writeSplitDurationSource(t, path, 240000, -1)
			if _, err := s.makeArtifact(meeting.UID, source, path, "audio/wav", "generated"); err != nil {
				t.Fatal(err)
			}
			rr := splitEligibilityRequest(t, s, meeting.UID, "preview-audio")
			if rr.Code != http.StatusOK {
				t.Fatalf("preview failed: %d %s", rr.Code, rr.Body.String())
			}
			var preview struct {
				DurationMS int64          `json:"duration_ms"`
				Artifact   model.Artifact `json:"artifact"`
			}
			if err := json.Unmarshal(rr.Body.Bytes(), &preview); err != nil {
				t.Fatal(err)
			}
			if preview.DurationMS != 240000 || preview.Artifact.UID == "" {
				t.Fatalf("preview lost full source duration: %+v", preview)
			}
			stored, err := s.store.Meeting(meeting.UID)
			if err != nil || stored.DurationMS != 180000 || stored.Status != "failed" {
				t.Fatalf("preview mutated meeting metadata: %+v, %v", stored, err)
			}
		})
	}
}

func TestSplitDurationRejectsUnfinalizedSourceWithoutMutation(t *testing.T) {
	for _, damage := range []string{"zero header", "stale short header", "truncated payload"} {
		t.Run(damage, func(t *testing.T) {
			s, meeting := newSplitEligibilityServer(t, "failed", true)
			path := filepath.Join(s.meetingDir(meeting), "audio", "system.wav")
			writeSplitDurationSource(t, path, 1000, -1)
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			switch damage {
			case "zero header":
				binary.LittleEndian.PutUint32(data[4:8], 0)
				binary.LittleEndian.PutUint32(data[40:44], 0)
			case "stale short header":
				binary.LittleEndian.PutUint32(data[4:8], 36+16000)
				binary.LittleEndian.PutUint32(data[40:44], 16000)
			case "truncated payload":
				data = data[:44+10000]
			}
			if err := os.WriteFile(path, data, 0o600); err != nil {
				t.Fatal(err)
			}
			for _, endpoint := range []string{"split", "preview-audio"} {
				rr := splitEligibilityRequest(t, s, meeting.UID, endpoint)
				if rr.Code != http.StatusConflict || !strings.Contains(rr.Body.String(), "requires recovery before splitting") {
					t.Fatalf("%s accepted damaged source: %d %s", endpoint, rr.Code, rr.Body.String())
				}
			}
			if stored, err := s.store.Meeting(meeting.UID); err != nil || stored.DurationMS != 180000 {
				t.Fatalf("rejected split changed original: %+v %v", stored, err)
			}
			after, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(after, data) {
				t.Fatalf("source was changed instead of read-only validation: %v", err)
			}
		})
	}
}

func TestSplitDurationAllowsAncillaryWAVChunksAndPadding(t *testing.T) {
	for _, where := range []string{"before data", "after data"} {
		t.Run(where, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "source.wav")
			writeSplitDurationSource(t, path, 1000, -1)
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			// One byte plus a pad byte: DataOffset need not be 44, and a valid
			// RIFF can also contain chunks after its declared PCM payload.
			chunk := []byte{'J', 'U', 'N', 'K', 1, 0, 0, 0, 'x', 0}
			if where == "before data" {
				data = append(append(append([]byte(nil), data[:36]...), chunk...), data[36:]...)
			} else {
				data = append(data, chunk...)
			}
			binary.LittleEndian.PutUint32(data[4:8], uint32(len(data)-8))
			if err := os.WriteFile(path, data, 0o600); err != nil {
				t.Fatal(err)
			}
			if duration, err := splitSourceWAVDuration(path); err != nil || duration != 1000 {
				t.Fatalf("valid extra chunk rejected: duration=%d error=%v", duration, err)
			}
		})
	}
}
