// Automated regression tests for Issue #17 (frontend medium & low race/guard/UX fixes).
'use strict';

const fs = require('node:fs');
const assert = require('node:assert/strict');

function read(relPath) {
  return fs.readFileSync(__dirname + '/' + relPath, 'utf8');
}

function runChecks() {
  const mainSrc = read('src/main.ts');
  const devSrc = read('src/zones/deviceLog.ts');
  const ideSrc = read('src/ide/idePanels.ts');
  const partSrc = read('src/zones/partitionsStudio.ts');
  const editSrc = read('src/zones/projectsEdit.ts');
  const wbSrc = read('src/zones/projectsWorkbench.ts');
  const propSrc = read('src/components/PropEditor.ts');
  const portSrc = read('src/zones/porting.ts');

  // 17.1: Factory reset clears scheme drafts & forces reloadSchemes(undefined, true).
  assert.ok(mainSrc.includes("this.selectedSchemeId = '';"), 'factory reset must clear selectedSchemeId');
  assert.ok(mainSrc.includes('this.reloadSchemes(undefined, true)'), 'factory reset must force reloadSchemes');

  // 17.2: Key destructive/mutating operations use busyOps & confirm.
  assert.ok(
    wbSrc.includes("app.busyOps.run('ws:archive'") && wbSrc.includes('window.confirm'),
    'ws-archive-all needs confirm + busyOps',
  );
  assert.ok(
    editSrc.includes("app.busyOps.run('debloat:remove'") && editSrc.includes('app.debloatRemoveConfirmed = false'),
    'debloat remove needs busyOps + reset confirm',
  );
  assert.ok(editSrc.includes("app.busyOps.run('semantic:strip-odex'"), 'semantic-strip-odex needs busyOps');
  assert.ok(portSrc.includes("app.busyOps.run('porting:run'"), 'porting run buttons need busyOps');

  // 17.3: Sequence / target checks on async callbacks.
  assert.ok(
    ideSrc.includes('Backend.getFastbootProjectBaseline(id)'),
    'IDE tree open Fastboot project must also fetch baseline',
  );
  assert.ok(devSrc.includes('seq !== app.devRefreshSeq'), 'dev-refresh must guard stale responses');
  assert.ok(mainSrc.includes('seq !== this.compareInspectSeq'), 'compare-inspect must guard stale responses');

  // 17.5: dev-start-capture only clears existing logs AFTER res.ok succeeds.
  const startCapIdx = devSrc.indexOf('Backend.startDeviceLogCapture');
  const clearIdx = devSrc.indexOf('app.deviceLogViewer.setEntries([])', startCapIdx);
  assert.ok(
    startCapIdx > 0 && clearIdx > startCapIdx,
    'dev-start-capture must clear viewer AFTER startDeviceLogCapture succeeds',
  );

  // 17.6: handleDroppedAction awaits switchZone via async goProjects.
  assert.ok(
    mainSrc.includes('const goProjects = async (tab: ProjectSubTab, toolId: string): Promise<boolean>'),
    'goProjects must be async',
  );

  // 17.7: data-compare-filter-kw included in compositionend and imeComposing guard.
  const imeMatches = (mainSrc.match(/data-compare-filter-kw/g) || []).length;
  assert.ok(
    imeMatches >= 3,
    'data-compare-filter-kw must be handled in compositionend, render IME guard, and input listener',
  );

  // 17.9: data-studio-ext-diff navigates to projects/partitions/mod-unpack.
  assert.ok(
    partSrc.includes("app.activeToolByTab.partitions = 'mod-unpack'"),
    'studio-ext-diff must navigate to mod-unpack',
  );

  // 17.10: PropEditor confirms before discarding dirty draft.
  assert.ok(propSrc.includes('confirmDiscardDraft('), 'PropEditor must confirm before discarding unsaved draft');

  console.log('Issue #17 frontend regression tests PASSED');
}

runChecks();
