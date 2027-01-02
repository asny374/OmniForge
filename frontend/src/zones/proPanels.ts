import { Backend } from '../bridge/backend';
import type { OmniForgeApp } from '../main';
import { esc } from '../ui/format';

function copyText(app: OmniForgeApp, text: string, label: string): void {
  if (!text) return;
  if (typeof navigator !== 'undefined' && navigator.clipboard?.writeText) {
    void navigator.clipboard.writeText(text).then(() => {
      app.showNotice(`已复制：${label}`);
    });
  }
}

function statusBadge(status: 'pass' | 'warn' | 'fail'): string {
  const cls = status === 'pass' ? 'of-badge-global' : status === 'warn' ? 'of-badge-scheme' : 'of-badge-project';
  return `<span class="of-badge ${cls} md3-mono">${status.toUpperCase()}</span>`;
}

// REQ-02: Donor / Base Compatibility Preflight Card
export function renderCompatPreflightCard(app: OmniForgeApp): string {
  const rep = app.compatPreflightReport;
  const activeBoard = app.getActivePortingBoard();

  return `
    <div class="md3-card" id="mod-compat-preflight" style="margin-top:12px;">
      <div class="md3-card-header">
        <div>
          <h2 class="md3-card-title">底包 / 供体兼容性预检</h2>
          <p class="md3-card-desc">只读提取元信息、A/B、Super Group 预算、Payload 类型、EROFS 算法、Boot/Fstab 并输出 pass/warn/fail。</p>
        </div>
        <div style="display:flex; gap:8px; flex-wrap:wrap;">
          ${
            activeBoard
              ? `<button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-compat-action="run-board" ${app.compatPreflightBusy ? 'disabled' : ''}>读取当前看板输入卡</button>`
              : ''
          }
          <button type="button" class="md3-btn md3-btn-filled md3-btn-sm" data-compat-action="run-manual" ${app.compatPreflightBusy ? 'disabled' : ''}>${app.compatPreflightBusy ? '扫描中…' : '执行预检'}</button>
          ${
            rep
              ? `<button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-compat-action="copy-md">复制 Markdown</button>`
              : ''
          }
        </div>
      </div>

      <div class="of-grid-2" style="gap:8px; margin-bottom:10px;">
        <div style="display:flex; gap:6px;">
          <input type="text" class="md3-input md3-mono" data-compat-field="donor" value="${esc(app.compatPreflightDonor)}" placeholder="供体路径（目录 / tgz / zip / payload / img）" style="flex:1;" />
          <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-compat-pick="donor">选目录</button>
        </div>
        <div style="display:flex; gap:6px;">
          <input type="text" class="md3-input md3-mono" data-compat-field="base" value="${esc(app.compatPreflightBase)}" placeholder="底包路径（目录 / tgz / zip / payload / img）" style="flex:1;" />
          <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-compat-pick="base">选目录</button>
        </div>
      </div>

      ${
        rep
          ? `
        <div style="display:flex; gap:8px; align-items:center; flex-wrap:wrap; margin-bottom:8px;">
          <span class="of-badge of-badge-global">PASS ${rep.summary.passCount}</span>
          <span class="of-badge of-badge-scheme">WARN ${rep.summary.warnCount}</span>
          <span class="of-badge of-badge-project">FAIL ${rep.summary.failCount}</span>
          <span class="of-setting-sub md3-mono">${esc(rep.generatedAt)}</span>
        </div>

        <div style="overflow-x:auto;">
          <table class="of-table" style="width:100%; font-size:12px;">
            <thead>
              <tr>
                <th style="width:72px;">状态</th>
                <th style="width:180px;">检查项</th>
                <th>依据值</th>
                <th>来源字段</th>
              </tr>
            </thead>
            <tbody>
              ${rep.checks
                .map(
                  (c) => `
                <tr>
                  <td>${statusBadge(c.status)}</td>
                  <td><strong>${esc(c.title)}</strong>${c.actionHint ? `<div class="of-setting-sub">${esc(c.actionHint)}</div>` : ''}</td>
                  <td class="md3-mono" style="word-break:break-word;">${esc(c.evidence)}</td>
                  <td class="md3-mono" style="word-break:break-word; opacity:0.85;">${esc(c.sourceField || '—')}</td>
                </tr>`,
                )
                .join('')}
            </tbody>
          </table>
        </div>
      `
          : `<div class="of-setting-sub">指定供体和/或底包路径后点击「执行预检」。</div>`
      }
    </div>
  `;
}

