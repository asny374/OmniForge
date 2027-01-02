// Focused regression tests for verified frontend & bridge bug fixes.
// Run from Source with the bundled Node and frontend dependencies.
const fs = require('node:fs');
const assert = require('node:assert/strict');
const ts = require('typescript');

function loadTs(relPath, imports = {}) {
  const src = fs.readFileSync(__dirname + '/' + relPath, 'utf8');
  const code = ts.transpileModule(src, {
    compilerOptions: { target: ts.ScriptTarget.ES2022, module: ts.ModuleKind.CommonJS },
  }).outputText;
  const result = {};
  new Function('exports', 'require', code)(result, (id) => {
    if (Object.prototype.hasOwnProperty.call(imports, id)) return imports[id];
    throw new Error('Unexpected require: ' + id);
  });
  return result;
}

const esc = (raw) =>
  String(raw ?? '')
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;');

async function testLogViewerOverrides() {
  const { ReusableLogViewer } = loadTs('src/components/LogViewer.ts');
  const origRaf = global.requestAnimationFrame;
  global.requestAnimationFrame = (cb) => {
    cb();
    return 1;
  };
  try {
    const viewer = new ReusableLogViewer({ sourceLabel: 'test', defaultExpandDetails: true });
    const listeners = {};
    const listEl = {
      innerHTML: '',
      scrollTop: 0,
      scrollHeight: 0,
      addEventListener: (ev, fn) => {
        listeners['list:' + ev] = fn;
      },
    };
    const expandBtn = {
      classList: { toggle() {} },
      addEventListener: (ev, fn) => {
        listeners['expand:' + ev] = fn;
      },
    };
    const container = {
      innerHTML: '',
      querySelector: (sel) => {
        if (sel === '[data-role="list"]') return listEl;
        if (sel === '[data-role="expand-all"]') return expandBtn;
        return null;
      },
      querySelectorAll: () => [],
    };
    viewer.setEntries([
      {
        id: 1,
        timestamp: '2026-01-01T00:00:00Z',
        level: 'INFO',
        tag: 'app',
        message: 'm1',
        detail: 'detail-one',
        source: 'app',
      },
      {
        id: 2,
        timestamp: '2026-01-01T00:00:01Z',
        level: 'ERROR',
        tag: 'app',
        message: 'm2',
        detail: 'detail-two',
        source: 'app',
      },
    ]);
    viewer.mount(container);
    assert.ok(listEl.innerHTML.includes('detail-one'));
    assert.ok(listEl.innerHTML.includes('detail-two'));

    // Collapse row 1 while expandAllDetails === true
    listeners['list:click']({
      target: { closest: (sel) => (sel === '[data-detail-id]' ? { dataset: { detailId: '1' } } : null) },
    });
    assert.ok(!listEl.innerHTML.includes('detail-one'), 'row 1 should collapse even when expandAllDetails is true');
    assert.ok(listEl.innerHTML.includes('detail-two'), 'row 2 should remain expanded');

    // Toggle global expand-all off: overrides clear, INFO collapses, ERROR auto-expands
    listeners['expand:click']();
    assert.ok(!listEl.innerHTML.includes('detail-one'));
    assert.ok(listEl.innerHTML.includes('detail-two'));

    // Toggle global expand-all back on: both expand again
    listeners['expand:click']();
    assert.ok(listEl.innerHTML.includes('detail-one'));
    assert.ok(listEl.innerHTML.includes('detail-two'));
  } finally {
    global.requestAnimationFrame = origRaf;
  }
  console.log('LogViewer detail override checks passed');
}

async function testPropEditorFixes() {
  const links = loadTs('src/components/propLinks.ts');
  const log = loadTs('src/components/LogViewer.ts');

  let readPropCalled = 0;
  const api = {
    pickDirectoryDialog: async () => ({ ok: true, data: '/wt/manual' }),
    listPropFiles: async () => ({ ok: true, data: ['build.prop'] }),
    readProp: async () => {
      readPropCalled++;
      return {
        ok: true,
        data: {
          workTree: '/wt/manual',
          path: '/wt/manual/build.prop',
          sha256: 'abc',
          properties: Array.from({ length: 60 }, (_, i) => ({ line: i + 1, key: 'k' + i, value: 'v' + i })),
          history: [],
        },
      };
    },
  };
  const { PropEditor } = loadTs('src/components/PropEditor.ts', {
    './propLinks': links,
    './LogViewer': { escapeHtml: log.escapeHtml, ReusableLogViewer: class {} },
    '../bridge/backend': { Backend: api },
  });

  const editor = new PropEditor();
  editor.snapshot = {
    workTree: '/wt/manual',
    path: '/wt/manual/build.prop',
    sha256: 'abc',
    properties: Array.from({ length: 60 }, (_, i) => ({ line: i + 1, key: 'k' + i, value: 'v' + i })),
    history: [],
  };
  // Negative page clamps to 0
  editor.page = -5;
  const rows = editor.renderRowsHtml(editor.snapshot);
  assert.equal(editor.page, 0);
  assert.equal(rows.visible.length, 25);

  // Manual-pick auto-opens first .prop while perform() has busy === true
  const editor2 = new PropEditor();
  const prevBtn = { disabled: false, addEventListener() {} };
  const nextBtn = { disabled: false, addEventListener() {} };
  const searchInput = {
    value: '',
    addEventListener(ev, fn) {
      if (ev === 'input') this.onInput = fn;
    },
  };
  const projectBtn = {
    addEventListener(ev, fn) {
      if (ev === 'click') this.onClick = fn;
    },
  };
  const searchForm = {
    querySelector: (sel) => (sel === '[name="query"]' ? searchInput : null),
    addEventListener: () => {},
  };
  editor2.container = {
    isConnected: true,
    innerHTML: '',
    querySelector: (sel) => {
      if (sel === '[data-prop-action="project"]') return projectBtn;
      if (sel === '[data-prop-form="search"]') return searchForm;
      if (sel === '[data-prop-action="prev"]') return prevBtn;
      if (sel === '[data-prop-action="next"]') return nextBtn;
      return null;
    },
    querySelectorAll: () => [],
  };
  editor2.render();
  await projectBtn.onClick();
  // Wait for perform microtasks
  await new Promise((r) => setTimeout(r, 10));
  assert.equal(readPropCalled, 1, 'manual directory pick should auto-open first .prop');
  assert.ok(editor2.snapshot, 'snapshot should be populated after manual pick');

  // Search input updates prev/next disabled states
  editor2.page = 1;
  prevBtn.disabled = false;
  nextBtn.disabled = false;
  searchInput.value = 'k0';
  searchInput.onInput();
  assert.equal(editor2.page, 0);
  assert.equal(prevBtn.disabled, true);
  assert.equal(nextBtn.disabled, true);

  // Uncaught IPC rejection in discoverPropFiles is caught cleanly
  const failingApi = {
    listPropFiles: async () => {
      throw new Error('IPC disconnected');
    },
  };
  const { PropEditor: FailingEditor } = loadTs('src/components/PropEditor.ts', {
    './propLinks': links,
    './LogViewer': { escapeHtml: log.escapeHtml, ReusableLogViewer: class {} },
    '../bridge/backend': { Backend: failingApi },
  });
  const fe = new FailingEditor();
  fe.workTree = '/wt/err';
  await fe.discoverPropFiles(true);
  assert.match(fe.error, /IPC disconnected/);
  console.log('PropEditor fixes checks passed');
}

