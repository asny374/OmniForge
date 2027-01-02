import { Backend } from '../bridge/backend';
import type { OmniForgeApp } from '../main';
import type { PortingPreset } from '../types/models';
import { esc } from '../ui/format';

const CATEGORY_TABS: Array<{ id: string; label: string }> = [
  { id: 'ALL', label: '全部 (41)' },
  { id: 'A', label: 'A 跨品牌修复' },
  { id: 'B', label: 'B GSI修复' },
  { id: 'C', label: 'C Prop/VINTF' },
  { id: 'D', label: 'D SELinux' },
  { id: 'E', label: 'E Super/FS' },
  { id: 'F', label: 'F AVB' },
  { id: 'G', label: 'G 单功能移植' },
  { id: 'H', label: 'H Boot/老机型' },
  { id: 'I', label: 'I 发布/保底' },
  { id: 'J', label: 'J 常用预填' },
];

function kindBadgeLabel(kind: PortingPreset['kind']): string {
  switch (kind) {
    case 'execute':
      return '执行型';
    case 'prefill':
      return '预填型';
    case 'check':
      return '检查型';
    default:
      return '提示型';
  }
}

export function renderPortingPresetsModalHtml(app: OmniForgeApp): string {
  if (!app.portingPresetsOpen) return '';
  const presets = app.portingPresets ?? [];
  const activeCat = app.portingPresetsCategory || 'ALL';
  const query = (app.portingPresetsSearch || '').trim().toLowerCase();
  const selected = app.portingPresetsSelectedIds;

  const filtered = presets.filter((p) => {
    if (activeCat !== 'ALL' && p.category !== activeCat) return false;
    if (!query) return true;
    const hay = [p.id, ...(p.aliasIds ?? []), p.title, p.scenario, p.sourceNote, p.caveat || '', p.categoryLabel]
      .join(' ')
      .toLowerCase();
    return hay.includes(query);
  });

  const selectedCount = selected.size;

  return `
    <div class="of-modal-backdrop" role="dialog" aria-modal="true" aria-label="移植与改包方案预设库">
      <div class="of-modal md3-card" style="width:min(920px, 95vw); max-height:88vh; display:flex; flex-direction:column; gap:10px;">
        <div class="md3-card-header" style="margin-bottom:0;">
          <div>
            <h3 class="md3-card-title">移植 / 改包方案预设库（勾选式 · 默认全不勾）</h3>
            <p class="md3-card-desc">
              预设只是把已配置的卡片/规则插入看板，不强制、不锁流程；插入后所有规则可见、可改、可删，执行走快照并支持回滚。
            </p>
          </div>
          <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-preset-action="close">关闭</button>
        </div>

        <div style="display:flex; gap:8px; flex-wrap:wrap; align-items:center;">
          <input type="search" class="md3-input" style="flex:1; min-width:200px; height:32px;"
            data-preset-search placeholder="搜索预设编号（如 A1 / B3 / F2 / I3）、关键词或分区…"
            value="${esc(app.portingPresetsSearch || '')}" />
          <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-preset-action="clear-selection" ${selectedCount === 0 ? 'disabled' : ''}>清空已选 (${selectedCount})</button>
          <button type="button" class="md3-btn md3-btn-filled md3-btn-sm" data-preset-action="apply-selected" ${selectedCount === 0 ? 'disabled' : ''}>
            插入已选 ${selectedCount} 条到当前看板
          </button>
        </div>

        <div style="display:flex; gap:4px; flex-wrap:wrap;">
          ${CATEGORY_TABS.map(
            (cat) => `
            <button type="button" class="md3-btn ${activeCat === cat.id ? 'md3-btn-filled' : 'md3-btn-outlined'} md3-btn-sm"
              style="padding:3px 9px; font-size:11.5px;" data-preset-cat="${esc(cat.id)}">${esc(cat.label)}</button>`,
          ).join('')}
        </div>

        <div style="flex:1; overflow:auto; display:flex; flex-direction:column; gap:8px; padding-right:4px;">
          ${
            filtered.length === 0
              ? `<div class="of-setting-sub" style="padding:20px; text-align:center;">未找到匹配的预设条目。</div>`
              : filtered
                  .map((p) => {
                    const checked = selected.has(p.id);
                    const aliases = (p.aliasIds ?? []).length ? `（别名：${p.aliasIds!.join(' / ')}）` : '';
                    return `
                  <label class="md3-card-filled" style="padding:10px 12px; display:flex; gap:10px; align-items:flex-start; cursor:${p.available ? 'pointer' : 'not-allowed'}; opacity:${p.available ? '1' : '0.72'}; border:1px solid ${checked ? 'var(--md-sys-color-primary)' : 'var(--of-border-subtle)'};">
                    <input type="checkbox" style="margin-top:3px;" data-preset-toggle="${esc(p.id)}"
                      ${checked ? 'checked' : ''} ${p.available ? '' : 'disabled'} />
                    <div style="flex:1; min-width:0; display:flex; flex-direction:column; gap:4px;">
                      <div style="display:flex; align-items:center; gap:6px; flex-wrap:wrap;">
                        <strong style="font-size:13px;">${esc(p.id)}${esc(aliases)} · ${esc(p.title)}</strong>
                        <span class="of-badge of-badge-global">${esc(kindBadgeLabel(p.kind))}</span>
                        <span class="of-badge of-badge-project">未真机验证</span>
                        ${
                          !p.available
                            ? `<span class="of-kanban-chip of-risk-warn">当前不可自动执行</span>`
                            : `<span class="of-setting-sub md3-mono" style="font-size:11px;">+${p.cards.length} 卡</span>`
                        }
                      </div>
                      <div style="font-size:12px;"><strong>适用场景：</strong>${esc(p.scenario)}</div>
                      <div class="of-setting-sub" style="font-size:11.5px;">${esc(p.sourceNote)}</div>
                      ${
                        p.caveat
                          ? `<div class="of-setting-sub" style="font-size:11.5px; color:var(--md-sys-color-on-surface-variant);"><strong>边界与注意：</strong>${esc(p.caveat)}</div>`
                          : ''
                      }
                      ${
                        !p.available && p.unavailableReason
                          ? `<div class="of-alert-warn" style="margin:2px 0 0; padding:6px 8px; font-size:11.5px;">${esc(p.unavailableReason)}</div>`
                          : ''
                      }
                    </div>
                  </label>`;
                  })
                  .join('')
          }
        </div>
      </div>
    </div>`;
}

