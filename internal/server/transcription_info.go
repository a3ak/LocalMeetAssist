package server

import (
	"regexp"
	"strings"
	"time"
)

var transcriptionCleanupInfo = regexp.MustCompile(
	`^(removed [0-9]+ mass repetitions of a short Whisper hypothesis in the (system|mixed)` +
		`|collapsed [0-9]+ repeated token runs inside Whisper hypotheses in the (microphone|system|mixed)) transcript\.$`)

// normalizeTranscriptionInfo repairs statuses written before repetition cleanup
// became informational. Match only the exact old messages: real warnings and
// failed/in-progress meetings must remain unchanged. Preserve the old notices
// in metadata without rewriting transcripts or audio.
func (s *Server) normalizeTranscriptionInfo() int {
	meetings, err := s.store.ListMeetings(nil, nil)
	if err != nil {
		s.logger.Printf("transcription info normalization: %v", err)
		return 0
	}
	changed := 0
	for _, meeting := range meetings {
		if meeting.Status != "warning" || s.recorder.Active(meeting.UID) || s.pipeline.IsRunning(meeting.UID) {
			continue
		}
		var warnings, information []string
		for _, line := range strings.Split(meeting.LastError, "\n") {
			if transcriptionCleanupInfo.MatchString(strings.TrimSpace(line)) {
				information = append(information, strings.TrimSpace(line))
			} else if strings.TrimSpace(line) != "" {
				warnings = append(warnings, line)
			}
		}
		if len(information) == 0 {
			continue
		}
		if meeting.Metadata == nil {
			meeting.Metadata = make(map[string]string)
		}
		stored := meeting.Metadata["transcription_cleanup_info"]
		known := make(map[string]bool)
		for _, line := range strings.Split(stored, "\n") {
			known[line] = true
		}
		for _, line := range information {
			if !known[line] {
				if stored != "" {
					stored += "\n"
				}
				stored += line
				known[line] = true
			}
		}
		meeting.Metadata["transcription_cleanup_info"] = stored
		meeting.LastError = strings.Join(warnings, "\n")
		if len(warnings) == 0 {
			meeting.Status = "completed"
		}
		meeting.UpdatedAt = time.Now()
		if err := s.store.SaveMeeting(meeting); err != nil {
			s.logger.Printf("transcription info normalization meeting_uid=%s: %v", meeting.UID, err)
			continue
		}
		changed++
	}
	if changed > 0 {
		s.logger.Printf("informational transcription cleanups reclassified meetings=%d", changed)
	}
	return changed
}
