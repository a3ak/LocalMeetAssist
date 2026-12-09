// Command demo-screenshots runs a throwaway LocalMeetAssist instance with
// synthetic demo data so README screenshots never show real meetings.
// It is a local documentation helper and is not part of the product build.
package main

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"time"

	appLogging "localmeetassist/internal/logging"
	"localmeetassist/internal/model"
	"localmeetassist/internal/server"
	"localmeetassist/internal/store"
	"localmeetassist/internal/uuidv7"

	"localmeetassist/internal/config"
)

type demoMeeting struct {
	uid      string
	title    string
	started  time.Time
	duration time.Duration
	status   string
	summary  string
	names    map[string]string
	sources  map[string]string
	lines    []model.Segment
}

func main() {
	dir := flag.String("dir", "/tmp/lma-demo", "temporary data directory")
	port := flag.Int("port", 46123, "loopback port")
	flag.Parse()

	cfg := config.Defaults()
	cfg.App.DataDir = *dir
	cfg.App.Theme = "dark"
	cfg.App.Language = "ru"
	cfg.App.ListenHost = "127.0.0.1"
	cfg.App.ListenPort = *port
	cfg.App.OpenBrowser = false
	cfg.Desktop.TrayEnabled = false
	cfg.Storage.DatabasePath = filepath.Join(*dir, "demo.db")
	cfg.Logging.Directory = filepath.Join(*dir, "logs")
	for _, p := range []string{cfg.App.DataDir, cfg.Logging.Directory} {
		if err := os.MkdirAll(p, 0o700); err != nil {
			log.Fatal(err)
		}
	}
	st, err := store.Open(cfg.Storage.DatabasePath)
	if err != nil {
		log.Fatal(err)
	}
	defer st.Close()
	seed(cfg, st)

	logger := log.New(os.Stderr, "demo ", log.LstdFlags)
	app := server.NewWithLogging(cfg, st, logger, appLogging.NewController("info"))
	listener, err := app.Listen()
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("URL %s\n", app.IssueUIURL())
	httpServer := &http.Server{Handler: app.Handler(), ReadHeaderTimeout: 10 * time.Second}
	log.Fatal(httpServer.Serve(listener))
}

