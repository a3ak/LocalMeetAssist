// Package recording manages native microphone and system audio capture.
package recording

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"localmeetassist/internal/audio"
	"localmeetassist/internal/config"
	appLogging "localmeetassist/internal/logging"
	"localmeetassist/internal/model"
	"localmeetassist/internal/nativeaudio"
)

// DeviceReport lists the available capture devices and warnings.
type DeviceReport struct {
	Backend       string         `json:"backend"`
	Available     bool           `json:"available"`
	Microphones   []model.Device `json:"microphones"`
	SystemSources []model.Device `json:"system_sources"`
	Warnings      []string       `json:"warnings"`
}

// Backend abstracts the platform capture implementation.
type Backend interface {
	Name() string
	Devices() ([]nativeaudio.Device, []nativeaudio.Device, error)
	Start(nativeaudio.StartRequest) (nativeaudio.Session, error)
}

// Stop requests are idempotent: a second request while the first is still
// finalizing gets ErrStopInProgress and must not fail the meeting.
var (
	ErrNotFound       = errors.New("recording not found")
	ErrStopInProgress = errors.New("recording is already being stopped")
	ErrStopTimeout    = errors.New("native audio capture did not stop in time")
)

// nativeStopTimeout and watchStopTimeout are variables so tests can shorten them.
var (
	nativeStopTimeout = 15 * time.Second
	watchStopTimeout  = 5 * time.Second
)

// Session is one active recording with its target files.
type Session struct {
	MeetingUID   string
	Dir          string
	MicPath      string
	SystemPath   string
	StartedAt    time.Time
	InputDevice  model.Device
	OutputDevice model.Device
	capture      nativeaudio.Session
	// SystemEvent records that system audio was recreated or lost while
	// recording: "restored" or "lost", with the moment it happened. The server
	// turns it into a meeting warning.
	SystemEvent   string
	SystemEventAt time.Time
	// MicrophoneEvent records the same for the microphone, which follows a
	// changed input device and is recreated after it disappeared.
	MicrophoneEvent   string
	MicrophoneEventAt time.Time
	mu                sync.Mutex
	// healthStage is protected by mu, independently of a possibly stuck native
	// health call, so timeout diagnostics can identify which stream is blocked.
	healthStage string
	watchDone   chan struct{}
	watchOnce   sync.Once
	watchExited chan struct{}
	// healthMu serializes native health checks with the native stop. Without it
	// a microphone restart can race with ma_device_stop and hang the device.
	healthMu sync.Mutex
	// stopping is protected by Manager.mu. It makes concurrent stop requests
	// observe "already stopping" instead of a missing session.
	stopping bool
	// A native stop may outlive the caller's timeout. Retries wait for this
	// same operation, never call Stop twice on a capture that may be freed.
	// Only one Manager.Stop request accesses these fields at a time; closing
	// nativeStopDone publishes nativeStopErr to the waiting request.
	nativeStopDone chan struct{}
	nativeStopErr  error
}

// Manager owns the active recording sessions.
type Manager struct {
	mu         sync.Mutex
	active     map[string]*Session
	cfg        config.Audio
	logger     *log.Logger
	backend    Backend
	deviceGate chan struct{}
	deviceMu   sync.Mutex
	deviceLast DeviceReport
	deviceAt   time.Time
}

// NewManager creates a manager with the native audio backend.
func NewManager(cfg config.Audio, logger *log.Logger) *Manager {
	return newManager(cfg, logger, nativeaudio.New())
}

// NewManagerWithBackend creates a manager with an injected backend (tests).
func NewManagerWithBackend(cfg config.Audio, logger *log.Logger, backend Backend) *Manager {
	return newManager(cfg, logger, backend)
}

func newManager(cfg config.Audio, logger *log.Logger, backend Backend) *Manager {
	gate := make(chan struct{}, 1)
	gate <- struct{}{}
	return &Manager{active: make(map[string]*Session), cfg: cfg, logger: logger, backend: backend, deviceGate: gate}
}

// UpdateConfig replaces the audio settings while nothing is recording.
func (m *Manager) UpdateConfig(cfg config.Audio) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.active) != 0 {
		return errors.New("audio settings cannot be changed while recording")
	}
	m.cfg = cfg
	return nil
}

