import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import vm from 'node:vm';

const source = fs.readFileSync(new URL('./web/app.js', import.meta.url), 'utf8');
function section(from, to) {
  const start = source.indexOf(from), end = source.indexOf(to, start);
  assert(start >= 0 && end > start, `Missing UI function section: ${from}`);
  return source.slice(start, end);
}
function fixture(language = 'ru', ids = ['SPEAKER_00', 'SPEAKER_01']) {
  const cards = new Map(ids.map(id => {
    const classes = new Set(), warnings = [];
    return [id, {
      dataset: { speakerId: id }, classes, warnings,
      classList: { add: name => classes.add(name), remove: name => classes.delete(name) },
      querySelectorAll: selector => { assert.equal(selector, '.speaker-save-warning'); return [...warnings]; },
      querySelector: selector => {
        assert.equal(selector, '.speaker-name');
        return { appendChild: node => { warnings.push(node); node.remove = () => warnings.splice(warnings.indexOf(node), 1); } };
      },
    }];
  }));
  const document = {
    querySelectorAll: selector => { assert.equal(selector, '#speakersList .speaker'); return [...cards.values()]; },
    createElement: tag => {
      assert.equal(tag, 'p');
      return { setAttribute(name, value) { this[name] = value; }, set innerHTML(_) { throw new Error('Unescaped warning HTML'); } };
    },
  };
  const I18N = JSON.parse(fs.readFileSync(new URL(`./web/lang/${language}.json`, import.meta.url), 'utf8'));
  const context = vm.createContext({ document, I18N, I18N_FALLBACK: {}, state: {} });
  vm.runInContext(section('function t(', '\nfunction applyStaticTranslations('), context);
  vm.runInContext(section('function speakerLabel(', '\nfunction renderArtifacts('), context);
  return { context, cards, I18N };
}
const plain = value => JSON.parse(JSON.stringify(value));

for (const language of ['ru', 'en']) {
  test(`${language}: every enrollment warning names its speaker and stays on the correct card`, () => {
    const { context: ui, cards, I18N } = fixture(language);
    const codes = Object.keys(I18N).filter(key => key.startsWith('speakers.warn.') && key !== 'speakers.warn.unknown')
      .map(key => key.slice('speakers.warn.'.length));
    const details = codes.map(code => ({ speaker_id: 'SPEAKER_01', speaker_name: 'Иван', code }));
    // Same warning and same name on another card must not disappear during deduplication.
    details.push({ speaker_id: 'SPEAKER_00', speaker_name: 'Иван', code: 'inconsistent_samples' }, details[0]);
    const notices = ui.speakerEnrollmentWarnings({ warnings: codes, warning_details: details });
    assert.equal(notices.length, codes.length + 1);
    for (const notice of notices) assert(notice.message.startsWith(`${notice.speakerID} — Иван: `));
    ui.showSpeakerWarnings(notices);
    assert.equal(cards.get('SPEAKER_00').warnings.length, 1);
    assert.equal(cards.get('SPEAKER_01').warnings.length, codes.length);
    assert(cards.get('SPEAKER_01').classes.has('speaker-has-warning'));
    assert.equal(cards.get('SPEAKER_01').warnings[0].role, 'status');
    ui.showSpeakerWarnings([]);
    assert.equal(cards.get('SPEAKER_01').warnings.length, 0);
    assert(!cards.get('SPEAKER_01').classes.has('speaker-has-warning'));
  });
}

test('labels use saved names as fallback, preserve IDs for unnamed speakers, and never render names as HTML', () => {
  const { context: ui, cards } = fixture();
  assert.equal(ui.speakerLabel('SPEAKER_00', ' SPEAKER_00 '), 'SPEAKER_00');
  assert.equal(ui.speakerLabel('SPEAKER_00', '  '), 'SPEAKER_00');
  const name = '<img src=x onerror=alert(1)>';
  const notices = ui.speakerEnrollmentWarnings({ warning_details: [
    { speaker_id: 'SPEAKER_00', code: 'inconsistent_samples' },
    { speaker_id: 'SPEAKER_01', code: 'future_warning' },
  ] }, [{ id: 'SPEAKER_00', display_name: name }]);
  ui.showSpeakerWarnings(notices);
  assert(cards.get('SPEAKER_00').warnings[0].textContent.includes(name));
  assert(notices[1].message.startsWith('SPEAKER_01: '));
  assert(notices[1].message.includes('future_warning'));
  assert(!notices[1].message.includes('speakers.warn.'));
});

