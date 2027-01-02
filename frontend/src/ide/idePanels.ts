import { Backend } from '../bridge/backend';
import type { OmniForgeApp } from '../main';
import type { LogEntry, PortingCard } from '../types/models';
import { type NavZone, type ProjectSubTab } from '../ui/catalog';
import { NAV_ICONS, esc, formatBytes, outputFormatLabel, sourceBadgeHtml } from '../ui/format';
import { renderPortingCardInspectorHtml } from '../zones/porting';

let activeTreeCtxCleanup: (() => void) | null = null;
function closeActiveTreeCtxMenu(): void {
  if (activeTreeCtxCleanup) {
    activeTreeCtxCleanup();
  }
}

export interface IdeWorkspaceTabDef {
  id: string;
  label: string;
  zone: NavZone;
  projectTab?: ProjectSubTab;
  icon: string;
}

export const IDE_WORKSPACE_TABS: IdeWorkspaceTabDef[] = [
  { id: 'porting', label: '移植看板', zone: 'porting', icon: NAV_ICONS.kanban },
  { id: 'overview', label: '工作台', zone: 'projects', projectTab: 'overview', icon: NAV_ICONS.home },
  { id: 'packages', label: '整包 / OTA', zone: 'projects', projectTab: 'packages', icon: NAV_ICONS.box },
  { id: 'partitions', label: '分区 / Super', zone: 'projects', projectTab: 'partitions', icon: NAV_ICONS.layers },
  { id: 'edit', label: '改包 / 注入', zone: 'projects', projectTab: 'edit', icon: NAV_ICONS.wrench },
  { id: 'verify', label: 'AVB 签名', zone: 'projects', projectTab: 'verify', icon: NAV_ICONS.shield },
  { id: 'device_log', label: 'ADB 日志', zone: 'device_log', icon: NAV_ICONS.terminal },
];

export const IDE_UTILITY_TABS: IdeWorkspaceTabDef[] = [
  { id: 'plugins', label: '厂商插件', zone: 'projects', projectTab: 'plugins', icon: NAV_ICONS.puzzle },
  { id: 'schemes', label: '自动化管线', zone: 'schemes', icon: NAV_ICONS.pipeline },
  { id: 'app_logs', label: '运行日志', zone: 'app_logs', icon: NAV_ICONS.docLog },
  { id: 'settings', label: '设置', zone: 'settings', icon: NAV_ICONS.sliders },
];

function isTabActive(app: OmniForgeApp, tab: IdeWorkspaceTabDef): boolean {
  if (tab.zone === 'projects') {
    return app.activeZone === 'projects' && app.projectTab === tab.projectTab;
  }
  return app.activeZone === tab.zone;
}

function baseName(p: string): string {
  const clean = (p || '').trim().replace(/[\\/]+$/, '');
  if (!clean) return '';
  const parts = clean.split(/[\\/]/);
  return parts[parts.length - 1] || clean;
}

function partitionAccentTone(name: string): string {
  const n = (name || '').toLowerCase();
  if (n.includes('system')) return 'is-orange';
  if (n.includes('vendor')) return 'is-teal';
  if (n.includes('boot')) return 'is-amber';
  if (n.includes('super')) return 'is-violet';
  return 'is-neutral';
}

export function renderIdeTopBarHtml(app: OmniForgeApp): string {
  const st = app.state!;
  const runningTasks = (st.tasks ?? []).filter((t) => t.status === 'running' || t.status === 'queued').length;
  const activeBoard = app.getActivePortingBoard();
  const activeWt = app.partitionWorkTrees.find((w) => w.workTree === app.getActiveEditWorkTree());
  const onlineDev = (app.devDevices ?? []).find((d) => d.serial === app.devSelectedSerial || d.state === 'device');

  const breadcrumb =
    app.activeZone === 'porting' && activeBoard
      ? `移植 / ${activeBoard.name}`
      : activeWt
        ? `工程 / ${activeWt.projectName} / ${activeWt.partition}`
        : app.getZoneHeaderMeta().title;

  const primaryCtaHtml =
    app.activeZone === 'porting' && activeBoard
      ? `<button type="button" class="md3-btn md3-btn-filled md3-btn-sm of-ide-cta" data-porting-action="run-all" ${activeBoard.runState?.running ? 'disabled' : ''}>
          ${NAV_ICONS.play}
          <span>${activeBoard.runState?.running ? '移植运行中…' : '开始移植'}</span>
        </button>`
      : `<button type="button" class="md3-btn md3-btn-filled md3-btn-sm of-ide-cta" data-zone="porting">
          ${NAV_ICONS.kanban}
          <span>移植看板</span>
        </button>`;

  return `
    <header class="of-ide-topbar">
      <div class="of-ide-top-left">
        <div class="of-brand-row" title="OmniForge v${esc(st.appVersion || '0.0.0-dev')}">
          <span class="of-brand-mark">OF</span>
          <div class="of-ide-brand-stack">
            <div class="of-ide-brand-line">
              <span class="of-brand-name">OmniForge</span>
              <span class="of-ide-ver-chip md3-mono">v${esc(st.appVersion || '0.0.0-dev')}</span>
            </div>
            <span class="of-ide-breadcrumb" title="${esc(breadcrumb)}">${esc(breadcrumb)}</span>
          </div>
        </div>
      </div>

      <div class="of-ide-top-center">
        <div class="of-quick-search-wrap">
          <input type="search" class="of-quick-search-input" data-action="feature-search"
            placeholder="搜索功能、分区、工程、看板… (Ctrl+K)"
            value="${esc(app.featureSearchQuery)}" />
          <div data-role="quick-search-results">${app.renderQuickSearchResultsHtml()}</div>
        </div>
      </div>

      <div class="of-ide-top-right">
        <div class="of-ide-layout-toggles" role="group" aria-label="布局面板切换">
          <button type="button" class="of-icon-btn ${app.sidebarCollapsed ? '' : 'is-active'}" data-action="toggle-sidebar"
            title="${app.sidebarCollapsed ? '展开左侧项目/分区树 (Ctrl+B)' : '折叠左侧项目/分区树 (Ctrl+B)'}" aria-label="切换左栏">
            ${NAV_ICONS.panelLeft}
          </button>
          <button type="button" class="of-icon-btn ${app.ideConsoleOpen ? 'is-active' : ''}" data-action="toggle-ide-console"
            title="${app.ideConsoleOpen ? '折叠底部日志控制台 (Ctrl+J)' : '展开底部日志控制台 (Ctrl+J)'}" aria-label="切换底栏日志台">
            ${NAV_ICONS.panelBottom}
          </button>
          <button type="button" class="of-icon-btn ${app.ideRightCollapsed ? '' : 'is-active'}" data-action="toggle-ide-inspector"
            title="${app.ideRightCollapsed ? '展开右侧属性检查器 (Ctrl+Alt+B)' : '折叠右侧属性检查器 (Ctrl+Alt+B)'}" aria-label="切换右栏检查器">
            ${NAV_ICONS.panelRight}
          </button>
        </div>

        ${
          app.updateCheck?.updateAvailable
            ? `<button type="button" class="of-status-pill" data-action="goto-updates" title="发现新版本 ${esc(app.updateCheck.latestTag)}">
                <span class="of-status-dot busy"></span>
                <span>新版本 ${esc(app.updateCheck.latestTag)}</span>
              </button>`
            : ''
        }

        ${
          onlineDev
            ? `<button type="button" class="of-status-pill of-ide-adb-pill" data-zone="device_log" title="ADB 设备在线：${esc(onlineDev.serial)}">
                <span class="of-status-dot ok"></span>
                <span>${esc(onlineDev.model || onlineDev.serial)}</span>
              </button>`
            : `<button type="button" class="of-status-pill" data-action="goto-applogs" title="点击查看程序运行日志">
                <span class="of-status-dot ${runningTasks > 0 ? 'busy' : ''}"></span>
                <span>${runningTasks > 0 ? `${runningTasks} 运行中` : '就绪'}</span>
              </button>`
        }

        <button type="button" class="of-icon-btn" data-action="open-feedback"
          title="问题反馈 / 功能建议（一键提交 GitHub 或作者邮箱并上传全部日志）" aria-label="问题与建议反馈">
          ${NAV_ICONS.feedback}
        </button>
        <button type="button" class="of-icon-btn" data-action="open-onboarding"
          title="新手引导与功能详解" aria-label="使用引导与介绍">
          ${NAV_ICONS.help}
        </button>
        <button type="button" class="of-icon-btn" data-action="quick-hide-tray"
          title="最小化到系统托盘（后台继续运行）" aria-label="最小化到系统托盘">
          ${NAV_ICONS.tray}
        </button>
        <button type="button" class="of-icon-btn" data-action="quick-toggle-theme"
          title="切换浅色 / 深色模式（当前：${app.monet!.isDark ? '深色' : '浅色'} · ${esc(app.monet!.seedHex)}）"
          aria-label="切换浅色或深色模式">
          ${app.monet!.isDark ? NAV_ICONS.sun : NAV_ICONS.moon}
        </button>
        ${primaryCtaHtml}
      </div>
    </header>
  `;
}

