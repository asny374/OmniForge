import { Backend } from '../bridge/backend';
import type { OmniForgeApp } from '../main';
import type { PortingBoard, PortingCard, PortingColumnId, PortingHardwareCheckItem } from '../types/models';
import { esc } from '../ui/format';
import { encodeQRCode } from '../ui/qrcode';
import { PORTING_COLUMNS } from './porting';

const DEFAULT_CHECKLIST: PortingHardwareCheckItem[] = [
  { key: 'fingerprint', label: '指纹识别', status: 'untested' },
  { key: 'camera', label: '相机与录像', status: 'untested' },
  { key: 'display', label: '屏幕亮度与刷新率', status: 'untested' },
  { key: 'audio', label: '音频 / 扬声器 / 通话', status: 'untested' },
  { key: 'sensors', label: '传感器（陀螺仪/光感/距离）', status: 'untested' },
  { key: 'connectivity', label: '基带 / Wi-Fi / 蓝牙', status: 'untested' },
  { key: 'battery', label: '续航 / 快充 / 温控', status: 'untested' },
  { key: 'nfc', label: 'NFC / 红外 / 震动', status: 'untested' },
];

function getChecklist(card: PortingCard): PortingHardwareCheckItem[] {
  const raw = card.config?.checklist;
  if (Array.isArray(raw) && raw.length > 0) {
    return raw as PortingHardwareCheckItem[];
  }
  return DEFAULT_CHECKLIST.map((x) => ({ ...x }));
}

function portTypeLabel(pt: string): string {
  switch (pt) {
    case 'same_brand':
      return '同品牌跨机型';
    case 'cross_brand':
      return '跨品牌官改';
    case 'gsi':
      return 'GSI 通刷';
    default:
      return '自定义看板';
  }
}

