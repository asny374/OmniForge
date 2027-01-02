import { Backend } from '../bridge/backend';
import type { OmniForgeApp } from '../main';
import type {
  PortingBoard,
  PortingCard,
  PortingCardStatus,
  PortingCatalogEntry,
  PortingColumnId,
  PortingType,
} from '../types/models';
import { esc, formatBytes } from '../ui/format';
import { bindPortingPanelEvents, renderPortingCardPanelHtml } from './portingPanels';
import { bindModifyOrOutputPanelEvents, renderModifyOrOutputPanelHtml } from './portingModifyOutputPanels';
import {
  bindPortingShareModalEvents,
  bindReleaseNotesPanelEvents,
  renderPortingShareModalHtml,
  renderReleaseNotesPanelHtml,
} from './portingShare';
import { bindPortingPresetsEvents, renderPortingPresetsModalHtml } from './portingPresets';
import {
  bindFlashTemplatesEvents,
  bindKnowledgeBaseEvents,
  bindStructuredReleaseNotesEvents,
  bindVintfAlignEvents,
  renderFlashTemplatesCard,
  renderKnowledgeBaseCollapsible,
  renderStructuredReleaseNotesCard,
  renderVintfAlignCard,
} from './proPanels';

export const PORTING_COLUMNS: { id: PortingColumnId; label: string; hint: string }[] = [
  { id: 'input', label: '输入', hint: '供体包 / 底包 / GSI / 已有工程' },
  { id: 'decision', label: '决策', hint: '分区取舍 / Prop 合并 / 特性开关' },
  { id: 'modify', label: '修改', hint: '补丁 / fstab / VINTF / SELinux / Root' },
  { id: 'output', label: '输出', hint: 'Super 重组 / AVB / 导出 / 发布说明' },
];

const PORT_TYPE_OPTIONS: { id: PortingType; label: string }[] = [
  { id: 'same_brand', label: '同品牌' },
  { id: 'cross_brand', label: '跨品牌' },
  { id: 'gsi', label: 'GSI' },
  { id: 'blank', label: '空白' },
];

function cardStatusMeta(status: PortingCardStatus): { label: string; cls: string } {
  switch (status) {
    case 'configured':
      return { label: '已配置', cls: 'of-kanban-chip-configured' };
    case 'running':
      return { label: '运行中', cls: 'of-kanban-chip-running' };
    case 'succeeded':
      return { label: '完成', cls: 'of-kanban-chip-ok' };
    case 'failed':
      return { label: '失败', cls: 'of-kanban-chip-fail' };
    case 'skipped':
      return { label: '已跳过', cls: 'of-kanban-chip-skipped' };
    default:
      return { label: '未配置', cls: 'of-kanban-chip-unconfigured' };
  }
}

function defaultCardSubtitle(card: PortingCard, catalog: PortingCatalogEntry[]): string {
  if (card.subtitle && card.subtitle.trim()) return card.subtitle;
  if (!card.enabled) return '已禁用，顺序执行时将跳过此卡片';
  const entry = catalog.find((c) => c.type === card.type);
  return entry?.shortDesc || '点击卡片打开右侧详情面板配置参数';
}

const PORTING_COMBOS_STORAGE_KEY = 'omniforge.porting.combos.v1';

export interface PortingCardCombo {
  id: string;
  name: string;
  builtin?: boolean;
  cards: Omit<PortingCard, 'id'>[];
}

const BUILTIN_PORTING_COMBOS: PortingCardCombo[] = [
  {
    id: 'builtin-cross-align',
    name: '跨品牌底层对齐组（fstab + VINTF + SELinux）',
    builtin: true,
    cards: [
      {
        type: 'modify_fstab',
        column: 'modify',
        title: 'fstab 对齐',
        subtitle: '默认关闭 AVB 校验标志',
        status: 'configured',
        enabled: true,
        config: { disableAvb: true, disableEnc: false, convertFs: '' },
      },
      {
        type: 'modify_vintf',
        column: 'modify',
        title: 'VINTF 处理',
        subtitle: '补齐缺失 HAL manifest',
        status: 'configured',
        enabled: true,
        config: { mergeMissingHals: true, relaxMatrix: false },
      },
      {
        type: 'modify_selinux',
        column: 'modify',
        title: 'SELinux 配置',
        subtitle: '开启 permissive 便于首次点亮排查',
        status: 'configured',
        enabled: true,
        config: { permissive: true },
      },
    ],
  },
  {
    id: 'builtin-gsi-release',
    name: 'GSI 收尾输出组（AVB flags=3 + 导出镜像 + 发布说明）',
    builtin: true,
    cards: [
      {
        type: 'output_avb',
        column: 'output',
        title: 'AVB 重签',
        subtitle: '关闭 verity / verification（flags=3）',
        status: 'configured',
        enabled: true,
        config: { mode: 'vbmeta', flags: '3' },
      },
      {
        type: 'output_export_images',
        column: 'output',
        title: '导出分区镜像',
        subtitle: '导出修改后的分区 .img',
        status: 'configured',
        enabled: true,
        config: {},
      },
      {
        type: 'output_release_notes',
        column: 'output',
        title: '发布说明生成',
        subtitle: '硬件点亮清单与已知问题',
        status: 'configured',
        enabled: true,
        config: {},
      },
    ],
  },
];

export function loadPortingCombos(): PortingCardCombo[] {
  try {
    const raw = typeof localStorage !== 'undefined' ? localStorage.getItem(PORTING_COMBOS_STORAGE_KEY) : null;
    if (!raw) return BUILTIN_PORTING_COMBOS;
    const custom = JSON.parse(raw) as PortingCardCombo[];
    if (!Array.isArray(custom)) return BUILTIN_PORTING_COMBOS;
    return [...BUILTIN_PORTING_COMBOS, ...custom.filter((c) => c && c.id && c.name && Array.isArray(c.cards))];
  } catch {
    return BUILTIN_PORTING_COMBOS;
  }
}

function saveUserPortingCombos(customCombos: PortingCardCombo[]): void {
  try {
    if (typeof localStorage !== 'undefined') {
      localStorage.setItem(PORTING_COMBOS_STORAGE_KEY, JSON.stringify(customCombos));
    }
  } catch {
    // Ignore storage quota errors
  }
}

function cardMatchesSearch(card: PortingCard, query: string): boolean {
  if (!query) return true;
  const q = query.toLowerCase();
  return (
    card.title.toLowerCase().includes(q) ||
    card.type.toLowerCase().includes(q) ||
    (card.subtitle || '').toLowerCase().includes(q) ||
    (card.note || '').toLowerCase().includes(q)
  );
}

function buildOrderWarnings(board: PortingBoard): string[] {
  const warnings: string[] = [];
  const enabledCards = PORTING_COLUMNS.flatMap((col) => board.cards.filter((c) => c.column === col.id && c.enabled));
  const hasInput = enabledCards.some((c) => c.type.startsWith('input_'));
  const hasOutput = enabledCards.some((c) => c.type.startsWith('output_') && c.type !== 'output_release_notes');
  if (hasOutput && !hasInput) {
    warnings.push('提示：当前启用的流程包含输出卡片，但未添加或启用输入卡片（不拦截，可按需调整）。');
  }
  return warnings;
}