export function renderIdeWorkspaceTabsHtml(app: OmniForgeApp): string {
  const resumableCount = app.taskCheckpoints.filter((c) => c.status === 'interrupted' || c.status === 'failed').length;
  const runningTasks = (app.state?.tasks ?? []).filter((t) => t.status === 'running' || t.status === 'queued').length;

  return `
    <nav class="of-ide-tabbar" role="tablist" aria-label="工作区标签页">
      <div class="of-ide-tabs-scroll">
        ${IDE_WORKSPACE_TABS.map((tab) => {
          const active = isTabActive(app, tab);
          const showDot = tab.id === 'overview' && (resumableCount > 0 || runningTasks > 0);
          const attr =
            tab.zone === 'projects' && tab.projectTab
              ? `data-sidebar-project-tab="${esc(tab.projectTab)}"`
              : `data-zone="${esc(tab.zone)}"`;
          return `
            <button type="button" role="tab" aria-selected="${active ? 'true' : 'false'}"
              class="of-ide-tab ${active ? 'active' : ''}" ${attr}>
              <span>${esc(tab.label)}</span>
              ${showDot ? '<span class="of-nav-dot" aria-hidden="true"></span>' : ''}
            </button>`;
        }).join('')}
      </div>
      <div class="of-ide-tab-utilities" role="group" aria-label="辅助入口">
        ${IDE_UTILITY_TABS.map((tab) => {
          const active = isTabActive(app, tab);
          const attr =
            tab.zone === 'projects' && tab.projectTab
              ? `data-sidebar-project-tab="${esc(tab.projectTab)}"`
              : `data-zone="${esc(tab.zone)}"`;
          return `
            <button type="button" class="of-icon-btn of-icon-btn-sm ${active ? 'is-active' : ''}" ${attr} title="${esc(tab.label)}" aria-label="${esc(tab.label)}">
              ${tab.icon}
            </button>`;
        }).join('')}
      </div>
    </nav>
  `;
}