async function testProjectsEditFixes() {
  const calls = [];
  const api = {
    exportDebloatChecklist: async (...a) => {
      calls.push(['export', ...a]);
      return { ok: true, data: { totalApps: 1, yamlPath: '/x' } };
    },
    buildDebloatModule: async (...a) => {
      calls.push(['module', ...a]);
      return { ok: true, data: 't1' };
    },
    applyDebloatRemove: async (...a) => {
      calls.push(['remove', ...a]);
      return { ok: true, data: 't2' };
    },
    captureProjectRecipe: async (...a) => {
      calls.push(['capture', ...a]);
      return { ok: true, data: { id: 'r1', document: { meta: { name: 'r1' } } } };
    },
    checkRecipeCompatibility: async (...a) => {
      calls.push(['compat', ...a]);
      return { ok: true, data: { compatible: true, issues: [] } };
    },
    replayRecipe: async (...a) => {
      calls.push(['replay', ...a]);
      return { ok: true, data: 't3' };
    },
  };
  const mod = loadTs('src/zones/projectsEdit.ts', {
    '../bridge/backend': { Backend: api },
    '../ui/format': { esc, formatBytes: (n) => `${n}B`, renderWorkTreeSelectHtml: () => '' },
  });

  // 1. Risk filter 'unknown' works & thumbnailUrl is escaped
  const scanTask = {
    id: 'scan1',
    kind: 'debloat_scan',
    status: 'succeeded',
    resultData: {
      workTree: '/wt/A',
      partition: 'product',
      totalApps: 2,
      totalBytes: 200,
      apps: [
        {
          relPath: 'app/Low',
          dirName: 'Low',
          category: 'app',
          sizeBytes: 100,
          fileCount: 1,
          riskLevel: 'low',
          riskReason: 'ok',
          systemMountPath: '/p/app/Low',
        },
        {
          relPath: 'app/Unk',
          dirName: 'Unk',
          category: 'app',
          sizeBytes: 100,
          fileCount: 1,
          riskLevel: 'unknown',
          riskReason: 'check',
          systemMountPath: '/p/app/Unk',
        },
      ],
    },
  };
  const app = {
    debloatScanId: 'scan1',
    debloatWorkTree: '/wt/A',
    debloatFilter: '',
    debloatRiskFilter: 'unknown',
    debloatMode: 'remove',
    debloatSelected: new Set(['app/Unk']),
    debloatRemoveConfirmed: true,
    debloatLastChecklist: { mode: 'remove', totalApps: 1, totalBytes: 100, reportDir: '/r' },
    partitionWorkTrees: [],
    recipes: [],
    selectedRecipeId: 'rec1',
    recipeDraftName: 'MyRecipe',
    recipeDraftDesc: '',
    recipeDraftWorkTree: '',
    recipeDraftPropRules: [{ file: 'build.prop', key: 'ro.a', value: '1' }],
    recipeIncludeDebloat: false,
    recipeReplayTarget: '',
    recipeConfirmRemove: false,
    unpackOutputRoot: '',
    semanticWorkTree: '/wt/A',
    semanticScan: {
      bootAnimations: [],
      images: [
        { relativePath: 'res/a.png', thumbnailUrl: 'data:image/png;base64," onerror="alert(1)', width: 10, height: 10 },
      ],
      totalImages: 1,
      fonts: [],
      odexArtifacts: [],
    },
    semanticOdexSelected: new Set(),
    semanticNotice: '',
    semanticGAppsZip: '',
    semanticGAppsMode: 'module',
    state: { tasks: [scanTask] },
    getActiveEditWorkTree: () => '/wt/ACTIVE',
    reloadRecipes: async () => {},
    showNotice() {},
    showError() {},
    render() {},
  };

  const debloatHtml = mod.renderDebloatCard(app, [scanTask], '/wt/A', '/out');
  assert.ok(debloatHtml.includes('data-debloat-risk="unknown"'));
  assert.ok(debloatHtml.includes('app/Unk'));
  assert.ok(!debloatHtml.includes('app/Low'));

  const semHtml = mod.renderSemanticSuiteCard(app, [], '/out');
  assert.ok(!semHtml.includes('" onerror="alert(1)'));
  assert.ok(semHtml.includes('&quot; onerror=&quot;alert(1)'));

  // 2. Switching workTree clears stale scan/selection & handlers verify scan.workTree === effectiveDir
  const evs = {};
  const root = {
    querySelector: (sel) => ({
      addEventListener: (ev, fn) => {
        evs[sel + ':' + ev] = fn;
      },
    }),
    querySelectorAll: () => [],
  };
  mod.bindProjectsEditEvents(app, root);

  // Stale workTree guard: debloatWorkTree is /wt/B while scan is for /wt/A
  app.debloatWorkTree = '/wt/B';
  await evs['[data-action="debloat-export-checklist"]:click']();
  await evs['[data-action="debloat-build-module"]:click']();
  await evs['[data-action="debloat-apply-remove"]:click']();
  assert.equal(calls.length, 0, 'stale scan should be blocked');

  // Switch via select clears state
  app.debloatWorkTree = '/wt/A';
  evs['[data-debloat-wt-select]:change']({ currentTarget: { value: '/wt/B' } });
  assert.equal(app.debloatWorkTree, '/wt/B');
  assert.equal(app.debloatScanId, '');
  assert.equal(app.debloatSelected.size, 0);
  assert.equal(app.debloatRemoveConfirmed, false);
  assert.equal(app.debloatLastChecklist, null);

  // Recipe capture / compat / replay use getActiveEditWorkTree()
  await evs['[data-action="recipe-capture"]:click']();
  await evs['[data-action="recipe-check-compat"]:click']();
  await evs['[data-action="recipe-replay"]:click']();
  assert.equal(calls[0][0], 'capture');
  assert.equal(calls[0][1].workTree, '/wt/ACTIVE');
  assert.deepEqual(calls[1], ['compat', 'rec1', '/wt/ACTIVE']);
  assert.deepEqual(calls[2], ['replay', 'rec1', '/wt/ACTIVE', '', false]);
  console.log('ProjectsEdit fixes checks passed');
}

