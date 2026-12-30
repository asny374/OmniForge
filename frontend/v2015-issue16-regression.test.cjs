// Automated regression tests for Issue #16 (frontend high-severity sync & event bugs).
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
  const promise = new Promise((res) => {
    resolve = res;
  });
  return { promise, resolve };
}

function makeBoard(id, name, note = 'v1') {
  return {
    id,
    name,
    version: 1,
    cards: [{ id: 'c1', type: 'modify_props', config: { note } }],
    runState: { running: false },
  };
}

// 16.4: Board deleted or resetAll() while saveToBackend is in flight must NOT re-dirty, re-queue, or emit stale error.
async function test16_4_InFlightSaveDeletedOrResetDoesNotRedirtyOrError() {
  const { PortingSaveCoordinator } = loadTs('src/portingSync.ts');
  let boards = [makeBoard('b1', 'Board 1')];
  const gate = makeDeferred();
  const errors = [];
  let saveCalls = 0;

  const sync = new PortingSaveCoordinator({
    getBoards: () => boards,
    setBoards: (next) => {
      boards = next;
    },
    getActiveBoardId: () => 'b1',
    saveToBackend: async (payload) => {
      saveCalls++;
      await gate.promise;
      return { ok: true, data: payload };
    },
    onSaveError: (_b, err) => errors.push(err),
    onSaveSuccess: () => {},
    scheduleAutoSave: () => {},
    cancelAutoSaveTimer: () => {},
  });

  sync.markDirty('b1');
  const saveP = sync.saveBoard('b1', false);
  await Promise.resolve();

  // Delete b1 while saveToBackend is still awaiting.
  sync.markDeleted('b1');
  boards = [];
  gate.resolve();

  const ok = await saveP;
  assert.equal(ok, false, 'in-flight save for deleted board must resolve false');
  assert.equal(sync.isBoardDirty('b1'), false, 'deleted board must NOT be re-dirtied');
  assert.equal(saveCalls, 1, 'deleted board must NOT be re-queued for a second save');
  assert.equal(errors.length, 0, 'deleted-in-flight board must NOT emit spurious OF-NOTFOUND error');

  // Same check on save failure after resetAll(): must NOT leak ghost ID into dirtyBoardIds.
  const gateFail = makeDeferred();
  let boards2 = [makeBoard('b2', 'Board 2')];
  const sync2 = new PortingSaveCoordinator({
    getBoards: () => boards2,
    setBoards: (next) => {
      boards2 = next;
    },
    getActiveBoardId: () => 'b2',
    saveToBackend: async () => {
      await gateFail.promise;
      return { ok: false, error: { code: 'OF-IO', userMessage: 'fail' } };
    },
    onSaveError: (_b, err) => errors.push(err),
    onSaveSuccess: () => {},
    scheduleAutoSave: () => {},
    cancelAutoSaveTimer: () => {},
  });
  sync2.markDirty('b2');
  const pFail = sync2.saveBoard('b2', false);
  await Promise.resolve();
  sync2.resetAll();
  boards2 = [];
  gateFail.resolve();
  assert.equal(await pFail, false);
  assert.equal(sync2.hasAnyDirty(), false, 'failed in-flight save after resetAll must NOT leak dirtyBoardIds');
}

// 16.1, 16.2, 16.3, 16.5: Structural regression checks across source files.
function test16_1_2_3_5_SourceInvariants() {
  const portingSrc = fs.readFileSync(__dirname + '/src/zones/porting.ts', 'utf8');
  const settingsSrc = fs.readFileSync(__dirname + '/src/zones/settings.ts', 'utf8');
  const mainSrc = fs.readFileSync(__dirname + '/src/main.ts', 'utf8');

  assert.equal(
    portingSrc.includes('[data-open-path]'),
    false,
    'porting.ts must NOT bind duplicate [data-open-path] listener',
  );
  assert.equal(
    settingsSrc.includes('[data-open-path]'),
    false,
    'settings.ts must NOT bind duplicate [data-open-path] listener',
  );
  assert.ok(mainSrc.includes('[data-open-path]'), 'main.ts must own single centralized [data-open-path] listener');
  assert.ok(
    mainSrc.includes('this.portingSync.applyListResponse(listStartedVer, portingBoardsSettled.value.data'),
    'hydrateSecondaryState must merge portingBoards via PortingSaveCoordinator',
  );
  assert.ok(settingsSrc.includes("app.flushBeforeExit('完全退出程序')"), 'settings quit-app must flush dirty state');
  assert.ok(
    mainSrc.includes("this.flushBeforeExit('立即退出并更新')"),
    'confirm-update-apply must flush dirty state before applying update',
  );
  assert.ok(
    portingSrc.includes("app.busyOps.run('porting:rollback'") && portingSrc.includes('app.portingSync.markSynced'),
    'snapshot rollback must use busyOps and sync PortingSaveCoordinator',
  );
}

(async () => {
  await test16_4_InFlightSaveDeletedOrResetDoesNotRedirtyOrError();
  test16_1_2_3_5_SourceInvariants();
  console.log('Issue #16 frontend regression tests PASSED (16.1 - 16.5)');
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
