const fs = require('node:fs');
const assert = require('node:assert/strict');
const ts = require('typescript');
const calls = [];
const api = {
  pickDirectoryDialog: async () => ({ data: 'C' }),
  replayRecipeBatch: async (...args) => {
    calls.push(args);
    return { data: 'task' };
  },
};
const src = fs.readFileSync(__dirname + '/src/zones/projectsEdit.ts', 'utf8');
const js = ts.transpileModule(src, {
  compilerOptions: { target: ts.ScriptTarget.ES2022, module: ts.ModuleKind.CommonJS },
}).outputText;
const mod = {};
new Function('exports', 'require', js)(mod, () => ({
  Backend: api,
  esc: (s) => String(s ?? ''),
  renderWorkTreeSelectHtml: () => '',
}));
const events = {};
const target = { dataset: { batchTarget: 'B' }, checked: true, addEventListener: (_, fn) => (events.toggle = fn) };
const root = {
  querySelectorAll: (selector) => (selector === '[data-batch-target]' ? [target] : []),
  querySelector: (selector) => {
    const name = selector.match(/data-action="(batch-[^"]+)"/)?.[1];
    if (name) return { addEventListener: (_, fn) => (events[name] = fn) };
  },
};
const app = {
  selectedRecipeId: 'one',
  recipes: [{ id: 'one', rawYaml: 'v1', document: { debloat: { mode: 'remove' } } }],
  recipeConfirmRemove: true,
  batchRemoveScope: '',
  batchReplayTargets: new Set(['A']),
  partitionWorkTrees: [],
  batchExtraTargets: [],
  render() {},
};
mod.bindProjectsEditEvents(app, root);
(async () => {
  const confirm = () => events['batch-confirm-remove']({ currentTarget: { checked: true } });
  const run = events['batch-replay-run'];
  await run();
  confirm();
  events.toggle();
  await run();
  confirm();
  target.checked = false;
  events.toggle();
  await run();
  confirm();
  await events['batch-add-worktree']();
  await run();
  confirm();
  app.recipes[0].rawYaml = 'v2';
  await run();
  confirm();
  events['batch-clear-targets']();
  app.batchReplayTargets.add('A');
  await run();
  assert.equal(calls.length, 0);
  confirm();
  await run();
  await run();
  assert.equal(calls.length, 1);
  assert.deepEqual(calls[0][1], ['A']);
  assert.equal(calls[0][3], true);
  const model = { ...app, recipes: [], recipeDraftPropRules: [], debloatSelected: new Set() };
  const report = {
    cancelled: true,
    skippedCount: 2,
    totalTargets: 3,
    succeededCount: 1,
    failedCount: 0,
    blockedCount: 0,
    items: [{ workTree: 'B', status: 'skipped', errorMessage: '未执行该目标' }],
    reportDir: 'reports',
    recipeName: 'test',
  };
  const html = mod.renderRecipeCard(
    model,
    [{ kind: 'recipe_batch_replay', status: 'cancelled', resultData: report }],
    '',
    '',
  );
  for (const s of ['已取消', '未执行 2', '未执行该目标', 'data-result-dir="reports"']) assert.ok(html.includes(s), s);
  console.log('Batch removal confirmation checks passed');
})().catch((err) => {
  console.error(err);
  process.exitCode = 1;
});
