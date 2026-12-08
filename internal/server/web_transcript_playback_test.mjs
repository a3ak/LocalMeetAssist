import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import vm from 'node:vm';
const source = fs.readFileSync(new URL('./web/app.js', import.meta.url), 'utf8');
function section(from, to) { const start = source.indexOf(from), end = source.indexOf(to, start); assert(start >= 0 && end > start); return source.slice(start, end); }
function fixture(text = '[00:01] Alice: wrong text\n[00:04] Me: my words') {
  const elements = new Map(), plays = [];
  const node = () => ({ children: [], handlers: {}, classList: { toggle() {}, add() {}, remove() {} }, append(...items) { this.children.push(...items); }, appendChild(item) { this.children.push(item); }, replaceChildren() { this.children = []; }, setAttribute(key, value) { this[key] = value; }, addEventListener(key, fn) { this.handlers[key] = fn; } });
  const $ = id => { if (!elements.has(id)) elements.set(id, node()); return elements.get(id); };
  $('#transcriptText').value = text;
  const detail = { meeting: { uid: 'meeting', duration_ms: 10000 }, speakers: [
    { id: 'S0', display_name: 'Alice', source: 'system', fragments: [{ start_ms: 1200, end_ms: 2900, source: 'system' }] },
    { id: 'MIC', display_name: 'Me', source: 'microphone', fragments: [{ start_ms: 4100, end_ms: 6300, source: 'microphone' }] },
  ] };
  const artifacts = [{ type: 'mic_wav', uid: 'mic' }, { type: 'system_wav', uid: 'system' }];
  const state = { detail, transcriptFullText: false };
  const ui = vm.createContext({ state, $, document: { createElement: node }, t: key => key, clockMS: ms => String(ms), audioArtifactURL: (uid, artifact) => `${uid}/${artifact.uid}`, stopSpeakerFragment() {}, playSpeakerFragment: (...args) => plays.push(args) });
  vm.runInContext(section('function transcriptUtteranceLines(', '// nextSpeakerID returns'), ui);
  return { ui, $, state, detail, artifacts, plays };
}

test('matches source and exact utterance timing independent of incorrect transcript text', () => {
  const { ui, detail, artifacts } = fixture();
  const rows = ui.transcriptUtteranceLines('[00:01] Alice: edited incorrect text\n[00:04] Me: own text');
  const system = ui.transcriptUtteranceAudio(rows[0], rows, detail, artifacts);
  assert.equal(system.url, 'meeting/system'); assert.equal(system.start, 1.05); assert.equal(system.end, 3.1);
  const mic = ui.transcriptUtteranceAudio(rows[1], rows, detail, artifacts);
  assert.equal(mic.url, 'meeting/mic'); assert.equal(mic.end, 6.5);
});

test('does not silently play the microphone for an unavailable or ambiguous remote speaker', () => {
  const { ui, detail, artifacts } = fixture();
  const rows = ui.transcriptUtteranceLines('[00:01] Alice: words');
  assert.equal(ui.transcriptUtteranceAudio(rows[0], rows, detail, artifacts.slice(0, 1)), null);
  detail.speakers.push({ ...detail.speakers[0], id: 'S1', source: 'microphone' });
  assert.equal(ui.transcriptUtteranceAudio(rows[0], rows, detail, artifacts), null);
  const mixed = ui.transcriptUtteranceAudio(rows[0], rows, detail, [{ type: 'mixed_opus', uid: 'archive' }]);
  assert.equal(mixed.url, 'meeting/archive');
});

test('old transcripts support hour timestamps, next timestamp bounds, short fallback and missing audio', () => {
  const { ui } = fixture();
  const rows = ui.transcriptUtteranceLines('[01:02:03] Old: text\ncontinuation\n[01:02:08] Old: next');
  assert.equal(rows[0].startMS, 3723000); assert.equal(rows[1].startMS, undefined);
  const detail = { meeting: { uid: 'old', duration_ms: 3800000 }, speakers: [] };
  const artifacts = [{ type: 'mixed_wav', uid: 'mix' }];
  assert.equal(ui.transcriptUtteranceAudio(rows[0], rows, detail, artifacts).end, 3728.2);
  assert.equal(ui.transcriptUtteranceAudio(rows[2], rows, detail, artifacts).end, 3748.2);
  assert.equal(ui.transcriptUtteranceAudio(rows[0], rows, detail, []), null);
});

test('inline correction and full-text/find-replace mode preserve one save payload without HTML injection', () => {
  const { ui, $, detail, artifacts, plays } = fixture('[00:01] Alice: <img src=x onerror=alert(1)>\n[00:04] Me: my words');
  ui.renderTranscriptUtterances(detail, artifacts);
  const first = $('#transcriptUtterances').children[0];
  assert.equal(first.children[2].value, '<img src=x onerror=alert(1)>');
  first.children[0].onclick();
  assert.equal(plays[0][1], 'meeting/system');
  first.children[2].value = 'corrected\nphrase'; first.children[2].handlers.input();
  assert.equal($('#transcriptText').value, '[00:01] Alice: corrected phrase\n[00:04] Me: my words');
  ui.toggleTranscriptMode();
  $('#transcriptText').value = '[00:01] Alice: full-text correction';
  ui.toggleTranscriptMode();
  assert.equal($('#transcriptUtterances').children[0].children[2].value, 'full-text correction');
});

test('untimed imported transcript remains editable in full-text mode', () => {
  const { ui, $, state, detail, artifacts } = fixture('Plain imported transcript');
  ui.renderTranscriptUtterances(detail, artifacts);
  assert.equal(state.transcriptFullText, true);
  assert.equal($('#transcriptText').value, 'Plain imported transcript');
});

test('utterance player stops at its end, toggles off, and ignores late load after another utterance starts', () => {
  const players = [];
  class Audio {
    constructor() { this.handlers = {}; this.paused = true; players.push(this); }
    addEventListener(name, fn) { this.handlers[name] = fn; }
    pause() { this.paused = true; }
    play() { this.paused = false; return Promise.resolve(); }
    load() {}
    removeAttribute() { this.src = ''; }
  }
  const ui = vm.createContext({ Audio, state: {}, document: { querySelectorAll: () => [] }, t: key => key, toast() {} });
  vm.runInContext(section('function stopSpeakerFragment(', '// Include the stable card ID'), ui);
  const button = () => ({ isConnected: true, classList: { add() {}, remove() {} }, setAttribute() {} });
  const first = button(), second = button();
  ui.playSpeakerFragment(first, 'system.wav', 1, 3);
  ui.playSpeakerFragment(second, 'system.wav', 4, 6);
  players[0].handlers.loadedmetadata();
  assert.equal(players[0].paused, true);
  players[1].handlers.loadedmetadata();
  assert.equal(players[1].currentTime, 4);
  assert.equal(players[1].paused, false);
  players[1].currentTime = 6; players[1].handlers.timeupdate();
  assert.equal(players[1].paused, true);
  assert.equal(ui.state.speakerPlayer, null);
  ui.playSpeakerFragment(first, 'system.wav', 1, 3);
  ui.playSpeakerFragment(first, 'system.wav', 1, 3);
  assert.equal(ui.state.speakerPlayer, null);
  assert.equal(players[2].src, '');
});

for (const language of ['ru', 'en']) test(`${language}: playback actions are localized`, () => {
  const messages = JSON.parse(fs.readFileSync(new URL(`./web/lang/${language}.json`, import.meta.url), 'utf8'));
  for (const key of ['play', 'audioUnavailable', 'fullText', 'utterances', 'utteranceText', 'playbackHint']) assert(messages['transcript.' + key]);
});