export function bindCompatPreflightEvents(app: OmniForgeApp, root: HTMLElement): void {
  root.querySelectorAll<HTMLInputElement>('[data-compat-field]').forEach((inp) => {
    inp.addEventListener('input', () => {
      if (inp.dataset.compatField === 'donor') app.compatPreflightDonor = inp.value;
      else if (inp.dataset.compatField === 'base') app.compatPreflightBase = inp.value;
    });
  });

  root.querySelectorAll<HTMLButtonElement>('[data-compat-pick]').forEach((btn) => {
    btn.addEventListener('click', async () => {
      const target = btn.dataset.compatPick;
      const picked = await Backend.pickDirectoryDialog(target === 'donor' ? '选择供体目录' : '选择底包目录', '');
      if (!picked.ok || !picked.data) return;
      if (target === 'donor') app.compatPreflightDonor = picked.data;
      else app.compatPreflightBase = picked.data;
      app.render();
    });
  });

  root.querySelector('[data-compat-action="run-board"]')?.addEventListener('click', async () => {
    const board = app.getActivePortingBoard();
    if (!board || app.compatPreflightBusy) return;
    app.compatPreflightBusy = true;
    app.render();
    try {
      const res = await Backend.runBoardCompatPreflight(board.id);
      if (!res.ok) {
        if (res.error) app.showError(res.error);
        return;
      }
      app.compatPreflightReport = res.data;
      if (res.data.donor?.sourcePath) app.compatPreflightDonor = res.data.donor.sourcePath;
      if (res.data.base?.sourcePath) app.compatPreflightBase = res.data.base.sourcePath;
      app.showNotice(
        `预检完成：PASS ${res.data.summary.passCount} / WARN ${res.data.summary.warnCount} / FAIL ${res.data.summary.failCount}`,
      );
    } finally {
      app.compatPreflightBusy = false;
      app.render();
    }
  });

  root.querySelector('[data-compat-action="run-manual"]')?.addEventListener('click', async () => {
    if (app.compatPreflightBusy) return;
    app.compatPreflightBusy = true;
    app.render();
    try {
      const res = await Backend.runPortingCompatPreflight(app.compatPreflightDonor, app.compatPreflightBase);
      if (!res.ok) {
        if (res.error) app.showError(res.error);
        return;
      }
      app.compatPreflightReport = res.data;
      app.showNotice(
        `预检完成：PASS ${res.data.summary.passCount} / WARN ${res.data.summary.warnCount} / FAIL ${res.data.summary.failCount}`,
      );
    } finally {
      app.compatPreflightBusy = false;
      app.render();
    }
  });

  root.querySelector('[data-compat-action="copy-md"]')?.addEventListener('click', () => {
    if (app.compatPreflightReport?.markdown) {
      copyText(app, app.compatPreflightReport.markdown, '兼容性预检 Markdown');
    }
  });
}