test('legacy and global warnings remain available without repeating per-speaker warnings', () => {
  const { context: ui, I18N } = fixture();
  assert.deepEqual(plain(ui.speakerEnrollmentWarnings({ warnings: ['no_clean_samples', 'no_clean_samples'] })), [
    { speakerID: '', message: I18N['speakers.warn.no_clean_samples'] },
  ]);
  const notices = ui.speakerEnrollmentWarnings({ skipped: true, reason: 'audio_archived',
    warnings: ['audio_unavailable', 'inconsistent_samples', 'enrollment_failed'],
    warning_details: [{ speaker_id: 'SPEAKER_01', speaker_name: 'Иван', code: 'inconsistent_samples' }],
  });
  assert.equal(notices.length, 2);
  assert.equal(notices[0].speakerID, 'SPEAKER_01');
  assert.equal(notices[1].message, I18N['speakers.warn.enrollment_failed']);
});

test('saving shows addressed diagnostics after rebuilding the cards, even when audio is archived', async () => {
  const { context: ui, cards, I18N } = fixture();
  const editor = { uid: 'meeting', dirty: true, items: [], names: new Map([['SPEAKER_01', 'Иван']]),
    assignments: new Map(), merges: new Map(), creates: new Map(), personIDs: new Map(), confirm: new Set(), reject: new Set() };
  ui.state.speakerEditor = editor;
  const button = { disabled: false }, messages = [];
  ui.$ = selector => { assert.equal(selector, '#saveSpeakerChanges'); return button; };
  ui.api = async (path, options) => {
    assert.equal(path, '/api/v1/meetings/meeting/speakers');
    assert.equal(options.json.names.SPEAKER_01, 'Иван');
    return { voice_enrollment: { skipped: true, reason: 'audio_archived', warnings: ['audio_unavailable', 'inconsistent_samples'],
      warning_details: [{ speaker_id: 'SPEAKER_01', speaker_name: 'Иван', code: 'inconsistent_samples' }] } };
  };
  ui.openDetail = async uid => { ui.state.speakerEditor = { uid }; };
  ui.toast = message => messages.push(message);
  await ui.saveSpeakerChanges();
  assert(messages[0].includes(I18N['speakers.saved']));
  assert(messages[0].includes(I18N['speakers.audioArchived']));
  assert(messages[0].includes('SPEAKER_01 — Иван: '));
  assert.equal(cards.get('SPEAKER_00').warnings.length, 0);
  assert.equal(cards.get('SPEAKER_01').warnings.length, 1);
});

test('move and merge errors identify both cards, even with identical names', () => {
  const { context: ui } = fixture();
  vm.runInContext(section('function moveSpeakerFragments(', '\nfunction stopSpeakerFragment('), ui);
  ui.CSS = { escape: id => id };
  ui.state.speakerEditor = { items: [{ id: 'SPEAKER_00', source: 'microphone' }, { id: 'SPEAKER_01', source: 'system' }],
    names: new Map([['SPEAKER_00', 'Иван'], ['SPEAKER_01', 'Иван']]) };
  const fragment = { closest: () => ({ dataset: { speakerId: 'SPEAKER_00' } }) };
  ui.document.querySelector = selector => selector.startsWith('.speaker-fragment') ? fragment : {};
  const messages = [];
  ui.toast = message => messages.push(message);
  ui.markSpeakerEditorDirty = () => {};
  ui.moveSpeakerFragments(['fragment-1'], 'SPEAKER_01');
  ui.mergeSpeakerDraft('SPEAKER_00', 'SPEAKER_01');
  assert.equal(messages.length, 2);
  for (const message of messages) {
    assert(message.includes('SPEAKER_00 — Иван'));
    assert(message.includes('SPEAKER_01 — Иван'));
  }
  assert(messages[0].includes('fragment-1'));
});