export function renderReleaseNotesPanelHtml(_app: OmniForgeApp, board: PortingBoard, card: PortingCard): string {
  if (card.type !== 'output_release_notes') return '';
  const checklist = getChecklist(card);
  const donorModel = String(card.config?.donorModel ?? board.donorModel ?? '');
  const targetModel = String(card.config?.targetModel ?? board.targetModel ?? '');
  const author = String(card.config?.author ?? board.author ?? '');
  const requiredBaseVersion = String(card.config?.requiredBaseVersion ?? '');
  const selinuxMode = String(card.config?.selinuxMode ?? '');
  const knownIssues = String(card.config?.knownIssues ?? '');
  const wontFix = String(card.config?.wontFix ?? '');
  const flashSteps = String(card.config?.flashSteps ?? '');
  const rollbackNote = String(card.config?.rollbackNote ?? '');
  const extraNotes = String(card.config?.extraNotes ?? '');
  const generatedText = String(card.config?.generatedText ?? '');

  return `
    <div class="of-kanban-panel">
      <div class="of-kanban-panel-title">发布说明与硬件点亮清单</div>
      <div class="of-setting-sub" style="margin-top:4px;">
        勾选硬件测试结果并填写已知问题，一键生成适合酷安 / 社区发帖的 Markdown 发布说明。
      </div>

      <div class="of-kanban-meta-grid" style="margin-top:10px;">
        <div>
          <span>供体机型 / 系统</span>
          <input type="text" class="md3-input" style="height:30px; margin-top:4px;" data-porting-rn-meta="donorModel"
            value="${esc(donorModel)}" placeholder="例如：Xiaomi 14 HyperOS 2" />
        </div>
        <div>
          <span>目标机型</span>
          <input type="text" class="md3-input" style="height:30px; margin-top:4px;" data-porting-rn-meta="targetModel"
            value="${esc(targetModel)}" placeholder="例如：Redmi K70" />
        </div>
      </div>

      <div class="of-kanban-meta-grid" style="margin-top:8px;">
        <div>
          <span>所需官方底包版本</span>
          <input type="text" class="md3-input" style="height:30px; margin-top:4px;" data-porting-rn-meta="requiredBaseVersion"
            value="${esc(requiredBaseVersion)}" placeholder="例如：OS2.0.104.0.VNKCNXM" />
        </div>
        <div>
          <span>SELinux 状态</span>
          <input type="text" class="md3-input" style="height:30px; margin-top:4px;" data-porting-rn-meta="selinuxMode"
            value="${esc(selinuxMode)}" placeholder="例如：Enforcing / Permissive" />
        </div>
      </div>

      <div style="margin-top:8px;">
        <label class="of-setting-label">作者署名（可选）</label>
        <input type="text" class="md3-input" style="width:100%; height:30px; margin-top:4px;" data-porting-rn-meta="author"
          value="${esc(author)}" placeholder="用于发布说明与配方归属…" />
      </div>

      <div class="of-kanban-panel-title" style="margin-top:12px;">硬件点亮检查清单 (${checklist.length})</div>
      <div class="of-kanban-prop-list" style="max-height:280px;">
        ${checklist
          .map(
            (item, idx) => `
          <div class="of-kanban-prop-item">
            <div class="of-kanban-prop-head">
              <strong style="font-size:12px;">${esc(item.label)}</strong>
              <div class="of-kanban-part-seg">
                <button type="button" class="${item.status === 'ok' ? 'active' : ''}" data-porting-hw-idx="${idx}" data-porting-hw-status="ok">正常</button>
                <button type="button" class="${item.status === 'warn' ? 'active' : ''}" data-porting-hw-idx="${idx}" data-porting-hw-status="warn">异常</button>
                <button type="button" class="${item.status !== 'ok' && item.status !== 'warn' ? 'active' : ''}" data-porting-hw-idx="${idx}" data-porting-hw-status="untested">未测</button>
              </div>
            </div>
            <input type="text" class="md3-input" style="width:100%; height:26px; font-size:11.5px; margin-top:5px;"
              data-porting-hw-note="${idx}" value="${esc(item.note || '')}" placeholder="可选备注（如：长焦偶发闪退、指纹秒解）…" />
          </div>`,
          )
          .join('')}
      </div>

      <div style="display:flex; gap:6px; margin-top:8px;">
        <input type="text" class="md3-input" style="flex:1; height:30px;" data-porting-rn-new-item placeholder="新增自定义硬件检查项（如：双卡 5G / 杜比音效）…" />
        <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-porting-rn-add-item>+ 添加</button>
      </div>

      <div style="margin-top:10px;">
        <label class="of-setting-label">已知问题（每行一条）</label>
        <textarea class="md3-input" style="width:100%; height:64px; padding:8px; margin-top:4px; resize:vertical;"
          data-porting-rn-field="knownIssues" placeholder="例如：\nNFC 刷卡暂不可用\n熄屏显示偏暗">${esc(knownIssues)}</textarea>
      </div>

      <div style="margin-top:8px;">
        <label class="of-setting-label">暂不修复 / 限制项（每行一条，可选）</label>
        <textarea class="md3-input" style="width:100%; height:52px; padding:8px; margin-top:4px; resize:vertical;"
          data-porting-rn-field="wontFix" placeholder="例如：硬件限制无无线充电 / 官方 OTA 不可用">${esc(wontFix)}</textarea>
      </div>

      <div style="margin-top:8px;">
        <label class="of-setting-label">刷入步骤（留空自动生成默认命令提示）</label>
        <textarea class="md3-input" style="width:100%; height:56px; padding:8px; margin-top:4px; resize:vertical;"
          data-porting-rn-field="flashSteps" placeholder="自定义 fastboot / Recovery 刷机步骤…">${esc(flashSteps)}</textarea>
      </div>

      <div style="margin-top:8px;">
        <label class="of-setting-label">回退与救砖说明（留空自动生成 A/B 切槽回退指引）</label>
        <textarea class="md3-input" style="width:100%; height:52px; padding:8px; margin-top:4px; resize:vertical;"
          data-porting-rn-field="rollbackNote" placeholder="例如：无法开机时执行 fastboot set_active a 切回原槽位">${esc(rollbackNote)}</textarea>
      </div>

      <div style="margin-top:8px;">
        <div style="display:flex; justify-content:space-between; align-items:center; gap:6px;">
          <label class="of-setting-label">补充说明 / 致谢（可选）</label>
          <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-porting-rn-auto-audit>自动汇总看板改动与风险</button>
        </div>
        <textarea class="md3-input" style="width:100%; height:52px; padding:8px; margin-top:4px; resize:vertical;"
          data-porting-rn-field="extraNotes" placeholder="鸣谢或补充提示…">${esc(extraNotes)}</textarea>
      </div>

      <div style="display:flex; gap:8px; flex-wrap:wrap; margin-top:10px;">
        <button type="button" class="md3-btn md3-btn-filled md3-btn-sm" data-porting-rn-generate>生成发布说明</button>
        <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-porting-rn-copy ${generatedText ? '' : 'disabled'}>一键复制（酷安发帖）</button>
      </div>

      ${
        generatedText
          ? `<div style="margin-top:10px;">
              <label class="of-setting-label">生成的发布说明预览</label>
              <textarea class="md3-input md3-mono" style="width:100%; height:170px; padding:8px; margin-top:4px; font-size:11.5px; resize:vertical;"
                data-porting-rn-preview>${esc(generatedText)}</textarea>
            </div>`
          : ''
      }
    </div>`;
}

