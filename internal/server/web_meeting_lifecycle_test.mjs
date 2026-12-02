import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import vm from 'node:vm';

const source = fs.readFileSync(new URL('./web/app.js', import.meta.url), 'utf8');
const messages = JSON.parse(fs.readFileSync(new URL('./web/lang/en.json', import.meta.url), 'utf8'));
function section(from, to) {
  const start = source.indexOf(from), end = source.indexOf(to, start);
  assert(start >= 0 && end > start, `Missing UI section: ${from}`);
  return source.slice(start, end);
}
function media() {
  return { paused: false, src: 'recording.wav', loads: 0,
    pause() { this.paused = true; }, removeAttribute(name) { assert.equal(name, 'src'); this.src = ''; },
    load() { this.loads++; } };
}
function fixture() {
  const elements = new Map(), toasts = [];
  const $ = selector => {
    if (!elements.has(selector)) {
      const classes = new Set(), listeners = new Map();
      elements.set(selector, { open: true, disabled: false, classList: {
        add: name => classes.add(name), remove: name => classes.delete(name), contains: name => classes.has(name), toggle() {},
      }, listeners, querySelectorAll: () => [], addEventListener(name, callback) { listeners.set(name, callback); },
      close() { this.open = false; listeners.get('close')?.(); } });
    }
    return elements.get(selector);
  };
  const state = { recording: null, recordingStopping: false, speakerPlayer: null, detailTimer: 9 };
  const ui = vm.createContext({ state, $, $$: () => [], document: { querySelectorAll: () => [] },
    t: (key, vars = {}) => Object.entries(vars).reduce((text, [name, value]) => text.replaceAll(`{${name}}`, value), messages[key] || key),
    confirm: () => true, toast: message => toasts.push(message), clearTimeout() {}, clearInterval() {}, setInterval: () => 1,
    loadMeetings: async () => {}, scheduleProcessingPoll() {} });
  vm.runInContext(section('function stopSpeakerFragment(', '\nfunction playSpeakerFragment('), ui);
  vm.runInContext(section('function stopDetailAudio(', '\nfunction renderArtifacts('), ui);
  vm.runInContext(section('function cleanupDetailDialog(', '\n$("#startBtn").onclick'), ui);
  vm.runInContext(section('function closeDetailWithCheck(', '\n$("#saveSummary").onclick'), ui);
  return { ui, $, state, toasts };
}

for (const mode of ['button', 'escape', 'native', 'programmatic']) {
  test(`closing detail via ${mode} stops file playback, detached fragments and pending audio loads`, () => {
    const { ui, $, state } = fixture(), file = media(), fragment = media(), unrelated = media();
    $('#detailDialog').querySelectorAll = () => [file];
    state.speakerPlayer = { audio: fragment };
    if (mode === 'button') $('#closeDetail').onclick();
    else if (mode === 'programmatic') ui.closeDialog('#detailDialog');
    else if (mode === 'native') $('#detailDialog').close();
    else {
      const event = { preventDefault() { this.prevented = true; } };
      $('#detailDialog').listeners.get('cancel')(event);
      if (!event.prevented) $('#detailDialog').close();
    }
    for (const player of [file, fragment]) { assert(player.paused); assert.equal(player.src, ''); assert(player.loads > 0); }
    assert.equal(state.speakerPlayer, null);
    assert.equal(state.detailTimer, null);
    assert.equal(unrelated.paused, false);
  });
}

test('declining to discard speaker edits keeps the card and playback open', () => {
  const { ui, $, state } = fixture(), audio = media();
  ui.confirm = () => false;
  state.speakerEditor = { dirty: true };
  $('#detailDialog').querySelectorAll = () => [audio];
  $('#closeDetail').onclick();
  assert($('#detailDialog').open); assert(!audio.paused);
  const event = { preventDefault() { this.prevented = true; } };
  $('#detailDialog').listeners.get('cancel')(event);
  assert(event.prevented); assert(!audio.paused);
});

test('rebuilding files stops the old players before removing them from the DOM', () => {
  const { ui, $ } = fixture(), audio = media();
  $('#detailDialog').querySelectorAll = () => [audio];
  Object.defineProperty($('#artifactsList'), 'innerHTML', { set() { assert(audio.paused); assert.equal(audio.src, ''); } });
  ui.renderAudioConversion = () => {};
  vm.runInContext(section('function renderArtifacts(', '\nfunction renderAudioConversion('), ui);
  ui.renderArtifacts([], 'meeting');
});

test('leaving the files tab pauses its player without discarding the playback source', () => {
  const { ui } = fixture(), audio = media();
  ui.document.querySelectorAll = () => [audio];
  vm.runInContext(section('function showTab(', '\nasync function saveMeetingField('), ui);
  ui.showTab('jobs');
  assert(audio.paused); assert.equal(audio.src, 'recording.wav');
});