// REQ-04: Prop Override Chain & Cross-Partition Model Consistency Panel
export function renderPropOverrideChainCard(app: OmniForgeApp): string {
  const rep = app.propChainReport;
  const activeTree = app.propChainRoot || app.getActiveEditWorkTree() || '';
  const kw = (app.propChainFilter || '').trim().toLowerCase();

  const visibleItems = (rep?.items ?? [])
    .filter((it) => {
      if (app.propChainConflictsOnly && !it.hasConflict && !it.ruleTag) return false;
      if (!kw) return true;
      return (
        it.key.toLowerCase().includes(kw) ||
        it.effectiveValue.toLowerCase().includes(kw) ||
        it.effectiveFile.toLowerCase().includes(kw) ||
        (it.ruleTag || '').toLowerCase().includes(kw)
      );
    })
    .slice(0, 120);

  const preview = app.propChainAlignPreview;

  return `
    <div class="md3-card" id="mod-prop-override-chain" style="margin-top:12px;">
      <div class="md3-card-header">
        <div>
          <h2 class="md3-card-title">Prop 覆盖链与机型一致性</h2>
          <p class="md3-card-desc">按加载顺序（default → vendor → system → product → system_ext → odm）解析最终生效值、冲突来源与跨分区一致性。</p>
        </div>
        <div style="display:flex; gap:8px; flex-wrap:wrap;">
          <button type="button" class="md3-btn md3-btn-filled md3-btn-sm" data-propchain-action="scan" ${app.propChainBusy ? 'disabled' : ''}>${app.propChainBusy ? '扫描中…' : '解析覆盖链'}</button>
          ${rep ? `<button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-propchain-action="copy-md">复制 Markdown</button>` : ''}
        </div>
      </div>

      <div style="display:flex; gap:8px; flex-wrap:wrap; margin-bottom:10px;">
        <input type="text" class="md3-input md3-mono" data-propchain-field="root" value="${esc(activeTree)}" placeholder="多分区工作树根目录" style="flex:1; min-width:220px;" />
        <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-propchain-action="pick-root">选目录</button>
        <input type="search" class="md3-input" data-propchain-field="filter" value="${esc(app.propChainFilter)}" placeholder="过滤 key / 值 / 文件…" style="width:190px;" />
        <label style="display:flex; align-items:center; gap:6px; font-size:12.5px; cursor:pointer;">
          <input type="checkbox" data-propchain-field="conflictsOnly" ${app.propChainConflictsOnly ? 'checked' : ''} />
          <span>仅显示冲突 / 规则标签键</span>
        </label>
      </div>

      ${
        rep
          ? `
        <div style="display:flex; gap:8px; flex-wrap:wrap; align-items:center; margin-bottom:10px;">
          <span class="of-badge of-badge-global">文件 ${rep.filesScanned.length}</span>
          <span class="of-badge of-badge-global">总键 ${rep.totalKeys}</span>
          <span class="of-badge ${rep.conflictCount > 0 ? 'of-badge-project' : 'of-badge-global'}">冲突 ${rep.conflictCount}</span>
          <span class="of-badge ${rep.consistentAll ? 'of-badge-global' : 'of-badge-project'}">${rep.consistentAll ? '机型字段一致' : '机型字段存在冲突'}</span>
        </div>

        ${
          rep.modelConsistency.length > 0
            ? `
          <div style="padding:10px 12px; border-radius:10px; border:1px solid var(--md-sys-color-outline-variant); background:var(--md-sys-color-surface-container-low); margin-bottom:10px;">
            <div style="display:flex; align-items:center; justify-content:space-between; gap:8px; flex-wrap:wrap; margin-bottom:8px;">
              <strong>机型与版本跨分区一致性</strong>
              <div style="display:flex; gap:6px; align-items:center; flex-wrap:wrap;">
                <select class="md3-select" data-propchain-field="alignMode" style="height:28px; font-size:12px;">
                  <option value="base" ${app.propChainAlignMode === 'base' ? 'selected' : ''}>取当前最终生效/底包值</option>
                  <option value="donor" ${app.propChainAlignMode === 'donor' ? 'selected' : ''}>取供体目录值</option>
                </select>
                ${
                  app.propChainAlignMode === 'donor'
                    ? `<input type="text" class="md3-input md3-mono" data-propchain-field="donorRoot" value="${esc(app.propChainDonorRoot)}" placeholder="供体工作树目录" style="width:180px; height:28px; font-size:12px;" />`
                    : ''
                }
                <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-propchain-action="preview-align">预览对齐 Diff</button>
              </div>
            </div>
            <div style="display:flex; flex-direction:column; gap:4px; font-size:12px;">
              ${rep.modelConsistency
                .map(
                  (mc) => `
                <div style="display:flex; align-items:center; gap:8px; flex-wrap:wrap;">
                  <span class="of-badge ${mc.consistent ? 'of-badge-global' : 'of-badge-project'}">${mc.consistent ? '一致' : '冲突'}</span>
                  <code style="cursor:pointer;" data-propchain-copy="${esc(mc.key)}" title="点击复制 key">${esc(mc.key)}</code>
                  ${mc.ruleTag ? `<span class="of-badge of-badge-scheme">${esc(mc.ruleTag)}</span>` : ''}
                  <span class="of-setting-sub md3-mono">${esc(
                    Object.entries(mc.valuesByPartition)
                      .map(([p, v]) => `${p}=${v}`)
                      .join(' | '),
                  )}</span>
                </div>`,
                )
                .join('')}
            </div>

            ${
              preview
                ? `
              <div style="margin-top:10px; padding-top:8px; border-top:1px solid var(--md-sys-color-outline-variant);">
                <div style="display:flex; justify-content:space-between; align-items:center; gap:8px; margin-bottom:6px;">
                  <strong>对齐 Diff 预览：${preview.touchedFiles} 文件 / ${preview.changedKeys} 处修改</strong>
                  <div style="display:flex; gap:6px;">
                    <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-propchain-action="clear-preview">关闭预览</button>
                    <button type="button" class="md3-btn md3-btn-filled md3-btn-sm" data-propchain-action="apply-align" ${preview.touchedFiles === 0 ? 'disabled' : ''}>确认写入并留快照</button>
                  </div>
                </div>
                ${
                  preview.diffs.length > 0
                    ? `<pre class="md3-mono" style="max-height:200px; overflow:auto; padding:8px 10px; border-radius:8px; background:var(--md-sys-color-surface-container); font-size:11.5px;">${esc(preview.diffs.map((d) => d.unifiedDiff).join('\n'))}</pre>`
                    : `<div class="of-setting-sub">所有不一致项均无差异，无需写入。</div>`
                }
              </div>
            `
                : ''
            }
          </div>
        `
            : ''
        }

        <div style="overflow-x:auto; max-height:320px;">
          <table class="of-table" style="width:100%; font-size:12px;">
            <thead>
              <tr>
                <th>Key</th>
                <th>最终生效值</th>
                <th>加载链（分区 / 文件:行号 = 值）</th>
              </tr>
            </thead>
            <tbody>
              ${visibleItems
                .map(
                  (it) => `
                <tr>
                  <td class="md3-mono">
                    <button type="button" class="of-link-btn md3-mono" data-propchain-copy="${esc(`${it.key}=${it.effectiveValue}`)}" title="点击复制 key=value">${esc(it.key)}</button>
                    ${it.hasConflict ? '<span class="of-badge of-badge-project">冲突</span>' : ''}
                    ${it.ruleTag ? `<span class="of-badge of-badge-scheme">${esc(it.ruleTag)}</span>` : ''}
                  </td>
                  <td class="md3-mono" style="word-break:break-all;"><strong>${esc(it.effectiveValue)}</strong> <span class="of-setting-sub">(${esc(it.effectivePartition)})</span></td>
                  <td class="md3-mono" style="font-size:11.5px; word-break:break-all;">
                    ${it.sources.map((s) => `${esc(s.partition)}:${esc(s.relFile)}:${s.line}=${esc(s.value)}`).join(' → ')}
                  </td>
                </tr>`,
                )
                .join('')}
            </tbody>
          </table>
        </div>
      `
          : `<div class="of-setting-sub">选择多分区工作树目录后点击「解析覆盖链」。</div>`
      }
    </div>
  `;
}