function renderCardDrawerHtml(app: OmniForgeApp, active: PortingBoard, selectedCard: PortingCard): string {
  const catalog = app.portingCatalog;
  return `
    <aside class="of-kanban-drawer md3-card" aria-label="卡片详情面板">
      <div class="md3-card-header">
        <div>
          <h3 class="md3-card-title">${esc(selectedCard.title)}</h3>
          <p class="md3-card-desc md3-mono">${esc(selectedCard.type)} · ${esc(selectedCard.id)}</p>
        </div>
        <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-porting-action="close-drawer">关闭</button>
      </div>

      <div class="of-kanban-drawer-body">
        <div class="of-setting-row">
          <div style="flex:1; min-width:0;">
            <label class="of-setting-label" for="porting-card-title">卡片标题</label>
            <input id="porting-card-title" type="text" class="md3-input" style="width:100%; margin-top:6px;"
              data-porting-drawer-field="title" value="${esc(selectedCard.title)}" />
          </div>
        </div>

        <div class="of-setting-row">
          <div style="flex:1; min-width:0;">
            <label class="of-setting-label" for="porting-card-col">所在列（决定执行顺序）</label>
            <select id="porting-card-col" class="md3-select" style="width:100%; margin-top:6px;" data-porting-drawer-field="column">
              ${PORTING_COLUMNS.map(
                (c) =>
                  `<option value="${c.id}" ${c.id === selectedCard.column ? 'selected' : ''}>${esc(c.label)}列</option>`,
              ).join('')}
            </select>
          </div>
        </div>

        <div class="of-setting-row">
          <div>
            <div class="of-setting-label">启用此卡片</div>
            <div class="of-setting-sub">关闭后将标为「已跳过」，点击「运行全部」时自动跳过。</div>
          </div>
          <label class="md3-switch">
            <input type="checkbox" data-porting-drawer-field="enabled" ${selectedCard.enabled ? 'checked' : ''} ${selectedCard.status === 'running' ? 'disabled' : ''} />
            <span class="md3-switch-track"></span>
            <span class="md3-switch-thumb"></span>
          </label>
        </div>

        <div class="of-setting-row">
          <div style="flex:1; min-width:0;">
            <label class="of-setting-label" for="porting-card-note">卡片备注（为什么这么配，分享配方时会带上）</label>
            <textarea id="porting-card-note" class="md3-input" style="width:100%; height:84px; padding:8px 10px; margin-top:6px; resize:vertical;"
              data-porting-drawer-field="note" placeholder="记录适配原因、机型差异或注意事项…">${esc(selectedCard.note || '')}</textarea>
          </div>
        </div>

        <div class="of-setting-row">
          <div>
            <div class="of-setting-label">执行前暂停确认（断点）</div>
            <div class="of-setting-sub">勾选后该卡片附带断点标记，便于分阶段逐卡审核结果。</div>
          </div>
          <label class="md3-switch">
            <input type="checkbox" data-porting-drawer-breakpoint ${selectedCard.config?.pauseBeforeRun ? 'checked' : ''} />
            <span class="md3-switch-track"></span>
            <span class="md3-switch-thumb"></span>
          </label>
        </div>

        <div style="display:flex; gap:6px; flex-wrap:wrap; margin:6px 0;">
          <button type="button" class="md3-btn md3-btn-filled md3-btn-sm" data-porting-run-card="${esc(selectedCard.id)}" ${selectedCard.status === 'running' || active.runState?.running ? 'disabled' : ''}>单卡运行</button>
          <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-porting-resume-from="${esc(selectedCard.id)}" ${active.runState?.running ? 'disabled' : ''}>从此卡继续执行</button>
          <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-porting-duplicate-card="${esc(selectedCard.id)}">复制此卡</button>
          <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-porting-share-single-card="${esc(selectedCard.id)}">分享此卡</button>
          ${
            selectedCard.snapshotId
              ? `<button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-porting-rollback-snap-full="${esc(selectedCard.snapshotId)}">回滚到此卡执行前</button>`
              : ''
          }
          ${
            selectedCard.status === 'failed'
              ? `<button type="button" class="md3-btn md3-btn-danger md3-btn-sm" data-porting-jump-log="${esc(selectedCard.lastRun?.errorCode || '')}">查看报错日志</button>`
              : ''
          }
        </div>
        ${
          selectedCard.lastRun
            ? `<div class="md3-card-filled" style="margin-bottom:6px; font-size:12px;">
                <div><strong>最近运行：</strong>${esc(selectedCard.lastRun.summary || selectedCard.lastRun.errorMessage || '完成')} (${selectedCard.lastRun.elapsedMs || 0} ms)</div>
                ${
                  selectedCard.lastRun.missedRules?.length
                    ? `<div class="of-alert-warn" style="margin:6px 0 0; padding:6px 8px; font-size:11.5px;">
                        <strong>未命中 / 未同步项 (${selectedCard.lastRun.missedRules.length})：</strong>
                        ${selectedCard.lastRun.missedRules.map((m) => `<div>• ${esc(m)}</div>`).join('')}
                      </div>`
                    : ''
                }
                ${
                  selectedCard.lastRun.warnings?.length
                    ? `<div class="of-alert-info" style="margin:6px 0 0; padding:6px 8px; font-size:11.5px;">
                        <strong>提示与风险说明 (${selectedCard.lastRun.warnings.length})：</strong>
                        ${selectedCard.lastRun.warnings.map((w) => `<div>• ${esc(w)}</div>`).join('')}
                      </div>`
                    : ''
                }
                ${
                  selectedCard.lastRun.outputPaths?.length
                    ? `<div style="margin-top:4px; display:flex; gap:6px; flex-wrap:wrap;">
                        ${selectedCard.lastRun.outputPaths
                          .map(
                            (p) =>
                              `<button type="button" class="md3-btn md3-btn-outlined md3-btn-sm of-kanban-mini-btn" data-open-path="${esc(p)}">打开产物</button>`,
                          )
                          .join('')}
                      </div>`
                    : ''
                }
              </div>`
            : ''
        }

        ${
          renderPortingCardPanelHtml(app, active, selectedCard) ||
          renderModifyOrOutputPanelHtml(app, active, selectedCard) ||
          renderReleaseNotesPanelHtml(app, active, selectedCard) ||
          `<div class="md3-card-filled" style="margin-top:8px;">
            <div class="of-setting-label" style="margin-bottom:4px;">卡片参数配置</div>
            <div class="of-setting-sub">
              ${esc(catalog.find((e) => e.type === selectedCard.type)?.shortDesc || '通用移植步骤卡片')}
            </div>
            <div class="of-setting-sub" style="margin-top:8px;">
              卡片当前状态：<strong>${esc(cardStatusMeta(selectedCard.enabled ? selectedCard.status : 'skipped').label)}</strong>
            </div>
          </div>`
        }
      </div>
    </aside>`;
}

export function renderPortingCardInspectorHtml(app: OmniForgeApp): string {
  const active = app.getActivePortingBoard();
  if (!active) return '';
  const selectedCard = active.cards.find((c) => c.id === app.portingSelectedCardId) || null;
  if (!selectedCard) return '';
  return renderCardDrawerHtml(app, active, selectedCard);
}

function cardCategoryTag(cardType: string): string {
  switch (cardType) {
    case 'input_donor':
      return '供体';
    case 'input_base':
      return '底包';
    case 'input_gsi':
      return 'GSI';
    case 'input_project':
      return '工程';
    case 'input_external':
      return '外部';
    case 'decision_partitions':
      return '分区';
    case 'decision_props':
      return 'Prop';
    case 'decision_features':
      return '特性';
    case 'modify_file_patch':
      return '补丁';
    case 'modify_fstab':
      return 'fstab';
    case 'modify_vintf':
      return 'VINTF';
    case 'modify_selinux':
      return 'SELinux';
    case 'modify_force_adb':
      return 'ADB';
    case 'modify_debloat':
      return '精简';
    case 'modify_root':
      return 'Root';
    case 'modify_script':
      return '脚本';
    case 'output_super':
      return 'Super';
    case 'output_avb':
      return 'AVB';
    case 'output_release_notes':
      return '说明';
    default:
      return cardType.startsWith('output_') ? '导出' : '步骤';
  }
}

