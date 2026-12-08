import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import vm from 'node:vm';

const source = fs.readFileSync(new URL('./web/app.js', import.meta.url), 'utf8');
function section(from, to) {
  const start = source.indexOf(from), end = source.indexOf(to, start);
  assert(start >= 0 && end > start);
  return source.slice(start, end);
}
function fixture() {
  const timers = [], cards = [];
  const element = () => ({ handlers: {}, dataset: {}, classList: { add() {}, remove() {}, toggle() {} }, addEventListener(type, fn) { this.handlers[type] = fn; }, setAttribute() {} });
  const speakers = ['A', 'B'].map(id => ({ id, display_name: id, source: 'system', fragments: Array.from({ length: 5 }, (_, i) => ({ id: id + i, text: id + i })) }));
  const document = {
    createElement() {
      const card = element();
      card.ownerDocument = document;
      card.all = element(); card.name = element(); card.title = element();
      card.querySelector = selector => ({ '.speaker-fragments-select-all': card.all, '.speaker-name input': card.name, '.speaker-card-title': card.title })[selector];
      card.querySelectorAll = selector => selector === '.speaker-fragment' ? card.fragments : [];
      Object.defineProperty(card, 'innerHTML', { set(html) {
        card.html = html;
        card.fragments = speakers.find(s => s.id === card.dataset.speakerId).fragments.map(f => {
          const node = element(); node.dataset.fragmentId = f.id; node.checkbox = element();
          node.querySelector = selector => selector === '.fragment-select' ? node.checkbox : null;
          return node;
        });
      }});
      cards.push(card); return card;
    },
    querySelectorAll(selector) {
      if (selector === '#speakersList .speaker') return cards;
      if (selector === '#speakersList .speaker-fragment') return cards.flatMap(c => c.fragments);
      if (selector === '#speakersList .fragment-select') return cards.flatMap(c => c.fragments.map(f => f.checkbox));
      throw new Error(selector);
    },
  };
  const controls = new Map();
  const editor = { items: speakers, artifacts: [], uid: 'meeting', names: new Map(), selected: new Set(), anchor: null, assignments: new Map(), merges: new Map(), creates: new Map(), confirm: new Set(), reject: new Set(), personIDs: new Map() };
  const ui = vm.createContext({ document, state: { speakerEditor: editor }, setTimeout: fn => timers.push(fn), Date, t: key => key, esc: x => x, sampleSource: () => null, preferredAudioArtifact: () => null, clockMS: () => '', speakerVoiceHTML: () => '', $: id => { if (!controls.has(id)) controls.set(id, {}); return controls.get(id); } });
  vm.runInContext(section('function speakerCard(', '\n// nextSpeakerID'), ui);
  vm.runInContext(section('function updateSpeakerEditorStatus(', '\nfunction refreshSpeakerTargetNames('), ui);
  speakers.forEach(s => ui.speakerCard(s));
  const fragment = id => cards.flatMap(c => c.fragments).find(n => n.dataset.fragmentId === id);
  const click = (id, shift = false) => {
    const node = fragment(id), box = node.checkbox;
    box.checked = !box.checked;
    let prevented = false;
    box.handlers.click({ shiftKey: shift, preventDefault() { prevented = true; }, stopPropagation() {} });
    if (prevented) box.checked = !box.checked; // browser cancels checkbox activation
    else box.handlers.change();
    while (timers.length) timers.shift()();
  };
  return { ui, editor, cards, fragment, click, flush: () => { while (timers.length) timers.shift()(); } };
}

test('checkbox Shift range uses last still-active selection after an accidental check and uncheck', () => {
  const { click, editor, fragment } = fixture();
  click('A0'); click('A3'); click('A3');
  assert.equal(editor.anchor, 'A0');
  click('A2', true);
  assert.deepEqual([...editor.selected], ['A0', 'A1', 'A2']);
  assert.equal(editor.anchor, 'A0');
  assert.equal(fragment('A2').checkbox.checked, true);
  assert.equal(fragment('A3').checkbox.checked, false);
});

test('row clicks and checkbox clicks share active anchor; empty selection has no stale anchor', () => {
  const { ui, click, editor, fragment, flush } = fixture();
  click('A0'); ui.toggleSpeakerFragment(fragment('A3'), false); ui.toggleSpeakerFragment(fragment('A3'), false);
  ui.toggleSpeakerFragment(fragment('A2'), true);
  flush();
  assert.deepEqual([...editor.selected], ['A0', 'A1', 'A2']);
  for (const id of [...editor.selected]) ui.setFragmentSelected(fragment(id), false);
  assert.equal(editor.anchor, null);
  click('A4', true);
  assert.deepEqual([...editor.selected], ['A4']);
});

