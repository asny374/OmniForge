// Run from Source with the bundled Node and frontend dependencies.
const fs = require('node:fs');
const assert = require('node:assert/strict');
const ts = require('typescript');
function loadComponent(name, imports = {}) {
  const src = fs.readFileSync(__dirname + '/src/components/' + name + '.ts', 'utf8');
  const code = ts.transpileModule(src, {
    compilerOptions: { target: ts.ScriptTarget.ES2022, module: ts.ModuleKind.CommonJS },
  }).outputText;
  const result = {};
  new Function('exports', 'require', code)(result, (id) => imports[id]);
  return result;
}
const links = loadComponent('propLinks');
const { linkedRows } = links;
const make = (key, line, value = 'CN') => ({ key, line, value });
const sample = process.argv[2]
  ? fs.readFileSync(process.argv[2], 'utf8')
  : 'ro.miui.region=CN\nro.miui.cust_variant=cn\nro.vendor.miui.region=CN\nro.vendor.miui.cust_variant=cn';
const rows = sample.split(/\r?\n/).map((s, i) => make(s.split('=')[0], i + 1, s.slice(s.indexOf('=') + 1)));
const actual = linkedRows(rows, 'ro.miui.region', 1, []);
assert.deepEqual(
  actual.map((r) => r.key),
  ['ro.miui.cust_variant', 'ro.vendor.miui.region', 'ro.vendor.miui.cust_variant'],
);
console.log(
  'Region links',
  actual.map((r) => r.line),
);
const version = [
  make('ro.build.version.incremental', 1),
  make('ro.vendor.build.version.incremental', 3),
  make('ro.build.fingerprint', 6),
  make('ro.build.fingerprint.other', 9),
];
assert.deepEqual(
  linkedRows(version, version[0].key, 1, []).map((r) => r.line),
  [3, 6],
);
const group = [
  ['a', 'b'],
  ['a', 'b', 'c'],
];
const doc = [make('a', 1), make('a', 3), make('b', 4, '<img src=x>'), make('z', 7)];
assert.deepEqual(
  linkedRows(doc, 'a', 1, group).map((r) => r.line),
  [3, 4],
);
assert.equal(linkedRows(doc, 'a', 1, []).length, 1);
assert.equal(linkedRows(doc, 'A', 0, group).length, 0);
const log = loadComponent('LogViewer');
const { PropEditor } = loadComponent('PropEditor', {
  './propLinks': links,
  './LogViewer': { escapeHtml: log.escapeHtml, ReusableLogViewer: class {} },
  '../bridge/backend': {},
});
const editor = new PropEditor();
const box = { innerHTML: '', querySelectorAll: () => [] };
editor.container = { querySelector: () => box };
editor.snapshot = { properties: doc };
editor.links = group;
editor.draft = { ...doc[0], value: 'US' };
editor.showLinks();
assert.match(box.innerHTML, /data-related="4" disabled/);
assert.ok(!box.innerHTML.includes('<img'));
assert.ok(box.innerHTML.includes('&lt;img'));
editor.saved = { ...editor.draft, delete: true };
editor.draft = { key: '', line: 0, value: '' };
editor.snapshot = { properties: [make('a', 1), make('b', 2)] };
editor.showLinks();
assert.match(box.innerHTML, /已删除/);
assert.match(box.innerHTML, /data-related="1" >/);
assert.match(box.innerHTML, /data-related="2" >/);
editor.snapshot = { properties: Array.from({ length: 13 }, (_, i) => make('b', i + 1)) };
editor.linkPage = 1;
editor.showLinks();
assert.match(box.innerHTML, /data-related="13"/);
assert.doesNotMatch(box.innerHTML, /data-related="10"/);
console.log('Prop link checks passed');

// Exercise the editor's post-save state without a WebView or a real project.
(async () => {
  let expected;
  const api = {
    async editProp(tree, file, hash, edit) {
      assert.equal(hash, 'before');
      assert.deepEqual(edit, expected);
      const properties = edit.delete ? [make('b', 1), make('a', 2)] : [make('a', 1, 'US'), make('b', 2), make('a', 3)];
      return { ok: true, data: { properties, sha256: 'after', history: [] } };
    },
  };
  const { PropEditor: Editor } = loadComponent('PropEditor', {
    './propLinks': links,
    './LogViewer': { escapeHtml: log.escapeHtml, ReusableLogViewer: class {} },
    '../bridge/backend': { Backend: api },
  });
  for (const remove of [false, true]) {
    const view = new Editor();
    view.container = { querySelector: () => box };
    view.snapshot = { properties: [make('a', 1), make('b', 2), make('a', 3)], sha256: 'before' };
    view.draft = { ...make('a', 1, 'US'), delete: false };
    view.links = group;
    expected = { ...view.draft, value: remove ? '' : 'US', delete: remove };
    await view.save(remove);
    assert.equal(view.error, '');
    view.showLinks();
    assert.ok(box.innerHTML.includes(remove ? '已删除' : '已保存'));
    assert.ok(box.innerHTML.includes('data-related="' + (remove ? 1 : 2) + '"'));
    assert.ok(box.innerHTML.includes('data-related="' + (remove ? 2 : 3) + '"'));
    assert.ok(!box.innerHTML.includes(' disabled'));
  }
  console.log('Save and delete checks passed');
})().catch((err) => {
  console.error(err);
  process.exitCode = 1;
});
