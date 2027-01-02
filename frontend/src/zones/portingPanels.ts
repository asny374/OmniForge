import { Backend } from '../bridge/backend';
import type { OmniForgeApp } from '../main';
import type {
  PortingBoard,
  PortingCard,
  PortingFeatureDiffItem,
  PortingInputInspection,
  PortingPartitionDecisionRow,
  PortingPropDiffItem,
} from '../types/models';
import { esc, formatBytes } from '../ui/format';

interface ExternalFileItem {
  path: string;
  target: string;
}

const DONOR_DEFAULT_PARTS = new Set([
  'system',
  'system_ext',
  'product',
  'mi_ext',
  'my_product',
  'my_stock',
  'my_heytap',
  'my_region',
  'my_carrier',
  'my_bigball',
  'my_manifest',
  'my_preload',
  'opproduct',
  'cust',
]);

export function resolveBoardInputPaths(board: PortingBoard): {
  donorPath: string;
  basePath: string;
  gsiPath: string;
  donorUnpacked: string;
  baseUnpacked: string;
} {
  let donorPath = '';
  let basePath = '';
  let gsiPath = '';
  let donorUnpacked = '';
  let baseUnpacked = '';

  for (const c of board.cards) {
    if (!c.enabled) continue;
    const cfg = c.config || {};
    const src = String(cfg.sourcePath || '');
    const unpacked = String(
      cfg.unpackedRoot || (cfg.inspection as PortingInputInspection | undefined)?.unpackedRoot || '',
    );
    if (c.type === 'input_donor') {
      if (!donorPath && src) donorPath = src;
      if (!donorUnpacked && unpacked) donorUnpacked = unpacked;
    } else if (c.type === 'input_base') {
      if (!basePath && src) basePath = src;
      if (!baseUnpacked && unpacked) baseUnpacked = unpacked;
    } else if (c.type === 'input_gsi') {
      if (!gsiPath && src) gsiPath = src;
      if (!donorUnpacked && unpacked) donorUnpacked = unpacked;
    } else if (c.type === 'input_project') {
      const role = String(cfg.role || 'donor');
      if (role === 'donor') {
        if (!donorPath && src) donorPath = src;
        if (!donorUnpacked && src) donorUnpacked = src;
      } else if (role === 'base') {
        if (!basePath && src) basePath = src;
        if (!baseUnpacked && src) baseUnpacked = src;
      }
    }
  }
  return { donorPath, basePath, gsiPath, donorUnpacked, baseUnpacked };
}

function recalcBoardSuperFromRows(board: PortingBoard, rows: PortingPartitionDecisionRow[], budgetBytes: number): void {
  let used = 0;
  for (const r of rows) {
    const est =
      r.action === 'donor'
        ? r.donorSizeBytes || 0
        : r.action === 'base'
          ? r.baseSizeBytes || 0
          : r.action === 'merge'
            ? Math.max(r.donorSizeBytes || 0, r.baseSizeBytes || 0)
            : 0;
    r.estimatedBytes = est;
    if (r.inSuper && r.action !== 'drop') {
      used += est;
    }
  }
  board.superBudgetBytes = budgetBytes;
  board.superUsedBytes = used;
}

export function renderPortingCardPanelHtml(app: OmniForgeApp, board: PortingBoard, card: PortingCard): string {
  switch (card.type) {
    case 'input_donor':
    case 'input_base':
      return renderFirmwareInputPanel(app, card, card.type === 'input_donor' ? 'donor' : 'base');
    case 'input_gsi':
      return renderGSIInputPanel(card);
    case 'input_project':
      return renderExistingProjectPanel(app, card);
    case 'input_external':
      return renderExternalFilesPanel(card);
    case 'decision_partitions':
      return renderPartitionDecisionPanel(board, card);
    case 'decision_props':
      return renderPropMergePanel(app, board, card);
    case 'decision_features':
      return renderFeatureTogglePanel(app, board, card);
    default:
      return '';
  }
}

function renderFirmwareInputPanel(app: OmniForgeApp, card: PortingCard, role: 'donor' | 'base'): string {
  const cfg = card.config || {};
  const srcPath = String(cfg.sourcePath || '');
  const unpackedRoot = String(cfg.unpackedRoot || '');
  const insp = cfg.inspection as PortingInputInspection | undefined;
  const label = role === 'donor' ? '供体包' : '目标底包';
  const wsItems = app.workspaceStorage?.items ?? [];

  return `
    <div class="of-kanban-panel">
      <div class="of-kanban-panel-title">${label}来源（支持 payload / super / 线刷包 / 卡刷包 / 已解包目录）</div>
      <div style="display:flex; gap:6px; flex-wrap:wrap; margin-top:6px;">
        <button type="button" class="md3-btn md3-btn-filled md3-btn-sm" data-porting-pick-file="${role}">选择固件包</button>
        <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-porting-pick-dir="${role}">选择已解包目录</button>
        ${
          srcPath && insp?.kind !== 'directory'
            ? `<button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-porting-unpack-input="${role}">解包建工程</button>`
            : ''
        }
      </div>
      ${
        wsItems.length > 0
          ? `<div style="margin-top:8px;">
              <select class="md3-select" style="width:100%;" data-porting-pick-existing-ws="${role}">
                <option value="">或从现有工作区工程快速挂载…</option>
                ${wsItems
                  .map(
                    (w) =>
                      `<option value="${esc(w.path)}" ${w.path === srcPath ? 'selected' : ''}>${esc(w.name)} (${esc(w.kindLabel)} · ${esc(formatBytes(w.sizeBytes))})</option>`,
                  )
                  .join('')}
              </select>
            </div>`
          : ''
      }
      ${srcPath ? `<div class="of-setting-sub md3-mono" style="margin-top:8px; word-break:break-all;">源路径：${esc(srcPath)}</div>` : ''}
      ${unpackedRoot && unpackedRoot !== srcPath ? `<div class="of-setting-sub md3-mono" style="margin-top:4px; word-break:break-all;">解包工程：${esc(unpackedRoot)}</div>` : ''}
      ${
        insp
          ? `${
              insp.isIncremental
                ? `<div class="of-alert-error" data-role="porting-payload-incremental-notice" style="margin-top:8px; padding:8px 10px; font-size:11.5px;">
                    <div><strong>⚠️ 检测到增量 / 差分 payload.bin：</strong>${esc(insp.incrementalNotice || '这是增量包，合并结果不保证完整，建议换全量包；如坚持继续可继续执行原有流程。')}</div>
                    ${
                      insp.incrementalReasons?.length
                        ? `<ul style="margin:5px 0 0 16px; padding:0;">${insp.incrementalReasons.map((r) => `<li class="md3-mono" style="font-size:11px;">${esc(r)}</li>`).join('')}</ul>`
                        : ''
                    }
                  </div>`
                : ''
            }<div class="of-kanban-meta-grid">
              <div><span>包名</span><strong>${esc(insp.packageName)}</strong></div>
              <div><span>机型</span><strong>${esc(insp.model || '未识别')}</strong></div>
              <div><span>版本</span><strong>${esc(insp.version || '未识别')}</strong></div>
              <div><span>分区数</span><strong>${insp.partitionCount} 个</strong></div>
              ${insp.superBudgetBytes ? `<div><span>Super 容量</span><strong>${esc(formatBytes(insp.superBudgetBytes))}</strong></div>` : ''}
            </div>
            ${
              insp.partitions?.length
                ? `<div class="of-kanban-part-chips">
                    ${insp.partitions
                      .slice(0, 18)
                      .map(
                        (p) =>
                          `<span class="of-badge ${p.inSuper ? 'of-badge-scheme' : 'of-badge-global'}">${esc(p.name)}${p.sizeBytes ? ` · ${esc(formatBytes(p.sizeBytes))}` : ''}</span>`,
                      )
                      .join('')}
                    ${insp.partitions.length > 18 ? `<span class="of-setting-sub">+${insp.partitions.length - 18} 个</span>` : ''}
                  </div>`
                : ''
            }`
          : `<div class="of-setting-sub" style="margin-top:8px;">尚未选择${label}。</div>`
      }
    </div>`;
}