// AnyActive reports whether any recording is in progress.
func (m *Manager) AnyActive() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.active) != 0
}

// Devices enumerates input and output devices with a short cache.
func (m *Manager) Devices(ctx context.Context) DeviceReport {
	// Native device enumeration can block inside an OS framework. Run at most
	// one scan and make the caller's context an actual deadline instead of a
	// cosmetic pre-check. A short cache also prevents UI refreshes from hitting
	// CoreAudio/WASAPI/PipeWire repeatedly.
	m.deviceMu.Lock()
	if !m.deviceAt.IsZero() && time.Since(m.deviceAt) < 10*time.Second {
		cached := cloneDeviceReport(m.deviceLast)
		m.deviceMu.Unlock()
		m.addConfiguredDevices(&cached)
		return cached
	}
	m.deviceMu.Unlock()

	select {
	case <-ctx.Done():
		return m.deviceTimeoutReport(ctx.Err())
	case <-m.deviceGate:
	}
	type result struct {
		microphones []nativeaudio.Device
		system      []nativeaudio.Device
		err         error
	}
	resultCh := make(chan result, 1)
	go func() {
		defer func() { m.deviceGate <- struct{}{} }()
		microphones, system, err := m.backend.Devices()
		resultCh <- result{microphones: microphones, system: system, err: err}
	}()
	select {
	case <-ctx.Done():
		return m.deviceTimeoutReport(ctx.Err())
	case scanned := <-resultCh:
		report := m.buildDeviceReport(scanned.microphones, scanned.system, scanned.err)
		m.deviceMu.Lock()
		m.deviceLast = cloneDeviceReport(report)
		m.deviceAt = time.Now()
		m.deviceMu.Unlock()
		m.addConfiguredDevices(&report)
		return report
	}
}

func (m *Manager) buildDeviceReport(microphones, system []nativeaudio.Device, err error) DeviceReport {
	report := DeviceReport{
		Backend:       m.backend.Name(),
		Microphones:   []model.Device{},
		SystemSources: []model.Device{},
		Warnings:      []string{},
	}
	if err != nil {
		report.Warnings = append(report.Warnings, err.Error())
	} else {
		report.Microphones = convertDevices(microphones)
		report.SystemSources = convertDevices(system)
	}
	report.Available = err == nil
	if len(report.Microphones) == 0 {
		report.Warnings = append(report.Warnings, "no microphones found")
	}
	if len(report.SystemSources) == 0 {
		report.Warnings = append(report.Warnings, systemSourceHint())
	}
	return report
}

func (m *Manager) deviceTimeoutReport(err error) DeviceReport {
	m.deviceMu.Lock()
	report := cloneDeviceReport(m.deviceLast)
	m.deviceMu.Unlock()
	report.Backend = m.backend.Name()
	report.Available = false
	report.Warnings = append(report.Warnings, "audio device scan timed out: "+err.Error())
	m.addConfiguredDevices(&report)
	return report
}

func cloneDeviceReport(input DeviceReport) DeviceReport {
	input.Microphones = append([]model.Device(nil), input.Microphones...)
	input.SystemSources = append([]model.Device(nil), input.SystemSources...)
	input.Warnings = append([]string(nil), input.Warnings...)
	return input
}

func convertDevices(input []nativeaudio.Device) []model.Device {
	sorted := append([]nativeaudio.Device(nil), input...)
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].IsDefault != sorted[j].IsDefault {
			return sorted[i].IsDefault
		}
		return sorted[i].Name < sorted[j].Name
	})
	output := make([]model.Device, 0, len(sorted))
	for _, device := range sorted {
		output = append(output, model.Device{ID: device.ID, Name: device.Name})
	}
	return output
}

func systemSourceHint() string {
	return "no system audio source found: Windows uses WASAPI loopback, macOS uses CoreAudio process taps, Linux uses a PulseAudio/PipeWire monitor source"
}