export function renderIdeLeftTreeHtml(app: OmniForgeApp): string {
  const st = app.state!;
  const q = (app.ideTreeFilter || '').trim().toLowerCase();
  const activeEditTree = app.getActiveEditWorkTree();
  const activeBoard = app.getActivePortingBoard();
  const matchesFilter = (text: string) => !q || text.toLowerCase().includes(q);

  // 1. Active porting board inputs (donor, base, GSI, external files)
  const inputCards: PortingCard[] = activeBoard ? activeBoard.cards.filter((c) => c.type.startsWith('input_')) : [];
  const externalFiles: { cardId: string; path: string; name: string }[] = [];
  for (const c of inputCards) {
    if (c.type === 'input_external' && Array.isArray(c.config?.files)) {
      for (const f of c.config.files as Array<string | { path?: string; target?: string }>) {
        const rawPath = typeof f === 'string' ? f : f && typeof f.path === 'string' ? f.path : '';
        if (rawPath.trim()) {
          externalFiles.push({ cardId: c.id, path: rawPath, name: baseName(rawPath) });
        }
      }
    }
  }

  const visibleInputCards = inputCards.filter((c) => {
    const src = String(c.config?.sourcePath || c.config?.unpackedRoot || '');
    return matchesFilter(`${c.title} ${c.type} ${src} ${c.subtitle || ''}`);
  });
  const visibleWorkTrees = app.partitionWorkTrees.filter((w) =>
    matchesFilter(`${w.partition} ${w.projectName} ${w.filesystem} ${w.workTree}`),
  );
  const visibleBoots = app.bootWorkDirs.filter((b) => matchesFilter(`boot ${b.projectName} ${b.workDir}`));
  const visibleVBoots = app.vendorBootWorkDirs.filter((b) =>
    matchesFilter(`vendor_boot ${b.projectName} ${b.workDir}`),
  );
  const visibleFastboot = app.fastbootProjects.filter((fp) =>
    matchesFilter(`${baseName(fp.source)} ${fp.source} ${fp.directory}`),
  );
  const visibleExternal = externalFiles.filter((ef) => matchesFilter(`${ef.name} ${ef.path}`));

  const disk = st.projectsDisk;
  const usedBytes = disk && disk.totalBytes > disk.freeBytes ? disk.totalBytes - disk.freeBytes : 0;
  const usedPct = disk && disk.totalBytes > 0 ? Math.min(100, Math.round((usedBytes / disk.totalBytes) * 100)) : 0;

  return `
    <aside class="of-ide-left" aria-label="项目与分区树">
      <div class="of-ide-pane-head">
        <span class="of-ide-pane-title">项目 / 分区树</span>
        <div class="of-ide-pane-head-actions">
          <button type="button" class="of-icon-btn of-icon-btn-xs" data-ide-jump-tool="packages:mod-fastboot" title="导入整包 / OTA">+</button>
          <button type="button" class="of-icon-btn of-icon-btn-xs" data-action="toggle-sidebar" title="折叠左栏 (Ctrl+B)">«</button>
        </div>
      </div>

      <div class="of-ide-tree-search">
        <input type="search" class="md3-input of-ide-tree-filter" data-action="ide-tree-filter"
          placeholder="筛选分区、包、文件…" value="${esc(app.ideTreeFilter || '')}" />
      </div>

      <div class="of-ide-tree-scroll">
        <!-- Quick Active Worktree Switcher / Empty State (preserves core selectors & workflow) -->
        <div class="of-active-wt-card" title="${esc(activeEditTree || '尚未选择已解包分区')}">
          <div class="of-active-wt-kicker">
            <span>活动分区工程</span>
            ${app.partitionWorkTrees.length > 0 ? `<span class="md3-mono">${app.partitionWorkTrees.length}</span>` : ''}
          </div>
          ${
            app.partitionWorkTrees.length > 0
              ? `<select class="of-active-wt-select" data-action="sidebar-switch-wt" aria-label="切换当前活动分区工程">
                  ${app.partitionWorkTrees
                    .map(
                      (w) => `
                    <option value="${esc(w.workTree)}" ${w.workTree === activeEditTree ? 'selected' : ''}>
                      ${esc(w.partition || w.projectName)} (${esc((w.filesystem || '').toUpperCase())})
                    </option>`,
                    )
                    .join('')}
                </select>`
              : app.renderSidebarEmptyActionsHtml()
          }
        </div>

        <!-- Group 1: Porting Inputs (Donor / Base / GSI) -->
        <details class="of-ide-tree-group" data-details-key="ide-tree-porting" open>
          <summary class="of-ide-tree-summary">
            <span>移植输入包</span>
            <span class="of-ide-tree-count">${visibleInputCards.length}</span>
          </summary>
          <div class="of-ide-tree-list">
            ${
              visibleInputCards.length > 0
                ? visibleInputCards
                    .map((c) => {
                      const src = String(c.config?.sourcePath || c.config?.unpackedRoot || '');
                      const roleTag =
                        c.type === 'input_donor'
                          ? '供体'
                          : c.type === 'input_base'
                            ? '底包'
                            : c.type === 'input_gsi'
                              ? 'GSI'
                              : c.type === 'input_external'
                                ? '外部'
                                : '工程';
                      const selected = app.activeZone === 'porting' && app.portingSelectedCardId === c.id;
                      return `
                        <button type="button" class="of-ide-tree-item ${selected ? 'active' : ''}" data-ide-tree-porting-card="${esc(c.id)}" title="${esc(src || c.title)}">
                          <span class="of-ide-node-dot ${c.type === 'input_donor' ? 'is-orange' : c.type === 'input_base' ? 'is-teal' : 'is-amber'}"></span>
                          <span class="of-ide-node-main">
                            <span class="of-ide-node-title">${esc(c.title)}</span>
                            <span class="of-ide-node-sub">${esc(src ? baseName(src) : '点击配置输入路径')}</span>
                          </span>
                          <span class="of-ide-node-tag">${roleTag}</span>
                        </button>`;
                    })
                    .join('')
                : `<button type="button" class="of-ide-tree-empty of-ide-tree-empty-btn" data-zone="porting">去「移植看板」添加供体 / 底包卡片 →</button>`
            }
          </div>
        </details>

        <!-- Group 2: Unpacked Partitions (Click opens Editor!) -->
        <details class="of-ide-tree-group" data-details-key="ide-tree-partitions" open>
          <summary class="of-ide-tree-summary">
            <span>固件分区</span>
            <span class="of-ide-tree-count">${visibleWorkTrees.length + visibleBoots.length + visibleVBoots.length}</span>
          </summary>
          <div class="of-ide-tree-list">
            ${visibleWorkTrees
              .map((w) => {
                const selected =
                  w.workTree === activeEditTree &&
                  app.activeZone === 'projects' &&
                  (app.projectTab === 'edit' ||
                    app.projectTab === 'overview' ||
                    (app.projectTab === 'partitions' && app.getActiveTool('partitions') === 'mod-repack'));
                return `
                  <button type="button" class="of-ide-tree-item ${selected ? 'active' : ''}" data-ide-tree-wt="${esc(w.workTree)}" title="${esc(`${w.projectName} · ${w.workTree}（右键更多操作）`)}">
                    <span class="of-ide-node-dot ${partitionAccentTone(w.partition)}"></span>
                    <span class="of-ide-node-main">
                      <span class="of-ide-node-title">${esc(w.partition || w.projectName)}</span>
                      <span class="of-ide-node-sub">${esc(w.projectName)}${w.logicalBytes ? ` · ${formatBytes(w.logicalBytes)}` : ''} · ${esc((w.filesystem || 'fs').toLowerCase())}</span>
                    </span>
                    <span class="of-ide-node-tag md3-mono">${esc((w.partition || 'part') + '.img')}</span>
                  </button>`;
              })
              .join('')}
            ${visibleBoots
              .map((b) => {
                const selected =
                  b.workDir === app.selectedBootWorkDir &&
                  app.activeZone === 'projects' &&
                  app.projectTab === 'partitions' &&
                  app.bootStudioSubTab === 'boot';
                return `
                  <button type="button" class="of-ide-tree-item ${selected ? 'active' : ''}" data-ide-tree-boot="${esc(b.workDir)}" title="${esc(`${b.projectName} · ${b.workDir}`)}">
                    <span class="of-ide-node-dot is-amber"></span>
                    <span class="of-ide-node-main">
                      <span class="of-ide-node-title">boot</span>
                      <span class="of-ide-node-sub">${esc(b.projectName)} · ${formatBytes(b.meta.originalFileSize)} · v${b.meta.headerVersion}</span>
                    </span>
                    <span class="of-ide-node-tag md3-mono">boot.img</span>
                  </button>`;
              })
              .join('')}
            ${visibleVBoots
              .map((vb) => {
                const selected =
                  vb.workDir === app.selectedVendorBootWorkDir &&
                  app.activeZone === 'projects' &&
                  app.projectTab === 'partitions' &&
                  app.bootStudioSubTab === 'vendor_boot';
                return `
                  <button type="button" class="of-ide-tree-item ${selected ? 'active' : ''}" data-ide-tree-vboot="${esc(vb.workDir)}" title="${esc(`${vb.projectName} · ${vb.workDir}`)}">
                    <span class="of-ide-node-dot is-violet"></span>
                    <span class="of-ide-node-main">
                      <span class="of-ide-node-title">vendor_boot</span>
                      <span class="of-ide-node-sub">${esc(vb.projectName)} · ${vb.fstabCount} fstab · v${vb.headerVersion}</span>
                    </span>
                    <span class="of-ide-node-tag md3-mono">vboot</span>
                  </button>`;
              })
              .join('')}
            ${
              visibleWorkTrees.length + visibleBoots.length + visibleVBoots.length === 0
                ? `<button type="button" class="of-ide-tree-empty of-ide-tree-empty-btn" data-ide-jump-tool="partitions:mod-unpack">暂无已解包分区，点击去解包镜像 →</button>`
                : ''
            }
          </div>
        </details>

        <!-- Group 3: Fastboot Projects & External Files -->
        <details class="of-ide-tree-group" data-details-key="ide-tree-fastboot" ${visibleFastboot.length + visibleExternal.length > 0 ? 'open' : ''}>
          <summary class="of-ide-tree-summary">
            <span>整包工程与外部文件</span>
            <span class="of-ide-tree-count">${visibleFastboot.length + visibleExternal.length}</span>
          </summary>
          <div class="of-ide-tree-list">
            ${visibleFastboot
              .map(
                (fp) => `
              <button type="button" class="of-ide-tree-item ${app.activeZone === 'projects' && app.projectTab === 'packages' && app.fastbootProject?.id === fp.id ? 'active' : ''}" data-ide-tree-fb="${esc(fp.id)}" title="${esc(fp.directory)}">
                <span class="of-ide-node-dot is-teal"></span>
                <span class="of-ide-node-main">
                  <span class="of-ide-node-title">${esc(baseName(fp.source) || baseName(fp.directory) || fp.id)}</span>
                  <span class="of-ide-node-sub">${fp.imageCount} 个镜像 · 线刷包</span>
                </span>
                <span class="of-ide-node-tag">工程</span>
              </button>`,
              )
              .join('')}
            ${visibleExternal
              .map(
                (ef) => `
              <button type="button" class="of-ide-tree-item" data-ide-tree-porting-card="${esc(ef.cardId)}" title="${esc(ef.path)}">
                <span class="of-ide-node-dot is-neutral"></span>
                <span class="of-ide-node-main">
                  <span class="of-ide-node-title">${esc(ef.name)}</span>
                  <span class="of-ide-node-sub">外部附加文件</span>
                </span>
                <span class="of-ide-node-tag">外部</span>
              </button>`,
              )
              .join('')}
            ${
              visibleFastboot.length + visibleExternal.length === 0
                ? `<div class="of-ide-tree-empty">暂无线刷包工程或外部文件</div>`
                : ''
            }
          </div>
        </details>
      </div>

      <!-- Footer: Disk Space Status -->
      <div class="of-ide-tree-footer">
        <div class="of-ide-disk-head">
          <span>${NAV_ICONS.hardDrive} 工作区存储</span>
          <span class="md3-mono">${disk ? `可用 ${formatBytes(disk.freeBytes)}` : '待检测'}</span>
        </div>
        ${
          disk && disk.totalBytes > 0
            ? `<div class="md3-progress-track" style="height:5px; margin:5px 0;">
                <div class="md3-progress-fill" style="width:${usedPct}%;"></div>
              </div>
              <div class="of-ide-disk-foot">
                <span>已用 ${usedPct}% / ${formatBytes(disk.totalBytes)}</span>
                <button type="button" class="of-ide-link-btn" data-ide-open-cleanup>清理管理</button>
              </div>`
            : `<button type="button" class="of-ide-link-btn" data-ide-open-cleanup>查看空间与清理</button>`
        }
      </div>
    </aside>
  `;
}