function renderGSIInputPanel(card: PortingCard): string {
  const cfg = card.config || {};
  const srcPath = String(cfg.sourcePath || '');
  const insp = cfg.inspection as PortingInputInspection | undefined;

  return `
    <div class="of-kanban-panel">
      <div class="of-kanban-panel-title">GSI system.img 镜像</div>
      <div style="display:flex; gap:6px; flex-wrap:wrap; margin-top:6px;">
        <button type="button" class="md3-btn md3-btn-filled md3-btn-sm" data-porting-pick-file="gsi">选择 GSI system.img</button>
        ${srcPath ? `<button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-porting-unpack-input="gsi">解包 GSI 镜像</button>` : ''}
      </div>
      ${srcPath ? `<div class="of-setting-sub md3-mono" style="margin-top:8px; word-break:break-all;">镜像路径：${esc(srcPath)}</div>` : ''}
      ${
        insp
          ? `<div class="of-kanban-meta-grid">
              <div><span>架构</span><strong>${esc(insp.arch || '未读到')}</strong></div>
              <div><span>A/B 类型</span><strong>${esc(insp.abType || '未读到')}</strong></div>
              <div><span>文件系统</span><strong>${esc((insp.filesystem || '').toUpperCase() || '未知')}</strong></div>
              <div><span>逻辑大小</span><strong>${esc(formatBytes(insp.totalBytes || 0))}</strong></div>
              ${insp.androidVersion ? `<div><span>系统版本</span><strong>${esc(insp.androidVersion)}</strong></div>` : ''}
            </div>`
          : `<div class="of-setting-sub" style="margin-top:8px;">选择单个 GSI system.img 自动识别架构与 A/B 类型。</div>`
      }
    </div>`;
}

function renderExistingProjectPanel(app: OmniForgeApp, card: PortingCard): string {
  const cfg = card.config || {};
  const srcPath = String(cfg.sourcePath || '');
  const role = String(cfg.role || 'donor');
  const insp = cfg.inspection as PortingInputInspection | undefined;
  const wsItems = app.workspaceStorage?.items ?? [];
  const workTrees = app.partitionWorkTrees ?? [];

  return `
    <div class="of-kanban-panel">
      <div class="of-kanban-panel-title">复用现有 OmniForge 工程</div>
      <div style="display:flex; gap:8px; align-items:center; flex-wrap:wrap; margin-top:6px;">
        <span class="of-setting-sub">用途角色：</span>
        <div class="md3-segmented">
          <button type="button" class="${role === 'donor' ? 'selected' : ''}" data-porting-proj-role="donor">作为供体</button>
          <button type="button" class="${role === 'base' ? 'selected' : ''}" data-porting-proj-role="base">作为底包</button>
          <button type="button" class="${role === 'other' ? 'selected' : ''}" data-porting-proj-role="other">辅助参考</button>
        </div>
      </div>
      <div style="margin-top:8px;">
        <select class="md3-select" style="width:100%;" data-porting-pick-existing-ws="${esc(role)}">
          <option value="">选择已解包工作区或分区工程…</option>
          ${wsItems
            .map(
              (w) =>
                `<option value="${esc(w.path)}" ${w.path === srcPath ? 'selected' : ''}>[工作区] ${esc(w.name)} (${esc(formatBytes(w.sizeBytes))})</option>`,
            )
            .join('')}
          ${workTrees
            .map(
              (w) =>
                `<option value="${esc(w.workTree)}" ${w.workTree === srcPath ? 'selected' : ''}>[分区树] ${esc(w.partition)} · ${esc(w.projectName)}</option>`,
            )
            .join('')}
        </select>
      </div>
      <div style="margin-top:6px;">
        <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-porting-pick-dir="${esc(role)}">手动浏览工程目录</button>
      </div>
      ${
        insp
          ? `<div class="of-setting-sub" style="margin-top:8px;">已关联 <strong>${esc(insp.packageName)}</strong> · 识别到 ${insp.partitionCount} 个分区</div>`
          : ''
      }
    </div>`;
}

function renderExternalFilesPanel(card: PortingCard): string {
  const cfg = card.config || {};
  const files = (Array.isArray(cfg.files) ? cfg.files : []) as ExternalFileItem[];

  return `
    <div class="of-kanban-panel">
      <div class="of-kanban-panel-title">外部文件（Overlay / 补丁 ZIP / 单文件）</div>
      <div style="margin-top:6px;">
        <button type="button" class="md3-btn md3-btn-filled md3-btn-sm" data-porting-add-external>+ 添加外部文件</button>
      </div>
      ${
        files.length === 0
          ? `<div class="of-setting-sub" style="margin-top:8px;">尚未挂载外部文件。</div>`
          : `<div class="of-kanban-ext-list">
              ${files
                .map(
                  (f, idx) => `
                <div class="of-kanban-ext-row">
                  <div style="flex:1; min-width:0;">
                    <div class="md3-mono" style="font-size:12px; word-break:break-all;">${esc(f.path)}</div>
                    <input type="text" class="md3-input" style="width:100%; height:28px; margin-top:4px; font-size:11.5px;"
                      placeholder="目标路径或用途说明（如 product/overlay/）"
                      data-porting-ext-target="${idx}" value="${esc(f.target || '')}" />
                  </div>
                  <button type="button" class="md3-btn md3-btn-danger md3-btn-sm" data-porting-ext-remove="${idx}">移</button>
                </div>`,
                )
                .join('')}
            </div>`
      }
    </div>`;
}