const recording = { uid: 'meeting', title: 'Dion', started_at: '2026-11-30T14:05:04Z' };
function recordingFixture() {
  const ctx = fixture();
  vm.runInContext(section('function renderRecordingState(', '\nfunction startRecordingFallbackPoll('), ctx.ui);
  vm.runInContext(section('async function stopRecording(', '\nasync function openDetail('), ctx.ui);
  ctx.ui.renderRecordingState(recording);
  return ctx;
}
for (const refreshFails of [false, true]) {
  test(`a failed stop does not hide the recording or freeze its timer (refresh failure: ${refreshFails})`, async () => {
    const { ui, $, state, toasts } = recordingFixture();
    ui.api = async path => {
      if (path.endsWith('/stop')) throw new Error('native audio capture did not stop in time');
      if (refreshFails) throw new Error('offline');
      return { active: true, meeting: recording };
    };
    await ui.stopRecording();
    assert.equal(state.recording.uid, recording.uid);
    assert.equal(state.recordingStopping, false);
    assert.equal($('#stopBtn').disabled, false);
    assert(!$('#stopBtn').classList.contains('hidden'));
    assert(state.timer);
    assert.deepEqual(toasts, ['native audio capture did not stop in time']);
  });
}
for (const active of [true, false]) {
  test(`202 stop response is reconciled with actual capture activity: ${active}`, async () => {
    const { ui, $, state, toasts } = recordingFixture();
    ui.api = async path => path.endsWith('/stop') ? recording : { active, meeting: active ? recording : null };
    await ui.stopRecording();
    assert.equal(Boolean(state.recording), active);
    assert.equal($('#stopBtn').classList.contains('hidden'), !active);
    assert.equal(toasts[0], active ? messages['record.stopping'] : 'Recording “Dion” saved');
  });
}

test('a heartbeat during Stop cannot re-enable another simultaneous stop request', async () => {
  const { ui, $, state } = recordingFixture();
  let release, requests = 0;
  ui.api = async path => {
    if (path.endsWith('/stop')) { requests++; await new Promise(resolve => { release = resolve; }); return recording; }
    return { active: false };
  };
  const stopping = ui.stopRecording();
  ui.renderRecordingState(recording);
  assert($('#stopBtn').disabled);
  await ui.stopRecording(); assert.equal(requests, 1);
  release(); await stopping;
  assert.equal(state.recording, null);
});

test('split dialog uses the full prepared audio duration, even when saved duration is too short', async () => {
  const { ui, $, state, toasts } = fixture();
  vm.runInContext(section('function canSplitMeeting(', '\nasync function confirmSplitMeeting('), ui);
  state.selectedMeetings = new Set(['meeting']);
  const artifact = { type: 'mixed_wav', uid: 'mixed' };
  ui.api = async path => path.endsWith('/preview-audio')
    ? { artifact, duration_ms: 240000 }
    : { meeting: { ...recording, status: 'failed', duration_ms: 90000, finished_at: '2026-11-30T15:05:04Z' }, artifacts: [artifact] };
  ui.preferredAudioArtifact = () => artifact;
  ui.audioArtifactURL = () => 'audio.wav';
  ui.formatDuration = () => '4 min';
  ui.splitTimecode = () => '04:00';
  ui.setSplitPoint = () => {};
  Object.assign($('#splitAudio'), media());
  $('#splitDialog').showModal = () => {};
  await ui.openSplitDialog();
  assert.equal(state.split.duration, 240000);
  assert.equal($('#splitRange').max, '180000');
  assert.equal(toasts.length, 0);
});

test('split eligibility uses capture completion instead of pipeline success', () => {
  const { ui, state } = fixture();
  vm.runInContext(section('function canSplitMeeting(', '\nasync function openSplitDialog('), ui);
  const meeting = { ...recording, status: 'failed', finished_at: '2026-11-30T15:05:04Z' };
  for (const status of ['completed', 'warning', 'failed', 'canceled', 'queued', 'processing']) {
    assert(ui.canSplitMeeting({ meeting: { ...meeting, status }, recording_active: false }));
  }
  for (const status of ['starting', 'recording']) assert(!ui.canSplitMeeting({ meeting: { ...meeting, status } }));
  assert(!ui.canSplitMeeting({ meeting, recording_active: true }));
  assert(!ui.canSplitMeeting({ meeting, processing_active: true }));
  for (const finished_at of [null, '', 'not-a-date', '2026-11-30T13:05:04Z']) {
    assert(!ui.canSplitMeeting({ meeting: { ...meeting, finished_at } }));
  }
  assert(ui.canSplitMeeting({ meeting: { ...meeting, status: 'completed', finished_at: null } }));
  state.recording = recording;
  assert(!ui.canSplitMeeting({ meeting }));
  assert(ui.canSplitMeeting({ meeting, recording_active: false }), 'fresh detail overrides stale local status');
});