export function bindPropOverrideChainEvents(app: OmniForgeApp, root: HTMLElement): void {
  root.querySelectorAll<HTMLInputElement | HTMLSelectElement>('[data-propchain-field]').forEach((el) => {
    const k = el.dataset.propchainField!;
    const evName =
      el instanceof HTMLInputElement && el.type === 'checkbox'
        ? 'change'
        : el instanceof HTMLSelectElement
          ? 'change'
          : 'input';
    el.addEventListener(evName, () => {
      if (k === 'root') app.propChainRoot = el.value;
      else if (k === 'filter') {
        app.propChainFilter = el.value;
        app.render();
      } else if (k === 'conflictsOnly' && el instanceof HTMLInputElement) {
        app.propChainConflictsOnly = el.checked;
        app.render();
      } else if (k === 'alignMode') {
        app.propChainAlignMode = el.value as 'base' | 'donor' | 'manual';
        app.propChainAlignPreview = null;
        app.render();
      } else if (k === 'donorRoot') {
        app.propChainDonorRoot = el.value;
      }
    });
  });

  root.querySelector('[data-propchain-action="pick-root"]')?.addEventListener('click', async () => {
    const picked = await Backend.pickDirectoryDialog('选择多分区工作树根目录', app.propChainRoot || '');
    if (!picked.ok || !picked.data) return;
    app.propChainRoot = picked.data;
    app.render();
  });

  root.querySelector('[data-propchain-action="scan"]')?.addEventListener('click', async () => {
    const target = (app.propChainRoot || app.getActiveEditWorkTree() || '').trim();
    if (!target) {
      app.showError({ code: 'OF-1002', userMessage: '请先选择工作树目录。' });
      return;
    }
    app.propChainRoot = target;
    app.propChainBusy = true;
    app.propChainAlignPreview = null;
    app.render();
    try {
      const res = await Backend.analyzePropOverrideChain(target);
      if (!res.ok) {
        if (res.error) app.showError(res.error);
        return;
      }
      app.propChainReport = res.data;
      app.showNotice(
        `覆盖链解析完成：${res.data.filesScanned.length} 文件 / ${res.data.totalKeys} 键 / ${res.data.conflictCount} 冲突`,
      );
    } finally {
      app.propChainBusy = false;
      app.render();
    }
  });

  root.querySelector('[data-propchain-action="copy-md"]')?.addEventListener('click', () => {
    if (app.propChainReport?.markdown) {
      copyText(app, app.propChainReport.markdown, 'Prop 覆盖链 Markdown');
    }
  });

  root.querySelectorAll<HTMLElement>('[data-propchain-copy]').forEach((el) => {
    el.addEventListener('click', () => {
      const v = el.dataset.propchainCopy || '';
      copyText(app, v, v);
    });
  });

  root.querySelector('[data-propchain-action="preview-align"]')?.addEventListener('click', async () => {
    const target = (app.propChainRoot || app.getActiveEditWorkTree() || '').trim();
    if (!target) return;
    const res = await Backend.previewPropConsistencyAlign({
      targetRoot: target,
      donorRoot: app.propChainDonorRoot.trim() || undefined,
      baseRoot: target,
      mode: app.propChainAlignMode,
      dryRun: true,
    });
    if (!res.ok) {
      if (res.error) app.showError(res.error);
      return;
    }
    app.propChainAlignPreview = res.data;
    app.render();
  });

  root.querySelector('[data-propchain-action="clear-preview"]')?.addEventListener('click', () => {
    app.propChainAlignPreview = null;
    app.render();
  });

  root.querySelector('[data-propchain-action="apply-align"]')?.addEventListener('click', async () => {
    const target = (app.propChainRoot || app.getActiveEditWorkTree() || '').trim();
    if (!target) return;
    const res = await Backend.applyPropConsistencyAlign({
      targetRoot: target,
      donorRoot: app.propChainDonorRoot.trim() || undefined,
      baseRoot: target,
      mode: app.propChainAlignMode,
      dryRun: false,
    });
    if (!res.ok) {
      if (res.error) app.showError(res.error);
      return;
    }
    app.propChainAlignPreview = null;
    app.showNotice(
      `已写入 ${res.data.touchedFiles} 个文件 / ${res.data.changedKeys} 处；快照：${res.data.snapshotDir || '—'}`,
    );
    const refreshed = await Backend.analyzePropOverrideChain(target);
    if (refreshed.ok) app.propChainReport = refreshed.data;
    app.render();
  });
}