export function renderIdeRightInspectorHtml(app: OmniForgeApp): string {
  const st = app.state!;
  const eff = st.effective;
  const activeBoard = app.getActivePortingBoard();
  const selectedCard =
    app.activeZone === 'porting' && activeBoard
      ? activeBoard.cards.find((c) => c.id === app.portingSelectedCardId) || null
      : null;

  // Mode A: Porting Card Selected -> Full Interactive Porting Inspector!
  if (selectedCard) {
    return `
      <aside class="of-ide-right is-wide" aria-label="卡片属性检查器">
        <div class="of-ide-pane-head">
          <span class="of-ide-pane-title">属性检查器 · 卡片</span>
          <button type="button" class="of-icon-btn of-icon-btn-xs" data-action="toggle-ide-inspector" title="折叠右栏">»</button>
        </div>
        <div class="of-ide-inspector-scroll">
          ${renderPortingCardInspectorHtml(app)}
        </div>
      </aside>
    `;
  }

  // Mode B: Contextual Inspector for Active Partition / Boot / Device / Board / Tool
  const activeWt = app.partitionWorkTrees.find((w) => w.workTree === app.getActiveEditWorkTree()) || null;
  const activeBoot = app.bootWorkDirs.find((b) => b.workDir === app.selectedBootWorkDir) || null;
  const activeVBoot = app.vendorBootWorkDirs.find((b) => b.workDir === app.selectedVendorBootWorkDir) || null;
  const activeScheme = app.schemes.find((s) => s.active) || null;

  let heroHtml = '';
  let propsRowsHtml = '';
  let quickActionsHtml = '';

  if (app.activeZone === 'porting' && activeBoard) {
    const enabledCnt = activeBoard.cards.filter((c) => c.enabled).length;
    const okCnt = activeBoard.cards.filter((c) => c.status === 'succeeded').length;
    const failCnt = activeBoard.cards.filter((c) => c.status === 'failed').length;
    heroHtml = `
      <div class="of-ide-insp-hero">
        <div class="of-ide-insp-icon">${NAV_ICONS.kanban}</div>
        <div class="of-ide-insp-hero-text">
          <strong>${esc(activeBoard.name)}</strong>
          <span>四列自由编排移植看板 · v${activeBoard.version || 1}</span>
        </div>
      </div>`;
    propsRowsHtml = `
      <div class="of-ide-kv"><span>移植类型</span><strong>${esc(activeBoard.portType)}</strong></div>
      <div class="of-ide-kv"><span>卡片统计</span><strong>${activeBoard.cards.length} 张（启用 ${enabledCnt}）</strong></div>
      <div class="of-ide-kv"><span>已完成 / 失败</span><strong>${okCnt} / ${failCnt}</strong></div>
      <div class="of-ide-kv"><span>供体机型</span><strong>${esc(activeBoard.donorModel || '未填')}</strong></div>
      <div class="of-ide-kv"><span>目标机型</span><strong>${esc(activeBoard.targetModel || '未填')}</strong></div>`;
    quickActionsHtml = `
      <p class="of-setting-sub" style="margin:6px 0;">点击中区任意卡片即可在此检查器编辑详细参数、执行单步或回滚快照。</p>
      <div class="of-ide-insp-btn-grid">
        <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-porting-action="validate-board">校验配置</button>
        <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-porting-action="open-share-modal">分享配方</button>
      </div>`;
  } else if (
    app.activeZone === 'projects' &&
    app.projectTab === 'partitions' &&
    app.getActiveTool('partitions') === 'mod-boot-studio' &&
    (activeBoot || activeVBoot)
  ) {
    if (app.bootStudioSubTab === 'vendor_boot' && activeVBoot) {
      heroHtml = `
        <div class="of-ide-insp-hero">
          <div class="of-ide-insp-icon">${NAV_ICONS.layers}</div>
          <div class="of-ide-insp-hero-text">
            <strong>vendor_boot</strong>
            <span>${esc(activeVBoot.projectName)} · Header v${activeVBoot.headerVersion}</span>
          </div>
        </div>`;
      propsRowsHtml = `
        <div class="of-ide-kv"><span>镜像类型</span><strong>vendor_boot.img</strong></div>
        <div class="of-ide-kv"><span>fstab 数量</span><strong>${activeVBoot.fstabCount} 个</strong></div>
        <div class="of-ide-kv"><span>工作目录</span><strong class="md3-mono">${esc(baseName(activeVBoot.workDir))}</strong></div>`;
      quickActionsHtml = `
        <div class="of-ide-insp-btn-grid">
          <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-open-path="${esc(activeVBoot.workDir)}">打开目录</button>
        </div>`;
    } else if (activeBoot) {
      heroHtml = `
        <div class="of-ide-insp-hero">
          <div class="of-ide-insp-icon">${NAV_ICONS.layers}</div>
          <div class="of-ide-insp-hero-text">
            <strong>boot</strong>
            <span>${esc(activeBoot.projectName)} · Header v${activeBoot.meta.headerVersion}</span>
          </div>
        </div>`;
      propsRowsHtml = `
        <div class="of-ide-kv"><span>原文件大小</span><strong>${formatBytes(activeBoot.meta.originalFileSize)}</strong></div>
        <div class="of-ide-kv"><span>页大小</span><strong>${activeBoot.meta.pageSize} B</strong></div>
        <div class="of-ide-kv"><span>Ramdisk 格式</span><strong>${esc(activeBoot.meta.ramdiskFormat)}</strong></div>
        <div class="of-ide-kv"><span>AVB Footer</span><strong>${activeBoot.meta.hasAvbFooter ? '包含' : '无'}</strong></div>`;
      quickActionsHtml = `
        <div class="of-ide-insp-btn-grid">
          <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-open-path="${esc(activeBoot.workDir)}">打开目录</button>
          <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-ide-jump-tool="edit:mod-root">离线 Root</button>
        </div>`;
    }
  } else if (activeWt) {
    heroHtml = `
      <div class="of-ide-insp-hero">
        <div class="of-ide-insp-icon">${NAV_ICONS.box}</div>
        <div class="of-ide-insp-hero-text">
          <strong>${esc(activeWt.partition || activeWt.projectName)}</strong>
          <span>${esc((activeWt.filesystem || '未知').toUpperCase())} · ${activeWt.logicalBytes ? formatBytes(activeWt.logicalBytes) : '已解包工作树'}</span>
        </div>
      </div>`;
    propsRowsHtml = `
      <div class="of-ide-kv"><span>分区名</span><strong>${esc(activeWt.partition || '—')}</strong></div>
      <div class="of-ide-kv"><span>文件系统</span><strong>${esc((activeWt.filesystem || '未知').toUpperCase())}</strong></div>
      <div class="of-ide-kv"><span>逻辑大小</span><strong>${activeWt.logicalBytes ? formatBytes(activeWt.logicalBytes) : '未记录'}</strong></div>
      <div class="of-ide-kv"><span>来源 Sparse</span><strong>${activeWt.wasSparse ? '是 (Android Sparse)' : '否 (Raw)'}</strong></div>
      <div class="of-ide-kv"><span>所属工程</span><strong>${esc(activeWt.projectName)}</strong></div>`;
    quickActionsHtml = `
      <div class="of-ide-insp-btn-grid">
        <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-open-path="${esc(activeWt.workTree)}">打开目录</button>
        <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-ide-jump-tool="edit:mod-prop">Prop 编辑</button>
        <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-ide-jump-tool="edit:mod-debloat">预装精简</button>
        <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-ide-jump-tool="partitions:mod-repack">回打包</button>
        <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-studio-ext-diff="${esc(activeWt.workTree)}">改动体检</button>
        <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-ide-jump-tool="verify:mod-avb">刷前预检</button>
      </div>`;
  } else {
    const meta = app.getZoneHeaderMeta();
    heroHtml = `
      <div class="of-ide-insp-hero">
        <div class="of-ide-insp-icon">${NAV_ICONS.sliders}</div>
        <div class="of-ide-insp-hero-text">
          <strong>${esc(meta.title)}</strong>
          <span>${esc(meta.subtitle)}</span>
        </div>
      </div>`;
    propsRowsHtml = `
      <div class="of-ide-kv"><span>已解包分区</span><strong>${app.partitionWorkTrees.length} 个</strong></div>
      <div class="of-ide-kv"><span>AVB 本地密钥</span><strong>${app.storedAVBKeys.length} 把</strong></div>
      <div class="of-ide-kv"><span>已就绪插件</span><strong>${(app.pluginWorkspace?.plugins ?? []).filter((p) => p.status === 'ready').length} 个</strong></div>
      <div class="of-ide-kv"><span>当前激活方案</span><strong>${esc(activeScheme?.document.meta.name || '未激活')}</strong></div>`;
    quickActionsHtml = `
      <div class="of-ide-insp-btn-grid">
        <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-sidebar-project-tab="packages">导入整包</button>
        <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-zone="porting">移植看板</button>
      </div>`;
  }

  return `
    <aside class="of-ide-right" aria-label="属性检查器">
      <div class="of-ide-pane-head">
        <span class="of-ide-pane-title">属性检查器</span>
        <button type="button" class="of-icon-btn of-icon-btn-xs" data-action="toggle-ide-inspector" title="折叠右栏">»</button>
      </div>

      <div class="of-ide-inspector-scroll">
        ${heroHtml}
        ${quickActionsHtml}

        <div class="of-ide-insp-section">
          <div class="of-ide-insp-sec-title">基本属性</div>
          ${propsRowsHtml}
        </div>

        <div class="of-ide-insp-section">
          <div class="of-ide-insp-sec-title">当前生效打包参数</div>
          <div class="of-ide-kv">
            <span>压缩等级 ${sourceBadgeHtml(eff.compressionLevel)}</span>
            <strong class="md3-mono">${eff.compressionLevel.value}</strong>
          </div>
          <div class="of-ide-kv">
            <span>输出形式 ${sourceBadgeHtml(eff.outputFormat)}</span>
            <strong>${esc(outputFormatLabel(eff.outputFormat.value))}</strong>
          </div>
          <div class="of-ide-kv">
            <span>解回校验 ${sourceBadgeHtml(eff.verifyAfterRepack)}</span>
            <strong>${eff.verifyAfterRepack.value ? '开启' : '关闭'}</strong>
          </div>
        </div>

        <div class="of-ide-insp-section">
          <div class="of-ide-insp-sec-title">工具说明</div>
          <p class="of-setting-sub" style="margin:0; line-height:1.55;">
            在左侧「项目 / 分区树」点击已解包分区可直接切换并打开对应编辑器；在「移植看板」选中卡片可在此编辑卡片配置、运行单步与回滚快照。
          </p>
        </div>
      </div>
    </aside>
  `;
}