function renderPartitionDecisionPanel(board: PortingBoard, card: PortingCard): string {
  const cfg = card.config || {};
  const rows = (Array.isArray(cfg.rows) ? cfg.rows : []) as PortingPartitionDecisionRow[];
  const budgetBytes = Number(cfg.superBudgetBytes ?? board.superBudgetBytes ?? 0);
  const usedBytes = Number(board.superUsedBytes ?? 0);
  const overBudget = budgetBytes > 0 && usedBytes > budgetBytes;
  const resolved = resolveBoardInputPaths(board);

  return `
    <div class="of-kanban-panel">
      <div class="of-kanban-panel-title">双栏分区取舍与 Super 空间核算</div>
      <div class="of-setting-sub" style="margin-top:4px;">
        供体：<code>${esc(resolved.donorPath || resolved.gsiPath || '未配置')}</code><br />
        目标：<code>${esc(resolved.basePath || '未配置')}</code>
      </div>
      <div style="display:flex; gap:6px; flex-wrap:wrap; margin-top:8px;">
        <button type="button" class="md3-btn md3-btn-filled md3-btn-sm" data-porting-analyze-partitions>扫描双包分区表</button>
        <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-porting-apply-part-defaults ${rows.length === 0 ? 'disabled' : ''}>一键套用默认策略</button>
      </div>
      <div style="display:flex; align-items:center; gap:8px; flex-wrap:wrap; margin-top:8px;">
        <label class="of-setting-sub" for="porting-super-budget-mib">Super 上限 (MiB)：</label>
        <input id="porting-super-budget-mib" type="number" min="0" step="64" class="md3-input" style="width:110px; height:30px;"
          data-porting-super-budget value="${budgetBytes > 0 ? Math.round(budgetBytes / (1024 * 1024)) : ''}" placeholder="自动探测" />
        <span class="md3-mono" style="font-size:12px; ${overBudget ? 'color:var(--of-danger); font-weight:700;' : ''}">
          已选：${esc(formatBytes(usedBytes))}${budgetBytes > 0 ? ` / ${esc(formatBytes(budgetBytes))}` : ''}${overBudget ? '（超出上限！）' : ''}
        </span>
      </div>
      ${
        overBudget
          ? `<div class="of-alert-error" style="margin-top:8px; padding:8px 10px; font-size:11.5px;">
              <strong>Super 空间超限！</strong>建议瘦身顺序：① 将冗余分区（如 <code>product</code> / <code>my_preload</code>）设为「不用」② 启用「预装应用精简」卡片清理无用 APK ③ 在分区回打包中改用 <code>EROFS lz4hc,4</code> 压缩减小体积。
            </div>`
          : ''
      }
      ${
        rows.length === 0
          ? `<div class="of-setting-sub" style="margin-top:10px;">先在「输入」列配置供体/底包或 GSI，然后点击「扫描双包分区表」。</div>`
          : `<div class="of-kanban-table-wrap">
              <table class="of-table of-kanban-compact-table">
                <thead>
                  <tr><th>分区</th><th>供体</th><th>目标</th><th>取舍</th></tr>
                </thead>
                <tbody>
                  ${rows
                    .map(
                      (r, idx) => `
                    <tr>
                      <td>
                        <strong>${esc(r.name)}</strong>
                        ${r.inSuper ? '<span class="of-badge of-badge-scheme" style="margin-left:4px; font-size:10px;">super</span>' : ''}
                      </td>
                      <td class="md3-mono" style="font-size:11px;">${r.donorSizeBytes ? `${esc(formatBytes(r.donorSizeBytes))}${r.donorFs ? ` · ${esc(r.donorFs)}` : ''}` : '—'}</td>
                      <td class="md3-mono" style="font-size:11px;">${r.baseSizeBytes ? `${esc(formatBytes(r.baseSizeBytes))}${r.baseFs ? ` · ${esc(r.baseFs)}` : ''}` : '—'}</td>
                      <td>
                        <div class="of-kanban-part-seg">
                          ${(['donor', 'base', 'merge', 'drop'] as const)
                            .map((act) => {
                              const lbl =
                                act === 'donor' ? '供体' : act === 'base' ? '目标' : act === 'merge' ? '合并' : '不用';
                              return `<button type="button" class="${r.action === act ? 'active' : ''}" data-porting-part-idx="${idx}" data-porting-part-act="${act}">${lbl}</button>`;
                            })
                            .join('')}
                        </div>
                      </td>
                    </tr>`,
                    )
                    .join('')}
                </tbody>
              </table>
            </div>`
      }
    </div>`;
}