async function testPartitionsStudioManualPick() {
  const calls = [];
  const api = {
    pickDirectoryDialog: async () => ({ ok: true, data: '/wt/manual_erofs' }),
    convertPartitionFilesystem: async (wt, target, ext4Req, erofsReq) => {
      calls.push(['convert', wt, target, ext4Req, erofsReq]);
      return { ok: true, data: 't0' };
    },
    repackErofsWithOptions: async (req) => {
      calls.push(['erofs', req]);
      return { ok: true, data: 't1' };
    },
    repackExt4WithOptions: async (req) => {
      calls.push(['ext4', req]);
      return { ok: true, data: 't2' };
    },
  };
  const mod = loadTs('src/zones/partitionsStudio.ts', {
    '../bridge/backend': { Backend: api },
    '../ui/avbRenderers': { renderAVBOverview: () => '' },
    '../ui/format': { esc, formatBytes: (n) => `${n}B` },
  });

  const app = {
    studioWorkTree: '/wt/registered_ext4',
    studioWorkTreeManual: false,
    studioManualFilesystem: '',
    studioManualPartition: '',
    partitionWorkTrees: [
      {
        workTree: '/wt/registered_ext4',
        partition: 'system',
        filesystem: 'ext4',
        projectName: 'sys',
        wasSparse: false,
      },
    ],
    repackTargetFS: 'keep',
    repackSparseMode: 'keep',
    ext4SizeMode: 'keep',
    ext4AutoMarginMiB: 32,
    ext4CustomSizeMiB: 512,
    erofsCompressor: '',
    erofsPCluster: 0,
    repackOutName: '',
    debloatWorkTree: '/wt/registered_ext4',
    debloatScanId: 'oldScan',
    debloatSelected: new Set(['app/X']),
    debloatRemoveConfirmed: true,
    debloatLastChecklist: { mode: 'remove' },
    state: { settings: { paths: { projectsDir: '/p' } }, tasks: [] },
    errors: [],
    notices: [],
    showError(e) {
      this.errors.push(e);
    },
    showNotice(n) {
      this.notices.push(n);
    },
    render() {},
  };

  const evs = {};
  const jumpBtn = {
    dataset: { studioJumpEdit: 'debloat', wt: '/wt/other' },
    addEventListener: (ev, fn) => {
      evs['jump:' + ev] = fn;
    },
  };
  const root = {
    querySelector: (sel) => ({
      addEventListener: (ev, fn) => {
        evs[sel + ':' + ev] = fn;
      },
    }),
    querySelectorAll: (sel) => (sel === '[data-studio-jump-edit]' ? [jumpBtn] : []),
  };
  mod.bindPartitionsStudioEvents(app, root);

  await evs['[data-action="studio-pick-wt"]:click']();
  assert.equal(app.studioWorkTree, '/wt/manual_erofs');
  assert.equal(app.studioWorkTreeManual, true);

  app.repackTargetFS = 'erofs';
  await evs['[data-action="studio-repack-run"]:click']();
  assert.equal(calls.length, 1);
  assert.equal(calls[0][0], 'convert');
  assert.equal(calls[0][1], '/wt/manual_erofs');
  assert.equal(calls[0][2], 'erofs');

  app.studioWorkTree = '/wt/registered_ext4';
  app.studioWorkTreeManual = false;
  app.repackTargetFS = 'keep';
  await evs['[data-action="studio-repack-run"]:click']();
  assert.equal(calls[1][0], 'ext4');
  assert.equal(calls[1][1].workTree, '/wt/registered_ext4');

  // Jump to debloat clears stale debloat state
  const prevRaf = global.requestAnimationFrame;
  global.requestAnimationFrame = () => 1;
  try {
    evs['jump:click']();
  } finally {
    global.requestAnimationFrame = prevRaf;
  }
  assert.equal(app.debloatWorkTree, '/wt/other');
  assert.equal(app.debloatScanId, '');
  assert.equal(app.debloatSelected.size, 0);
  assert.equal(app.debloatRemoveConfirmed, false);
  assert.equal(app.debloatLastChecklist, null);
  console.log('PartitionsStudio fixes checks passed');
}

async function testSchemesFixes() {
  const calls = [];
  const api = {
    formatSchemeDocumentYAML: async (doc) => {
      calls.push(['format', doc]);
      return { ok: true, data: 'formatted_yaml: ' + doc.meta.name };
    },
    validateSchemeYAML: async (yaml) => {
      if (yaml.includes('BAD')) return { ok: false, error: { code: 'OF-1', userMessage: 'bad yaml' } };
      return {
        ok: true,
        data: {
          schemaVersion: 1,
          meta: { name: 'Parsed', author: 'u' },
          appliesTo: { packageFeatures: [], models: [], versionRange: '' },
          pipeline: [],
        },
      };
    },
    saveUserSchemeDocument: async (id, doc) => {
      calls.push(['saveDoc', doc]);
      return { ok: true, data: { id: 'saved-1', document: doc } };
    },
    getBootstrapState: async () => ({ ok: true, data: { tasks: [], settings: { paths: { projectsDir: '/p' } } } }),
    dryRunScheme: async (yaml) => {
      calls.push(['dryRun', yaml]);
      return { ok: true, data: { valid: true, traces: [] } };
    },
    runSchemePipeline: async (req) => {
      calls.push(['run', req]);
      return { ok: true, data: 'task-1' };
    },
  };
  const mod = loadTs('src/zones/schemes.ts', {
    '../bridge/backend': { Backend: api },
    '../ui/catalog': { BUILTIN_STEPS_DICT: [] },
    '../ui/format': { esc, outputFormatLabel: (s) => s, renderLiveTaskBanner: () => '', sourceBadgeHtml: () => '' },
  });

  let paramsInputValue = '{"ok":1}';
  const app = {
    selectedSchemeId: 's1',
    schemeEditorMode: 'form',
    schemeDraftYaml: 'OLD_STALE_YAML',
    schemeDraftDoc: {
      schemaVersion: 1,
      meta: { name: 'Orig', author: 'user', description: '' },
      appliesTo: { packageFeatures: [], models: [], versionRange: '' },
      overrides: { layerName: 'Orig', verifyAfterRepack: true },
      pipeline: [{ step: 'repack_image', params: { ok: 1 } }],
    },
    schemeValidationError: '',
    schemeValidationNotice: '',
    schemeDryRunModel: 'm',
    schemeDryRunVersion: 'v',
    schemeDryRunPartitions: 'system',
    schemeRunInputPath: '/rom.tgz',
    schemeRunModel: '',
    schemeRunVersion: '',
    schemeRunPartitions: '',
    unpackOutputRoot: '',
    schemes: [],
    state: { settings: { paths: { projectsDir: '/p' } } },
    busyOps: {
      run: async (_key, fn) => await fn(),
      isBusy: () => false,
    },
    notices: [],
    showNotice(m) {
      this.notices.push(m);
    },
    showError() {},
    async reloadSchemes() {
      // Simulate selectSchemeForEditor clearing schemeValidationNotice
      this.schemeValidationNotice = '';
    },
    render() {},
  };

  const evs = {};
  const modeBtns = [
    {
      dataset: { schemeEditorMode: 'form' },
      addEventListener: (ev, fn) => {
        evs['mode:form:' + ev] = fn;
      },
    },
    {
      dataset: { schemeEditorMode: 'yaml' },
      addEventListener: (ev, fn) => {
        evs['mode:yaml:' + ev] = fn;
      },
    },
  ];
  const root = {
    querySelector: (sel) => {
      if (sel === '[data-sf="name"]') return { value: 'EditedName' };
      if (sel.startsWith('[data-sf=')) return { value: '' };
      return {
        addEventListener: (ev, fn) => {
          evs[sel + ':' + ev] = fn;
        },
      };
    },
    querySelectorAll: (sel) => {
      if (sel === '[data-scheme-editor-mode]') return modeBtns;
      if (sel === '[data-sf-step-params]') return [{ dataset: { sfStepParams: '0' }, value: paramsInputValue }];
      return [];
    },
  };
  mod.bindSchemesEvents(app, root);

  // 1. Dry-run and pipeline-run in form mode sync form -> formatted YAML
  await evs['[data-action="scheme-dryrun"]:click']();
  assert.equal(calls.find((c) => c[0] === 'dryRun')[1], 'formatted_yaml: EditedName');
  await evs['[data-action="scheme-run-pipeline"]:click']();
  assert.equal(calls.find((c) => c[0] === 'run')[1].rawYaml, 'formatted_yaml: EditedName');

  // 2. Save preserves verifyAfterRepack AND preserves notice after reloadSchemes
  await evs['[data-action="scheme-save-form"]:click']();
  const savedDoc = calls.find((c) => c[0] === 'saveDoc')[1];
  assert.equal(savedDoc.overrides.verifyAfterRepack, true);
  assert.match(app.schemeValidationNotice, /已保存用户方案/);
  assert.equal(app.notices.length, 1);

  // 3. Invalid JSON blocks save and records error
  paramsInputValue = '{bad json';
  const beforeCount = calls.length;
  await evs['[data-action="scheme-save-form"]:click']();
  assert.equal(calls.length, beforeCount, 'invalid JSON must block save');
  assert.match(app.schemeValidationError, /JSON/);

  // 4. Switching YAML -> Form on invalid YAML stays in YAML mode and keeps error
  app.schemeEditorMode = 'yaml';
  app.schemeDraftYaml = 'BAD YAML';
  await evs['mode:form:click']();
  assert.equal(app.schemeEditorMode, 'yaml');
  assert.match(app.schemeValidationError, /bad yaml/);
  console.log('Schemes fixes checks passed');
}