export function bindReleaseNotesPanelEvents(app: OmniForgeApp, root: HTMLElement): void {
  const ensureChecklist = (card: PortingCard): PortingHardwareCheckItem[] => {
    if (!Array.isArray(card.config.checklist) || card.config.checklist.length === 0) {
      card.config.checklist = DEFAULT_CHECKLIST.map((x) => ({ ...x }));
    }
    return card.config.checklist as PortingHardwareCheckItem[];
  };

  root.querySelectorAll<HTMLInputElement>('[data-porting-rn-meta]').forEach((input) => {
    const sync = () => {
      const field = input.dataset.portingRnMeta;
      const id = app.portingSelectedCardId;
      if (!field || !id) return;
      const val = input.value.trim();
      const b = app.getActivePortingBoard();
      if (!b) return;
      if (field === 'donorModel') b.donorModel = val;
      if (field === 'targetModel') b.targetModel = val;
      if (field === 'author') b.author = val;
      const c = b.cards.find((x) => x.id === id);
      if (c) c.config = { ...c.config, [field]: val };
      app.markPortingBoardDirty(b.id);
      app.schedulePortingAutoSave();
    };
    input.addEventListener('input', sync);
    input.addEventListener('change', sync);
  });

  root.querySelector('[data-porting-rn-auto-audit]')?.addEventListener('click', async () => {
    const active = app.getActivePortingBoard();
    const id = app.portingSelectedCardId;
    if (!active || !id) return;
    if (!(await app.ensureActivePortingBoardSaved('生成发布前自动核查'))) return;
    const res = await Backend.buildBoardAutoReleaseAudit(active.id);
    if (res.error) return app.showError(res.error);
    if (res.data) {
      app.mutateActivePortingBoard((b) => {
        const c = b.cards.find((x) => x.id === id);
        if (c) {
          const prev = String(c.config?.extraNotes || '').trim();
          c.config = { ...c.config, extraNotes: prev ? `${prev}\n\n${res.data}` : res.data };
        }
      });
      app.showNotice('已将看板启用改动与发布前风险提醒自动写入「补充说明」');
    }
  });

  root.querySelectorAll<HTMLButtonElement>('[data-porting-hw-idx]').forEach((btn) => {
    btn.addEventListener('click', () => {
      const idx = Number(btn.dataset.portingHwIdx);
      const status = btn.dataset.portingHwStatus as 'ok' | 'warn' | 'untested';
      const id = app.portingSelectedCardId;
      if (!Number.isFinite(idx) || !id) return;
      app.mutateActivePortingBoard((b) => {
        const c = b.cards.find((x) => x.id === id);
        if (!c) return;
        const list = ensureChecklist(c);
        if (list[idx]) list[idx].status = status;
      });
    });
  });

  root.querySelectorAll<HTMLInputElement>('[data-porting-hw-note]').forEach((input) => {
    input.addEventListener('input', () => {
      const idx = Number(input.dataset.portingHwNote);
      const id = app.portingSelectedCardId;
      const active = app.getActivePortingBoard();
      if (!Number.isFinite(idx) || !id || !active) return;
      const c = active.cards.find((x) => x.id === id);
      if (!c) return;
      const list = ensureChecklist(c);
      if (list[idx]) list[idx].note = input.value.trim();
      app.markPortingBoardDirty(active.id);
      app.schedulePortingAutoSave(active.id);
    });
  });

  root.querySelector('[data-porting-rn-add-item]')?.addEventListener('click', () => {
    const inp = root.querySelector<HTMLInputElement>('[data-porting-rn-new-item]');
    const label = inp?.value.trim() || '';
    const id = app.portingSelectedCardId;
    if (!label || !id) return;
    app.mutateActivePortingBoard((b) => {
      const c = b.cards.find((x) => x.id === id);
      if (!c) return;
      const list = ensureChecklist(c);
      list.push({ key: `custom_${Date.now().toString(36)}`, label, status: 'untested' });
    });
  });

  root.querySelectorAll<HTMLTextAreaElement>('[data-porting-rn-field]').forEach((ta) => {
    const sync = () => {
      const field = ta.dataset.portingRnField;
      const id = app.portingSelectedCardId;
      if (!field || !id) return;
      const b = app.getActivePortingBoard();
      const c = b?.cards.find((x) => x.id === id);
      if (!b || !c) return;
      c.config = { ...c.config, [field]: ta.value };
      app.markPortingBoardDirty(b.id);
      app.schedulePortingAutoSave();
    };
    ta.addEventListener('input', sync);
    ta.addEventListener('change', sync);
  });

  root.querySelector('[data-porting-rn-generate]')?.addEventListener('click', async () => {
    if (!(await app.ensureActivePortingBoardSaved('生成发布说明'))) return;
    const active = app.getActivePortingBoard();
    const id = app.portingSelectedCardId;
    if (!active || !id) return;
    const res = await Backend.generatePortingReleaseNotes(active.id, id);
    if (!res.ok) {
      if (res.error) app.showError(res.error);
      return;
    }
    app.mutateActivePortingBoard((b) => {
      const c = b.cards.find((x) => x.id === id);
      if (c) {
        c.config.generatedText = res.data;
        c.status = 'configured';
        c.subtitle = '已生成发布说明文本，可直接复制到社区发帖';
      }
    }, false);
    app.showNotice('发布说明已生成，可点击「一键复制」发帖。');
  });

  root.querySelector('[data-porting-rn-copy]')?.addEventListener('click', async () => {
    const ta = root.querySelector<HTMLTextAreaElement>('[data-porting-rn-preview]');
    const text = ta?.value || '';
    if (!text) return;
    try {
      await navigator.clipboard.writeText(text);
      app.showNotice('已复制发布说明到剪贴板。');
    } catch {
      app.showNotice('无法自动写入剪贴板，请手动全选复制预览文本框。');
    }
  });
}