function renderPropMergePanel(app: OmniForgeApp, board: PortingBoard, card: PortingCard): string {
  const cfg = card.config || {};
  const resolved = resolveBoardInputPaths(board);
  const donorRoot = String(cfg.donorRoot || resolved.donorUnpacked || resolved.donorPath || '');
  const baseRoot = String(cfg.baseRoot || resolved.baseUnpacked || resolved.basePath || '');
  const groups = (Array.isArray(cfg.groups) ? cfg.groups : []) as string[];
  const items = (Array.isArray(cfg.items) ? cfg.items : []) as PortingPropDiffItem[];

  const groupFilter = app.portingPropGroupFilter;
  const search = app.portingPropSearch.trim().toLowerCase();
  const conflictsOnly = app.portingPropConflictsOnly;

  const filtered = items
    .map((it, origIdx) => ({ it, origIdx }))
    .filter(({ it }) => {
      if (groupFilter && it.group !== groupFilter) return false;
      if (conflictsOnly && it.kind !== 'conflict') return false;
      if (
        search &&
        !it.key.toLowerCase().includes(search) &&
        !(it.donorValue || '').toLowerCase().includes(search) &&
        !(it.baseValue || '').toLowerCase().includes(search)
      ) {
        return false;
      }
      return true;
    });

  const conflictTotal = items.filter((it) => it.kind === 'conflict').length;

  return `
    <div class="of-kanban-panel">
      <div class="of-kanban-panel-title">Prop 冲突合并与规则套用</div>
      <div class="of-setting-sub" style="margin-top:4px;">
        供体工程：<code>${esc(donorRoot || '未指定')}</code><br />
        目标工程：<code>${esc(baseRoot || '未指定')}</code>
      </div>
      <div style="display:flex; gap:6px; flex-wrap:wrap; margin-top:8px;">
        <button type="button" class="md3-btn md3-btn-filled md3-btn-sm" data-porting-analyze-props>扫描 Prop 差异</button>
        <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-porting-apply-prop-defaults ${items.length === 0 ? 'disabled' : ''}>套用默认规则（机型取目标 / 系统取供体）</button>
        <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-porting-prop-identity-base ${items.length === 0 ? 'disabled' : ''}>身份组全留目标 (product/fingerprint)</button>
        <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-porting-pick-prop-dir="donor">选供体目录</button>
        <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-porting-pick-prop-dir="base">选目标目录</button>
      </div>
      ${(() => {
        const presetRules = Array.isArray(cfg.presetRules)
          ? (cfg.presetRules as Array<{
              key?: string;
              choice?: string;
              customValue?: string;
              requireValue?: boolean;
              hint?: string;
            }>)
          : [];
        if (presetRules.length === 0) return '';
        return `<div style="margin-top:8px; padding:8px; border-radius:8px; background:var(--md-sys-color-surface-container-low); border:1px solid var(--of-border-subtle);">
            <div style="font-size:12px; font-weight:600; margin-bottom:6px;">预填 Prop 规则（N13 · 同步修改工作树所有 .prop 中同名定义）</div>
            ${presetRules
              .map(
                (pr, idx) => `
              <div style="margin-bottom:6px;">
                <div style="display:flex; justify-content:space-between; align-items:center; gap:6px;">
                  <code class="of-kanban-prop-key">${esc(pr.key || '')}</code>
                  <span class="of-badge of-badge-project" style="font-size:10px;">${pr.requireValue ? '必填（留空报错）' : '可选'}</span>
                </div>
                ${pr.hint ? `<div class="of-setting-sub" style="font-size:11px; margin-top:2px;">${esc(pr.hint)}</div>` : ''}
                <input type="text" class="md3-input md3-mono" style="width:100%; height:28px; margin-top:4px; font-size:12px;"
                  data-porting-prop-preset-val="${idx}" value="${esc(pr.customValue || '')}" placeholder="输入目标自定义值…" />
              </div>`,
              )
              .join('')}
          </div>`;
      })()}
      ${
        items.length > 0
          ? `<div style="display:flex; gap:6px; align-items:center; flex-wrap:wrap; margin-top:6px;">
              <input type="text" class="md3-input md3-mono" style="height:28px; width:160px; font-size:12px;" data-porting-prop-codename-input value="${esc(String(cfg.unifiedCodename || ''))}" placeholder="统一机型代号 (如 houji)…" />
              <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-porting-prop-unify-codename>一键统一各分区 device/product 代号</button>
            </div>`
          : ''
      }
      ${
        items.length > 0
          ? `<div style="display:flex; gap:6px; flex-wrap:wrap; align-items:center; margin-top:8px;">
              <select class="md3-select" style="height:30px; font-size:12px;" data-porting-prop-group>
                <option value="">全部文件组 (${groups.length})</option>
                ${groups.map((g) => `<option value="${esc(g)}" ${g === groupFilter ? 'selected' : ''}>${esc(g)}</option>`).join('')}
              </select>
              <input type="search" class="md3-input" style="height:30px; flex:1; min-width:120px; font-size:12px;"
                data-porting-prop-search placeholder="搜索键名或值…" value="${esc(app.portingPropSearch)}" />
              <label style="display:inline-flex; align-items:center; gap:4px; font-size:12px; cursor:pointer;">
                <input type="checkbox" data-porting-prop-conflicts-only ${conflictsOnly ? 'checked' : ''} />
                仅冲突 (${conflictTotal})
              </label>
            </div>
            <div class="of-setting-sub" style="margin-top:4px; display:flex; align-items:center; justify-content:space-between; gap:6px; flex-wrap:wrap;">
              <span>显示 ${Math.min(filtered.length, app.portingPropLimit)} / ${filtered.length} 条（共 ${items.length} 条差异）</span>
              ${
                filtered.length > app.portingPropLimit
                  ? `<span style="display:inline-flex; gap:4px;">
                      <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm of-kanban-mini-btn" data-porting-prop-more="200">显示更多 (+200)</button>
                      <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm of-kanban-mini-btn" data-porting-prop-more="all">显示全部</button>
                    </span>`
                  : ''
              }
            </div>
            <div class="of-kanban-prop-list">
              ${filtered
                .slice(0, app.portingPropLimit)
                .map(
                  ({ it, origIdx }) => `
                <div class="of-kanban-prop-item">
                  <div class="of-kanban-prop-head">
                    <code class="of-kanban-prop-key">${esc(it.key)}</code>
                    <span class="of-badge ${it.kind === 'conflict' ? 'of-badge-project' : 'of-badge-global'}" style="font-size:10px;">${esc(it.group)}</span>
                  </div>
                  <div class="of-kanban-prop-vals">
                    <div><span>供体：</span><code>${esc(it.donorValue || '（无）')}</code></div>
                    <div><span>目标：</span><code>${esc(it.baseValue || '（无）')}</code></div>
                  </div>
                  <div class="of-kanban-part-seg" style="margin-top:4px;">
                    ${(['donor', 'base', 'custom', 'delete'] as const)
                      .map((ch) => {
                        const lbl =
                          ch === 'donor' ? '取供体' : ch === 'base' ? '留目标' : ch === 'custom' ? '自定义' : '删除';
                        return `<button type="button" class="${it.choice === ch ? 'active' : ''}" data-porting-prop-idx="${origIdx}" data-porting-prop-choice="${ch}">${lbl}</button>`;
                      })
                      .join('')}
                  </div>
                  ${
                    it.choice === 'custom'
                      ? `<input type="text" class="md3-input" style="width:100%; height:28px; margin-top:4px; font-size:12px;"
                          data-porting-prop-custom="${origIdx}" value="${esc(it.customValue || '')}" placeholder="输入自定义值…" />`
                      : ''
                  }
                </div>`,
                )
                .join('')}
            </div>`
          : `<div class="of-setting-sub" style="margin-top:10px;">指定供体与目标已解包目录后点击「扫描 Prop 差异」。</div>`
      }
    </div>`;
}