func seed(cfg config.Config, st *store.Store) {
	base := time.Date(2026, 12, 1, 0, 0, 0, 0, time.Local)
	demos := []demoMeeting{
		{
			uid:      uuidv7.New(),
			title:    "Архитектура мониторинга",
			started:  base.AddDate(0, 0, 8).Add(10 * time.Hour),
			duration: 83 * time.Minute,
			status:   "completed",
			summary:  "## Итоги\n\nСогласовали архитектуру сбора метрик и план миграции алертов.\n\n- Единый агент сбора метрик вместо трёх самописных скриптов.\n- Алерты переносим на новый контур волнами: сначала тестовый, затем продуктивный.\n- Заур готовит схему потоков данных, Антон — план миграции.\n\n## Решения\n\n1. Хранить метрики 90 дней в горячем контуре.\n2. Дежурную смену переводим на новые алерты после двух недель параллельной работы.\n\n## Задачи\n\n- Заур: схема потоков данных — к 12 декабря.\n- Антон: черновик плана миграции — к 15 декабря.\n- Мария: проверить нагрузку на хранилище.",
			names:    map[string]string{"SPEAKER_01": "Заур", "SPEAKER_02": "Антон", "SPEAKER_03": "Мария"},
			sources:  map[string]string{"SPEAKER_01": "microphone", "SPEAKER_02": "system", "SPEAKER_03": "system"},
			lines: []model.Segment{
				{StartMS: 12000, EndMS: 38000, SpeakerID: "SPEAKER_01", Source: "microphone", Text: "Коллеги, добрый день. Давайте начнём с архитектуры сбора метрик: у нас три самописных скрипта, и все они падают по-разному."},
				{StartMS: 41000, EndMS: 78000, SpeakerID: "SPEAKER_02", Source: "system", Text: "Я бы предложил единый агент. Тогда конфигурация будет в одном месте, а не в трёх репозиториях."},
				{StartMS: 82000, EndMS: 121000, SpeakerID: "SPEAKER_01", Source: "microphone", Text: "Согласен. Нам важно сохранить совместимость с текущими дашбордами, иначе дежурная смена потеряет привычные панели."},
				{StartMS: 126000, EndMS: 168000, SpeakerID: "SPEAKER_03", Source: "system", Text: "Дашборды можно перевести постепенно: сначала добавим новые метрики, старые оставим на две недели."},
				{StartMS: 172000, EndMS: 214000, SpeakerID: "SPEAKER_02", Source: "system", Text: "Тогда миграцию алертов тоже делаем волнами: тестовый контур, потом продуктив."},
				{StartMS: 219000, EndMS: 262000, SpeakerID: "SPEAKER_01", Source: "microphone", Text: "Зафиксируем. Я подготовлю схему потоков данных к двенадцатому декабря, Антон — план миграции к пятнадцатому."},
				{StartMS: 266000, EndMS: 301000, SpeakerID: "SPEAKER_03", Source: "system", Text: "И надо проверить нагрузку на хранилище: девяносто дней горячего контура — это заметный объём."},
				{StartMS: 305000, EndMS: 352000, SpeakerID: "SPEAKER_01", Source: "microphone", Text: "Хорошо, Мария, посмотри, пожалуйста, оценку по диску и пришли в чат. Спасибо всем, на этом заканчиваем."},
			},
		},
		{
			uid:      uuidv7.New(),
			title:    "Итоги команды",
			started:  base.AddDate(0, 0, 6).Add(11 * time.Hour),
			duration: 54 * time.Minute,
			status:   "completed",
			summary:  "## Итоги недели\n\nКоманда закрыла задачи релиза и согласовала приоритеты на следующую неделю.\n\n- Релиз собран, проверка диаризации осталась.\n- Документация обновлена.\n- Следующая неделя: стабильность записи и браузерное расширение.",
			names:    map[string]string{"SPEAKER_01": "Заур", "SPEAKER_02": "Сергей", "SPEAKER_03": "Мария"},
			sources:  map[string]string{"SPEAKER_01": "microphone", "SPEAKER_02": "system", "SPEAKER_03": "system"},
			lines: []model.Segment{
				{StartMS: 8000, EndMS: 42000, SpeakerID: "SPEAKER_01", Source: "microphone", Text: "Начнём с итогов недели. Релиз собран, осталась проверка диаризации на длинной встрече."},
				{StartMS: 46000, EndMS: 88000, SpeakerID: "SPEAKER_02", Source: "system", Text: "Я прогнал часовую запись, разделение спикеров стабильное. На следующей неделе добавлю ещё две встречи."},
				{StartMS: 92000, EndMS: 131000, SpeakerID: "SPEAKER_03", Source: "system", Text: "Документацию обновила, остались скриншоты интерфейса — этим займусь завтра."},
				{StartMS: 135000, EndMS: 176000, SpeakerID: "SPEAKER_01", Source: "microphone", Text: "Отлично. Тогда приоритет следующей недели — стабильность записи и браузерное расширение."},
			},
		},
		{
			uid:      uuidv7.New(),
			title:    "Планирование релиза",
			started:  base.AddDate(0, 0, 4).Add(11 * time.Hour),
			duration: 67 * time.Minute,
			status:   "warning",
			summary:  "## Итоги\n\nОпределили состав версии и оставили проверку диаризации на конец недели.\n\n- В релиз входят расширения браузера и исправления записи.\n- Проверку диаризации перенесли, чтобы успеть с документацией.",
			names:    map[string]string{"SPEAKER_01": "Заур", "SPEAKER_02": "Антон"},
			sources:  map[string]string{"SPEAKER_01": "microphone", "SPEAKER_02": "system"},
			lines: []model.Segment{
				{StartMS: 9000, EndMS: 51000, SpeakerID: "SPEAKER_01", Source: "microphone", Text: "Давайте определим состав версии. Предлагаю включить расширения и исправления записи."},
				{StartMS: 55000, EndMS: 98000, SpeakerID: "SPEAKER_02", Source: "system", Text: "Согласен, только проверку диаризации надо оставить на конец недели — иначе не успеем с документацией."},
				{StartMS: 102000, EndMS: 146000, SpeakerID: "SPEAKER_01", Source: "microphone", Text: "Принято. Тогда фиксируем состав и переносим проверку на пятницу."},
			},
		},
		{
			uid:      uuidv7.New(),
			title:    "Синхронизация по интеграциям",
			started:  base.AddDate(0, 0, 1).Add(10 * time.Hour),
			duration: 32 * time.Minute,
			status:   "completed",
			summary:  "## Итоги\n\nСогласовали контракт браузерного плагина и порядок обновления токенов.\n\n- Токен показывается один раз, хранение — в профиле браузера.\n- Обновление расширения не сбрасывает настройки.",
			names:    map[string]string{"SPEAKER_01": "Заур", "SPEAKER_02": "Мария"},
			sources:  map[string]string{"SPEAKER_01": "microphone", "SPEAKER_02": "system"},
			lines: []model.Segment{
				{StartMS: 7000, EndMS: 39000, SpeakerID: "SPEAKER_01", Source: "microphone", Text: "Проверим контракт плагина: токен выдаётся один раз и хранится в профиле браузера."},
				{StartMS: 43000, EndMS: 80000, SpeakerID: "SPEAKER_02", Source: "system", Text: "Да, и обновление расширения не должно сбрасывать настройки — иначе пользователи потеряют порт."},
			},
		},
	}

	for _, demo := range demos {
		saveDemo(cfg, st, demo)
		fmt.Printf("MEETING %s %s\n", demo.uid, demo.title)
	}
}