func (m *Manager) addConfiguredDevices(report *DeviceReport) {
	m.mu.Lock()
	cfg := m.cfg
	m.mu.Unlock()
	promote := func(items *[]model.Device, id, name, kind string) {
		if id == "" && name == "" {
			return
		}
		for index, device := range *items {
			if id != "" && device.ID == id || name != "" && device.Name == name {
				if index > 0 {
					selected := device
					copy((*items)[1:index+1], (*items)[0:index])
					(*items)[0] = selected
				}
				return
			}
		}
		if id == "" || !validNativeDeviceID(id) {
			report.Warnings = append(report.Warnings, fmt.Sprintf("%s named %q from config.toml was not found", kind, name))
			return
		}
		if name == "" {
			name = id
		}
		*items = append([]model.Device{{ID: id, Name: name}}, *items...)
	}
	promote(&report.Microphones, cfg.InputDeviceID, cfg.InputDeviceName, "microphone")
	promote(&report.SystemSources, cfg.OutputDeviceID, cfg.OutputDeviceName, "system audio source")
}

func validNativeDeviceID(id string) bool {
	// coreaudio:tap — текущий системный источник macOS; старое имя оставлено
	// для совместимости с уже сохранёнными настройками.
	if id == "coreaudio:tap" || id == "screencapturekit:system" {
		return true
	}
	if len(id) != 512 {
		return false
	}
	for _, char := range id {
		if !strings.ContainsRune("0123456789abcdefABCDEF", char) {
			return false
		}
	}
	return true
}

// Start opens both capture streams and begins writing WAV files.
func (m *Manager) Start(uid, dir string, sampleRate, channels int, input, output model.Device) (*Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.active) > 0 {
		return nil, errors.New("another recording is already in progress")
	}
	if input.ID == "" || output.ID == "" {
		return nil, errors.New("no microphone and system audio source selected")
	}
	audioDir := filepath.Join(dir, "audio")
	if err := os.MkdirAll(audioDir, 0o700); err != nil {
		return nil, err
	}
	session := &Session{
		MeetingUID:   uid,
		Dir:          dir,
		MicPath:      filepath.Join(audioDir, "microphone.wav"),
		SystemPath:   filepath.Join(audioDir, "system.wav"),
		StartedAt:    time.Now(),
		InputDevice:  input,
		OutputDevice: output,
	}
	_ = os.Remove(session.MicPath)
	_ = os.Remove(session.SystemPath)
	m.logger.Printf("native recording start uid=%s backend=%q microphone=%q system=%q", uid, m.backend.Name(), input.Name, output.Name)
	capture, err := m.backend.Start(nativeaudio.StartRequest{
		MicrophoneID:   input.ID,
		SystemID:       output.ID,
		MicrophonePath: session.MicPath,
		SystemPath:     session.SystemPath,
		SampleRate:     sampleRate,
		Channels:       channels,
	})
	if err != nil {
		return nil, fmt.Errorf("%s: %w", m.backend.Name(), err)
	}
	session.capture = capture
	session.watchDone = make(chan struct{})
	session.watchExited = make(chan struct{})
	m.active[uid] = session
	go func() {
		defer close(session.watchExited)
		m.watchSystem(session)
	}()
	return session, nil
}

// systemWatchInterval is the health check period; tests shorten it.
var systemWatchInterval = 2 * time.Second

// watchSystem keeps an eye on the system capture stream. A disconnected monitor
// with speakers, an unplugged USB device or a switched output device would
// otherwise leave the recording without the remote participants, silently. The
// native layer recreates the stream on the current default output; this loop
// notices it and records the event for the meeting card.
func (m *Manager) watchSystem(session *Session) {
	ticker := time.NewTicker(systemWatchInterval)
	defer ticker.Stop()
	systemLost, microphoneLost := false, false
	for {
		select {
		case <-session.watchDone:
			return
		case <-ticker.C:
		}
		session.healthMu.Lock()
		session.setHealthStage("system")
		systemHealth := session.capture.SystemHealth()
		session.setHealthStage("microphone")
		microphoneHealth := session.capture.MicrophoneHealth()
		session.setHealthStage("")
		session.healthMu.Unlock()
		switch systemHealth {
		case nativeaudio.SystemRestored:
			session.setSystemEvent("restored")
			m.logger.Printf("native recording system audio restored uid=%s", session.MeetingUID)
		case nativeaudio.SystemLost:
			session.setSystemEvent("lost")
			appLogging.Warnf(m.logger, "native recording system audio lost uid=%s", session.MeetingUID)
			systemLost = true
		}
		switch microphoneHealth {
		case nativeaudio.SystemRestored:
			session.setMicrophoneEvent("restored")
			m.logger.Printf("native recording microphone restored uid=%s", session.MeetingUID)
		case nativeaudio.SystemLost:
			session.setMicrophoneEvent("lost")
			appLogging.Warnf(m.logger, "native recording microphone lost uid=%s", session.MeetingUID)
			microphoneLost = true
		}
		if systemLost && microphoneLost {
			// Оба потока потеряны: дальше опрашивать нечего.
			return
		}
	}
}