function renderFeatureTogglePanel(app: OmniForgeApp, board: PortingBoard, card: PortingCard): string {
  const cfg = card.config || {};
  const resolved = resolveBoardInputPaths(board);
  const donorRoot = String(cfg.donorRoot || resolved.donorUnpacked || resolved.donorPath || '');
  const baseRoot = String(cfg.baseRoot || resolved.baseUnpacked || resolved.basePath || '');
  const items = (Array.isArray(cfg.items) ? cfg.items : []) as PortingFeatureDiffItem[];
  const search = app.portingFeatureSearch.trim().toLowerCase();

  const filtered = items
    .map((it, origIdx) => ({ it, origIdx }))
    .filter(({ it }) => !search || it.name.toLowerCase().includes(search) || it.file.toLowerCase().includes(search));

  return `
    <div class="of-kanban-panel">
      <div class="of-kanban-panel-title">特性开关（device_features / permissions / sysconfig）</div>
      <div style="display:flex; gap:6px; flex-wrap:wrap; margin-top:6px;">
        <button type="button" class="md3-btn md3-btn-filled md3-btn-sm" data-porting-analyze-features>扫描特性差异</button>
      </div>
      ${
        items.length > 0
          ? `<input type="search" class="md3-input" style="width:100%; height:30px; margin-top:8px; font-size:12px;"
              data-porting-feat-search placeholder="搜索特性名或 XML 文件名…" value="${esc(app.portingFeatureSearch)}" />
            <div class="of-setting-sub" style="margin-top:4px; display:flex; align-items:center; justify-content:space-between; gap:6px; flex-wrap:wrap;">
              <span>显示 ${Math.min(filtered.length, app.portingFeatureLimit)} / ${filtered.length} 项</span>
              ${
                filtered.length > app.portingFeatureLimit
                  ? `<span style="display:inline-flex; gap:4px;">
                      <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm of-kanban-mini-btn" data-porting-feat-more="200">显示更多 (+200)</button>
                      <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm of-kanban-mini-btn" data-porting-feat-more="all">显示全部</button>
                    </span>`
                  : ''
              }
            </div>
            <div class="of-kanban-prop-list" style="margin-top:6px;">
              ${filtered
                .slice(0, app.portingFeatureLimit)
                .map(
                  ({ it, origIdx }) => `
                <div class="of-kanban-prop-item">
                  <div class="of-kanban-prop-head">
                    <code class="of-kanban-prop-key">${esc(it.name)}</code>
                    <span class="of-badge of-badge-global" style="font-size:10px;">${esc(it.category)}</span>
                  </div>
                  <div class="of-setting-sub" style="font-size:11px;">${esc(it.file)} · 供体=${esc(it.donorValue || '无')} / 目标=${esc(it.baseValue || '无')}</div>
                  <div class="of-kanban-part-seg" style="margin-top:4px;">
                    ${(['donor', 'base', 'disable'] as const)
                      .map((ch) => {
                        const lbl = ch === 'donor' ? '启用供体' : ch === 'base' ? '保留目标' : '禁用移除';
                        return `<button type="button" class="${it.choice === ch ? 'active' : ''}" data-porting-feat-idx="${origIdx}" data-porting-feat-choice="${ch}">${lbl}</button>`;
                      })
                      .join('')}
                  </div>
                </div>`,
                )
                .join('')}
            </div>`
          : `<div class="of-setting-sub" style="margin-top:8px;">点击「扫描特性差异」对比供体与目标（${esc(donorRoot || '未指定')} vs ${esc(baseRoot || '未指定')}）。</div>`
      }
    </div>`;
}

