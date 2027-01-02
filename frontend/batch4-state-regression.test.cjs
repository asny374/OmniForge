// Automated regression tests for v2.0.4 audit Batch 4 (4.1 - 4.7).
'use strict';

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

function makeDeferred() {
  let resolve;
  let reject;
  const promise = new Promise((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return { promise, resolve, reject };
}

function makeBoard(id, name, cards = []) {
  return {
    id,
    name,
    version: 1,
    cards: cards.map((c) => ({ ...c, config: { ...(c.config || {}) } })),
    runState: { running: false },
  };
}

// 4.1: True serialized save queue (max 1 in flight, latest wins, failure preserves dirty & returns false)
async function test4_1_SerializedSaveQueueAndFailureReceipt() {
  const { PortingSaveCoordinator } = loadTs('src/portingSync.ts');
  let boards = [makeBoard('b1', 'Board 1', [{ id: 'c1', type: 'input_donor', config: { path: 'v1' } }])];
  let inFlight = 0;
  let maxConcurrent = 0;
  const savedPayloads = [];
  const gates = [makeDeferred(), makeDeferred()];
  let callIdx = 0;
  const errors = [];

  const sync = new PortingSaveCoordinator({
    getBoards: () => boards,
    setBoards: (next) => {
      boards = next;
    },
    getActiveBoardId: () => 'b1',
    saveToBackend: async (payload) => {
      const idx = callIdx++;
      inFlight++;
      if (inFlight > maxConcurrent) maxConcurrent = inFlight;
      if (idx === 1) assert.equal(payload.revision, 1, 'second save must use the first acknowledged revision');
      savedPayloads.push(payload.cards[0].config.path);
      try {
        await gates[idx].promise;
        return { ok: true, data: { ...payload, revision: idx + 1 } };
      } finally {
        inFlight--;
      }
    },
    onSaveError: (_b, err) => errors.push(err),
    onSaveSuccess: () => {},
    scheduleAutoSave: () => {},
    cancelAutoSaveTimer: () => {},
  });

  // Trigger save #1 (slow), then mutate to v2 and trigger save #2 concurrently.
  sync.markDirty('b1');
  const p1 = sync.saveBoard('b1', false);
  await Promise.resolve();
  assert.equal(inFlight, 1, 'save #1 must be in flight');

  boards[0].cards[0].config.path = 'v2';
  sync.markDirty('b1');
  const p2 = sync.saveBoard('b1', false);
  await Promise.resolve();
  assert.equal(inFlight, 1, 'save #2 must queue behind save #1, never run concurrently');

  gates[0].resolve();
  await Promise.resolve();
  await Promise.resolve();
  gates[1].resolve();

  const [ok1, ok2] = await Promise.all([p1, p2]);
  assert.equal(ok1, true);
  assert.equal(ok2, true);
  assert.equal(maxConcurrent, 1, 'at most 1 backend save may be in flight at any time');
  assert.deepEqual(savedPayloads, ['v1', 'v2'], 'second save must persist latest v2 state after v1');
  assert.equal(sync.isBoardDirty('b1'), false, 'dirty must clear once latest save succeeds');
  assert.equal(boards[0].cards[0].config.path, 'v2');

  // Failure receipt preserves dirty and invokes onSaveError.
  const failSync = new PortingSaveCoordinator({
    getBoards: () => boards,
    setBoards: (next) => {
      boards = next;
    },
    getActiveBoardId: () => 'b1',
    saveToBackend: async () => ({ ok: false, error: { code: 'OF-IO', userMessage: 'disk full' } }),
    onSaveError: (_b, err) => errors.push(err),
    onSaveSuccess: () => {},
    scheduleAutoSave: () => {},
    cancelAutoSaveTimer: () => {},
  });
  failSync.markDirty('b1');
  const okFail = await failSync.saveBoard('b1', false);
  assert.equal(okFail, false, 'failed save must resolve false');
  assert.equal(failSync.isBoardDirty('b1'), true, 'dirty must stay true on save failure');
  assert.equal(errors.length, 1);
}

// 4.2: Edit during await (waitUntilClean) persists before resolving; save failure blocks leave-board
async function test4_2_WaitUntilCleanAndEditDuringAwait() {
  const { PortingSaveCoordinator } = loadTs('src/portingSync.ts');
  let boards = [makeBoard('b1', 'Board 1', [{ id: 'c1', type: 'input_donor', config: { path: 'edit1' } }])];
  const gate1 = makeDeferred();
  const saved = [];
  let n = 0;

  const sync = new PortingSaveCoordinator({
    getBoards: () => boards,
    setBoards: (next) => {
      boards = next;
    },
    getActiveBoardId: () => 'b1',
    saveToBackend: async (payload) => {
      n++;
      saved.push(payload.cards[0].config.path);
      if (n === 1) await gate1.promise;
      return { ok: true, data: payload };
    },
    onSaveError: () => {},
    onSaveSuccess: () => {},
    scheduleAutoSave: () => {},
    cancelAutoSaveTimer: () => {},
  });

  sync.markDirty('b1');
  const leavePromise = sync.saveBoard('b1', false, true);
  await Promise.resolve();
  // User edits board while leave-board save is awaiting!
  boards[0].cards[0].config.path = 'edit2_during_await';
  sync.markDirty('b1');
  gate1.resolve();

  const ok = await leavePromise;
  assert.equal(ok, true);
  assert.deepEqual(
    saved,
    ['edit1', 'edit2_during_await'],
    'edit made during await must be flushed before leave resolves',
  );
  assert.equal(sync.isBoardDirty('b1'), false);
}

// 4.3: Slow list response must not roll back saved edits or clobber inactive dirty board
async function test4_3_ListResponseVersionGuardAndInactiveDirtyBoard() {
  const { PortingSaveCoordinator } = loadTs('src/portingSync.ts');
  let boards = [
    makeBoard('b1', 'Board 1', [{ id: 'c1', type: 'input_donor', config: { path: 'b1_local_dirty' } }]),
    makeBoard('b2', 'Board 2', [{ id: 'c2', type: 'input_donor', config: { path: 'b2_old' } }]),
  ];
  let activeId = 'b2';

  const sync = new PortingSaveCoordinator({
    getBoards: () => boards,
    setBoards: (next) => {
      boards = next;
    },
    getActiveBoardId: () => activeId,
    saveToBackend: async (payload) => ({ ok: true, data: payload }),
    onSaveError: () => {},
    onSaveSuccess: () => {},
    scheduleAutoSave: () => {},
    cancelAutoSaveTimer: () => {},
  });

  // b1 is an INACTIVE dirty board.
  sync.markDirty('b1');

  // Start slow list fetch BEFORE b2 is edited & saved.
  const listVer = sync.beginListFetch();

  // Edit & save b2 while list fetch is still in flight.
  boards[1].cards[0].config.path = 'b2_saved_new';
  sync.markDirty('b2');
  assert.equal(await sync.saveBoard('b2', false), true);
  assert.equal(sync.isBoardDirty('b2'), false);

  // Now stale list response arrives with old snapshots for both b1 and b2, plus fresh b3.
  const staleRemote = [
    makeBoard('b1', 'Board 1', [{ id: 'c1', type: 'input_donor', config: { path: 'b1_stale_server' } }]),
    makeBoard('b2', 'Board 2', [{ id: 'c2', type: 'input_donor', config: { path: 'b2_old' } }]),
    makeBoard('b3', 'Board 3', []),
  ];
  sync.applyListResponse(listVer, staleRemote, false);

  assert.equal(
    boards.find((b) => b.id === 'b1').cards[0].config.path,
    'b1_local_dirty',
    'inactive dirty board must NOT be overwritten by list response',
  );
  assert.equal(
    boards.find((b) => b.id === 'b2').cards[0].config.path,
    'b2_saved_new',
    'recently saved board must NOT roll back to stale list response',
  );
  assert.ok(
    boards.some((b) => b.id === 'b3'),
    'new clean board from server must be included',
  );
}

// 4.4: Push merge bumps seq during in-flight save; single-card import preserves other card edits; pre-save failure aborts import
async function test4_4_PushBumpAndSingleCardMergeAndPreSaveAbort() {
  const { PortingSaveCoordinator, ExclusiveOpGuard } = loadTs('src/portingSync.ts');
  let boards = [
    makeBoard('b1', 'Board 1', [
      { id: 'c1', type: 'input_donor', status: 'configured', config: { path: 'local_edit_c1' } },
      { id: 'c2', type: 'modify_props', status: 'configured', config: { note: 'local_edit_c2' } },
    ]),
  ];
  let scheduled = 0;
  const gate = makeDeferred();
  const savedSnapshots = [];
  let saveCalls = 0;

  const sync = new PortingSaveCoordinator({
    getBoards: () => boards,
    setBoards: (next) => {
      boards = next;
    },
    getActiveBoardId: () => 'b1',
    saveToBackend: async (payload) => {
      saveCalls++;
      savedSnapshots.push(JSON.parse(JSON.stringify(payload)));
      if (saveCalls === 1) await gate.promise;
      return { ok: true, data: payload };
    },
    onSaveError: () => {},
    onSaveSuccess: () => {},
    scheduleAutoSave: () => {
      scheduled++;
    },
    cancelAutoSaveTimer: () => {},
  });

  // Start save while dirty; push arrives mid-flight with card status = succeeded & old config on server.
  sync.markDirty('b1');
  const saveP = sync.saveBoard('b1', false, true);
  await Promise.resolve();

  const seqBeforePush = sync.getBoardSeq('b1');
  sync.applyPushUpdate(
    makeBoard('b1', 'Board 1', [
      { id: 'c1', type: 'input_donor', status: 'succeeded', snapshotId: 'snap-99', config: { path: 'old_server_c1' } },
      { id: 'c2', type: 'modify_props', status: 'configured', config: { note: 'old_server_c2' } },
    ]),
  );
  assert.ok(sync.getBoardSeq('b1') > seqBeforePush, 'push merge must bump board mutation seq');
  assert.ok(scheduled > 0, 'push merge while dirty/saving must schedule serialized save');

  gate.resolve();
  assert.equal(await saveP, true);
  assert.equal(boards[0].cards[0].config.path, 'local_edit_c1', 'local config edit must survive push + save');
  assert.equal(boards[0].cards[0].status, 'succeeded', 'pushed runner status must survive in-flight save');
  assert.equal(boards[0].cards[0].snapshotId, 'snap-99');

  // Single-card import merges ONLY the new card without clobbering edits on c2.
  const seqBeforeImport = sync.getBoardSeq('b1');
  boards[0].cards[1].config.note = 'edited_during_import';
  sync.markDirty('b1');
  const serverWithNewCard = makeBoard('b1', 'Board 1', [
    { id: 'c1', type: 'input_donor', status: 'succeeded', config: { path: 'stale' } },
    { id: 'c2', type: 'modify_props', status: 'configured', config: { note: 'stale' } },
    { id: 'c3_new', type: 'modify_file_patch', status: 'configured', config: { rules: [{ op: 'delete' }] } },
  ]);
  const addedCount = sync.mergeImportedSingleCard('b1', serverWithNewCard, seqBeforeImport);
  assert.equal(addedCount, 1);
  assert.equal(boards[0].cards.length, 3);
  assert.equal(boards[0].cards[1].config.note, 'edited_during_import', 'other card edits must NOT be clobbered');
  assert.equal(boards[0].cards[2].id, 'c3_new');

  // Pre-save failure aborts recipe import via portingShare.ts.
  let importCalled = 0;
  const { bindPortingShareModalEvents } = loadTs('src/zones/portingShare.ts', {
    '../bridge/backend': {
      Backend: {
        importPortingRecipeAsBoard: async () => {
          importCalled++;
          return { ok: true, data: makeBoard('new', 'New') };
        },
        importPortingSingleCard: async () => {
          importCalled++;
          return { ok: true, data: makeBoard('b1', 'Board 1') };
        },
        previewPortingRecipeImport: async () => ({ ok: true, data: { kind: 'board', warnings: [] } }),
      },
    },
    '../ui/format': { esc: (s) => String(s ?? '') },
    '../ui/qrcode': { encodeQRCode: () => ({ size: 1, modules: [[false]] }) },
    './porting': { PORTING_COLUMNS: [] },
  });

  const listeners = {};
  const fakeRoot = {
    querySelector: (sel) => {
      if (sel === '#of-porting-share-canvas') return null;
      return {
        disabled: false,
        addEventListener: (ev, fn) => {
          listeners[sel + ':' + ev] = fn;
        },
      };
    },
    querySelectorAll: () => [],
  };
  const fakeApp = {
    portingShareModalOpen: true,
    portingImportRawText: '{"recipe":1}',
    portingImportPreviewRawText: '{"recipe":1}',
    portingImportPreview: { kind: 'board' },
    portingImportPreviewSeq: 0,
    portingImportTargetCol: 'modify',
    busyOps: new ExclusiveOpGuard(),
    portingSync: sync,
    getActivePortingBoard: () => boards[0],
    ensureActivePortingBoardSaved: async () => false, // Pre-save FAILS!
    showError: () => {},
    showNotice: () => {},
    render: () => {},
  };
  bindPortingShareModalEvents(fakeApp, fakeRoot);
  await listeners['[data-porting-recipe-confirm-board]:click']({ currentTarget: { disabled: false } });
  await listeners['[data-porting-recipe-confirm-card]:click']({ currentTarget: { disabled: false } });
  assert.equal(importCalled, 0, 'pre-save failure must abort both board & single-card recipe import');
}

// 4.5 & 4.7: ExclusiveOpGuard survives render() re-binding; compare save failure reports error, not "已注入"; remote URL clears DOM
async function test4_5_And_4_7_AppLevelBusyAndRemoteUrlClear() {
  const { ExclusiveOpGuard } = loadTs('src/portingSync.ts');
  const guard = new ExclusiveOpGuard();
  const gate = makeDeferred();
  let calls = 0;

  // Simulate render() creating a brand new click handler while first op is in flight.
  const handler = () =>
    guard.run('porting:recipe-confirm', async () => {
      calls++;
      await gate.promise;
    });
  const p1 = handler();
  const p2 = handler(); // Re-bound button clicked after render()!
  gate.resolve();
  const [r1, r2] = await Promise.all([p1, p2]);
  assert.equal(r1.executed, true);
  assert.equal(r2.executed, false);
  assert.equal(calls, 1, 'ExclusiveOpGuard must prevent duplicate execution across re-renders');

  // Verify projectsWorkbench compare-to-porting checks save receipt and remoteUrl clears DOM.
  let notices = [];
  let errors = [];
  let buildRulesCalls = 0;
  const buildGate = makeDeferred();
  const { bindProjectsWorkbenchEvents } = loadTs('src/zones/projectsWorkbench.ts', {
    '../bridge/backend': {
      Backend: {
        buildComparePortingRules: async () => {
          buildRulesCalls++;
          await buildGate.promise;
          return {
            ok: true,
            data: { summary: '1 条规则', fileRules: [{ op: 'delete', targetRel: 'a' }], propRules: [] },
          };
        },
      },
    },
    '../ui/format': {
      esc: (s) => String(s ?? ''),
      formatBytes: (n) => String(n),
      renderLiveTaskBanner: () => '',
      renderROMInfoSummary: () => '',
      taskStatusLabel: (s) => s,
    },
    '../ui/avbRenderers': {
      renderAVBOverview: () => '',
      renderFastbootBaseline: () => '',
      renderFastbootProjectBaseline: () => '',
      renderHashAudit: () => '',
      renderTrustAudit: () => '',
    },
  });

  const workbenchListeners = {};
  let remoteResultRemoved = false;
  const exBtn = { disabled: false, textContent: '仅提取 .img (2)', addEventListener: () => {} };
  const exUnpackBtn = { disabled: false, textContent: '提取并直接解包所选分区 (2)', addEventListener: () => {} };
  const probeBtn = { disabled: false, addEventListener: () => {} };
  const mkRoot = () => ({
    querySelector: (sel) => {
      if (sel === '[data-role="payload-remote-result"]') {
        return {
          remove: () => {
            remoteResultRemoved = true;
          },
        };
      }
      if (sel === '[data-action="payload-remote-extract"]') return exBtn;
      if (sel === '[data-action="payload-remote-extract-unpack"]') return exUnpackBtn;
      if (sel === '[data-action="payload-remote-probe"]') return probeBtn;
      return {
        disabled: false,
        addEventListener: (ev, fn) => {
          workbenchListeners[sel + ':' + ev] = fn;
        },
      };
    },
    querySelectorAll: () => [],
  });

  const wbApp = {
    busyOps: new ExclusiveOpGuard(),
    compareSelectedPaths: new Set(['system/a.txt']),
    compareMode: 'worktree',
    comparePaths: ['/a', '/b'],
    portingBoards: [makeBoard('b1', 'B1')],
    portingActiveBoardId: 'b1',
    payloadRemoteUrl: 'https://example.com/old.zip',
    payloadRemoteInspect: { partitions: [{ name: 'boot' }] },
    payloadRemoteSelectedParts: new Set(['boot']),
    payloadRemoteProbing: false,
    ensurePortingLoaded: async () => {},
    ensureActivePortingBoardSaved: async () => true,
    mutateActivePortingBoard: (fn) => fn(wbApp.portingBoards[0]),
    saveActivePortingBoard: async () => false, // Save FAILS!
    showNotice: (m) => notices.push(m),
    showError: (e) => errors.push(e),
    switchZone: () => {},
    render: () => {
      // Re-bind handlers simulating a mid-flight render!
      bindProjectsWorkbenchEvents(wbApp, mkRoot());
    },
  };
  bindProjectsWorkbenchEvents(wbApp, mkRoot());
  const click1 = workbenchListeners['[data-action="compare-to-porting"]:click']({ currentTarget: { disabled: false } });
  wbApp.render(); // Re-render while in flight!
  const click2 = workbenchListeners['[data-action="compare-to-porting"]:click']({ currentTarget: { disabled: false } });
  buildGate.resolve();
  await Promise.all([click1, click2]);

  assert.equal(buildRulesCalls, 1, 'compare-to-porting must not duplicate after mid-flight render');
  assert.equal(notices.length, 0, 'must NOT report "已注入" when saveActivePortingBoard fails');
  assert.equal(errors.length, 1, 'must report save error when saveActivePortingBoard fails');

  // 4.7: Changing remoteUrl clears inspect state, removes stale DOM card, disables extract buttons.
  workbenchListeners['[data-payload-field="remoteUrl"]:input']({
    target: { value: 'https://example.com/new.zip' },
  });
  assert.equal(wbApp.payloadRemoteInspect, null);
  assert.equal(wbApp.payloadRemoteSelectedParts.size, 0);
  assert.equal(remoteResultRemoved, true, 'stale remote partition result DOM must be removed immediately');
  assert.equal(exBtn.disabled, true);
  assert.equal(exUnpackBtn.disabled, true);
}

// 4.6: Context capture for scan-fstab/scan-vintf, recipe preview mismatch, scheme draft dirty+confirm, serial switch clears forceADB diag
async function test4_6_AsyncContextGuardsAndSchemeDraftAndSerialDiag() {
  const { ExclusiveOpGuard } = loadTs('src/portingSync.ts');

  // (a) scan-fstab & scan-vintf discard result when selected card changes mid-flight.
  const fstabGate = makeDeferred();
  const vintfGate = makeDeferred();
  const { bindModifyOrOutputPanelEvents } = loadTs('src/zones/portingModifyOutputPanels.ts', {
    '../bridge/backend': {
      Backend: {
        scanPortingFstab: async () => {
          await fstabGate.promise;
          return { ok: true, data: [{ relPath: 'vendor/etc/fstab.qcom' }] };
        },
        scanPortingVintf: async () => {
          await vintfGate.promise;
          return { ok: true, data: { items: [{ name: 'hal1' }] } };
        },
      },
    },
    '../ui/format': { esc: (s) => String(s ?? '') },
    './portingPanels': { resolveBoardInputPaths: () => ({ baseUnpacked: '/base', donorUnpacked: '/donor' }) },
  });

  const panelListeners = {};
  const panelRoot = {
    querySelector: (sel) => ({
      addEventListener: (ev, fn) => {
        panelListeners[sel + ':' + ev] = fn;
      },
    }),
    querySelectorAll: () => [],
  };
  const board = makeBoard('b1', 'B1', [
    { id: 'card_fstab', type: 'modify_fstab', enabled: true, status: 'configured', config: { rootDir: '/base' } },
    { id: 'card_other', type: 'modify_vintf', enabled: true, status: 'configured', config: {} },
  ]);
  const panelApp = {
    portingBoards: [board],
    portingActiveBoardId: 'b1',
    portingSelectedCardId: 'card_fstab',
    getActivePortingBoard: () => board,
    mutateActivePortingBoard: (fn) => fn(board),
    showError: () => {},
    showNotice: () => {},
  };
  bindModifyOrOutputPanelEvents(panelApp, panelRoot);

  const pFstab = panelListeners['[data-porting-scan-fstab]:click']();
  // User switches to another card while scan-fstab is in flight!
  panelApp.portingSelectedCardId = 'card_other';
  fstabGate.resolve();
  await pFstab;
  assert.equal(board.cards[1].config.scannedFiles, undefined, 'scan-fstab result must NOT land on newly selected card');
  assert.equal(board.cards[0].config.scannedFiles, undefined, 'stale scan-fstab result must be discarded after switch');

  // Now trigger scan-vintf on card_other, switch back to card_fstab mid-flight.
  const pVintf = panelListeners['[data-porting-scan-vintf]:click']();
  panelApp.portingSelectedCardId = 'card_fstab';
  vintfGate.resolve();
  await pVintf;
  assert.equal(board.cards[0].config.report, undefined, 'scan-vintf result must NOT land on card_fstab');

  // (b) Recipe preview text edited after preview -> preview cleared and mismatch rejected.
  const { bindPortingShareModalEvents } = loadTs('src/zones/portingShare.ts', {
    '../bridge/backend': {
      Backend: {
        previewPortingRecipeImport: async () => ({ ok: true, data: { kind: 'board', warnings: [] } }),
        importPortingRecipeAsBoard: async () => {
          throw new Error('must not import stale/mismatched recipe');
        },
      },
    },
    '../ui/format': { esc: (s) => String(s ?? '') },
    '../ui/qrcode': { encodeQRCode: () => ({ size: 1, modules: [[false]] }) },
    './porting': { PORTING_COLUMNS: [] },
  });
  const shareListeners = {};
  const shareRoot = {
    querySelector: (sel) => {
      if (sel === '#of-porting-share-canvas') return null;
      return {
        disabled: false,
        addEventListener: (ev, fn) => {
          shareListeners[sel + ':' + ev] = fn;
        },
      };
    },
    querySelectorAll: () => [],
  };
  const shareErrors = [];
  const shareApp = {
    portingShareModalOpen: true,
    portingImportRawText: '{"v":1}',
    portingImportPreviewRawText: '{"v":1}',
    portingImportPreview: { kind: 'board' },
    portingImportPreviewSeq: 0,
    busyOps: new ExclusiveOpGuard(),
    getActivePortingBoard: () => board,
    ensureActivePortingBoardSaved: async () => true,
    showError: (e) => shareErrors.push(e),
    showNotice: () => {},
    render: () => {},
  };
  bindPortingShareModalEvents(shareApp, shareRoot);
  // Mutating input clears stale preview.
  shareListeners['[data-porting-import-text]:input']({ currentTarget: { value: '{"v":2}' } });
  assert.equal(shareApp.portingImportPreview, null, 'editing recipe text must invalidate previous preview');
  assert.equal(shareApp.portingImportPreviewRawText, '');
  // Even if preview remained stale somehow, confirm refuses mismatched text.
  shareApp.portingImportPreview = { kind: 'board' };
  shareApp.portingImportPreviewRawText = '{"v":1}';
  shareApp.portingImportRawText = '{"v":2}';
  await shareListeners['[data-porting-recipe-confirm-board]:click']({ currentTarget: { disabled: false } });
  assert.equal(shareErrors.length, 1, 'confirm must reject mismatched preview vs textarea text');

  // (c) Scheme draft dirty check blocks overwrite when user declines confirm.
  const origWindow = global.window;
  let confirmPrompts = [];
  global.window = {
    confirm: (msg) => {
      confirmPrompts.push(msg);
      return false; // User clicks Cancel!
    },
  };
  try {
    const { bindSchemesEvents } = loadTs('src/zones/schemes.ts', {
      '../bridge/backend': {
        Backend: {
          importSchemeDialog: async () => {
            throw new Error('must not open import dialog if user declined discard');
          },
        },
      },
      '../ui/format': {
        esc: (s) => String(s ?? ''),
        taskStatusLabel: (s) => s,
        outputFormatLabel: (s) => s,
        renderLiveTaskBanner: () => '',
        sourceBadgeHtml: () => '',
      },
      '../ui/catalog': { BUILTIN_STEPS_DICT: [] },
    });
    const schemeListeners = {};
    const selectBtn = {
      dataset: { schemeSelect: 's2' },
      addEventListener: (ev, fn) => {
        schemeListeners['select:' + ev] = fn;
      },
    };
    const schemeRoot = {
      querySelector: (sel) => ({
        addEventListener: (ev, fn) => {
          schemeListeners[sel + ':' + ev] = fn;
        },
      }),
      querySelectorAll: (sel) => (sel === '[data-scheme-select]' ? [selectBtn] : []),
    };
    let selectedCalled = false;
    const schemeApp = {
      selectedSchemeId: 's1',
      schemeStepParamDrafts: { 0: '{"partial":' },
      schemeDraftYaml: 'orig',
      schemeDraftDoc: { meta: { name: 'orig' }, pipeline: [{ step: 'unpack_package' }] },
      isSchemeDraftDirty: () => true,
      selectSchemeForEditor: () => {
        selectedCalled = true;
      },
      showNotice: () => {},
      showError: () => {},
      render: () => {},
    };
    bindSchemesEvents(schemeApp, schemeRoot);
    schemeListeners['[data-action="scheme-new"]:click']();
    schemeListeners['select:click']();
    await schemeListeners['[data-action="scheme-import"]:click']();
    assert.equal(
      confirmPrompts.length,
      3,
      'scheme-new, scheme-select, scheme-import must all prompt when draft is dirty',
    );
    assert.equal(selectedCalled, false, 'declining confirm must preserve current scheme draft');
    assert.equal(schemeApp.selectedSchemeId, 's1');
  } finally {
    global.window = origWindow;
  }

  // (d) Switching ADB serial clears devForceADBDiag.
  const { bindDeviceLogEvents } = loadTs('src/zones/deviceLog.ts', {
    '../bridge/backend': { Backend: {} },
    '../ui/format': { esc: (s) => String(s ?? ''), formatBytes: (n) => String(n) },
    './proPanels': { renderSELinuxEnforcingCard: () => '', bindSELinuxEnforcingEvents: () => {} },
  });
  let serialChangeHandler = null;
  const serialSel = {
    dataset: { devSelect: 'serial' },
    value: 'DEV_B',
    addEventListener: (ev, fn) => {
      if (ev === 'change') serialChangeHandler = fn;
    },
  };
  const devRoot = {
    querySelector: () => ({ addEventListener: () => {} }),
    querySelectorAll: (sel) => (sel === '[data-dev-select]' ? [serialSel] : []),
  };
  const devApp = {
    devSelectedSerial: 'DEV_A',
    devInfo: { deviceCode: 'A' },
    devForceADBDiag: { status: 'ok', summary: 'old device diag' },
    adbPkgAuditReport: { items: [] },
    adbPkgSelectedPaths: new Set(['x']),
    render: () => {},
  };
  bindDeviceLogEvents(devApp, devRoot);
  assert.ok(serialChangeHandler, 'serial change handler must be bound');
  serialChangeHandler();
  assert.equal(devApp.devSelectedSerial, 'DEV_B');
  assert.equal(devApp.devForceADBDiag, null, 'switching serial must clear stale forceADB diagnosis');
}

function testRevisionGapAndImportedCard() {
  const { PortingSaveCoordinator } = loadTs('src/portingSync.ts');
  const local = { ...makeBoard('b1', 'draft'), revision: 1 };
  const errors = [];
  let scheduled = 0;
  const sync = new PortingSaveCoordinator({
    getBoards: () => [local],
    onSaveError: (_board, error) => errors.push(error.code),
    scheduleAutoSave: () => scheduled++,
    cancelAutoSaveTimer: () => {},
  });
  const seq = sync.markDirty(local.id);
  sync.applyPushUpdate({ ...makeBoard('b1', 'other window'), revision: 3 });
  assert.equal(local.revision, 1);
  assert.equal(local.name, 'draft');
  assert.equal(sync.isBoardDirty('b1'), true);
  assert.equal(scheduled, 0);
  assert.deepEqual(errors, ['OF-STALE']);
  const imported = { ...makeBoard('b1', 'draft', [{ id: 'extra', config: {} }]), revision: 2 };
  assert.equal(sync.mergeImportedSingleCard('b1', imported, seq), 1);
  assert.equal(local.revision, 2);
  assert.equal(scheduled, 1);
}

async function testVersionedEditsAndHistory() {
  const { PortingSaveCoordinator } = loadTs('src/portingSync.ts');
  const initial = {
    ...makeBoard('b', 'original', [{ id: 'notes', status: 'configured', config: { model: 'test' } }]),
    generation: 'gen-a',
    revision: 1,
  };
  const boards = [structuredClone(initial)];
  const errors = [];
  const sync = new PortingSaveCoordinator({
    getBoards: () => boards,
    onSaveError: (_board, error) => errors.push(error.code),
    cancelAutoSaveTimer: () => {},
    scheduleAutoSave: () => {},
    saveToBackend: async (payload) => ({ ok: true, data: { ...payload, revision: payload.revision + 1 } }),
    onSaveSuccess: () => {},
  });
  boards[0].name = 'my draft';
  const edited = structuredClone(boards[0]);
  sync.markDirty('b');
  const generated = structuredClone(initial);
  generated.revision = 2;
  generated.cards[0].config.generatedText = 'new output';
  generated.cards[0].status = 'succeeded';
  generated.cards[0].subtitle = 'finished';
  sync.applyPushUpdate(generated);
  assert.equal(await sync.saveBoard('b'), true);
  assert.equal(boards[0].name, 'my draft');
  assert.deepEqual(boards[0].cards, generated.cards);
  assert.equal(boards[0].revision, 3);
  const undone = sync.applyHistory(boards[0], edited, initial);
  assert.equal(undone.name, 'original');
  assert.equal(undone.revision, 3);
  assert.deepEqual(undone.cards, generated.cards);
  assert.deepEqual(sync.applyHistory(undone, initial, edited), boards[0]);
  assert.deepEqual(errors, []);
  boards[0].cards[0].config.generatedText = 'personal correction';
  sync.markDirty('b');
  const conflicting = structuredClone(generated);
  conflicting.revision = 4;
  conflicting.cards[0].config.generatedText = 'runner update';
  sync.applyPushUpdate(conflicting);
  assert.equal(boards[0].revision, 3);
  assert.equal(boards[0].cards[0].config.generatedText, 'personal correction');
  assert.deepEqual(errors, ['OF-STALE']);
  sync.applyPushUpdate({ ...conflicting, generation: 'gen-b' });
  assert.equal(boards[0].generation, 'gen-a');
  assert.equal(sync.isBoardDirty('b'), true);
}

(async () => {
  await testVersionedEditsAndHistory();
  testRevisionGapAndImportedCard();
  await test4_1_SerializedSaveQueueAndFailureReceipt();
  await test4_2_WaitUntilCleanAndEditDuringAwait();
  await test4_3_ListResponseVersionGuardAndInactiveDirtyBoard();
  await test4_4_PushBumpAndSingleCardMergeAndPreSaveAbort();
  await test4_5_And_4_7_AppLevelBusyAndRemoteUrlClear();
  await test4_6_AsyncContextGuardsAndSchemeDraftAndSerialDiag();
  console.log('Batch 4 frontend state regression tests (4.1-4.7): ALL PASSED');
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