export function renderPortingShareModalHtml(app: OmniForgeApp): string {
  if (!app.portingShareModalOpen) return '';
  const active = app.getActivePortingBoard();
  const tab = app.portingShareTab;
  const exp = app.portingLastExport;
  const preview = app.portingImportPreview;

  return `
    <div class="of-kanban-modal-backdrop" data-porting-share-backdrop>
      <div class="of-kanban-modal md3-card" role="dialog" aria-modal="true" aria-label="移植配方分享与导入">
        <div class="md3-card-header" style="margin-bottom:10px;">
          <div>
            <h3 class="md3-card-title">移植配方分享与导入</h3>
            <p class="md3-card-desc">配方只保存卡片类型、顺序、参数、规则和备注，自动剔除本地绝对路径与固件本体。</p>
          </div>
          <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-porting-share-close>关闭</button>
        </div>

        <div class="md3-segmented" style="margin-bottom:12px;">
          <button type="button" class="${tab === 'export' ? 'selected' : ''}" data-porting-share-tab="export">导出 / 生成分享图</button>
          <button type="button" class="${tab === 'import' ? 'selected' : ''}" data-porting-share-tab="import">导入配方（支持单卡）</button>
        </div>

        ${
          tab === 'export'
            ? !active
              ? `<div class="of-setting-sub">请先创建或打开一个移植看板，再导出配方。</div>`
              : `
              <div class="of-kanban-share-grid">
                <div style="display:flex; flex-direction:column; gap:8px;">
                  <div class="of-kanban-meta-grid" style="margin-top:0;">
                    <div>
                      <span>作者署名</span>
                      <input type="text" class="md3-input" style="height:30px; margin-top:4px;" data-porting-share-author
                        value="${esc(app.portingShareAuthor || active.author || '')}" placeholder="例如：酷安@你的昵称" />
                    </div>
                    <div>
                      <span>当前配方版本</span>
                      <strong>v${active.version || 1}（填改动摘要后导出将自动递增）</strong>
                    </div>
                  </div>

                  <div>
                    <label class="of-setting-label">本次改动摘要（可选，填写后自动升级版本号并记入变更日志）</label>
                    <input type="text" class="md3-input" style="width:100%; height:32px; margin-top:4px;" data-porting-share-summary
                      value="${esc(app.portingShareSummary)}" placeholder="例如：修复自动亮度 overlay，新增 VINTF HAL 合并" />
                  </div>

                  <div style="display:flex; gap:8px; flex-wrap:wrap; margin-top:4px;">
                    <button type="button" class="md3-btn md3-btn-filled md3-btn-sm" data-porting-share-generate ${active.cards.length === 0 ? 'disabled' : ''}>生成分享码与分享图</button>
                    <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-porting-share-export-file ${active.cards.length === 0 ? 'disabled' : ''}>导出配方 JSON 文件</button>
                    <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-porting-share-copy-text ${exp?.shareText ? '' : 'disabled'}>复制分享码文本</button>
                    <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-porting-share-download-png ${exp?.shareText ? '' : 'disabled'}>保存酷安分享图 PNG</button>
                  </div>
                  ${active.cards.length === 0 ? `<div class="of-setting-sub">当前看板为空（0 张卡片），请先添加卡片再导出配方。</div>` : ''}

                  ${
                    exp?.shareText
                      ? `<div style="margin-top:4px;">
                          <label class="of-setting-label">一键分享码（${exp.shareText.length} 字符，可直接贴到酷安/群聊）</label>
                          <textarea class="md3-input md3-mono" readonly style="width:100%; height:78px; padding:8px; margin-top:4px; font-size:11px;">${esc(exp.shareText)}</textarea>
                        </div>`
                      : ''
                  }

                  ${
                    active.changeLog && active.changeLog.length > 0
                      ? `<div class="md3-card-filled" style="padding:8px 10px; font-size:11.5px;">
                          <strong>配方变更记录：</strong>
                          <ul style="margin:4px 0 0 16px; padding:0;">
                            ${active.changeLog
                              .slice(-5)
                              .reverse()
                              .map((line) => `<li>${esc(line)}</li>`)
                              .join('')}
                          </ul>
                        </div>`
                      : ''
                  }
                </div>

                <div class="of-kanban-share-canvas-wrap">
                  <div class="of-setting-label" style="margin-bottom:6px;">分享图预览（含四列看板缩略图 + 可扫码二维码）</div>
                  <canvas id="of-porting-share-canvas" width="960" height="580" class="of-kanban-share-canvas"></canvas>
                </div>
              </div>`
            : `
              <div style="display:flex; flex-direction:column; gap:10px;">
                <div class="of-kanban-drop-recipe" data-porting-recipe-dropzone>
                  <strong>拖放配方 .json / .txt 文件到此处</strong>
                  <span class="of-setting-sub">或在下方选择文件 / 直接粘贴 OMNIFORGE-PORT-V1:... 分享码、omniforge:// 链接或 JSON</span>
                  <div style="margin-top:8px;">
                    <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-porting-recipe-pick-file>选择配方文件…</button>
                  </div>
                </div>

                <div>
                  <label class="of-setting-label">粘贴配方内容（支持整段酷安帖子文本自动提取分享码）</label>
                  <textarea class="md3-input md3-mono" style="width:100%; height:104px; padding:8px; margin-top:4px; font-size:11.5px;"
                    data-porting-import-text placeholder="粘贴 OMNIFORGE-PORT-V1:... 或配方 JSON 内容…">${esc(app.portingImportRawText)}</textarea>
                </div>

                <div style="display:flex; gap:8px; align-items:center; flex-wrap:wrap;">
                  <button type="button" class="md3-btn md3-btn-filled md3-btn-sm" data-porting-recipe-preview>解析并预览差异</button>
                  ${(() => {
                    const enabledScripts = (preview?.scriptWarnings ?? []).filter((s) => s.enabled);
                    const needsScriptConfirm = enabledScripts.length > 0 && !app.portingImportScriptConfirmed;
                    if (!preview) return '';
                    if (preview.kind === 'card') {
                      return `<select class="md3-select" style="height:32px;" data-porting-import-target-col>
                            ${PORTING_COLUMNS.map(
                              (col) =>
                                `<option value="${col.id}" ${col.id === app.portingImportTargetCol ? 'selected' : ''}>插入到：${esc(col.label)}列</option>`,
                            ).join('')}
                          </select>
                          <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-porting-recipe-confirm-card ${active && !needsScriptConfirm ? '' : 'disabled'}>确认导入单卡到当前看板</button>
                          <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-porting-recipe-confirm-board ${needsScriptConfirm ? 'disabled' : ''}>或作为新看板打开</button>`;
                    }
                    return `<button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-porting-recipe-confirm-board ${needsScriptConfirm ? 'disabled' : ''}>确认导入为新看板（Fork 副本）</button>`;
                  })()}
                </div>

                ${
                  preview
                    ? `<div class="md3-card-filled" style="padding:12px; display:flex; flex-direction:column; gap:8px; font-size:12px;">
                        <div style="display:flex; justify-content:space-between; flex-wrap:wrap; gap:6px;">
                          <strong>${esc(preview.recipeName)}（${preview.kind === 'card' ? '单卡配方' : portTypeLabel(preview.portType)} · v${preview.version}）</strong>
                          <span class="of-setting-sub">schema v${preview.schemaVersion} · 共 ${preview.cardCount} 张卡${preview.author ? ` · 作者：${esc(preview.author)}` : ''}</span>
                        </div>
                        ${
                          preview.donorModel || preview.targetModel
                            ? `<div class="of-setting-sub">机型标识：${esc(preview.donorModel || '未填')} → ${esc(preview.targetModel || '未填')}</div>`
                            : ''
                        }
                        <div class="of-kanban-diff-cols">
                          <div><strong>新增卡片 (${preview.addedCards.length})</strong><div>${preview.addedCards.length ? preview.addedCards.map((x) => `<div>+ ${esc(x)}</div>`).join('') : '<span class="of-setting-sub">无</span>'}</div></div>
                          <div><strong>配置变更 (${preview.modifiedCards.length})</strong><div>${preview.modifiedCards.length ? preview.modifiedCards.map((x) => `<div>~ ${esc(x)}</div>`).join('') : '<span class="of-setting-sub">无</span>'}</div></div>
                          <div><strong>相对当前减少 (${preview.removedCards.length})</strong><div>${preview.removedCards.length ? preview.removedCards.map((x) => `<div>- ${esc(x)}</div>`).join('') : '<span class="of-setting-sub">无</span>'}</div></div>
                        </div>
                        ${
                          (preview.scriptWarnings?.length ?? 0) > 0
                            ? `<div class="of-alert-error" style="margin:0; padding:10px;">
                                <strong>安全警告（N9）：该配方包含 ${preview.scriptWarnings!.length} 张自定义脚本卡片，请逐字审阅命令内容！</strong>
                                ${preview
                                  .scriptWarnings!.map(
                                    (sw) => `
                                  <div style="margin-top:6px;">
                                    <div><strong>${esc(sw.cardTitle)}</strong>（${sw.enabled ? '已启用' : '默认禁用'}）</div>
                                    <pre class="md3-mono" style="margin:4px 0 0; padding:6px 8px; border-radius:6px; background:rgba(0,0,0,0.25); font-size:11px; white-space:pre-wrap; word-break:break-all;">${esc(sw.command || '(空命令)')}</pre>
                                  </div>`,
                                  )
                                  .join('')}
                                ${
                                  preview.scriptWarnings!.some((s) => s.enabled)
                                    ? `<label style="display:flex; align-items:center; gap:6px; margin-top:8px; cursor:pointer; font-weight:600;">
                                        <input type="checkbox" data-porting-recipe-confirm-script ${app.portingImportScriptConfirmed ? 'checked' : ''} />
                                        我已逐字审阅上述已启用自定义脚本的命令内容，确认导入
                                      </label>`
                                    : ''
                                }
                              </div>`
                            : ''
                        }
                        ${
                          preview.pathsToReselect.length > 0
                            ? `<div class="of-alert-info" style="margin:0;">
                                <strong>导入后需在本地重新选择的路径（不含原作者本机路径）：</strong>
                                ${preview.pathsToReselect.map((p) => `<div>• ${esc(p)}</div>`).join('')}
                              </div>`
                            : ''
                        }
                        ${
                          preview.warnings.length > 0
                            ? `<div class="of-alert-warn" style="margin:0;">${preview.warnings.map((w) => `<div>${esc(w)}</div>`).join('')}</div>`
                            : ''
                        }
                      </div>`
                    : ''
                }
              </div>`
        }
      </div>
    </div>`;
}