export function bindPortingPanelEvents(app: OmniForgeApp, root: HTMLElement): void {
  const applyInspectedInput = async (sourcePath: string, role: string, targetBoardId: string, targetCardId: string) => {
    const res = await Backend.inspectPortingInput(sourcePath, role);
    if (!res.ok || !res.data) {
      if (res.error) app.showError(res.error);
      return;
    }
    if ((app.getActivePortingBoard()?.id || '') !== targetBoardId) return;
    const insp = res.data;
    app.mutateActivePortingBoard((b) => {
      if (b.id !== targetBoardId) return;
      const card = b.cards.find((c) => c.id === targetCardId);
      if (!card) return;
      card.config = {
        ...card.config,
        role,
        sourcePath: insp.sourcePath,
        unpackedRoot:
          insp.unpackedRoot || (insp.kind === 'directory' ? insp.sourcePath : card.config.unpackedRoot || ''),
        inspection: insp,
      };
      if (role === 'donor' && insp.model) b.donorModel = insp.model;
      if (role === 'base' && insp.model) b.targetModel = insp.model;
      if (role === 'base' && insp.superBudgetBytes && insp.superBudgetBytes > 0) {
        b.superBudgetBytes = insp.superBudgetBytes;
      }
      if (role === 'gsi') {
        card.subtitle = `${insp.arch || 'GSI'} · ${insp.abType || insp.filesystem || ''} · ${formatBytes(insp.totalBytes || 0)}`;
      } else {
        const parts = [insp.packageName, insp.model, insp.version, `${insp.partitionCount} 分区`].filter(Boolean);
        card.subtitle = parts.join(' · ');
      }
      if (card.enabled) card.status = 'configured';
    });
  };

  root.querySelectorAll<HTMLButtonElement>('[data-porting-pick-file]').forEach((btn) => {
    btn.addEventListener('click', async () => {
      const role = btn.dataset.portingPickFile || 'donor';
      const targetBoardId = app.getActivePortingBoard()?.id || '';
      const targetCardId = app.portingSelectedCardId;
      const picked = await Backend.pickPortingInputFile(role === 'gsi' ? 'gsi' : 'firmware');
      if (!picked.ok) {
        if (picked.error) app.showError(picked.error);
        return;
      }
      if (!picked.data || (app.getActivePortingBoard()?.id || '') !== targetBoardId) return;
      await applyInspectedInput(picked.data, role, targetBoardId, targetCardId);
    });
  });

  root.querySelectorAll<HTMLButtonElement>('[data-porting-pick-dir]').forEach((btn) => {
    btn.addEventListener('click', async () => {
      const role = btn.dataset.portingPickDir || 'donor';
      const targetBoardId = app.getActivePortingBoard()?.id || '';
      const targetCardId = app.portingSelectedCardId;
      const picked = await Backend.pickDirectoryDialog(
        '选择已解包固件工程目录',
        app.state?.settings.paths.projectsDir || '',
      );
      if (!picked.ok) {
        if (picked.error) app.showError(picked.error);
        return;
      }
      if (!picked.data || (app.getActivePortingBoard()?.id || '') !== targetBoardId) return;
      await applyInspectedInput(picked.data, role, targetBoardId, targetCardId);
    });
  });

  root.querySelectorAll<HTMLSelectElement>('[data-porting-pick-existing-ws]').forEach((sel) => {
    sel.addEventListener('change', async () => {
      const val = sel.value;
      const role = sel.dataset.portingPickExistingWs || 'donor';
      const targetBoardId = app.getActivePortingBoard()?.id || '';
      const targetCardId = app.portingSelectedCardId;
      if (!val) return;
      await applyInspectedInput(val, role, targetBoardId, targetCardId);
    });
  });

  root.querySelectorAll<HTMLButtonElement>('[data-porting-unpack-input]').forEach((btn) => {
    btn.addEventListener('click', async () => {
      const role = btn.dataset.portingUnpackInput || 'donor';
      const active = app.getActivePortingBoard();
      const card = active?.cards.find((c) => c.id === app.portingSelectedCardId);
      const srcPath = String(card?.config?.sourcePath || '');
      if (!srcPath) return;
      const insp = card?.config?.inspection as PortingInputInspection | undefined;
      let allowInc = false;
      if (insp?.isIncremental) {
        const reasons = (insp.incrementalReasons ?? []).map((r) => `- ${r}`).join('\n');
        const ok = window.confirm(
          `当前导入的是增量 / 差分 payload.bin，合并/提取结果不保证完整，建议更换全量包。\n\nManifest 判断依据：\n${reasons || `manifest.minor_version = ${insp.minorVersion ?? 0}`}\n\n确定仍要坚持继续解包建工程吗？`,
        );
        if (!ok) return;
        allowInc = true;
      }
      const res = allowInc
        ? await Backend.unpackPortingInputAllowIncremental(srcPath, role, true)
        : await Backend.unpackPortingInput(srcPath, role);
      if (!res.ok) {
        if (res.error) app.showError(res.error);
        return;
      }
      if (res.data) {
        app.showNotice(`已提交后台解包任务（${res.data}），完成后可在「选择已解包目录」或工作区下拉列表中直接挂载。`);
      }
    });
  });

  root.querySelectorAll<HTMLButtonElement>('[data-porting-proj-role]').forEach((btn) => {
    btn.addEventListener('click', () => {
      const role = btn.dataset.portingProjRole || 'donor';
      const cardId = app.portingSelectedCardId;
      app.mutateActivePortingBoard((b) => {
        const card = b.cards.find((c) => c.id === cardId);
        if (card) card.config = { ...card.config, role };
      });
    });
  });

  // External files
  root.querySelector('[data-porting-add-external]')?.addEventListener('click', async () => {
    const targetBoardId = app.getActivePortingBoard()?.id || '';
    const targetCardId = app.portingSelectedCardId;
    const picked = await Backend.pickPortingInputFile('external');
    if (!picked.ok) {
      if (picked.error) app.showError(picked.error);
      return;
    }
    if (!picked.data || (app.getActivePortingBoard()?.id || '') !== targetBoardId) return;
    app.mutateActivePortingBoard((b) => {
      if (b.id !== targetBoardId) return;
      const card = b.cards.find((c) => c.id === targetCardId);
      if (!card) return;
      const files = (Array.isArray(card.config.files) ? [...card.config.files] : []) as ExternalFileItem[];
      files.push({ path: picked.data, target: '' });
      card.config = { ...card.config, files };
      card.subtitle = `已挂载 ${files.length} 个外部文件`;
      if (card.enabled) card.status = 'configured';
    });
  });

  root.querySelectorAll<HTMLInputElement>('[data-porting-ext-target]').forEach((inp) => {
    inp.addEventListener('change', () => {
      const idx = Number(inp.dataset.portingExtTarget);
      const cardId = app.portingSelectedCardId;
      app.mutateActivePortingBoard((b) => {
        const card = b.cards.find((c) => c.id === cardId);
        if (!card || !Array.isArray(card.config.files)) return;
        const files = [...(card.config.files as ExternalFileItem[])];
        if (files[idx]) files[idx] = { ...files[idx], target: inp.value.trim() };
        card.config = { ...card.config, files };
      });
    });
  });

  root.querySelectorAll<HTMLButtonElement>('[data-porting-ext-remove]').forEach((btn) => {
    btn.addEventListener('click', () => {
      const idx = Number(btn.dataset.portingExtRemove);
      const cardId = app.portingSelectedCardId;
      app.mutateActivePortingBoard((b) => {
        const card = b.cards.find((c) => c.id === cardId);
        if (!card || !Array.isArray(card.config.files)) return;
        const files = (card.config.files as ExternalFileItem[]).filter((_, i) => i !== idx);
        card.config = { ...card.config, files };
        card.subtitle = files.length ? `已挂载 ${files.length} 个外部文件` : '';
      });
    });
  });

  // Partition decision
  root.querySelector('[data-porting-analyze-partitions]')?.addEventListener('click', async () => {
    const active = app.getActivePortingBoard();
    if (!active) return;
    const targetBoardId = active.id;
    const targetCardId = app.portingSelectedCardId;
    const { donorPath, basePath, gsiPath } = resolveBoardInputPaths(active);
    if (!donorPath && !basePath && !gsiPath) {
      app.showError({ code: 'OF-1005', userMessage: '请先在「输入」列中至少配置供体、底包或 GSI。' });
      return;
    }
    const res = await Backend.analyzePortingPartitions(donorPath, basePath, gsiPath, active.portType);
    if (!res.ok || !res.data) {
      if (res.error) app.showError(res.error);
      return;
    }
    if ((app.getActivePortingBoard()?.id || '') !== targetBoardId) return;
    const plan = res.data;
    app.mutateActivePortingBoard((b) => {
      if (b.id !== targetBoardId) return;
      const card = b.cards.find((c) => c.id === targetCardId);
      if (!card) return;
      const budget = plan.superBudgetBytes || b.superBudgetBytes || 0;
      card.config = { ...card.config, rows: plan.rows, superBudgetBytes: budget };
      recalcBoardSuperFromRows(b, plan.rows, budget);
      const donorCount = plan.rows.filter((r) => r.action === 'donor').length;
      const baseCount = plan.rows.filter((r) => r.action === 'base').length;
      card.subtitle = `${plan.rows.length} 分区（供体 ${donorCount} · 目标 ${baseCount}）`;
      if (card.enabled) card.status = 'configured';
    });
  });

  root.querySelector('[data-porting-apply-part-defaults]')?.addEventListener('click', () => {
    const cardId = app.portingSelectedCardId;
    app.mutateActivePortingBoard((b) => {
      const card = b.cards.find((c) => c.id === cardId);
      if (!card || !Array.isArray(card.config.rows)) return;
      const rows = (card.config.rows as PortingPartitionDecisionRow[]).map((r) => {
        let act: PortingPartitionDecisionRow['action'] = 'base';
        if (b.portType === 'gsi') {
          act = r.name === 'system' && r.donorSizeBytes ? 'donor' : r.baseSizeBytes ? 'base' : 'drop';
        } else if (DONOR_DEFAULT_PARTS.has(r.name)) {
          act = r.donorSizeBytes ? 'donor' : r.baseSizeBytes ? 'base' : 'drop';
        } else {
          act = r.baseSizeBytes ? 'base' : r.donorSizeBytes ? 'donor' : 'drop';
        }
        return { ...r, action: act };
      });
      const budget = Number(card.config.superBudgetBytes ?? b.superBudgetBytes ?? 0);
      recalcBoardSuperFromRows(b, rows, budget);
      card.config = { ...card.config, rows };
      const donorCount = rows.filter((r) => r.action === 'donor').length;
      const baseCount = rows.filter((r) => r.action === 'base').length;
      card.subtitle = `${rows.length} 分区（供体 ${donorCount} · 目标 ${baseCount}）`;
    });
  });

  root.querySelector<HTMLInputElement>('[data-porting-super-budget]')?.addEventListener('change', (ev) => {
    const mib = Number((ev.currentTarget as HTMLInputElement).value);
    const bytes = Number.isFinite(mib) && mib > 0 ? Math.round(mib * 1024 * 1024) : 0;
    const cardId = app.portingSelectedCardId;
    app.mutateActivePortingBoard((b) => {
      const card = b.cards.find((c) => c.id === cardId);
      if (!card) return;
      const rows = (Array.isArray(card.config.rows) ? card.config.rows : []) as PortingPartitionDecisionRow[];
      card.config = { ...card.config, superBudgetBytes: bytes };
      recalcBoardSuperFromRows(b, rows, bytes);
    });
  });

  root.querySelectorAll<HTMLButtonElement>('[data-porting-part-idx]').forEach((btn) => {
    btn.addEventListener('click', () => {
      const idx = Number(btn.dataset.portingPartIdx);
      const act = btn.dataset.portingPartAct as PortingPartitionDecisionRow['action'];
      const cardId = app.portingSelectedCardId;
      app.mutateActivePortingBoard((b) => {
        const card = b.cards.find((c) => c.id === cardId);
        if (!card || !Array.isArray(card.config.rows)) return;
        const rows = [...(card.config.rows as PortingPartitionDecisionRow[])];
        if (!rows[idx]) return;
        rows[idx] = { ...rows[idx], action: act };
        const budget = Number(card.config.superBudgetBytes ?? b.superBudgetBytes ?? 0);
        recalcBoardSuperFromRows(b, rows, budget);
        card.config = { ...card.config, rows };
        const donorCount = rows.filter((r) => r.action === 'donor').length;
        const baseCount = rows.filter((r) => r.action === 'base').length;
        card.subtitle = `${rows.length} 分区（供体 ${donorCount} · 目标 ${baseCount}）`;
      });
    });
  });

  // Prop merge
  root.querySelectorAll<HTMLButtonElement>('[data-porting-pick-prop-dir]').forEach((btn) => {
    btn.addEventListener('click', async () => {
      const side = btn.dataset.portingPickPropDir === 'base' ? 'baseRoot' : 'donorRoot';
      const targetBoardId = app.getActivePortingBoard()?.id || '';
      const targetCardId = app.portingSelectedCardId;
      const picked = await Backend.pickDirectoryDialog(
        '选择已解包工程目录',
        app.state?.settings.paths.projectsDir || '',
      );
      if (!picked.ok || !picked.data || (app.getActivePortingBoard()?.id || '') !== targetBoardId) return;
      app.mutateActivePortingBoard((b) => {
        if (b.id !== targetBoardId) return;
        const card = b.cards.find((c) => c.id === targetCardId);
        if (card) card.config = { ...card.config, [side]: picked.data };
      });
    });
  });

  root.querySelector('[data-porting-analyze-props]')?.addEventListener('click', async () => {
    const active = app.getActivePortingBoard();
    const card = active?.cards.find((c) => c.id === app.portingSelectedCardId);
    if (!active || !card) return;
    const targetBoardId = active.id;
    const targetCardId = card.id;
    const resolved = resolveBoardInputPaths(active);
    const donorRoot = String(card.config.donorRoot || resolved.donorUnpacked || resolved.donorPath || '');
    const baseRoot = String(card.config.baseRoot || resolved.baseUnpacked || resolved.basePath || '');
    const res = await Backend.analyzePortingProps(donorRoot, baseRoot);
    if (!res.ok || !res.data) {
      if (res.error) app.showError(res.error);
      return;
    }
    if ((app.getActivePortingBoard()?.id || '') !== targetBoardId) return;
    const rep = res.data;
    app.mutateActivePortingBoard((b) => {
      if (b.id !== targetBoardId) return;
      const target = b.cards.find((c) => c.id === targetCardId);
      if (!target) return;
      target.config = {
        ...target.config,
        donorRoot,
        baseRoot,
        groups: rep.groups,
        items: rep.items,
      };
      target.subtitle = `${rep.conflictCount} 个冲突键 · 共 ${rep.items.length} 项差异`;
      if (target.enabled) target.status = 'configured';
    });
  });

  root.querySelector('[data-porting-apply-prop-defaults]')?.addEventListener('click', () => {
    const cardId = app.portingSelectedCardId;
    app.mutateActivePortingBoard((b) => {
      const card = b.cards.find((c) => c.id === cardId);
      if (!card || !Array.isArray(card.config.items)) return;
      const items = (card.config.items as PortingPropDiffItem[]).map((it) => ({
        ...it,
        choice: it.suggestedChoice,
      }));
      card.config = { ...card.config, items };
    });
  });

  root.querySelector('[data-porting-prop-identity-base]')?.addEventListener('click', () => {
    const cardId = app.portingSelectedCardId;
    const isIdentityKey = (k: string) => {
      const low = k.toLowerCase();
      return (
        low.startsWith('ro.product.') ||
        low.includes('.fingerprint') ||
        low === 'ro.build.product' ||
        low === 'ro.build.flavor' ||
        low === 'ro.build.device'
      );
    };
    let count = 0;
    app.mutateActivePortingBoard((b) => {
      const card = b.cards.find((c) => c.id === cardId);
      if (!card || !Array.isArray(card.config.items)) return;
      const items = (card.config.items as PortingPropDiffItem[]).map((it) => {
        if (isIdentityKey(it.key) && it.baseValue) {
          count++;
          return { ...it, choice: 'base' as const };
        }
        return it;
      });
      card.config = { ...card.config, items };
    });
    app.showNotice(`已将 ${count} 项机型身份与指纹属性（ro.product.* / fingerprint）锁定为目标底包值。`);
  });

  root.querySelector<HTMLInputElement>('[data-porting-prop-codename-input]')?.addEventListener('input', (ev) => {
    const val = (ev.currentTarget as HTMLInputElement).value;
    const b = app.getActivePortingBoard();
    const card = b?.cards.find((c) => c.id === app.portingSelectedCardId);
    if (card && b) {
      card.config = { ...card.config, unifiedCodename: val };
      app.markPortingBoardDirty(b.id);
      app.schedulePortingAutoSave();
    }
  });

  root.querySelector('[data-porting-prop-unify-codename]')?.addEventListener('click', () => {
    const inp = root.querySelector<HTMLInputElement>('[data-porting-prop-codename-input]');
    const codename = (inp?.value || '').trim();
    if (!codename) {
      app.showNotice('请先输入目标统一机型代号（如 houji / vermeer）。');
      return;
    }
    const cardId = app.portingSelectedCardId;
    const codenameKeys = new Set([
      'ro.build.product',
      'ro.product.device',
      'ro.product.system.device',
      'ro.product.vendor.device',
      'ro.product.product.device',
      'ro.product.odm.device',
      'ro.product.system_ext.device',
      'ro.product.name',
      'ro.product.system.name',
    ]);
    let updated = 0;
    app.mutateActivePortingBoard((b) => {
      const card = b.cards.find((c) => c.id === cardId);
      if (!card || !Array.isArray(card.config.items)) return;
      const items = (card.config.items as PortingPropDiffItem[]).map((it) => {
        if (codenameKeys.has(it.key)) {
          updated++;
          return { ...it, choice: 'custom' as const, customValue: codename };
        }
        return it;
      });
      card.config = { ...card.config, unifiedCodename: codename, items };
    });
    if (updated === 0) {
      app.showNotice(`未在当前扫描差异中命中 ro.product.*.device 等 9 个代号键（可能未扫描对应分区或两包原本一致）。`);
    } else {
      app.showNotice(`已将 ${updated} 项代号相关属性统一自定义为「${codename}」。`);
    }
  });

  root.querySelector<HTMLSelectElement>('[data-porting-prop-group]')?.addEventListener('change', (ev) => {
    app.portingPropGroupFilter = (ev.currentTarget as HTMLSelectElement).value;
    app.render();
  });

  root.querySelector<HTMLInputElement>('[data-porting-prop-search]')?.addEventListener('input', (ev) => {
    const el = ev.currentTarget as HTMLInputElement;
    const start = el.selectionStart ?? el.value.length;
    const end = el.selectionEnd ?? el.value.length;
    app.portingPropSearch = el.value;
    if (app.imeComposing) return;
    app.render();
    const inp = document.querySelector<HTMLInputElement>('[data-porting-prop-search]');
    if (inp) {
      inp.focus();
      inp.setSelectionRange(start, end);
    }
  });

  root.querySelector<HTMLInputElement>('[data-porting-prop-conflicts-only]')?.addEventListener('change', (ev) => {
    app.portingPropConflictsOnly = (ev.currentTarget as HTMLInputElement).checked;
    app.render();
  });

  root.querySelectorAll<HTMLButtonElement>('[data-porting-prop-more]').forEach((btn) => {
    btn.addEventListener('click', () => {
      const mode = btn.dataset.portingPropMore;
      app.portingPropLimit = mode === 'all' ? Number.MAX_SAFE_INTEGER : app.portingPropLimit + 200;
      app.render();
    });
  });

  root.querySelectorAll<HTMLButtonElement>('[data-porting-feat-more]').forEach((btn) => {
    btn.addEventListener('click', () => {
      const mode = btn.dataset.portingFeatMore;
      app.portingFeatureLimit = mode === 'all' ? Number.MAX_SAFE_INTEGER : app.portingFeatureLimit + 200;
      app.render();
    });
  });

  root.querySelectorAll<HTMLButtonElement>('[data-porting-prop-idx]').forEach((btn) => {
    btn.addEventListener('click', () => {
      const idx = Number(btn.dataset.portingPropIdx);
      const ch = btn.dataset.portingPropChoice as PortingPropDiffItem['choice'];
      const cardId = app.portingSelectedCardId;
      app.mutateActivePortingBoard((b) => {
        const card = b.cards.find((c) => c.id === cardId);
        if (!card || !Array.isArray(card.config.items)) return;
        const items = [...(card.config.items as PortingPropDiffItem[])];
        if (!items[idx]) return;
        items[idx] = { ...items[idx], choice: ch };
        card.config = { ...card.config, items };
      });
    });
  });

  root.querySelectorAll<HTMLInputElement>('[data-porting-prop-preset-val]').forEach((inp) => {
    inp.addEventListener('input', () => {
      const idx = Number(inp.dataset.portingPropPresetVal);
      const cardId = app.portingSelectedCardId;
      const active = app.getActivePortingBoard();
      const card = active?.cards.find((c) => c.id === cardId);
      if (!active || !card || !Array.isArray(card.config.presetRules)) return;
      const rules = [...(card.config.presetRules as Array<Record<string, unknown>>)];
      if (!rules[idx]) return;
      rules[idx] = { ...rules[idx], customValue: inp.value };
      card.config = { ...card.config, presetRules: rules };
      app.markPortingBoardDirty(active.id);
      app.schedulePortingAutoSave(active.id);
    });
  });

  root.querySelectorAll<HTMLInputElement>('[data-porting-prop-custom]').forEach((inp) => {
    inp.addEventListener('input', () => {
      const idx = Number(inp.dataset.portingPropCustom);
      const cardId = app.portingSelectedCardId;
      const active = app.getActivePortingBoard();
      const card = active?.cards.find((c) => c.id === cardId);
      if (!active || !card || !Array.isArray(card.config.items)) return;
      const items = [...(card.config.items as PortingPropDiffItem[])];
      if (!items[idx]) return;
      items[idx] = { ...items[idx], customValue: inp.value };
      card.config = { ...card.config, items };
      app.markPortingBoardDirty(active.id);
      app.schedulePortingAutoSave(active.id);
    });
  });

  // Feature toggle
  root.querySelector('[data-porting-analyze-features]')?.addEventListener('click', async () => {
    const active = app.getActivePortingBoard();
    const card = active?.cards.find((c) => c.id === app.portingSelectedCardId);
    if (!active || !card) return;
    const targetBoardId = active.id;
    const targetCardId = card.id;
    const resolved = resolveBoardInputPaths(active);
    const donorRoot = String(card.config.donorRoot || resolved.donorUnpacked || resolved.donorPath || '');
    const baseRoot = String(card.config.baseRoot || resolved.baseUnpacked || resolved.basePath || '');
    const res = await Backend.analyzePortingFeatures(donorRoot, baseRoot);
    if (!res.ok || !res.data) {
      if (res.error) app.showError(res.error);
      return;
    }
    if ((app.getActivePortingBoard()?.id || '') !== targetBoardId) return;
    const rep = res.data;
    app.mutateActivePortingBoard((b) => {
      if (b.id !== targetBoardId) return;
      const target = b.cards.find((c) => c.id === targetCardId);
      if (!target) return;
      target.config = { ...target.config, donorRoot, baseRoot, items: rep.items };
      target.subtitle = `${rep.totalItems} 项特性差异（${rep.conflictCount} 项冲突）`;
      if (target.enabled) target.status = 'configured';
    });
  });

  root.querySelector<HTMLInputElement>('[data-porting-feat-search]')?.addEventListener('input', (ev) => {
    const el = ev.currentTarget as HTMLInputElement;
    const start = el.selectionStart ?? el.value.length;
    const end = el.selectionEnd ?? el.value.length;
    app.portingFeatureSearch = el.value;
    if (app.imeComposing) return;
    app.render();
    const inp = document.querySelector<HTMLInputElement>('[data-porting-feat-search]');
    if (inp) {
      inp.focus();
      inp.setSelectionRange(start, end);
    }
  });

  root.querySelectorAll<HTMLButtonElement>('[data-porting-feat-idx]').forEach((btn) => {
    btn.addEventListener('click', () => {
      const idx = Number(btn.dataset.portingFeatIdx);
      const ch = btn.dataset.portingFeatChoice as PortingFeatureDiffItem['choice'];
      const cardId = app.portingSelectedCardId;
      app.mutateActivePortingBoard((b) => {
        const card = b.cards.find((c) => c.id === cardId);
        if (!card || !Array.isArray(card.config.items)) return;
        const items = [...(card.config.items as PortingFeatureDiffItem[])];
        if (!items[idx]) return;
        items[idx] = { ...items[idx], choice: ch };
        card.config = { ...card.config, items };
      });
    });
  });
}