func (session *Session) setHealthStage(stage string) {
	session.mu.Lock()
	session.healthStage = stage
	session.mu.Unlock()
}

func (session *Session) currentHealthStage() string {
	session.mu.Lock()
	defer session.mu.Unlock()
	if session.healthStage == "" {
		return "idle"
	}
	return session.healthStage
}

// setSystemEvent stores the system audio problem of the session. Losing the
// stream is more important than a successful rebuild, so it replaces an earlier
// "restored" and keeps the moment of the loss.
func (session *Session) setSystemEvent(event string) {
	session.setSystemEventAt(event, time.Now())
}

func (session *Session) setSystemEventAt(event string, at time.Time) {
	session.mu.Lock()
	defer session.mu.Unlock()
	if session.SystemEvent == event || session.SystemEvent == "lost" {
		return
	}
	if event == "restored" && session.SystemEvent != "" {
		return
	}
	session.SystemEvent = event
	session.SystemEventAt = at
}

// SystemIssue returns the recorded system audio event, if any.
func (session *Session) SystemIssue() (string, time.Time) {
	session.mu.Lock()
	defer session.mu.Unlock()
	return session.SystemEvent, session.SystemEventAt
}

// setMicrophoneEvent stores the first microphone problem of the session.
func (session *Session) setMicrophoneEvent(event string) {
	session.mu.Lock()
	defer session.mu.Unlock()
	if session.MicrophoneEvent == event || session.MicrophoneEvent == "lost" {
		return
	}
	if event == "restored" && session.MicrophoneEvent != "" {
		return
	}
	session.MicrophoneEvent = event
	session.MicrophoneEventAt = time.Now()
}

// MicrophoneIssue returns the recorded microphone event, if any.
func (session *Session) MicrophoneIssue() (string, time.Time) {
	session.mu.Lock()
	defer session.mu.Unlock()
	return session.MicrophoneEvent, session.MicrophoneEventAt
}