export function renderPortingZone(app: OmniForgeApp, externalInspector = false): string {
  const boards = app.portingBoards;
  const active = app.getActivePortingBoard();
  const catalog = app.portingCatalog;
  const selectedCard = active?.cards.find((c) => c.id === app.portingSelectedCardId) ?? null;

  const portTypeLabel = (pt?: string) => PORT_TYPE_OPTIONS.find((x) => x.id === pt)?.label || '自定义';

  const templatePickerHtml = app.portingTemplatePickerOpen
    ? `<div class="of-kanban-template-bar md3-card-filled">
        <span class="of-setting-label">选择初始模板（载入后与自建看板完全相同，可任意增删拖动）：</span>
        <div style="display:flex; gap:8px; flex-wrap:wrap; margin-top:6px;">
          <button type="button" class="md3-btn md3-btn-filled md3-btn-sm" data-porting-new-template="same_brand">同品牌跨机型模板</button>
          <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-porting-new-template="cross_brand">跨品牌官改模板</button>
          <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-porting-new-template="gsi">GSI 通刷模板</button>
          <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-porting-new-template="blank">空白看板</button>
          <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-porting-action="toggle-template-picker">收起</button>
        </div>
      </div>`
    : '';

  if (!active) {
    return `
      <div class="of-kanban-shell">
        ${templatePickerHtml}
        <div class="md3-card" style="text-align:center; padding:36px 24px;">
          <h2 class="md3-card-title" style="margin-bottom:8px;">可视化移植看板</h2>
          <p class="md3-card-desc" style="max-width:580px; margin:0 auto 18px;">
            四列自由编排（输入 → 决策 → 修改 → 输出），卡片可自由增删、拖动排序、跨列移动与单步开关。选择一种移植模板起步，或直接导入社区分享的配方：
          </p>
          <div style="display:flex; gap:10px; justify-content:center; flex-wrap:wrap;">
            <button type="button" class="md3-btn md3-btn-filled" data-porting-new-template="same_brand">同品牌跨机型模板</button>
            <button type="button" class="md3-btn md3-btn-tonal" data-porting-new-template="cross_brand">跨品牌官改模板</button>
            <button type="button" class="md3-btn md3-btn-tonal" data-porting-new-template="gsi">GSI 通刷模板</button>
            <button type="button" class="md3-btn md3-btn-outlined" data-porting-new-template="blank">空白看板</button>
            <button type="button" class="md3-btn md3-btn-outlined" data-porting-action="open-import-modal">导入社区配方</button>
          </div>
        </div>
        ${renderPortingShareModalHtml(app)}
      </div>`;
  }

  const warnings = buildOrderWarnings(active);
  const superBudget = active.superBudgetBytes ?? 0;
  const superUsed = active.superUsedBytes ?? 0;
  const superRatio = superBudget > 0 ? Math.min(100, (superUsed / superBudget) * 100) : 0;
  const superOver = superBudget > 0 && superUsed > superBudget;
  const enabledCount = active.cards.filter((c) => c.enabled).length;
  const searchQuery = app.portingCardSearch.trim();
  const matchCount = searchQuery
    ? active.cards.filter((c) => cardMatchesSearch(c, searchQuery)).length
    : active.cards.length;
  const combos = loadPortingCombos();
  const recentLogs = app.getPortingRecentLogs();

  const headerTitleHtml = `
    <div class="of-kanban-top-heading">
      <div class="of-kanban-title-group">
        <h2 class="of-kanban-pane-title">可视化移植看板</h2>
        <select class="md3-input of-kanban-board-select" data-porting-board-dropdown aria-label="切换看板">
          ${boards.map((b) => `<option value="${esc(b.id)}" ${b.id === active.id ? 'selected' : ''}>${esc(b.name)} (${b.cards.length})</option>`).join('')}
        </select>
        <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm of-kanban-chip-btn" data-porting-action="toggle-template-picker" title="新建模板看板">+ 新建</button>
      </div>
    </div>`;

  const toolbarHtml = `
    <div class="of-kanban-toolbar-clean">
      <div class="of-kanban-toolbar-left">
        <span class="of-kanban-type-pill">${esc(portTypeLabel(active.portType))}</span>
        <span class="of-setting-sub md3-mono" title="配方版本号">v${active.version || 1}</span>
        ${app.portingDirty ? '<span class="of-kanban-dirty-dot" title="有未保存改动">● 未保存</span>' : ''}
      </div>
      <div class="of-kanban-toolbar-right">
        <button type="button" class="of-kanban-act-btn" data-porting-action="open-presets-modal">方案预设库</button>
        <button type="button" class="of-kanban-act-btn" data-porting-action="run-compat-preflight">兼容性预检</button>
        <button type="button" class="of-kanban-act-btn" data-porting-action="toggle-vintf-align">VINTF 对齐</button>
        <button type="button" class="of-kanban-act-btn" data-porting-action="toggle-release-notes-pro">发布说明</button>
        <button type="button" class="of-kanban-act-btn" data-porting-action="toggle-flash-templates">刷法模板</button>
        <button type="button" class="of-kanban-act-btn" data-porting-action="toggle-snapshots">快照时间轴</button>
        <button type="button" class="of-kanban-act-btn" data-porting-action="validate-board">配置检查</button>
        <button type="button" class="of-kanban-act-btn" data-porting-action="open-share-modal">分享配方</button>
        ${
          active.runState?.running
            ? `<button type="button" class="of-kanban-act-btn is-danger" data-porting-action="cancel-run">■ 停止执行</button>`
            : active.runState?.failedCardId
              ? `<button type="button" class="of-kanban-act-btn is-danger" data-porting-resume-from="${esc(active.runState.failedCardId)}">从失败卡继续</button>`
              : ''
        }
        <button type="button" class="of-kanban-run-cta" data-porting-action="run-all" ${enabledCount === 0 || active.runState?.running ? 'disabled' : ''}>
          ${active.runState?.running ? '执行中…' : `▶ 运行全部 (${enabledCount})`}
        </button>
      </div>
    </div>
    <details class="of-kanban-more-details" data-details-key="porting-more-bar">
      <summary class="of-kanban-more-summary">更多操作（克隆看板 · 缺失 .so 体检 · 搜索 · 撤销/重做 · 组合收藏 · 导入 · 删除）</summary>
      <div class="of-kanban-more-panel">
        <input type="text" class="md3-input of-kanban-name-input" data-porting-role="board-name"
          value="${esc(active.name)}" aria-label="看板名称" placeholder="输入看板名称…" />
        <div class="md3-segmented" role="group" aria-label="移植类型">
          ${PORT_TYPE_OPTIONS.map(
            (pt) => `
            <button type="button" class="${active.portType === pt.id ? 'selected' : ''}" data-porting-type="${pt.id}">
              ${esc(pt.label)}
            </button>`,
          ).join('')}
        </div>
        <div class="of-kanban-search-wrap">
          <input type="search" class="md3-input of-kanban-search-input" data-porting-role="card-search"
            value="${esc(app.portingCardSearch)}" aria-label="搜索看板卡片" placeholder="搜索卡片 / 备注…" />
          ${searchQuery ? `<span class="of-badge of-badge-global">${matchCount}/${active.cards.length}</span>` : ''}
        </div>
        <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-porting-action="check-elf-deps">体检缺失 .so 依赖</button>
        <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-porting-action="clone-board">克隆看板</button>
        <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-porting-action="open-import-modal">导入配方</button>
        <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-porting-action="toggle-combos">组合收藏</button>
        <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-porting-action="undo" ${app.portingUndoStack.length === 0 ? 'disabled' : ''}>撤销</button>
        <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-porting-action="redo" ${app.portingRedoStack.length === 0 ? 'disabled' : ''}>重做</button>
        <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-porting-action="save-board" ${app.portingSaving ? 'disabled' : ''}>
          ${app.portingSaving ? '保存中…' : app.portingDirty ? '保存看板 *' : '已保存'}
        </button>
        <button type="button" class="md3-btn md3-btn-danger md3-btn-sm" data-porting-action="delete-board" ${app.busyOps?.isBusy('porting:delete-board') ? 'disabled' : ''}>
          ${app.busyOps?.isBusy('porting:delete-board') ? '删除中…' : app.portingConfirmDeleteId === active.id ? '确认删除' : '删除看板'}
        </button>
      </div>
    </details>
    ${
      app.portingSnapshotBarOpen
        ? `<div class="of-kanban-template-bar md3-card-filled" style="margin-bottom:8px;">
            <div style="display:flex; justify-content:space-between; align-items:center; gap:8px; margin-bottom:6px;">
              <strong style="font-size:12.5px;">全局快照时间轴（${(app.portingSnapshots ?? []).length} 个可执行回滚点）</strong>
              <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-porting-action="toggle-snapshots">收起</button>
            </div>
            ${
              (app.portingSnapshots ?? []).length
                ? `<div class="of-super-partitions" style="max-height:160px; margin:0;">
                    <table class="of-table">
                      <thead><tr><th>卡片</th><th>时间</th><th>变更文件数</th><th>操作</th></tr></thead>
                      <tbody>${(app.portingSnapshots ?? [])
                        .slice(0, 20)
                        .map(
                          (sn) =>
                            `<tr><td><strong>${esc(sn.cardTitle)}</strong></td><td class="of-setting-sub md3-mono">${esc(sn.createdAt)}</td><td>${sn.entries.length}</td><td><button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-porting-rollback-snap-full="${esc(sn.id)}">一键回滚</button></td></tr>`,
                        )
                        .join('')}</tbody>
                    </table>
                  </div>`
                : '<p class="of-setting-sub" style="margin:0;">当前看板尚无修改快照。运行文件/Prop/fstab 修改卡片后将自动记录快照。</p>'
            }
          </div>`
        : ''
    }
    ${
      app.portingELFReport
        ? `<div class="of-kanban-template-bar md3-card-filled" style="margin-bottom:8px;">
            <div style="display:flex; justify-content:space-between; align-items:center; gap:8px; margin-bottom:6px; flex-wrap:wrap;">
              <strong style="font-size:12.5px;">ELF 动态库 (.so) 依赖体检：${esc(app.portingELFReport.summary)}</strong>
              <div style="display:flex; gap:6px;">
                ${
                  app.portingELFReport.missingTotal > 0 && app.portingELFReport.donorRoot
                    ? `<button type="button" class="md3-btn md3-btn-filled md3-btn-sm" data-porting-action="autofill-elf-deps">一键补齐供体缺失依赖</button>`
                    : ''
                }
                <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-porting-action="clear-elf-deps">关闭</button>
              </div>
            </div>
            ${
              app.portingELFReport.entries.length
                ? `<div class="of-super-partitions" style="max-height:160px; margin:0;">
                    <table class="of-table">
                      <thead><tr><th>二进制 / .so</th><th>架构</th><th>缺失依赖</th><th>供体可用</th></tr></thead>
                      <tbody>${app.portingELFReport.entries
                        .slice(0, 40)
                        .map(
                          (e) =>
                            `<tr><td class="md3-mono" style="font-size:11px;">${esc(e.binaryRelPath)}</td><td>${esc(e.arch)}</td><td class="md3-mono" style="color:var(--of-danger); font-size:11px;">${esc(e.missingLibs.join(', '))}</td><td class="md3-mono of-setting-sub" style="font-size:11px;">${esc((e.donorFound ?? []).join(', ') || '—')}</td></tr>`,
                        )
                        .join('')}</tbody>
                    </table>
                  </div>`
                : ''
            }
          </div>`
        : ''
    }`;

  const tabsHtml = `${headerTitleHtml}${templatePickerHtml}`;

  const columnsHtml = PORTING_COLUMNS.map((col) => {
    const colCards = active.cards.filter((c) => c.column === col.id);
    const pickerOpen = app.portingAddPickerCol === col.id;
    const primaryCatalog = catalog.filter((entry) => entry.defaultColumn === col.id);
    const otherCatalog = catalog.filter((entry) => entry.defaultColumn !== col.id);

    return `
      <section class="of-kanban-col" data-porting-col="${col.id}" aria-label="${esc(col.label)}列">
        <header class="of-kanban-col-head">
          <div style="min-width:0;">
            <div class="of-kanban-col-title-row">
              <h3>${esc(col.label)}</h3>
              <span class="of-badge of-badge-global">${colCards.length}</span>
            </div>
            <div class="of-kanban-col-hint">${esc(col.hint)}</div>
          </div>
          <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-porting-open-add="${col.id}" title="向${esc(col.label)}列添加卡片">+ 加卡</button>
        </header>

        ${
          pickerOpen
            ? `
          <div class="of-kanban-add-menu">
            <div class="of-kanban-add-menu-head">
              <span>选择要添加到「${esc(col.label)}」列的卡片</span>
              <div style="display:flex; gap:4px;">
                <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-porting-import-single-col="${col.id}">导入单卡</button>
                <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-porting-action="close-add">取消</button>
              </div>
            </div>
            <div class="of-kanban-add-list">
              ${primaryCatalog
                .map(
                  (entry) => `
                <button type="button" class="of-kanban-add-item" data-porting-add-type="${esc(entry.type)}" data-porting-add-col="${col.id}">
                  <strong>${esc(entry.title)}</strong>
                  <span>${esc(entry.shortDesc)}</span>
                </button>`,
                )
                .join('')}
              ${
                otherCatalog.length > 0
                  ? `<details class="of-kanban-add-more">
                      <summary>跨列添加其他类型卡片 (${otherCatalog.length})</summary>
                      ${otherCatalog
                        .map(
                          (entry) => `
                        <button type="button" class="of-kanban-add-item" data-porting-add-type="${esc(entry.type)}" data-porting-add-col="${col.id}">
                          <strong>${esc(entry.title)}</strong>
                          <span>${esc(entry.shortDesc)}</span>
                        </button>`,
                        )
                        .join('')}
                    </details>`
                  : ''
              }
            </div>
          </div>`
            : ''
        }

        <div class="of-kanban-card-list" data-porting-dropzone="${col.id}">
          ${
            colCards.length === 0
              ? `<div class="of-kanban-empty-col">暂无卡片，可点击「+ 加卡」或拖入其他列卡片</div>`
              : colCards
                  .map((card) => {
                    const meta = cardStatusMeta(card.enabled ? card.status : 'skipped');
                    const isSelected = card.id === app.portingSelectedCardId;
                    const isRunning = card.status === 'running';
                    const isDimmed = Boolean(searchQuery) && !cardMatchesSearch(card, searchQuery);
                    return `
                  <article class="of-kanban-card ${isSelected ? 'selected' : ''} ${!card.enabled ? 'is-disabled' : ''} ${isDimmed ? 'is-search-dimmed' : ''}"
                    draggable="${isRunning ? 'false' : 'true'}"
                    data-porting-card="${esc(card.id)}"
                    data-porting-card-col="${col.id}"
                    title="${esc(defaultCardSubtitle(card, catalog))}">
                    <div class="of-kanban-card-top">
                      <span class="of-kanban-drag-handle" title="${isRunning ? '运行中不可拖动' : '按住拖动排序或跨列移动'}" aria-hidden="true">⋮⋮</span>
                      <button type="button" class="of-kanban-card-title-btn" data-porting-select-card="${esc(card.id)}">
                        <span class="of-kanban-card-title">${esc(card.title)}</span>
                      </button>
                      <label class="md3-switch of-kanban-switch" title="${card.enabled ? '已启用（点击跳过）' : '已跳过（点击启用）'}">
                        <input type="checkbox" data-porting-toggle-card="${esc(card.id)}" ${card.enabled ? 'checked' : ''} ${isRunning ? 'disabled' : ''} />
                        <span class="md3-switch-track"></span>
                        <span class="md3-switch-thumb"></span>
                      </label>
                    </div>
                    ${
                      isRunning
                        ? `<div class="of-kanban-card-prog"><div class="of-kanban-card-prog-fill"></div></div>`
                        : ''
                    }
                    <div class="of-kanban-card-foot">
                      <div class="of-kanban-card-badges">
                        <span class="of-kanban-cat-pill">${esc(cardCategoryTag(card.type))}</span>
                        <span class="of-kanban-chip ${meta.cls}">${esc(meta.label)}</span>
                        ${card.config?.pauseBeforeRun ? '<span class="of-kanban-chip of-risk-warn" title="运行全部时将在此卡前暂停">⏸ 断点</span>' : ''}
                      </div>
                      <div class="of-kanban-card-actions">
                        <button type="button" class="of-kanban-hover-btn" data-porting-run-card="${esc(card.id)}" ${isRunning || active.runState?.running ? 'disabled' : ''} title="单独执行此卡片">▶</button>
                        <button type="button" class="of-kanban-hover-btn is-del" data-porting-delete-card="${esc(card.id)}" ${isRunning ? 'disabled' : ''} title="删除此卡片">×</button>
                      </div>
                    </div>
                  </article>`;
                  })
                  .join('')
          }
        </div>
      </section>`;
  }).join('');

  const drawerHtml = !externalInspector && selectedCard ? renderCardDrawerHtml(app, active, selectedCard) : '';

  const bottomBarHtml =
    superBudget > 0 || active.runState?.running || active.runState?.failedCardId
      ? `<div class="of-kanban-bottom-bar">
          <div class="of-kanban-super-meter">
            <span class="of-setting-sub">Super：</span>
            <div class="md3-progress-track" style="width:140px;">
              <div class="md3-progress-fill ${superOver ? 'of-kanban-over' : ''}" style="width:${superRatio.toFixed(1)}%;"></div>
            </div>
            <span class="md3-mono" style="font-size:11.5px; ${superOver ? 'color:var(--of-danger); font-weight:700;' : ''}">
              ${superBudget > 0 ? `${formatBytes(superUsed)} / ${formatBytes(superBudget)}${superOver ? ' 超限' : ''}` : '待导入'}
            </span>
          </div>
          <div class="of-kanban-bottom-right">
            <span class="of-setting-sub">
              ${(() => {
                if (active.runState?.running) {
                  const curCard = active.cards.find((c) => c.id === active.runState?.currentCardId);
                  const label = curCard?.title || active.runState.currentCardId || '执行中';
                  const prog = active.runState.totalEnabled
                    ? ` [${active.runState.completedCount}/${active.runState.totalEnabled}]`
                    : '';
                  return `正在执行${prog}：${esc(label)}`;
                }
                return `${active.cards.length} 卡 · ${enabledCount} 启用`;
              })()}
            </span>
            ${
              active.runState?.failedCardId
                ? `<button type="button" class="md3-btn md3-btn-danger md3-btn-sm" data-porting-focus-card="${esc(active.runState.failedCardId)}">定位失败卡</button>`
                : ''
            }
          </div>
        </div>`
      : '';

  const comboBarHtml = app.portingComboMenuOpen
    ? `<div class="of-kanban-template-bar md3-card-filled">
        <div style="display:flex; justify-content:space-between; align-items:center; gap:8px; flex-wrap:wrap;">
          <strong style="font-size:12.5px;">常用卡片组合收藏（一键插入到当前看板）</strong>
          <div style="display:flex; gap:6px; align-items:center; flex-wrap:wrap;">
            <input type="text" class="md3-input" style="height:28px; width:190px; font-size:12px;" data-porting-combo-name placeholder="输入新组合名称…" />
            <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-porting-combo-save>收藏当前启用卡</button>
            <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-porting-action="toggle-combos">收起</button>
          </div>
        </div>
        <div class="of-kanban-combo-list">
          ${combos
            .map(
              (cb) => `
            <div class="of-kanban-combo-chip">
              <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-porting-combo-insert="${esc(cb.id)}">+ ${esc(cb.name)} (${cb.cards.length}卡)</button>
              ${!cb.builtin ? `<button type="button" class="md3-btn md3-btn-danger md3-btn-sm of-kanban-mini-btn" data-porting-combo-del="${esc(cb.id)}" title="删除此收藏组合">×</button>` : ''}
            </div>`,
            )
            .join('')}
        </div>
      </div>`
    : '';

  const logDrawerHtml = app.portingLogDrawerOpen
    ? `<div class="of-kanban-log-drawer md3-card">
        <div style="display:flex; justify-content:space-between; align-items:center; gap:8px; margin-bottom:6px;">
          <strong style="font-size:12.5px;">移植运行日志（点击含卡片名的日志行可直接定位卡片）</strong>
          <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-porting-action="toggle-log-drawer">收起</button>
        </div>
        <div class="of-kanban-log-list">
          ${
            recentLogs.length === 0
              ? `<div class="of-setting-sub">暂无移植相关运行日志，运行卡片或导出配方后会实时显示。</div>`
              : recentLogs
                  .map((entry) => {
                    const matchedCard = active.cards.find(
                      (c) =>
                        entry.message.includes(c.title) ||
                        (entry.detail && (entry.detail.includes(c.id) || entry.detail.includes(c.title))),
                    );
                    return `
                  <button type="button" class="of-kanban-log-row ${entry.level === 'ERROR' ? 'is-err' : ''}"
                    ${matchedCard ? `data-porting-focus-card="${esc(matchedCard.id)}"` : ''}>
                    <span class="md3-mono of-kanban-log-lvl">${esc(entry.level)}</span>
                    <span class="of-kanban-log-msg">${esc(entry.message)}</span>
                    ${matchedCard ? `<span class="of-badge of-badge-global">跳到：${esc(matchedCard.title)}</span>` : ''}
                  </button>`;
                  })
                  .join('')
          }
        </div>
      </div>`
    : '';

  return `
    <div class="of-kanban-shell">
      ${tabsHtml}
      ${toolbarHtml}
      ${comboBarHtml}
      ${
        warnings.length > 0
          ? `<div class="of-alert-info" style="margin:0;">${warnings.map((w) => `<div>${esc(w)}</div>`).join('')}</div>`
          : ''
      }
      <div class="of-kanban-workspace ${!externalInspector && selectedCard ? 'with-drawer' : ''}">
        <div class="of-kanban-board-scroll">
          <div class="of-kanban-columns">
            ${columnsHtml}
          </div>
        </div>
        ${drawerHtml}
      </div>
      ${logDrawerHtml}
      ${renderVintfAlignCard(app)}
      ${renderStructuredReleaseNotesCard(app)}
      ${renderFlashTemplatesCard(app)}
      ${renderKnowledgeBaseCollapsible(app)}
      ${bottomBarHtml}
      ${renderPortingShareModalHtml(app)}
      ${renderPortingPresetsModalHtml(app)}
    </div>`;
}

