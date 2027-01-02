import type { PartitionWorkTreeSummary, ROMInfo, SourcedValue, TaskSnapshot } from '../types/models';

export function esc(s: string): string {
  return (s || '')
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;')
    .replace(/'/g, '&#39;');
}

export function formatTaskProgressMeta(t: TaskSnapshot): string {
  const parts: string[] = [];
  if (t.stageText) parts.push(t.stageText);
  if (t.totalBytes && t.totalBytes > 0) {
    parts.push(`${formatBytes(t.processedBytes ?? 0)} / ${formatBytes(t.totalBytes)}`);
  } else if (t.processedBytes && t.processedBytes > 0) {
    parts.push(formatBytes(t.processedBytes));
  }
  if (t.bytesPerSec && t.bytesPerSec > 0) {
    parts.push(`${formatBytes(t.bytesPerSec)}/s`);
  }
  if (t.etaSeconds && t.etaSeconds > 0) {
    parts.push(`ETA ${Math.ceil(t.etaSeconds)}s`);
  }
  if (t.peakRssBytes && t.peakRssBytes > 0) {
    parts.push(`RSS ${formatBytes(t.peakRssBytes)}`);
  }
  parts.push(`${t.elapsedMs} ms`);
  return parts.join(' · ');
}

export function formatBytes(bytes: number): string {
  if (!bytes || bytes <= 0) return '0 B';
  if (bytes < 1024) return `${bytes.toLocaleString()} B`;
  if (bytes < 1024 ** 2) return `${(bytes / 1024).toFixed(1)} KiB`;
  if (bytes < 1024 ** 3) return `${(bytes / 1024 ** 2).toFixed(1)} MiB`;
  return `${(bytes / 1024 ** 3).toFixed(2)} GiB`;
}

export function sourceBadgeHtml<T>(sv: SourcedValue<T> | undefined): string {
  if (!sv) return '';
  const cls =
    sv.source === 'project' ? 'of-badge-project' : sv.source === 'scheme' ? 'of-badge-scheme' : 'of-badge-global';
  return `<span class="of-badge ${cls}" title="当前生效值来源层级">${esc(sv.sourceLabel)}</span>`;
}

export function taskStatusLabel(st: TaskSnapshot['status']): string {
  switch (st) {
    case 'queued':
      return '排队中';
    case 'running':
      return '执行中';
    case 'succeeded':
      return '已完成';
    case 'failed':
      return '失败';
    case 'cancelled':
      return '已取消';
  }
}

export function outputFormatLabel(v: string): string {
  switch (v) {
    case 'single_img':
      return '单分区镜像 (img)';
    case 'fastboot_tgz':
      return '整线刷包 (tgz)';
    case 'fastboot_script':
      return 'Fastboot 脚本包';
    default:
      return v;
  }
}

export function describeFlashScript(relPath: string): string {
  const lower = (relPath.split(/[\\/]/).at(-1) ?? relPath).toLowerCase();
  if (lower.includes('except_storage')) return '保留用户数据（不回锁）';
  if (lower.includes('lock')) return '清数据并回锁 Bootloader';
  return '清数据不回锁 Bootloader';
}

export function describeAVBFlags(flags: number): string {
  switch (flags) {
    case 0:
      return '0（启用全部校验）';
    case 1:
      return '1（禁用 hashtree / dm-verity）';
    case 2:
      return '2（禁用 verification）';
    case 3:
      return '3（同时禁用 hashtree 与 verification）';
    default:
      return `${flags}（未定义标志）`;
  }
}

export function renderROMInfoSummary(info: ROMInfo, title = '机型与版本尾码解析'): string {
  return `<details open style="margin:8px 0;">
    <summary><strong>${esc(title)}</strong>${info.modelCode ? ` · ${esc(info.modelCode)}` : ''}${info.modelName ? `（${esc(info.modelName)}）` : ''}${info.version ? ` · ${esc(info.version)}` : ''}</summary>
    <div class="of-grid-3" style="margin-top:8px; gap:8px;">
      <div class="md3-card-filled" style="padding:10px;">
        <div class="of-setting-sub">机型代号 / 型号</div>
        <div><strong>${esc(info.modelCode || '未读到')}</strong>${info.modelName ? ` · ${esc(info.modelName)}` : ''}</div>
      </div>
      <div class="md3-card-filled" style="padding:10px;">
        <div class="of-setting-sub">系统分支 / 版本 / Android</div>
        <div><strong>${esc(info.systemFamily || '未读到')}</strong>${info.version ? ` · ${esc(info.version)}` : ''}${info.androidVersion ? ` · ${esc(info.androidVersion)}` : ''}</div>
      </div>
      <div class="md3-card-filled" style="padding:10px;">
        <div class="of-setting-sub">发行区域 / 渠道码</div>
        <div><strong>${esc(info.regionLabel || '未读到')}</strong>${info.carrierLabel ? ` · ${esc(info.carrierLabel)}` : ''}</div>
      </div>
    </div>
    ${info.notes?.length ? `<ul style="margin-top:6px;">${info.notes.map((n) => `<li class="of-setting-sub">${esc(n)}</li>`).join('')}</ul>` : ''}
  </details>`;
}

export function pathRowHtml(label: string, val: string, key: 'logDir' | 'projectsDir' | 'toolsWorkDir'): string {
  return `
    <div class="of-setting-row">
      <div style="flex:1; min-width:0;">
        <div class="of-setting-label">${esc(label)}</div>
        <div class="of-setting-sub md3-mono" style="word-break:break-all;">${esc(val)}</div>
      </div>
      <div style="display:flex; gap:8px; flex-shrink:0;">
        <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-browse-path="${key}">选择目录</button>
        <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-open-path="${esc(val)}" data-open-path-create="1">打开</button>
      </div>
    </div>`;
}

export function swatchRowHtml(name: string, hexes: string[]): string {
  return `
    <div class="of-swatch-row">
      <span class="of-swatch-name">${esc(name)}</span>
      ${hexes.map((h) => `<span class="of-swatch-pill" style="background:${esc(h)};" title="${esc(h)}"></span>`).join('')}
    </div>`;
}

export function renderLiveTaskBanner(tasks: TaskSnapshot[], kinds?: ReadonlySet<string>): string {
  const active = tasks.filter(
    (t) => (t.status === 'running' || t.status === 'queued') && (!kinds || kinds.has(t.kind)),
  );
  if (!active.length) return '';
  return `
    <div class="of-studio-progress" role="status" aria-live="polite" style="margin-bottom:12px;">
      ${active
        .map(
          (t) => `
        <div style="display:flex; flex-direction:column; gap:6px;">
          <div style="display:flex; align-items:center; justify-content:space-between; gap:10px; flex-wrap:wrap;">
            <div style="display:flex; align-items:center; gap:8px; font-weight:600; font-size:13.5px;">
              <span class="of-pulse-dot"></span>
              <span>${esc(t.title)}</span>
              <span class="of-badge of-badge-global md3-mono">${t.percent.toFixed(0)}%</span>
            </div>
            <div style="display:flex; align-items:center; gap:8px;">
              <span style="font-size:12px; opacity:0.9;">${esc(formatTaskProgressMeta(t))}</span>
              <button type="button" class="md3-btn md3-btn-danger md3-btn-sm" data-cancel-task="${esc(t.id)}">取消</button>
            </div>
          </div>
          <div class="md3-progress-track">
            <div class="md3-progress-fill" style="width:${Math.min(100, Math.max(0, t.percent)).toFixed(1)}%;"></div>
          </div>
        </div>
      `,
        )
        .join('')}
    </div>`;
}

export function renderWorkTreeSelectHtml(
  workTrees: PartitionWorkTreeSummary[],
  selectedValue: string,
  dataAttr: string,
  placeholder = '从已解包分区工程选择…',
  disabled = false,
): string {
  if (!workTrees.length) return '';
  return `
    <select class="md3-input" ${dataAttr} ${disabled ? 'disabled' : ''}>
      <option value="">${esc(placeholder)}</option>
      ${workTrees
        .map(
          (w) => `
        <option value="${esc(w.workTree)}" ${w.workTree === selectedValue ? 'selected' : ''}>
          ${esc(w.partition || '分区')} · ${esc(w.projectName)} (${esc((w.filesystem || '').toUpperCase())})
        </option>`,
        )
        .join('')}
    </select>`;
}

export const NAV_ICONS = {
  home: `<svg width="17" height="17" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><rect x="3" y="3" width="7" height="7" rx="1.5"/><rect x="14" y="3" width="7" height="7" rx="1.5"/><rect x="14" y="14" width="7" height="7" rx="1.5"/><rect x="3" y="14" width="7" height="7" rx="1.5"/></svg>`,
  box: `<svg width="17" height="17" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M21 8a2 2 0 0 0-1-1.73l-7-4a2 2 0 0 0-2 0l-7 4A2 2 0 0 0 3 8v8a2 2 0 0 0 1 1.73l7 4a2 2 0 0 0 2 0l7-4A2 2 0 0 0 21 16Z"/><path d="m3.3 7 8.7 5 8.7-5"/><path d="M12 22V12"/></svg>`,
  layers: `<svg width="17" height="17" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><polygon points="12 2 2 7 12 12 22 7 12 2"/><polyline points="2 17 12 22 22 17"/><polyline points="2 12 12 17 22 12"/></svg>`,
  wrench: `<svg width="17" height="17" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M14.7 6.3a1 1 0 0 0 0 1.4l1.6 1.6a1 1 0 0 0 1.4 0l3.77-3.77a6 6 0 0 1-7.94 7.94l-6.91 6.91a2.12 2.12 0 0 1-3-3l6.91-6.91a6 6 0 0 1 7.94-7.94l-3.76 3.76z"/></svg>`,
  shield: `<svg width="17" height="17" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M12 22s8-4 8-10V5l-8-3-8 3v7c0 6 8 10 8 10z"/><path d="m9 12 2 2 4-4"/></svg>`,
  puzzle: `<svg width="17" height="17" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M19.439 7.85c-.049.322.059.648.289.878l1.568 1.568c.47.47.706 1.087.706 1.704s-.235 1.233-.706 1.704l-1.611 1.611a.98.98 0 0 1-.837.276c-.47-.07-.802-.48-.968-.925a2.501 2.501 0 1 0-3.214 3.214c.446.166.855.497.925.968a.979.979 0 0 1-.276.837l-1.61 1.61a2.404 2.404 0 0 1-1.705.707 2.402 2.402 0 0 1-1.704-.706l-1.568-1.568a1.026 1.026 0 0 0-.877-.29c-.493.074-.84.504-1.02.968a2.5 2.5 0 1 1-3.237-3.237c.464-.18.894-.527.967-1.02a1.026 1.026 0 0 0-.289-.877l-1.568-1.568A2.402 2.402 0 0 1 1.998 12c0-.617.236-1.234.706-1.704L4.23 8.77c.24-.24.581-.353.917-.303.515.077.877.528 1.073 1.01a2.5 2.5 0 1 0 3.259-3.259c-.482-.196-.933-.558-1.01-1.073-.05-.336.062-.676.303-.917l1.525-1.525A2.402 2.402 0 0 1 12 1.998c.617 0 1.234.236 1.704.706l1.568 1.568c.23.23.556.338.877.29.493-.074.84-.504 1.02-.968a2.5 2.5 0 1 1 3.237 3.237c-.464.18-.894.527-.967 1.02Z"/></svg>`,
  terminal: `<svg width="17" height="17" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><polyline points="4 17 10 11 4 5"/><line x1="12" x2="20" y1="19" y2="19"/></svg>`,
  pipeline: `<svg width="17" height="17" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><circle cx="6" cy="6" r="3"/><circle cx="18" cy="18" r="3"/><path d="M9 6h5a2 2 0 0 1 2 2v7"/></svg>`,
  kanban: `<svg width="17" height="17" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><rect x="3" y="4" width="5" height="16" rx="1.5"/><rect x="10" y="4" width="5" height="11" rx="1.5"/><rect x="17" y="4" width="4" height="14" rx="1.5"/></svg>`,
  sliders: `<svg width="17" height="17" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><line x1="4" x2="20" y1="6" y2="6"/><line x1="4" x2="20" y1="12" y2="12"/><line x1="4" x2="20" y1="18" y2="18"/><circle cx="9" cy="6" r="2" fill="currentColor"/><circle cx="15" cy="12" r="2" fill="currentColor"/><circle cx="10" cy="18" r="2" fill="currentColor"/></svg>`,
  docLog: `<svg width="17" height="17" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z"/><polyline points="14 2 14 8 20 8"/><line x1="8" x2="16" y1="13" y2="13"/><line x1="8" x2="16" y1="17" y2="17"/></svg>`,
  sidebarToggle: `<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><rect x="3" y="3" width="18" height="18" rx="3"/><line x1="9" y1="3" x2="9" y2="21"/></svg>`,
  sun: `<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><circle cx="12" cy="12" r="4"/><path d="M12 2v2"/><path d="M12 20v2"/><path d="m4.93 4.93 1.41 1.41"/><path d="m17.66 17.66 1.41 1.41"/><path d="M2 12h2"/><path d="M20 12h2"/><path d="m6.34 17.66-1.41 1.41"/><path d="m19.07 4.93-1.41 1.41"/></svg>`,
  moon: `<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M12 3a6 6 0 0 0 9 9 9 9 0 1 1-9-9Z"/></svg>`,
  tray: `<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><rect x="3" y="4" width="18" height="16" rx="2"/><path d="M12 8v7"/><path d="m9 12 3 3 3-3"/></svg>`,
  panelLeft: `<svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><rect x="3" y="3" width="18" height="18" rx="3"/><line x1="9" y1="3" x2="9" y2="21"/></svg>`,
  panelRight: `<svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><rect x="3" y="3" width="18" height="18" rx="3"/><line x1="15" y1="3" x2="15" y2="21"/></svg>`,
  panelBottom: `<svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><rect x="3" y="3" width="18" height="18" rx="3"/><line x1="3" y1="15" x2="21" y2="15"/></svg>`,
  folder: `<svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M20 20a2 2 0 0 0 2-2V8a2 2 0 0 0-2-2h-7.9a2 2 0 0 1-1.69-.9L9.6 3.9A2 2 0 0 0 7.93 3H4a2 2 0 0 0-2 2v13a2 2 0 0 0 2 2Z"/></svg>`,
  file: `<svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M14.5 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V7.5L14.5 2z"/><polyline points="14 2 14 8 20 8"/></svg>`,
  play: `<svg width="14" height="14" viewBox="0 0 24 24" fill="currentColor" stroke="none"><polygon points="6 4 20 12 6 20 6 4"/></svg>`,
  hardDrive: `<svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><line x1="22" y1="12" x2="2" y2="12"/><path d="M5.45 5.11 2 12v6a2 2 0 0 0 2 2h16a2 2 0 0 0 2-2v-6l-3.45-6.89A2 2 0 0 0 16.76 4H7.24a2 2 0 0 0-1.79 1.11z"/><line x1="6" y1="16" x2="6.01" y2="16"/><line x1="10" y1="16" x2="10.01" y2="16"/></svg>`,
  help: `<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><circle cx="12" cy="12" r="10"/><path d="M9.09 9a3 3 0 0 1 5.83 1c0 2-3 3-3 3"/><line x1="12" y1="17" x2="12.01" y2="17"/></svg>`,
  feedback: `<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M21 15a2 2 0 0 1-2 2H7l-4 4V5a2 2 0 0 1 2-2h14a2 2 0 0 1 2 2z"/><line x1="9" y1="10" x2="15" y2="10"/><line x1="9" y1="14" x2="13" y2="14"/></svg>`,
} as const;
