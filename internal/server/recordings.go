package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"localmeetassist/internal/config"
	appLogging "localmeetassist/internal/logging"
	"localmeetassist/internal/model"
	"localmeetassist/internal/recording"
	"localmeetassist/internal/uuidv7"
)

// recordings reports the active recording or starts a new one.
func (s *Server) recordings(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		meeting, err := s.activeRecording()
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, recordingState(meeting))
		return
	}
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	var req model.RecordingStart
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, 400, err.Error())
		return
	}
	if req.ParticipantCount < 0 || req.ParticipantCount > 65 {
		writeError(w, 400, "participant_count must be between 0 and 65")
		return
	}
	m, err := s.startMeetingRecording(r.Context(), req, "recorded", nil)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	writeJSON(w, 201, m)
}

// startMeetingRecording creates a meeting and starts native capture. source is
// the meeting origin ("recorded", "browser" or "detected"); extra entries are merged into
// the meeting metadata.
func (s *Server) startMeetingRecording(ctx context.Context, req model.RecordingStart, source string, extra map[string]string) (model.Meeting, error) {
	s.recordingLifecycleMu.Lock()
	defer s.recordingLifecycleMu.Unlock()
	if s.recorder.AnyActive() {
		return model.Meeting{}, errors.New("another recording is already in progress")
	}
	// Настройки, сохранённые во время прошлой встречи, вступают в силу здесь.
	s.applyPendingConfig()
	now := time.Now()
	if strings.TrimSpace(req.Title) == "" {
		req.Title = config.Localized(s.config().App.Language, "Встреча ", "Meeting ") + now.Format("02.01.2006 15:04")
	}
	report := s.recorder.Devices(ctx)
	req.InputDevice = chooseDevice(req.InputDevice, report.Microphones)
	req.OutputDevice = chooseDevice(req.OutputDevice, report.SystemSources)
	cfg := s.config()
	metadata := map[string]string{"microphone_owner_name": s.ownerName()}
	if req.ParticipantCount > 0 {
		metadata["participant_count"] = strconv.Itoa(req.ParticipantCount)
	}
	for k, v := range extra {
		metadata[k] = v
	}
	if source == "" {
		source = "recorded"
	}
	m := model.Meeting{UID: uuidv7.New(), Title: strings.TrimSpace(req.Title), StartedAt: now, Status: "starting", Source: source, InputDevice: req.InputDevice, OutputDevice: req.OutputDevice, SummaryStatus: "disabled", Metadata: metadata, CreatedAt: now, UpdatedAt: now}
	// The meeting is saved before opening devices so a failure is still visible
	// in the calendar instead of being lost before the first database write.
	if err := s.store.SaveMeeting(m); err != nil {
		return model.Meeting{}, err
	}
	session, err := s.recorder.Start(m.UID, s.meetingDir(m), cfg.Audio.SampleRate, cfg.Audio.Channels, req.InputDevice, req.OutputDevice)
	if err != nil {
		m.Status, m.LastError, m.UpdatedAt = "failed", err.Error(), time.Now()
		_ = s.store.SaveMeeting(m)
		appLogging.Errorf(s.logger, "recording failed uid=%s error=%v", m.UID, err)
		return model.Meeting{}, fmt.Errorf("could not start recording: %v; the meeting was kept in the calendar", err)
	}
	m.Status, m.InputDevice, m.OutputDevice, m.UpdatedAt = "recording", session.InputDevice, session.OutputDevice, time.Now()
	if err := s.store.SaveMeeting(m); err != nil {
		_, _ = s.recorder.Stop(m.UID)
		return model.Meeting{}, err
	}
	s.publishEvent("recording", recordingState(&m))
	s.syncRecording()
	return m, nil
}

// recordingPath routes recording stop and status requests.
func (s *Server) recordingPath(w http.ResponseWriter, r *http.Request) {
	parts := splitPath(strings.TrimPrefix(r.URL.Path, "/api/v1/recordings/"))
	if len(parts) < 2 {
		http.NotFound(w, r)
		return
	}
	uid, action := parts[0], parts[1]
	switch action {
	case "chunk":
		writeError(w, http.StatusGone, "browser audio chunk upload was removed; recording is performed by the native backend")
	case "stop":
		s.recordingStop(w, r, uid)
	case "status":
		writeJSON(w, 200, map[string]any{"active": s.recorder.Active(uid)})
	default:
		http.NotFound(w, r)
	}
}

