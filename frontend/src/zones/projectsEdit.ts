import { Backend } from '../bridge/backend';
import type { OmniForgeApp } from '../main';
import type {
  APKProcessResult,
  BatchReplayExport,
  DebloatModuleExport,
  DebloatRemoveExport,
  DebloatScanResult,
  GAppsExport,
  RecipeReplayExport,
  RootInjectExport,
  TaskSnapshot,
  UniversalModuleResult,
} from '../types/models';
import { esc, formatBytes, renderWorkTreeSelectHtml } from '../ui/format';

function safetyPillMeta(safety?: string): { cls: string; label: string } | null {
  switch (safety) {
    case 'recommended':
      return { cls: 'of-safety-recommended', label: '推荐精简' };
    case 'advanced':
      return { cls: 'of-safety-advanced', label: '进阶精简' };
    case 'expert':
      return { cls: 'of-safety-expert', label: '专家项' };
    case 'unsafe':
      return { cls: 'of-safety-unsafe', label: '高危禁删' };
    default:
      return null;
  }
}

export function renderDebloatCard(
  app: OmniForgeApp,
  tasks: TaskSnapshot[],
  recentWorkTree: string,
  outputRoot: string,
): string {
  const scanTask = tasks.find((t) => t.id === app.debloatScanId && t.kind === 'debloat_scan');
  const scanBusy = tasks.some(
    (t) =>
      (t.kind === 'debloat_scan' ||
        t.kind === 'debloat_module' ||
        t.kind === 'debloat_remove' ||
        t.kind === 'slim_repack') &&
      (t.status === 'queued' || t.status === 'running'),
  );
  const lastSlimRepack = tasks.find((t) => t.kind === 'slim_repack' && t.status === 'succeeded')?.resultData as
    { summary?: string; removedCount?: number; freedBytes?: number; partition?: string } | undefined;
  const effectiveDebloatDir = app.debloatWorkTree || recentWorkTree;
  const rawScan = scanTask?.status === 'succeeded' ? (scanTask.resultData as DebloatScanResult) : undefined;
  const scan = rawScan && (!effectiveDebloatDir || rawScan.workTree === effectiveDebloatDir) ? rawScan : undefined;
  const lastModule = tasks.find((t) => t.kind === 'debloat_module' && t.status === 'succeeded')?.resultData as
    DebloatModuleExport | undefined;
  const lastRemove = tasks.find((t) => t.kind === 'debloat_remove' && t.status === 'succeeded')?.resultData as
    DebloatRemoveExport | undefined;

  const kw = app.debloatFilter.trim().toLowerCase();
  const riskFilter = app.debloatRiskFilter;
  const visibleApps = (scan?.apps ?? []).filter((item) => {
    if (riskFilter !== 'all' && item.riskLevel !== riskFilter) return false;
    if (!kw) return true;
    return (
      item.dirName.toLowerCase().includes(kw) ||
      item.relPath.toLowerCase().includes(kw) ||
      (item.packageName ?? '').toLowerCase().includes(kw) ||
      (item.displayName ?? '').toLowerCase().includes(kw) ||
      (item.ecosystem ?? '').toLowerCase().includes(kw) ||
      (item.descriptionZh ?? '').toLowerCase().includes(kw) ||
      item.category.toLowerCase().includes(kw)
    );
  });
  const lowRiskCount = (scan?.apps ?? []).filter((a) => a.riskLevel === 'low').length;
  const unknownRiskCount = (scan?.apps ?? []).filter((a) => a.riskLevel === 'unknown').length;
  const highRiskCount = (scan?.apps ?? []).filter((a) => a.riskLevel === 'high').length;
  const selectedApps = (scan?.apps ?? []).filter((item) => app.debloatSelected.has(item.relPath));
  const selectedBytes = selectedApps.reduce((acc, a) => acc + a.sizeBytes, 0);
  const highRiskSelected = selectedApps.filter((a) => a.riskLevel === 'high').length;
  const presets = app.debloatPresets ?? [];
  const selectedPresetId =
    app.selectedDebloatPresetId && presets.some((p) => p.id === app.selectedDebloatPresetId)
      ? app.selectedDebloatPresetId
      : (presets[0]?.id ?? '');

  return `
    <div class="md3-card">
      <div class="md3-card-header">
        <div>
          <h2 class="md3-card-title">预装应用精简</h2>
          <p class="md3-card-desc">UAD-ng 风险分级 · 自定义方案 · 模块 / 删本体</p>
        </div>
        <div class="of-super-controls">
          ${renderWorkTreeSelectHtml(app.partitionWorkTrees, effectiveDebloatDir, 'data-debloat-wt-select', '选择已解包分区…', scanBusy)}
          ${effectiveDebloatDir ? `<button type="button" class="md3-btn md3-btn-filled md3-btn-sm" data-debloat-scan="${esc(effectiveDebloatDir)}" ${scanBusy ? 'disabled' : ''}>扫描当前分区</button>` : ''}
          <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-debloat-scan="" ${scanBusy ? 'disabled' : ''}>手动选目录</button>
        </div>
      </div>

      ${app.debloatWorkTree ? `<p class="of-setting-sub of-prop-path" style="margin:0 0 10px;">当前扫描目录：${esc(app.debloatWorkTree)}${scan?.partition ? ` · 分区 ${esc(scan.partition)}` : ''}</p>` : ''}

      ${
        scan
          ? `
        <div class="md3-card-filled" style="padding:10px 14px; margin-bottom:14px; display:flex; align-items:center; justify-content:space-between; flex-wrap:wrap; gap:10px;">
          <div class="of-super-controls">
            <button type="button" class="md3-btn ${riskFilter === 'all' ? 'md3-btn-filled' : 'md3-btn-outlined'} md3-btn-sm" data-debloat-risk="all">全部 (${scan.totalApps})</button>
            <button type="button" class="md3-btn ${riskFilter === 'low' ? 'md3-btn-filled' : 'md3-btn-outlined'} md3-btn-sm" data-debloat-risk="low">低风险预装 (${lowRiskCount})</button>
            <button type="button" class="md3-btn ${riskFilter === 'unknown' ? 'md3-btn-filled' : 'md3-btn-outlined'} md3-btn-sm" data-debloat-risk="unknown">需自行核对 (${unknownRiskCount})</button>
            <button type="button" class="md3-btn ${riskFilter === 'high' ? 'md3-btn-filled' : 'md3-btn-outlined'} md3-btn-sm" data-debloat-risk="high">高危核心 (${highRiskCount})</button>
          </div>
          <div class="of-super-controls">
            <input type="text" class="md3-input" style="min-width:min(100%, 200px); max-width:100%; height:32px;" data-debloat-filter placeholder="搜索应用名 / 包名 / 分类…" value="${esc(app.debloatFilter)}" />
            ${lowRiskCount > 0 ? `<button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-action="debloat-select-low-risk">一键勾选低风险 (${lowRiskCount})</button>` : ''}
            ${selectedApps.length > 0 ? `<button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="debloat-clear-sel">取消全选</button>` : ''}
          </div>
        </div>

        <div class="of-bento-split">
          <div>
            ${
              visibleApps.length
                ? `
              <div class="of-super-partitions" tabindex="0" aria-label="预装应用精简清单" style="margin:0; max-height:520px;">
                <table class="of-table">
                  <thead>
                    <tr>
                      <th style="width:36px;"><input type="checkbox" data-debloat-select-all aria-label="全选当前列表" ${visibleApps.length > 0 && visibleApps.every((a) => app.debloatSelected.has(a.relPath)) ? 'checked' : ''} /></th>
                      <th>应用名称 / 包名</th>
                      <th>风险等级</th>
                      <th>大小与分类</th>
                    </tr>
                  </thead>
                  <tbody>
                    ${visibleApps
                      .map((item) => {
                        const riskCls =
                          item.riskLevel === 'high'
                            ? 'of-risk-high'
                            : item.riskLevel === 'low'
                              ? 'of-risk-low'
                              : 'of-risk-unknown';
                        const riskTxt =
                          item.riskLevel === 'high' ? '高危核心' : item.riskLevel === 'low' ? '低风险' : '需核对';
                        const uadSafety = safetyPillMeta(item.removalSafety);
                        const tooltipParts = [
                          item.displayName ? `${item.displayName} (${item.ecosystem || 'Android'})` : '',
                          item.descriptionZh || '',
                          item.impactWarningZh ? `⚠ 影响警告：${item.impactWarningZh}` : '',
                          item.dependencies?.length ? `依赖项：${item.dependencies.join(', ')}` : '',
                        ].filter(Boolean);
                        const titleAttr = tooltipParts.length ? ` title="${esc(tooltipParts.join('\n'))}"` : '';
                        return `<tr${titleAttr}>
                        <td><input type="checkbox" data-debloat-item="${esc(item.relPath)}" aria-label="勾选 ${esc(item.relPath)}" ${app.debloatSelected.has(item.relPath) ? 'checked' : ''} /></td>
                        <td>
                          <div style="display:flex; align-items:center; flex-wrap:wrap; gap:6px;">
                            <strong>${esc(item.displayName || item.dirName)}</strong>
                            ${item.displayName && item.displayName !== item.dirName ? `<span class="of-setting-sub md3-mono" style="font-size:11px;">(${esc(item.dirName)})</span>` : ''}
                            ${item.ecosystem ? `<span class="of-eco-badge">${esc(item.ecosystem)}</span>` : ''}
                          </div>
                          <div class="of-setting-sub md3-mono">${esc(item.packageName || '包名未读到')}${item.versionName ? ` · v${esc(item.versionName)}` : ''}</div>
                          ${item.descriptionZh ? `<div class="of-setting-sub" style="margin-top:3px; color:var(--md-sys-color-on-surface); font-size:12px;">${esc(item.descriptionZh)}</div>` : ''}
                          ${item.impactWarningZh ? `<div class="of-setting-sub" style="margin-top:2px; color:var(--of-danger); font-size:11.5px;">⚠ ${esc(item.impactWarningZh)}</div>` : ''}
                          ${item.dependencies?.length ? `<div style="margin-top:3px;">${item.dependencies.map((d) => `<span class="of-dep-tag">依赖: ${esc(d)}</span>`).join('')}</div>` : ''}
                          <div class="of-setting-sub of-prop-path" style="font-size:11px; margin-top:2px;">${esc(item.relPath)} → ${esc(item.systemMountPath)}</div>
                        </td>
                        <td>
                          <div style="display:flex; flex-wrap:wrap; gap:4px;">
                            <span class="of-risk-pill ${riskCls}">${riskTxt}</span>
                            ${uadSafety ? `<span class="of-risk-pill ${uadSafety.cls}">UAD: ${uadSafety.label}</span>` : ''}
                          </div>
                          <div class="of-setting-sub" style="margin-top:3px; font-size:11.5px;">${esc(item.riskReason)}</div>
                        </td>
                        <td>
                          <strong class="md3-mono">${formatBytes(item.sizeBytes)}</strong>
                          <div style="margin-top:3px;"><span class="of-badge ${item.category === 'data-app' ? 'of-badge-global' : 'of-badge-scheme'}">${esc(item.category)}</span> · ${item.fileCount} 文件</div>
                        </td>
                      </tr>`;
                      })
                      .join('')}
                  </tbody>
                </table>
              </div>
            `
                : '<p class="of-setting-sub">当前目录或过滤条件下未找到包含 APK 的预装应用目录。</p>'
            }
          </div>

          <div class="of-bento-sticky">
            <div class="md3-card-filled">
              <div style="display:flex; justify-content:space-between; align-items:center; gap:6px; margin-bottom:8px;">
                <span style="font-weight:700; font-size:13.5px;">自定义精简方案</span>
                <span class="of-setting-sub" style="font-size:11px;">${presets.length} 个方案</span>
              </div>
              <div class="of-super-controls" style="margin-bottom:8px;">
                <select class="md3-input" style="flex:1; min-width:120px; height:32px;" data-debloat-preset-select>
                  <option value="">${presets.length ? '选择方案…' : '暂无已存方案'}</option>
                  ${presets
                    .map((p) => {
                      const cnt = Math.max(
                        p.packages?.length ?? 0,
                        p.relPaths?.length ?? 0,
                        p.replacePaths?.length ?? 0,
                      );
                      return `<option value="${esc(p.id)}" ${p.id === selectedPresetId ? 'selected' : ''}>${esc(p.name)} (${cnt} 项)</option>`;
                    })
                    .join('')}
                </select>
                <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-action="debloat-apply-preset" ${selectedPresetId && !scanBusy ? '' : 'disabled'}>套用</button>
                <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="debloat-import-preset" ${scanBusy ? 'disabled' : ''}>导入</button>
                <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="debloat-export-preset" ${selectedPresetId ? '' : 'disabled'}>导出</button>
                <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="debloat-delete-preset" ${selectedPresetId ? '' : 'disabled'}>删除</button>
              </div>
              <div class="of-super-controls">
                <input type="text" class="md3-input" style="flex:1; min-width:110px; height:32px;" data-debloat-preset-name placeholder="新方案名称…" value="${esc(app.debloatPresetNameDraft ?? '')}" />
                <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-action="debloat-save-preset" ${selectedApps.length && !scanBusy ? '' : 'disabled'}>保存当前勾选</button>
              </div>
            </div>

            <div class="md3-card-filled">
              <div style="font-weight:700; font-size:14.5px; margin-bottom:10px;">精简执行</div>
              <div style="padding:10px 12px; border-radius:10px; background:var(--md-sys-color-surface-container-low); border:1px solid rgba(var(--md-sys-rgb-on-surface),0.08); margin-bottom:12px;">
                <div style="font-size:13px;">已勾选 <strong>${selectedApps.length}</strong> / ${scan.totalApps} 项 · 预计释放 <strong class="md3-mono">${formatBytes(selectedBytes)}</strong></div>
                <div class="of-setting-sub" style="margin-top:2px;">总计 ${formatBytes(scan.totalBytes)}${highRiskSelected ? ` · <strong style="color:var(--of-danger);">含 ${highRiskSelected} 项高危核心</strong>` : ''}</div>
              </div>

              ${
                scan.totalApps > 0
                  ? `
                <div class="of-mode-cards" style="margin-bottom:12px;">
                  <button type="button" class="of-mode-card ${app.debloatMode === 'module' ? 'active' : ''}" data-debloat-mode-card="module">
                    <strong style="font-size:13px;">生成模块 ZIP（推荐）</strong>
                    <span class="of-setting-sub">无损挂载，可随时撤销</span>
                  </button>
                  <button type="button" class="of-mode-card ${app.debloatMode === 'remove' ? 'active' : ''}" data-debloat-mode-card="remove">
                    <strong style="font-size:13px;">直接删本体</strong>
                    <span class="of-setting-sub">移出工作树，需二次确认</span>
                  </button>
                </div>
                <select class="md3-input" data-debloat-mode style="display:none;" aria-hidden="true">
                  <option value="module" ${app.debloatMode === 'module' ? 'selected' : ''}>module</option>
                  <option value="remove" ${app.debloatMode === 'remove' ? 'selected' : ''}>remove</option>
                </select>
                ${
                  app.debloatMode === 'remove'
                    ? `
                  <label style="display:flex; align-items:flex-start; gap:7px; font-size:12px; margin-bottom:10px; cursor:pointer;">
                    <input type="checkbox" style="margin-top:2px;" data-action="debloat-confirm-remove" ${app.debloatRemoveConfirmed ? 'checked' : ''} />
                    <span>确认移出已选 ${selectedApps.length} 项（${formatBytes(selectedBytes)}）</span>
                  </label>`
                    : ''
                }
                <div style="display:flex; flex-direction:column; gap:8px;">
                  <button type="button" class="md3-btn md3-btn-tonal" style="width:100%;" data-action="debloat-check-deps" ${selectedApps.length && !scanBusy ? '' : 'disabled'}>反查依赖风险（XML / UAD-ng）</button>
                  <button type="button" class="md3-btn md3-btn-outlined" style="width:100%;" data-action="debloat-export-checklist" ${selectedApps.length && !scanBusy ? '' : 'disabled'}>导出清单 (YAML/JSON)</button>
                  ${
                    app.debloatMode === 'module'
                      ? `<button type="button" class="md3-btn md3-btn-filled" style="width:100%;" data-action="debloat-build-module" ${selectedApps.length && !scanBusy ? '' : 'disabled'}>生成模块 ZIP（${selectedApps.length} 项）</button>`
                      : `<button type="button" class="md3-btn md3-btn-danger" style="width:100%;" data-action="debloat-apply-remove" ${selectedApps.length && app.debloatRemoveConfirmed && !scanBusy ? '' : 'disabled'}>执行删本体精简</button>
                         <button type="button" class="md3-btn md3-btn-tonal" style="width:100%;" data-action="debloat-slim-repack" ${selectedApps.length && app.debloatRemoveConfirmed && !scanBusy ? '' : 'disabled'}>纯瘦身并原格式回打包</button>`
                  }
                </div>
                ${
                  app.debloatDepsReport
                    ? `<div class="${app.debloatDepsReport.conflictCount > 0 ? 'of-warn-banner' : 'of-alert-info'}" style="margin-top:10px; font-size:12px;">
                        <div style="display:flex; justify-content:space-between; align-items:center; gap:6px;">
                          <strong>${esc(app.debloatDepsReport.summary)}</strong>
                          <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="debloat-clear-deps">关闭</button>
                        </div>
                        ${
                          app.debloatDepsReport.conflicts?.length
                            ? `<ul style="margin:6px 0 0; padding-left:16px;">${app.debloatDepsReport.conflicts
                                .slice(0, 12)
                                .map(
                                  (c) =>
                                    `<li><strong class="md3-mono">${esc(c.targetPackage || c.targetRelPath)}</strong>：被 ${esc(c.referencedBy.slice(0, 4).join('、'))} 引用</li>`,
                                )
                                .join('')}</ul>`
                            : ''
                        }
                      </div>`
                    : ''
                }
                <p class="of-setting-sub of-prop-path" style="margin:8px 0 0; font-size:11.5px;">输出目录：${esc(outputRoot)}</p>
              `
                  : ''
              }
            </div>
          </div>
        </div>
      `
          : `
        <div class="md3-card-filled" style="text-align:center; padding:18px 16px;">
          <p class="of-setting-sub" style="margin:0;">选择已解包分区后点击「扫描当前分区」。</p>
        </div>
      `
      }
      ${
        app.debloatLastChecklist
          ? `
        <p class="of-setting-sub">已导出精简清单（${app.debloatLastChecklist.mode === 'module' ? '模块方式' : '删本体方式'} · ${app.debloatLastChecklist.totalApps} 项 · ${formatBytes(app.debloatLastChecklist.totalBytes)}）
          <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" style="margin-left:8px;" data-result-dir="${esc(app.debloatLastChecklist.reportDir)}">打开清单目录</button>
        </p>`
          : ''
      }
      ${
        lastModule
          ? `
        <p>Systemless 精简模块 ZIP 回读通过 · ${formatBytes(lastModule.zipBytes)} · ${lastModule.verifiedFiles} 个条目 · 处理 ${lastModule.replacePaths.length} 个路径</p>
        <p class="of-setting-sub of-prop-path">ZIP SHA-256 ${esc(lastModule.zipSha256)}</p>
        <div class="of-super-controls">
          <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-result-dir="${esc(lastModule.outputDir)}">打开模块目录</button>
          <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-result-dir="${esc(lastModule.reportDir)}">打开校验报告</button>
        </div>`
          : ''
      }
      ${
        lastSlimRepack
          ? `
        <div class="of-alert-info" style="margin-top:8px; display:flex; justify-content:space-between; align-items:center; flex-wrap:wrap; gap:8px;">
          <span><strong>纯瘦身回打包：</strong>${esc(lastSlimRepack.summary || '已提交原格式回打包任务')}</span>
          <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-ide-jump-tool="partitions:mod-repack">前往查看回打包成品</button>
        </div>`
          : ''
      }
      ${
        lastRemove
          ? `
        <p>删本体精简完成 · 已移出 ${lastRemove.removedCount} 个应用目录 · 释放 ${formatBytes(lastRemove.freedBytes)} · 剩余 ${lastRemove.remainingApps} 个应用</p>
        <div class="of-super-controls">
          <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-result-dir="${esc(lastRemove.reportDir)}">打开删本体报告</button>
        </div>`
          : ''
      }
    </div>`;
}

