import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import vm from 'node:vm';
const source = fs.readFileSync(new URL('./web/app.js', import.meta.url), 'utf8');
function section(from, to) { const start = source.indexOf(from), end = source.indexOf(to, start); assert(start >= 0 && end > start); return source.slice(start, end); }
function fixture() {
  const element = () => ({ children: [], dataset: {}, attributes: {}, classes: new Set(), append(...nodes) { this.children.push(...nodes); }, appendChild(node) { this.children.push(node); }, replaceChildren() { this.children = []; }, setAttribute(key, value) { this.attributes[key] = value; }, removeAttribute(key) { delete this.attributes[key]; } });
  const root = element(); root.querySelectorAll = () => root.children;
  const toolbar = element(); toolbar.classList = { toggle(name, on) { on ? toolbar.classes.add(name) : toolbar.classes.delete(name); } }; toolbar.getBoundingClientRect = () => ({ height: 80, bottom: 180 });
  const pane = { scrollTop: 0, getBoundingClientRect: () => ({ top: 100 }), scrollTo({ top, behavior }) { this.scrollTop = top; this.behavior = behavior; } };
  const cards = ['A', 'B', 'C'].map((id, index) => ({ dataset: { speakerId: id }, getBoundingClientRect: () => ({ top: 250 + index * 500 - pane.scrollTop }) }));
  const editor = { items: cards.map(c => ({ id: c.dataset.speakerId })), names: new Map([['A', '<img onerror=alert(1)>'], ['B', 'Same name'], ['C', 'Same name']]), merges: new Map(), selected: new Set(['fragment-1']) };
  const ui = vm.createContext({ state: { speakerEditor: editor }, $: id => ({ '#speakerNavigation': root, '#speakerToolbar': toolbar, '#tab-speakers': pane })[id], document: { querySelectorAll: () => cards, createElement() { const e = element(); e.classList = { toggle(name, on) { on ? e.classes.add(name) : e.classes.delete(name); } }; return e; } }, t: (key, vars = {}) => key + (vars.name || '') });
  vm.runInContext(section('function renderSpeakerNavigation(', '// speakerVoiceHTML'), ui);
  return { ui, editor, root, toolbar, pane, cards };
}

test('small navigation pills preserve IDs with duplicate names and render names as plain text', () => {
  const { ui, root, editor } = fixture(); ui.renderSpeakerNavigation();
  assert.equal(root.children.length, 3);
  assert.equal(root.children[0].children[1].textContent, editor.names.get('A'));
  assert.equal(root.children[1].dataset.speakerId, 'B');
  assert.equal(root.children[2].dataset.speakerId, 'C');
  assert(root.children[0].classes.has('active'));
});

test('click scrolls only the pane and positions card below full sticky panel without touching selection', () => {
  const { ui, root, pane, editor, cards } = fixture(); ui.renderSpeakerNavigation();
  root.children[1].onclick();
  assert.equal(pane.scrollTop, 564);
  assert.equal(cards[1].getBoundingClientRect().top, 186);
  assert.equal(editor.navigationID, 'B');
  assert.deepEqual([...editor.selected], ['fragment-1']);
  assert.equal(root.children[1].attributes['aria-current'], 'true');
});

test('scroll highlights the current speaker; rename/add/merge rebuild excludes hidden merged cards', () => {
  const { ui, editor, root, pane } = fixture(); ui.renderSpeakerNavigation();
  pane.scrollTop = 1064; ui.updateSpeakerNavigation();
  assert.equal(editor.navigationID, 'C');
  editor.names.set('B', 'Renamed'); editor.merges.set('A', 'B');
  ui.renderSpeakerNavigation();
  assert.deepEqual(root.children.map(b => b.dataset.speakerId), ['B', 'C']);
  assert.equal(root.children[0].children[1].textContent, 'Renamed');
  const before = pane.scrollTop; ui.navigateToSpeaker('A'); assert.equal(pane.scrollTop, before);
  editor.items.push({ id: 'D' }); editor.names.set('D', 'New speaker'); ui.renderSpeakerNavigation();
  assert.equal(root.children[2].dataset.speakerId, 'D');
});

test('empty speaker list hides the combined toolbar', () => {
  const { ui, editor, toolbar, root } = fixture(); editor.items = []; ui.renderSpeakerNavigation();
  assert(toolbar.classes.has('hidden')); assert.equal(root.children.length, 0);
});

test('toolbar keeps short visible labels and decorative icons instead of ambiguous icon-only buttons', () => {
  const html = fs.readFileSync(new URL('./web/index.html', import.meta.url), 'utf8');
  const css = fs.readFileSync(new URL('./web/app.css', import.meta.url), 'utf8');
  for (const id of ['moveSelectedSpeakerFragments', 'discardSpeakerChanges', 'saveSpeakerChanges', 'addSpeaker']) {
    const button = html.match(new RegExp(`<button id="${id}"[^>]*>[\\s\\S]*?<\\/button>`))?.[0];
    assert(button);
    assert.match(button, /data-i18n-title=/);
    assert.match(button, /<svg[^>]*aria-hidden="true"/);
    assert.match(button, /<span data-i18n="speakers\.[^"]+">[^<]+<\/span>/);
  }
  assert.match(css, /#speakerBulkActions>button\{[^}]*min-height:30px;[^}]*padding:5px 8px;/);
  assert.doesNotMatch(css, /\.speaker-bulk-actions>span\{[^}]*margin-right:auto/);
  for (const language of ['ru', 'en']) {
    const messages = JSON.parse(fs.readFileSync(new URL(`./web/lang/${language}.json`, import.meta.url), 'utf8'));
    for (const key of ['moveShort', 'saveShort', 'addShort', 'dirtyShort', 'selectedShort']) assert(messages['speakers.' + key]);
  }
});

test('pills stay compact and combined toolbar pins at pane top with reduced initial gap', () => {
  const css = fs.readFileSync(new URL('./web/app.css', import.meta.url), 'utf8');
  assert.match(css, /\.speaker-toolbar\{position:sticky;top:0;/);
  assert.match(css, /#detailDialog #tab-speakers\{padding-top:4px\}/);
  assert.match(css, /#speakerNavigation \.speaker-nav-pill\{[^}]*min-height:24px;[^}]*font-size:11px;/);
  assert.match(source, /function refreshSpeakerTargetNames\([\s\S]*?renderSpeakerNavigation\(\);/);
});