test('per-speaker select-all supports partial state and preserves other speakers selection', () => {
  const { cards, editor, click } = fixture();
  click('B0'); click('A1');
  assert.equal(cards[0].all.indeterminate, true);
  assert.equal(cards[0].all.checked, false);
  cards[0].all.checked = true; cards[0].all.handlers.change();
  assert.equal(cards[0].all.checked, true);
  assert.equal(cards[0].all.indeterminate, false);
  assert.equal(editor.selected.size, 6);
  cards[0].all.checked = false; cards[0].all.handlers.change();
  assert.deepEqual([...editor.selected], ['B0']);
  assert.equal(editor.anchor, 'B0');
});

test('select-all reads current ownership after a fragment move and enables an empty target', () => {
  const { ui, cards, editor } = fixture();
  const moved = cards[0].fragments.splice(0, 1)[0];
  cards[1].fragments.push(moved);
  cards[0].all.checked = true; cards[0].all.handlers.change();
  assert(!editor.selected.has(moved.dataset.fragmentId));
  cards[1].all.checked = true; cards[1].all.handlers.change();
  assert(editor.selected.has(moved.dataset.fragmentId));
  cards[0].fragments = [];
  ui.updateSpeakerEditorStatus();
  assert.equal(cards[0].all.disabled, true);
  assert.equal(cards[0].all.checked, false);
});

test('dragging an unselected utterance resets group indicators and the active anchor', () => {
  const { cards, editor, fragment } = fixture();
  cards[0].all.checked = true; cards[0].all.handlers.change();
  fragment('B2').handlers.dragstart({ dataTransfer: { setData() {} } });
  assert.deepEqual([...editor.selected], ['B2']);
  assert.equal(editor.anchor, 'B2');
  assert.equal(cards[0].all.checked, false);
  assert.equal(cards[0].all.indeterminate, false);
  assert.equal(cards[1].all.indeterminate, true);
});

test('removing a non-anchor keeps the active anchor; reverse Shift ranges preserve it', () => {
  const { editor, click } = fixture();
  click('A0'); click('A4'); click('A0');
  assert.equal(editor.anchor, 'A4');
  click('A2', true);
  assert.deepEqual(new Set(editor.selected), new Set(['A2', 'A3', 'A4']));
  assert.equal(editor.anchor, 'A4');
});

test('speaker layout scopes name width and prevents checkbox and label stretching', () => {
  const css = fs.readFileSync(new URL('./web/app.css', import.meta.url), 'utf8');
  assert.doesNotMatch(css, /\.speaker\s+input\s*\{/);
  assert.match(css, /#speakersList input\[type=checkbox\]\{[^}]*width:16px;[^}]*padding:0;[^}]*margin:0;/);
  assert.match(css, /#speakersList label\.speaker-select-all\{[^}]*flex-direction:row;/);
  assert.match(css, /grid-template-columns:16px 30px minmax\(0,1fr\)/);
  assert.match(css, /#speakersList \.speaker\.merged-away\{display:none\}/);
  assert.match(css, /#speakersList \.speaker\.speaker-has-warning\{/);
  assert.match(css, /#speakersList \.speaker\.drag-over\{/);
  assert.match(css, /\.speaker-fragments-head\{[^}]*padding:0 10px;/);
  assert.match(css, /\.speaker-name-field\{display:flex;align-items:center;/);
  assert.match(css, /\.speaker-name-field \.speaker-voice\{[^}]*justify-content:flex-end;/);
  const { cards } = fixture();
  assert(cards[0].html.indexOf('speaker-card-head') < cards[0].html.indexOf('speaker-fragments-head'));
  assert(cards[0].html.indexOf('speaker-name') < cards[0].html.indexOf('speaker-fragments-head'));
});

for (const language of ['ru', 'en']) test(`${language}: select-all label exists and is rendered as a checkbox`, () => {
  const dict = JSON.parse(fs.readFileSync(new URL(`./web/lang/${language}.json`, import.meta.url), 'utf8'));
  assert(dict['speakers.selectAllFragments']);
  const { cards } = fixture();
  assert.match(cards[0].html, /type="checkbox"/);
  assert.match(cards[0].html, /speakers.selectAllFragments/);
});