export function renderSysModuleCard(
  app: OmniForgeApp,
  tasks: TaskSnapshot[],
  activeEditTree: string,
  outputRoot: string,
): string {
  const busy = tasks.some((t) => t.kind === 'sysmodule_build' && (t.status === 'queued' || t.status === 'running'));
  const lastMod = tasks.find((t) => t.kind === 'sysmodule_build' && t.status === 'succeeded')?.resultData as
    UniversalModuleResult | undefined;
  const workTree = app.sysModWorkTree || activeEditTree || '';
  const diff = app.sysModDiff;
  const entries = diff?.entries ?? [];
  const propChanges = diff?.propChanges ?? [];
  const customProps = app.sysModCustomProps ?? [];
  const allProps = [...propChanges, ...customProps];
  const replaceLines = (app.sysModReplaceText || '')
    .split(/\r?\n/)
    .map((s) => s.trim())
    .filter(Boolean);
  const selectedFileCount = app.sysModSelectedFiles?.size ?? 0;
  const selectedPropCount = app.sysModSelectedProps?.size ?? 0;
  const totalItems = selectedFileCount + selectedPropCount + replaceLines.length;

  return `
    <div class="md3-card">
      <div class="md3-card-header">
        <div>
          <h2 class="md3-card-title">通用模块 ZIP 导出</h2>
          <p class="md3-card-desc">Magisk / KernelSU / APatch 无损叠加模块</p>
        </div>
        <div class="of-super-controls">
          ${renderWorkTreeSelectHtml(app.partitionWorkTrees, workTree, 'data-sysmod-wt-select', '选择已解包分区…', busy)}
          <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="sysmod-pick-wt">手动选目录</button>
          <button type="button" class="md3-btn md3-btn-filled md3-btn-sm" data-action="sysmod-scan" ${workTree ? '' : 'disabled'}>扫描差异</button>
        </div>
      </div>

      ${workTree ? `<p class="of-setting-sub of-prop-path" style="margin:0 0 12px;">当前工作树：${esc(workTree)}${diff?.partition ? ` · 分区 <code>${esc(diff.partition)}</code>` : ''}</p>` : ''}

      <div class="of-bento-split of-bento-split-65">
        <div style="display:flex; flex-direction:column; gap:12px;">
          <div class="md3-card-filled">
            <div style="display:flex; justify-content:space-between; align-items:center; flex-wrap:wrap; gap:8px; margin-bottom:8px;">
              <div>
                <strong>1. 分区文件改动叠加层（Overlay）</strong>
                ${
                  diff
                    ? `
                  <span class="of-badge of-badge-scheme" style="margin-left:6px;">新增 ${diff.addedCount}</span>
                  <span class="of-badge of-badge-global">修改 ${diff.modifiedCount}</span>
                `
                    : ''
                }
              </div>
              ${
                entries.length
                  ? `
                <div class="of-super-controls">
                  <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="sysmod-files-all">全选 (${entries.length})</button>
                  <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="sysmod-files-none">全不选</button>
                </div>
              `
                  : ''
              }
            </div>
            ${
              entries.length
                ? `
              <div class="of-super-partitions" style="max-height:240px; margin:0;">
                <table class="of-table">
                  <thead><tr><th style="width:36px;">选</th><th>状态</th><th>相对路径 → 模块挂载路径</th><th>大小</th></tr></thead>
                  <tbody>
                    ${entries
                      .map(
                        (e) => `
                      <tr>
                        <td><input type="checkbox" data-sysmod-file="${esc(e.relPath)}" ${app.sysModSelectedFiles?.has(e.relPath) ? 'checked' : ''} /></td>
                        <td><span class="of-risk-pill ${e.status === 'added' ? 'of-risk-low' : 'of-risk-unknown'}">${e.status === 'added' ? '新增' : '修改'}</span></td>
                        <td>
                          <div class="md3-mono of-prop-path" style="font-size:12px;">${esc(e.relPath)}</div>
                          <div class="of-setting-sub md3-mono of-prop-path" style="font-size:11px;">→ ${esc(e.moduleDestPath)}</div>
                        </td>
                        <td class="md3-mono">${formatBytes(e.sizeBytes)}</td>
                      </tr>
                    `,
                      )
                      .join('')}
                  </tbody>
                </table>
              </div>
            `
                : `<p class="of-setting-sub" style="margin:0;">${diff ? '无新增或修改文件' : '点击「扫描差异」比对工作树'}</p>`
            }
          </div>

          <div class="md3-card-filled">
            <div style="display:flex; justify-content:space-between; align-items:center; flex-wrap:wrap; gap:8px; margin-bottom:8px;">
              <strong>2. system.prop 属性覆盖（已选 ${selectedPropCount} / ${allProps.length} 项）</strong>
            </div>
            <div class="of-super-controls" style="margin-bottom:8px;">
              <input type="text" class="md3-input md3-mono" style="flex:1; min-width:min(100%, 180px); max-width:100%;" data-sysmod-field="newPropKey" placeholder="自定义属性键（如 persist.sys.timezone）" value="${esc(app.sysModNewPropKey)}" />
              <input type="text" class="md3-input md3-mono" style="width:min(100%, 160px); max-width:100%;" data-sysmod-field="newPropVal" placeholder="属性值" value="${esc(app.sysModNewPropVal)}" />
              <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-action="sysmod-add-prop">添加属性</button>
            </div>
            ${
              allProps.length
                ? `
              <div class="of-super-partitions" style="max-height:200px; margin:0;">
                <table class="of-table">
                  <thead><tr><th style="width:36px;">选</th><th>属性键 (Key)</th><th>目标值 (Value)</th><th>来源</th></tr></thead>
                  <tbody>
                    ${allProps
                      .map(
                        (p) => `
                      <tr>
                        <td><input type="checkbox" data-sysmod-prop="${esc(p.key)}" ${app.sysModSelectedProps?.has(p.key) ? 'checked' : ''} /></td>
                        <td class="md3-mono">${esc(p.key)}</td>
                        <td class="md3-mono">${esc(p.value)}</td>
                        <td class="of-setting-sub md3-mono" style="font-size:11px;">${esc(p.sourceFile || '自定义')}</td>
                      </tr>
                    `,
                      )
                      .join('')}
                  </tbody>
                </table>
              </div>
            `
                : '<p class="of-setting-sub" style="margin:0;">暂无 Prop 改动</p>'
            }
          </div>

          <div class="md3-card-filled">
            <div style="display:flex; justify-content:space-between; align-items:center; flex-wrap:wrap; gap:8px; margin-bottom:6px;">
              <strong>3. 无损精简 REPLACE 目录清单（可选，每行一个路径）</strong>
              ${app.debloatSelected.size > 0 ? `<button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-action="sysmod-import-debloat">从精简清单导入 (${app.debloatSelected.size})</button>` : ''}
            </div>
            <textarea class="md3-input md3-mono" rows="3" style="width:100%; height:auto; padding:8px 10px;" data-sysmod-field="replaceText"
              placeholder="/system/product/app/MSA&#10;/system/priv-app/Browser">${esc(app.sysModReplaceText)}</textarea>
          </div>
        </div>

        <div class="of-bento-sticky">
          <div class="md3-card-filled">
            <div style="font-weight:700; font-size:14.5px; margin-bottom:10px;">module.prop 元数据配置</div>
            <div style="display:flex; flex-direction:column; gap:8px; margin-bottom:12px;">
              <label class="of-param-field">
                <strong>模块 ID（字母/数字/._-）</strong>
                <input type="text" class="md3-input md3-mono" data-sysmod-field="moduleId" placeholder="omniforge_custom_mod" value="${esc(app.sysModId)}" />
              </label>
              <label class="of-param-field">
                <strong>模块名称 (name)</strong>
                <input type="text" class="md3-input" data-sysmod-field="moduleName" placeholder="OmniForge 自定义无损改包模块" value="${esc(app.sysModName)}" />
              </label>
              <div style="display:grid; grid-template-columns:repeat(auto-fit, minmax(min(100%, 120px), 1fr)); gap:8px;">
                <label class="of-param-field">
                  <strong>版本号 (version)</strong>
                  <input type="text" class="md3-input md3-mono" data-sysmod-field="version" placeholder="v1.0.0" value="${esc(app.sysModVersion)}" />
                </label>
                <label class="of-param-field">
                  <strong>版本代码 (versionCode)</strong>
                  <input type="number" min="1" class="md3-input md3-mono" data-sysmod-field="versionCode" value="${app.sysModVersionCode || 1}" />
                </label>
              </div>
              <label class="of-param-field">
                <strong>作者 (author)</strong>
                <input type="text" class="md3-input" data-sysmod-field="author" placeholder="OmniForge" value="${esc(app.sysModAuthor)}" />
              </label>
              <label class="of-param-field">
                <strong>模块简介 (description)</strong>
                <textarea class="md3-input" rows="2" style="height:auto; padding:6px 10px;" data-sysmod-field="description" placeholder="由 OmniForge 生成的通用 Systemless 模块">${esc(app.sysModDesc)}</textarea>
              </label>
            </div>

            <div style="padding:8px 10px; border-radius:9px; background:var(--md-sys-color-surface-container-low); border:1px solid rgba(var(--md-sys-rgb-on-surface),0.08); font-size:12px; margin-bottom:10px;">
              待打包内容：<strong>${selectedFileCount}</strong> 叠加文件 · <strong>${selectedPropCount}</strong> Prop 覆盖 · <strong>${replaceLines.length}</strong> REPLACE 目录
            </div>

            <div style="display:flex; flex-direction:column; gap:8px;">
              <button type="button" class="md3-btn md3-btn-outlined" style="width:100%;" data-action="sysmod-preview-tree" ${totalItems > 0 ? '' : 'disabled'}>预览模块目录树与路径校验</button>
              <button type="button" class="md3-btn md3-btn-filled" style="width:100%;" data-action="sysmod-build" ${totalItems > 0 && !busy ? '' : 'disabled'}>
                ${busy ? '正在生成模块 ZIP…' : '生成模块 ZIP'}
              </button>
            </div>
            ${
              app.sysModTreePreview
                ? `<div style="margin-top:8px; padding:8px 10px; border-radius:8px; background:var(--md-sys-color-surface-container-low); border:1px solid var(--of-border-subtle); font-size:11.5px;">
                    <div style="display:flex; justify-content:space-between; align-items:center;">
                      <strong>${esc(app.sysModTreePreview.summary)}</strong>
                      <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="sysmod-clear-preview">收起</button>
                    </div>
                    ${
                      app.sysModTreePreview.warnings?.length
                        ? `<div style="color:var(--of-danger); margin-top:4px;">${app.sysModTreePreview.warnings.map((w) => `⚠ ${esc(w)}`).join('<br>')}</div>`
                        : ''
                    }
                    <pre class="md3-mono" style="margin:6px 0 0; max-height:130px; overflow:auto; font-size:11px;">${esc(app.sysModTreePreview.zipEntries.slice(0, 60).join('\n'))}</pre>
                  </div>`
                : ''
            }
            <p class="of-setting-sub of-prop-path" style="margin:8px 0 0; font-size:11px;">输出目录：${esc(outputRoot)}</p>
          </div>

          ${
            lastMod
              ? `
            <div class="md3-card-filled">
              <div style="font-weight:700; font-size:13.5px; color:var(--of-ok);">通用模块 ZIP 生成并回读校验通过</div>
              <div class="of-setting-sub" style="margin-top:4px;">ID: <code>${esc(lastMod.moduleId)}</code> · ${formatBytes(lastMod.zipBytes)} · 校验 ${lastMod.verifiedEntries} 项</div>
              <div class="of-setting-sub" style="margin-top:2px;">叠加文件 ${lastMod.overlayFiles} · Prop ${lastMod.propCount} · REPLACE ${lastMod.replaceCount}</div>
              <div class="of-setting-sub md3-mono of-prop-path" style="margin-top:4px; font-size:11px;">${esc(lastMod.zipPath)}</div>
              <div class="of-setting-sub md3-mono of-prop-path" style="font-size:10.5px;">SHA-256 ${esc(lastMod.zipSha256)}</div>
              <div class="of-super-controls" style="margin-top:8px;">
                <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-result-dir="${esc(lastMod.outputDir)}">打开模块目录</button>
              </div>
            </div>
          `
              : ''
          }
        </div>
      </div>
    </div>`;
}

function batchScope(app: OmniForgeApp): string {
  const selected = app.recipes.find((r) => r.id === app.selectedRecipeId);
  if (selected?.document.debloat?.mode !== 'remove' || !app.batchReplayTargets.size) return '';
  return JSON.stringify([selected.id, selected.rawYaml, [...app.batchReplayTargets]]);
}