async function testDeviceLogDictSerialization() {
  let resolveFirst;
  const savedSnapshots = [];
  const api = {
    saveLogDictionary: (entries) => {
      savedSnapshots.push(entries);
      return new Promise((resolve) => {
        if (!resolveFirst) resolveFirst = () => resolve({ ok: true, data: entries });
        else resolve({ ok: true, data: entries });
      });
    },
    retranslateCurrentDeviceLogs: async () => ({ ok: true, data: { totalLines: 0, translatedLines: 0, entries: [] } }),
  };
  const mod = loadTs('src/zones/deviceLog.ts', {
    '../bridge/backend': { Backend: api },
    '../ui/format': { esc },
    './proPanels': { renderSELinuxEnforcingCard: () => '', bindSELinuxEnforcingEvents: () => {} },
  });
  const app = {
    devDict: [
      { keyword: 'k0', translation: 't0', category: 'custom', match: 'substring' },
      { keyword: 'k1', translation: 't1', category: 'custom', match: 'substring' },
    ],
    devDictBusy: false,
    showError() {},
    showNotice() {},
    render() {},
  };
  let tbodyClick;
  const root = {
    querySelector: (sel) =>
      sel === '[data-role="dev-dict-tbody"]'
        ? {
            addEventListener: (ev, fn) => {
              if (ev === 'click') tbodyClick = fn;
            },
          }
        : null,
    querySelectorAll: () => [],
  };
  mod.bindDeviceLogEvents(app, root);

  const btn0 = { dataset: { devDictDel: '0' }, disabled: false };
  const btn1 = { dataset: { devDictDel: '1' }, disabled: false };
  const p1 = tbodyClick({ target: { closest: () => btn0 } });
  const p2 = tbodyClick({ target: { closest: () => btn1 } });
  assert.equal(savedSnapshots.length, 1, 'second concurrent click must be ignored while busy');
  resolveFirst();
  await Promise.all([p1, p2]);
  assert.equal(app.devDict.length, 1);
  assert.equal(app.devDict[0].keyword, 'k1');
  assert.equal(app.devDictBusy, false);
  console.log('DeviceLog dictionary serialization checks passed');
}

async function testAuditRound2Fixes() {
  // 1. PropEditor.resetCustomPresets clears in-memory customPresets and localStorage
  const links = loadTs('src/components/propLinks.ts');
  const log = loadTs('src/components/LogViewer.ts');
  const storageMap = new Map([
    ['of_custom_prop_presets', JSON.stringify([{ id: 'c1', label: 'Demo', key: 'ro.demo', value: '1', custom: true }])],
  ]);
  global.localStorage = {
    getItem: (k) => storageMap.get(k) ?? null,
    setItem: (k, v) => storageMap.set(k, String(v)),
    removeItem: (k) => storageMap.delete(k),
  };
  try {
    const { PropEditor } = loadTs('src/components/PropEditor.ts', {
      './propLinks': links,
      './LogViewer': { escapeHtml: log.escapeHtml, ReusableLogViewer: class {} },
      '../bridge/backend': { Backend: {} },
    });
    const ed = new PropEditor();
    assert.equal(ed.customPresets.length, 1);
    ed.resetCustomPresets();
    assert.equal(ed.customPresets.length, 0);
    assert.equal(storageMap.has('of_custom_prop_presets'), false);
  } finally {
    delete global.localStorage;
  }

  // 2. sysmod-import-debloat refuses relative paths when scan is not verified
  const mod = loadTs('src/zones/projectsEdit.ts', {
    '../bridge/backend': { Backend: {} },
    '../ui/format': { esc, formatBytes: (n) => `${n}B`, renderWorkTreeSelectHtml: () => '' },
  });
  let noticed = '';
  const app = {
    debloatWorkTree: '/wt/A',
    debloatScanId: '',
    debloatSelected: new Set(['app/Foo']),
    sysModReplaceText: '',
    state: { tasks: [] },
    getActiveEditWorkTree: () => '/wt/A',
    showNotice(m) {
      noticed = m;
    },
    showError() {},
    render() {},
  };
  const evs = {};
  const root = {
    querySelector: (sel) => ({
      addEventListener: (ev, fn) => {
        evs[sel + ':' + ev] = fn;
      },
    }),
    querySelectorAll: () => [],
  };
  mod.bindProjectsEditEvents(app, root);
  evs['[data-action="sysmod-import-debloat"]:click']();
  assert.equal(app.sysModReplaceText, '', 'must not inject non-absolute relPaths into REPLACE');
  assert.match(noticed, /扫描当前分区/);
  console.log('Audit round 2 regression checks passed');
}