// recordingStop finalizes the recording and starts the pipeline.
func (s *Server) recordingStop(w http.ResponseWriter, r *http.Request, uid string) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	m, err := s.stopMeetingRecording(uid)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			writeError(w, 404, "meeting not found")
			return
		}
		writeError(w, 500, err.Error())
		return
	}
	writeJSON(w, 202, m)
}

const recordingStopTimeoutMessage = "native audio capture did not stop in time and may still be recording; retry Stop or quit and restart LocalMeetAssist to recover the WAV files"

// stopMeetingRecording finalizes the recording and starts the pipeline. It is
// shared by the recording endpoint and the browser integration.
func (s *Server) stopMeetingRecording(uid string) (model.Meeting, error) {
	s.recordingLifecycleMu.Lock()
	defer s.recordingLifecycleMu.Unlock()
	m, err := s.store.Meeting(uid)
	if err != nil {
		return model.Meeting{}, err
	}
	if !s.recorder.Active(uid) && m.Status != "starting" && m.Status != "recording" &&
		(m.FinishedAt != nil || m.Status == "completed" || m.Status == "warning") {
		// A queued duplicate Stop must not turn a successfully finalized meeting
		// into "failed: recording not found", nor restart its pipeline.
		return m, nil
	}
	session, err := s.recorder.Stop(uid)
	now := time.Now()
	if errors.Is(err, recording.ErrStopInProgress) {
		// Another request is already finalizing this recording. Do not mark the
		// meeting failed: the first request will publish the final state.
		s.logger.Printf("recording stop already in progress uid=%s", uid)
		return m, nil
	}
	if err != nil {
		if errors.Is(err, recording.ErrStopTimeout) && s.recorder.Active(uid) {
			// The native capture may still own the microphone and write to WAV.
			// Do not claim completion or let another browser meeting start over it.
			m.Status, m.ProcessingStage, m.UpdatedAt = "recording", "", now
			m.FinishedAt = nil
			m.LastError = recordingStopTimeoutMessage
			if session != nil {
				m.DurationMS = now.Sub(session.StartedAt).Milliseconds()
			}
			_ = s.store.SaveMeeting(m)
			s.publishEvent("recording", recordingState(&m))
			s.syncRecording()
			appLogging.Errorf(s.logger, "recording stop failed uid=%s error=%v", uid, err)
			return m, err
		}
		m.FinishedAt = &now
		if session != nil {
			m.DurationMS = now.Sub(session.StartedAt).Milliseconds()
		}
		m.Status, m.ProcessingStage, m.UpdatedAt = "failed", "", now
		switch {
		case errors.Is(err, recording.ErrNotFound):
			m.LastError = "the recording session was lost; the application may still hold the audio device. Restart LocalMeetAssist and recover the WAV files"
		default:
			m.LastError = err.Error()
		}
		_ = s.store.SaveMeeting(m)
		s.publishEvent("recording", recordingState(nil))
		s.syncRecording()
		appLogging.Errorf(s.logger, "recording stop failed uid=%s error=%v", uid, err)
		return m, err
	}
	m.FinishedAt = &now
	m.DurationMS = now.Sub(session.StartedAt).Milliseconds()
	m.Status = "processing"
	m.ProcessingStage = "queued"
	if m.LastError == recordingStopTimeoutMessage {
		m.LastError = ""
	}
	m.UpdatedAt = now
	// Потеря системного звука — предупреждение, а не конец встречи: запись
	// микрофона целая, а собеседники могли пропасть только с какого-то момента.
	if warnings := audioWarnings(s.config().App.Language, session); len(warnings) > 0 {
		if m.Metadata == nil {
			m.Metadata = make(map[string]string)
		}
		m.Metadata["audio_warning"] = strings.Join(warnings, " ")
		appLogging.Warnf(s.logger, "meeting audio warning uid=%s text=%q", uid, m.Metadata["audio_warning"])
	}
	if err := s.store.SaveMeeting(m); err != nil {
		return m, err
	}
	s.publishEvent("recording", recordingState(nil))
	s.syncRecording()
	return m, s.pipeline.Start(uid)
}