export function bindPortingPresetsEvents(app: OmniForgeApp, root: HTMLElement): void {
  root.querySelector('[data-preset-action="close"]')?.addEventListener('click', () => {
    app.portingPresetsOpen = false;
    app.render();
  });

  root.querySelector('[data-preset-action="clear-selection"]')?.addEventListener('click', () => {
    app.portingPresetsSelectedIds.clear();
    app.render();
  });

  root.querySelector<HTMLInputElement>('[data-preset-search]')?.addEventListener('input', (ev) => {
    app.portingPresetsSearch = (ev.currentTarget as HTMLInputElement).value;
    app.render();
  });

  root.querySelectorAll<HTMLButtonElement>('[data-preset-cat]').forEach((btn) => {
    btn.addEventListener('click', () => {
      app.portingPresetsCategory = btn.dataset.presetCat || 'ALL';
      app.render();
    });
  });

  root.querySelectorAll<HTMLInputElement>('[data-preset-toggle]').forEach((chk) => {
    chk.addEventListener('change', () => {
      const id = chk.dataset.presetToggle;
      if (!id) return;
      if (chk.checked) app.portingPresetsSelectedIds.add(id);
      else app.portingPresetsSelectedIds.delete(id);
      app.render();
    });
  });

  root.querySelector('[data-preset-action="apply-selected"]')?.addEventListener('click', async () => {
    const active = app.getActivePortingBoard();
    if (!active) return;
    const ids = Array.from(app.portingPresetsSelectedIds);
    if (ids.length === 0) return;
    if (!(await app.ensureActivePortingBoardSaved('插入方案预设'))) return;
    const res = await Backend.applyPortingPresetsToBoard(active.id, ids);
    if (res.error) return app.showError(res.error);
    if (res.data) {
      const nextBoard = res.data.board;
      app.portingBoards = app.portingBoards.map((b) => (b.id === nextBoard.id ? nextBoard : b));
      app.portingSync.markSynced(nextBoard.id);
      if (res.data.insertedCardIds.length > 0) {
        app.portingSelectedCardId = res.data.insertedCardIds[0];
      }
      app.portingPresetsSelectedIds.clear();
      app.portingPresetsOpen = false;
      app.showNotice(res.data.summary);
      app.render();
    }
  });
}