func saveDemo(cfg config.Config, st *store.Store, demo demoMeeting) {
	dir := filepath.Join(cfg.App.DataDir, "meetings", demo.started.Format("2006"), demo.started.Format("01"), demo.uid)
	audioDir := filepath.Join(dir, "audio")
	transcriptDir := filepath.Join(dir, "transcript")
	for _, p := range []string{audioDir, transcriptDir} {
		if err := os.MkdirAll(p, 0o700); err != nil {
			log.Fatal(err)
		}
	}

	micPath := filepath.Join(audioDir, "microphone.wav")
	sysPath := filepath.Join(audioDir, "system.wav")
	writeSilence(micPath, 320*time.Second)
	writeSilence(sysPath, 320*time.Second)
	arts := []model.Artifact{
		newArtifact(demo.uid, "mic_wav", micPath, "audio/wav"),
		newArtifact(demo.uid, "system_wav", sysPath, "audio/wav"),
	}

	var transcriptText string
	fragments := map[string][]model.Sample{}
	for i, line := range demo.lines {
		name := demo.names[line.SpeakerID]
		minutes := line.StartMS / 60000
		seconds := (line.StartMS / 1000) % 60
		transcriptText += fmt.Sprintf("[%02d:%02d] %s: %s\n", minutes, seconds, name, line.Text)
		fragments[line.SpeakerID] = append(fragments[line.SpeakerID], model.Sample{
			ID:      fmt.Sprintf("frag-%02d", i),
			StartMS: line.StartMS,
			EndMS:   line.EndMS,
			Source:  line.Source,
			Text:    line.Text,
		})
	}

	finished := demo.started.Add(demo.duration)
	meeting := model.Meeting{
		UID:           demo.uid,
		Title:         demo.title,
		StartedAt:     demo.started,
		FinishedAt:    &finished,
		DurationMS:    demo.duration.Milliseconds(),
		Status:        demo.status,
		Source:        "recording",
		SpeakerCount:  len(demo.names),
		SummaryStatus: "completed",
		Transcript:    transcriptText,
		Summary:       demo.summary,
		CreatedAt:     demo.started,
		UpdatedAt:     finished,
		Metadata:      map[string]string{"participant_count": fmt.Sprint(len(demo.names))},
	}
	if demo.status == "warning" {
		meeting.LastError = "Распознавание завершено с предупреждением: часть реплик короче 0,4 с не разделена по голосам."
	}
	if err := st.SaveMeeting(meeting); err != nil {
		log.Fatal(err)
	}
	for _, a := range arts {
		if err := st.SaveArtifact(a); err != nil {
			log.Fatal(err)
		}
	}
	for id, name := range demo.names {
		speakers := model.Speaker{
			MeetingUID:  demo.uid,
			ID:          id,
			DisplayName: name,
			Source:      demo.sources[id],
			Fragments:   fragments[id],
		}
		if err := st.SaveSpeaker(speakers); err != nil {
			log.Fatal(err)
		}
	}
	if err := st.SaveTranscriptSegments(demo.uid, demo.lines); err != nil {
		log.Fatal(err)
	}
}

func newArtifact(meetingUID, kind, path, mime string) model.Artifact {
	raw, err := os.ReadFile(path)
	if err != nil {
		log.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	return model.Artifact{
		UID:        uuidv7.New(),
		MeetingUID: meetingUID,
		Type:       kind,
		Path:       path,
		MIMEType:   mime,
		SizeBytes:  int64(len(raw)),
		SHA256:     hex.EncodeToString(sum[:]),
		Source:     "generated",
		CreatedAt:  time.Now(),
	}
}

// writeSilence writes a 16 kHz mono PCM16 WAV of the requested length. Only
// the duration matters: the screenshots never play the audio.
func writeSilence(path string, duration time.Duration) {
	const rate = 16000
	samples := int64(duration.Seconds() * rate)
	dataSize := samples * 2
	file, err := os.Create(path)
	if err != nil {
		log.Fatal(err)
	}
	defer file.Close()
	header := make([]byte, 44)
	copy(header[0:], "RIFF")
	binary.LittleEndian.PutUint32(header[4:], uint32(36+dataSize))
	copy(header[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(header[16:], 16)
	binary.LittleEndian.PutUint16(header[20:], 1)
	binary.LittleEndian.PutUint16(header[22:], 1)
	binary.LittleEndian.PutUint32(header[24:], rate)
	binary.LittleEndian.PutUint32(header[28:], rate*2)
	binary.LittleEndian.PutUint16(header[32:], 2)
	binary.LittleEndian.PutUint16(header[34:], 16)
	copy(header[36:], "data")
	binary.LittleEndian.PutUint32(header[40:], uint32(dataSize))
	if _, err := file.Write(header); err != nil {
		log.Fatal(err)
	}
	if _, err := io.CopyN(file, zeroReader{}, dataSize); err != nil {
		log.Fatal(err)
	}
}

type zeroReader struct{}

func (zeroReader) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 0
	}
	return len(p), nil
}