// audioWarningText renders the system audio event for the meeting card. The
// native layer reports a code, so the text follows the interface language.
func audioWarningText(language, source, event string, at time.Time) string {
	stamp := at.Format("15:04")
	microphone := source == "microphone"
	switch event {
	case "lost":
		if microphone {
			return config.Localized(language,
				"Микрофон потерян в "+stamp+": входное устройство недоступно, ваш голос мог не записаться.",
				"The microphone was lost at "+stamp+": the input device became unavailable, so your voice may be missing.")
		}
		return config.Localized(language,
			"Системный звук потерян в "+stamp+": устройство вывода недоступно, голоса собеседников могли не записаться.",
			"System audio was lost at "+stamp+": the output device became unavailable, so remote voices may be missing.")
	case "truncated":
		return config.Localized(language,
			"Системный звук записался только до "+stamp+": голоса собеседников после этого могли не записаться.",
			"System audio was recorded only until "+stamp+": remote voices after that may be missing.")
	case "restored":
		if microphone {
			return config.Localized(language,
				"Микрофон пересоздан в "+stamp+" после смены входного устройства — в записи возможен короткий провал.",
				"The microphone was recreated at "+stamp+" after the input device changed — a short gap in the recording is possible.")
		}
		return config.Localized(language,
			"Системный звук пересоздан в "+stamp+" после смены устройства вывода — в записи возможен короткий провал.",
			"System audio was recreated at "+stamp+" after the output device changed — a short gap in the recording is possible.")
	default:
		return ""
	}
}

// audioWarnings renders every capture problem of the finished session.
func audioWarnings(language string, session *recording.Session) []string {
	var warnings []string
	if session == nil {
		return warnings
	}
	if event, at := session.SystemIssue(); event != "" {
		if text := audioWarningText(language, "system", event, at); text != "" {
			warnings = append(warnings, text)
		}
	}
	if event, at := session.MicrophoneIssue(); event != "" {
		if text := audioWarningText(language, "microphone", event, at); text != "" {
			warnings = append(warnings, text)
		}
	}
	return warnings
}

// StopActiveRecording finalizes WAV headers during a controlled application
// shutdown. Without this step an interrupted meeting could contain PCM data
// with an unfinished RIFF header.
func (s *Server) StopActiveRecording(ctx context.Context) error {
	s.recordingLifecycleMu.Lock()
	defer s.recordingLifecycleMu.Unlock()
	session, err := s.recorder.StopActive()
	if session == nil || errors.Is(err, recording.ErrStopInProgress) {
		return err
	}
	// Publish the manager's actual activity, even if persisting the meeting
	// below fails. A timed-out capture deliberately remains active.
	s.syncRecording()
	meeting, loadErr := s.store.Meeting(session.MeetingUID)
	if loadErr != nil {
		return loadErr
	}
	now := time.Now()
	meeting.DurationMS = now.Sub(session.StartedAt).Milliseconds()
	meeting.UpdatedAt = now
	if errors.Is(err, recording.ErrStopTimeout) && s.recorder.Active(session.MeetingUID) {
		// Shutdown has not yet closed the devices. Preserve an interrupted
		// recording for startup recovery rather than a falsely finalized file.
		meeting.Status, meeting.ProcessingStage = "recording", ""
		meeting.FinishedAt = nil
		meeting.LastError = recordingStopTimeoutMessage
		_ = s.store.SaveMeeting(meeting)
		return err
	}
	meeting.FinishedAt = &now
	if err != nil {
		meeting.Status = "failed"
		meeting.LastError = err.Error()
		_ = s.store.SaveMeeting(meeting)
		return err
	}
	meeting.Status = "processing"
	meeting.ProcessingStage = "shutdown_finalization"
	// Приложение закрывают во время записи: предупреждение о потере системного
	// звука тоже нужно сохранить.
	if warnings := audioWarnings(s.config().App.Language, session); len(warnings) > 0 {
		if meeting.Metadata == nil {
			meeting.Metadata = make(map[string]string)
		}
		meeting.Metadata["audio_warning"] = strings.Join(warnings, " ")
	}
	if saveErr := s.store.SaveMeeting(meeting); saveErr != nil {
		return saveErr
	}
	return s.pipeline.Run(ctx, meeting.UID)
}

// chooseDevice resolves the requested device or falls back to the first one.
func chooseDevice(requested model.Device, available []model.Device) model.Device {
	if requested.ID != "" {
		if requested.Name == "" {
			for _, d := range available {
				if d.ID == requested.ID {
					requested.Name = d.Name
					break
				}
			}
		}
		if requested.Name == "" {
			requested.Name = requested.ID
		}
		return requested
	}
	if len(available) > 0 {
		return available[0]
	}
	return requested
}