export function renderIdeBottomConsoleHtml(app: OmniForgeApp): string {
  const runningTasks = (app.state?.tasks ?? []).filter((t) => t.status === 'running' || t.status === 'queued').length;
  const lvlFilter = app.ideConsoleLevel || 'ALL';
  const allEntries: LogEntry[] = app.getGlobalConsoleLogs();
  const filtered =
    lvlFilter === 'ALL' ? allEntries : allEntries.filter((e) => (e.level || '').toUpperCase() === lvlFilter);
  const shown = filtered.slice(-80);
  const errCount = allEntries.filter((e) => e.level === 'ERROR').length;
  const warnCount = allEntries.filter((e) => e.level === 'WARN').length;

  return `
    <section class="of-ide-bottom ${app.ideConsoleOpen ? 'is-open' : 'is-collapsed'}" aria-label="全局日志控制台">
      <div class="of-ide-console-bar">
        <div class="of-ide-console-left">
          <button type="button" class="of-ide-console-toggle" data-action="toggle-ide-console">
            <span>${app.ideConsoleOpen ? '▾' : '▸'}</span>
            <strong>日志控制台</strong>
          </button>
          <span class="of-ide-console-state ${runningTasks > 0 ? 'busy' : ''}">
            <span class="of-status-dot ${runningTasks > 0 ? 'busy' : 'ok'}"></span>
            ${runningTasks > 0 ? `运行中 (${runningTasks})` : '空闲'}
          </span>
          <div class="of-ide-console-chips" role="group" aria-label="日志级别过滤">
            ${(['ALL', 'INFO', 'WARN', 'ERROR', 'DEBUG'] as const)
              .map(
                (lvl) => `
              <button type="button" class="of-chip of-ide-mini-chip ${lvlFilter === lvl ? 'active' : ''}" data-ide-console-lvl="${lvl}">
                ${lvl === 'ALL' ? '全部' : lvl}
              </button>`,
              )
              .join('')}
          </div>
        </div>
        <div class="of-ide-console-right">
          <span class="of-ide-stat-ok md3-mono" title="日志统计">${errCount} 错误 · ${warnCount} 警告</span>
          <button type="button" class="of-icon-btn of-icon-btn-xs" data-action="ide-console-clear" title="清空视图" aria-label="清空视图">×</button>
          <button type="button" class="of-icon-btn of-icon-btn-xs" data-action="goto-applogs" title="打开完整日志页" aria-label="完整日志页">⤢</button>
        </div>
      </div>

      ${
        app.ideConsoleOpen
          ? `<div class="of-ide-console-body md3-mono" data-role="ide-console-body">
              ${
                shown.length === 0
                  ? `<div class="of-ide-console-empty">暂无匹配的全局运行日志（启动任务或执行操作后实时输出）。</div>`
                  : shown
                      .map((e) => {
                        const ts = (e.timestamp || '').slice(11, 19) || e.timestamp || '';
                        const lvl = (e.level || 'INFO').toUpperCase();
                        return `
                          <div class="of-ide-console-line is-${lvl.toLowerCase()}">
                            <span class="of-ide-cl-ts">[${esc(ts)}]</span>
                            <span class="of-ide-cl-lvl">[${esc(lvl)}]</span>
                            <span class="of-ide-cl-tag">[${esc(e.tag || 'app')}]</span>
                            <span class="of-ide-cl-msg">${esc(e.message)}</span>
                          </div>`;
                      })
                      .join('')
              }
            </div>`
          : ''
      }
    </section>
  `;
}