// REQ-01: SELinux Enforcing Closed-Loop Patch Queue & Mode Switch Diff
export function renderSELinuxEnforcingCard(app: OmniForgeApp): string {
  const se = app.devSELinuxExtract || app.devAnalysis?.selinuxExtract;
  const rules = se?.rules ?? [];
  const workTree = app.seEnfWorkTree || app.getActiveEditWorkTree() || '';
  const cands = app.seEnfCandidates;
  const plan = app.seEnfPatchPlan;
  const sess = app.seEnfSession;
  const sw = app.seEnfSwitchDiff;

  const statusPill = (status: string): string => {
    if (status === 'existing') return '<span class="of-badge of-badge-global">已有同规则</span>';
    if (status === 'neverallow_conflict') return '<span class="of-risk-pill of-risk-high">neverallow 冲突</span>';
    if (status === 'indeterminate') return '<span class="of-risk-pill of-risk-warn">无法判定</span>';
    return '<span class="of-badge of-badge-scheme">新增/合并</span>';
  };

  return `
    <div class="md3-card-filled" id="mod-selinux-enforcing" style="margin-top:10px; padding:12px 14px;">
      <div style="display:flex; justify-content:space-between; align-items:center; flex-wrap:wrap; gap:8px; margin-bottom:8px;">
        <div>
          <strong>SELinux Enforcing 策略闭环队列</strong>
          <span class="of-setting-sub" style="margin-left:6px;">分类校验 · 同源替换不叠加 · 失败自动回滚</span>
        </div>
        <div class="of-super-controls">
          <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-seenf-action="evaluate" ${app.seEnfBusy || !rules.length ? 'disabled' : ''}>评估候选规则 (${rules.length})</button>
          <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-seenf-action="preview-switch" ${app.seEnfBusy || !workTree ? 'disabled' : ''}>预览切换 Enforcing Diff（只读）</button>
        </div>
      </div>

      <div class="of-grid-2" style="gap:8px; margin-bottom:8px;">
        <div style="display:flex; gap:6px;">
          <input type="text" class="md3-input md3-mono" data-seenf-field="workTree" value="${esc(workTree)}" placeholder="目标工作树目录（system / vendor / odm）" style="flex:1;" />
          <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-seenf-action="pick-wt">选目录</button>
        </div>
        <div style="display:flex; gap:6px;">
          <input type="text" class="md3-input md3-mono" data-seenf-field="targetRelPath" value="${esc(app.seEnfTargetRelPath)}" placeholder="目标策略相对路径（如 etc/selinux/plat_sepolicy.cil）" style="flex:1;" />
          <select class="md3-input" data-seenf-field="format" style="width:92px;">
            <option value="cil" ${app.seEnfFormat === 'cil' ? 'selected' : ''}>CIL</option>
            <option value="te" ${app.seEnfFormat === 'te' ? 'selected' : ''}>TE</option>
          </select>
        </div>
      </div>

      ${
        cands.length
          ? `
        <div class="of-super-partitions" style="max-height:220px; margin-bottom:8px;">
          <table class="of-table" style="font-size:12px;">
            <thead>
              <tr>
                <th style="width:32px;">选</th>
                <th style="width:110px;">判定</th>
                <th style="width:96px;">动作</th>
                <th>规则</th>
                <th>说明 / 冲突来源</th>
              </tr>
            </thead>
            <tbody>
              ${cands
                .map((c) => {
                  const disabled = c.status === 'neverallow_conflict' || c.status === 'existing';
                  const checked = !disabled && app.seEnfSelectedIds.has(c.id);
                  const act = app.seEnfActionOverrides[c.id] || c.action || 'allow';
                  return `
                  <tr>
                    <td><input type="checkbox" data-seenf-select="${esc(c.id)}" ${checked ? 'checked' : ''} ${disabled ? 'disabled' : ''} /></td>
                    <td>${statusPill(c.status)}</td>
                    <td>
                      <select class="md3-input" style="height:24px; font-size:11px; padding:0 4px;" data-seenf-act="${esc(c.id)}" ${disabled ? 'disabled' : ''}>
                        <option value="allow" ${act === 'allow' ? 'selected' : ''}>allow</option>
                        <option value="dontaudit" ${act === 'dontaudit' ? 'selected' : ''}>dontaudit</option>
                      </select>
                    </td>
                    <td class="md3-mono" style="font-size:11px;">${esc(c.statement || `${c.action} ${c.sourceContext} ${c.targetContext}:${c.tclass}`)}</td>
                    <td class="of-setting-sub" style="font-size:11px;">
                      ${esc(c.statusReason || '')}
                      ${c.conflictFile ? ` · <code>${esc(c.conflictFile)}</code>` : ''}
                      ${c.existingLineNo ? ` · L${c.existingLineNo}` : ''}
                    </td>
                  </tr>`;
                })
                .join('')}
            </tbody>
          </table>
        </div>
        <div class="of-super-controls" style="margin-bottom:8px;">
          <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-seenf-action="select-safe">勾选所有安全新增项</button>
          <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-seenf-action="preview-patch" ${app.seEnfBusy || !app.seEnfSelectedIds.size ? 'disabled' : ''}>预览补丁 Diff (${app.seEnfSelectedIds.size})</button>
          <button type="button" class="md3-btn md3-btn-filled md3-btn-sm" data-seenf-action="apply-patch" ${app.seEnfBusy || !plan ? 'disabled' : ''}>应用补丁并校验（失败回滚）</button>
        </div>
      `
          : ''
      }

      ${
        plan
          ? `
        <div style="margin-top:6px; padding:8px 10px; border-radius:8px; border:1px solid var(--md-sys-color-outline-variant);">
          <div style="display:flex; justify-content:space-between; align-items:center; flex-wrap:wrap; gap:8px; margin-bottom:6px;">
            <span class="md3-mono" style="font-size:12px;">
              目标：${esc(plan.targetRelPath)} · 新增 ${plan.addedCount} · 替换合并 ${plan.replacedCount} · 已有跳过 ${plan.skippedExistingCount} · 冲突 ${plan.blockedNeverallowCount}
            </span>
            <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-seenf-action="copy-plan-diff">复制 Diff</button>
          </div>
          <pre class="of-diff-box" style="max-height:180px;">${esc(plan.diffText)}</pre>
        </div>
      `
          : ''
      }

      ${
        sess
          ? `
        <div style="margin-top:8px; padding:8px 10px; border-radius:8px; border:1px solid var(--md-sys-color-outline-variant); background:var(--md-sys-color-surface-container-low);">
          <div style="display:flex; gap:8px; align-items:center; flex-wrap:wrap; margin-bottom:4px;">
            <span class="of-badge ${sess.canSwitchEnforcing ? 'of-badge-global' : 'of-badge-scheme'}">${sess.canSwitchEnforcing ? '满足切 Enforcing 门禁' : '未满足切 Enforcing 门禁'}</span>
            <span class="of-setting-sub md3-mono">AVC 哈希 ${esc(sess.avcSnapshotHash.slice(0, 12))} · 校验器 ${esc(sess.validationTool || 'none')} (passed=${String(sess.validationPassed)})</span>
          </div>
          <ul style="margin:4px 0 0; padding-left:18px; font-size:12px;">
            ${sess.gateBasis.map((b) => `<li>${esc(b)}</li>`).join('')}
          </ul>
          ${sess.snapshotPath ? `<div class="of-setting-sub md3-mono" style="margin-top:4px;">快照：${esc(sess.snapshotPath)}</div>` : ''}
        </div>
      `
          : ''
      }

      ${
        sw
          ? `
        <div style="margin-top:8px; padding:8px 10px; border-radius:8px; border:1px solid var(--md-sys-color-outline-variant);">
          <div style="display:flex; justify-content:space-between; align-items:center; flex-wrap:wrap; gap:8px; margin-bottom:6px;">
            <strong>Enforcing 切换只读 Diff（当前模式：<code>${esc(sw.currentMode)}</code> · 不自动写入）</strong>
            <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-seenf-action="copy-switch-diff">复制切换 Diff</button>
          </div>
          ${
            sw.files.length
              ? sw.files
                  .map(
                    (f) => `
                  <div style="margin-top:6px;">
                    <div class="md3-mono" style="font-size:11.5px; font-weight:600;">${esc(f.relFile)}</div>
                    <pre class="of-diff-box" style="max-height:140px;">${esc(f.unifiedDiff)}</pre>
                  </div>`,
                  )
                  .join('')
              : '<div class="of-setting-sub">工作树未发现 bootconfig.txt / build.prop 中的 permissive 配置项。</div>'
          }
        </div>
      `
          : ''
      }
    </div>
  `;
}