async function testPillar3And4Regressions() {
  // 1. LogViewer code-level diagnostics (caller, goroutineId, taskId, durationMs, focusErrorFilter, exportDiagnosticBundle)
  const { ReusableLogViewer } = loadTs('src/components/LogViewer.ts');
  const origRaf = global.requestAnimationFrame;
  global.requestAnimationFrame = (cb) => {
    cb();
    return 1;
  };
  try {
    let exportedBundleFilter = null;
    let changedLevel = null;
    const listeners = {};
    const listEl = {
      innerHTML: '',
      scrollTop: 0,
      scrollHeight: 0,
      addEventListener: (ev, fn) => {
        listeners['list:' + ev] = fn;
      },
    };
    const bundleBtn = {
      addEventListener: (ev, fn) => {
        listeners['bundle:' + ev] = fn;
      },
    };
    const slowBtn = {
      classList: { toggle() {} },
      addEventListener: (ev, fn) => {
        listeners['slow:' + ev] = fn;
      },
    };
    const kwInput = {
      value: '',
      addEventListener: (ev, fn) => {
        listeners['kw:' + ev] = fn;
      },
    };
    const taskInput = {
      value: '',
      addEventListener: (ev, fn) => {
        listeners['task:' + ev] = fn;
      },
    };
    const captureBtns = [
      {
        dataset: { captureLvl: 'DEBUG' },
        classList: { toggle() {} },
        addEventListener: (ev, fn) => {
          listeners['cap:DEBUG:' + ev] = fn;
        },
      },
      {
        dataset: { captureLvl: 'INFO' },
        classList: { toggle() {} },
        addEventListener: (ev, fn) => {
          listeners['cap:INFO:' + ev] = fn;
        },
      },
    ];
    const container = {
      innerHTML: '',
      querySelector: (sel) => {
        if (sel === '[data-role="list"]') return listEl;
        if (sel === '[data-role="export-bundle"]') return bundleBtn;
        if (sel === '[data-role="slow-only"]') return slowBtn;
        if (sel === '[data-role="kw"]') return kwInput;
        if (sel === '[data-role="taskid"]') return taskInput;
        return null;
      },
      querySelectorAll: (sel) => (sel === 'button[data-capture-lvl]' ? captureBtns : []),
    };
    const viewer = new ReusableLogViewer({
      sourceLabel: 'diag',
      currentLogLevel: 'INFO',
      onExportBundle: async (f) => {
        exportedBundleFilter = f;
      },
      onChangeLogLevel: async (lvl) => {
        changedLevel = lvl;
      },
    });
    viewer.setEntries([
      {
        id: 10,
        timestamp: '2026-12-22T00:00:00Z',
        level: 'INFO',
        tag: 'rpc',
        caller: 'internal/app/service.go:88',
        goroutineId: 42,
        taskId: 'task-0001',
        durationMs: 120,
        message: 'fast ok',
        source: 'app',
      },
      {
        id: 11,
        timestamp: '2026-12-22T00:00:01Z',
        level: 'ERROR',
        tag: 'unpack',
        errorCode: 'OF-1003',
        caller: 'internal/app/smart_unpack.go:205',
        goroutineId: 99,
        taskId: 'task-0002',
        durationMs: 950,
        message: 'failed magic check',
        detail: 'hex=00000000',
        source: 'app',
      },
    ]);
    viewer.mount(container);
    assert.ok(
      container.innerHTML.includes('导出诊断包 (.zip)'),
      'LogViewer must render export diagnostic bundle button',
    );
    assert.ok(listEl.innerHTML.includes('internal/app/service.go:88'), 'LogViewer must display caller');
    assert.ok(listEl.innerHTML.includes('g#42'), 'LogViewer must display goroutineId');
    assert.ok(listEl.innerHTML.includes('task-0001'), 'LogViewer must display taskId');
    assert.ok(listEl.innerHTML.includes('950ms'), 'LogViewer must display durationMs');
    assert.ok(listEl.innerHTML.includes('of-log-slow'), 'LogViewer must highlight slow >=500ms entries');
    assert.ok(listEl.innerHTML.includes('data-copy-id="11"'), 'LogViewer must render per-row copy button');

    // A partial task ID must not preview rows that an exact-ID export omits.
    taskInput.value = 'task-000';
    listeners['task:input']();
    assert.ok(!listEl.innerHTML.includes('fast ok'));
    assert.ok(!listEl.innerHTML.includes('failed magic check'));
    taskInput.value = ' TASK-0001 ';
    listeners['task:input']();
    assert.ok(listEl.innerHTML.includes('fast ok'));
    assert.ok(!listEl.innerHTML.includes('failed magic check'));
    listeners['bundle:click']();
    assert.equal(exportedBundleFilter.taskId, 'TASK-0001');

    // Test focusErrorFilter
    viewer.focusErrorFilter('OF-1003', 'task-0002');
    assert.ok(!listEl.innerHTML.includes('fast ok'), 'focusErrorFilter must hide INFO rows');
    assert.ok(listEl.innerHTML.includes('OF-1003'), 'focusErrorFilter must keep matching ERROR row');
    assert.equal(kwInput.value, 'OF-1003');
    assert.equal(taskInput.value, 'task-0002');

    // Test exportDiagnosticBundle & log level quick switch
    listeners['bundle:click']();
    assert.equal(exportedBundleFilter.keyword, 'OF-1003');
    assert.equal(exportedBundleFilter.taskId, 'task-0002');
    listeners['cap:DEBUG:click']();
    assert.equal(changedLevel, 'DEBUG');
  } finally {
    global.requestAnimationFrame = origRaf;
  }

  // 2. projectsWorkbench: vendor_boot misrouting fix + Payload direct unpack + sdat ZIP batch
  const wbCalls = [];
  const wbApi = {
    extractAndUnpackPayload: async (...a) => {
      wbCalls.push(['extractAndUnpackPayload', ...a]);
      return { ok: true, data: 't-local' };
    },
    extractAndUnpackRemotePayload: async (...a) => {
      wbCalls.push(['extractAndUnpackRemotePayload', ...a]);
      return { ok: true, data: 't-remote' };
    },
    unpackVendorBoot: async (...a) => {
      wbCalls.push(['unpackVendorBoot', ...a]);
      return { ok: true, data: 't-vboot' };
    },
    runSdatZipBatch: async (...a) => {
      wbCalls.push(['runSdatZipBatch', ...a]);
      return { ok: true, data: 't-sdat' };
    },
  };
  const wb = loadTs('src/zones/projectsWorkbench.ts', {
    '../bridge/backend': { Backend: wbApi },
    '../ui/format': {
      esc,
      formatBytes: (n) => `${n}B`,
      renderROMInfoSummary: () => '',
      renderWorkTreeSelectHtml: () => '',
    },
  });

  assert.equal(wb.classifyExtractedPartition('vendor_boot'), 'vendor_boot');
  assert.equal(wb.classifyExtractedPartition('vendor_boot_a.img'), 'vendor_boot');
  assert.equal(wb.classifyExtractedPartition('boot.img'), 'boot');
  assert.equal(wb.classifyExtractedPartition('init_boot_b'), 'boot');
  assert.equal(wb.classifyExtractedPartition('vbmeta_system.img'), 'vbmeta');
  assert.equal(wb.classifyExtractedPartition('modem.img'), 'firmware');
  assert.equal(wb.classifyExtractedPartition('system.img'), 'filesystem');

  const wbApp = {
    payloadMode: 'local',
    payloadInputPath: '/ota/update.zip',
    payloadInspect: {
      formatVersion: 2,
      blockSize: 4096,
      containerKind: 'ota_zip',
      securityPatchLevel: '2026-12-01',
      isIncremental: false,
      totalExtractedBytes: 1024,
      partitions: [
        { name: 'system', sizeBytes: 512, opCount: 1, codecs: ['ZERO'], declaredSha256: 'aaaa' },
        { name: 'vendor_boot', sizeBytes: 64, opCount: 1, codecs: ['ZERO'], declaredSha256: 'bbbb' },
        { name: 'modem', sizeBytes: 64, opCount: 1, codecs: ['ZERO'], declaredSha256: 'cccc' },
      ],
    },
    payloadSelectedParts: new Set(['system']),
    payloadRemoteUrl: 'https://example.com/ota.zip',
    payloadRemoteInspect: null,
    payloadRemoteSelectedParts: new Set(),
    payloadXZToolPath: '',
    payloadStructInputs: [],
    sdatSourceMode: 'zip',
    sdatZipPath: '/rom/miui.zip',
    sdatZipPartitions: ['system', 'vendor'],
    sdatZipSelectedParts: new Set(['system', 'vendor']),
    sdatBrotliPath: '',
    imgToSdatInputPath: '',
    imgToSdatPartition: '',
    imgToSdatBrotli: false,
    unpackOutputRoot: '/out',
    state: { settings: { paths: { projectsDir: '/out' } }, tasks: [] },
    showNotice() {},
    showError() {},
    render() {},
  };

  const payloadExtractTask = {
    id: 'pe1',
    kind: 'payload_extract',
    status: 'succeeded',
    resultData: {
      outputDir: '/out/pe',
      reportDir: '/out/pe/rep',
      report: {
        xzDecoderMode: 'pure_go',
        overallThroughputMbs: 100,
        partitions: [
          {
            name: 'vendor_boot',
            outputPath: '/out/pe/vendor_boot.img',
            sizeBytes: 100,
            throughputMbs: 50,
            actualSha256: '1234567890abcdef',
          },
          {
            name: 'boot',
            outputPath: '/out/pe/boot.img',
            sizeBytes: 100,
            throughputMbs: 50,
            actualSha256: '1234567890abcdef',
          },
          {
            name: 'vbmeta',
            outputPath: '/out/pe/vbmeta.img',
            sizeBytes: 100,
            throughputMbs: 50,
            actualSha256: '1234567890abcdef',
          },
          {
            name: 'modem',
            outputPath: '/out/pe/modem.img',
            sizeBytes: 100,
            throughputMbs: 50,
            actualSha256: '1234567890abcdef',
          },
        ],
      },
    },
  };

  const payloadHtml = wb.renderPayloadCard(wbApp, [payloadExtractTask], '/out');
  assert.ok(
    payloadHtml.includes('data-action="payload-extract-unpack"'),
    'Payload must render direct extract+unpack button',
  );
  assert.ok(
    payloadHtml.includes('data-action="payload-select-core"'),
    'Payload must render core partitions quick-select button',
  );
  assert.ok(
    payloadHtml.includes('data-downstream-vendor-boot-unpack="/out/pe/vendor_boot.img"'),
    'vendor_boot must route to vendor_boot unpacker',
  );
  assert.ok(
    !payloadHtml.includes('data-downstream-boot-unpack="/out/pe/vendor_boot.img"'),
    'vendor_boot must NEVER route to boot unpacker',
  );
  assert.ok(payloadHtml.includes('data-downstream-boot-unpack="/out/pe/boot.img"'), 'boot must route to boot unpacker');
  assert.ok(
    payloadHtml.includes('data-inspect-partition-avb="/out/pe/vbmeta.img"'),
    'vbmeta must route to AVB inspect',
  );
  assert.ok(
    !payloadHtml.includes('data-downstream-unpack="/out/pe/modem.img"'),
    'modem firmware must NOT render direct filesystem unpack',
  );

  const sdatHtml = wb.renderSdatCard(wbApp, [], '/out');
  assert.ok(
    sdatHtml.includes('data-action="sdat-zip-batch-unpack"'),
    'sdat ZIP mode must render batch convert & unpack button',
  );
  assert.ok(sdatHtml.includes('data-sdat-zip-part-cb="system"'), 'sdat ZIP mode must render multi-select checkboxes');

  // Bind workbench events & verify payload-select-core + payload-extract-unpack + sdat-zip-batch-unpack
  const wbEvs = {};
  const wbRoot = {
    querySelector: (sel) => ({
      addEventListener: (ev, fn) => {
        wbEvs[sel + ':' + ev] = fn;
      },
    }),
    querySelectorAll: () => [],
  };
  wb.bindProjectsWorkbenchEvents(wbApp, wbRoot);
  wbEvs['[data-action="payload-select-core"]:click']();
  assert.ok(wbApp.payloadSelectedParts.has('system'));
  assert.ok(wbApp.payloadSelectedParts.has('vendor_boot'));
  assert.ok(!wbApp.payloadSelectedParts.has('modem'));

  await wbEvs['[data-action="payload-extract-unpack"]:click']();
  assert.equal(wbCalls[0][0], 'extractAndUnpackPayload');
  await wbEvs['[data-action="sdat-zip-batch-unpack"]:click']();
  assert.equal(wbCalls[1][0], 'runSdatZipBatch');
  assert.equal(wbCalls[1][4], true);

  // 3. Fastboot card static source assertions for direct unpack & smart selection
  const mainSrc = fs.readFileSync(__dirname + '/src/main.ts', 'utf8');
  assert.ok(mainSrc.includes('data-action="fastboot-unpack-selected"'), 'Fastboot must have fastboot-unpack-selected');
  assert.ok(mainSrc.includes('data-action="fastboot-unpack-all"'), 'Fastboot must have fastboot-unpack-all');
  assert.ok(
    mainSrc.includes('data-action="fastboot-select-unpackable"'),
    'Fastboot must have fastboot-select-unpackable',
  );
  assert.ok(mainSrc.includes('data-action="jump-error-log"'), 'Error alert banner must have jump-error-log button');

  console.log('Pillar 3 & Pillar 4 regression checks passed');
}