// Stop finalizes the WAV files and validates their headers. The session stays
// in active while it is stopping, so a concurrent stop gets ErrStopInProgress
// instead of a misleading "recording not found".
func (m *Manager) Stop(uid string) (*Session, error) {
	m.mu.Lock()
	session := m.active[uid]
	if session == nil {
		m.mu.Unlock()
		return nil, ErrNotFound
	}
	if session.stopping {
		m.mu.Unlock()
		return session, ErrStopInProgress
	}
	session.stopping = true
	m.mu.Unlock()

	nativeStopped := false
	defer func() {
		m.mu.Lock()
		if nativeStopped {
			delete(m.active, uid)
		} else {
			// A timeout is not proof that the devices stopped. Keep ownership so
			// Start cannot open another microphone while this capture may still
			// be writing. A later Stop may retry after the native call unblocks.
			session.stopping = false
		}
		m.mu.Unlock()
	}()

	if session.watchDone != nil {
		session.watchOnce.Do(func() { close(session.watchDone) })
	}
	// The health watcher calls into the same native capture object. Wait for it
	// to leave the C call before stopping devices, otherwise a microphone
	// restore can race with the stop (the case behind a hung recordings after a
	// headset change).
	if session.watchExited != nil {
		select {
		case <-session.watchExited:
		case <-time.After(watchStopTimeout):
			// The watcher may still be inside a native health call. Freeing the
			// capture under it would be a use-after-free, so leave the device
			// alone and ask for an application restart.
			appLogging.Errorf(m.logger, "native recording health watcher did not stop uid=%s stage=%s; restart the application", uid, session.currentHealthStage())
			return session, ErrStopTimeout
		}
	}
	// The watcher has exited; this lock is an extra guard against a future
	// concurrent health caller.
	if !session.healthMu.TryLock() {
		appLogging.Errorf(m.logger, "native recording health check is stuck uid=%s; restart the application", uid)
		return session, ErrStopTimeout
	}
	defer session.healthMu.Unlock()

	if session.nativeStopDone == nil {
		session.nativeStopDone = make(chan struct{})
		go func() {
			session.nativeStopErr = session.capture.Stop()
			close(session.nativeStopDone)
		}()
	}
	select {
	case <-session.nativeStopDone:
		nativeStopped = true
		if stopErr := session.nativeStopErr; stopErr != nil {
			// Поток мог быть уже остановлен системой (например, на длинной записи
			// пайплайн закрывает его сам). Файлы в любом случае закрыты, и
			// если звук записан, встречу нужно сохранить, а не потерять: раньше
			// такая ошибка обрывала финализацию, и многочасовая запись оставалась
			// на диске неоформленной.
			appLogging.Warnf(m.logger, "native recording stop warning uid=%s error=%v", uid, stopErr)
		}
	case <-time.After(nativeStopTimeout):
		appLogging.Errorf(m.logger, "native recording stop timed out uid=%s; the capture may still be writing, restart the application", uid)
		return session, ErrStopTimeout
	}
	micInfo, err := validateWAV(session.MicPath, "microphone", true)
	if err != nil {
		return session, err
	}
	systemInfo, err := validateWAV(session.SystemPath, "system", false)
	if err != nil {
		return session, err
	}
	if systemInfo.DataSize == 0 {
		appLogging.Warnf(m.logger, "native recording warning uid=%s source=system reason=%q", uid, "empty stream: no system audio played during the meeting, or macOS did not deliver audio samples")
	} else if systemDuration, truncated := truncatedSystemTrack(micInfo, systemInfo); truncated {
		session.setSystemEventAt("truncated", session.StartedAt.Add(systemDuration))
		appLogging.Warnf(m.logger, "native recording system stream ended early uid=%s system_duration=%s mic_duration=%s", uid, systemDuration.Round(time.Second), wavDuration(micInfo).Round(time.Second))
	}
	m.logger.Printf("native recording stopped uid=%s duration=%s microphone_bytes=%d system_bytes=%d", uid, time.Since(session.StartedAt).Round(time.Millisecond), micInfo.DataSize, systemInfo.DataSize)
	return session, nil
}

func wavDuration(info audio.WAVInfo) time.Duration {
	if info.SampleRate <= 0 || info.Channels <= 0 || info.BitsPerSample <= 0 {
		return 0
	}
	frameBytes := int64(info.Channels * info.BitsPerSample / 8)
	if frameBytes <= 0 {
		return 0
	}
	frames := info.DataSize / frameBytes
	return time.Duration(frames) * time.Second / time.Duration(info.SampleRate)
}

// truncatedSystemTrack reports a system stream that covers less than 80% of
// the microphone timeline. The tap can stop silently after a Bluetooth device
// change; without this warning the meeting looks complete until playback.
func truncatedSystemTrack(mic, system audio.WAVInfo) (time.Duration, bool) {
	micDuration := wavDuration(mic)
	systemDuration := wavDuration(system)
	if micDuration <= 0 || systemDuration <= 0 {
		return 0, false
	}
	return systemDuration, systemDuration*5 < micDuration*4
}

func validateWAV(path, source string, requireData bool) (audio.WAVInfo, error) {
	file, err := os.Open(path)
	if err != nil {
		return audio.WAVInfo{}, fmt.Errorf("%s WAV: %w", source, err)
	}
	defer file.Close()
	info, err := audio.ReadWAVInfo(file)
	if err != nil {
		return audio.WAVInfo{}, fmt.Errorf("corrupt WAV %s: %w", source, err)
	}
	if requireData && info.DataSize == 0 {
		return info, fmt.Errorf("WAV %s contains no audio data", source)
	}
	return info, nil
}

// Active reports whether the given meeting is recording.
func (m *Manager) Active(uid string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.active[uid] != nil
}

// StopActive stops whichever recording is currently active.
func (m *Manager) StopActive() (*Session, error) {
	m.mu.Lock()
	var uid string
	for activeUID := range m.active {
		uid = activeUID
		break
	}
	m.mu.Unlock()
	if uid == "" {
		return nil, nil
	}
	return m.Stop(uid)
}