export function bindPortingEvents(app: OmniForgeApp, root: HTMLElement): void {
  root.querySelectorAll<HTMLButtonElement>('[data-porting-select-board]').forEach((btn) => {
    btn.addEventListener('click', async () => {
      const id = btn.dataset.portingSelectBoard;
      if (!id || id === app.portingActiveBoardId) return;
      await app.selectPortingBoard(id);
    });
  });

  root.querySelectorAll<HTMLButtonElement>('[data-porting-action="new-board"]').forEach((btn) => {
    btn.addEventListener('click', () => {
      void app.createBlankPortingBoard();
    });
  });

  root.querySelectorAll<HTMLButtonElement>('[data-porting-action="toggle-template-picker"]').forEach((btn) => {
    btn.addEventListener('click', () => {
      app.portingTemplatePickerOpen = !app.portingTemplatePickerOpen;
      app.render();
    });
  });

  root.querySelectorAll<HTMLButtonElement>('[data-porting-new-template]').forEach((btn) => {
    btn.addEventListener('click', () => {
      const tpl = btn.dataset.portingNewTemplate as PortingType;
      if (!tpl) return;
      void app.createPortingBoardFromTemplate(tpl);
    });
  });

  root.querySelectorAll<HTMLButtonElement>('[data-porting-action="open-presets-modal"]').forEach((btn) => {
    btn.addEventListener('click', async () => {
      if (app.portingPresets.length === 0) {
        const res = await Backend.listPortingPresets();
        if (res.error) return app.showError(res.error);
        app.portingPresets = res.data ?? [];
      }
      app.portingPresetsOpen = true;
      app.render();
    });
  });

  root.querySelectorAll<HTMLButtonElement>('[data-porting-action="toggle-vintf-align"]').forEach((btn) => {
    btn.addEventListener('click', () => {
      app.vintfPanelOpen = !app.vintfPanelOpen;
      const board = app.getActivePortingBoard();
      if (app.vintfPanelOpen && board) {
        if (!app.vintfDonorRoot) {
          const dCard = board.cards.find((c) => c.type === 'input_donor');
          const dPath = String(dCard?.config?.unpackedRoot || dCard?.config?.sourcePath || '');
          if (dPath) app.vintfDonorRoot = dPath;
        }
        if (!app.vintfBaseRoot) {
          const bCard = board.cards.find((c) => c.type === 'input_base');
          const bPath = String(bCard?.config?.unpackedRoot || bCard?.config?.sourcePath || '');
          if (bPath) app.vintfBaseRoot = bPath;
        }
      }
      app.render();
    });
  });

  root.querySelectorAll<HTMLButtonElement>('[data-porting-action="toggle-release-notes-pro"]').forEach((btn) => {
    btn.addEventListener('click', () => {
      app.releaseNotesProOpen = !app.releaseNotesProOpen;
      app.render();
    });
  });

  root.querySelectorAll<HTMLButtonElement>('[data-porting-action="toggle-flash-templates"]').forEach((btn) => {
    btn.addEventListener('click', () => {
      app.flashTemplatesOpen = !app.flashTemplatesOpen;
      app.render();
    });
  });

  bindVintfAlignEvents(app, root);
  bindStructuredReleaseNotesEvents(app, root);
  bindFlashTemplatesEvents(app, root);
  bindKnowledgeBaseEvents(app, root);

  root.querySelectorAll<HTMLButtonElement>('[data-porting-action="run-compat-preflight"]').forEach((btn) => {
    btn.addEventListener('click', async () => {
      const board = app.getActivePortingBoard();
      if (!board) return;
      app.compatPreflightBusy = true;
      await app.jumpToFeatureById('compat-preflight');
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
  });

  root.querySelector('[data-porting-action="autofill-elf-deps"]')?.addEventListener('click', async () => {
    const active = app.getActivePortingBoard();
    const rep = app.portingELFReport;
    if (!active || !rep || !rep.targetRoot || !rep.donorRoot) return;
    if (!(await app.ensureActivePortingBoardSaved('自动补齐供体缺失依赖'))) return;
    const res = await Backend.applyPortingDependencyAutofillToBoard(active.id, rep.targetRoot, rep.donorRoot, []);
    if (res.error) return app.showError(res.error);
    if (res.data) {
      const refreshed = await Backend.getPortingBoard(active.id);
      if (refreshed.ok && refreshed.data) {
        app.portingBoards = app.portingBoards.map((b) => (b.id === refreshed.data!.id ? refreshed.data! : b));
        app.portingSync.markSynced(refreshed.data.id);
      }
      app.showNotice(res.data.summary);
      app.render();
    }
  });

  bindPortingPresetsEvents(app, root);

  root.querySelectorAll<HTMLButtonElement>('[data-porting-action="open-share-modal"]').forEach((btn) => {
    btn.addEventListener('click', () => {
      app.portingShareModalOpen = true;
      app.portingShareTab = 'export';
      app.render();
    });
  });

  root.querySelectorAll<HTMLButtonElement>('[data-porting-action="open-import-modal"]').forEach((btn) => {
    btn.addEventListener('click', () => {
      app.portingShareModalOpen = true;
      app.portingShareTab = 'import';
      app.render();
    });
  });

  root.querySelectorAll<HTMLButtonElement>('[data-porting-import-single-col]').forEach((btn) => {
    btn.addEventListener('click', () => {
      const col = btn.dataset.portingImportSingleCol as PortingColumnId;
      if (col) app.portingImportTargetCol = col;
      app.portingAddPickerCol = null;
      app.portingShareModalOpen = true;
      app.portingShareTab = 'import';
      app.render();
    });
  });

  root.querySelectorAll<HTMLButtonElement>('[data-porting-share-single-card]').forEach((btn) => {
    btn.addEventListener('click', async () => {
      if (!(await app.ensureActivePortingBoardSaved('导出单卡配方'))) return;
      const active = app.getActivePortingBoard();
      const cardId = btn.dataset.portingShareSingleCard;
      if (!active || !cardId) return;
      const res = await Backend.exportPortingSingleCard(active.id, cardId, active.author || '');
      if (!res.ok || !res.data) {
        if (res.error) app.showError(res.error);
        return;
      }
      try {
        await navigator.clipboard.writeText(res.data.shareText);
        app.showNotice('已复制单卡配方分享码到剪贴板，可在任意看板的「+ 加卡 → 导入单卡」粘贴。');
      } catch {
        app.portingLastExport = res.data;
        app.portingShareModalOpen = true;
        app.portingShareTab = 'export';
        app.render();
      }
    });
  });

  root.querySelector<HTMLInputElement>('[data-porting-role="board-name"]')?.addEventListener('input', (ev) => {
    const val = (ev.currentTarget as HTMLInputElement).value.trim();
    if (!val) return;
    const active = app.getActivePortingBoard();
    if (!active) return;
    active.name = val;
    app.markPortingBoardDirty(active.id);
    app.schedulePortingAutoSave(active.id);
  });

  root.querySelector<HTMLInputElement>('[data-porting-role="card-search"]')?.addEventListener('input', (ev) => {
    const el = ev.currentTarget as HTMLInputElement;
    const start = el.selectionStart ?? el.value.length;
    const end = el.selectionEnd ?? el.value.length;
    app.portingCardSearch = el.value;
    if (app.imeComposing) return;
    app.render();
    const nextInput = document.querySelector<HTMLInputElement>('[data-porting-role="card-search"]');
    if (nextInput) {
      nextInput.focus();
      nextInput.setSelectionRange(start, end);
    }
  });

  // F1/F2/F3/F5: Global Snapshots, ELF .so deps, Cancel Run, Clone Board, Duplicate Card, Breakpoint
  root.querySelector('[data-porting-action="toggle-snapshots"]')?.addEventListener('click', async () => {
    app.portingSnapshotBarOpen = !app.portingSnapshotBarOpen;
    if (app.portingSnapshotBarOpen) {
      const active = app.getActivePortingBoard();
      if (active) {
        const targetId = active.id;
        const res = await Backend.listPortingSnapshots(targetId);
        if (app.portingActiveBoardId !== targetId) return;
        if (res.ok && res.data) app.portingSnapshots = res.data;
      }
    }
    app.render();
  });
  root.querySelector('[data-porting-action="check-elf-deps"]')?.addEventListener('click', async () => {
    const active = app.getActivePortingBoard();
    const targetBoardId = active?.id || '';
    let targetRoot = '';
    let donorRoot = '';
    if (active) {
      for (const c of active.cards) {
        const u = String(c.config?.unpackedRoot || '').trim();
        if (!u) continue;
        if (c.type === 'input_base' && !targetRoot) targetRoot = u;
        if (c.type === 'input_donor' && !donorRoot) donorRoot = u;
      }
    }
    if (!targetRoot) {
      targetRoot = app.studioWorkTree || app.partitionWorkTrees[0]?.workTree || '';
    }
    if (!targetRoot) {
      const picked = await Backend.pickDirectoryDialog(
        '选择要体检缺失 .so 的已解包工作树目录',
        app.state?.settings.paths.projectsDir ?? '',
      );
      if (picked.error) return app.showError(picked.error);
      if (picked.data) targetRoot = picked.data;
    }
    if (!targetRoot) return;
    const res = await Backend.checkPortingELFDependencies(targetRoot, donorRoot, []);
    if (targetBoardId && app.portingActiveBoardId !== targetBoardId) return;
    if (res.error) return app.showError(res.error);
    app.portingELFReport = res.data ?? null;
    if (res.data) app.showNotice(res.data.summary);
    app.render();
  });
  root.querySelector('[data-porting-action="clear-elf-deps"]')?.addEventListener('click', () => {
    app.portingELFReport = null;
    app.render();
  });
  root.querySelector('[data-porting-action="cancel-run"]')?.addEventListener('click', async () => {
    const active = app.getActivePortingBoard();
    if (!active) return;
    const res = await Backend.cancelPortingRun(active.id);
    if (res.error) return app.showError(res.error);
    if (active.runState) active.runState.running = false;
    app.showNotice('已发送停止看板执行指令。');
    app.render();
  });
  root.querySelector('[data-porting-action="clone-board"]')?.addEventListener('click', async () => {
    await app.busyOps.run('porting:clone-board', async () => {
      const active = app.getActivePortingBoard();
      if (!active) return;
      if (!(await app.ensureActivePortingBoardSaved('克隆看板'))) return;
      const res = await Backend.clonePortingBoard(active.id, '');
      if (res.error) return app.showError(res.error);
      if (res.data) {
        app.portingBoards.unshift(res.data);
        app.portingSync.markSynced(res.data.id);
        app.portingActiveBoardId = res.data.id;
        app.portingSelectedCardId = '';
        app.portingUndoStack = [];
        app.portingRedoStack = [];
        app.portingSnapshots = [];
        app.portingSnapshotBarOpen = false;
        app.portingELFReport = null;
        app.portingLastExport = null;
        app.resetPortingBoardProState();
        app.showNotice(`已克隆看板（保留本地路径配置）：「${res.data.name}」`);
        app.render();
      }
    });
  });
  root.querySelectorAll<HTMLButtonElement>('[data-porting-duplicate-card]').forEach((btn) => {
    btn.addEventListener('click', () => {
      const cardId = btn.dataset.portingDuplicateCard;
      if (!cardId) return;
      app.mutateActivePortingBoard((b) => {
        const src = b.cards.find((c) => c.id === cardId);
        if (!src) return;
        const copy: PortingCard = {
          ...JSON.parse(JSON.stringify(src)),
          id: `card-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 6)}`,
          title: `${src.title} (副本)`,
          status: 'configured',
          lastRun: undefined,
          snapshotId: undefined,
        };
        const idx = b.cards.indexOf(src);
        b.cards.splice(idx + 1, 0, copy);
        app.portingSelectedCardId = copy.id;
      });
      app.showNotice('已复制所选卡片。');
    });
  });
  root.querySelector<HTMLInputElement>('[data-porting-drawer-breakpoint]')?.addEventListener('change', (ev) => {
    const checked = (ev.currentTarget as HTMLInputElement).checked;
    const id = app.portingSelectedCardId;
    if (!id) return;
    app.mutateActivePortingBoard((b) => {
      const c = b.cards.find((x) => x.id === id);
      if (c) c.config = { ...c.config, pauseBeforeRun: checked };
    });
  });

  root.querySelectorAll<HTMLButtonElement>('[data-porting-action="toggle-combos"]').forEach((btn) => {
    btn.addEventListener('click', () => {
      app.portingComboMenuOpen = !app.portingComboMenuOpen;
      app.render();
    });
  });

  root.querySelector<HTMLSelectElement>('[data-porting-board-dropdown]')?.addEventListener('change', async (ev) => {
    const id = (ev.currentTarget as HTMLSelectElement).value;
    if (!id || id === app.portingActiveBoardId) return;
    const switched = await app.selectPortingBoard(id);
    if (!switched) {
      // Restore dropdown selection to the active board when save fails.
      app.render();
    }
  });

  root.querySelector('[data-porting-combo-save]')?.addEventListener('click', () => {
    const active = app.getActivePortingBoard();
    const nameInput = root.querySelector<HTMLInputElement>('[data-porting-combo-name]');
    const name = nameInput?.value.trim() || '';
    if (!active || !name) {
      app.showNotice('请先输入组合名称再收藏。');
      return;
    }
    const enabledCards = active.cards.filter((c) => c.enabled);
    if (enabledCards.length === 0) {
      app.showNotice('当前看板没有启用的卡片可收藏。');
      return;
    }
    const existingCustom = loadPortingCombos().filter((c) => !c.builtin);
    existingCustom.push({
      id: `combo-${Date.now().toString(36)}`,
      name,
      cards: enabledCards.map((c) => ({
        type: c.type,
        column: c.column,
        title: c.title,
        subtitle: c.subtitle,
        status: c.status === 'running' || c.status === 'failed' ? 'configured' : c.status,
        enabled: true,
        note: c.note,
        config: JSON.parse(JSON.stringify(c.config ?? {})) as Record<string, unknown>,
      })),
    });
    saveUserPortingCombos(existingCustom);
    app.showNotice(`已收藏卡片组合「${name}」（${enabledCards.length} 张卡）。`);
    app.render();
  });

  root.querySelectorAll<HTMLButtonElement>('[data-porting-combo-insert]').forEach((btn) => {
    btn.addEventListener('click', () => {
      const id = btn.dataset.portingComboInsert;
      const combo = loadPortingCombos().find((c) => c.id === id);
      if (!combo) return;
      app.insertPortingCardsBatch(combo.cards);
      app.showNotice(`已插入组合「${combo.name}」（${combo.cards.length} 张卡）。`);
    });
  });

  root.querySelectorAll<HTMLButtonElement>('[data-porting-combo-del]').forEach((btn) => {
    btn.addEventListener('click', () => {
      const id = btn.dataset.portingComboDel;
      const remaining = loadPortingCombos().filter((c) => !c.builtin && c.id !== id);
      saveUserPortingCombos(remaining);
      app.render();
    });
  });

  root.querySelectorAll<HTMLButtonElement>('[data-porting-action="toggle-log-drawer"]').forEach((btn) => {
    btn.addEventListener('click', () => {
      app.portingLogDrawerOpen = !app.portingLogDrawerOpen;
      app.render();
    });
  });

  root.querySelectorAll<HTMLElement>('[data-porting-focus-card]').forEach((el) => {
    el.addEventListener('click', () => {
      const cardId = el.dataset.portingFocusCard;
      if (!cardId) return;
      app.portingSelectedCardId = cardId;
      app.ideRightCollapsed = false;
      app.render();
      requestAnimationFrame(() => {
        const cardEl = document.querySelector<HTMLElement>(`[data-porting-card="${CSS.escape(cardId)}"]`);
        cardEl?.scrollIntoView({ behavior: 'smooth', block: 'center', inline: 'center' });
      });
    });
  });

  root.querySelectorAll<HTMLButtonElement>('[data-porting-type]').forEach((btn) => {
    btn.addEventListener('click', () => {
      const pt = btn.dataset.portingType as PortingType;
      if (!pt) return;
      app.mutateActivePortingBoard((b) => {
        b.portType = pt;
      });
    });
  });

  root.querySelector('[data-porting-action="undo"]')?.addEventListener('click', () => {
    app.undoPortingBoard();
  });

  root.querySelector('[data-porting-action="redo"]')?.addEventListener('click', () => {
    app.redoPortingBoard();
  });

  root.querySelector('[data-porting-action="save-board"]')?.addEventListener('click', () => {
    void app.saveActivePortingBoard(true);
  });

  root.querySelectorAll('[data-porting-action="validate-board"]').forEach((el) => {
    el.addEventListener('click', async () => {
      if (!(await app.ensureActivePortingBoardSaved('检查配置完整性'))) return;
      const active = app.getActivePortingBoard();
      if (!active) return;
      const res = await Backend.validatePortingBoard(active.id);
      if (!res.ok) {
        if (res.error) app.showError(res.error);
        return;
      }
      const issues = res.data ?? [];
      if (issues.length === 0) {
        app.showNotice('配置完整性检查通过：所有已启用卡片均具备执行条件。');
      } else {
        const hasErr = issues.some((i) => i.severity === 'error');
        const summary = `配置检查发现 ${issues.length} 项未满足的前置条件：${issues.map((i) => `[${i.cardName}] ${i.message}`).join('；')}`;
        if (hasErr) {
          app.showError({ code: 'OF-1005', userMessage: summary });
        } else {
          app.showNotice(summary);
        }
      }
    });
  });

  root.querySelectorAll('[data-porting-action="run-all"]').forEach((el) => {
    el.addEventListener('click', async () => {
      await app.busyOps.run('porting:run', async () => {
        if (!(await app.ensureActivePortingBoardSaved('执行移植看板'))) return;
        const active = app.getActivePortingBoard();
        if (!active) return;
        const res = await Backend.runPortingBoard(active.id, '');
        if (!res.ok && res.error) app.showError(res.error);
      });
    });
  });

  root.querySelectorAll<HTMLButtonElement>('[data-porting-run-card]').forEach((btn) => {
    btn.addEventListener('click', async (ev) => {
      ev.stopPropagation();
      const cardId = btn.dataset.portingRunCard;
      if (!cardId) return;
      await app.busyOps.run('porting:run', async () => {
        if (!(await app.ensureActivePortingBoardSaved('执行单卡'))) return;
        const active = app.getActivePortingBoard();
        if (!active) return;
        const res = await Backend.runPortingCard(active.id, cardId);
        if (!res.ok && res.error) app.showError(res.error);
      });
    });
  });

  root.querySelectorAll<HTMLButtonElement>('[data-porting-resume-from]').forEach((btn) => {
    btn.addEventListener('click', async () => {
      const startId = btn.dataset.portingResumeFrom;
      if (!startId) return;
      await app.busyOps.run('porting:run', async () => {
        if (!(await app.ensureActivePortingBoardSaved('从指定卡片继续执行'))) return;
        const active = app.getActivePortingBoard();
        if (!active) return;
        const res = await Backend.runPortingBoard(active.id, startId);
        if (!res.ok && res.error) app.showError(res.error);
      });
    });
  });

  root.querySelectorAll<HTMLButtonElement>('[data-porting-rollback-snap-full]').forEach((btn) => {
    btn.addEventListener('click', async () => {
      const active = app.getActivePortingBoard();
      const snapId = btn.dataset.portingRollbackSnapFull;
      if (!active || !snapId) return;
      if (!window.confirm('确定回滚到该卡片执行前的快照吗？本步骤改动的文件将被恢复。')) return;
      await app.busyOps.run('porting:rollback', async () => {
        app.render();
        if (!(await app.ensureActivePortingBoardSaved('回滚快照'))) return;
        if (app.getActivePortingBoard()?.id !== active.id) return;
        const res = await Backend.rollbackPortingSnapshot(active.id, snapId);
        if (!res.ok || !res.data) {
          if (res.error) app.showError(res.error);
          return;
        }
        app.portingSync.applyPushUpdate(res.data);
        if (app.getActivePortingBoard()?.id === active.id && !app.portingSync.isBoardBusyOrDirty(active.id)) {
          app.portingUndoStack = [];
          app.portingRedoStack = [];
        }
        app.showNotice('已回滚到该卡片执行前快照（外部用户文件未受影响）。');
      });
      app.render();
    });
  });

  root.querySelectorAll<HTMLButtonElement>('[data-porting-jump-log]').forEach((btn) => {
    btn.addEventListener('click', () => {
      app.jumpToErrorLog(btn.dataset.portingJumpLog || '');
    });
  });

  root.querySelector('[data-porting-action="delete-board"]')?.addEventListener('click', () => {
    if (app.busyOps.isBusy('porting:delete-board')) return;
    const active = app.getActivePortingBoard();
    if (!active) return;
    if (app.portingConfirmDeleteId !== active.id) {
      app.portingConfirmDeleteId = active.id;
      app.render();
      return;
    }
    void app.deleteActivePortingBoard();
  });

  root.querySelectorAll<HTMLButtonElement>('[data-porting-open-add]').forEach((btn) => {
    btn.addEventListener('click', () => {
      const col = btn.dataset.portingOpenAdd as PortingColumnId;
      app.portingAddPickerCol = app.portingAddPickerCol === col ? null : col;
      app.render();
    });
  });

  root.querySelector('[data-porting-action="close-add"]')?.addEventListener('click', () => {
    app.portingAddPickerCol = null;
    app.render();
  });

  root.querySelectorAll<HTMLButtonElement>('[data-porting-add-type]').forEach((btn) => {
    btn.addEventListener('click', () => {
      const cardType = btn.dataset.portingAddType;
      const col = btn.dataset.portingAddCol as PortingColumnId;
      if (!cardType || !col) return;
      app.addPortingCard(cardType, col);
    });
  });

  root.querySelectorAll<HTMLElement>('[data-porting-select-card]').forEach((el) => {
    el.addEventListener('click', () => {
      const cardId = el.dataset.portingSelectCard;
      if (!cardId) return;
      app.portingSelectedCardId = cardId;
      app.ideRightCollapsed = false;
      app.render();
    });
  });

  root.querySelector('[data-porting-action="close-drawer"]')?.addEventListener('click', () => {
    app.portingSelectedCardId = '';
    if (window.innerWidth <= 960) {
      app.ideRightCollapsed = true;
      try {
        window.localStorage.setItem('of_ide_right_collapsed', '1');
      } catch {
        // ignore
      }
    }
    app.render();
  });

  root.querySelectorAll<HTMLInputElement>('[data-porting-toggle-card]').forEach((chk) => {
    chk.addEventListener('change', (ev) => {
      ev.stopPropagation();
      const cardId = chk.dataset.portingToggleCard;
      if (!cardId) return;
      const enabled = chk.checked;
      app.mutateActivePortingBoard((b) => {
        const card = b.cards.find((c) => c.id === cardId);
        if (!card || card.status === 'running') return;
        card.enabled = enabled;
        if (!enabled) {
          card.status = 'skipped';
        } else if (card.status === 'skipped') {
          card.status = 'unconfigured';
        }
      });
    });
  });

  root.querySelectorAll<HTMLButtonElement>('[data-porting-delete-card]').forEach((btn) => {
    btn.addEventListener('click', (ev) => {
      ev.stopPropagation();
      const cardId = btn.dataset.portingDeleteCard;
      if (!cardId) return;
      app.mutateActivePortingBoard((b) => {
        b.cards = b.cards.filter((c) => c.id !== cardId);
      });
      if (app.portingSelectedCardId === cardId) {
        app.portingSelectedCardId = '';
        app.render();
      }
    });
  });

  // Drawer field bindings (update model on input without re-rendering to avoid blur/click swallowing)
  root.querySelector<HTMLInputElement>('[data-porting-drawer-field="title"]')?.addEventListener('input', (ev) => {
    const val = (ev.currentTarget as HTMLInputElement).value.trim();
    const id = app.portingSelectedCardId;
    const active = app.getActivePortingBoard();
    if (!val || !id || !active) return;
    const card = active.cards.find((c) => c.id === id);
    if (card) {
      card.title = val;
      app.markPortingBoardDirty(active.id);
      app.schedulePortingAutoSave(active.id);
    }
  });

  root.querySelector<HTMLSelectElement>('[data-porting-drawer-field="column"]')?.addEventListener('change', (ev) => {
    const col = (ev.currentTarget as HTMLSelectElement).value as PortingColumnId;
    const id = app.portingSelectedCardId;
    if (!col || !id) return;
    app.mutateActivePortingBoard((b) => {
      const card = b.cards.find((c) => c.id === id);
      if (card) card.column = col;
    });
  });

  root.querySelector<HTMLInputElement>('[data-porting-drawer-field="enabled"]')?.addEventListener('change', (ev) => {
    const enabled = (ev.currentTarget as HTMLInputElement).checked;
    const id = app.portingSelectedCardId;
    if (!id) return;
    app.mutateActivePortingBoard((b) => {
      const card = b.cards.find((c) => c.id === id);
      if (!card || card.status === 'running') return;
      card.enabled = enabled;
      if (!enabled) card.status = 'skipped';
      else if (card.status === 'skipped') card.status = 'unconfigured';
    });
  });

  root.querySelector<HTMLTextAreaElement>('[data-porting-drawer-field="note"]')?.addEventListener('change', (ev) => {
    const note = (ev.currentTarget as HTMLTextAreaElement).value;
    const id = app.portingSelectedCardId;
    if (!id) return;
    app.mutateActivePortingBoard((b) => {
      const card = b.cards.find((c) => c.id === id);
      if (card) card.note = note;
    });
  });

  bindPortingPanelEvents(app, root);
  bindModifyOrOutputPanelEvents(app, root);
  bindReleaseNotesPanelEvents(app, root);
  bindPortingShareModalEvents(app, root);

  // HTML5 Drag & Drop (intra-column reorder + cross-column move with drop placeholder)
  let draggingCardId = '';

  const clearDragClasses = () => {
    root.querySelectorAll('.of-kanban-drop-before, .of-kanban-drop-after, .drag-over, .dragging').forEach((el) => {
      el.classList.remove('of-kanban-drop-before', 'of-kanban-drop-after', 'drag-over', 'dragging');
    });
  };

  root.querySelectorAll<HTMLElement>('[data-porting-card]').forEach((cardEl) => {
    cardEl.addEventListener('dragstart', (ev) => {
      if (cardEl.getAttribute('draggable') !== 'true') {
        ev.preventDefault();
        return;
      }
      draggingCardId = cardEl.dataset.portingCard || '';
      cardEl.classList.add('dragging');
      if (ev.dataTransfer) {
        ev.dataTransfer.effectAllowed = 'move';
        ev.dataTransfer.setData('text/plain', draggingCardId);
      }
    });

    cardEl.addEventListener('dragend', () => {
      draggingCardId = '';
      clearDragClasses();
    });

    cardEl.addEventListener('dragover', (ev) => {
      const targetId = cardEl.dataset.portingCard || '';
      if (!draggingCardId || draggingCardId === targetId) return;
      ev.preventDefault();
      if (ev.dataTransfer) ev.dataTransfer.dropEffect = 'move';
      const rect = cardEl.getBoundingClientRect();
      const before = ev.clientY < rect.top + rect.height / 2;
      root.querySelectorAll('.of-kanban-drop-before, .of-kanban-drop-after').forEach((el) => {
        if (el !== cardEl) el.classList.remove('of-kanban-drop-before', 'of-kanban-drop-after');
      });
      cardEl.classList.toggle('of-kanban-drop-before', before);
      cardEl.classList.toggle('of-kanban-drop-after', !before);
    });

    cardEl.addEventListener('drop', (ev) => {
      ev.preventDefault();
      ev.stopPropagation();
      const sourceId = draggingCardId || ev.dataTransfer?.getData('text/plain') || '';
      const targetId = cardEl.dataset.portingCard || '';
      const targetCol = cardEl.dataset.portingCardCol as PortingColumnId;
      const rect = cardEl.getBoundingClientRect();
      const before = ev.clientY < rect.top + rect.height / 2;
      clearDragClasses();
      draggingCardId = '';
      if (!sourceId || !targetId || sourceId === targetId || !targetCol) return;
      app.movePortingCard(sourceId, targetCol, targetId, before);
    });
  });

  root.querySelectorAll<HTMLElement>('[data-porting-dropzone]').forEach((zoneEl) => {
    zoneEl.addEventListener('dragover', (ev) => {
      if (!draggingCardId) return;
      ev.preventDefault();
      if (ev.dataTransfer) ev.dataTransfer.dropEffect = 'move';
      zoneEl.closest('.of-kanban-col')?.classList.add('drag-over');
    });

    zoneEl.addEventListener('dragleave', (ev) => {
      if (!zoneEl.contains(ev.relatedTarget as Node | null)) {
        zoneEl.closest('.of-kanban-col')?.classList.remove('drag-over');
      }
    });

    zoneEl.addEventListener('drop', (ev) => {
      ev.preventDefault();
      const sourceId = draggingCardId || ev.dataTransfer?.getData('text/plain') || '';
      const targetCol = zoneEl.dataset.portingDropzone as PortingColumnId;
      clearDragClasses();
      draggingCardId = '';
      if (!sourceId || !targetCol) return;
      app.movePortingCard(sourceId, targetCol, null, false);
    });
  });
}