function testLayoutOverflowRegressions() {
  const css = fs.readFileSync(__dirname + '/src/style.css', 'utf8');
  const mainSrc = fs.readFileSync(__dirname + '/src/main.ts', 'utf8');
  const logViewerSrc = fs.readFileSync(__dirname + '/src/components/LogViewer.ts', 'utf8');

  // 1. Shell & LogViewer grid tracks must use minmax(0, 1fr) so wide children never clip the right edge
  assert.match(
    css,
    /\.of-shell\s*\{[^}]*grid-template-columns:\s*224px\s+minmax\(0,\s*1fr\);/,
    '.of-shell must use minmax(0, 1fr)',
  );
  assert.match(
    css,
    /\.of-shell\.sidebar-collapsed\s*\{[^}]*grid-template-columns:\s*68px\s+minmax\(0,\s*1fr\);/,
    '.of-shell.sidebar-collapsed must use minmax(0, 1fr)',
  );
  assert.match(
    css,
    /@media\s*\(max-width:\s*1120px\)[\s\S]*?200px\s+minmax\(0,\s*1fr\)/,
    'narrow breakpoint must use 200px minmax(0, 1fr)',
  );
  assert.match(css, /\.of-log-row\s*\{[^}]*minmax\(0,\s*1fr\);/, '.of-log-row must use minmax(0, 1fr)');

  // 2. Top bar & Hub tiles must wrap cleanly instead of silently clipping pills or badges
  assert.match(css, /\.of-top-bar\s*\{[^}]*flex-wrap:\s*wrap;/, '.of-top-bar must wrap');
  assert.match(
    css,
    /\.of-top-left\s*\{[^}]*flex-wrap:\s*wrap;[^}]*overflow-x:\s*visible;/,
    '.of-top-left must wrap with overflow-x: visible',
  );
  assert.match(css, /\.of-tool-pills\s*\{[^}]*flex-wrap:\s*wrap;/, '.of-tool-pills must wrap');
  assert.match(css, /\.of-hub-tile-head\s*\{[^}]*flex-wrap:\s*wrap;/, '.of-hub-tile-head must wrap');

  // 3. Badges & buttons must grow vertically (height: auto) and inputs must stay within max-width: 100%
  assert.match(css, /\.of-badge\s*\{[^}]*height:\s*auto;/, '.of-badge must use height: auto');
  assert.match(
    css,
    /\.md3-btn\s*\{[^}]*height:\s*auto;[^}]*white-space:\s*normal;/,
    '.md3-btn must allow wrapping with height: auto',
  );
  assert.match(
    css,
    /\.md3-input,\s*\.md3-select\s*\{[^}]*max-width:\s*100%;/,
    '.md3-input and .md3-select must cap max-width: 100%',
  );
  assert.match(
    css,
    /\.of-active-wt-select\s*\{[^}]*max-width:\s*100%;[^}]*text-overflow:\s*ellipsis;/,
    '.of-active-wt-select must clamp width with ellipsis',
  );
  assert.match(css, /\.of-task-bar\s*\{[^}]*flex-wrap:\s*wrap;/, '.of-task-bar must wrap cleanly');
  assert.match(
    css,
    /\.of-recent-img-chip\s*\{[^}]*flex-wrap:\s*wrap;[^}]*max-width:\s*100%;/,
    '.of-recent-img-chip must wrap within max-width: 100%',
  );

  // 4. Responsive grids must guard min track size with min(100%, ...)
  assert.match(
    css,
    /\.of-grid-2\s*\{[^}]*minmax\(min\(100%,\s*340px\),\s*1fr\)/,
    '.of-grid-2 must use min(100%, 340px)',
  );
  assert.match(
    css,
    /\.of-hub-grid\s*\{[^}]*minmax\(min\(100%,\s*250px\),\s*1fr\)/,
    '.of-hub-grid must use min(100%, 250px)',
  );
  assert.match(
    css,
    /\.of-kpi-strip\s*\{[^}]*minmax\(min\(100%,\s*170px\),\s*1fr\)/,
    '.of-kpi-strip must use min(100%, 170px)',
  );

  // 5. Sidebar empty-state buttons in main.ts must stack vertically with width: 100%
  assert.ok(
    mainSrc.includes('flex-direction:column; gap:5px;') &&
      mainSrc.includes('data-sidebar-project-tab="packages"') &&
      mainSrc.includes('data-sidebar-project-tab="partitions"'),
    'Sidebar active project empty-state buttons must stack vertically',
  );

  // 6. LogViewer toolbar inputs must include max-width: 100%
  assert.ok(
    logViewerSrc.includes('width: 195px; max-width: 100%;'),
    'LogViewer keyword input must have max-width: 100%',
  );

  console.log('Layout overflow regression checks passed');
}

