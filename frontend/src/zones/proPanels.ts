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