export function bindSELinuxEnforcingEvents(app: OmniForgeApp, root: HTMLElement): void {
  const getRules = () => (app.devSELinuxExtract || app.devAnalysis?.selinuxExtract)?.rules ?? [];
  const getRawAVC = () => (app.devSELinuxExtract || app.devAnalysis?.selinuxExtract)?.policyText ?? '';

  root.querySelectorAll<HTMLInputElement | HTMLSelectElement>('[data-seenf-field]').forEach((el) => {
    const handler = () => {
      const k = el.dataset.seenfField;
      if (k === 'workTree') app.seEnfWorkTree = el.value;
      else if (k === 'targetRelPath') app.seEnfTargetRelPath = el.value;
      else if (k === 'format') app.seEnfFormat = el.value === 'te' ? 'te' : 'cil';
    };
    el.addEventListener(el.tagName === 'SELECT' ? 'change' : 'input', handler);
  });

  root.querySelector('[data-seenf-action="pick-wt"]')?.addEventListener('click', async () => {
    const picked = await Backend.pickDirectoryDialog('选择目标工作树目录', '');
    if (!picked.ok || !picked.data) return;
    app.seEnfWorkTree = picked.data;
    app.render();
  });

  root.querySelector('[data-seenf-action="evaluate"]')?.addEventListener('click', async () => {
    const wt = (app.seEnfWorkTree || app.getActiveEditWorkTree() || '').trim();
    if (!wt) return app.showError({ code: 'OF-1002', userMessage: '请先选择目标工作树目录。' });
    app.seEnfWorkTree = wt;
    app.seEnfBusy = true;
    app.seEnfPatchPlan = null;
    app.render();
    try {
      const res = await Backend.evaluateSELinuxEnforcingCandidates({
        workTreeRoot: wt,
        targetRelPath: app.seEnfTargetRelPath.trim(),
        format: app.seEnfFormat,
        rules: getRules(),
        actionOverrides: app.seEnfActionOverrides,
      });
      if (!res.ok) {
        if (res.error) app.showError(res.error);
        return;
      }
      app.seEnfCandidates = res.data ?? [];
      app.seEnfSelectedIds.clear();
      app.showNotice(`已评估 ${app.seEnfCandidates.length} 条候选规则`);
    } finally {
      app.seEnfBusy = false;
      app.render();
    }
  });

  root.querySelectorAll<HTMLInputElement>('[data-seenf-select]').forEach((cb) => {
    cb.addEventListener('change', () => {
      const id = cb.dataset.seenfSelect!;
      if (cb.checked) app.seEnfSelectedIds.add(id);
      else app.seEnfSelectedIds.delete(id);
      app.seEnfPatchPlan = null;
      app.render();
    });
  });

  root.querySelectorAll<HTMLSelectElement>('[data-seenf-act]').forEach((sel) => {
    sel.addEventListener('change', () => {
      const id = sel.dataset.seenfAct!;
      app.seEnfActionOverrides[id] = sel.value === 'dontaudit' ? 'dontaudit' : 'allow';
      app.seEnfPatchPlan = null;
      app.render();
    });
  });

  root.querySelector('[data-seenf-action="select-safe"]')?.addEventListener('click', () => {
    app.seEnfSelectedIds.clear();
    for (const c of app.seEnfCandidates) {
      if (c.status === 'new') app.seEnfSelectedIds.add(c.id);
    }
    app.seEnfPatchPlan = null;
    app.render();
  });

  root.querySelector('[data-seenf-action="preview-patch"]')?.addEventListener('click', async () => {
    const wt = (app.seEnfWorkTree || app.getActiveEditWorkTree() || '').trim();
    if (!wt || !app.seEnfSelectedIds.size) return;
    app.seEnfBusy = true;
    app.render();
    try {
      const res = await Backend.previewSELinuxEnforcingPatch({
        workTreeRoot: wt,
        targetRelPath: app.seEnfTargetRelPath.trim(),
        format: app.seEnfFormat,
        rules: getRules(),
        selectedIds: Array.from(app.seEnfSelectedIds),
        actionOverrides: app.seEnfActionOverrides,
      });
      if (!res.ok) {
        if (res.error) app.showError(res.error);
        return;
      }
      app.seEnfPatchPlan = res.data;
    } finally {
      app.seEnfBusy = false;
      app.render();
    }
  });

  root.querySelector('[data-seenf-action="apply-patch"]')?.addEventListener('click', async () => {
    const wt = (app.seEnfWorkTree || app.getActiveEditWorkTree() || '').trim();
    if (!wt || !app.seEnfSelectedIds.size) return;
    app.seEnfBusy = true;
    app.render();
    try {
      const res = await Backend.applySELinuxEnforcingPatch({
        workTreeRoot: wt,
        targetRelPath: app.seEnfTargetRelPath.trim(),
        format: app.seEnfFormat,
        rules: getRules(),
        selectedIds: Array.from(app.seEnfSelectedIds),
        actionOverrides: app.seEnfActionOverrides,
        rawAvcText: getRawAVC(),
      });
      if (!res.ok) {
        if (res.error) app.showError(res.error);
        return;
      }
      app.seEnfSession = res.data;
      app.seEnfPatchPlan = null;
      app.showNotice(`策略补丁已应用并校验：新增 ${res.data.generatedCount} / 替换 ${res.data.replacedCount}`);
    } finally {
      app.seEnfBusy = false;
      app.render();
    }
  });

  root.querySelector('[data-seenf-action="preview-switch"]')?.addEventListener('click', async () => {
    const wt = (app.seEnfWorkTree || app.getActiveEditWorkTree() || '').trim();
    if (!wt) return;
    app.seEnfBusy = true;
    app.render();
    try {
      const res = await Backend.previewSELinuxEnforcingSwitch(wt);
      if (!res.ok) {
        if (res.error) app.showError(res.error);
        return;
      }
      app.seEnfSwitchDiff = res.data;
    } finally {
      app.seEnfBusy = false;
      app.render();
    }
  });

  root.querySelector('[data-seenf-action="copy-plan-diff"]')?.addEventListener('click', () => {
    if (app.seEnfPatchPlan?.diffText) {
      copyText(app, app.seEnfPatchPlan.diffText, 'SELinux 补丁 Diff');
    }
  });

  root.querySelector('[data-seenf-action="copy-switch-diff"]')?.addEventListener('click', () => {
    const merged = (app.seEnfSwitchDiff?.files ?? []).map((f) => f.unifiedDiff).join('\n\n');
    if (merged) copyText(app, merged, 'Enforcing 切换 Diff');
  });
}