async function testUserPerspectiveAuditFixes() {
  // 1. LogViewer currentFilter includes translation flags when translation toggles are enabled
  const { ReusableLogViewer } = loadTs('src/components/LogViewer.ts');
  const devViewer = new ReusableLogViewer({
    sourceLabel: 'dev',
    enableTranslationToggle: true,
    defaultShowTranslation: true,
  });
  assert.equal(devViewer.currentFilter().includeTranslation, true);
  assert.equal(devViewer.currentFilter().translatedOnly, undefined);
  devViewer.translatedOnly = true;
  assert.equal(devViewer.currentFilter().translatedOnly, true);
  assert.equal(devViewer.currentFilter().includeTranslation, true);

  const plainViewer = new ReusableLogViewer({ sourceLabel: 'plain' });
  assert.equal(plainViewer.currentFilter().includeTranslation, undefined);
  assert.equal(plainViewer.currentFilter().translatedOnly, undefined);

  // 2. Boot & Vendor_Boot clearCmdline support (both explicit checkbox and clearing pre-filled cmdline)
  const bootCalls = [];
  const bootMod = loadTs('src/zones/partitionsStudio.ts', {
    '../bridge/backend': {
      Backend: {
        repackBootImage: async (req) => {
          bootCalls.push(['boot', req]);
          return { ok: true, data: 'tb' };
        },
        repackVendorBoot: async (...args) => {
          bootCalls.push(['vboot', ...args]);
          return { ok: true, data: 'tvb' };
        },
      },
    },
    '../ui/avbRenderers': { renderAVBOverview: () => '' },
    '../ui/format': { esc, formatBytes: (n) => `${n}B` },
  });
  const bootApp = {
    bootWorkDirs: [{ workDir: '/boot/w1', meta: { cmdline: 'console=ttyMSM0' } }],
    selectedBootWorkDir: '/boot/w1',
    bootRepackCmdline: '',
    bootRepackClearCmdline: false,
    bootRepackRamdiskFmt: 'keep',
    bootRepackPadOriginal: true,
    vendorBootWorkDirs: [{ workDir: '/vboot/w1', cmdline: 'androidboot.hw=qcom', bootconfig: '' }],
    selectedVendorBootWorkDir: '/vboot/w1',
    vendorBootCmdline: 'androidboot.hw=qcom',
    vendorBootClearCmdline: true,
    vendorBootConfig: '',
    vendorBootUseConfig: false,
    vendorBootRamdiskFmt: 'keep',
    vendorBootPadOriginal: true,
    unpackOutputRoot: '/out',
    state: { settings: { paths: { projectsDir: '/p' } }, tasks: [] },
    showError() {},
    showNotice() {},
    render() {},
  };
  const bootEvs = {};
  bootMod.bindPartitionsStudioEvents(bootApp, {
    querySelector: (sel) => ({
      addEventListener: (ev, fn) => {
        bootEvs[sel + ':' + ev] = fn;
      },
    }),
    querySelectorAll: () => [],
  });
  await bootEvs['[data-action="boot-studio-repack"]:click']();
  assert.equal(bootCalls[0][0], 'boot');
  assert.equal(bootCalls[0][1].cmdlineOverride, '');
  assert.equal(bootCalls[0][1].clearCmdline, true, 'emptying pre-filled boot cmdline must pass clearCmdline=true');

  await bootEvs['[data-action="vboot-repack"]:click']();
  assert.equal(bootCalls[1][0], 'vboot');
  assert.equal(bootCalls[1][2].cmdlineOverride, '');
  assert.equal(
    bootCalls[1][2].clearCmdline,
    true,
    'vendorBootClearCmdline checkbox must clear cmdline and pass clearCmdline=true',
  );

  // 3. Schemes form empty required name validation & live input sync
  const schemesMod = loadTs('src/zones/schemes.ts', {
    '../bridge/backend': {
      Backend: {
        saveUserSchemeDocument: async () => ({ ok: true, data: { id: 's1', document: {} } }),
      },
    },
    '../ui/catalog': { BUILTIN_STEPS_DICT: [] },
    '../ui/format': { esc, outputFormatLabel: (s) => s, renderLiveTaskBanner: () => '', sourceBadgeHtml: () => '' },
  });
  const schemeEvs = {};
  const nameField = {
    value: '   ',
    addEventListener: (ev, fn) => {
      schemeEvs['name:' + ev] = fn;
    },
  };
  const paramField = {
    dataset: { sfStepParams: '0' },
    value: '{"partial":',
    addEventListener: (ev, fn) => {
      schemeEvs['param:' + ev] = fn;
    },
  };
  const schemeApp = {
    selectedSchemeId: 's1',
    schemeEditorMode: 'form',
    schemeDraftYaml: '',
    schemeStepParamDrafts: {},
    schemeDraftDoc: {
      schemaVersion: 1,
      meta: { name: 'InitialName', author: 'user', description: '' },
      appliesTo: { packageFeatures: [], models: [], versionRange: '' },
      pipeline: [{ step: 'repack_image', params: { a: 1 } }],
    },
    schemeValidationError: '',
    schemeValidationNotice: '',
    schemeDryRunModel: '',
    schemeDryRunVersion: '',
    schemeDryRunPartitions: '',
    schemeMatchFeatures: '',
    schemeMatchModel: '',
    schemeMatchVersion: '',
    schemeRunInputPath: '',
    schemeRunModel: '',
    schemeRunVersion: '',
    schemeRunPartitions: '',
    schemes: [],
    state: {
      tasks: [],
      effective: {
        compressionLevel: { value: 6, source: 'global' },
        outputFormat: { value: 'single_img', source: 'global' },
        verifyAfterRepack: { value: true, source: 'global' },
      },
      settings: { paths: { projectsDir: '/p' } },
    },
    busyOps: {
      run: async (_key, fn) => await fn(),
      isBusy: () => false,
    },
    render() {},
    showError() {},
    showNotice() {},
  };
  schemesMod.bindSchemesEvents(schemeApp, {
    querySelector: (sel) => {
      if (sel === '[data-sf="name"]') return nameField;
      if (sel.startsWith('[data-sf=')) return { value: '' };
      return {
        addEventListener: (ev, fn) => {
          schemeEvs[sel + ':' + ev] = fn;
        },
      };
    },
    querySelectorAll: (sel) => (sel === '[data-sf-step-params]' ? [paramField] : []),
  });
  await schemeEvs['[data-action="scheme-save-form"]:click']();
  assert.match(
    schemeApp.schemeValidationError,
    /方案名称/,
    'empty scheme name must show validation error instead of silently reverting',
  );

  nameField.value = 'LiveSyncedScheme';
  schemeEvs['name:input']();
  assert.equal(schemeApp.schemeDraftDoc.meta.name, 'LiveSyncedScheme');
  schemeEvs['param:input']();
  assert.equal(schemeApp.schemeStepParamDrafts[0], '{"partial":');
  const renderedSchemeHtml = schemesMod.renderSchemesZone(schemeApp);
  assert.ok(renderedSchemeHtml.includes('LiveSyncedScheme'), 're-render must preserve live-synced scheme name');
  assert.ok(
    renderedSchemeHtml.includes('{&quot;partial&quot;:'),
    're-render must preserve in-progress step param JSON draft',
  );

  // 4. PropEditor clears deleted managed workTree while preserving external manual directories
  const links = loadTs('src/components/propLinks.ts');
  const log = loadTs('src/components/LogViewer.ts');
  const { PropEditor } = loadTs('src/components/PropEditor.ts', {
    './propLinks': links,
    './LogViewer': { escapeHtml: log.escapeHtml, ReusableLogViewer: class {} },
    '../bridge/backend': { Backend: { listPropFiles: async () => ({ ok: true, data: [] }) } },
  });
  const pe = new PropEditor();
  const dummyContainer = { isConnected: true, innerHTML: '', querySelector: () => null, querySelectorAll: () => [] };
  const managedSummary = {
    workTree: '/wt/managed1',
    partition: 'product',
    filesystem: 'ext4',
    projectName: 'p1',
    wasSparse: false,
  };
  pe.mount(dummyContainer, '/wt/managed1', [], [managedSummary]);
  pe.snapshot = { workTree: '/wt/managed1', path: '/wt/managed1/build.prop', sha256: 'x', properties: [], history: [] };
  // Simulate deleting all managed workTrees
  pe.mount(dummyContainer, '', [], []);
  assert.equal(pe.workTree, '', 'deleted managed workTree must be cleared on re-mount');
  assert.equal(pe.snapshot, null, 'deleted managed snapshot must be cleared on re-mount');

  // 5. Controlled Factory Reset dialog & origin/copy assertions
  const dialogsMod = loadTs('src/ui/dialogs.ts', { './format': { esc, taskStatusLabel: (s) => s } });
  const dlgDisabled = dialogsMod.renderFactoryDialogHtml('', false, '恢复出厂');
  assert.ok(dlgDisabled.includes('value="恢复出厂"'));
  assert.ok(dlgDisabled.includes('type="submit" class="md3-btn md3-btn-danger" disabled'));
  const dlgEnabled = dialogsMod.renderFactoryDialogHtml('', false, '恢复出厂设置');
  assert.ok(!dlgEnabled.includes('type="submit" class="md3-btn md3-btn-danger" disabled'));

  const mainSrc = fs.readFileSync(__dirname + '/src/main.ts', 'utf8');
  const wbSrc = fs.readFileSync(__dirname + '/src/zones/projectsWorkbench.ts', 'utf8');
  const editSrc = fs.readFileSync(__dirname + '/src/zones/projectsEdit.ts', 'utf8');
  const propSrc = fs.readFileSync(__dirname + '/src/components/PropEditor.ts', 'utf8');
  assert.ok(
    mainSrc.includes("r.origin === 'fastboot_archive'"),
    'Fastboot smart unpack must match fastboot_archive origin',
  );
  assert.ok(
    wbSrc.includes("r.origin === 'remote_payload'"),
    'Remote payload smart unpack must match remote_payload origin',
  );
  assert.ok(!editSrc.includes('从上方 Prop 编辑器'), 'Stale directional text must be removed from projectsEdit.ts');
  assert.ok(!propSrc.includes('添加到下方「修改配方」'), 'Stale directional text must be removed from PropEditor.ts');
  assert.ok(!mainSrc.includes('请先在下方「AVB 离线签名'), 'Stale directional text must be removed from main.ts');

  console.log('User-perspective 15-item audit regression checks passed');
}

