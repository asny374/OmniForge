import { Backend } from '../bridge/backend';
import type { OmniForgeApp } from '../main';
import { esc } from '../ui/format';

function copyText(app: OmniForgeApp, text: string, label: string): void {
  if (!text) return;
  if (typeof navigator !== 'undefined' && navigator.clipboard?.writeText) {
    void navigator.clipboard
      .writeText(text)
      .then(() => {
        app.showNotice(`已复制：${label}`);
      })
      .catch(() => {
        app.showNotice(`复制失败，请手动复制：${label}`);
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
    if (!(await app.ensureActivePortingBoardSaved('执行兼容性预检'))) return;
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

function renderPropOverrideRowsHtml(app: OmniForgeApp): { rowsHtml: string; totalMatched: number; shown: number } {
  const rep = app.propChainReport;
  const kw = (app.propChainFilter || '').trim().toLowerCase();
  const filtered = (rep?.items ?? []).filter((it) => {
    if (app.propChainConflictsOnly && !it.hasConflict && !it.ruleTag) return false;
    if (!kw) return true;
    return (
      it.key.toLowerCase().includes(kw) ||
      it.effectiveValue.toLowerCase().includes(kw) ||
      it.effectiveFile.toLowerCase().includes(kw) ||
      (it.ruleTag || '').toLowerCase().includes(kw)
    );
  });
  const visibleItems = filtered.slice(0, 120);
  const rowsHtml = visibleItems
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
    .join('');
  return { rowsHtml, totalMatched: filtered.length, shown: visibleItems.length };
}

// REQ-04: Prop Override Chain & Cross-Partition Model Consistency Panel
export function renderPropOverrideChainCard(app: OmniForgeApp): string {
  const rep = app.propChainReport;
  const activeTree = app.propChainRoot || app.getActiveEditWorkTree() || '';
  const { rowsHtml, totalMatched, shown } = renderPropOverrideRowsHtml(app);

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
                  <option value="manual" ${app.propChainAlignMode === 'manual' ? 'selected' : ''}>手动指定值 (key=val 每行一条)</option>
                </select>
                ${
                  app.propChainAlignMode === 'donor'
                    ? `<input type="text" class="md3-input md3-mono" data-propchain-field="donorRoot" value="${esc(app.propChainDonorRoot)}" placeholder="供体工作树目录" style="width:180px; height:28px; font-size:12px;" />
                       <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-propchain-action="pick-donor">选供体</button>`
                    : ''
                }
                <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-propchain-action="preview-align">预览对齐 Diff</button>
              </div>
            </div>
            ${
              app.propChainAlignMode === 'manual'
                ? `<div style="margin-bottom:8px;">
                    <textarea class="md3-input md3-mono" rows="2" style="width:100%; font-size:11.5px;" data-propchain-field="manualValues" placeholder="每行一条 key=value，例如：\nro.product.model=23116PN5BC\nro.product.device=houji">${esc(app.propChainManualText || '')}</textarea>
                  </div>`
                : ''
            }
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
            <tbody data-propchain-tbody>
              ${rowsHtml}
            </tbody>
          </table>
        </div>
        <div class="of-setting-sub" data-propchain-trunc style="margin-top:4px; font-size:11.5px;">${totalMatched > shown ? `仅显示前 ${shown} / 共 ${totalMatched} 条匹配键（可输入关键字进一步过滤）` : ''}</div>
      `
          : `<div class="of-setting-sub">选择多分区工作树目录后点击「解析覆盖链」。</div>`
      }
    </div>
  `;
}

export function bindPropOverrideChainEvents(app: OmniForgeApp, root: HTMLElement): void {
  const bindPropCopyButtons = (scope: ParentNode) => {
    scope.querySelectorAll<HTMLElement>('[data-propchain-copy]').forEach((el) => {
      el.addEventListener('click', () => {
        const v = el.dataset.propchainCopy || '';
        copyText(app, v, v);
      });
    });
  };
  const parseManualOverrides = (): Record<string, string> | undefined => {
    if (app.propChainAlignMode !== 'manual') return undefined;
    const out: Record<string, string> = {};
    for (const rawLine of (app.propChainManualText || '').split(/\r?\n/)) {
      const line = rawLine.trim();
      if (!line || line.startsWith('#')) continue;
      const eq = line.indexOf('=');
      if (eq > 0) {
        const k = line.slice(0, eq).trim();
        const v = line.slice(eq + 1).trim();
        if (k) out[k] = v;
      }
    }
    return out;
  };

  root
    .querySelectorAll<HTMLInputElement | HTMLSelectElement | HTMLTextAreaElement>('[data-propchain-field]')
    .forEach((el) => {
      const k = el.dataset.propchainField!;
      const evName =
        el instanceof HTMLInputElement && el.type === 'checkbox'
          ? 'change'
          : el instanceof HTMLSelectElement
            ? 'change'
            : 'input';
      el.addEventListener(evName, () => {
        if (k === 'root') {
          app.propChainRoot = el.value;
          app.propChainAlignPreview = null;
        } else if (k === 'filter') {
          // Patch tbody in-place to avoid destroying input focus / IME composition on every keystroke.
          app.propChainFilter = el.value;
          const tbody = root.querySelector<HTMLElement>('[data-propchain-tbody]');
          const truncEl = root.querySelector<HTMLElement>('[data-propchain-trunc]');
          if (tbody) {
            const { rowsHtml, totalMatched, shown } = renderPropOverrideRowsHtml(app);
            tbody.innerHTML = rowsHtml;
            bindPropCopyButtons(tbody);
            if (truncEl) {
              truncEl.textContent =
                totalMatched > shown ? `仅显示前 ${shown} / 共 ${totalMatched} 条匹配键（可输入关键字进一步过滤）` : '';
            }
          }
        } else if (k === 'conflictsOnly' && el instanceof HTMLInputElement) {
          app.propChainConflictsOnly = el.checked;
          app.render();
        } else if (k === 'alignMode') {
          app.propChainAlignMode = el.value as 'base' | 'donor' | 'manual';
          app.propChainAlignPreview = null;
          app.render();
        } else if (k === 'donorRoot') {
          app.propChainDonorRoot = el.value;
          app.propChainAlignPreview = null;
        } else if (k === 'manualValues') {
          app.propChainManualText = el.value;
          app.propChainAlignPreview = null;
        }
      });
    });

  root.querySelector('[data-propchain-action="pick-root"]')?.addEventListener('click', async () => {
    const picked = await Backend.pickDirectoryDialog('选择多分区工作树根目录', app.propChainRoot || '');
    if (!picked.ok || !picked.data) return;
    app.propChainRoot = picked.data;
    app.propChainAlignPreview = null;
    app.render();
  });

  root.querySelector('[data-propchain-action="pick-donor"]')?.addEventListener('click', async () => {
    const picked = await Backend.pickDirectoryDialog('选择供体工作树目录', app.propChainDonorRoot || '');
    if (!picked.ok || !picked.data) return;
    app.propChainDonorRoot = picked.data;
    app.propChainAlignPreview = null;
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

  bindPropCopyButtons(root);

  root.querySelector('[data-propchain-action="preview-align"]')?.addEventListener('click', async () => {
    const target = (app.propChainRoot || app.getActiveEditWorkTree() || '').trim();
    if (!target) return;
    const res = await Backend.previewPropConsistencyAlign({
      targetRoot: target,
      donorRoot: app.propChainDonorRoot.trim() || undefined,
      baseRoot: target,
      mode: app.propChainAlignMode,
      manualValues: parseManualOverrides(),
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
      manualValues: parseManualOverrides(),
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
                  const rawStmt = c.statement || `${act} ${c.sourceContext} ${c.targetContext}:${c.tclass}`;
                  const displayStmt =
                    act === 'dontaudit'
                      ? rawStmt.replace(/^\(allow /, '(dontaudit ').replace(/^allow /, 'dontaudit ')
                      : rawStmt.replace(/^\(dontaudit /, '(allow ').replace(/^dontaudit /, 'allow ');
                  const metaParts = [
                    c.hitCount ? `${c.hitCount}次` : '',
                    c.categoryLabel || '',
                    c.riskLevel ? `risk:${c.riskLevel}` : '',
                  ].filter(Boolean);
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
                    <td class="md3-mono" style="font-size:11px;">
                      <div>${esc(displayStmt)}</div>
                      ${metaParts.length ? `<div class="of-setting-sub" style="font-size:10.5px;">${esc(metaParts.join(' · '))}</div>` : ''}
                    </td>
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
  const getRawAVC = () => {
    const se = app.devSELinuxExtract || app.devAnalysis?.selinuxExtract;
    const rawLines = (se?.rules ?? []).map((r) => r.sampleLine).filter((s): s is string => Boolean(s && s.trim()));
    return rawLines.length > 0 ? rawLines.join('\n') : (se?.policyText ?? '');
  };

  root.querySelectorAll<HTMLInputElement | HTMLSelectElement>('[data-seenf-field]').forEach((el) => {
    const handler = () => {
      const k = el.dataset.seenfField;
      if (k === 'workTree') {
        app.seEnfWorkTree = el.value;
        app.seEnfSwitchDiff = null;
      } else if (k === 'targetRelPath') {
        app.seEnfTargetRelPath = el.value;
      } else if (k === 'format') {
        app.seEnfFormat = el.value === 'te' ? 'te' : 'cil';
      }
      // Invalidate stale evaluation/diff plan whenever target parameters change.
      app.seEnfCandidates = [];
      app.seEnfSelectedIds.clear();
      app.seEnfPatchPlan = null;
      app.seEnfSession = null;
      if (el.tagName === 'SELECT') {
        app.render();
      } else {
        const swBtn = root.querySelector<HTMLButtonElement>('[data-seenf-action="preview-switch"]');
        if (swBtn) swBtn.disabled = app.seEnfBusy || !(app.seEnfWorkTree || app.getActiveEditWorkTree() || '').trim();
        const applyBtn = root.querySelector<HTMLButtonElement>('[data-seenf-action="apply-patch"]');
        if (applyBtn) applyBtn.disabled = true;
      }
    };
    el.addEventListener(el.tagName === 'SELECT' ? 'change' : 'input', handler);
  });

  root.querySelector('[data-seenf-action="pick-wt"]')?.addEventListener('click', async () => {
    const picked = await Backend.pickDirectoryDialog('选择目标工作树目录', '');
    if (!picked.ok || !picked.data) return;
    app.seEnfWorkTree = picked.data;
    app.resetSELinuxEnforcingState();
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

// REQ-05: VINTF / HAL Alignment Diff Card
export function renderVintfAlignCard(app: OmniForgeApp): string {
  if (!app.vintfPanelOpen) return '';
  const rep = app.vintfAlignReport;
  const plan = app.vintfPatchPlan;
  const badgeFor = (st: string): string => {
    if (st === 'matrix_required_missing') return '<span class="of-risk-pill of-risk-high">Matrix 必需缺失</span>';
    if (st === 'version_diff') return '<span class="of-risk-pill of-risk-warn">版本差异</span>';
    if (st === 'donor_only') return '<span class="of-badge of-badge-scheme">仅供体</span>';
    if (st === 'base_only') return '<span class="of-badge of-badge-global">仅底包</span>';
    return '<span class="of-badge of-badge-global">一致</span>';
  };
  return `
    <div class="md3-card" id="mod-vintf-align" style="margin:10px 0;">
      <div class="md3-card-header">
        <div>
          <h3 class="md3-card-title">VINTF / HAL 对齐 Diff</h3>
          <p class="md3-card-desc">按 (interface, instance, version, format) 对齐 manifest & compatibility_matrix，仅改目标块并保留命名空间与属性顺序。</p>
        </div>
        <div class="of-super-controls">
          <button type="button" class="md3-btn md3-btn-filled md3-btn-sm" data-vintf-action="scan" ${app.vintfBusy ? 'disabled' : ''}>${app.vintfBusy ? '扫描中…' : '扫描对齐'}</button>
          <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-vintf-action="close">收起</button>
        </div>
      </div>

      <div class="of-grid-2" style="gap:8px; margin-bottom:8px;">
        <div style="display:flex; gap:6px;">
          <input type="text" class="md3-input md3-mono" data-vintf-field="donorRoot" value="${esc(app.vintfDonorRoot)}" placeholder="供体已解包目录" style="flex:1;" />
          <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-vintf-pick="donor">选目录</button>
        </div>
        <div style="display:flex; gap:6px;">
          <input type="text" class="md3-input md3-mono" data-vintf-field="baseRoot" value="${esc(app.vintfBaseRoot)}" placeholder="底包/目标已解包目录" style="flex:1;" />
          <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-vintf-pick="base">选目录</button>
        </div>
        <input type="search" class="md3-input" data-vintf-field="fileFilter" value="${esc(app.vintfFileFilter)}" placeholder="按文件名过滤（如 manifest_oplus_aon.xml）" />
        <input type="search" class="md3-input" data-vintf-field="ifaceFilter" value="${esc(app.vintfIfaceFilter)}" placeholder="按 interface 过滤（如 IAonService / audio）" />
      </div>

      ${
        rep
          ? `
        <div style="display:flex; gap:8px; flex-wrap:wrap; align-items:center; margin-bottom:8px;">
          <span class="of-badge of-badge-project">Matrix 缺失 ${rep.matrixMissingCount}</span>
          <span class="of-badge of-badge-scheme">版本差异 ${rep.versionDiffCount}</span>
          <span class="of-badge of-badge-scheme">仅供体 ${rep.donorOnlyCount}</span>
          <span class="of-badge of-badge-global">仅底包 ${rep.baseOnlyCount}</span>
          <span class="of-badge of-badge-global">一致 ${rep.matchedCount}</span>
          <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-vintf-action="preview" ${app.vintfBusy ? 'disabled' : ''}>预览最小 XML Diff</button>
          <button type="button" class="md3-btn md3-btn-filled md3-btn-sm" data-vintf-action="apply" ${app.vintfBusy || !plan || !plan.files.length ? 'disabled' : ''}>写入并创建快照</button>
        </div>
        <div class="of-super-partitions" style="max-height:240px;">
          <table class="of-table" style="font-size:12px;">
            <thead>
              <tr><th>状态</th><th>Interface / Instance</th><th>格式</th><th>供体 / 底包版本</th><th>来源文件</th><th style="width:104px;">处理</th></tr>
            </thead>
            <tbody>
              ${rep.items
                .slice(0, 150)
                .map((it) => {
                  const choice = app.vintfSelections[it.key] || 'ignore';
                  const canTakeDonor = Boolean(it.donorRawBlock);
                  return `
                  <tr>
                    <td>${badgeFor(it.status)}</td>
                    <td class="md3-mono" style="font-size:11px;"><strong>${esc(it.interface)}</strong><div class="of-setting-sub">/${esc(it.instance)}</div></td>
                    <td class="md3-mono">${esc(it.format || '—')}</td>
                    <td class="md3-mono">${esc(it.donorVersion || '—')} / ${esc(it.baseVersion || '—')}</td>
                    <td class="md3-mono of-setting-sub" style="font-size:11px;">${esc(it.baseFile || it.donorFile || it.matrixSourceFile || '—')}</td>
                    <td>
                      <select class="md3-input" style="height:26px; font-size:11px;" data-vintf-choice="${esc(it.key)}">
                        <option value="ignore" ${choice === 'ignore' ? 'selected' : ''}>忽略</option>
                        <option value="base" ${choice === 'base' ? 'selected' : ''}>取底包</option>
                        ${canTakeDonor ? `<option value="donor" ${choice === 'donor' ? 'selected' : ''}>取供体</option>` : ''}
                      </select>
                    </td>
                  </tr>`;
                })
                .join('')}
            </tbody>
          </table>
        </div>
        ${rep.items.length > 150 ? `<div class="of-setting-sub" style="margin-top:4px; font-size:11.5px;">仅显示前 150 / 共 ${rep.items.length} 条 HAL，请使用上方文件名或 interface 过滤器缩小范围。</div>` : ''}
      `
          : `<div class="of-setting-sub">指定供体与底包工作树目录后点击「扫描对齐」。</div>`
      }

      ${
        plan
          ? `
        <div style="margin-top:8px; padding:8px 10px; border-radius:8px; border:1px solid var(--md-sys-color-outline-variant);">
          <div style="display:flex; justify-content:space-between; align-items:center; gap:8px; margin-bottom:4px;">
            <strong>${plan.applied ? `已写入 ${plan.files.length} 个文件（快照 ${esc(plan.snapshotId || '—')}）` : `最小 XML Diff 预览（${plan.files.length} 个文件）`}</strong>
            <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-vintf-action="copy-diff">复制 Diff</button>
          </div>
          <pre class="of-diff-box" style="max-height:180px;">${esc(plan.combinedDiff || '无变更')}</pre>
        </div>`
          : ''
      }
    </div>
  `;
}

export function bindVintfAlignEvents(app: OmniForgeApp, root: HTMLElement): void {
  root.querySelector('[data-vintf-action="close"]')?.addEventListener('click', () => {
    app.vintfPanelOpen = false;
    app.render();
  });
  root.querySelectorAll<HTMLInputElement>('[data-vintf-field]').forEach((inp) => {
    inp.addEventListener('input', () => {
      const k = inp.dataset.vintfField;
      if (k === 'donorRoot') {
        app.vintfDonorRoot = inp.value;
        app.vintfSelections = {};
        app.vintfPatchPlan = null;
      } else if (k === 'baseRoot') {
        app.vintfBaseRoot = inp.value;
        app.vintfSelections = {};
        app.vintfPatchPlan = null;
      } else if (k === 'fileFilter') app.vintfFileFilter = inp.value;
      else if (k === 'ifaceFilter') app.vintfIfaceFilter = inp.value;
    });
  });
  root.querySelectorAll<HTMLButtonElement>('[data-vintf-pick]').forEach((btn) => {
    btn.addEventListener('click', async () => {
      const which = btn.dataset.vintfPick;
      const picked = await Backend.pickDirectoryDialog(
        which === 'donor' ? '选择供体工作树' : '选择底包/目标工作树',
        '',
      );
      if (!picked.ok || !picked.data) return;
      if (which === 'donor') app.vintfDonorRoot = picked.data;
      else app.vintfBaseRoot = picked.data;
      app.vintfSelections = {};
      app.vintfPatchPlan = null;
      app.render();
    });
  });
  root.querySelector('[data-vintf-action="scan"]')?.addEventListener('click', async () => {
    app.vintfBusy = true;
    app.vintfSelections = {};
    app.vintfPatchPlan = null;
    app.render();
    try {
      const res = await Backend.alignPortingVintf(
        app.vintfDonorRoot.trim(),
        app.vintfBaseRoot.trim(),
        app.vintfFileFilter.trim(),
        app.vintfIfaceFilter.trim(),
      );
      if (!res.ok) {
        if (res.error) app.showError(res.error);
        return;
      }
      app.vintfAlignReport = res.data;
    } finally {
      app.vintfBusy = false;
      app.render();
    }
  });
  root.querySelectorAll<HTMLSelectElement>('[data-vintf-choice]').forEach((sel) => {
    sel.addEventListener('change', () => {
      const key = sel.dataset.vintfChoice!;
      const v = sel.value === 'donor' || sel.value === 'base' ? sel.value : 'ignore';
      app.vintfSelections[key] = v;
      app.vintfPatchPlan = null;
      app.render();
    });
  });
  const buildSelections = () =>
    Object.entries(app.vintfSelections)
      .filter(([, choice]) => choice !== 'ignore')
      .map(([key, choice]) => ({ key, choice }));

  root.querySelector('[data-vintf-action="preview"]')?.addEventListener('click', async () => {
    if (app.vintfBusy) return;
    app.vintfBusy = true;
    app.render();
    try {
      const res = await Backend.previewPortingVintfPatch(
        app.vintfDonorRoot.trim(),
        app.vintfBaseRoot.trim(),
        buildSelections(),
      );
      if (!res.ok) {
        if (res.error) app.showError(res.error);
        return;
      }
      app.vintfPatchPlan = res.data;
    } finally {
      app.vintfBusy = false;
      app.render();
    }
  });
  root.querySelector('[data-vintf-action="apply"]')?.addEventListener('click', async () => {
    if (app.vintfBusy) return;
    const board = app.getActivePortingBoard();
    app.vintfBusy = true;
    app.render();
    try {
      const res = await Backend.applyPortingVintfPatch(
        board?.id || 'manual',
        'vintf_align',
        app.vintfDonorRoot.trim(),
        app.vintfBaseRoot.trim(),
        buildSelections(),
      );
      if (!res.ok) {
        if (res.error) app.showError(res.error);
        return;
      }
      app.vintfPatchPlan = res.data;
      app.showNotice(`VINTF 对齐已写入 ${res.data.files.length} 个文件（快照 ${res.data.snapshotId || '—'}）`);
    } finally {
      app.vintfBusy = false;
      app.render();
    }
  });
  root.querySelector('[data-vintf-action="copy-diff"]')?.addEventListener('click', () => {
    if (app.vintfPatchPlan?.combinedDiff) copyText(app, app.vintfPatchPlan.combinedDiff, 'VINTF XML Diff');
  });
}

// REQ-06: Read-Only Symptom-Fix Knowledge Index (collapsed by default; never auto-pops)
export function renderKnowledgeBaseCollapsible(app: OmniForgeApp): string {
  const items = app.kbResult?.items ?? [];
  return `
    <details class="md3-card" id="mod-knowledge-base" style="margin:10px 0;" ${app.kbOpen ? 'open' : ''}>
      <summary style="cursor:pointer; font-weight:600; font-size:13.5px; display:flex; align-items:center; justify-content:space-between; gap:8px;" data-kb-summary>
        <span>症状-修法检索库（只读索引 · 默认折叠）</span>
        <span class="of-setting-sub">prop 键 / 文件路径 / 日志关键字 / 症状词</span>
      </summary>
      <div style="margin-top:10px;">
        <div class="of-super-controls" style="margin-bottom:8px;">
          <input type="search" class="md3-input md3-mono" style="flex:1; min-width:220px;" data-kb-query value="${esc(app.kbQuery)}" placeholder="输入 ro.product.mod_device / audio_policy_configuration.xml / bootprof / 5G-A …" />
          <button type="button" class="md3-btn md3-btn-filled md3-btn-sm" data-kb-action="search">检索</button>
          <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-kb-action="show-all">列出全部</button>
        </div>
        ${
          items.length
            ? `<div style="display:flex; flex-direction:column; gap:8px; max-height:300px; overflow:auto;">
                ${items
                  .map(
                    (it) => `
                  <div style="padding:8px 10px; border-radius:8px; border:1px solid var(--md-sys-color-outline-variant); background:var(--md-sys-color-surface-container-low); font-size:12px;">
                    <div style="display:flex; justify-content:space-between; align-items:center; gap:8px; flex-wrap:wrap;">
                      <div>
                        <strong>${esc(it.symptom)}</strong>
                        <span class="of-badge of-badge-global" style="margin-left:6px;">${esc(it.area)}</span>
                        <span class="of-badge ${it.confidence === 'verified' ? 'of-badge-global' : 'of-badge-project'}">${esc(it.confidence)}</span>
                      </div>
                      <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-kb-copy-md="${esc(it.id)}">复制 Markdown</button>
                    </div>
                    <div style="display:flex; flex-wrap:wrap; gap:6px; margin-top:6px;">
                      ${it.checks
                        .map(
                          (ck) =>
                            `<button type="button" class="of-chip md3-mono" style="height:24px; font-size:11px;" data-kb-locate-kind="${esc(ck.kind)}" data-kb-locate-val="${esc(ck.value)}" title="点击复制或定位到检查项">[${esc(ck.kind)}] ${esc(ck.value)}</button>`,
                        )
                        .join('')}
                    </div>
                    <ul style="margin:6px 0 0; padding-left:18px; color:var(--md-sys-color-on-surface-variant);">
                      ${it.fixes.map((fx) => `<li>${esc(fx)}</li>`).join('')}
                    </ul>
                  </div>`,
                  )
                  .join('')}
              </div>`
            : `<div class="of-setting-sub">输入关键词后按回车或点击「检索」。</div>`
        }
      </div>
    </details>
  `;
}

export function bindKnowledgeBaseEvents(app: OmniForgeApp, root: HTMLElement): void {
  const detailsEl = root.querySelector<HTMLDetailsElement>('#mod-knowledge-base');
  detailsEl?.addEventListener('toggle', () => {
    app.kbOpen = detailsEl.open;
    if (detailsEl.open && !app.kbResult) {
      void Backend.searchKnowledgeBase(app.kbQuery).then((res) => {
        if (res.ok && res.data) {
          app.kbResult = res.data;
          app.render();
        }
      });
    }
  });
  const runSearch = async (q: string) => {
    app.kbQuery = q;
    app.kbOpen = true;
    const res = await Backend.searchKnowledgeBase(q);
    if (res.ok && res.data) {
      app.kbResult = res.data;
      app.render();
    }
  };
  const inp = root.querySelector<HTMLInputElement>('[data-kb-query]');
  inp?.addEventListener('input', () => {
    app.kbQuery = inp.value;
  });
  inp?.addEventListener('keydown', (ev) => {
    if (ev.key === 'Enter') {
      ev.preventDefault();
      void runSearch(inp.value);
    }
  });
  root.querySelector('[data-kb-action="search"]')?.addEventListener('click', () => {
    void runSearch(app.kbQuery);
  });
  root.querySelector('[data-kb-action="show-all"]')?.addEventListener('click', () => {
    void runSearch('');
  });
  root.querySelectorAll<HTMLButtonElement>('[data-kb-copy-md]').forEach((btn) => {
    btn.addEventListener('click', () => {
      const id = btn.dataset.kbCopyMd;
      const entry = (app.kbResult?.items ?? []).find((x) => x.id === id);
      if (entry?.markdown) copyText(app, entry.markdown, entry.id);
    });
  });
  root.querySelectorAll<HTMLButtonElement>('[data-kb-locate-val]').forEach((btn) => {
    btn.addEventListener('click', () => {
      const kind = btn.dataset.kbLocateKind || '';
      const val = btn.dataset.kbLocateVal || '';
      if (kind === 'prop') {
        app.propChainFilter = val;
        copyText(app, val, val);
        void app.jumpToFeatureById('prop-override-chain');
      } else {
        copyText(app, val, val);
      }
    });
  });
}

// REQ-09: Structured Release Notes Card (non-blocking pre-export checklist + Markdown/JSON)
export function renderStructuredReleaseNotesCard(app: OmniForgeApp): string {
  if (!app.releaseNotesProOpen) return '';
  const d = app.releaseNotesDraft ?? {
    donorVersion: '',
    targetVersion: '',
    baseVersion: '',
    flashCommands: [],
    wipeData: '',
    selinuxStatus: 'unknown' as const,
    knownIssues: [],
    wontFix: [],
    rollbackSteps: [],
    changelog: [],
    artifactSha256: {},
  };
  const bundle = app.releaseNotesBundle;
  return `
    <div class="md3-card" id="mod-release-notes-pro" style="margin:10px 0;">
      <div class="md3-card-header">
        <div>
          <h3 class="md3-card-title">结构化发布说明</h3>
          <p class="md3-card-desc">缺失项仅在检查清单标为 [缺失]（可跳过，不阻断导出）；自动剥离本地路径并导出 Markdown + JSON。</p>
        </div>
        <div class="of-super-controls">
          <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-rnpro-action="autofill">从看板 / 预检自动填充</button>
          <button type="button" class="md3-btn md3-btn-filled md3-btn-sm" data-rnpro-action="export">生成 Markdown + JSON</button>
          <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-rnpro-action="close">收起</button>
        </div>
      </div>

      <div class="of-grid-2" style="gap:8px;">
        <label class="of-param-field"><strong>供体版本</strong><input type="text" class="md3-input" data-rnpro-field="donorVersion" value="${esc(d.donorVersion)}" /></label>
        <label class="of-param-field"><strong>目标版本</strong><input type="text" class="md3-input" data-rnpro-field="targetVersion" value="${esc(d.targetVersion)}" /></label>
        <label class="of-param-field"><strong>底包版本</strong><input type="text" class="md3-input" data-rnpro-field="baseVersion" value="${esc(d.baseVersion)}" /></label>
        <div style="display:flex; gap:8px;">
          <label class="of-param-field" style="flex:1;"><strong>是否清数据</strong>
            <select class="md3-input" data-rnpro-field="wipeData">
              <option value="" ${!d.wipeData ? 'selected' : ''}>未填</option>
              <option value="required" ${d.wipeData === 'required' ? 'selected' : ''}>必须清数据</option>
              <option value="optional" ${d.wipeData === 'optional' ? 'selected' : ''}>建议清数据</option>
              <option value="not_required" ${d.wipeData === 'not_required' ? 'selected' : ''}>无需清数据</option>
            </select>
          </label>
          <label class="of-param-field" style="flex:1;"><strong>SELinux 状态</strong>
            <select class="md3-input" data-rnpro-field="selinuxStatus">
              <option value="unknown" ${d.selinuxStatus === 'unknown' ? 'selected' : ''}>unknown</option>
              <option value="enforcing" ${d.selinuxStatus === 'enforcing' ? 'selected' : ''}>enforcing</option>
              <option value="permissive" ${d.selinuxStatus === 'permissive' ? 'selected' : ''}>permissive</option>
            </select>
          </label>
        </div>
        <label class="of-param-field"><strong>刷法命令（每行一条）</strong><textarea class="md3-input md3-mono" rows="3" data-rnpro-field="flashCommands">${esc(d.flashCommands.join('\n'))}</textarea></label>
        <label class="of-param-field"><strong>回退 / 救砖方法（每行一条）</strong><textarea class="md3-input" rows="3" data-rnpro-field="rollbackSteps">${esc(d.rollbackSteps.join('\n'))}</textarea></label>
        <label class="of-param-field"><strong>已知问题（每行一条）</strong><textarea class="md3-input" rows="2" data-rnpro-field="knownIssues">${esc(d.knownIssues.join('\n'))}</textarea></label>
        <label class="of-param-field"><strong>不修项（每行一条）</strong><textarea class="md3-input" rows="2" data-rnpro-field="wontFix">${esc(d.wontFix.join('\n'))}</textarea></label>
        <label class="of-param-field" style="grid-column:1 / -1;"><strong>更新记录（每行一条）</strong><textarea class="md3-input" rows="2" data-rnpro-field="changelog">${esc(d.changelog.join('\n'))}</textarea></label>
      </div>

      ${
        bundle
          ? `
        <div style="margin-top:10px; padding:8px 10px; border-radius:8px; border:1px solid var(--md-sys-color-outline-variant);">
          <div style="display:flex; justify-content:space-between; align-items:center; flex-wrap:wrap; gap:8px; margin-bottom:6px;">
            <div>
              <strong>导出前检查清单（非阻断）</strong>
              <span class="of-badge ${bundle.audit.missingCount === 0 ? 'of-badge-global' : 'of-badge-scheme'}" style="margin-left:6px;">
                ${bundle.audit.missingCount === 0 ? '全部字段齐备' : `缺失 ${bundle.audit.missingCount} 项（可跳过）`}
              </span>
            </div>
            <div class="of-super-controls">
              <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-rnpro-action="copy-md">复制 Markdown</button>
              <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-rnpro-action="copy-json">复制 JSON</button>
            </div>
          </div>
          <div style="display:flex; flex-wrap:wrap; gap:6px; margin-bottom:8px;">
            ${bundle.audit.items
              .map(
                (it) =>
                  `<button type="button" class="of-chip" style="height:24px; font-size:11px;" data-rnpro-jump-card="${esc(it.jumpCardType || '')}">${it.status === 'missing' ? '[缺失] ' : '✓ '}${esc(it.label)}</button>`,
              )
              .join('')}
          </div>
          <div class="of-grid-2" style="gap:8px;">
            <textarea class="md3-input md3-mono" rows="7" readonly style="font-size:11px;">${esc(bundle.markdown)}</textarea>
            <textarea class="md3-input md3-mono" rows="7" readonly style="font-size:11px;">${esc(bundle.json)}</textarea>
          </div>
        </div>`
          : ''
      }
    </div>
  `;
}

export function bindStructuredReleaseNotesEvents(app: OmniForgeApp, root: HTMLElement): void {
  const ensureDraft = () => {
    if (!app.releaseNotesDraft) {
      app.releaseNotesDraft = {
        donorVersion: '',
        targetVersion: '',
        baseVersion: '',
        flashCommands: [],
        wipeData: '',
        selinuxStatus: 'unknown',
        knownIssues: [],
        wontFix: [],
        rollbackSteps: [],
        changelog: [],
        artifactSha256: {},
      };
    }
    return app.releaseNotesDraft;
  };
  root.querySelector('[data-rnpro-action="close"]')?.addEventListener('click', () => {
    app.releaseNotesProOpen = false;
    app.render();
  });
  root
    .querySelectorAll<HTMLInputElement | HTMLSelectElement | HTMLTextAreaElement>('[data-rnpro-field]')
    .forEach((el) => {
      const handler = () => {
        const d = ensureDraft();
        const k = el.dataset.rnproField!;
        const splitLines = (v: string) =>
          v
            .split(/\r?\n/)
            .map((s) => s.trim())
            .filter(Boolean);
        if (k === 'donorVersion') d.donorVersion = el.value;
        else if (k === 'targetVersion') d.targetVersion = el.value;
        else if (k === 'baseVersion') d.baseVersion = el.value;
        else if (k === 'wipeData') d.wipeData = el.value;
        else if (k === 'selinuxStatus') {
          d.selinuxStatus = el.value === 'enforcing' || el.value === 'permissive' ? el.value : 'unknown';
        } else if (k === 'flashCommands') d.flashCommands = splitLines(el.value);
        else if (k === 'knownIssues') d.knownIssues = splitLines(el.value);
        else if (k === 'wontFix') d.wontFix = splitLines(el.value);
        else if (k === 'rollbackSteps') d.rollbackSteps = splitLines(el.value);
        else if (k === 'changelog') d.changelog = splitLines(el.value);
        // Clear stale exported bundle whenever draft fields are edited.
        if (app.releaseNotesBundle) {
          app.releaseNotesBundle = null;
        }
      };
      el.addEventListener(el.tagName === 'SELECT' ? 'change' : 'input', handler);
    });
  root.querySelector('[data-rnpro-action="autofill"]')?.addEventListener('click', async () => {
    const board = app.getActivePortingBoard();
    if (board && !(await app.ensureActivePortingBoardSaved('自动填充发布说明'))) return;
    const res = await Backend.autofillStructuredReleaseNotes(board?.id || '', app.unpackOutputRoot || '');
    if (!res.ok) {
      if (res.error) app.showError(res.error);
      return;
    }
    app.releaseNotesDraft = res.data;
    const exp = await Backend.exportStructuredReleaseNotes(res.data);
    if (exp.ok) app.releaseNotesBundle = exp.data;
    app.render();
  });
  root.querySelector('[data-rnpro-action="export"]')?.addEventListener('click', async () => {
    const res = await Backend.exportStructuredReleaseNotes(ensureDraft());
    if (!res.ok) {
      if (res.error) app.showError(res.error);
      return;
    }
    app.releaseNotesBundle = res.data;
    app.render();
  });
  root.querySelector('[data-rnpro-action="copy-md"]')?.addEventListener('click', () => {
    if (app.releaseNotesBundle?.markdown) copyText(app, app.releaseNotesBundle.markdown, '发布说明 Markdown');
  });
  root.querySelector('[data-rnpro-action="copy-json"]')?.addEventListener('click', () => {
    if (app.releaseNotesBundle?.json) copyText(app, app.releaseNotesBundle.json, '发布说明 JSON');
  });
  root.querySelectorAll<HTMLButtonElement>('[data-rnpro-jump-card]').forEach((btn) => {
    btn.addEventListener('click', () => {
      const cardType = btn.dataset.rnproJumpCard;
      const board = app.getActivePortingBoard();
      if (!board || !cardType) return;
      const found = board.cards.find((c) => c.type === cardType);
      if (found) {
        app.portingSelectedCardId = found.id;
        app.ideRightCollapsed = false;
        try {
          window.localStorage.setItem('of_ide_right_collapsed', '0');
        } catch {
          // ignore
        }
        app.render();
      }
    });
  });
}

// REQ-08: Structured run_command Confirmation Modal (replaces window.confirm)
export function renderSchemeCommandConfirmModalHtml(app: OmniForgeApp): string {
  const modal = app.pendingCmdConfirmModal;
  if (!modal) return '';
  const insp = modal.inspection;
  const srcLabel = insp.source === 'builtin' ? '内置' : insp.source === 'imported' ? '外部导入' : '用户自建';
  return `
    <div class="md3-dialog-backdrop" role="dialog" aria-modal="true" aria-labelledby="cmd-confirm-title">
      <div class="md3-dialog" style="max-width:760px; width:min(94vw, 760px);">
        <div class="of-modal-head">
          <div>
            <h3 id="cmd-confirm-title" style="margin:0;">${esc(modal.title)}</h3>
            <div class="of-setting-sub md3-mono" style="margin-top:2px;">
              来源：<span class="of-badge ${insp.source === 'imported' ? 'of-badge-project' : 'of-badge-scheme'}">${esc(srcLabel)}</span>
              · 方案哈希 <code>${esc(insp.schemeHash)}</code> · 同会话内同一命令哈希不再重复弹窗
            </div>
          </div>
          <button type="button" class="of-icon-btn" data-cmdconfirm-action="cancel" aria-label="取消">✕</button>
        </div>
        <div class="of-super-partitions" style="max-height:320px; margin:10px 0;">
          <table class="of-table" style="font-size:12px;">
            <thead>
              <tr><th>#</th><th>命令与参数</th><th>示例展开</th><th>引用变量 / 工作目录</th><th>哈希</th></tr>
            </thead>
            <tbody>
              ${insp.commands
                .map(
                  (c, idx) => `
                <tr>
                  <td class="md3-mono">${idx + 1}</td>
                  <td class="md3-mono" style="word-break:break-all;">${esc([c.cmd, ...(c.args ?? [])].join(' '))}</td>
                  <td class="md3-mono of-setting-sub" style="word-break:break-all;">${esc(c.expandedExample)}</td>
                  <td class="md3-mono of-setting-sub" style="font-size:11px;">
                    ${c.varsUsed?.length ? `变量：${esc(c.varsUsed.join(', '))}<br>` : ''}
                    ${c.workDir ? `目录：${esc(c.workDir)}` : '默认目录'}
                  </td>
                  <td class="md3-mono">${esc(c.hash)}</td>
                </tr>`,
                )
                .join('')}
            </tbody>
          </table>
        </div>
        <div class="md3-dialog-actions">
          <button type="button" class="md3-btn md3-btn-outlined" data-cmdconfirm-action="cancel">取消</button>
          <button type="button" class="md3-btn md3-btn-filled" data-cmdconfirm-action="approve">确认并执行（本会话记住）</button>
        </div>
      </div>
    </div>
  `;
}

export function bindSchemeCommandConfirmModalEvents(app: OmniForgeApp, root: HTMLElement): void {
  const modal = app.pendingCmdConfirmModal;
  if (!modal) return;
  root.querySelectorAll('[data-cmdconfirm-action="cancel"]').forEach((el) => {
    el.addEventListener('click', () => {
      app.pendingCmdConfirmModal = null;
      app.showNotice('已取消执行包含外部命令（run_command）的方案。');
      app.render();
    });
  });
  root.querySelector('[data-cmdconfirm-action="approve"]')?.addEventListener('click', async () => {
    const active = app.pendingCmdConfirmModal;
    if (!active) return;
    const hashes = active.inspection.commands.map((c) => c.hash);
    for (const h of hashes) {
      app.approvedRunCommandPairs.add(`${active.inspection.schemeHash}:${h}`);
    }
    app.pendingCmdConfirmModal = null;
    app.render();
    await active.onConfirm(hashes);
  });
}

// REQ-10: Pure-command Flash Script & TWRP Skeleton Templates Card
export function renderFlashTemplatesCard(app: OmniForgeApp): string {
  if (!app.flashTemplatesOpen) return '';
  const opts = app.flashTemplateOpts;
  const bundle = app.flashTemplateBundle;
  return `
    <div class="md3-card" id="mod-flash-templates" style="margin:10px 0;">
      <div class="md3-card-header">
        <div>
          <h3 class="md3-card-title">导出 / 刷法模板（纯命令与占位符）</h3>
          <p class="md3-card-desc">按 A/B、动态分区与平台（通用 / MTK / 高通）生成 fastboot / fastbootd (.bat/.sh) 及 TWRP 卡刷骨架。</p>
        </div>
        <div class="of-super-controls">
          <button type="button" class="md3-btn md3-btn-filled md3-btn-sm" data-flashtpl-action="generate">生成模板</button>
          <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-flashtpl-action="export-twrp">导出 TWRP 骨架 ZIP</button>
          <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-flashtpl-action="close">收起</button>
        </div>
      </div>

      <div class="of-super-controls" style="margin-bottom:8px; flex-wrap:wrap;">
        <label style="display:flex; align-items:center; gap:5px; font-size:12.5px; cursor:pointer;">
          <input type="checkbox" data-flashtpl-field="ab" ${opts.ab ? 'checked' : ''} /> A/B 分区
        </label>
        <label style="display:flex; align-items:center; gap:5px; font-size:12.5px; cursor:pointer;">
          <input type="checkbox" data-flashtpl-field="dynamicPartitions" ${opts.dynamicPartitions ? 'checked' : ''} /> 动态分区 (super / fastbootd)
        </label>
        <label style="display:flex; align-items:center; gap:5px; font-size:12.5px; cursor:pointer;">
          <input type="checkbox" data-flashtpl-field="includeWipe" ${opts.includeWipe ? 'checked' : ''} /> 包含 fastboot -w
        </label>
        <select class="md3-input" style="width:140px; height:30px;" data-flashtpl-field="vendor">
          <option value="generic" ${opts.vendor === 'generic' ? 'selected' : ''}>通用平台</option>
          <option value="qualcomm" ${opts.vendor === 'qualcomm' ? 'selected' : ''}>高通 (Qualcomm)</option>
          <option value="mtk" ${opts.vendor === 'mtk' ? 'selected' : ''}>联发科 (MTK)</option>
        </select>
      </div>

      ${
        bundle
          ? `
        <div class="of-grid-2" style="gap:8px;">
          <div>
            <div style="display:flex; justify-content:space-between; align-items:center; margin-bottom:4px;">
              <strong style="font-size:12px;">Windows fastboot (.bat)</strong>
              <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-flashtpl-copy="bat">复制</button>
            </div>
            <textarea class="md3-input md3-mono" rows="7" readonly style="font-size:11px;">${esc(bundle.fastbootBat)}</textarea>
          </div>
          <div>
            <div style="display:flex; justify-content:space-between; align-items:center; margin-bottom:4px;">
              <strong style="font-size:12px;">POSIX fastboot (.sh)</strong>
              <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-flashtpl-copy="sh">复制</button>
            </div>
            <textarea class="md3-input md3-mono" rows="7" readonly style="font-size:11px;">${esc(bundle.fastbootSh)}</textarea>
          </div>
          <div>
            <div style="display:flex; justify-content:space-between; align-items:center; margin-bottom:4px;">
              <strong style="font-size:12px;">TWRP update-binary</strong>
              <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-flashtpl-copy="ub">复制</button>
            </div>
            <textarea class="md3-input md3-mono" rows="6" readonly style="font-size:11px;">${esc(bundle.twrpUpdateBinary)}</textarea>
          </div>
          <div>
            <div style="display:flex; justify-content:space-between; align-items:center; margin-bottom:4px;">
              <strong style="font-size:12px;">TWRP updater-script</strong>
              <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-flashtpl-copy="us">复制</button>
            </div>
            <textarea class="md3-input md3-mono" rows="6" readonly style="font-size:11px;">${esc(bundle.twrpUpdaterScript)}</textarea>
          </div>
        </div>`
          : `<div class="of-setting-sub">勾选分区布局与平台后点击「生成模板」。</div>`
      }
    </div>
  `;
}

export function bindFlashTemplatesEvents(app: OmniForgeApp, root: HTMLElement): void {
  root.querySelector('[data-flashtpl-action="close"]')?.addEventListener('click', () => {
    app.flashTemplatesOpen = false;
    app.render();
  });
  root.querySelectorAll<HTMLInputElement | HTMLSelectElement>('[data-flashtpl-field]').forEach((el) => {
    el.addEventListener('change', () => {
      const k = el.dataset.flashtplField;
      if (k === 'ab') app.flashTemplateOpts.ab = (el as HTMLInputElement).checked;
      else if (k === 'dynamicPartitions') app.flashTemplateOpts.dynamicPartitions = (el as HTMLInputElement).checked;
      else if (k === 'includeWipe') app.flashTemplateOpts.includeWipe = (el as HTMLInputElement).checked;
      else if (k === 'vendor') {
        app.flashTemplateOpts.vendor = el.value === 'mtk' || el.value === 'qualcomm' ? el.value : 'generic';
      }
      app.flashTemplateBundle = null;
      app.render();
    });
  });
  root.querySelector('[data-flashtpl-action="generate"]')?.addEventListener('click', async () => {
    const res = await Backend.generateFlashTemplates(app.flashTemplateOpts);
    if (!res.ok) {
      if (res.error) app.showError(res.error);
      return;
    }
    app.flashTemplateBundle = res.data;
    app.render();
  });
  root.querySelector('[data-flashtpl-action="export-twrp"]')?.addEventListener('click', async () => {
    const dir = await Backend.pickDirectoryDialog('选择 TWRP 骨架 ZIP 导出目录', app.unpackOutputRoot || '');
    if (!dir.ok || !dir.data) return;
    const ts = new Date().toISOString().replace(/[-:T]/g, '').slice(0, 14);
    const dest = `${dir.data.replace(/[\\/]+$/, '')}/omniforge-twrp-skeleton-${ts}.zip`;
    const res = await Backend.exportTwrpSkeletonZip(app.flashTemplateOpts, dest);
    if (!res.ok) {
      if (res.error) app.showError(res.error);
      return;
    }
    app.showNotice(`已导出 TWRP 骨架 ZIP：${res.data}`);
  });
  root.querySelectorAll<HTMLButtonElement>('[data-flashtpl-copy]').forEach((btn) => {
    btn.addEventListener('click', () => {
      const b = app.flashTemplateBundle;
      if (!b) return;
      const which = btn.dataset.flashtplCopy;
      if (which === 'bat') copyText(app, b.fastbootBat, 'fastboot.bat');
      else if (which === 'sh') copyText(app, b.fastbootSh, 'fastboot.sh');
      else if (which === 'ub') copyText(app, b.twrpUpdateBinary, 'update-binary');
      else if (which === 'us') copyText(app, b.twrpUpdaterScript, 'updater-script');
    });
  });
}