function drawRoundedRect(ctx: CanvasRenderingContext2D, x: number, y: number, w: number, h: number, r: number): void {
  ctx.beginPath();
  ctx.moveTo(x + r, y);
  ctx.lineTo(x + w - r, y);
  ctx.quadraticCurveTo(x + w, y, x + w, y + r);
  ctx.lineTo(x + w, y + h - r);
  ctx.quadraticCurveTo(x + w, y + h, x + w - r, y + h);
  ctx.lineTo(x + r, y + h);
  ctx.quadraticCurveTo(x, y + h, x, y + h - r);
  ctx.lineTo(x, y + r);
  ctx.quadraticCurveTo(x, y, x + r, y);
  ctx.closePath();
}

export function renderShareCardCanvas(canvas: HTMLCanvasElement, board: PortingBoard, shareText: string): void {
  const ctx = canvas.getContext('2d');
  if (!ctx) return;
  const W = canvas.width;
  const H = canvas.height;

  // Read live MD3 palette from CSS custom properties so the share card matches the user's Monet seed!
  const cs = getComputedStyle(document.documentElement);
  const bg = cs.getPropertyValue('--md-sys-color-surface').trim() || '#141218';
  const surfaceLow = cs.getPropertyValue('--md-sys-color-surface-container-low').trim() || '#1d1b20';
  const surface = cs.getPropertyValue('--md-sys-color-surface-container').trim() || '#211f26';
  const primary = cs.getPropertyValue('--md-sys-color-primary').trim() || '#d0bcff';
  const onPrimary = cs.getPropertyValue('--md-sys-color-on-primary').trim() || '#381e72';
  const onSurface = cs.getPropertyValue('--md-sys-color-on-surface').trim() || '#e6e0e9';
  const onVariant = cs.getPropertyValue('--md-sys-color-on-surface-variant').trim() || '#cac4d0';

  ctx.fillStyle = bg;
  ctx.fillRect(0, 0, W, H);

  // Subtle top accent gradient
  const grad = ctx.createLinearGradient(0, 0, W, 140);
  grad.addColorStop(0, `${primary}24`);
  grad.addColorStop(1, 'transparent');
  ctx.fillStyle = grad;
  ctx.fillRect(0, 0, W, 150);

  // Header badge
  ctx.fillStyle = primary;
  drawRoundedRect(ctx, 28, 24, 156, 28, 14);
  ctx.fill();
  ctx.fillStyle = onPrimary;
  ctx.font = '700 13px "Segoe UI", "Microsoft YaHei", sans-serif';
  ctx.fillText('OmniForge 移植配方', 44, 43);

  // Board title & metadata
  ctx.fillStyle = onSurface;
  ctx.font = '700 24px "Segoe UI", "Microsoft YaHei", sans-serif';
  ctx.fillText(board.name.slice(0, 28), 28, 86);

  ctx.fillStyle = onVariant;
  ctx.font = '500 13px "Segoe UI", "Microsoft YaHei", sans-serif';
  const metaLine = `${portTypeLabel(board.portType)}  ·  v${board.version || 1}  ·  ${board.cards.length} 张卡片${board.author ? `  ·  作者 ${board.author}` : ''}`;
  ctx.fillText(metaLine, 28, 110);

  if (board.donorModel || board.targetModel) {
    ctx.fillStyle = primary;
    ctx.font = '600 13px "Segoe UI", "Microsoft YaHei", sans-serif';
    ctx.fillText(`机型：${board.donorModel || '未填'}  →  ${board.targetModel || '未填'}`, 28, 132);
  }

  // Left region: 4-column visual Kanban thumbnail
  const leftW = 650;
  const colGap = 10;
  const colW = Math.floor((leftW - colGap * 3) / 4);
  const colTop = 152;
  const colH = H - colTop - 44;

  const colBorder = cs.getPropertyValue('--md-sys-color-outline-variant').trim() || 'rgba(128,128,128,0.28)';

  PORTING_COLUMNS.forEach((col, ci) => {
    const x = 28 + ci * (colW + colGap);
    ctx.fillStyle = surfaceLow;
    drawRoundedRect(ctx, x, colTop, colW, colH, 14);
    ctx.fill();
    ctx.strokeStyle = colBorder;
    ctx.lineWidth = 1;
    ctx.stroke();

    const colCards = board.cards.filter((c) => c.column === col.id);
    ctx.fillStyle = onSurface;
    ctx.font = '700 13px "Segoe UI", "Microsoft YaHei", sans-serif';
    ctx.fillText(`${col.label} (${colCards.length})`, x + 12, colTop + 24);

    let cy = colTop + 38;
    const maxShow = Math.min(colCards.length, 7);
    for (let i = 0; i < maxShow; i++) {
      const card = colCards[i];
      ctx.fillStyle = surface;
      drawRoundedRect(ctx, x + 8, cy, colW - 16, 38, 9);
      ctx.fill();
      ctx.fillStyle = card.enabled ? primary : onVariant;
      ctx.fillRect(x + 14, cy + 10, 3, 18);
      ctx.fillStyle = card.enabled ? onSurface : onVariant;
      ctx.font = '600 11.5px "Segoe UI", "Microsoft YaHei", sans-serif';
      const title = card.title.length > 10 ? `${card.title.slice(0, 9)}…` : card.title;
      ctx.fillText(title, x + 23, cy + 23);
      cy += 44;
    }
    if (colCards.length > maxShow) {
      ctx.fillStyle = onVariant;
      ctx.font = '500 11px "Segoe UI", "Microsoft YaHei", sans-serif';
      ctx.fillText(`+ 其余 ${colCards.length - maxShow} 张卡`, x + 12, cy + 14);
    }
  });

  // Right region: QR Code card
  const qrBoxX = 696;
  const qrBoxY = 152;
  const qrBoxW = W - qrBoxX - 28;
  const qrBoxH = colH;
  ctx.fillStyle = surfaceLow;
  drawRoundedRect(ctx, qrBoxX, qrBoxY, qrBoxW, qrBoxH, 16);
  ctx.fill();
  ctx.strokeStyle = `${primary}55`;
  ctx.stroke();

  const qrData = shareText || `OMNIFORGE:${board.name}`;
  const qr = encodeQRCode(qrData);
  const qrOuterSize = Math.min(qrBoxW - 28, 208);
  const qrX = qrBoxX + Math.floor((qrBoxW - qrOuterSize) / 2);
  const qrY = qrBoxY + 22;

  ctx.fillStyle = '#ffffff';
  drawRoundedRect(ctx, qrX, qrY, qrOuterSize, qrOuterSize, 10);
  ctx.fill();

  if (qr) {
    const quiet = 10;
    const drawArea = qrOuterSize - quiet * 2;
    const cell = drawArea / qr.size;
    ctx.fillStyle = '#111111';
    for (let r = 0; r < qr.size; r++) {
      for (let c = 0; c < qr.size; c++) {
        if (qr.modules[r][c]) {
          ctx.fillRect(qrX + quiet + c * cell, qrY + quiet + r * cell, Math.ceil(cell), Math.ceil(cell));
        }
      }
    }
    ctx.fillStyle = onSurface;
    ctx.font = '700 13px "Segoe UI", "Microsoft YaHei", sans-serif';
    ctx.fillText('扫码 / 粘贴分享码导入', qrBoxX + 18, qrY + qrOuterSize + 28);
    ctx.fillStyle = onVariant;
    ctx.font = '500 11px "Segoe UI", "Microsoft YaHei", sans-serif';
    ctx.fillText(`QR v${qr.version} · 不含本机路径与固件`, qrBoxX + 18, qrY + qrOuterSize + 48);
  } else {
    ctx.fillStyle = '#111111';
    ctx.font = '600 12px "Segoe UI", "Microsoft YaHei", sans-serif';
    ctx.fillText('配方条目较多', qrX + 56, qrY + 95);
    ctx.fillText('请使用分享码或 JSON 导入', qrX + 24, qrY + 118);
  }

  // Footer
  ctx.fillStyle = onVariant;
  ctx.font = '500 11.5px "Segoe UI", "Microsoft YaHei", sans-serif';
  ctx.fillText('OmniForge 可视化移植看板 · 导入后仅需重选本地固件路径即可复现同款流程', 28, H - 16);
}