export function bindIdePanelEvents(app: OmniForgeApp, root: HTMLElement): void {
  closeActiveTreeCtxMenu();
  root.querySelectorAll('[data-action="toggle-ide-inspector"]').forEach((el) => {
    el.addEventListener('click', () => {
      app.ideRightCollapsed = !app.ideRightCollapsed;
      try {
        window.localStorage.setItem('of_ide_right_collapsed', app.ideRightCollapsed ? '1' : '0');
      } catch {
        // Ignore storage error
      }
      app.render();
    });
  });

  // Tab bar horizontal wheel scroll + arrow buttons
  const tabsScroll = root.querySelector<HTMLElement>('.of-ide-tabs-scroll');
  if (tabsScroll) {
    tabsScroll.addEventListener(
      'wheel',
      (ev) => {
        if (Math.abs(ev.deltaY) > Math.abs(ev.deltaX) && tabsScroll.scrollWidth > tabsScroll.clientWidth) {
          ev.preventDefault();
          tabsScroll.scrollLeft += ev.deltaY;
        }
      },
      { passive: false },
    );
  }
  root.querySelector('[data-action="ide-tabs-scroll-left"]')?.addEventListener('click', () => {
    if (tabsScroll) tabsScroll.scrollBy({ left: -220, behavior: 'smooth' });
  });
  root.querySelector('[data-action="ide-tabs-scroll-right"]')?.addEventListener('click', () => {
    if (tabsScroll) tabsScroll.scrollBy({ left: 220, behavior: 'smooth' });
  });

  root.querySelectorAll('[data-action="toggle-ide-console"]').forEach((el) => {
    el.addEventListener('click', () => {
      app.ideConsoleOpen = !app.ideConsoleOpen;
      try {
        window.localStorage.setItem('of_ide_console_open', app.ideConsoleOpen ? '1' : '0');
      } catch {
        // Ignore storage error
      }
      app.render();
    });
  });

  root.querySelector('[data-action="ide-console-clear"]')?.addEventListener('click', () => {
    app.clearGlobalConsoleView();
    app.render();
  });

  root.querySelectorAll<HTMLButtonElement>('[data-ide-console-lvl]').forEach((btn) => {
    btn.addEventListener('click', () => {
      app.ideConsoleLevel = (btn.dataset.ideConsoleLvl || 'ALL') as typeof app.ideConsoleLevel;
      if (!app.ideConsoleOpen) app.ideConsoleOpen = true;
      app.render();
    });
  });

  root.querySelector<HTMLInputElement>('[data-action="ide-tree-filter"]')?.addEventListener('input', (ev) => {
    const el = ev.currentTarget as HTMLInputElement;
    const start = el.selectionStart ?? el.value.length;
    const end = el.selectionEnd ?? el.value.length;
    app.ideTreeFilter = el.value;
    if (app.imeComposing) return;
    app.render();
    const next = document.querySelector<HTMLInputElement>('[data-action="ide-tree-filter"]');
    if (next) {
      next.focus();
      next.setSelectionRange(start, end);
    }
  });

  // Left tree -> Partition worktree click: stay in current edit/repack tool if applicable, else open Prop Editor
  root.querySelectorAll<HTMLButtonElement>('[data-ide-tree-wt]').forEach((btn) => {
    btn.addEventListener('click', async () => {
      const wt = btn.dataset.ideTreeWt;
      if (!wt) return;
      const stayInEdit = app.activeZone === 'projects' && app.projectTab === 'edit';
      const stayInRepack =
        app.activeZone === 'projects' &&
        app.projectTab === 'partitions' &&
        app.getActiveTool('partitions') === 'mod-repack';
      if (!stayInEdit && !stayInRepack) {
        if (app.activeZone !== 'projects' && !(await app.switchZone('projects'))) return;
        app.projectTab = 'edit';
        app.activeToolByTab.edit = 'mod-prop';
      }
      app.setActiveEditWorkTree(wt);
      app.render();
    });
  });

  // Left tree -> Boot workdir click: activate & open Boot Studio!
  root.querySelectorAll<HTMLButtonElement>('[data-ide-tree-boot]').forEach((btn) => {
    btn.addEventListener('click', async () => {
      const dir = btn.dataset.ideTreeBoot;
      if (!dir) return;
      if (app.activeZone !== 'projects' && !(await app.switchZone('projects'))) return;
      const found = app.bootWorkDirs.find((b) => b.workDir === dir);
      app.selectedBootWorkDir = dir;
      if (found) {
        app.bootRepackCmdline = found.meta.cmdline ?? '';
        app.bootRepackClearCmdline = false;
      }
      app.projectTab = 'partitions';
      app.activeToolByTab.partitions = 'mod-boot-studio';
      app.bootStudioSubTab = 'boot';
      app.render();
    });
  });

  // Left tree -> Vendor_Boot workdir click
  root.querySelectorAll<HTMLButtonElement>('[data-ide-tree-vboot]').forEach((btn) => {
    btn.addEventListener('click', async () => {
      const dir = btn.dataset.ideTreeVboot;
      if (!dir) return;
      if (app.activeZone !== 'projects' && !(await app.switchZone('projects'))) return;
      const found = app.vendorBootWorkDirs.find((b) => b.workDir === dir);
      app.selectedVendorBootWorkDir = dir;
      if (found) {
        app.vendorBootCmdline = found.cmdline ?? '';
        app.vendorBootConfig = found.bootconfig ?? '';
        app.vendorBootClearCmdline = false;
      }
      app.projectTab = 'partitions';
      app.activeToolByTab.partitions = 'mod-boot-studio';
      app.bootStudioSubTab = 'vendor_boot';
      app.render();
    });
  });

  // Left tree -> Fastboot project click
  root.querySelectorAll<HTMLButtonElement>('[data-ide-tree-fb]').forEach((btn) => {
    btn.addEventListener('click', async () => {
      const id = btn.dataset.ideTreeFb;
      if (!id) return;
      if (app.activeZone !== 'projects' && !(await app.switchZone('projects'))) return;
      const seq = ++app.fastbootOpenSeq;
      const [result, baseRes] = await Promise.all([
        Backend.openFastbootProject(id),
        Backend.getFastbootProjectBaseline(id),
      ]);
      if (seq !== app.fastbootOpenSeq) return;
      if (result.error) {
        app.showError(result.error);
        return;
      }
      if (result.data) {
        app.fastbootProject = result.data;
        app.fastbootBaseline = baseRes.ok ? (baseRes.data ?? null) : null;
      }
      app.projectTab = 'packages';
      app.activeToolByTab.packages = 'mod-fastboot';
      app.render();
    });
  });

  // Left tree -> Porting input card click
  root.querySelectorAll<HTMLButtonElement>('[data-ide-tree-porting-card]').forEach((btn) => {
    btn.addEventListener('click', async () => {
      const cardId = btn.dataset.ideTreePortingCard;
      if (!cardId) return;
      if (app.activeZone !== 'porting' && !(await app.switchZone('porting'))) return;
      app.portingSelectedCardId = cardId;
      app.ideRightCollapsed = false;
      try {
        window.localStorage.setItem('of_ide_right_collapsed', '0');
      } catch {
        // ignore
      }
      app.render();
    });
  });

  // Right inspector quick tool jumps
  root.querySelectorAll<HTMLButtonElement>('[data-ide-jump-tool]').forEach((btn) => {
    btn.addEventListener('click', async () => {
      const spec = btn.dataset.ideJumpTool || '';
      const [tab, tool] = spec.split(':') as [Exclude<ProjectSubTab, 'overview'>, string];
      if (!tab) return;
      if (app.activeZone !== 'projects' && !(await app.switchZone('projects'))) return;
      app.projectTab = tab;
      if (tool) app.activeToolByTab[tab] = tool;
      app.render();
    });
  });

  root.querySelectorAll<HTMLButtonElement>('[data-ide-open-cleanup]').forEach((btn) => {
    btn.addEventListener('click', () => {
      void app.jumpToFeatureById('data-cleanup');
    });
  });

  // H1: Draggable splitters for Left Tree & Right Inspector (persisted in localStorage)
  root.querySelectorAll<HTMLElement>('[data-ide-splitter]').forEach((handle) => {
    handle.addEventListener('mousedown', (ev) => {
      ev.preventDefault();
      const side = handle.dataset.ideSplitter;
      const shell = root.querySelector<HTMLElement>('.of-ide-shell');
      if (!shell) return;
      const startX = ev.clientX;
      const startW = side === 'left' ? app.ideLeftWidth : app.ideRightWidth;
      handle.classList.add('is-dragging');
      document.body.style.cursor = 'col-resize';
      const onMove = (moveEv: MouseEvent) => {
        const delta = moveEv.clientX - startX;
        if (side === 'left') {
          const nextW = Math.max(190, Math.min(460, startW + delta));
          app.ideLeftWidth = nextW;
          shell.style.setProperty('--of-ide-left-w', `${nextW}px`);
        } else {
          const nextW = Math.max(240, Math.min(560, startW - delta));
          app.ideRightWidth = nextW;
          shell.style.setProperty('--of-ide-right-w', `${nextW}px`);
        }
      };
      const onUp = () => {
        handle.classList.remove('is-dragging');
        document.body.style.cursor = '';
        window.removeEventListener('mousemove', onMove);
        window.removeEventListener('mouseup', onUp);
        try {
          window.localStorage.setItem('of_ide_left_width', String(Math.round(app.ideLeftWidth)));
          window.localStorage.setItem('of_ide_right_width', String(Math.round(app.ideRightWidth)));
        } catch {
          // ignore
        }
      };
      window.addEventListener('mousemove', onMove);
      window.addEventListener('mouseup', onUp);
    });
  });

  // H1: Right-click context menu on Left Tree items (partition worktrees, Boot, Vendor_Boot, Fastboot)
  const openTreeCtxMenu = (
    ev: MouseEvent,
    items: { id: string; label: string }[],
    onSelect: (id: string) => Promise<void> | void,
  ) => {
    ev.preventDefault();
    closeActiveTreeCtxMenu();
    const menu = document.createElement('div');
    menu.className = 'of-tree-ctx-menu';
    menu.style.left = `${Math.max(8, Math.min(ev.clientX, window.innerWidth - 204))}px`;
    menu.style.top = `${Math.max(8, Math.min(ev.clientY, window.innerHeight - (items.length * 36 + 24)))}px`;
    menu.innerHTML = items
      .map((it) => `<button type="button" data-ctx="${esc(it.id)}">${esc(it.label)}</button>`)
      .join('');
    const dismissOnMouse = (mev: MouseEvent) => {
      if (!menu.contains(mev.target as Node)) closeActiveTreeCtxMenu();
    };
    const dismissOnKey = (kev: KeyboardEvent) => {
      if (kev.key === 'Escape') closeActiveTreeCtxMenu();
    };
    const dismissOnScroll = () => closeActiveTreeCtxMenu();
    const treeScroll = root.querySelector<HTMLElement>('.of-ide-tree-scroll');
    activeTreeCtxCleanup = () => {
      menu.remove();
      window.removeEventListener('mousedown', dismissOnMouse);
      window.removeEventListener('keydown', dismissOnKey);
      treeScroll?.removeEventListener('scroll', dismissOnScroll);
      activeTreeCtxCleanup = null;
    };
    menu.addEventListener('click', (cev) => {
      const action = (cev.target as HTMLElement).closest<HTMLButtonElement>('[data-ctx]')?.dataset.ctx;
      closeActiveTreeCtxMenu();
      if (action) void onSelect(action);
    });
    document.body.appendChild(menu);
    window.addEventListener('mousedown', dismissOnMouse);
    window.addEventListener('keydown', dismissOnKey);
    treeScroll?.addEventListener('scroll', dismissOnScroll, { passive: true });
  };

  root.querySelectorAll<HTMLButtonElement>('[data-ide-tree-wt]').forEach((btn) => {
    btn.addEventListener('contextmenu', (ev) => {
      const wt = btn.dataset.ideTreeWt;
      if (!wt) return;
      openTreeCtxMenu(
        ev,
        [
          { id: 'prop', label: '打开 Prop 编辑器' },
          { id: 'repack', label: '前往自定义回打包' },
          { id: 'extdiff', label: '扫描外部改动与标签' },
          { id: 'debloat', label: '预装应用精简' },
          { id: 'open', label: '在资源管理器打开' },
        ],
        async (action) => {
          if (action === 'open') {
            const res = await Backend.openExistingDirectory(wt);
            if (res.error) app.showError(res.error);
            return;
          }
          if (app.activeZone !== 'projects' && !(await app.switchZone('projects'))) return;
          app.setActiveEditWorkTree(wt);
          if (action === 'prop') {
            app.projectTab = 'edit';
            app.activeToolByTab.edit = 'mod-prop';
            app.render();
          } else if (action === 'repack') {
            app.studioWorkTree = wt;
            app.projectTab = 'partitions';
            app.activeToolByTab.partitions = 'mod-repack';
            app.render();
          } else if (action === 'debloat') {
            app.debloatWorkTree = wt;
            app.projectTab = 'edit';
            app.activeToolByTab.edit = 'mod-debloat';
            app.render();
          } else if (action === 'extdiff') {
            const res = await Backend.diffWorkTreeExternalChanges(wt);
            if (res.error) return app.showError(res.error);
            app.externalDiffReport = res.data ?? null;
            app.projectTab = 'partitions';
            app.activeToolByTab.partitions = 'mod-unpack';
            if (res.data) app.showNotice(res.data.summary);
            app.render();
          }
        },
      );
    });
  });

  root.querySelectorAll<HTMLButtonElement>('[data-ide-tree-boot]').forEach((btn) => {
    btn.addEventListener('contextmenu', (ev) => {
      const dir = btn.dataset.ideTreeBoot;
      if (!dir) return;
      const found = app.bootWorkDirs.find((b) => b.workDir === dir);
      openTreeCtxMenu(
        ev,
        [
          { id: 'studio', label: '打开 Boot 工作台' },
          { id: 'ko', label: '体检 .ko 驱动 vermagic' },
          { id: 'open', label: '在资源管理器打开' },
        ],
        async (action) => {
          if (action === 'open') {
            const res = await Backend.openExistingDirectory(dir);
            if (res.error) app.showError(res.error);
            return;
          }
          if (app.activeZone !== 'projects' && !(await app.switchZone('projects'))) return;
          app.selectedBootWorkDir = dir;
          if (found) {
            app.bootRepackCmdline = found.meta.cmdline ?? '';
            app.bootRepackClearCmdline = false;
          }
          app.projectTab = 'partitions';
          app.activeToolByTab.partitions = 'mod-boot-studio';
          app.bootStudioSubTab = 'boot';
          if (action === 'ko') {
            const res = await Backend.inspectBootModules(dir, found?.meta.kernelBanner || '');
            if (res.error) return app.showError(res.error);
            app.bootModulesReport = res.data ?? null;
            if (res.data) app.showNotice(res.data.summary);
          }
          app.render();
        },
      );
    });
  });

  root.querySelectorAll<HTMLButtonElement>('[data-ide-tree-vboot]').forEach((btn) => {
    btn.addEventListener('contextmenu', (ev) => {
      const dir = btn.dataset.ideTreeVboot;
      if (!dir) return;
      const found = app.vendorBootWorkDirs.find((v) => v.workDir === dir);
      openTreeCtxMenu(
        ev,
        [
          { id: 'studio', label: '打开 Vendor_Boot 工作台' },
          { id: 'fstab', label: '扫描并修补 fstab' },
          { id: 'ko', label: '体检 .ko 驱动 vermagic' },
          { id: 'open', label: '在资源管理器打开' },
        ],
        async (action) => {
          if (action === 'open') {
            const res = await Backend.openExistingDirectory(dir);
            if (res.error) app.showError(res.error);
            return;
          }
          if (app.activeZone !== 'projects' && !(await app.switchZone('projects'))) return;
          app.selectedVendorBootWorkDir = dir;
          if (found) {
            app.vendorBootCmdline = found.cmdline ?? '';
            app.vendorBootConfig = found.bootconfig ?? '';
            app.vendorBootClearCmdline = false;
          }
          app.projectTab = 'partitions';
          app.activeToolByTab.partitions = 'mod-boot-studio';
          if (action === 'fstab') {
            app.fstabRootDir = dir;
            app.bootStudioSubTab = 'fstab';
            const res = await Backend.scanFstabInDir(dir);
            if (res.ok && res.data) {
              app.fstabFiles = res.data;
              app.selectedFstabRelPath = res.data[0]?.relPath ?? '';
            }
          } else {
            app.bootStudioSubTab = 'vendor_boot';
            if (action === 'ko') {
              const refBoot =
                app.bootWorkDirs.find((b) => b.workDir === app.selectedBootWorkDir) ?? app.bootWorkDirs[0];
              const res = await Backend.inspectBootModules(dir, refBoot?.meta.kernelBanner || '');
              if (res.error) return app.showError(res.error);
              app.bootModulesReport = res.data ?? null;
              if (res.data) app.showNotice(res.data.summary);
            }
          }
          app.render();
        },
      );
    });
  });

  root.querySelectorAll<HTMLButtonElement>('[data-ide-tree-fb]').forEach((btn) => {
    btn.addEventListener('contextmenu', (ev) => {
      const id = btn.dataset.ideTreeFb;
      if (!id) return;
      const found = app.fastbootProjects.find((fp) => fp.id === id);
      openTreeCtxMenu(
        ev,
        [
          { id: 'open-proj', label: '打开线刷包工程' },
          ...(found?.directory ? [{ id: 'open-dir', label: '在资源管理器打开' }] : []),
        ],
        async (action) => {
          if (action === 'open-dir' && found?.directory) {
            const res = await Backend.openExistingDirectory(found.directory);
            if (res.error) app.showError(res.error);
          } else if (action === 'open-proj') {
            if (app.activeZone !== 'projects' && !(await app.switchZone('projects'))) return;
            const seq = ++app.fastbootOpenSeq;
            const [res, baseRes] = await Promise.all([
              Backend.openFastbootProject(id),
              Backend.getFastbootProjectBaseline(id),
            ]);
            if (seq !== app.fastbootOpenSeq) return;
            if (res.error) return app.showError(res.error);
            if (res.data) {
              app.fastbootProject = res.data;
              app.fastbootBaseline = baseRes.ok ? (baseRes.data ?? null) : null;
            }
            app.projectTab = 'packages';
            app.activeToolByTab.packages = 'mod-fastboot';
            app.render();
          }
        },
      );
    });
  });
}