export function renderRecipeCard(
  app: OmniForgeApp,
  tasks: TaskSnapshot[],
  recentWorkTree: string,
  outputRoot: string,
): string {
  const selected = app.recipes.find((r) => r.id === app.selectedRecipeId) ?? null;
  const replayBusy = tasks.some(
    (t) =>
      (t.kind === 'recipe_replay' || t.kind === 'recipe_batch_replay') &&
      (t.status === 'queued' || t.status === 'running'),
  );
  const lastReplay = tasks.find((t) => t.kind === 'recipe_replay' && t.status === 'succeeded')?.resultData as
    RecipeReplayExport | undefined;
  const lastBatchReplay = tasks.find(
    (t) => t.kind === 'recipe_batch_replay' && (t.status === 'succeeded' || t.status === 'cancelled') && t.resultData,
  )?.resultData as BatchReplayExport | undefined;
  const fallbackWorkTree = recentWorkTree || app.getActiveEditWorkTree?.() || '';
  const sourceWorkTree = app.recipeDraftWorkTree || fallbackWorkTree;
  const replayTarget = app.recipeReplayTarget || fallbackWorkTree;
  const debloatCheckedCount = app.debloatSelected.size;
  const scope = batchScope(app);
  if (app.batchRemoveScope !== scope) app.batchRemoveScope = '';
  const batchConfirmed = !!scope && app.batchRemoveScope === scope;
  const hasRemoveStep = selected?.document.debloat?.mode === 'remove';

  return `
    <div class="md3-card">
      <div class="md3-card-header">
        <div>
          <h2 class="md3-card-title">修改配方与批量改包</h2>
          <p class="md3-card-desc">YAML 配方 · 跨版本兼容重放</p>
        </div>
        <div class="of-super-controls">
          <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-action="recipe-import">导入 YAML 配方</button>
          <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="recipe-refresh">刷新</button>
        </div>
      </div>

      <details style="margin-bottom:12px;">
        <summary><strong>从当前工程捕获并保存新配方</strong>（${app.recipeDraftPropRules.length} 条 Prop 规则${app.recipeIncludeDebloat && debloatCheckedCount ? ` + ${debloatCheckedCount} 项精简清单` : ''}）</summary>
        <div style="margin-top:10px; display:flex; flex-direction:column; gap:10px;">
          <div class="of-super-controls">
            <input type="text" class="md3-input" style="min-width:min(100%, 200px); max-width:100%;" data-recipe-field="name" placeholder="配方名称（如：product 通用精简与属性）" value="${esc(app.recipeDraftName)}" />
            <input type="text" class="md3-input" style="min-width:min(100%, 220px); max-width:100%;" data-recipe-field="desc" placeholder="配方说明（可选）" value="${esc(app.recipeDraftDesc)}" />
            ${renderWorkTreeSelectHtml(app.partitionWorkTrees, sourceWorkTree, 'data-recipe-source-select', '选择源解包分区…')}
            <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="recipe-pick-source">手动选目录</button>
            <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-action="recipe-import-from-prop">从「Prop 联动编辑」导入修改</button>
          </div>
          <p class="of-setting-sub of-prop-path">源解包分区目录　${esc(sourceWorkTree || '未选择（请先解包单分区或手动选择）')}</p>

          <div class="of-super-controls">
            <input type="text" class="md3-input md3-mono" style="width:min(100%, 170px); max-width:100%;" data-recipe-field="propFile" placeholder="相对路径 如 build.prop" value="${esc(app.recipeDraftPropFile)}" />
            <input type="text" class="md3-input md3-mono" style="width:min(100%, 220px); max-width:100%;" data-recipe-field="propKey" placeholder="属性键 如 ro.miui.region" value="${esc(app.recipeDraftPropKey)}" />
            <input type="text" class="md3-input md3-mono" style="width:min(100%, 180px); max-width:100%;" data-recipe-field="propVal" placeholder="属性值（删除可留空）" value="${esc(app.recipeDraftPropVal)}" ${app.recipeDraftPropDelete ? 'disabled' : ''} />
            <label style="display:flex;align-items:center;gap:4px;font-size:12.5px;">
              <input type="checkbox" data-recipe-field="propDelete" ${app.recipeDraftPropDelete ? 'checked' : ''} /> 删除该键
            </label>
            <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-action="recipe-add-prop">添加 Prop 规则</button>
          </div>

          ${
            app.recipeDraftPropRules.length
              ? `
            <div class="of-table-wrap">
            <table class="of-table">
              <thead><tr><th>文件</th><th>键名</th><th>动作 / 目标值</th><th style="width:72px;">操作</th></tr></thead>
              <tbody>
                ${app.recipeDraftPropRules
                  .map(
                    (r, idx) => `<tr>
                  <td class="md3-mono">${esc(r.file)}</td>
                  <td class="md3-mono">${esc(r.key)}</td>
                  <td class="md3-mono">${r.delete ? '删除键' : `= ${esc(r.value ?? '')}`}</td>
                  <td><button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-recipe-remove-prop="${idx}">移除</button></td>
                </tr>`,
                  )
                  .join('')}
              </tbody>
            </table>
            </div>
          `
              : '<p class="of-setting-sub">尚未添加 Prop 规则（也可先在「预装应用精简」勾选应用后保存纯精简配方）。</p>'
          }

          ${
            debloatCheckedCount > 0
              ? `
            <label style="display:flex;align-items:center;gap:6px;font-size:12.5px;">
              <input type="checkbox" data-recipe-field="includeDebloat" ${app.recipeIncludeDebloat ? 'checked' : ''} />
              <span>一并收录「预装应用精简」中已勾选的 <strong>${debloatCheckedCount}</strong> 个应用（模式：${app.debloatMode === 'module' ? '模块方式' : '删本体'}）</span>
            </label>`
              : ''
          }

          <div class="of-super-controls">
            <button type="button" class="md3-btn md3-btn-filled md3-btn-sm" data-action="recipe-capture"
              ${sourceWorkTree && app.recipeDraftName.trim() && (app.recipeDraftPropRules.length > 0 || (app.recipeIncludeDebloat && debloatCheckedCount > 0)) ? '' : 'disabled'}>保存为 YAML 配方</button>
          </div>
        </div>
      </details>

      ${
        app.recipes.length
          ? `
        <div class="of-super-partitions" tabindex="0" aria-label="已保存修改配方列表">
          <table class="of-table">
            <thead>
              <tr>
                <th>配方名称与目标布局</th>
                <th>包含步骤</th>
                <th style="width:260px;">操作</th>
              </tr>
            </thead>
            <tbody>
              ${app.recipes
                .map((r) => {
                  const isSel = r.id === app.selectedRecipeId;
                  const propCount = r.document.propEdits?.length ?? 0;
                  const debloatCount = r.document.debloat?.paths?.length ?? 0;
                  return `<tr ${isSel ? 'style="background:var(--md-sys-color-surface-container-high);"' : ''}>
                  <td>
                    <strong>${esc(r.document.meta.name)}</strong>
                    <span class="of-badge of-badge-scheme md3-mono">${esc(r.document.targetLayout.partition)}${r.document.targetLayout.filesystem ? ` / ${esc(r.document.targetLayout.filesystem)}` : ''}</span>
                    ${r.document.meta.description ? `<div class="of-setting-sub">${esc(r.document.meta.description)}</div>` : ''}
                  </td>
                  <td class="of-setting-sub">
                    Prop 规则 <strong>${propCount}</strong> 条${debloatCount ? ` · 精简 <strong>${debloatCount}</strong> 项（${r.document.debloat?.mode === 'remove' ? '删本体' : '模块'}）` : ''}
                  </td>
                  <td>
                    <div class="of-super-controls">
                      <button type="button" class="md3-btn ${isSel ? 'md3-btn-filled' : 'md3-btn-tonal'} md3-btn-sm" data-recipe-select="${esc(r.id)}">${isSel ? '已选中' : '选中重放'}</button>
                      <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-recipe-export="${esc(r.id)}">导出</button>
                      ${
                        app.deletingRecipeId === r.id
                          ? `<button type="button" class="md3-btn md3-btn-danger md3-btn-sm" data-recipe-delete-confirm="${esc(r.id)}">确认删</button>
                           <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-recipe-delete-cancel>取消</button>`
                          : `<button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-recipe-delete="${esc(r.id)}">删除</button>`
                      }
                    </div>
                  </td>
                </tr>`;
                })
                .join('')}
            </tbody>
          </table>
        </div>
      `
          : '<p class="of-setting-sub">尚未保存任何修改配方。可展开上方表单从当前分区捕获，或点击「导入 YAML 配方」。</p>'
      }

      ${
        selected
          ? `
        <div class="md3-card-filled" style="margin-top:12px; padding:12px;">
          <div style="font-weight:600; margin-bottom:6px;">重放目标与兼容性校验：${esc(selected.document.meta.name)}</div>
          <div class="of-super-controls">
            ${renderWorkTreeSelectHtml(app.partitionWorkTrees, replayTarget, 'data-recipe-target-select', '选择目标解包分区…')}
            <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="recipe-pick-target">手动选目录</button>
            <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-action="recipe-check-compat" ${replayTarget ? '' : 'disabled'}>校验目标布局兼容性</button>
            <button type="button" class="md3-btn md3-btn-filled md3-btn-sm" data-action="recipe-replay"
              ${replayTarget && !replayBusy && (!hasRemoveStep || app.recipeConfirmRemove) ? '' : 'disabled'}>执行配方重放</button>
          </div>
          <p class="of-setting-sub of-prop-path" style="margin-top:6px;">目标解包目录　${esc(replayTarget || '未选择')}${selected.document.debloat?.mode === 'module' ? ` · 模块输出：${esc(outputRoot)}` : ''}</p>
          ${
            hasRemoveStep
              ? `
            <label style="display:flex;align-items:center;gap:6px;margin-top:6px;font-size:12.5px;">
              <input type="checkbox" data-action="recipe-confirm-remove" ${app.recipeConfirmRemove ? 'checked' : ''} />
              <span>该配方包含删本体（remove）步骤，确认从目标解包目录移出对应应用目录</span>
            </label>`
              : ''
          }

          ${
            app.recipeCompat
              ? `
            <div style="margin-top:8px;">
              <p class="${app.recipeCompat.compatible ? '' : 'of-alert-error'}">
                ${
                  app.recipeCompat.compatible
                    ? `目标布局兼容 · 分区 ${esc(app.recipeCompat.targetPartition)} / ${esc(app.recipeCompat.targetFilesystem || '未知')} · 已核对 ${app.recipeCompat.checkedFiles} 个文件与 ${app.recipeCompat.checkedAppDirs} 个应用目录`
                    : `目标布局不兼容（共 ${app.recipeCompat.issues.length} 项拦截），重放将被严格拒绝且不修改任何文件：`
                }
              </p>
              ${app.recipeCompat.issues.length ? `<ul>${app.recipeCompat.issues.map((i) => `<li class="of-setting-sub">${esc(i.message)}</li>`).join('')}</ul>` : ''}
            </div>`
              : ''
          }

          <details style="margin-top:8px;">
            <summary class="of-setting-sub">查看配方 YAML 原文（${esc(selected.id)}.yaml）</summary>
            <pre class="md3-mono" style="margin-top:6px; padding:8px; overflow:auto; max-height:220px; font-size:12px;">${esc(selected.rawYaml)}</pre>
          </details>

          <details style="margin-top:10px;" ${app.batchReplayTargets.size > 0 || lastBatchReplay ? 'open' : ''}>
            <summary><strong>批量改包（将本配方一键重放至多个目标解包分区）</strong> · 已勾选 ${app.batchReplayTargets.size} 个目标</summary>
            <div style="margin-top:8px;">
              <div class="of-super-controls">
                <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="batch-refresh-worktrees">刷新已解包分区</button>
                <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="batch-add-worktree">手动添加目标目录</button>
                ${app.batchReplayTargets.size ? '<button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="batch-clear-targets">清空已选</button>' : ''}
                ${hasRemoveStep ? `<label><input type="checkbox" data-action="batch-confirm-remove" ${batchConfirmed ? 'checked' : ''} ${scope && !replayBusy ? '' : 'disabled'}> 确认从当前勾选的 ${app.batchReplayTargets.size} 个目标中移出配方指定的应用目录</label>` : ''}
                <button type="button" class="md3-btn md3-btn-filled md3-btn-sm" data-action="batch-replay-run"
                  ${app.batchReplayTargets.size > 0 && !replayBusy && (!hasRemoveStep || batchConfirmed) ? '' : 'disabled'}>一键批量重放（${app.batchReplayTargets.size} 个目标）</button>
              </div>
              <p class="of-setting-sub" style="margin-top:4px;">各目标独立校验兼容性，不兼容单包拦截，结束后输出汇总报告。</p>
              ${
                app.partitionWorkTrees.length || app.batchExtraTargets.length
                  ? `
                <div class="of-super-partitions" style="margin-top:6px;">
                  <table class="of-table">
                    <thead><tr><th style="width:36px;">选</th><th>目标解包目录</th><th style="width:150px;">分区 / 文件系统</th></tr></thead>
                    <tbody>
                      ${app.partitionWorkTrees
                        .map(
                          (wt) => `<tr>
                        <td><input type="checkbox" data-batch-target="${esc(wt.workTree)}" ${app.batchReplayTargets.has(wt.workTree) ? 'checked' : ''} /></td>
                        <td class="of-prop-path"><strong>${esc(wt.projectName)}</strong><div class="of-setting-sub">${esc(wt.workTree)}</div></td>
                        <td class="md3-mono">${esc(wt.partition)} / ${esc(wt.filesystem)}</td>
                      </tr>`,
                        )
                        .join('')}
                      ${app.batchExtraTargets
                        .map(
                          (extra) => `<tr>
                        <td><input type="checkbox" data-batch-target="${esc(extra)}" ${app.batchReplayTargets.has(extra) ? 'checked' : ''} /></td>
                        <td class="of-prop-path"><strong>手动添加目录</strong><div class="of-setting-sub">${esc(extra)}</div></td>
                        <td class="of-setting-sub">执行时自动核验</td>
                      </tr>`,
                        )
                        .join('')}
                    </tbody>
                  </table>
                </div>
              `
                  : '<p class="of-setting-sub" style="margin-top:6px;">当前暂无已登记的解包分区，请先解包分区或点击「手动添加目标目录」。</p>'
              }
            </div>
          </details>
        </div>
      `
          : ''
      }

      ${
        lastBatchReplay
          ? `
        <div class="md3-card-filled" style="margin-top:10px; padding:10px;">
          <p>最近批量改包${lastBatchReplay.cancelled ? '已取消，已完成的修改保留' : '完成'} · <strong>${esc(lastBatchReplay.recipeName)}</strong> · 总计 ${lastBatchReplay.totalTargets} 个目标：<strong>成功 ${lastBatchReplay.succeededCount}</strong> · 不兼容拦截 ${lastBatchReplay.blockedCount} · 失败 ${lastBatchReplay.failedCount} · 未执行 ${lastBatchReplay.skippedCount ?? 0}</p>
          <div class="of-table-wrap" style="margin-top:6px;">
          <table class="of-table">
            <thead><tr><th>目标目录</th><th style="width:110px;">分区 / FS</th><th style="width:96px;">状态</th><th>结果详情</th></tr></thead>
            <tbody>
              ${lastBatchReplay.items
                .map(
                  (it) => `<tr>
                <td class="of-prop-path">${esc(it.workTree)}</td>
                <td class="md3-mono">${esc(it.partition || '未读到')}${it.filesystem ? ` / ${esc(it.filesystem)}` : ''}</td>
                <td><span class="of-badge ${it.status === 'succeeded' ? 'of-badge-scheme' : it.status === 'blocked' ? 'of-badge-global' : 'of-badge-project'}">${it.status === 'succeeded' ? '成功' : it.status === 'blocked' ? '不兼容拦截' : it.status === 'skipped' ? '未执行' : '失败'}</span></td>
                <td class="of-setting-sub">
                  ${
                    it.status === 'succeeded' && it.result
                      ? `应用 ${it.result.propEditsApplied} 条 Prop${it.result.debloatModule ? ` · 模块 ZIP (${formatBytes(it.result.debloatModule.zipBytes)})` : ''}${it.result.debloatRemove ? ` · 移出 ${it.result.debloatRemove.removedCount} 应用` : ''}`
                      : `[${esc(it.errorCode || 'OF-9001')}] ${esc(it.errorMessage || '')}`
                  }
                  ${it.moduleOutputDir ? `<button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" style="margin-left:6px;" data-result-dir="${esc(it.moduleOutputDir)}">模块目录</button>` : ''}
                </td>
              </tr>`,
                )
                .join('')}
            </tbody>
          </table>
          </div>
          <div class="of-super-controls" style="margin-top:8px;">
            <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-result-dir="${esc(lastBatchReplay.reportDir)}">打开批量改包报告目录</button>
          </div>
        </div>`
          : ''
      }

      ${
        lastReplay
          ? `
        <div style="margin-top:10px;">
          <p>最近配方重放完成 · <strong>${esc(lastReplay.recipeName)}</strong> · 应用 ${lastReplay.propEditsApplied} 条 Prop 修改（涉及 ${lastReplay.propFilesTouched.length} 个文件）${lastReplay.debloatModule ? ` · 生成模块 ZIP（${formatBytes(lastReplay.debloatModule.zipBytes)}）` : ''}${lastReplay.debloatRemove ? ` · 移出 ${lastReplay.debloatRemove.removedCount} 个应用` : ''}</p>
          <div class="of-super-controls">
            <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-result-dir="${esc(lastReplay.reportDir)}">打开重放报告</button>
            ${lastReplay.moduleOutputDir ? `<button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-result-dir="${esc(lastReplay.moduleOutputDir)}">打开模块目录</button>` : ''}
          </div>
        </div>`
          : ''
      }
    </div>`;
}

export function renderRootInjectCard(app: OmniForgeApp, tasks: TaskSnapshot[], outputRoot: string): string {
  const busy = tasks.some((t) => t.kind === 'root_inject' && (t.status === 'queued' || t.status === 'running'));
  const lastTask = tasks.find((t) => t.kind === 'root_inject' && t.status === 'succeeded');
  const lastRoot = lastTask?.resultData as RootInjectExport | undefined;
  const info = app.rootBootInfo;
  const payloadLabel =
    app.rootProvider === 'magisk'
      ? 'Magisk 离线包 (.apk / .zip)'
      : app.rootProvider === 'kernelsu'
        ? 'KernelSU GKI 内核 (Image / AnyKernel3 .zip)'
        : 'APatch 预修补内核或 kpimg';
  const canRun = Boolean(
    app.rootBootPath &&
    app.rootPayloadPath &&
    !busy &&
    (app.rootProvider !== 'apatch' || !app.rootKPToolsPath || app.rootSuperKey.trim()),
  );

  return `
    <div class="md3-card">
      <div class="md3-card-header">
        <div>
          <h3 class="md3-card-title">离线 Root 注入</h3>
          <p class="of-setting-sub">Magisk / KernelSU / APatch（原镜像只读）</p>
        </div>
        <div class="of-super-controls">
          <button type="button" class="md3-btn ${app.rootProvider === 'magisk' ? 'md3-btn-filled' : 'md3-btn-tonal'} md3-btn-sm" data-root-provider="magisk">Magisk</button>
          <button type="button" class="md3-btn ${app.rootProvider === 'kernelsu' ? 'md3-btn-filled' : 'md3-btn-tonal'} md3-btn-sm" data-root-provider="kernelsu">KernelSU</button>
          <button type="button" class="md3-btn ${app.rootProvider === 'apatch' ? 'md3-btn-filled' : 'md3-btn-tonal'} md3-btn-sm" data-root-provider="apatch">APatch</button>
        </div>
      </div>

      <div class="of-super-controls" style="margin-top:8px;">
        <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="root-pick-boot">选择 boot / init_boot.img</button>
        <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="root-pick-payload">选择 ${esc(payloadLabel)}</button>
        ${app.rootProvider === 'kernelsu' ? `<button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="root-pick-lkm">可选：选择 kernelsu.ko</button>` : ''}
        ${app.rootProvider === 'apatch' ? `<button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="root-pick-kptools">可选：选择 kptools.exe</button>` : ''}
        <button type="button" class="md3-btn md3-btn-filled md3-btn-sm" data-action="root-run" ${canRun ? '' : 'disabled'}>开始离线 Root 注入</button>
      </div>

      <p class="of-setting-sub of-prop-path" style="margin-top:6px;">
        目标镜像：${esc(app.rootBootPath || '未选择')} · 载荷：${esc(app.rootPayloadPath || '未选择')} · 输出目录：${esc(outputRoot)}
      </p>

      ${
        info
          ? `
        <div class="md3-card-filled" style="margin-top:8px; padding:10px 12px;">
          <div style="display:flex; flex-wrap:wrap; gap:10px; font-size:12.5px;">
            <span><strong>Header v${info.headerVersion}</strong>（页 ${info.pageSize} B）</span>
            <span>OS：${esc(info.osVersion)} / 补丁：${esc(info.securityPatchLevel)}</span>
            <span>内核：${info.kernelSize > 0 ? formatBytes(info.kernelSize) : '无（init_boot 形态）'}</span>
            <span>Ramdisk：${info.ramdiskSize > 0 ? `${formatBytes(info.ramdiskSize)} · ${esc(info.ramdiskFormat)}（${info.ramdiskEntryCount} 项）` : '无'}</span>
            <span>AVB 尾：${info.hasAvbFooter ? '有（修补后需重签或禁用校验）' : '无'}</span>
          </div>
          <p class="of-setting-sub" style="margin-top:4px;">内核 Banner：<code>${esc(info.kernelBanner)}</code></p>
          <p class="of-setting-sub" style="margin-top:2px;">建议：${esc(info.recommendedHint)}</p>
        </div>
      `
          : ''
      }

      ${
        app.rootProvider === 'magisk'
          ? `
        <div style="display:flex; flex-wrap:wrap; gap:14px; margin-top:8px; font-size:12.5px;">
          <label><input type="checkbox" data-root-flag="keepVerity" ${app.rootKeepVerity ? 'checked' : ''} /> KEEPVERITY</label>
          <label><input type="checkbox" data-root-flag="keepForceEncrypt" ${app.rootKeepForceEncrypt ? 'checked' : ''} /> KEEPFORCEENCRYPT</label>
          <label><input type="checkbox" data-root-flag="patchVbmetaFlag" ${app.rootPatchVBMeta ? 'checked' : ''} /> PATCHVBMETAFLAG</label>
          <label><input type="checkbox" data-root-flag="recoveryMode" ${app.rootRecoveryMode ? 'checked' : ''} /> RECOVERYMODE</label>
          <label><input type="checkbox" data-root-flag="preserveSize" ${app.rootPreserveSize ? 'checked' : ''} /> 保持原分区大小填充与越界拦截</label>
        </div>
      `
          : app.rootProvider === 'apatch'
            ? `
        <div class="of-super-controls" style="margin-top:8px;">
          <span class="of-setting-sub">kptools：${esc(app.rootKPToolsPath || '未选（直接替换预修补内核模式）')}</span>
          <input type="password" class="md3-input md3-mono" style="width:min(100%, 200px); max-width:100%;" data-root-field="superKey" placeholder="kptools 模式必填 SuperKey" value="${esc(app.rootSuperKey)}" />
          <label style="font-size:12.5px;"><input type="checkbox" data-root-flag="preserveSize" ${app.rootPreserveSize ? 'checked' : ''} /> 保持原分区大小填充</label>
        </div>
      `
            : `
        <div class="of-super-controls" style="margin-top:8px;">
          <span class="of-setting-sub">可选 LKM：${esc(app.rootAuxLKMPath || '未选')}</span>
          <label style="font-size:12.5px;"><input type="checkbox" data-root-flag="preserveSize" ${app.rootPreserveSize ? 'checked' : ''} /> 保持原分区大小填充</label>
        </div>
      `
      }

      ${
        lastRoot
          ? `
        <div class="md3-card-filled" style="margin-top:10px; padding:10px 12px;">
          <p><strong>${esc(lastRoot.result.modeDescription)}</strong> · 回读校验通过 · 输出 ${formatBytes(lastRoot.result.outputSize)} · SHA-256 <code>${esc(lastRoot.result.outputSha256.slice(0, 16))}…</code></p>
          ${lastRoot.result.avbWarning ? `<p style="color:var(--md-sys-color-error); font-size:12.5px; margin-top:4px;">${esc(lastRoot.result.avbWarning)}</p>` : ''}
          <p class="of-setting-sub" style="margin-top:4px;">注入清单：${esc(lastRoot.result.injectedArtifacts.join(' · '))}</p>
          <div class="of-super-controls" style="margin-top:6px;">
            <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-result-dir="${esc(lastRoot.outputDir)}">打开 Root 产物目录</button>
            <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-result-dir="${esc(lastRoot.reportDir)}">打开注入报告</button>
          </div>
        </div>
      `
          : ''
      }
    </div>`;
}

export function renderSemanticSuiteCard(app: OmniForgeApp, tasks: TaskSnapshot[], outputRoot: string): string {
  const scan = app.semanticScan;
  const gappsBusy = tasks.some((t) => t.kind === 'semantic_gapps' && (t.status === 'queued' || t.status === 'running'));
  const lastGAppsTask = tasks.find((t) => t.kind === 'semantic_gapps' && t.status === 'succeeded');
  const lastGApps = lastGAppsTask?.resultData as GAppsExport | undefined;
  const safeOdexCount = scan ? scan.odexArtifacts.filter((o) => o.safeToStrip).length : 0;

  return `
    <div class="md3-card">
      <div class="md3-card-header">
        <div>
          <h3 class="md3-card-title">语义编辑与资源预览</h3>
          <p class="of-setting-sub">开机动画 · 图片 · 字体 · GApps · Odex</p>
        </div>
        <div class="of-super-controls">
          ${renderWorkTreeSelectHtml(app.partitionWorkTrees, app.semanticWorkTree, 'data-semantic-wt-select', '选择已解包分区…')}
          <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="semantic-pick-tree">手动选目录</button>
          <button type="button" class="md3-btn md3-btn-filled md3-btn-sm" data-action="semantic-scan" ${app.semanticWorkTree ? '' : 'disabled'}>扫描资源与 Odex</button>
        </div>
      </div>
      <p class="of-setting-sub of-prop-path" style="margin-top:4px;">目标分区工作树：${esc(app.semanticWorkTree || '未选择')}</p>
      ${app.semanticNotice ? `<p style="margin-top:6px; font-size:12.5px; color:var(--md-sys-color-primary);">${esc(app.semanticNotice)}</p>` : ''}

      ${
        scan
          ? `
        <div class="md3-card-filled" style="margin-top:10px; padding:10px 12px;">
          <div style="display:flex; justify-content:space-between; align-items:center; flex-wrap:wrap; gap:8px;">
            <strong>1. 开机动画（${scan.bootAnimations.length} 项）</strong>
            <label style="font-size:12px;"><input type="checkbox" data-semantic-store ${app.semanticBootAnimStoreOnly ? 'checked' : ''} /> 替换时自动重打包为 Android STORE 无压缩模式</label>
          </div>
          ${
            scan.bootAnimations.length
              ? scan.bootAnimations
                  .map(
                    (ba) => `
            <div style="margin-top:8px; padding-top:8px; border-top:1px solid var(--md-sys-color-outline-variant);">
              <div style="display:flex; justify-content:space-between; align-items:center; flex-wrap:wrap; gap:8px;">
                <div>
                  <code class="of-prop-path">${esc(ba.relativePath)}</code>
                  <span class="of-setting-sub"> · ${ba.desc.width}×${ba.desc.height} @ ${ba.desc.fps}fps · ${ba.desc.frameCount} 帧 · ${formatBytes(ba.sizeBytes)} · ${ba.desc.storeOnly ? 'STORE 合规' : '含压缩'}</span>
                </div>
                <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-semantic-replace-bootanim="${esc(ba.relativePath)}">替换此开机动画</button>
              </div>
              ${ba.desc.thumbnails?.length ? `<div style="display:flex; flex-wrap:wrap; gap:6px; margin-top:6px;">${ba.desc.thumbnails.map((u, idx) => `<img src="${esc(u)}" alt="bootanim-${idx}" style="max-width:96px; max-height:96px; border-radius:6px; border:1px solid var(--md-sys-color-outline-variant);" />`).join('')}</div>` : ''}
            </div>
          `,
                  )
                  .join('')
              : '<p class="of-setting-sub" style="margin-top:4px;">该分区未发现 bootanimation.zip。</p>'
          }
        </div>

        <div class="md3-card-filled" style="margin-top:10px; padding:10px 12px;">
          <strong>2. 壁纸与图片缩略图预览（展示 ${scan.images.length} / 共 ${scan.totalImages} 项）</strong>
          ${
            scan.images.length
              ? `
            <div style="display:grid; grid-template-columns:repeat(auto-fill, minmax(112px, 1fr)); gap:8px; margin-top:8px;">
              ${scan.images
                .map(
                  (img) => `
                <div style="padding:6px; border:1px solid var(--md-sys-color-outline-variant); border-radius:8px; text-align:center; display:flex; flex-direction:column; gap:4px; align-items:center;">
                  <img src="${esc(img.thumbnailUrl)}" alt="${esc(img.relativePath)}" style="max-width:96px; max-height:80px; object-fit:contain; border-radius:4px;" />
                  <div class="of-setting-sub of-prop-path" style="font-size:11px; overflow:hidden; text-overflow:ellipsis; white-space:nowrap; max-width:100%;" title="${esc(img.relativePath)}">${esc(img.relativePath.split('/').pop() || img.relativePath)}</div>
                  <div class="of-setting-sub" style="font-size:10.5px;">${img.width}×${img.height}</div>
                  <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" style="height:24px; padding:0 8px; font-size:11px;" data-semantic-replace-image="${esc(img.relativePath)}">替换图片</button>
                </div>
              `,
                )
                .join('')}
            </div>`
              : '<p class="of-setting-sub" style="margin-top:4px;">未发现可预览的 PNG/JPG 图片资源。</p>'
          }
        </div>

        <div class="md3-card-filled" style="margin-top:10px; padding:10px 12px;">
          <strong>3. 字体文件（${scan.fonts.length} 项）</strong>
          ${
            scan.fonts.length
              ? `
            <div class="of-super-partitions" style="max-height:180px; margin-top:6px;">
              <table class="of-table">
                <thead><tr><th>路径</th><th>格式</th><th>大小</th><th>操作</th></tr></thead>
                <tbody>
                  ${scan.fonts
                    .slice(0, 60)
                    .map(
                      (ft) => `
                    <tr>
                      <td class="of-prop-path">${esc(ft.relativePath)}</td>
                      <td>${esc(ft.format)}</td>
                      <td>${formatBytes(ft.sizeBytes)}</td>
                      <td><button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-semantic-replace-font="${esc(ft.relativePath)}">替换字体</button></td>
                    </tr>
                  `,
                    )
                    .join('')}
                </tbody>
              </table>
            </div>`
              : '<p class="of-setting-sub" style="margin-top:4px;">未发现 .ttf/.otf/.ttc 字体文件。</p>'
          }
        </div>

        <div class="md3-card-filled" style="margin-top:10px; padding:10px 12px;">
          <div style="display:flex; justify-content:space-between; align-items:center; flex-wrap:wrap; gap:8px;">
            <strong>4. Odex / VDex 审计与安全清理（共 ${scan.odexArtifacts.length} 项 · 可安全清理 ${safeOdexCount} 项）</strong>
            <div class="of-super-controls">
              ${safeOdexCount > 0 ? `<button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="semantic-select-safe-odex">一键全选安全项 (${safeOdexCount})</button>` : ''}
              ${app.semanticOdexSelected.size > 0 ? `<button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="semantic-clear-odex">取消全选</button>` : ''}
              <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-action="semantic-strip-odex" ${app.semanticOdexSelected.size > 0 ? '' : 'disabled'}>清理已勾选的安全冗余 Odex (${app.semanticOdexSelected.size})</button>
            </div>
          </div>
          ${
            scan.odexArtifacts.length
              ? `
            <div class="of-super-partitions" style="max-height:200px; margin-top:6px;">
              <table class="of-table">
                <thead><tr><th>选</th><th>路径</th><th>配对包</th><th>状态说明</th></tr></thead>
                <tbody>
                  ${scan.odexArtifacts
                    .slice(0, 80)
                    .map(
                      (o) => `
                    <tr>
                      <td><input type="checkbox" data-semantic-odex="${esc(o.relativePath)}" ${app.semanticOdexSelected.has(o.relativePath) ? 'checked' : ''} ${o.safeToStrip ? '' : 'disabled'} /></td>
                      <td class="of-prop-path">${esc(o.relativePath)}</td>
                      <td class="of-prop-path">${esc(o.pairedPackage || '未找到')}</td>
                      <td class="of-setting-sub">${esc(o.reason)}</td>
                    </tr>
                  `,
                    )
                    .join('')}
                </tbody>
              </table>
            </div>`
              : '<p class="of-setting-sub" style="margin-top:4px;">该分区未发现 .odex / .vdex / .art / .oat 文件。</p>'
          }
        </div>
      `
          : ''
      }

      <div class="md3-card-filled" style="margin-top:10px; padding:10px 12px;">
        <div style="font-weight:600; margin-bottom:6px;">5. 离线 GApps 注入 / 无损模块生成</div>
        <div class="of-super-controls">
          <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="semantic-pick-gapps">选择离线 GApps ZIP</button>
          <button type="button" class="md3-btn ${app.semanticGAppsMode === 'module' ? 'md3-btn-filled' : 'md3-btn-tonal'} md3-btn-sm" data-semantic-gapps-mode="module">无损模块 ZIP（推荐）</button>
          <button type="button" class="md3-btn ${app.semanticGAppsMode === 'inject' ? 'md3-btn-filled' : 'md3-btn-tonal'} md3-btn-sm" data-semantic-gapps-mode="inject">直接写入工作树</button>
          <button type="button" class="md3-btn md3-btn-filled md3-btn-sm" data-action="semantic-apply-gapps" ${app.semanticGAppsZip && !gappsBusy && (app.semanticGAppsMode === 'module' || app.semanticWorkTree) ? '' : 'disabled'}>执行 GApps 部署</button>
        </div>
        <p class="of-setting-sub of-prop-path" style="margin-top:6px;">
          GApps 包：${esc(app.semanticGAppsZip || '未选择')} · 输出目录：${esc(outputRoot)}
        </p>
        ${app.semanticGAppsInfo ? `<p class="of-setting-sub" style="margin-top:4px;">已核对 ${app.semanticGAppsInfo.totalFiles} 个文件（APK ${app.semanticGAppsInfo.apkCount} · 权限配置 ${app.semanticGAppsInfo.permissionFiles} · Framework ${app.semanticGAppsInfo.frameworkFiles}）</p>` : ''}
        ${
          lastGApps
            ? `
          <div style="margin-top:6px;">
            <span class="of-setting-sub">最近 GApps 任务完成（${esc(lastGApps.result.mode)} · ${lastGApps.result.filesApplied} 文件）</span>
            <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" style="margin-left:8px;" data-result-dir="${esc(lastGApps.outputDir)}">打开产物目录</button>
            <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-result-dir="${esc(lastGApps.reportDir)}">打开报告</button>
          </div>`
            : ''
        }
      </div>

      <div class="md3-card-filled" style="margin-top:10px; padding:10px 12px;">
        <div style="font-weight:600; margin-bottom:6px;">6. 从 GIF / PNG 序列一键生成 STORE 开机动画 ZIP</div>
        <p class="of-setting-sub" style="margin:0 0 8px;">自动解码 GIF 或多张 PNG/JPG 并严格按 Android <code>zip.Store</code>（不压缩）封装 <code>desc.txt + part0/</code>，防止黑屏。</p>
        <div class="of-super-controls">
          <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="bootanim-pick-sources">选择 GIF 或多张 PNG/JPG (${(app.bootAnimSources ?? []).length})</button>
          <input type="number" min="1" max="120" class="md3-input" style="width:76px; height:32px;" data-bootanim-field="fps" value="${app.bootAnimFPS ?? 30}" title="帧率 FPS" />
          <span class="of-setting-sub">FPS</span>
          <label style="display:flex; align-items:center; gap:5px; font-size:12px;"><input type="checkbox" data-bootanim-field="loop" ${app.bootAnimLoop !== false ? 'checked' : ''} /> 无限循环</label>
          <button type="button" class="md3-btn md3-btn-filled md3-btn-sm" data-action="bootanim-build" ${(app.bootAnimSources ?? []).length > 0 ? '' : 'disabled'}>生成 STORE bootanimation.zip</button>
        </div>
        ${
          app.bootAnimResult
            ? `<div class="of-alert-info" style="margin-top:8px; display:flex; justify-content:space-between; align-items:center; flex-wrap:wrap; gap:8px;">
                <span>${esc(app.bootAnimResult.summary)}</span>
                <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-result-dir="${esc(app.bootAnimResult.outputDir)}">打开输出目录</button>
              </div>`
            : ''
        }
      </div>
    </div>`;
}

export function bindProjectsEditEvents(app: OmniForgeApp, root: HTMLElement): void {
  const getActiveWorkTree = (): string => app.getActiveEditWorkTree?.() ?? '';
  const getVerifiedDebloatScan = (): { effectiveDir: string; scan: DebloatScanResult } | null => {
    const effectiveDir = app.debloatWorkTree || getActiveWorkTree();
    const scanTask = app.state?.tasks.find((t) => t.id === app.debloatScanId && t.kind === 'debloat_scan');
    const scan = scanTask?.status === 'succeeded' ? (scanTask.resultData as DebloatScanResult) : undefined;
    if (!effectiveDir || !scan || scan.workTree !== effectiveDir) return null;
    return { effectiveDir, scan };
  };

  // Debloat Checklist actions
  root.querySelector<HTMLSelectElement>('[data-debloat-wt-select]')?.addEventListener('change', (ev) => {
    const val = (ev.currentTarget as HTMLSelectElement).value;
    if (!val || val === app.debloatWorkTree) return;
    app.debloatWorkTree = val;
    app.debloatScanId = '';
    app.debloatSelected.clear();
    app.debloatRemoveConfirmed = false;
    app.debloatLastChecklist = null;
    app.debloatDepsReport = null;
    app.render();
  });
  root.querySelectorAll<HTMLButtonElement>('[data-debloat-risk]').forEach((btn) => {
    btn.addEventListener('click', () => {
      app.debloatRiskFilter = btn.dataset.debloatRisk as 'all' | 'low' | 'unknown' | 'high';
      app.render();
    });
  });
  root.querySelector('[data-action="debloat-select-low-risk"]')?.addEventListener('click', () => {
    const verified = getVerifiedDebloatScan();
    if (!verified) return;
    for (const item of verified.scan.apps) {
      if (item.riskLevel === 'low') app.debloatSelected.add(item.relPath);
    }
    app.debloatRemoveConfirmed = false;
    app.render();
  });
  root.querySelector('[data-action="debloat-clear-sel"]')?.addEventListener('click', () => {
    app.debloatSelected.clear();
    app.debloatRemoveConfirmed = false;
    app.render();
  });
  root.querySelectorAll<HTMLButtonElement>('[data-debloat-scan]').forEach((btn) => {
    btn.addEventListener('click', async () => {
      let dir = btn.dataset.debloatScan ?? '';
      if (!dir) {
        const picked = await Backend.pickDirectoryDialog(
          '选择已解包分区目录进行预装应用扫描',
          app.state?.settings.paths.projectsDir ?? '',
        );
        if (picked.error) return app.showError(picked.error);
        if (!picked.data) return;
        dir = picked.data;
      }
      app.debloatWorkTree = dir;
      app.debloatSelected.clear();
      app.debloatRemoveConfirmed = false;
      app.debloatLastChecklist = null;
      app.debloatDepsReport = null;
      const res = await Backend.scanDebloatApps(dir);
      if (res.error) return app.showError(res.error);
      app.debloatScanId = res.data ?? '';
      app.render();
    });
  });
  root.querySelector<HTMLInputElement>('[data-debloat-filter]')?.addEventListener('input', (ev) => {
    if (app.imeComposing) return;
    const el = ev.currentTarget as HTMLInputElement;
    const start = el.selectionStart ?? el.value.length;
    const end = el.selectionEnd ?? el.value.length;
    app.debloatFilter = el.value;
    app.render();
    const inp = document.querySelector<HTMLInputElement>('[data-debloat-filter]');
    if (inp) {
      inp.focus();
      inp.setSelectionRange(start, end);
    }
  });
  root.querySelector<HTMLInputElement>('[data-debloat-select-all]')?.addEventListener('change', (ev) => {
    const checked = (ev.currentTarget as HTMLInputElement).checked;
    root.querySelectorAll<HTMLInputElement>('[data-debloat-item]').forEach((cb) => {
      const rel = cb.dataset.debloatItem!;
      if (checked) app.debloatSelected.add(rel);
      else app.debloatSelected.delete(rel);
    });
    app.debloatRemoveConfirmed = false;
    app.render();
  });
  root.querySelectorAll<HTMLInputElement>('[data-debloat-item]').forEach((cb) => {
    cb.addEventListener('change', () => {
      const rel = cb.dataset.debloatItem!;
      if (cb.checked) app.debloatSelected.add(rel);
      else app.debloatSelected.delete(rel);
      app.debloatRemoveConfirmed = false;
      app.render();
    });
  });
  root.querySelector<HTMLSelectElement>('[data-debloat-mode]')?.addEventListener('change', (ev) => {
    const val = (ev.currentTarget as HTMLSelectElement).value;
    if (val === 'module' || val === 'remove') {
      app.debloatMode = val;
      app.debloatRemoveConfirmed = false;
      app.render();
    }
  });
  root.querySelectorAll<HTMLButtonElement>('[data-debloat-mode-card]').forEach((btn) => {
    btn.addEventListener('click', () => {
      const val = btn.dataset.debloatModeCard;
      if (val === 'module' || val === 'remove') {
        app.debloatMode = val;
        app.debloatRemoveConfirmed = false;
        app.render();
      }
    });
  });
  root.querySelector<HTMLInputElement>('[data-action="debloat-confirm-remove"]')?.addEventListener('change', (ev) => {
    app.debloatRemoveConfirmed = (ev.currentTarget as HTMLInputElement).checked;
    app.render();
  });
  root.querySelector('[data-action="debloat-export-checklist"]')?.addEventListener('click', async () => {
    const verified = getVerifiedDebloatScan();
    if (!verified || !app.debloatSelected.size) return;
    const res = await Backend.exportDebloatChecklist(verified.effectiveDir, app.debloatMode, [...app.debloatSelected]);
    if (res.error) return app.showError(res.error);
    if (res.data) {
      app.debloatLastChecklist = res.data;
      app.showNotice(`已导出精简清单（${res.data.totalApps} 项）：${res.data.yamlPath}`);
    }
  });
  root.querySelector('[data-action="debloat-build-module"]')?.addEventListener('click', async () => {
    const verified = getVerifiedDebloatScan();
    if (!verified || !app.debloatSelected.size) return;
    const res = await Backend.buildDebloatModule(verified.effectiveDir, [...app.debloatSelected], app.unpackOutputRoot);
    if (res.error) app.showError(res.error);
  });
  root.querySelector('[data-action="debloat-apply-remove"]')?.addEventListener('click', async () => {
    const verified = getVerifiedDebloatScan();
    if (!verified || !app.debloatSelected.size || !app.debloatRemoveConfirmed) return;
    await app.busyOps.run('debloat:remove', async () => {
      app.debloatRemoveConfirmed = false;
      app.render();
      const res = await Backend.applyDebloatRemove(verified.effectiveDir, [...app.debloatSelected], true);
      if (res.error) app.showError(res.error);
    });
  });
  // C1: Pre-debloat reverse dependency check
  root.querySelector('[data-action="debloat-check-deps"]')?.addEventListener('click', async () => {
    const verified = getVerifiedDebloatScan();
    if (!verified || !app.debloatSelected.size) return;
    const res = await Backend.checkDebloatDependencies(verified.effectiveDir, [...app.debloatSelected]);
    if (res.error) return app.showError(res.error);
    app.debloatDepsReport = res.data ?? null;
    if (res.data) app.showNotice(res.data.summary);
    app.render();
  });
  root.querySelector('[data-action="debloat-clear-deps"]')?.addEventListener('click', () => {
    app.debloatDepsReport = null;
    app.render();
  });
  // A3: One-click slim & repack
  root.querySelector('[data-action="debloat-slim-repack"]')?.addEventListener('click', async () => {
    const verified = getVerifiedDebloatScan();
    if (!verified || !app.debloatSelected.size || !app.debloatRemoveConfirmed) return;
    await app.busyOps.run('debloat:remove', async () => {
      app.debloatRemoveConfirmed = false;
      app.render();
      const res = await Backend.runWorkTreeSlimAndRepack(verified.effectiveDir, [...app.debloatSelected]);
      if (res.error) app.showError(res.error);
      else app.showNotice('已提交纯瘦身并原格式回打包任务，完成后可在分区工作台查看成品。');
    });
  });
  // C3: Boot animation builder events
  root.querySelector('[data-action="bootanim-pick-sources"]')?.addEventListener('click', async () => {
    const picked = await Backend.pickBootAnimSources();
    if (picked.error) return app.showError(picked.error);
    if (picked.data?.length) {
      app.bootAnimSources = picked.data;
      app.render();
    }
  });
  root.querySelectorAll<HTMLInputElement>('[data-bootanim-field]').forEach((el) => {
    el.addEventListener('change', () => {
      if (el.dataset.bootanimField === 'fps') app.bootAnimFPS = Math.max(1, Math.min(120, Number(el.value) || 30));
      else if (el.dataset.bootanimField === 'loop') app.bootAnimLoop = el.checked;
    });
  });
  root.querySelector('[data-action="bootanim-build"]')?.addEventListener('click', async () => {
    if (!app.bootAnimSources.length) return;
    const outDir = app.unpackOutputRoot || app.state?.settings.paths.projectsDir || '';
    const res = await Backend.buildBootAnimationZIP({
      sourcePaths: app.bootAnimSources,
      fps: app.bootAnimFPS || 30,
      loopForever: app.bootAnimLoop,
      outputDir: outDir,
    });
    if (res.error) return app.showError(res.error);
    if (res.data) {
      app.bootAnimResult = res.data;
      app.showNotice(res.data.summary);
      app.render();
    }
  });
  root.querySelector<HTMLSelectElement>('[data-debloat-preset-select]')?.addEventListener('change', (ev) => {
    app.selectedDebloatPresetId = (ev.currentTarget as HTMLSelectElement).value;
    app.render();
  });
  root.querySelector<HTMLInputElement>('[data-debloat-preset-name]')?.addEventListener('input', (ev) => {
    app.debloatPresetNameDraft = (ev.currentTarget as HTMLInputElement).value;
  });
  root.querySelector('[data-action="debloat-apply-preset"]')?.addEventListener('click', () => {
    const presets = app.debloatPresets ?? [];
    const targetId =
      app.selectedDebloatPresetId && presets.some((p) => p.id === app.selectedDebloatPresetId)
        ? app.selectedDebloatPresetId
        : (presets[0]?.id ?? '');
    const preset = presets.find((p) => p.id === targetId);
    const verified = getVerifiedDebloatScan();
    if (!preset || !verified) return;
    const normRel = (s: string) => s.trim().replace(/\\/g, '/').replace(/^\/+/, '').toLowerCase();
    const normMount = (s: string) => s.trim().replace(/\\/g, '/').replace(/\/+$/, '').toLowerCase();
    const pkgSet = new Set((preset.packages ?? []).map((s) => s.trim().toLowerCase()).filter(Boolean));
    const relSet = new Set((preset.relPaths ?? []).map(normRel).filter(Boolean));
    const repSet = new Set((preset.replacePaths ?? []).map(normMount).filter(Boolean));
    let matched = 0;
    for (const item of verified.scan.apps) {
      const hit =
        (item.packageName && pkgSet.has(item.packageName.trim().toLowerCase())) ||
        relSet.has(normRel(item.relPath)) ||
        (item.systemMountPath && repSet.has(normMount(item.systemMountPath)));
      if (hit) {
        app.debloatSelected.add(item.relPath);
        matched++;
      }
    }
    if (preset.mode === 'module' || preset.mode === 'remove') {
      app.debloatMode = preset.mode;
    }
    app.debloatRemoveConfirmed = false;
    app.showNotice(`已套用方案「${preset.name}」：匹配勾选 ${matched} / ${verified.scan.apps.length} 项`);
  });
  root.querySelector('[data-action="debloat-import-preset"]')?.addEventListener('click', async () => {
    const res = await Backend.importDebloatPresetDialog();
    if (res.error) return app.showError(res.error);
    if (!res.data) return;
    app.selectedDebloatPresetId = res.data.id;
    await app.reloadDebloatPresets(false);
    app.showNotice(`已导入精简方案「${res.data.name}」`);
  });
  root.querySelector('[data-action="debloat-export-preset"]')?.addEventListener('click', async () => {
    const presets = app.debloatPresets ?? [];
    const targetId =
      app.selectedDebloatPresetId && presets.some((p) => p.id === app.selectedDebloatPresetId)
        ? app.selectedDebloatPresetId
        : (presets[0]?.id ?? '');
    if (!targetId) return;
    const res = await Backend.exportDebloatPresetDialog(targetId);
    if (res.error) return app.showError(res.error);
    if (res.data) app.showNotice(`方案已导出至：${res.data}`);
  });
  root.querySelector('[data-action="debloat-delete-preset"]')?.addEventListener('click', async () => {
    const presets = app.debloatPresets ?? [];
    const targetId =
      app.selectedDebloatPresetId && presets.some((p) => p.id === app.selectedDebloatPresetId)
        ? app.selectedDebloatPresetId
        : (presets[0]?.id ?? '');
    if (!targetId) return;
    const res = await Backend.deleteDebloatPreset(targetId);
    if (res.error) return app.showError(res.error);
    app.selectedDebloatPresetId = '';
    await app.reloadDebloatPresets(false);
    app.showNotice('已删除自定义精简方案。');
  });
  root.querySelector('[data-action="debloat-save-preset"]')?.addEventListener('click', async () => {
    const verified = getVerifiedDebloatScan();
    if (!verified || !app.debloatSelected.size) return;
    const pickedApps = verified.scan.apps.filter((a) => app.debloatSelected.has(a.relPath));
    if (!pickedApps.length) return;
    const name =
      (app.debloatPresetNameDraft ?? '').trim() ||
      `精简方案 (${verified.scan.partition || 'partition'} · ${pickedApps.length}项)`;
    const packages = Array.from(new Set(pickedApps.map((a) => a.packageName?.trim() || '').filter(Boolean)));
    const relPaths = Array.from(new Set(pickedApps.map((a) => a.relPath).filter(Boolean)));
    const replacePaths = Array.from(new Set(pickedApps.map((a) => a.systemMountPath?.trim() || '').filter(Boolean)));
    const res = await Backend.saveDebloatPreset({
      id: '',
      name,
      mode: app.debloatMode,
      packages,
      relPaths,
      replacePaths,
      updatedAt: '',
    });
    if (res.error) return app.showError(res.error);
    if (res.data) {
      app.debloatPresetNameDraft = '';
      app.selectedDebloatPresetId = res.data.id;
      await app.reloadDebloatPresets(false);
      app.showNotice(`已保存精简方案「${res.data.name}」（${pickedApps.length} 项）`);
    }
  });

  // Modification Recipe Save & Replay actions (Batch 63)
  root.querySelector('[data-action="recipe-refresh"]')?.addEventListener('click', () => {
    void app.reloadRecipes();
  });
  root.querySelector('[data-action="recipe-import"]')?.addEventListener('click', async () => {
    const res = await Backend.importRecipeDialog();
    if (res.error) return app.showError(res.error);
    if (res.data) {
      app.recipeCompat = null;
      app.recipeConfirmRemove = false;
      await app.reloadRecipes(res.data.id);
      app.showNotice(`已导入修改配方：${res.data.document.meta.name}`);
    }
  });
  root.querySelectorAll<HTMLInputElement>('[data-recipe-field]').forEach((inp) => {
    const field = inp.dataset.recipeField!;
    if (inp.type === 'checkbox') {
      inp.addEventListener('change', () => {
        if (field === 'propDelete') {
          app.recipeDraftPropDelete = inp.checked;
          if (inp.checked) app.recipeDraftPropVal = '';
          app.render();
        } else if (field === 'includeDebloat') {
          app.recipeIncludeDebloat = inp.checked;
          app.render();
        }
      });
    } else {
      inp.addEventListener('input', () => {
        if (field === 'name') app.recipeDraftName = inp.value;
        else if (field === 'desc') app.recipeDraftDesc = inp.value;
        else if (field === 'propFile') app.recipeDraftPropFile = inp.value;
        else if (field === 'propKey') app.recipeDraftPropKey = inp.value;
        else if (field === 'propVal') app.recipeDraftPropVal = inp.value;
        const saveBtn = root.querySelector<HTMLButtonElement>('[data-action="recipe-capture"]');
        if (saveBtn) {
          const src = app.recipeDraftWorkTree || getActiveWorkTree();
          const hasActions =
            app.recipeDraftPropRules.length > 0 || (app.recipeIncludeDebloat && app.debloatSelected.size > 0);
          saveBtn.disabled = !(src && app.recipeDraftName.trim() && hasActions);
        }
      });
    }
  });
  root.querySelector<HTMLSelectElement>('[data-recipe-source-select]')?.addEventListener('change', (ev) => {
    app.recipeDraftWorkTree = (ev.currentTarget as HTMLSelectElement).value;
    app.render();
  });
  root.querySelector('[data-action="recipe-import-from-prop"]')?.addEventListener('click', () => {
    const snap = app.propEditor.getSnapshotPropRules();
    if (!snap || snap.rules.length === 0) {
      app.showNotice('当前 Prop 编辑器尚未保存任何修改记录，可先切至顶部「Prop 联动编辑」修改并保存属性后再导入。');
      return;
    }
    if (!app.recipeDraftWorkTree) app.recipeDraftWorkTree = snap.workTree;
    let added = 0;
    for (const rule of snap.rules) {
      const exists = app.recipeDraftPropRules.some((r) => r.file === rule.file && r.key === rule.key);
      if (!exists) {
        app.recipeDraftPropRules.push(rule);
        added++;
      }
    }
    app.showNotice(`已从 Prop 编辑器导入 ${added} 条属性规则。`);
    app.render();
  });
  root.querySelector('[data-action="recipe-pick-source"]')?.addEventListener('click', async () => {
    const picked = await Backend.pickDirectoryDialog(
      '选择要捕获配方的已解包分区目录',
      app.state?.settings.paths.projectsDir ?? '',
    );
    if (picked.error) return app.showError(picked.error);
    if (!picked.data) return;
    app.recipeDraftWorkTree = picked.data;
    app.render();
  });
  root.querySelector('[data-action="recipe-use-recent-source"]')?.addEventListener('click', () => {
    app.recipeDraftWorkTree = '';
    app.render();
  });
  root.querySelector('[data-action="recipe-add-prop"]')?.addEventListener('click', () => {
    const file = app.recipeDraftPropFile.trim();
    const key = app.recipeDraftPropKey.trim();
    if (!file || !key) {
      app.showError({ code: 'OF-1005', userMessage: '请填写属性文件相对路径与属性键名。' });
      return;
    }
    app.recipeDraftPropRules.push({
      file,
      key,
      value: app.recipeDraftPropDelete ? '' : app.recipeDraftPropVal,
      delete: app.recipeDraftPropDelete,
    });
    app.recipeDraftPropKey = '';
    app.recipeDraftPropVal = '';
    app.recipeDraftPropDelete = false;
    app.render();
  });
  root.querySelectorAll<HTMLButtonElement>('[data-recipe-remove-prop]').forEach((btn) => {
    btn.addEventListener('click', () => {
      const idx = Number(btn.dataset.recipeRemoveProp);
      if (idx >= 0 && idx < app.recipeDraftPropRules.length) {
        app.recipeDraftPropRules.splice(idx, 1);
        app.render();
      }
    });
  });
  root.querySelector('[data-action="recipe-capture"]')?.addEventListener('click', async () => {
    const workTree = app.recipeDraftWorkTree || getActiveWorkTree();
    if (!workTree || !app.recipeDraftName.trim()) return;
    const debloatPaths = app.recipeIncludeDebloat ? [...app.debloatSelected] : [];
    const res = await Backend.captureProjectRecipe({
      workTree,
      name: app.recipeDraftName.trim(),
      description: app.recipeDraftDesc.trim(),
      propEdits: [...app.recipeDraftPropRules],
      debloatMode: app.debloatMode,
      debloatPaths,
    });
    if (res.error) return app.showError(res.error);
    if (res.data) {
      app.recipeDraftName = '';
      app.recipeDraftDesc = '';
      app.recipeDraftPropRules = [];
      app.recipeCompat = null;
      app.recipeConfirmRemove = false;
      await app.reloadRecipes(res.data.id);
      app.showNotice(
        `修改配方「${res.data.document.meta.name}」已保存${res.data.projectMirrorPath ? '并镜像至工程 recipes/ 目录' : ''}。`,
      );
    }
  });
  root.querySelectorAll<HTMLButtonElement>('[data-recipe-select]').forEach((btn) => {
    btn.addEventListener('click', () => {
      app.selectedRecipeId = btn.dataset.recipeSelect!;
      app.recipeCompat = null;
      app.recipeConfirmRemove = false;
      app.deletingRecipeId = '';
      app.render();
    });
  });
  root.querySelectorAll<HTMLButtonElement>('[data-recipe-export]').forEach((btn) => {
    btn.addEventListener('click', async () => {
      const res = await Backend.exportRecipeDialog(btn.dataset.recipeExport!);
      if (res.error) return app.showError(res.error);
      if (res.data) app.showNotice(`配方已导出至：${res.data}`);
    });
  });
  root.querySelectorAll<HTMLButtonElement>('[data-recipe-delete]').forEach((btn) => {
    btn.addEventListener('click', () => {
      app.deletingRecipeId = btn.dataset.recipeDelete!;
      app.render();
    });
  });
  root.querySelector('[data-recipe-delete-cancel]')?.addEventListener('click', () => {
    app.deletingRecipeId = '';
    app.render();
  });
  root.querySelectorAll<HTMLButtonElement>('[data-recipe-delete-confirm]').forEach((btn) => {
    btn.addEventListener('click', async () => {
      const id = btn.dataset.recipeDeleteConfirm!;
      app.deletingRecipeId = '';
      const res = await Backend.deleteRecipe(id);
      if (res.error) return app.showError(res.error);
      if (app.selectedRecipeId === id) {
        app.selectedRecipeId = '';
        app.recipeCompat = null;
        app.recipeConfirmRemove = false;
      }
      await app.reloadRecipes();
      app.showNotice('修改配方已删除。');
    });
  });
  root.querySelector<HTMLSelectElement>('[data-recipe-target-select]')?.addEventListener('change', (ev) => {
    app.recipeConfirmRemove = false;
    app.recipeReplayTarget = (ev.currentTarget as HTMLSelectElement).value;
    app.recipeCompat = null;
    app.render();
  });
  root.querySelector('[data-action="recipe-pick-target"]')?.addEventListener('click', async () => {
    const picked = await Backend.pickDirectoryDialog(
      '选择要重放配方的目标解包目录',
      app.state?.settings.paths.projectsDir ?? '',
    );
    if (picked.error) return app.showError(picked.error);
    if (!picked.data) return;
    app.recipeConfirmRemove = false;
    app.recipeReplayTarget = picked.data;
    app.recipeCompat = null;
    app.render();
  });
  root.querySelector('[data-action="recipe-use-recent-target"]')?.addEventListener('click', () => {
    app.recipeConfirmRemove = false;
    app.recipeReplayTarget = '';
    app.recipeCompat = null;
    app.render();
  });
  root.querySelector<HTMLInputElement>('[data-action="recipe-confirm-remove"]')?.addEventListener('change', (ev) => {
    app.recipeConfirmRemove = (ev.currentTarget as HTMLInputElement).checked;
    app.render();
  });
  root.querySelector('[data-action="recipe-check-compat"]')?.addEventListener('click', async () => {
    const target = app.recipeReplayTarget || getActiveWorkTree();
    if (!app.selectedRecipeId || !target) return;
    const res = await Backend.checkRecipeCompatibility(app.selectedRecipeId, target);
    if (res.error) return app.showError(res.error);
    if (res.data) {
      app.recipeCompat = res.data;
      app.render();
    }
  });
  root.querySelector('[data-action="recipe-replay"]')?.addEventListener('click', async () => {
    const target = app.recipeReplayTarget || getActiveWorkTree();
    if (!app.selectedRecipeId || !target) return;
    const res = await Backend.replayRecipe(app.selectedRecipeId, target, app.unpackOutputRoot, app.recipeConfirmRemove);
    if (res.error) return app.showError(res.error);
    app.recipeConfirmRemove = false;
    app.render();
  });

  // Batch Replay actions (Batch 65)
  root.querySelector('[data-action="batch-refresh-worktrees"]')?.addEventListener('click', () => {
    void app.reloadPartitionWorkTrees(true);
  });
  root.querySelector('[data-action="batch-add-worktree"]')?.addEventListener('click', async () => {
    const picked = await Backend.pickDirectoryDialog(
      '添加要批量应用配方的解包分区目录',
      app.state?.settings.paths.projectsDir ?? '',
    );
    if (picked.error) return app.showError(picked.error);
    if (!picked.data) return;
    const dir = picked.data;
    if (!app.partitionWorkTrees.some((w) => w.workTree === dir) && !app.batchExtraTargets.includes(dir)) {
      app.batchExtraTargets.push(dir);
    }
    app.batchRemoveScope = '';
    app.batchReplayTargets.add(dir);
    app.render();
  });
  root.querySelector('[data-action="batch-clear-targets"]')?.addEventListener('click', () => {
    app.batchRemoveScope = '';
    app.batchReplayTargets.clear();
    app.batchExtraTargets = [];
    app.render();
  });
  root.querySelectorAll<HTMLInputElement>('[data-batch-target]').forEach((cb) => {
    cb.addEventListener('change', () => {
      const wt = cb.dataset.batchTarget!;
      app.batchRemoveScope = '';
      if (cb.checked) app.batchReplayTargets.add(wt);
      else app.batchReplayTargets.delete(wt);
      app.render();
    });
  });
  root.querySelector<HTMLInputElement>('[data-action="batch-confirm-remove"]')?.addEventListener('change', (ev) => {
    app.batchRemoveScope = (ev.currentTarget as HTMLInputElement).checked ? batchScope(app) : '';
    app.render();
  });
  root.querySelector('[data-action="batch-replay-run"]')?.addEventListener('click', async () => {
    if (!app.selectedRecipeId || app.batchReplayTargets.size === 0) return;
    const scope = batchScope(app);
    const confirmed = !!scope && scope === app.batchRemoveScope;
    if (scope && !confirmed) return;
    app.batchRemoveScope = '';
    const res = await Backend.replayRecipeBatch(
      app.selectedRecipeId,
      [...app.batchReplayTargets],
      app.unpackOutputRoot,
      confirmed,
    );
    if (res.error) return app.showError(res.error);
    app.recipeConfirmRemove = false;
    app.render();
  });

  // Semantic Edit Suite & Resource Preview actions
  root.querySelector<HTMLSelectElement>('[data-semantic-wt-select]')?.addEventListener('change', (ev) => {
    const val = (ev.currentTarget as HTMLSelectElement).value;
    if (!val) return;
    app.semanticWorkTree = val;
    app.semanticScan = null;
    app.semanticOdexSelected.clear();
    app.render();
  });
  root.querySelectorAll<HTMLButtonElement>('[data-semantic-replace-image]').forEach((btn) => {
    btn.addEventListener('click', async () => {
      const targetRel = btn.dataset.semanticReplaceImage!;
      const picked = await Backend.pickSemanticFile('image');
      if (picked.error) return app.showError(picked.error);
      if (!picked.data) return;
      const res = await Backend.replaceWorkTreeImage(app.semanticWorkTree, targetRel, picked.data);
      if (res.error) return app.showError(res.error);
      app.semanticNotice = `已替换图片 ${targetRel}（${res.data?.fontFormat} · 新 SHA-256 ${res.data?.newSha256.slice(0, 12)}…）`;
      const rescanned = await Backend.scanWorkTreeResources(app.semanticWorkTree);
      if (rescanned.ok && rescanned.data) app.semanticScan = rescanned.data;
      app.render();
    });
  });
  root.querySelector('[data-action="semantic-select-safe-odex"]')?.addEventListener('click', () => {
    if (!app.semanticScan) return;
    for (const o of app.semanticScan.odexArtifacts) {
      if (o.safeToStrip) app.semanticOdexSelected.add(o.relativePath);
    }
    app.render();
  });
  root.querySelector('[data-action="semantic-clear-odex"]')?.addEventListener('click', () => {
    app.semanticOdexSelected.clear();
    app.render();
  });
  root.querySelector('[data-action="semantic-pick-tree"]')?.addEventListener('click', async () => {
    const picked = await Backend.pickDirectoryDialog(
      '选择已解包分区目录（用于资源预览/开机动画/字体/GApps/Odex）',
      app.state?.settings.paths.projectsDir ?? '',
    );
    if (picked.error) return app.showError(picked.error);
    if (picked.data) {
      app.semanticWorkTree = picked.data;
      app.semanticScan = null;
      app.semanticOdexSelected.clear();
      app.render();
    }
  });
  root.querySelector('[data-action="semantic-scan"]')?.addEventListener('click', async () => {
    const targetTree = app.semanticWorkTree;
    if (!targetTree) return;
    const res = await Backend.scanWorkTreeResources(targetTree);
    if (app.semanticWorkTree !== targetTree) return;
    if (res.error) return app.showError(res.error);
    app.semanticScan = res.data ?? null;
    app.semanticOdexSelected.clear();
    app.semanticNotice = `扫描完成：开机动画 ${app.semanticScan?.bootAnimations.length ?? 0} · 图片 ${app.semanticScan?.totalImages ?? 0} · 字体 ${app.semanticScan?.fonts.length ?? 0} · Odex ${app.semanticScan?.odexArtifacts.length ?? 0}`;
    app.render();
  });
  root.querySelector<HTMLInputElement>('[data-semantic-store]')?.addEventListener('change', (ev) => {
    app.semanticBootAnimStoreOnly = (ev.target as HTMLInputElement).checked;
  });
  root.querySelectorAll<HTMLButtonElement>('[data-semantic-replace-bootanim]').forEach((btn) => {
    btn.addEventListener('click', async () => {
      const targetTree = app.semanticWorkTree;
      const targetRel = btn.dataset.semanticReplaceBootanim!;
      const picked = await Backend.pickSemanticFile('bootanim');
      if (picked.error) return app.showError(picked.error);
      if (!picked.data || !targetTree) return;
      const res = await Backend.replaceWorkTreeBootAnimation(
        targetTree,
        targetRel,
        picked.data,
        app.semanticBootAnimStoreOnly,
      );
      if (res.error) return app.showError(res.error);
      if (app.semanticWorkTree !== targetTree) return;
      app.semanticNotice = `已替换开机动画 ${targetRel}（新 SHA-256 ${res.data?.newSha256.slice(0, 12)}…${res.data?.repackedStore ? ' · 已自动重压为 STORE' : ''}）`;
      const rescanned = await Backend.scanWorkTreeResources(targetTree);
      if (app.semanticWorkTree === targetTree && rescanned.ok && rescanned.data) app.semanticScan = rescanned.data;
      app.render();
    });
  });
  root.querySelectorAll<HTMLButtonElement>('[data-semantic-replace-font]').forEach((btn) => {
    btn.addEventListener('click', async () => {
      const targetTree = app.semanticWorkTree;
      const targetRel = btn.dataset.semanticReplaceFont!;
      const picked = await Backend.pickSemanticFile('font');
      if (picked.error) return app.showError(picked.error);
      if (!picked.data || !targetTree) return;
      const res = await Backend.replaceWorkTreeFont(targetTree, targetRel, picked.data);
      if (res.error) return app.showError(res.error);
      if (app.semanticWorkTree !== targetTree) return;
      app.semanticNotice = `已替换字体 ${targetRel}（${res.data?.fontFormat} · 新 SHA-256 ${res.data?.newSha256.slice(0, 12)}…）`;
      const rescanned = await Backend.scanWorkTreeResources(targetTree);
      if (app.semanticWorkTree === targetTree && rescanned.ok && rescanned.data) app.semanticScan = rescanned.data;
      app.render();
    });
  });
  root.querySelectorAll<HTMLInputElement>('[data-semantic-odex]').forEach((cb) => {
    cb.addEventListener('change', () => {
      const rel = cb.dataset.semanticOdex!;
      if (cb.checked) app.semanticOdexSelected.add(rel);
      else app.semanticOdexSelected.delete(rel);
      app.render();
    });
  });
  root.querySelector('[data-action="semantic-strip-odex"]')?.addEventListener('click', async () => {
    const targetTree = app.semanticWorkTree;
    if (!targetTree || app.semanticOdexSelected.size === 0) return;
    const selected = Array.from(app.semanticOdexSelected);
    await app.busyOps.run('semantic:strip-odex', async () => {
      const res = await Backend.stripRedundantOdex(targetTree, selected);
      if (res.error) return app.showError(res.error);
      if (app.semanticWorkTree !== targetTree) return;
      app.semanticNotice = `已安全清理 ${res.data?.removedPaths.length ?? 0} 项冗余 Odex（释放 ${formatBytes(res.data?.freedBytes ?? 0)}）`;
      app.semanticOdexSelected.clear();
      const rescanned = await Backend.scanWorkTreeResources(targetTree);
      if (app.semanticWorkTree === targetTree && rescanned.ok && rescanned.data) app.semanticScan = rescanned.data;
      app.render();
    });
  });
  root.querySelector('[data-action="semantic-pick-gapps"]')?.addEventListener('click', async () => {
    const picked = await Backend.pickSemanticFile('gapps');
    if (picked.error) return app.showError(picked.error);
    if (!picked.data) return;
    app.semanticGAppsZip = picked.data;
    const insp = await Backend.inspectGAppsPackage(picked.data);
    if (insp.error) {
      app.semanticGAppsInfo = null;
      app.showError(insp.error);
    } else {
      app.semanticGAppsInfo = insp.data ?? null;
    }
    app.render();
  });
  root.querySelectorAll<HTMLButtonElement>('[data-semantic-gapps-mode]').forEach((btn) => {
    btn.addEventListener('click', () => {
      const m = btn.dataset.semanticGappsMode;
      if (m === 'module' || m === 'inject') {
        app.semanticGAppsMode = m;
        app.render();
      }
    });
  });
  root.querySelector('[data-action="semantic-apply-gapps"]')?.addEventListener('click', async () => {
    if (!app.semanticGAppsZip) return;
    const res = await Backend.applyGAppsPackage(
      app.semanticWorkTree,
      app.semanticGAppsZip,
      app.semanticGAppsMode,
      app.unpackOutputRoot || app.state?.settings.paths.projectsDir || '',
    );
    if (res.error) app.showError(res.error);
    else app.showNotice(`已提交离线 GApps 任务（${app.semanticGAppsMode}）`);
  });

  // Root Injection actions (Batch 71)
  root.querySelectorAll<HTMLButtonElement>('[data-root-provider]').forEach((btn) => {
    btn.addEventListener('click', () => {
      const p = btn.dataset.rootProvider;
      if (p === 'magisk' || p === 'kernelsu' || p === 'apatch') {
        app.rootProvider = p;
        app.render();
      }
    });
  });
  root.querySelector('[data-action="root-pick-boot"]')?.addEventListener('click', async () => {
    const picked = await Backend.pickBootImageFile();
    if (picked.error) return app.showError(picked.error);
    if (picked.data) {
      app.rootBootPath = picked.data;
      const insp = await Backend.inspectBootImage(picked.data);
      if (insp.error) {
        app.rootBootInfo = null;
        app.showError(insp.error);
      } else {
        app.rootBootInfo = insp.data ?? null;
      }
      app.render();
    }
  });
  root.querySelector('[data-action="root-pick-payload"]')?.addEventListener('click', async () => {
    const picked = await Backend.pickRootPayloadFile('');
    if (picked.error) return app.showError(picked.error);
    if (picked.data) {
      app.rootPayloadPath = picked.data;
      app.render();
    }
  });
  root.querySelector('[data-action="root-pick-lkm"]')?.addEventListener('click', async () => {
    const picked = await Backend.pickRootPayloadFile('选择 KernelSU LKM 内核模块 (kernelsu.ko)');
    if (picked.error) return app.showError(picked.error);
    if (picked.data) {
      app.rootAuxLKMPath = picked.data;
      app.render();
    }
  });
  root.querySelector('[data-action="root-pick-kptools"]')?.addEventListener('click', async () => {
    const picked = await Backend.pickRootPayloadFile('选择 APatch kptools.exe');
    if (picked.error) return app.showError(picked.error);
    if (picked.data) {
      app.rootKPToolsPath = picked.data;
      app.render();
    }
  });
  root.querySelectorAll<HTMLInputElement>('[data-root-flag]').forEach((cb) => {
    cb.addEventListener('change', () => {
      const flag = cb.dataset.rootFlag;
      if (flag === 'keepVerity') app.rootKeepVerity = cb.checked;
      else if (flag === 'keepForceEncrypt') app.rootKeepForceEncrypt = cb.checked;
      else if (flag === 'patchVbmetaFlag') app.rootPatchVBMeta = cb.checked;
      else if (flag === 'recoveryMode') app.rootRecoveryMode = cb.checked;
      else if (flag === 'preserveSize') app.rootPreserveSize = cb.checked;
    });
  });
  root.querySelectorAll<HTMLInputElement>('[data-root-field]').forEach((inp) => {
    inp.addEventListener('input', () => {
      if (inp.dataset.rootField === 'superKey') {
        app.rootSuperKey = inp.value;
        const btn = root.querySelector<HTMLButtonElement>('[data-action="root-run"]');
        const rootBusy = (app.state?.tasks ?? []).some(
          (t) => t.kind === 'root_inject' && (t.status === 'queued' || t.status === 'running'),
        );
        if (btn)
          btn.disabled =
            rootBusy || !(app.rootBootPath && app.rootPayloadPath && (!app.rootKPToolsPath || app.rootSuperKey.trim()));
      }
    });
  });
  root.querySelector('[data-action="root-run"]')?.addEventListener('click', async () => {
    if (!app.rootBootPath || !app.rootPayloadPath) return;
    const res = await Backend.runRootInjection({
      provider: app.rootProvider,
      inputImagePath: app.rootBootPath,
      payloadPath: app.rootPayloadPath,
      auxLkmPath: app.rootProvider === 'kernelsu' ? app.rootAuxLKMPath : '',
      kpToolsPath: app.rootProvider === 'apatch' ? app.rootKPToolsPath : '',
      superKey: app.rootProvider === 'apatch' ? app.rootSuperKey : '',
      outputRoot: app.unpackOutputRoot || app.state?.settings.paths.projectsDir || '',
      keepVerity: app.rootKeepVerity,
      keepForceEncrypt: app.rootKeepForceEncrypt,
      patchVbmetaFlag: app.rootPatchVBMeta,
      recoveryMode: app.rootRecoveryMode,
      preserveSize: app.rootPreserveSize,
    });
    if (res.error) app.showError(res.error);
    else app.showNotice(`已提交 ${app.rootProvider} 离线 Root 注入任务`);
  });

  // Universal Systemless Module ZIP actions
  root.querySelector<HTMLSelectElement>('[data-sysmod-wt-select]')?.addEventListener('change', (ev) => {
    const val = (ev.currentTarget as HTMLSelectElement).value;
    if (!val) return;
    app.sysModWorkTree = val;
    app.sysModDiff = null;
    app.sysModSelectedFiles?.clear();
    app.sysModSelectedProps?.clear();
    app.render();
  });
  root.querySelector('[data-action="sysmod-pick-wt"]')?.addEventListener('click', async () => {
    const picked = await Backend.pickDirectoryDialog(
      '选择已解包分区目录以扫描模块改动',
      app.state?.settings.paths.projectsDir ?? '',
    );
    if (picked.error) return app.showError(picked.error);
    if (!picked.data) return;
    app.sysModWorkTree = picked.data;
    app.sysModDiff = null;
    app.sysModSelectedFiles?.clear();
    app.sysModSelectedProps?.clear();
    app.render();
  });
  root.querySelector('[data-action="sysmod-scan"]')?.addEventListener('click', async () => {
    const wt = app.sysModWorkTree || getActiveWorkTree();
    if (!wt) return;
    const res = await Backend.diffWorkTreeForModule(wt);
    if (res.error) return app.showError(res.error);
    if (res.data) {
      app.sysModWorkTree = wt;
      app.sysModDiff = res.data;
      app.sysModSelectedFiles = new Set((res.data.entries ?? []).map((e) => e.relPath));
      app.sysModSelectedProps = new Set([
        ...(res.data.propChanges ?? []).map((p) => p.key),
        ...(app.sysModCustomProps ?? []).map((p) => p.key),
      ]);
      app.showNotice(
        `差异扫描完成：新增 ${res.data.addedCount}、修改 ${res.data.modifiedCount}、Prop 变动 ${res.data.propChanges?.length ?? 0}`,
      );
      app.render();
    }
  });
  root.querySelector('[data-action="sysmod-files-all"]')?.addEventListener('click', () => {
    app.sysModSelectedFiles = new Set((app.sysModDiff?.entries ?? []).map((e) => e.relPath));
    app.render();
  });
  root.querySelector('[data-action="sysmod-files-none"]')?.addEventListener('click', () => {
    app.sysModSelectedFiles?.clear();
    app.render();
  });
  root.querySelectorAll<HTMLInputElement>('[data-sysmod-file]').forEach((cb) => {
    cb.addEventListener('change', () => {
      const rel = cb.dataset.sysmodFile!;
      if (cb.checked) app.sysModSelectedFiles.add(rel);
      else app.sysModSelectedFiles.delete(rel);
      app.render();
    });
  });
  root.querySelectorAll<HTMLInputElement>('[data-sysmod-prop]').forEach((cb) => {
    cb.addEventListener('change', () => {
      const key = cb.dataset.sysmodProp!;
      if (cb.checked) app.sysModSelectedProps.add(key);
      else app.sysModSelectedProps.delete(key);
      app.render();
    });
  });
  root.querySelector('[data-action="sysmod-add-prop"]')?.addEventListener('click', () => {
    const key = (app.sysModNewPropKey || '').trim();
    if (!key) {
      app.showNotice('请先输入要添加的 Prop 键名。');
      return;
    }
    app.sysModCustomProps = (app.sysModCustomProps ?? []).filter((p) => p.key !== key);
    app.sysModCustomProps.push({ key, value: app.sysModNewPropVal ?? '', sourceFile: '自定义' });
    app.sysModSelectedProps.add(key);
    app.sysModNewPropKey = '';
    app.sysModNewPropVal = '';
    app.render();
  });
  root.querySelector('[data-action="sysmod-import-debloat"]')?.addEventListener('click', () => {
    const verified = getVerifiedDebloatScan();
    if (!verified) {
      app.showNotice('请先在「预装应用精简」扫描当前分区并勾选应用，再导入无损 REPLACE 路径。');
      return;
    }
    const paths = verified.scan.apps
      .filter((a) => app.debloatSelected.has(a.relPath))
      .map((a) => a.systemMountPath?.trim() || '')
      .filter((p) => p.startsWith('/'));
    if (!paths.length) {
      app.showNotice('当前精简清单暂无已勾选的有效挂载路径可导入。');
      return;
    }
    const existing = (app.sysModReplaceText || '')
      .split(/\r?\n/)
      .map((s) => s.trim())
      .filter(Boolean);
    const merged = Array.from(new Set([...existing, ...paths]));
    app.sysModReplaceText = merged.join('\n');
    app.showNotice(`已导入 ${paths.length} 条无损精简 REPLACE 路径。`);
    app.render();
  });
  root.querySelectorAll<HTMLInputElement | HTMLTextAreaElement>('[data-sysmod-field]').forEach((el) => {
    el.addEventListener('input', () => {
      const f = el.dataset.sysmodField!;
      if (f === 'moduleId') app.sysModId = el.value;
      else if (f === 'moduleName') app.sysModName = el.value;
      else if (f === 'version') app.sysModVersion = el.value;
      else if (f === 'versionCode') app.sysModVersionCode = Math.max(1, Number(el.value) || 1);
      else if (f === 'author') app.sysModAuthor = el.value;
      else if (f === 'description') app.sysModDesc = el.value;
      else if (f === 'newPropKey') app.sysModNewPropKey = el.value;
      else if (f === 'newPropVal') app.sysModNewPropVal = el.value;
      else if (f === 'replaceText') {
        app.sysModReplaceText = el.value;
        app.sysModTreePreview = null;
        const rCount = el.value
          .split(/\r?\n/)
          .map((s) => s.trim())
          .filter(Boolean).length;
        const empty = app.sysModSelectedFiles.size + app.sysModSelectedProps.size + rCount === 0;
        const buildBusy = (app.state?.tasks ?? []).some(
          (t) => t.kind === 'sysmodule_build' && (t.status === 'queued' || t.status === 'running'),
        );
        const buildBtn = root.querySelector<HTMLButtonElement>('[data-action="sysmod-build"]');
        if (buildBtn) buildBtn.disabled = buildBusy || empty;
        const prevBtn = root.querySelector<HTMLButtonElement>('[data-action="sysmod-preview-tree"]');
        if (prevBtn) prevBtn.disabled = empty;
      }
    });
  });
  root.querySelector('[data-action="sysmod-preview-tree"]')?.addEventListener('click', async () => {
    const wt = app.sysModWorkTree || getActiveWorkTree();
    const allProps = [...(app.sysModDiff?.propChanges ?? []), ...(app.sysModCustomProps ?? [])];
    const chosenProps = allProps.filter((p) => app.sysModSelectedProps.has(p.key));
    const replacePaths = (app.sysModReplaceText || '')
      .split(/\r?\n/)
      .map((s) => s.trim())
      .filter(Boolean);
    const res = await Backend.previewUniversalModuleTree({
      workTree: wt || undefined,
      partition: app.sysModDiff?.partition || undefined,
      selectedRelPaths: Array.from(app.sysModSelectedFiles),
      propOverrides: chosenProps,
      replacePaths,
      moduleId: app.sysModId.trim() || undefined,
    });
    if (res.error) return app.showError(res.error);
    app.sysModTreePreview = res.data ?? null;
    app.render();
  });
  root.querySelector('[data-action="sysmod-clear-preview"]')?.addEventListener('click', () => {
    app.sysModTreePreview = null;
    app.render();
  });
  root.querySelector('[data-action="sysmod-build"]')?.addEventListener('click', async () => {
    const wt = app.sysModWorkTree || getActiveWorkTree();
    const allProps = [...(app.sysModDiff?.propChanges ?? []), ...(app.sysModCustomProps ?? [])];
    const chosenProps = allProps.filter((p) => app.sysModSelectedProps.has(p.key));
    const replacePaths = (app.sysModReplaceText || '')
      .split(/\r?\n/)
      .map((s) => s.trim())
      .filter(Boolean);
    const selectedRelPaths = Array.from(app.sysModSelectedFiles);
    if (!selectedRelPaths.length && !chosenProps.length && !replacePaths.length) return;
    const outRoot = app.unpackOutputRoot || app.state?.settings.paths.projectsDir || '';
    const res = await Backend.buildUniversalModuleZIP({
      workTree: wt || undefined,
      partition: app.sysModDiff?.partition || undefined,
      selectedRelPaths,
      propOverrides: chosenProps,
      replacePaths,
      moduleId: app.sysModId.trim() || undefined,
      moduleName: app.sysModName.trim() || undefined,
      version: app.sysModVersion.trim() || undefined,
      versionCode: app.sysModVersionCode || 1,
      author: app.sysModAuthor.trim() || undefined,
      description: app.sysModDesc.trim() || undefined,
      outputDir: outRoot || undefined,
    });
    if (res.error) app.showError(res.error);
    else app.showNotice('已提交通用无损模块 ZIP 生成任务。');
  });
}

const DEFAULT_FORCE_ADB_PRESETS = [
  {
    id: 'coloros_15_16',
    name: 'ColorOS 15/16（eng prop + 移除 lockstate）',
    scope: 'worktree',
    summary:
      '写入核心 ADB 调试属性与 ro.build.type=eng，并自动删除 ro.secureboot.lockstate 防止改完自动退出 USB 调试。',
    warning: '仅用于调试包！ro.adb.secure=0 会免授权允许任意主机连接 ADB；副作用：部分系统安全补丁日期可能显示异常。',
    setProps: {
      'ro.adb.secure': '0',
      'ro.debuggable': '1',
      'ro.build.type': 'eng',
      'persist.sys.usb.config': 'mtp,adb',
      'persist.sys.usb.configfs': '1',
      'persist.service.adb.enable': '1',
    },
    deleteKeys: ['ro.secureboot.lockstate'],
    needsCodename: false,
  },
  {
    id: 'hyperos_2',
    name: '澎湃 HyperOS 2.0/2.2（eng prop + 统一机型代号）',
    scope: 'worktree',
    summary:
      '写入 ADB 调试与 eng 属性，同时统一各分区 ro.build.product / ro.product.device 为同一代号，防止 init 拦截启动 adbd。',
    warning: '仅用于调试包！若不统一代号，澎湃 2.0/2.2 改 eng 可能被 init 拦截导致强开失效。',
    setProps: {
      'ro.adb.secure': '0',
      'ro.debuggable': '1',
      'ro.build.type': 'eng',
      'persist.sys.usb.config': 'mtp,adb',
      'persist.sys.usb.configfs': '1',
    },
    needsCodename: true,
  },
  {
    id: 'generic_userdebug',
    name: '通用 userdebug 模式（跨 ROM 调试）',
    scope: 'worktree',
    summary: '将各分区 build.type 设为 userdebug 并写入通用 ADB 调试四件套（不改为 eng，兼容性较好）。',
    warning: '仅用于调试包，切勿将 ro.adb.secure=0 用于公开发布包。',
    setProps: {
      'ro.adb.secure': '0',
      'ro.debuggable': '1',
      'ro.build.type': 'userdebug',
      'persist.sys.usb.config': 'mtp,adb',
      'persist.sys.usb.configfs': '1',
    },
    needsCodename: false,
  },
  {
    id: 'ramdisk_rescue',
    name: 'Recovery / Boot Ramdisk 急救模式（prop.default）',
    scope: 'ramdisk',
    summary:
      '最小改动原则：仅修改解包 ramdisk 中的 prop.default 追加核心 ADB 四件套，系统不开机时也可在 Recovery 连 ADB 救砖。',
    warning: '加密 data 无法解密且 MTP 可能不可用，但可通过 ADB 拉日志与操作 /data/media。',
    setProps: {
      'ro.adb.secure': '0',
      'ro.debuggable': '1',
      'persist.sys.usb.config': 'mtp,adb',
      'persist.sys.usb.configfs': '1',
    },
    needsCodename: false,
  },
];

export function renderForceADBCard(app: OmniForgeApp, recentWorkTree: string, outRoot: string): string {
  const presets = app.forceADBPresets.length ? app.forceADBPresets : DEFAULT_FORCE_ADB_PRESETS;
  const activeId = app.forceADBPresetId || 'coloros_15_16';
  const spec = presets.find((p) => p.id === activeId) || presets[0];
  const isRamdisk = spec.id === 'ramdisk_rescue';
  const effectiveDir = isRamdisk ? app.forceADBRamdiskDir || '' : app.forceADBWorkTree || recentWorkTree;
  const res = app.forceADBResult;
  const ramdiskOptions = [
    ...(app.bootWorkDirs ?? [])
      .filter((b) => b.ramdiskDir)
      .map((b) => ({ label: `Boot · ${b.projectName} (ramdisk)`, path: b.ramdiskDir! })),
    ...(app.vendorBootWorkDirs ?? []).map((vb) => ({
      label: `Vendor_Boot · ${vb.projectName}`,
      path: vb.workDir,
    })),
  ];

  return `
    <div class="md3-card">
      <div class="md3-card-header">
        <div>
          <h2 class="md3-card-title">强开 ADB 调试注入</h2>
          <p class="md3-card-desc">ColorOS 15/16 · 澎湃 HyperOS 2.0/2.2 · 通用 userdebug · Recovery Ramdisk 急救</p>
        </div>
        <span class="of-risk-pill of-risk-high">仅限调试与救砖</span>
      </div>

      <div class="of-alert-error" style="margin-bottom:12px;">
        <strong>安全警告：</strong><code>ro.adb.secure=0</code> 会免弹窗授权允许任意 USB 主机直接连入 ADB，<strong>严禁用于公开发布的日常包</strong>；调试排查完毕后请务必移除模块或还原属性。
      </div>

      <div class="of-bento-split of-bento-split-58">
        <div style="display:flex; flex-direction:column; gap:12px;">
          <div class="md3-card-filled" style="display:flex; flex-direction:column; gap:10px;">
            <label class="of-param-field">
              <strong>强开策略预设</strong>
              <select class="md3-input" data-forceadb-field="presetId" ${app.forceADBBusy ? 'disabled' : ''}>
                ${presets.map((p) => `<option value="${esc(p.id)}" ${p.id === spec.id ? 'selected' : ''}>${esc(p.name)}</option>`).join('')}
              </select>
            </label>
            <p class="of-setting-sub" style="margin:0;">${esc(spec.summary)}</p>
            <p class="of-setting-sub" style="margin:0; color:var(--of-warn);">⚠ ${esc(spec.warning)}</p>

            ${
              !isRamdisk
                ? `<div class="of-mode-cards" role="group" aria-label="写入模式">
                    <button type="button" class="of-mode-card ${app.forceADBExportModule ? 'active' : ''}" data-forceadb-mode="module">
                      <strong>无损模块 ZIP（推荐）</strong>
                      <span>通过 system.prop 生效，不修改分区镜像</span>
                    </button>
                    <button type="button" class="of-mode-card ${!app.forceADBExportModule ? 'active' : ''}" data-forceadb-mode="worktree">
                      <strong>直接改写分区 .prop</strong>
                      <span>直接写入已解包工作树，请提前备份</span>
                    </button>
                  </div>`
                : `<label style="display:flex; align-items:center; gap:7px; font-size:13px; cursor:pointer;">
                    <input type="checkbox" data-forceadb-bool="patchInitRc" ${app.forceADBPatchInitRc ? 'checked' : ''} />
                    <span>若存在 <code>init.rc</code>，同时追加 USB configfs 触发段（仅当单独改 prop.default 无效时启用）</span>
                  </label>`
            }

            ${
              spec.needsCodename
                ? `<label class="of-param-field">
                    <strong>统一机型代号（澎湃 2.0/2.2 必填）</strong>
                    <div class="of-super-controls">
                      <input type="text" class="md3-input md3-mono" style="flex:1;" data-forceadb-field="codename"
                        placeholder="例如：houji / shennong / vermeer" value="${esc(app.forceADBCodename)}" />
                      ${
                        app.devInfo?.deviceCode && app.devInfo.deviceCode !== '未读到'
                          ? `<button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-action="forceadb-use-dev-code">填入在线机型 ${esc(app.devInfo.deviceCode)}</button>`
                          : ''
                      }
                    </div>
                  </label>`
                : ''
            }

            ${
              !isRamdisk && app.forceADBExportModule
                ? `<label class="of-param-field">
                    <strong>模块名称（可选）</strong>
                    <input type="text" class="md3-input" data-forceadb-field="moduleName"
                      placeholder="OmniForge 强开 ADB 调试模块" value="${esc(app.forceADBModuleName)}" />
                  </label>
                  <div class="of-setting-sub of-prop-path">输出目录：${esc(outRoot)}</div>`
                : `<div style="display:flex; flex-direction:column; gap:6px;">
                    <strong style="font-size:12.5px;">${isRamdisk ? '已解包 Boot / Recovery Ramdisk 目录（含 prop.default）' : '已解包系统分区工作树目录'}</strong>
                    <div class="of-super-controls">
                      ${
                        isRamdisk
                          ? ramdiskOptions.length
                            ? `<select class="md3-input" style="flex:1; min-width:180px;" data-forceadb-ramdisk-select>
                                <option value="">选择已解包的 Ramdisk 目录…</option>
                                ${ramdiskOptions.map((o) => `<option value="${esc(o.path)}" ${o.path === effectiveDir ? 'selected' : ''}>${esc(o.label)}</option>`).join('')}
                              </select>`
                            : ''
                          : renderWorkTreeSelectHtml(
                              app.partitionWorkTrees,
                              effectiveDir,
                              'data-forceadb-wt-select',
                              '选择已解包分区…',
                              app.forceADBBusy,
                            )
                      }
                      <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="forceadb-pick-dir" ${app.forceADBBusy ? 'disabled' : ''}>手动选目录</button>
                    </div>
                    <div class="of-setting-sub md3-mono of-prop-path">${esc(effectiveDir || (isRamdisk ? '请先解包 boot / vendor_boot 后选择 ramdisk 子目录' : '尚未选择目录'))}</div>
                  </div>`
            }

            <div class="of-super-controls" style="margin-top:4px;">
              <button type="button" class="md3-btn md3-btn-filled" data-action="forceadb-apply" ${app.forceADBBusy ? 'disabled' : ''}>
                ${app.forceADBBusy ? '正在执行…' : !isRamdisk && app.forceADBExportModule ? '生成无损强开 ADB 模块 ZIP' : isRamdisk ? '写入 Ramdisk prop.default' : '写入分区 .prop 文件'}
              </button>
              <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-zone="device_log">前往 ADB 设备分层体检</button>
            </div>
          </div>
        </div>

        <div style="display:flex; flex-direction:column; gap:12px;">
          <div class="md3-card-filled">
            <strong style="font-size:13px; display:block; margin-bottom:6px;">将要写入 / 删除的属性清单</strong>
            <div class="of-super-partitions" style="max-height:240px; margin:0;">
              <table class="of-table">
                <thead><tr><th>操作</th><th>属性键</th><th>目标值</th></tr></thead>
                <tbody>
                  ${Object.entries(spec.setProps)
                    .map(
                      ([k, v]) =>
                        `<tr><td><span class="of-diff-tag of-diff-tag-added">设置</span></td><td class="md3-mono" style="font-size:11.5px;">${esc(k)}</td><td class="md3-mono">${esc(v)}</td></tr>`,
                    )
                    .join('')}
                  ${(spec.deleteKeys ?? [])
                    .map(
                      (k) =>
                        `<tr><td><span class="of-diff-tag of-diff-tag-removed">删除</span></td><td class="md3-mono" style="font-size:11.5px;">${esc(k)}</td><td class="of-setting-sub">移除整行</td></tr>`,
                    )
                    .join('')}
                  ${
                    spec.needsCodename
                      ? `<tr><td><span class="of-diff-tag of-diff-tag-modified">统一</span></td><td class="md3-mono" style="font-size:11.5px;">ro.build.product / ro.product.*.device</td><td class="md3-mono" data-role="forceadb-codename-preview">${esc(app.forceADBCodename.trim() || '（待填写）')}</td></tr>`
                      : ''
                  }
                </tbody>
              </table>
            </div>
          </div>

          <div class="md3-card-filled">
            <div style="display:flex; justify-content:space-between; align-items:center; flex-wrap:wrap; gap:8px; margin-bottom:6px;">
              <strong style="font-size:13px;">发布前安全体检（清理调试标志）</strong>
              <div class="of-super-controls">
                <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="forceadb-scan-debug" ${effectiveDir ? '' : 'disabled'}>扫描调试残留</button>
                <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-action="forceadb-clean-debug" ${effectiveDir ? '' : 'disabled'}>一键还原为发布安全值</button>
              </div>
            </div>
            <p class="of-setting-sub" style="margin:0;">检测并清理 <code>ro.adb.secure=0</code>、<code>ro.debuggable=1</code>、<code>ro.build.type=eng/userdebug</code>、<code>persist.sys.usb.config</code> 中 adb 与 <code>permissive</code> 标记。</p>
            <div class="of-setting-sub md3-mono of-prop-path" style="margin-top:4px; font-size:11px;">目标体检目录：${esc(effectiveDir || '（未选择目录）')}</div>
            ${
              app.debugCleanReport
                ? `<div style="margin-top:8px; font-size:12px;">
                    <strong>${esc(app.debugCleanReport.summary)}</strong>
                    ${
                      app.debugCleanReport.findings?.length
                        ? `<ul style="margin:4px 0 0; padding-left:16px;">${app.debugCleanReport.findings
                            .map(
                              (f) =>
                                `<li><code class="md3-mono">${esc(f.key)}=${esc(f.value)}</code> → ${esc(f.action)}（${esc(f.reason)}）</li>`,
                            )
                            .join('')}</ul>`
                        : ''
                    }
                  </div>`
                : ''
            }
          </div>

          ${
            res
              ? `<div class="md3-card-filled">
                  <strong style="font-size:13px;">最近执行结果</strong>
                  <p style="margin:6px 0 4px; font-size:12.5px;">${esc(res.summary)}</p>
                  ${
                    res.outputZipPath
                      ? `<div class="of-setting-sub md3-mono of-prop-path" style="margin-bottom:6px;">模块路径：${esc(res.outputZipPath)}</div>
                         <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-result-dir="${esc(res.outputZipPath.replace(/[\\/][^\\/]+$/, ''))}">打开输出目录</button>`
                      : ''
                  }
                  ${
                    res.modifiedFiles?.length
                      ? `<div class="of-setting-sub" style="margin-top:4px;">改动文件：${res.modifiedFiles.map((f) => `<code>${esc(f)}</code>`).join(' · ')}</div>`
                      : ''
                  }
                </div>`
              : ''
          }
        </div>
      </div>
    </div>`;
}

export function bindForceADBEvents(app: OmniForgeApp, root: HTMLElement): void {
  root.querySelectorAll<HTMLButtonElement>('[data-forceadb-mode]').forEach((btn) => {
    btn.addEventListener('click', () => {
      app.forceADBExportModule = btn.dataset.forceadbMode === 'module';
      app.render();
    });
  });

  root.querySelector('[data-action="forceadb-use-dev-code"]')?.addEventListener('click', () => {
    const code = app.devInfo?.deviceCode || '';
    if (!code || code === '未读到') return;
    app.forceADBCodename = code;
    app.render();
  });

  root.querySelectorAll<HTMLSelectElement | HTMLInputElement>('[data-forceadb-field]').forEach((el) => {
    const handler = () => {
      const f = el.dataset.forceadbField;
      if (f === 'presetId') {
        app.forceADBPresetId = el.value;
        app.render();
      } else if (f === 'codename') {
        app.forceADBCodename = el.value;
        const pv = root.querySelector<HTMLElement>('[data-role="forceadb-codename-preview"]');
        if (pv) pv.textContent = el.value.trim() || '（待填写）';
      } else if (f === 'moduleName') {
        app.forceADBModuleName = el.value;
      }
    };
    el.addEventListener(el.tagName === 'SELECT' ? 'change' : 'input', handler);
  });

  root.querySelectorAll<HTMLInputElement>('[data-forceadb-bool]').forEach((cb) => {
    cb.addEventListener('change', () => {
      const f = cb.dataset.forceadbBool;
      if (f === 'exportAsModule') app.forceADBExportModule = cb.checked;
      else if (f === 'patchInitRc') app.forceADBPatchInitRc = cb.checked;
      app.render();
    });
  });

  root.querySelector<HTMLSelectElement>('[data-forceadb-wt-select]')?.addEventListener('change', (ev) => {
    app.forceADBWorkTree = (ev.currentTarget as HTMLSelectElement).value;
    app.render();
  });

  root.querySelector<HTMLSelectElement>('[data-forceadb-ramdisk-select]')?.addEventListener('change', (ev) => {
    app.forceADBRamdiskDir = (ev.currentTarget as HTMLSelectElement).value;
    app.render();
  });

  root.querySelector('[data-action="forceadb-pick-dir"]')?.addEventListener('click', async () => {
    const isRamdisk = app.forceADBPresetId === 'ramdisk_rescue';
    const picked = await Backend.pickDirectoryDialog(
      isRamdisk ? '选择已解包 Ramdisk 目录' : '选择已解包分区目录',
      (isRamdisk ? app.forceADBRamdiskDir : app.forceADBWorkTree) || app.unpackOutputRoot || '',
    );
    if (picked.error) return app.showError(picked.error);
    if (picked.data) {
      if (isRamdisk) app.forceADBRamdiskDir = picked.data;
      else app.forceADBWorkTree = picked.data;
      app.render();
    }
  });

  root.querySelector('[data-action="forceadb-scan-debug"]')?.addEventListener('click', async () => {
    const isRamdisk = app.forceADBPresetId === 'ramdisk_rescue';
    const wt = isRamdisk ? app.forceADBRamdiskDir : app.forceADBWorkTree || app.getActiveEditWorkTree();
    if (!wt) return app.showNotice(isRamdisk ? '请先选择已解包 Ramdisk 目录。' : '请先选择已解包分区目录。');
    const res = await Backend.scanWorkTreeDebugFlags(wt);
    if (res.error) return app.showError(res.error);
    app.debugCleanReport = res.data ?? null;
    if (res.data) app.showNotice(res.data.summary);
    app.render();
  });
  root.querySelector('[data-action="forceadb-clean-debug"]')?.addEventListener('click', async () => {
    const isRamdisk = app.forceADBPresetId === 'ramdisk_rescue';
    const wt = isRamdisk ? app.forceADBRamdiskDir : app.forceADBWorkTree || app.getActiveEditWorkTree();
    if (!wt) return app.showNotice(isRamdisk ? '请先选择已解包 Ramdisk 目录。' : '请先选择已解包分区目录。');
    const res = await Backend.cleanWorkTreeDebugFlags(wt);
    if (res.error) return app.showError(res.error);
    app.debugCleanReport = res.data ?? null;
    if (res.data) app.showNotice(res.data.summary);
    app.render();
  });
  root.querySelector('[data-action="forceadb-apply"]')?.addEventListener('click', async () => {
    if (app.forceADBBusy) return;
    const isRamdisk = app.forceADBPresetId === 'ramdisk_rescue';
    const exportMod = !isRamdisk && app.forceADBExportModule;
    const workTree = isRamdisk ? app.forceADBRamdiskDir : app.forceADBWorkTree || app.getActiveEditWorkTree();
    if (!exportMod && !workTree) {
      app.showNotice(
        isRamdisk
          ? '请先选择解包后的 Boot/Recovery Ramdisk 目录（含 prop.default）。'
          : '请先选择目标已解包分区目录，或切换为「无损模块 ZIP」模式。',
      );
      return;
    }
    if (app.forceADBPresetId === 'hyperos_2' && !app.forceADBCodename.trim()) {
      app.showNotice('澎湃 HyperOS 2.0/2.2 预设需要填写统一的机型代号（如 houji / vermeer），否则可能被 init 拦截。');
      return;
    }
    app.forceADBBusy = true;
    app.render();
    try {
      const outRoot = app.unpackOutputRoot || app.state?.settings.paths.projectsDir || '';
      const res = await Backend.applyForceADB({
        presetId: app.forceADBPresetId,
        workTreeDir: exportMod ? '' : workTree,
        outputDir: exportMod ? outRoot : '',
        deviceCodename: app.forceADBCodename.trim(),
        exportAsModule: exportMod,
        patchInitRc: isRamdisk && app.forceADBPatchInitRc,
        moduleName: app.forceADBModuleName.trim(),
      });
      if (res.error) return app.showError(res.error);
      app.forceADBResult = res.data ?? null;
      app.showNotice(res.data?.summary || '强开 ADB 操作完成');
    } finally {
      app.forceADBBusy = false;
      app.render();
    }
  });
}

export function renderAPKToolsCard(app: OmniForgeApp, tasks: TaskSnapshot[], outRoot: string): string {
  const tools = app.externalTools ?? [];
  const aapt2 = tools.find((t) => t.name === 'aapt2');
  const apksigner = tools.find((t) => t.name === 'apksigner');
  const zipalign = tools.find((t) => t.name === 'zipalign');
  const busy =
    app.busyOps.isBusy('apk:sign') ||
    tasks.some((t) => t.kind === 'apk_sign' && (t.status === 'running' || t.status === 'queued'));
  const lastSign = tasks.find((t) => t.kind === 'apk_sign' && t.status === 'succeeded' && t.resultData)?.resultData as
    APKProcessResult | undefined;
  const mode = app.apkToolMode === 'compile_and_sign' ? 'compile_and_sign' : 'sign_only';

  return `
    <div class="md3-card">
      <div class="md3-card-header">
        <div>
          <h2 class="md3-card-title">APK 资源编译、对齐与重签（aapt2 / zipalign / apksigner）</h2>
          <p class="md3-card-desc">对修改过的 APK 执行资源编译/合并、4 字节对齐、重签与 <code>apksigner verify</code> 校验。</p>
        </div>
        <div class="of-super-controls">
          <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="apk-refresh-tools">刷新工具状态</button>
          <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-action="apk-open-settings">配置外部工具路径</button>
        </div>
      </div>

      <div style="display:flex; gap:8px; flex-wrap:wrap; margin-bottom:10px;">
        <span class="of-badge ${aapt2?.found ? 'of-badge-global' : 'of-badge-project'}" title="${esc(aapt2?.path || aapt2?.hint || '')}">aapt2: ${aapt2?.found ? '已就绪' : '未找到'}</span>
        <span class="of-badge ${zipalign?.found ? 'of-badge-global' : 'of-badge-project'}" title="${esc(zipalign?.path || zipalign?.hint || '')}">zipalign: ${zipalign?.found ? '已就绪' : '未找到'}</span>
        <span class="of-badge ${apksigner?.found ? 'of-badge-global' : 'of-badge-project'}" title="${esc(apksigner?.path || apksigner?.hint || '')}">apksigner: ${apksigner?.found ? '已就绪' : '未找到'}</span>
      </div>

      <div class="of-alert-info" style="margin-bottom:12px; font-size:12px;">
        签名密钥必须使用<strong>用户自备的 keystore</strong>（.jks / .keystore / .p12）；OmniForge <strong>不内置也不生成冒充原厂的签名</strong>。密钥密码通过环境变量传递给 <code>apksigner</code>，不会写入命令日志。
      </div>

      <div class="of-param-grid">
        <label class="of-param-field" style="grid-column: 1 / -1;">
          <strong>处理模式</strong>
          <select class="md3-input" data-apk-field="mode">
            <option value="sign_only" ${mode === 'sign_only' ? 'selected' : ''}>仅去旧签、对齐并重签已有 APK（zipalign + apksigner）</option>
            <option value="compile_and_sign" ${mode === 'compile_and_sign' ? 'selected' : ''}>aapt2 编译链接资源 → 合并/打包 → 对齐并重签</option>
          </select>
        </label>

        <div class="of-param-field" style="grid-column: 1 / -1;">
          <strong>${mode === 'compile_and_sign' ? '基础 APK（可选：留空则直接打包新资源 APK；填写则合并编译后的资源到该 APK）' : '目标 APK 文件'}</strong>
          <div style="display:flex; gap:6px;">
            <input type="text" class="md3-input md3-mono" style="flex:1;" data-apk-field="baseApk" value="${esc(app.apkBasePath)}" placeholder="选择要处理的 .apk 文件" />
            <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-apk-pick="apk">选 APK</button>
          </div>
        </div>

        ${
          mode === 'compile_and_sign'
            ? `
          <div class="of-param-field" style="grid-column: 1 / -1;">
            <strong>修改后的资源目录 (res/)</strong>
            <div style="display:flex; gap:6px;">
              <input type="text" class="md3-input md3-mono" style="flex:1;" data-apk-field="resDir" value="${esc(app.apkResDir)}" placeholder="选择包含 values/drawable 等子目录的 res 目录" />
              <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-apk-pick="resDir">选目录</button>
            </div>
          </div>
          <div class="of-param-field">
            <strong>AndroidManifest.xml</strong>
            <div style="display:flex; gap:6px;">
              <input type="text" class="md3-input md3-mono" style="flex:1;" data-apk-field="manifestPath" value="${esc(app.apkManifestPath)}" placeholder="AndroidManifest.xml 路径" />
              <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-apk-pick="manifest">选文件</button>
            </div>
          </div>
          <div class="of-param-field">
            <strong>平台框架包 (android.jar / framework-res.apk)</strong>
            <div style="display:flex; gap:6px;">
              <input type="text" class="md3-input md3-mono" style="flex:1;" data-apk-field="frameworkApk" value="${esc(app.apkFrameworkPath)}" placeholder="用于 aapt2 link -I" />
              <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-apk-pick="framework">选框架</button>
            </div>
          </div>`
            : ''
        }

        <div class="of-param-field" style="grid-column: 1 / -1;">
          <strong>用户自备 Keystore (.jks / .keystore / .p12)</strong>
          <div style="display:flex; gap:6px;">
            <input type="text" class="md3-input md3-mono" style="flex:1;" data-apk-field="keystorePath" value="${esc(app.apkKeystorePath)}" placeholder="选择自备签名密钥库" />
            <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-apk-pick="keystore">选密钥库</button>
          </div>
        </div>

        <label class="of-param-field">
          <strong>Keystore 密码（必填）</strong>
          <input type="password" class="md3-input" data-apk-field="keystorePass" value="${esc(app.apkKeystorePass)}" placeholder="仅在本次任务通过环境变量传给 apksigner" />
        </label>
        <label class="of-param-field">
          <strong>Key Alias（可选，单密钥库可留空）</strong>
          <input type="text" class="md3-input md3-mono" data-apk-field="keyAlias" value="${esc(app.apkKeyAlias)}" placeholder="例如 release" />
        </label>
        <label class="of-param-field">
          <strong>Key 密码（与 Keystore 相同可留空）</strong>
          <input type="password" class="md3-input" data-apk-field="keyPass" value="${esc(app.apkKeyPass)}" placeholder="可选" />
        </label>
      </div>

      <div class="of-super-controls" style="margin-top:10px;">
        <label style="display:flex; align-items:center; gap:6px; font-size:12.5px; cursor:pointer;">
          <input type="checkbox" data-apk-field="align" ${app.apkAlign ? 'checked' : ''} />
          <span>签名前执行 4 字节对齐 (zipalign -f -p 4)</span>
        </label>
        <button type="button" class="md3-btn md3-btn-filled" data-action="apk-run-process" ${busy ? 'disabled' : ''}>${busy ? '处理中…' : '执行编译/对齐/重签并校验'}</button>
        <button type="button" class="md3-btn md3-btn-outlined" data-action="apk-verify-only" ${busy ? 'disabled' : ''}>仅校验 APK 签名 (apksigner verify)</button>
      </div>
      <div class="of-setting-sub" style="margin-top:6px;">默认输出目录：<code>${esc(outRoot)}/apk-signed</code></div>

      ${
        lastSign
          ? `<div class="md3-card-filled" style="padding:10px 14px; margin-top:12px;">
              <p style="margin:0 0 4px;"><strong>APK 重签并通过 apksigner verify</strong> · ${formatBytes(lastSign.outputBytes)} · aapt2=${lastSign.aapt2Used ? '是' : '否'} · 对齐=${lastSign.aligned ? '是' : '否'}</p>
              <p class="of-setting-sub md3-mono of-prop-path" style="margin:0 0 4px;">输出：${esc(lastSign.outputApk)}</p>
              <p class="of-setting-sub md3-mono of-prop-path" style="margin:0 0 6px;">SHA-256：${esc(lastSign.outputSha256)}</p>
              ${lastSign.certSummary ? `<pre class="md3-mono" style="margin:0 0 6px; padding:8px; border-radius:8px; background:var(--md-sys-color-surface-container); font-size:11px; white-space:pre-wrap;">${esc(lastSign.certSummary)}</pre>` : ''}
              <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-open-path="${esc(lastSign.outputApk)}">打开成品所在目录</button>
            </div>`
          : ''
      }

      ${
        app.apkVerifyResult
          ? `<div class="md3-card-filled" style="padding:10px 14px; margin-top:10px;">
              <strong>apksigner verify 结果：${app.apkVerifyResult.verified ? '通过' : '未通过'}</strong>
              <div class="of-setting-sub md3-mono" style="margin-top:4px;">${esc(app.apkVerifyResult.apkPath)}</div>
              <pre class="md3-mono" style="margin:6px 0 0; padding:8px; border-radius:8px; background:var(--md-sys-color-surface-container); font-size:11px; white-space:pre-wrap; max-height:160px; overflow:auto;">${esc(app.apkVerifyResult.verifySummary)}</pre>
            </div>`
          : ''
      }
    </div>`;
}

export function bindAPKToolsEvents(app: OmniForgeApp, root: HTMLElement): void {
  root.querySelector('[data-action="apk-refresh-tools"]')?.addEventListener('click', () => {
    void app.reloadExternalTools(true);
  });
  root.querySelector('[data-action="apk-open-settings"]')?.addEventListener('click', () => {
    void app.switchZone('settings');
  });
  root.querySelectorAll<HTMLInputElement | HTMLSelectElement>('[data-apk-field]').forEach((el) => {
    const f = el.dataset.apkField!;
    const handler = () => {
      if (f === 'mode') {
        app.apkToolMode = el.value === 'compile_and_sign' ? 'compile_and_sign' : 'sign_only';
        app.render();
      } else if (f === 'baseApk') app.apkBasePath = el.value;
      else if (f === 'resDir') app.apkResDir = el.value;
      else if (f === 'manifestPath') app.apkManifestPath = el.value;
      else if (f === 'frameworkApk') app.apkFrameworkPath = el.value;
      else if (f === 'keystorePath') app.apkKeystorePath = el.value;
      else if (f === 'keystorePass') app.apkKeystorePass = el.value;
      else if (f === 'keyAlias') app.apkKeyAlias = el.value;
      else if (f === 'keyPass') app.apkKeyPass = el.value;
      else if (f === 'align') app.apkAlign = (el as HTMLInputElement).checked;
    };
    el.addEventListener(
      el.tagName === 'SELECT' || (el as HTMLInputElement).type === 'checkbox' ? 'change' : 'input',
      handler,
    );
  });
  root.querySelectorAll<HTMLButtonElement>('[data-apk-pick]').forEach((btn) => {
    btn.addEventListener('click', async () => {
      const kind = btn.dataset.apkPick!;
      if (kind === 'resDir') {
        const picked = await Backend.pickDirectoryDialog('选择修改后的 APK 资源目录 (res)', app.apkResDir || '');
        if (picked.error) return app.showError(picked.error);
        if (picked.data) {
          app.apkResDir = picked.data;
          app.render();
        }
        return;
      }
      const picked = await Backend.pickAPKFile(kind);
      if (picked.error) return app.showError(picked.error);
      if (!picked.data) return;
      if (kind === 'apk') app.apkBasePath = picked.data;
      else if (kind === 'manifest') app.apkManifestPath = picked.data;
      else if (kind === 'framework') app.apkFrameworkPath = picked.data;
      else if (kind === 'keystore') app.apkKeystorePath = picked.data;
      app.render();
    });
  });
  root.querySelector('[data-action="apk-run-process"]')?.addEventListener('click', async () => {
    await app.busyOps.run('apk:sign', async () => {
      const outRoot = app.unpackOutputRoot || app.state?.settings.paths.projectsDir || '';
      const res = await Backend.compileAndSignAPK({
        mode: app.apkToolMode,
        baseApk: app.apkBasePath.trim() || undefined,
        resDir: app.apkResDir.trim() || undefined,
        manifestPath: app.apkManifestPath.trim() || undefined,
        frameworkApk: app.apkFrameworkPath.trim() || undefined,
        outputDir: outRoot ? `${outRoot}/apk-signed` : undefined,
        align: app.apkAlign,
        keystorePath: app.apkKeystorePath.trim(),
        keystorePass: app.apkKeystorePass,
        keyAlias: app.apkKeyAlias.trim() || undefined,
        keyPass: app.apkKeyPass || undefined,
      });
      if (res.error) return app.showError(res.error);
      app.showNotice('已提交 APK 编译/重签与校验任务');
    });
  });
  root.querySelector('[data-action="apk-verify-only"]')?.addEventListener('click', async () => {
    let target = app.apkBasePath.trim();
    if (!target) {
      const picked = await Backend.pickAPKFile('apk');
      if (picked.error) return app.showError(picked.error);
      if (!picked.data) return;
      target = picked.data;
      app.apkBasePath = target;
    }
    const res = await Backend.verifyAPKSignature(target);
    if (res.error) return app.showError(res.error);
    app.apkVerifyResult = res.data ?? null;
    app.showNotice(res.data?.verified ? 'apksigner verify 签名校验通过' : 'apksigner verify 未通过');
    app.render();
  });
}