export function bindPortingShareModalEvents(app: OmniForgeApp, root: HTMLElement): void {
  if (!app.portingShareModalOpen) return;

  const canvas = root.querySelector<HTMLCanvasElement>('#of-porting-share-canvas');
  const active = app.getActivePortingBoard();
  if (canvas && active) {
    renderShareCardCanvas(canvas, active, app.portingLastExport?.shareText || '');
  }

  root.querySelector('[data-porting-share-close]')?.addEventListener('click', () => {
    app.portingShareModalOpen = false;
    app.render();
  });

  root.querySelector('[data-porting-share-backdrop]')?.addEventListener('click', (ev) => {
    if (ev.target === ev.currentTarget) {
      app.portingShareModalOpen = false;
      app.render();
    }
  });

  root.querySelectorAll<HTMLButtonElement>('[data-porting-share-tab]').forEach((btn) => {
    btn.addEventListener('click', () => {
      const t = btn.dataset.portingShareTab as 'export' | 'import';
      if (!t) return;
      app.portingShareTab = t;
      app.render();
    });
  });

  root.querySelector<HTMLInputElement>('[data-porting-share-author]')?.addEventListener('input', (ev) => {
    app.portingShareAuthor = (ev.currentTarget as HTMLInputElement).value;
  });

  root.querySelector<HTMLInputElement>('[data-porting-share-summary]')?.addEventListener('input', (ev) => {
    app.portingShareSummary = (ev.currentTarget as HTMLInputElement).value;
  });

  root.querySelector('[data-porting-share-generate]')?.addEventListener('click', async () => {
    if (!(await app.ensureActivePortingBoardSaved('生成配方分享码'))) return;
    const cur = app.getActivePortingBoard();
    if (!cur) return;
    const res = await Backend.exportPortingRecipe(
      cur.id,
      app.portingShareAuthor || cur.author || '',
      app.portingShareSummary,
    );
    if (!res.ok || !res.data) {
      if (res.error) app.showError(res.error);
      return;
    }
    app.portingLastExport = res.data;
    app.portingShareSummary = '';
    if (res.data.board) {
      app.portingSync.applyPushUpdate(res.data.board);
    }
    app.showNotice(`已生成配方分享码与分享图（v${res.data.recipe.version}）。`);
    app.render();
  });

  root.querySelector('[data-porting-share-export-file]')?.addEventListener('click', async () => {
    if (!(await app.ensureActivePortingBoardSaved('导出配方文件'))) return;
    const cur = app.getActivePortingBoard();
    if (!cur) return;
    const res = await Backend.exportPortingRecipeFileDialog(
      cur.id,
      app.portingShareAuthor || cur.author || '',
      app.portingShareSummary,
    );
    if (!res.ok) {
      if (res.error) app.showError(res.error);
      return;
    }
    if (res.data) {
      app.portingShareSummary = '';
      await app.ensurePortingLoaded(false);
      app.showNotice(`已导出配方 JSON：${res.data}`);
    }
  });

  root.querySelector('[data-porting-share-copy-text]')?.addEventListener('click', async () => {
    const text = app.portingLastExport?.shareText || '';
    if (!text) return;
    try {
      await navigator.clipboard.writeText(text);
      app.showNotice('已复制配方分享码到剪贴板，可直接发给朋友或贴到酷安。');
    } catch {
      app.showNotice('无法自动写入剪贴板，请手动复制下方分享码文本框。');
    }
  });

  root.querySelector('[data-porting-share-download-png]')?.addEventListener('click', () => {
    const c = root.querySelector<HTMLCanvasElement>('#of-porting-share-canvas');
    const cur = app.getActivePortingBoard();
    if (!c || !cur) return;
    renderShareCardCanvas(c, cur, app.portingLastExport?.shareText || '');
    const a = document.createElement('a');
    a.href = c.toDataURL('image/png');
    a.download = `${cur.name.replace(/[\\/:*?"<>|]/g, '_')}-v${cur.version || 1}-share.png`;
    a.click();
    app.showNotice('已生成酷安分享图 PNG，请查看浏览器/系统下载位置。');
  });

  // Import tab handlers
  root.querySelector<HTMLTextAreaElement>('[data-porting-import-text]')?.addEventListener('input', (ev) => {
    const val = (ev.currentTarget as HTMLTextAreaElement).value;
    app.portingImportRawText = val;
    if (app.portingImportPreview && val !== app.portingImportPreviewRawText) {
      app.portingImportPreview = null;
      app.portingImportPreviewRawText = '';
    }
  });

  const runPreview = async (rawText: string) => {
    const cur = app.getActivePortingBoard();
    const reqSeq = ++app.portingImportPreviewSeq;
    const requestedRaw = rawText;
    const res = await Backend.previewPortingRecipeImport(cur?.id || '', requestedRaw);
    if (reqSeq !== app.portingImportPreviewSeq || app.portingImportRawText !== requestedRaw) {
      return;
    }
    if (!res.ok || !res.data) {
      if (res.error) app.showError(res.error);
      return;
    }
    app.portingImportPreview = res.data;
    app.portingImportPreviewRawText = requestedRaw;
    app.portingImportScriptConfirmed = false;
    app.render();
  };

  root.querySelector<HTMLInputElement>('[data-porting-recipe-confirm-script]')?.addEventListener('change', (ev) => {
    app.portingImportScriptConfirmed = (ev.currentTarget as HTMLInputElement).checked;
    app.render();
  });

  root.querySelector('[data-porting-recipe-pick-file]')?.addEventListener('click', async () => {
    const res = await Backend.pickPortingRecipeFile();
    if (!res.ok) {
      if (res.error) app.showError(res.error);
      return;
    }
    if (!res.data) return;
    app.portingImportRawText = res.data;
    await runPreview(res.data);
  });

  const dropzone = root.querySelector<HTMLElement>('[data-porting-recipe-dropzone]');
  if (dropzone) {
    dropzone.addEventListener('dragover', (ev) => {
      ev.preventDefault();
      dropzone.classList.add('drag-over');
    });
    dropzone.addEventListener('dragleave', () => {
      dropzone.classList.remove('drag-over');
    });
    dropzone.addEventListener('drop', async (ev) => {
      ev.preventDefault();
      dropzone.classList.remove('drag-over');
      const file = ev.dataTransfer?.files?.[0];
      if (!file) return;
      const text = await file.text();
      app.portingImportRawText = text;
      await runPreview(text);
    });
  }

  root.querySelector('[data-porting-recipe-preview]')?.addEventListener('click', async () => {
    await runPreview(app.portingImportRawText);
  });

  root.querySelector<HTMLSelectElement>('[data-porting-import-target-col]')?.addEventListener('change', (ev) => {
    app.portingImportTargetCol = (ev.currentTarget as HTMLSelectElement).value as PortingColumnId;
  });

  root.querySelector('[data-porting-recipe-confirm-board]')?.addEventListener('click', async (ev) => {
    const btn = ev.currentTarget as HTMLButtonElement;
    await app.busyOps.run('porting:recipe-confirm', async () => {
      if (app.portingImportPreview && app.portingImportPreviewRawText !== app.portingImportRawText) {
        app.showError({ code: 'OF-STALE', userMessage: '配方文本在预览后已修改，请先重新预览再确认导入。' });
        return;
      }
      const raw = app.portingImportPreview ? app.portingImportPreviewRawText : app.portingImportRawText;
      btn.disabled = true;
      try {
        if (!(await app.ensureActivePortingBoardSaved('导入配方为新看板'))) {
          return;
        }
        const res = await Backend.importPortingRecipeAsBoard(raw);
        if (!res.ok || !res.data) {
          if (res.error) app.showError(res.error);
          return;
        }
        app.portingBoards = [res.data, ...app.portingBoards.filter((b) => b.id !== res.data.id)];
        app.portingSync.markSynced(res.data.id);
        app.portingActiveBoardId = res.data.id;
        app.portingSelectedCardId = '';
        app.portingUndoStack = [];
        app.portingRedoStack = [];
        app.portingShareModalOpen = false;
        app.portingImportPreview = null;
        app.portingImportPreviewRawText = '';
        app.showNotice(`已导入配方为新看板「${res.data.name}」（Fork 副本）。请先重新选择输入卡片的本地固件路径。`);
        app.render();
      } finally {
        btn.disabled = false;
      }
    });
  });

  root.querySelector('[data-porting-recipe-confirm-card]')?.addEventListener('click', async (ev) => {
    const btn = ev.currentTarget as HTMLButtonElement;
    await app.busyOps.run('porting:recipe-confirm', async () => {
      const cur = app.getActivePortingBoard();
      if (!cur) return;
      if (app.portingImportPreview && app.portingImportPreviewRawText !== app.portingImportRawText) {
        app.showError({ code: 'OF-STALE', userMessage: '配方文本在预览后已修改，请先重新预览再确认导入。' });
        return;
      }
      const targetBoardId = cur.id;
      const raw = app.portingImportPreview ? app.portingImportPreviewRawText : app.portingImportRawText;
      const col = app.portingImportTargetCol;
      btn.disabled = true;
      try {
        if (!(await app.ensureActivePortingBoardSaved('导入单卡配方'))) {
          return;
        }
        const seqBefore = app.portingSync.getBoardSeq(targetBoardId);
        const res = await Backend.importPortingSingleCard(targetBoardId, raw, col);
        if (!res.ok || !res.data) {
          if (res.error) app.showError(res.error);
          return;
        }
        app.portingSync.mergeImportedSingleCard(targetBoardId, res.data, seqBefore);
        app.portingShareModalOpen = false;
        app.portingImportPreview = null;
        app.portingImportPreviewRawText = '';
        app.showNotice('已将单卡配方合并插入当前看板。');
        app.render();
      } finally {
        btn.disabled = false;
      }
    });
  });
}