function testPortingKanbanBoardRegressions() {
  // 1. Pure-TS QR code encoder generates valid square matrices for compact share codes
  const qrMod = loadTs('src/ui/qrcode.ts');
  const qr = qrMod.encodeQRCode('OMNIFORGE-PORT-V1:H4sIAAAAAAAA_demo_payload_test_12345');
  assert.ok(qr && qr.size >= 21 && qr.modules.length === qr.size, 'QR encoder must produce valid square matrix');
  assert.equal(qr.modules[0][0], true, 'QR top-left finder corner must be dark');
  assert.equal(qr.modules[0][qr.size - 1], true, 'QR top-right finder corner must be dark');
  assert.equal(qr.modules[qr.size - 1][0], true, 'QR bottom-left finder corner must be dark');

  // 2. Porting Kanban zone renders 4 columns, templates, card search, combos, failed-card locator, and log drawer
  const portingSrc = fs.readFileSync(__dirname + '/src/zones/porting.ts', 'utf8');
  const shareSrc = fs.readFileSync(__dirname + '/src/zones/portingShare.ts', 'utf8');
  const css = fs.readFileSync(__dirname + '/src/style.css', 'utf8');

  assert.ok(portingSrc.includes("id: 'input'") && portingSrc.includes("id: 'output'"), 'Porting must define 4 columns');
  assert.ok(portingSrc.includes('data-porting-new-template="same_brand"'), 'Porting must expose same_brand template');
  assert.ok(portingSrc.includes('data-porting-new-template="cross_brand"'), 'Porting must expose cross_brand template');
  assert.ok(portingSrc.includes('data-porting-new-template="gsi"'), 'Porting must expose GSI template');
  assert.ok(portingSrc.includes('data-porting-role="card-search"'), 'Porting must expose card search input');
  assert.ok(portingSrc.includes('data-porting-combo-save'), 'Porting must expose favorite card combos');
  assert.ok(portingSrc.includes('data-porting-focus-card='), 'Porting must support log/error to card focus linkage');

  assert.ok(shareSrc.includes('data-porting-rn-generate'), 'Release notes panel must expose generator button');
  assert.ok(shareSrc.includes('of-porting-share-canvas'), 'Share modal must render QR share card canvas');
  assert.ok(shareSrc.includes('data-porting-recipe-preview'), 'Import tab must preview diff before confirming');
  assert.ok(shareSrc.includes('data-porting-recipe-dropzone'), 'Import tab must support recipe file drag-and-drop');

  assert.match(css, /\.of-kanban-board-scroll\s*\{[^}]*overflow-x:\s*auto;/, 'Kanban board must scroll horizontally');
  assert.match(
    css,
    /\.of-kanban-columns\s*\{[^}]*grid-template-columns:\s*repeat\(4,\s*minmax\(224px,\s*1fr\)\);/,
    'Kanban 4 columns must fit 150% DPI narrow windows',
  );
  assert.match(
    css,
    /\.of-toast-stack\s*\{[^}]*position:\s*fixed;/,
    'Notifications must float as fixed top heads-up toast',
  );
  assert.match(css, /@keyframes\s+ofToastDropDown/, 'Heads-up toast must animate drop-down');
  console.log('Porting Kanban Board regression checks passed');
}

(async () => {
  await testLogViewerOverrides();
  await testPropEditorFixes();
  await testProjectsEditFixes();
  await testPartitionsStudioManualPick();
  await testSchemesFixes();
  await testDeviceLogDictSerialization();
  await testAuditRound2Fixes();
  await testPillar3And4Regressions();
  testLayoutOverflowRegressions();
  await testUserPerspectiveAuditFixes();
  testPortingKanbanBoardRegressions();
  console.log('All frontend regression checks passed');
})().catch((err) => {
  console.error(err);
  process.exitCode = 1;
});
