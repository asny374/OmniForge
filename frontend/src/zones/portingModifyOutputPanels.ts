import { Backend } from '../bridge/backend';
import type { OmniForgeApp } from '../main';
import type {
  FstabFileInfo,
  PortingBoard,
  PortingCard,
  PortingFilePatchRule,
  PortingVintfDiffReport,
  SELinuxAllowRule,
} from '../types/models';
import { esc, formatBytes } from '../ui/format';
import { resolveBoardInputPaths } from './portingPanels';

export function renderModifyOrOutputPanelHtml(app: OmniForgeApp, board: PortingBoard, card: PortingCard): string {
  switch (card.type) {
    case 'modify_file_patch':
      return renderFilePatchPanel(board, card);
    case 'modify_fstab':
      return renderFstabPanel(board, card);
    case 'modify_vintf':
      return renderVintfPanel(board, card);
    case 'modify_selinux':
      return renderSELinuxPanel(app, board, card);
    case 'modify_force_adb':
      return renderForceADBPortingPanel(board, card);
    case 'modify_debloat':
      return renderDebloatPanel(app, board, card);
    case 'modify_root':
      return renderRootPanel(card);
    case 'modify_script':
      return renderCustomScriptPanel(card);
    case 'output_super':
      return renderSuperOutputPanel(board, card);
    case 'output_avb':
      return renderAVBOutputPanel(app, card);
    case 'output_export_fastboot':
    case 'output_export_recovery':
    case 'output_export_dsu':
    case 'output_export_images':
      return renderExportPanel(board, card);
    default:
      return '';
  }
}

function renderFilePatchPanel(board: PortingBoard, card: PortingCard): string {
  const cfg = card.config || {};
  const rules = (Array.isArray(cfg.rules) ? cfg.rules : []) as PortingFilePatchRule[];
  const changed = card.lastRun?.changedFiles ?? [];
  const resolved = resolveBoardInputPaths(board);

  return `
    <div class="of-kanban-panel">
      <div class="of-kanban-panel-title">文件与目录补丁规则（供体复制 / 外部文件 / 文本替换 / 删文件 / 删目录 / 复制目录 / 跨区移动）</div>
      <div class="of-setting-sub" style="margin-top:4px;">默认目标工作树：<code>${esc(String(cfg.targetRoot || resolved.baseUnpacked || resolved.donorUnpacked || '未指定'))}</code></div>
      <div style="display:flex; gap:6px; flex-wrap:wrap; margin-top:8px;">
        <button type="button" class="md3-btn md3-btn-filled md3-btn-sm" data-porting-add-patch="copy_from_donor">+ 供体复制</button>
        <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-porting-add-patch="copy_dir">+ 复制目录</button>
        <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-porting-add-patch="copy_external">+ 外部替换</button>
        <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-porting-add-patch="text_replace">+ 文本替换</button>
        <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-porting-add-patch="delete_file">+ 删文件</button>
        <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-porting-add-patch="delete_dir">+ 删目录</button>
        <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-porting-add-patch="move">+ 移动</button>
        <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-porting-insert-aon-tpl>+ 单功能模板</button>
        ${
          cfg.searchHintFile
            ? `<button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-porting-search-worktree="${esc(String(cfg.searchHintFile))}">搜索 ${esc(String(cfg.searchHintFile))}</button>`
            : ''
        }
      </div>
      <div class="of-kanban-ext-list">
        ${
          rules.length === 0
            ? `<div class="of-setting-sub">尚未添加补丁规则。</div>`
            : rules
                .map(
                  (r, idx) => `
              <div class="of-kanban-prop-item">
                <div class="of-kanban-prop-head">
                  <strong>#${idx + 1} · ${esc(r.op)}</strong>
                  <button type="button" class="md3-btn md3-btn-danger md3-btn-sm of-kanban-mini-btn" data-porting-patch-remove="${idx}">删</button>
                </div>
                <input type="text" class="md3-input" style="width:100%; height:28px; margin-top:5px; font-size:12px;"
                  data-porting-patch-field="targetRel" data-porting-patch-idx="${idx}"
                  placeholder="目标相对路径（如 etc/overlay/foo.apk 或 product/etc/displayconfig）" value="${esc(r.targetRel || '')}" />
                ${
                  r.op === 'copy_from_donor' || r.op === 'copy_external' || r.op === 'copy_dir' || r.op === 'move'
                    ? `<div style="display:flex; gap:5px; margin-top:4px;">
                        <input type="text" class="md3-input" style="flex:1; height:28px; font-size:12px;"
                          data-porting-patch-field="sourcePath" data-porting-patch-idx="${idx}"
                          placeholder="${
                            r.op === 'copy_external'
                              ? '外部文件绝对路径'
                              : r.op === 'move'
                                ? '工作树内源相对路径（如 system/bin/fbo）'
                                : '供体相对路径（留空同目标）'
                          }"
                          value="${esc(r.sourcePath || '')}" />
                        ${r.op === 'copy_external' ? `<button type="button" class="md3-btn md3-btn-outlined md3-btn-sm of-kanban-mini-btn" data-porting-patch-pick="${idx}">选文件</button>` : ''}
                      </div>`
                    : ''
                }
                ${
                  r.op === 'text_replace'
                    ? `<input type="text" class="md3-input" style="width:100%; height:28px; margin-top:4px; font-size:12px;"
                        data-porting-patch-field="findText" data-porting-patch-idx="${idx}" placeholder="查找文本" value="${esc(r.findText || '')}" />
                       <input type="text" class="md3-input" style="width:100%; height:28px; margin-top:4px; font-size:12px;"
                        data-porting-patch-field="replaceText" data-porting-patch-idx="${idx}" placeholder="替换为" value="${esc(r.replaceText || '')}" />`
                    : ''
                }
              </div>`,
                )
                .join('')
        }
      </div>
      ${
        changed.length > 0 && card.snapshotId
          ? `<div style="margin-top:8px;">
              <div class="of-setting-label" style="font-size:12px;">最近改动清单（可回滚单项）</div>
              ${changed
                .map(
                  (f) => `
                <div style="display:flex; align-items:center; justify-content:space-between; gap:6px; margin-top:4px;">
                  <span class="md3-mono" style="font-size:11px; overflow:hidden; text-overflow:ellipsis;">${esc(f)}</span>
                  <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm of-kanban-mini-btn"
                    data-porting-rollback-file="${esc(f)}" data-porting-rollback-snap="${esc(card.snapshotId || '')}">回滚</button>
                </div>`,
                )
                .join('')}
            </div>`
          : ''
      }
    </div>`;
}

function renderFstabPanel(board: PortingBoard, card: PortingCard): string {
  const cfg = card.config || {};
  const resolved = resolveBoardInputPaths(board);
  const rootDir = String(cfg.rootDir || resolved.baseUnpacked || resolved.donorUnpacked || '');
  const files = (Array.isArray(cfg.scannedFiles) ? cfg.scannedFiles : []) as FstabFileInfo[];
  const relPath = String(cfg.relPath || '');
  const disableAvb = cfg.disableAvb !== false;
  const disableEnc = Boolean(cfg.disableEnc);
  const convertFs = String(cfg.convertFs || 'none');

  return `
    <div class="of-kanban-panel">
      <div class="of-kanban-panel-title">fstab 挂载表对齐与修补</div>
      <div style="display:flex; gap:6px; flex-wrap:wrap; margin-top:6px;">
        <button type="button" class="md3-btn md3-btn-filled md3-btn-sm" data-porting-scan-fstab>扫描 fstab 文件</button>
        <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-porting-pick-cfg-dir="rootDir">选择扫描目录</button>
      </div>
      <div class="of-setting-sub md3-mono" style="margin-top:6px; word-break:break-all;">目录：${esc(rootDir || '未指定')}</div>
      ${
        files.length > 0
          ? `<select class="md3-select" style="width:100%; margin-top:6px;" data-porting-cfg-select="relPath">
              ${files
                .map(
                  (f) =>
                    `<option value="${esc(f.relPath)}" ${f.relPath === relPath ? 'selected' : ''}>${esc(f.relPath)} (${f.entries?.length || 0} 条挂载)</option>`,
                )
                .join('')}
            </select>`
          : ''
      }
      <div style="display:flex; flex-direction:column; gap:6px; margin-top:8px; font-size:12.5px;">
        <label style="display:flex; align-items:center; gap:6px;"><input type="checkbox" data-porting-cfg-bool="disableAvb" ${disableAvb ? 'checked' : ''} /> 移除 avb / avb_keys 校验标志</label>
        <label style="display:flex; align-items:center; gap:6px;"><input type="checkbox" data-porting-cfg-bool="disableEnc" ${disableEnc ? 'checked' : ''} /> 移除 fileencryption / forceencrypt 强制加密</label>
        <label style="display:flex; align-items:center; gap:6px;">文件系统转换：
          <select class="md3-select" style="height:28px; font-size:12px;" data-porting-cfg-select="convertFs">
            <option value="none" ${convertFs === 'none' ? 'selected' : ''}>保持不变</option>
            <option value="erofs_to_ext4" ${convertFs === 'erofs_to_ext4' ? 'selected' : ''}>EROFS → ext4</option>
            <option value="ext4_to_erofs" ${convertFs === 'ext4_to_erofs' ? 'selected' : ''}>ext4 → EROFS</option>
          </select>
        </label>
      </div>
    </div>`;
}

function renderVintfPanel(board: PortingBoard, card: PortingCard): string {
  const cfg = card.config || {};
  const report = cfg.report as PortingVintfDiffReport | undefined;
  const mergeMissingHals = cfg.mergeMissingHals !== false;
  const relaxMatrix = Boolean(cfg.relaxMatrix);
  const resolved = resolveBoardInputPaths(board);

  return `
    <div class="of-kanban-panel">
      <div class="of-kanban-panel-title">VINTF manifest / compatibility matrix 处理</div>
      <div style="display:flex; gap:6px; flex-wrap:wrap; margin-top:6px;">
        <button type="button" class="md3-btn md3-btn-filled md3-btn-sm" data-porting-scan-vintf>扫描双包 VINTF 差异</button>
      </div>
      <div class="of-setting-sub" style="margin-top:6px;">供体：<code>${esc(resolved.donorUnpacked || '未指定')}</code> · 目标：<code>${esc(resolved.baseUnpacked || '未指定')}</code></div>
      <div style="display:flex; flex-direction:column; gap:6px; margin-top:8px; font-size:12.5px;">
        <label style="display:flex; align-items:center; gap:6px;"><input type="checkbox" data-porting-cfg-bool="mergeMissingHals" ${mergeMissingHals ? 'checked' : ''} /> 合并供体独有 HAL 声明到目标 manifest</label>
        <label style="display:flex; align-items:center; gap:6px;"><input type="checkbox" data-porting-cfg-bool="relaxMatrix" ${relaxMatrix ? 'checked' : ''} /> 放宽 compatibility matrix（标记 optional="true"）</label>
      </div>
      ${
        report
          ? `<div class="of-setting-sub" style="margin-top:8px;">供体 XML：${report.donorFiles.length} · 目标 XML：${report.baseFiles.length} · HAL 差异：${report.items.length}</div>
            <div class="of-kanban-prop-list">
              ${report.items
                .slice(0, 60)
                .map(
                  (it) => `
                <div class="of-kanban-prop-item">
                  <code class="of-kanban-prop-key">${esc(it.name)}</code>
                  <div class="of-setting-sub" style="font-size:11px;">供体：${esc(it.donorVersion || '无')} · 目标：${esc(it.baseVersion || '无')} (${esc(it.kind)})</div>
                </div>`,
                )
                .join('')}
            </div>`
          : ''
      }
    </div>`;
}

function renderSELinuxPanel(app: OmniForgeApp, board: PortingBoard, card: PortingCard): string {
  const cfg = card.config || {};
  const resolved = resolveBoardInputPaths(board);
  const permissive = Boolean(cfg.permissive);
  const policyPatchPath = String(cfg.policyPatchPath || '');
  const inlineRules = String(cfg.inlineRules || '');
  const workTreeRoot = String(cfg.targetRoot || resolved.baseUnpacked || resolved.donorUnpacked || '');
  const targetPolicyRelPath = String(cfg.targetPolicyRelPath || 'etc/selinux/plat_sepolicy.cil');
  const avcRules = (Array.isArray(cfg.avcRules) ? cfg.avcRules : []) as SELinuxAllowRule[];
  const selectedIds = new Set<string>(Array.isArray(cfg.avcSelectedIds) ? cfg.avcSelectedIds.map(String) : []);
  const fmt = targetPolicyRelPath.toLowerCase().endsWith('.te') ? 'te' : 'cil';

  const groups: Array<{ id: string; title: string; items: SELinuxAllowRule[] }> = [
    {
      id: 'camera_hal',
      title: '相机 HAL（单独分组，方便逐项试）',
      items: avcRules.filter((r) => r.category === 'camera_hal'),
    },
    {
      id: 'perf_hal',
      title: '性能 / 功耗 HAL（单独分组，方便逐项试）',
      items: avcRules.filter((r) => r.category === 'perf_hal'),
    },
    {
      id: 'general',
      title: '其他系统 / 常规策略',
      items: avcRules.filter((r) => r.category !== 'camera_hal' && r.category !== 'perf_hal'),
    },
  ];

  const renderGroupHtml = (g: { id: string; title: string; items: SELinuxAllowRule[] }) => {
    if (!g.items.length) return '';
    const checkedInGroup = g.items.filter((r) => selectedIds.has(r.id)).length;
    return `
      <div style="margin-top:8px; padding:8px; border-radius:8px; background:var(--md-sys-color-surface-container-low); border:1px solid var(--of-border-subtle);">
        <div style="display:flex; justify-content:space-between; align-items:center; gap:6px; flex-wrap:wrap; margin-bottom:6px;">
          <strong style="font-size:12px;">${esc(g.title)} (${checkedInGroup}/${g.items.length})</strong>
          <div style="display:flex; gap:4px;">
            <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm of-kanban-mini-btn" data-selinux-group-select="${esc(g.id)}">本组全选</button>
            <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm of-kanban-mini-btn" data-selinux-group-clear="${esc(g.id)}">取消本组</button>
          </div>
        </div>
        <div style="display:flex; flex-direction:column; gap:5px; max-height:190px; overflow:auto;">
          ${g.items
            .map((r) => {
              const checked = selectedIds.has(r.id);
              const stmt = fmt === 'te' ? r.ruleText : r.cilRuleText || r.ruleText;
              const riskCls =
                r.riskLevel === 'high' ? 'of-risk-high' : r.riskLevel === 'medium' ? 'of-risk-medium' : 'of-risk-low';
              return `
                <label style="display:flex; align-items:flex-start; gap:6px; padding:4px 6px; border-radius:6px; background:var(--md-sys-color-surface-container); cursor:pointer;">
                  <input type="checkbox" data-selinux-rule-id="${esc(r.id)}" ${checked ? 'checked' : ''} style="margin-top:2px;" />
                  <div style="flex:1; min-width:0;">
                    <div class="md3-mono" style="font-size:11px; word-break:break-all;">${esc(stmt)}</div>
                    <div class="of-setting-sub" style="font-size:10.5px; display:flex; gap:6px; flex-wrap:wrap; margin-top:2px;">
                      <span>命中 ${r.hitCount} 次</span>
                      ${r.riskLevel ? `<span class="of-risk-pill ${riskCls}">${esc(r.riskLevel)}</span>` : ''}
                      ${r.riskNote ? `<span>${esc(r.riskNote)}</span>` : ''}
                    </div>
                  </div>
                </label>`;
            })
            .join('')}
        </div>
      </div>`;
  };

  return `
    <div class="of-kanban-panel">
      <div class="of-kanban-panel-title">SELinux avc: denied 日志 → 候选策略补丁</div>
      <div class="of-alert-error" style="margin:6px 0; padding:8px 10px; font-size:11.5px;">
        <strong>免责与安全提示：</strong>本功能仅将 <code>avc: denied</code> 日志翻译为候选规则，<strong>不保证补完即可开机</strong>；放宽过多规则会降低安全隔离强度。所有规则<strong>默认不勾选</strong>，由您自行判断并逐条勾选。
      </div>

      <div style="display:flex; gap:6px; flex-wrap:wrap; margin-top:6px;">
        <button type="button" class="md3-btn md3-btn-filled md3-btn-sm" data-selinux-import-file>导入 logcat/dmesg 文件</button>
        <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-selinux-from-adb>从当前 ADB 设备日志导入</button>
        <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-zone="device_log">前往 ADB 日志页</button>
      </div>

      <textarea class="md3-input md3-mono" style="width:100%; height:74px; padding:6px 8px; margin-top:6px; font-size:11px;"
        data-selinux-log-input placeholder="或直接粘贴 logcat / dmesg 中的 avc: denied 文本行，然后点击下方解析…">${esc(app.selinuxRawLogDraft)}</textarea>
      <div style="display:flex; gap:6px; flex-wrap:wrap; margin-top:5px;">
        <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-selinux-parse-text>解析并去重聚合</button>
        ${avcRules.length ? `<button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-selinux-clear-rules>清空候选 (${avcRules.length})</button>` : ''}
      </div>

      ${
        avcRules.length
          ? `<div class="of-setting-sub" style="margin-top:8px;">
              已去重聚合 <strong>${avcRules.length}</strong> 条候选规则 · 已勾选 <strong>${selectedIds.size}</strong> 条（当前格式：<code>.${fmt}</code>）
            </div>
            ${groups.map(renderGroupHtml).join('')}

            <div style="margin-top:10px; padding-top:8px; border-top:1px solid var(--of-border-subtle);">
              <div class="of-setting-sub" style="margin-bottom:4px;">目标补丁位置（相对工作树 <code>${esc(workTreeRoot || '未指定')}</code>）：</div>
              <div style="display:flex; gap:5px; flex-wrap:wrap;">
                <input type="text" class="md3-input md3-mono" style="flex:1; min-width:170px; height:28px; font-size:11.5px;"
                  data-porting-cfg-text="targetPolicyRelPath" value="${esc(targetPolicyRelPath)}" placeholder="etc/selinux/plat_sepolicy.cil" />
                <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm of-kanban-mini-btn" data-selinux-scan-files>扫描 .cil</button>
                <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm of-kanban-mini-btn" data-porting-pick-cfg-dir="targetRoot">选工作树</button>
              </div>
              ${
                app.selinuxDiscoveredFiles.length
                  ? `<div style="display:flex; gap:4px; flex-wrap:wrap; margin-top:5px;">
                      ${app.selinuxDiscoveredFiles
                        .map(
                          (f) =>
                            `<button type="button" class="md3-btn md3-btn-outlined md3-btn-sm of-kanban-mini-btn" data-selinux-use-file="${esc(f)}">${esc(f)}</button>`,
                        )
                        .join('')}
                    </div>`
                  : ''
              }
              <div style="display:flex; gap:6px; flex-wrap:wrap; margin-top:8px;">
                <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-selinux-preview-diff ${selectedIds.size === 0 ? 'disabled' : ''}>生成 Diff 预览 (${selectedIds.size})</button>
                <button type="button" class="md3-btn md3-btn-filled md3-btn-sm" data-selinux-apply-patch ${selectedIds.size === 0 ? 'disabled' : ''}>确认写入补丁（含快照）</button>
              </div>
            </div>`
          : ''
      }

      ${
        app.selinuxDiffPreview
          ? `<div style="margin-top:8px; padding:8px; border-radius:8px; background:var(--md-sys-color-surface-container-low); border:1px solid var(--of-border-subtle);">
              <div style="font-size:12px; font-weight:600;">写入前 Diff 预览 · ${esc(app.selinuxDiffPreview.targetRelPath)}（新增 ${app.selinuxDiffPreview.addedCount} 条，重复跳过 ${app.selinuxDiffPreview.skippedDuplicateCount} 条）</div>
              <pre class="md3-mono" style="margin:6px 0 0; padding:8px; border-radius:6px; background:var(--md-sys-color-surface-container); font-size:11px; max-height:180px; overflow:auto; white-space:pre-wrap;">${esc(app.selinuxDiffPreview.diffText)}</pre>
            </div>`
          : ''
      }

      ${
        app.selinuxLastApply
          ? `<div class="md3-card-filled" style="margin-top:8px; padding:8px 10px;">
              <div style="font-size:12px; font-weight:600;">已写入 ${app.selinuxLastApply.addedCount} 条规则到 <code>${esc(app.selinuxLastApply.targetRelPath)}</code></div>
              <div class="of-setting-sub md3-mono" style="font-size:11px; margin-top:2px;">快照 ID：${esc(app.selinuxLastApply.snapshotId)}</div>
              <div style="margin-top:6px;">
                <button type="button" class="md3-btn md3-btn-danger md3-btn-sm"
                  data-selinux-rollback-snap="${esc(app.selinuxLastApply.snapshotId)}"
                  data-selinux-rollback-board="${esc(app.selinuxLastApply.boardId)}">一键回滚本次 SELinux 写入</button>
              </div>
            </div>`
          : ''
      }

      <div style="margin-top:10px; padding-top:8px; border-top:1px solid var(--of-border-subtle);">
        <label style="display:flex; align-items:center; gap:6px; font-size:12px;">
          <input type="checkbox" data-porting-cfg-bool="permissive" ${permissive ? 'checked' : ''} />
          启用 Permissive（写入 permissive 标记与 cmdline 提示）
        </label>
        <label style="display:flex; align-items:center; gap:6px; font-size:12px; margin-top:6px;">
          <input type="checkbox" data-porting-cfg-bool="verifySecilc" ${Boolean(cfg.verifySecilc) ? 'checked' : ''} />
          运行卡片时调用外部 <code>secilc</code> 编译验证 <code>plat_sepolicy.cil</code>（缺工具明说未验证）
        </label>
        <div style="display:flex; gap:6px; flex-wrap:wrap; margin-top:6px;">
          <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-selinux-verify-secilc>立即 secilc 编译验证</button>
          <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-porting-pick-cfg-file="policyPatchPath">附加导入外部策略文件 (.cil)</button>
        </div>
        ${policyPatchPath ? `<div class="of-setting-sub md3-mono" style="margin-top:4px; word-break:break-all;">补丁文件：${esc(policyPatchPath)}</div>` : ''}
        ${
          inlineRules
            ? `<div class="of-alert-warn" style="margin:6px 0 0; padding:6px 8px; font-size:11.5px;">旧版内联 .te 规则已停用（Android 开机仅加载编译后的 .cil），请清空或改用上方 avc denied 勾选写入 .cil。</div>`
            : ''
        }
      </div>
    </div>`;
}

function renderForceADBPortingPanel(board: PortingBoard, card: PortingCard): string {
  const cfg = card.config || {};
  const resolved = resolveBoardInputPaths(board);
  const presetId = String(cfg.presetId || 'coloros_15_16');
  const exportAsModule = cfg.exportAsModule !== false && presetId !== 'ramdisk_rescue';
  const deviceCodename = String(cfg.deviceCodename || '');
  const patchInitRc = Boolean(cfg.patchInitRc);
  const workTree = String(cfg.workTree || resolved.baseUnpacked || resolved.donorUnpacked || '');

  return `
    <div class="of-kanban-panel">
      <div class="of-kanban-panel-title">强开 ADB 调试注入（仅限调试/救砖）</div>
      <div class="of-alert-error" style="margin:6px 0; padding:8px 10px; font-size:11.5px;">
        警告：<code>ro.adb.secure=0</code> 免授权开放 ADB，严禁用于公开发布包！
      </div>
      <div style="margin-top:6px;">
        <select class="md3-select" style="width:100%; height:32px;" data-porting-cfg-select="presetId">
          <option value="coloros_15_16" ${presetId === 'coloros_15_16' ? 'selected' : ''}>ColorOS 15/16（eng prop + 删 lockstate）</option>
          <option value="hyperos_2" ${presetId === 'hyperos_2' ? 'selected' : ''}>澎湃 HyperOS 2.0/2.2（eng + 统一代号）</option>
          <option value="generic_userdebug" ${presetId === 'generic_userdebug' ? 'selected' : ''}>通用 userdebug 调试四件套</option>
          <option value="ramdisk_rescue" ${presetId === 'ramdisk_rescue' ? 'selected' : ''}>Recovery / Ramdisk 急救（prop.default）</option>
        </select>
      </div>
      ${
        presetId === 'hyperos_2'
          ? `<input type="text" class="md3-input md3-mono" style="width:100%; height:30px; margin-top:6px; font-size:12px;"
              data-porting-cfg-text="deviceCodename" value="${esc(deviceCodename)}" placeholder="目标统一机型代号（如 houji / vermeer）" />`
          : ''
      }
      ${
        presetId !== 'ramdisk_rescue'
          ? `<label style="display:flex; align-items:center; gap:6px; margin-top:8px; font-size:12px;">
              <input type="checkbox" data-porting-cfg-bool="exportAsModule" ${exportAsModule ? 'checked' : ''} />
              无损导出为 Magisk / KSU 调试模块 ZIP（推荐）
            </label>`
          : `<label style="display:flex; align-items:center; gap:6px; margin-top:8px; font-size:12px;">
              <input type="checkbox" data-porting-cfg-bool="patchInitRc" ${patchInitRc ? 'checked' : ''} />
              同时在 init.rc 追加 USB configfs 触发段
            </label>`
      }
      <div class="of-setting-sub" style="margin-top:6px;">
        <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-porting-pick-cfg-dir="workTree">指定目标目录</button>
      </div>
      <div class="of-setting-sub md3-mono" style="margin-top:4px; word-break:break-all;">目录：${esc(workTree || '跟随底包工作树 / 导出模块')}</div>
    </div>`;
}

function renderDebloatPanel(app: OmniForgeApp, board: PortingBoard, card: PortingCard): string {
  const cfg = card.config || {};
  const resolved = resolveBoardInputPaths(board);
  const workTree = String(cfg.workTree || resolved.donorUnpacked || resolved.baseUnpacked || '');
  const mode = String(cfg.mode || 'module');
  const targets = (Array.isArray(cfg.targets) ? cfg.targets : []) as string[];

  return `
    <div class="of-kanban-panel">
      <div class="of-kanban-panel-title">预装应用精简（复用 Debloat 引擎）</div>
      <div style="display:flex; gap:6px; flex-wrap:wrap; margin-top:6px;">
        <select class="md3-select" style="flex:1; height:30px; font-size:12px;" data-porting-cfg-select="workTree">
          <option value="">选择要精简的分区工作树…</option>
          ${app.partitionWorkTrees
            .map(
              (w) =>
                `<option value="${esc(w.workTree)}" ${w.workTree === workTree ? 'selected' : ''}>${esc(w.partition)} · ${esc(w.projectName)}</option>`,
            )
            .join('')}
        </select>
        <select class="md3-select" style="height:30px; font-size:12px;" data-porting-cfg-select="mode">
          <option value="module" ${mode === 'module' ? 'selected' : ''}>导出无损模块</option>
          <option value="remove" ${mode === 'remove' ? 'selected' : ''}>直接删除目录</option>
        </select>
      </div>
      <label class="of-setting-sub" style="display:block; margin-top:8px;">待精简相对路径清单（每行一条，如 app/MiBrowser）：</label>
      <textarea class="md3-input" style="width:100%; height:90px; padding:6px 8px; margin-top:4px; font-size:12px;"
        data-porting-cfg-lines="targets" placeholder="app/MiBrowser&#10;priv-app/YellowPage">${esc(targets.join('\n'))}</textarea>
    </div>`;
}

function renderRootPanel(card: PortingCard): string {
  const cfg = card.config || {};
  const provider = String(cfg.provider || 'magisk');
  const bootPath = String(cfg.bootPath || '');
  const payloadPath = String(cfg.payloadPath || '');
  const kpToolsPath = String(cfg.kpToolsPath || '');
  const superKey = String(cfg.superKey || '');

  return `
    <div class="of-kanban-panel">
      <div class="of-kanban-panel-title">离线 Root 注入（Magisk / KernelSU / APatch）</div>
      <div style="margin-top:6px;">
        <select class="md3-select" style="width:100%; height:32px;" data-porting-cfg-select="provider">
          <option value="magisk" ${provider === 'magisk' ? 'selected' : ''}>Magisk</option>
          <option value="kernelsu" ${provider === 'kernelsu' ? 'selected' : ''}>KernelSU (LKM)</option>
          <option value="apatch" ${provider === 'apatch' ? 'selected' : ''}>APatch</option>
        </select>
      </div>
      <div style="display:flex; gap:6px; flex-wrap:wrap; margin-top:8px;">
        <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-porting-pick-cfg-file="bootPath">选择 boot / init_boot.img</button>
        <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-porting-pick-cfg-file="payloadPath">选择 Root APK / 载荷</button>
        ${provider === 'apatch' ? `<button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-porting-pick-cfg-file="kpToolsPath">选择 kptools</button>` : ''}
      </div>
      ${
        provider === 'apatch'
          ? `<input type="password" class="md3-input" style="width:100%; height:30px; margin-top:6px; font-size:12px;"
              data-porting-cfg-text="superKey" value="${esc(superKey)}" placeholder="APatch SuperKey（不会写入分享配方或明文日志）" />`
          : ''
      }
      ${bootPath ? `<div class="of-setting-sub md3-mono" style="margin-top:6px; word-break:break-all;">Boot：${esc(bootPath)}</div>` : ''}
      ${payloadPath ? `<div class="of-setting-sub md3-mono" style="margin-top:4px; word-break:break-all;">载荷：${esc(payloadPath)}</div>` : ''}
      ${kpToolsPath ? `<div class="of-setting-sub md3-mono" style="margin-top:4px; word-break:break-all;">kptools：${esc(kpToolsPath)}</div>` : ''}
    </div>`;
}

function renderCustomScriptPanel(card: PortingCard): string {
  const cfg = card.config || {};
  const command = String(cfg.command || '');
  const workDir = String(cfg.workDir || '');

  return `
    <div class="of-kanban-panel">
      <div class="of-kanban-panel-title">自定义脚本 / PowerShell 命令</div>
      <div class="of-alert-error" style="margin:6px 0; padding:8px 10px; font-size:11.5px;">
        脚本可以当前用户权限修改文件、访问网络及读取环境变量。每次执行前须确认，日志不记录脚本正文或输出。
      </div>
      <div style="display:flex; gap:6px; align-items:center; margin-top:6px;">
        <input type="text" class="md3-input" style="flex:1; height:30px; font-size:12px;" data-porting-cfg-text="workDir"
          placeholder="工作目录（留空默认目标工程目录）" value="${esc(workDir)}" />
        <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-porting-pick-cfg-dir="workDir">选目录</button>
      </div>
      <textarea class="md3-input md3-mono" style="width:100%; height:110px; padding:8px; margin-top:6px; font-size:12px;"
        data-porting-cfg-text="command" placeholder="输入要执行的 PowerShell 命令或批处理脚本…">${esc(command)}</textarea>
    </div>`;
}

function renderSuperOutputPanel(board: PortingBoard, card: PortingCard): string {
  const cfg = card.config || {};
  const superSourcePath = String(cfg.superSourcePath || '');
  const sparseMode = String(cfg.sparseMode || 'keep');
  const allowResize = cfg.allowResize !== false;
  const used = board.superUsedBytes ?? 0;
  const budget = board.superBudgetBytes ?? 0;

  return `
    <div class="of-kanban-panel">
      <div class="of-kanban-panel-title">Super 动态分区重组</div>
      <div class="of-setting-sub" style="margin-top:6px;">
        当前规划占用：<strong>${esc(formatBytes(used))}</strong>${budget > 0 ? ` / ${esc(formatBytes(budget))}` : ''}
      </div>
      <div style="display:flex; gap:6px; flex-wrap:wrap; margin-top:8px;">
        <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-porting-pick-cfg-file="superSourcePath">选择底包 super.img（留空自动查找）</button>
      </div>
      ${superSourcePath ? `<div class="of-setting-sub md3-mono" style="margin-top:4px; word-break:break-all;">源 super：${esc(superSourcePath)}</div>` : ''}
      <div style="display:flex; gap:8px; flex-wrap:wrap; align-items:center; margin-top:8px; font-size:12.5px;">
        <label>输出格式：
          <select class="md3-select" style="height:30px; font-size:12px;" data-porting-cfg-select="sparseMode">
            <option value="keep" ${sparseMode === 'keep' ? 'selected' : ''}>沿用目标底包</option>
            <option value="sparse" ${sparseMode === 'sparse' ? 'selected' : ''}>Android Sparse</option>
            <option value="raw" ${sparseMode === 'raw' ? 'selected' : ''}>Raw 镜像</option>
          </select>
        </label>
        <label style="display:inline-flex; align-items:center; gap:5px;">
          <input type="checkbox" data-porting-cfg-bool="allowResize" ${allowResize ? 'checked' : ''} /> 允许按替换分区重算大小
        </label>
      </div>
      <div class="of-setting-sub" style="margin-top:8px;">
        说明：若前置修改卡改动了已解包 ext4 / EROFS 工作树，将自动回打包为 <code>.img</code> 并替换底包 <code>super.img</code> 中对应逻辑分区；若供体新增了底包原布局中不存在的逻辑分区名（如 <code>my_product_a</code>），需在外部使用 <code>lpmake</code> 或通过「自定义脚本」卡片定义新分区槽位。
      </div>
    </div>`;
}

function renderAVBOutputPanel(app: OmniForgeApp, card: PortingCard): string {
  const cfg = card.config || {};
  const mode = String(cfg.mode || 'vbmeta');
  const flags = String(cfg.flags || 'keep');
  const sourcePath = String(cfg.sourcePath || '');
  const keySha256 = String(cfg.keySha256 || '');

  return `
    <div class="of-kanban-panel">
      <div class="of-kanban-panel-title">AVB 离线重签配置</div>
      <div style="display:flex; gap:6px; flex-wrap:wrap; margin-top:6px;">
        <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-porting-pick-cfg-file="sourcePath">选择 vbmeta.img（留空自动查找）</button>
      </div>
      ${sourcePath ? `<div class="of-setting-sub md3-mono" style="margin-top:4px; word-break:break-all;">源 vbmeta：${esc(sourcePath)}</div>` : ''}
      <div style="margin-top:6px;">
        <select class="md3-select" style="width:100%; height:30px; font-size:12px;" data-porting-avb-key-select>
          <option value="">自动使用密钥库首个密钥（共 ${app.storedAVBKeys.length} 个）</option>
          ${app.storedAVBKeys
            .map(
              (k) =>
                `<option value="${esc(k.sha256)}" ${k.sha256 === keySha256 ? 'selected' : ''}>${esc(k.path)} (${esc(k.sha256.slice(0, 12))}…)</option>`,
            )
            .join('')}
        </select>
      </div>
      <div style="display:flex; gap:8px; flex-wrap:wrap; margin-top:8px;">
        <select class="md3-select" style="flex:1; height:32px;" data-porting-cfg-select="mode">
          <option value="vbmeta" ${mode === 'vbmeta' ? 'selected' : ''}>独立 vbmeta 重签</option>
          <option value="footer" ${mode === 'footer' ? 'selected' : ''}>分区 Hash / Hashtree Footer</option>
          <option value="chain" ${mode === 'chain' ? 'selected' : ''}>链式公钥更新 (Chain)</option>
        </select>
        <select class="md3-select" style="flex:1; height:32px;" data-porting-cfg-select="flags">
          <option value="keep" ${flags === 'keep' ? 'selected' : ''}>保持原 Flags</option>
          <option value="0" ${flags === '0' ? 'selected' : ''}>Flags=0 (全部开启)</option>
          <option value="1" ${flags === '1' ? 'selected' : ''}>Flags=1 (禁用 verity)</option>
          <option value="2" ${flags === '2' ? 'selected' : ''}>Flags=2 (禁用 verification)</option>
          <option value="3" ${flags === '3' ? 'selected' : ''}>Flags=3 (同时禁用 verity+verification)</option>
        </select>
      </div>
    </div>`;
}

function renderExportPanel(_board: PortingBoard, card: PortingCard): string {
  const cfg = card.config || {};
  const outputDir = String(cfg.outputDir || '');
  const imagePaths = (Array.isArray(cfg.imagePaths) ? cfg.imagePaths : []) as string[];
  const labelMap: Record<string, string> = {
    output_export_fastboot: '导出线刷包（images/ + flash_all.bat/.sh）',
    output_export_recovery: '导出卡刷包（第三方 Recovery 可执行安装器 ZIP）',
    output_export_dsu: '导出 DSU 动态系统镜像包（DSU ZIP）',
    output_export_images: '导出单分区镜像目录（自动防覆盖重命名）',
  };
  const inactiveSlotSafe = Boolean(cfg.inactiveSlotSafe);
  const hintHtml =
    card.type === 'output_export_recovery'
      ? `<div class="of-alert-info" style="margin:6px 0 0; font-size:11.5px;">需通过 TWRP / OrangeFox 等第三方 Recovery 刷入（内置 shell update-binary 自动识别 A/B 槽位并逐分区 dd 写入），官方 Recovery 不支持。</div>`
      : card.type === 'output_export_fastboot'
        ? `<div class="of-setting-sub" style="margin-top:4px;">生成的 flash_all.bat / flash_all.sh 默认刷入当前活动槽位，支持传入 <code>a</code> / <code>b</code> / <code>all</code> 参数指定槽位（super 无槽位后缀）。解锁 BL、进入 <code>fastbootd</code> 执行刷机脚本、核对防回滚 (ARB) 与实机开机排障需由您在工具外手动完成。</div>
           <label style="display:flex; align-items:flex-start; gap:6px; margin-top:8px; font-size:12px; cursor:pointer;">
             <input type="checkbox" style="margin-top:2px;" data-porting-cfg-bool="inactiveSlotSafe" ${inactiveSlotSafe ? 'checked' : ''} />
             <span><strong>A/B 保底仅刷非活动槽位 + 自动生成回滚脚本</strong>（额外生成 <code>flash_inactive_slot.bat/.sh</code> 与 <code>rollback_original.bat/.sh</code>）</span>
           </label>`
        : '';

  return `
    <div class="of-kanban-panel">
      <div class="of-kanban-panel-title">${esc(labelMap[card.type] || '导出产物')}</div>
      ${hintHtml}
      <div style="display:flex; gap:6px; flex-wrap:wrap; margin-top:8px;">
        <button type="button" class="md3-btn md3-btn-filled md3-btn-sm" data-porting-add-export-img>+ 添加分区镜像</button>
        <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-porting-pick-cfg-dir="outputDir">选择输出目录</button>
      </div>
      <div class="of-setting-sub md3-mono" style="margin-top:6px; word-break:break-all;">
        输出目录：${esc(outputDir || '默认 OmniForge_Data/projects/porting-outputs')}
      </div>
      ${
        imagePaths.length > 0
          ? `<div class="of-kanban-ext-list">
              ${imagePaths
                .map(
                  (p, idx) => `
                <div class="of-kanban-ext-row">
                  <span class="md3-mono" style="flex:1; font-size:11.5px; word-break:break-all;">${esc(p)}</span>
                  <button type="button" class="md3-btn md3-btn-danger md3-btn-sm of-kanban-mini-btn" data-porting-rm-export-img="${idx}">移</button>
                </div>`,
                )
                .join('')}
            </div>`
          : `<div class="of-setting-sub" style="margin-top:6px;">留空时将自动汇总输入列已探测的分区 .img 文件。</div>`
      }
    </div>`;
}

export function bindModifyOrOutputPanelEvents(app: OmniForgeApp, root: HTMLElement): void {
  const patchCardCfg = (updater: (cfg: Record<string, unknown>, card: PortingCard) => void) => {
    const id = app.portingSelectedCardId;
    if (!id) return;
    app.mutateActivePortingBoard((b) => {
      const card = b.cards.find((c) => c.id === id);
      if (!card) return;
      card.config = { ...card.config };
      updater(card.config, card);
      if (card.enabled && card.status === 'unconfigured') card.status = 'configured';
    });
  };

  const patchCardCfgFor = (
    targetBoardId: string,
    targetCardId: string,
    updater: (cfg: Record<string, unknown>, card: PortingCard) => void,
  ): boolean => {
    if (!targetBoardId || !targetCardId) return false;
    if (app.portingActiveBoardId !== targetBoardId || app.portingSelectedCardId !== targetCardId) {
      return false;
    }
    app.mutateActivePortingBoard((b) => {
      if (b.id !== targetBoardId) return;
      const card = b.cards.find((c) => c.id === targetCardId);
      if (!card) return;
      card.config = { ...card.config };
      updater(card.config, card);
      if (card.enabled && card.status === 'unconfigured') card.status = 'configured';
    });
    return true;
  };

  root.querySelectorAll<HTMLSelectElement>('[data-porting-cfg-select]').forEach((sel) => {
    sel.addEventListener('change', () => {
      const key = sel.dataset.portingCfgSelect!;
      patchCardCfg((cfg) => {
        cfg[key] = sel.value;
      });
    });
  });

  root.querySelectorAll<HTMLInputElement>('[data-porting-cfg-bool]').forEach((chk) => {
    chk.addEventListener('change', () => {
      const key = chk.dataset.portingCfgBool!;
      patchCardCfg((cfg) => {
        cfg[key] = chk.checked;
      });
    });
  });

  root.querySelectorAll<HTMLInputElement | HTMLTextAreaElement>('[data-porting-cfg-text]').forEach((el) => {
    const syncText = (rerender: boolean) => {
      const key = el.dataset.portingCfgText!;
      const id = app.portingSelectedCardId;
      if (!id) return;
      const b = app.getActivePortingBoard();
      const card = b?.cards.find((c) => c.id === id);
      if (!b || !card) return;
      card.config = { ...card.config, [key]: el.value };
      if (card.enabled && card.status === 'unconfigured') card.status = 'configured';
      app.markPortingBoardDirty(b.id);
      app.schedulePortingAutoSave();
      if (rerender) app.render();
    };
    el.addEventListener('input', () => syncText(false));
    el.addEventListener('change', () => syncText(false));
  });

  root.querySelectorAll<HTMLTextAreaElement>('[data-porting-cfg-lines]').forEach((el) => {
    el.addEventListener('input', () => {
      const key = el.dataset.portingCfgLines!;
      const lines = el.value
        .split(/\r?\n/)
        .map((s) => s.trim())
        .filter(Boolean);
      const active = app.getActivePortingBoard();
      const card = active?.cards.find((c) => c.id === app.portingSelectedCardId);
      if (!active || !card) return;
      card.config = { ...(card.config || {}), [key]: lines };
      app.markPortingBoardDirty(active.id);
      app.schedulePortingAutoSave(active.id);
    });
  });

  root.querySelectorAll<HTMLButtonElement>('[data-porting-pick-cfg-dir]').forEach((btn) => {
    btn.addEventListener('click', async () => {
      const key = btn.dataset.portingPickCfgDir!;
      const targetBoardId = app.portingActiveBoardId;
      const targetCardId = app.portingSelectedCardId;
      const res = await Backend.pickDirectoryDialog('选择目录', app.state?.settings.paths.projectsDir || '');
      if (!res.ok || !res.data) return;
      patchCardCfgFor(targetBoardId, targetCardId, (cfg) => {
        cfg[key] = res.data;
      });
    });
  });

  root.querySelectorAll<HTMLButtonElement>('[data-porting-pick-cfg-file]').forEach((btn) => {
    btn.addEventListener('click', async () => {
      const key = btn.dataset.portingPickCfgFile!;
      const targetBoardId = app.portingActiveBoardId;
      const targetCardId = app.portingSelectedCardId;
      const res = await Backend.pickPortingInputFile('external');
      if (!res.ok || !res.data) return;
      patchCardCfgFor(targetBoardId, targetCardId, (cfg) => {
        cfg[key] = res.data;
      });
    });
  });

  // File patch rules
  root.querySelectorAll<HTMLButtonElement>('[data-porting-add-patch]').forEach((btn) => {
    btn.addEventListener('click', () => {
      const op = btn.dataset.portingAddPatch as PortingFilePatchRule['op'];
      patchCardCfg((cfg, card) => {
        const rules = (Array.isArray(cfg.rules) ? [...cfg.rules] : []) as PortingFilePatchRule[];
        rules.push({ op, targetRel: '' });
        cfg.rules = rules;
        card.subtitle = `${rules.length} 条文件补丁规则`;
      });
    });
  });

  root.querySelector('[data-porting-insert-aon-tpl]')?.addEventListener('click', () => {
    patchCardCfg((cfg, card) => {
      const rules = (Array.isArray(cfg.rules) ? [...cfg.rules] : []) as PortingFilePatchRule[];
      const tpl: PortingFilePatchRule[] = [
        { op: 'copy_from_donor', targetRel: 'system_ext/priv-app/FeatureService/FeatureService.apk' },
        { op: 'copy_from_donor', targetRel: 'vendor/bin/hw/vendor.feature-service' },
        { op: 'copy_from_donor', targetRel: 'vendor/lib64/libfeature_hal.so' },
        { op: 'copy_from_donor', targetRel: 'vendor/etc/init/vendor.feature-service.rc' },
        { op: 'copy_from_donor', targetRel: 'vendor/etc/vintf/manifest/vendor.feature.xml' },
        { op: 'copy_from_donor', targetRel: 'odm/etc/permissions/feature_permissions.xml' },
      ];
      rules.push(...tpl);
      cfg.rules = rules;
      card.subtitle = `${rules.length} 条文件补丁规则（含单功能移植套路）`;
    });
    app.showNotice('已插入单功能移植模板（APK + HAL 服务 + .so + init.rc + VINTF + 权限 XML），请按实际路径修改。');
  });

  root.querySelector<HTMLButtonElement>('[data-porting-search-worktree]')?.addEventListener('click', async (ev) => {
    const fileName = (ev.currentTarget as HTMLButtonElement).dataset.portingSearchWorktree || '';
    const active = app.getActivePortingBoard();
    const card = active?.cards.find((c) => c.id === app.portingSelectedCardId);
    if (!active || !card || !fileName) return;
    const resolved = resolveBoardInputPaths(active);
    const workRoot = String(card.config?.targetRoot || resolved.baseUnpacked || resolved.donorUnpacked || '');
    if (!workRoot) {
      app.showError({ code: 'OF-1001', userMessage: '请先在输入列指定已解包工作树目录后再搜索同名文件。' });
      return;
    }
    const res = await Backend.searchPortingWorkTreeFiles(workRoot, fileName);
    if (res.error) return app.showError(res.error);
    const hits = res.data ?? [];
    if (hits.length === 0) {
      app.showNotice(`在 ${workRoot} 中未找到同名文件 ${fileName}（请确认工作树目录或手动填写路径）。`);
      return;
    }
    patchCardCfg((cfg) => {
      const rules = [...((Array.isArray(cfg.rules) ? cfg.rules : []) as PortingFilePatchRule[])];
      if (rules.length > 0) {
        rules[0] = { ...rules[0], targetRel: hits[0] };
      } else {
        rules.push({ op: 'delete_file', targetRel: hits[0] });
      }
      cfg.rules = rules;
    });
    app.showNotice(`在工作树中找到 ${hits.length} 处 ${fileName}，已填入首条：${hits[0]}`);
  });

  root.querySelector('[data-selinux-verify-secilc]')?.addEventListener('click', async () => {
    const active = app.getActivePortingBoard();
    const card = active?.cards.find((c) => c.id === app.portingSelectedCardId);
    if (!active || !card) return;
    const resolved = resolveBoardInputPaths(active);
    const workRoot = String(card.config?.targetRoot || resolved.baseUnpacked || resolved.donorUnpacked || '');
    const relPath = String(card.config?.targetPolicyRelPath || 'etc/selinux/plat_sepolicy.cil');
    const res = await Backend.verifySELinuxPolicyWithSecilc(workRoot, relPath);
    if (res.error) return app.showError(res.error);
    if (res.data) {
      if (res.data.verified) {
        app.showNotice(res.data.message);
      } else {
        app.showError({ code: res.data.toolFound ? 'OF-5002' : 'OF-5001', userMessage: res.data.message });
      }
    }
  });

  root.querySelectorAll<HTMLButtonElement>('[data-porting-patch-remove]').forEach((btn) => {
    btn.addEventListener('click', () => {
      const idx = Number(btn.dataset.portingPatchRemove);
      patchCardCfg((cfg, card) => {
        const rules = ((Array.isArray(cfg.rules) ? cfg.rules : []) as PortingFilePatchRule[]).filter(
          (_, i) => i !== idx,
        );
        cfg.rules = rules;
        card.subtitle = rules.length ? `${rules.length} 条文件补丁规则` : '';
      });
    });
  });

  root.querySelectorAll<HTMLInputElement>('[data-porting-patch-field]').forEach((inp) => {
    inp.addEventListener('input', () => {
      const field = inp.dataset.portingPatchField as keyof PortingFilePatchRule;
      const idx = Number(inp.dataset.portingPatchIdx);
      const active = app.getActivePortingBoard();
      const card = active?.cards.find((c) => c.id === app.portingSelectedCardId);
      if (!active || !card) return;
      const rules = [...((Array.isArray(card.config?.rules) ? card.config.rules : []) as PortingFilePatchRule[])];
      if (rules[idx]) rules[idx] = { ...rules[idx], [field]: inp.value };
      card.config = { ...(card.config || {}), rules };
      app.markPortingBoardDirty(active.id);
      app.schedulePortingAutoSave(active.id);
    });
  });

  root.querySelectorAll<HTMLButtonElement>('[data-porting-patch-pick]').forEach((btn) => {
    btn.addEventListener('click', async () => {
      const idx = Number(btn.dataset.portingPatchPick);
      const targetBoardId = app.portingActiveBoardId;
      const targetCardId = app.portingSelectedCardId;
      const picked = await Backend.pickPortingInputFile('external');
      if (!picked.ok || !picked.data) return;
      patchCardCfgFor(targetBoardId, targetCardId, (cfg) => {
        const rules = [...((Array.isArray(cfg.rules) ? cfg.rules : []) as PortingFilePatchRule[])];
        if (rules[idx]) rules[idx] = { ...rules[idx], sourcePath: picked.data };
        cfg.rules = rules;
      });
    });
  });

  root.querySelectorAll<HTMLButtonElement>('[data-porting-rollback-file]').forEach((btn) => {
    btn.addEventListener('click', async () => {
      const active = app.getActivePortingBoard();
      const target = btn.dataset.portingRollbackFile;
      const snapId = btn.dataset.portingRollbackSnap;
      if (!active || !target || !snapId) return;
      await app.busyOps.run('porting:rollback-file', async () => {
        const res = await Backend.rollbackPortingSingleFile(active.id, snapId, target);
        if (!res.ok) {
          if (res.error) app.showError(res.error);
          return;
        }
        app.showNotice(`已回滚文件：${target}`);
      });
    });
  });

  // Scan fstab
  root.querySelector('[data-porting-scan-fstab]')?.addEventListener('click', async () => {
    const active = app.getActivePortingBoard();
    const card = active?.cards.find((c) => c.id === app.portingSelectedCardId);
    if (!active || !card) return;
    const targetBoardId = active.id;
    const targetCardId = card.id;
    const resolved = resolveBoardInputPaths(active);
    const rootDir = String(card.config.rootDir || resolved.baseUnpacked || resolved.donorUnpacked || '');
    if (!rootDir) {
      app.showError({ code: 'OF-1005', userMessage: '请先指定要扫描 fstab 的已解包目录。' });
      return;
    }
    const res = await Backend.scanPortingFstab(rootDir);
    if (app.portingActiveBoardId !== targetBoardId || app.portingSelectedCardId !== targetCardId) {
      return;
    }
    if (!res.ok || !res.data) {
      if (res.error) app.showError(res.error);
      return;
    }
    patchCardCfgFor(targetBoardId, targetCardId, (cfg, target) => {
      cfg.rootDir = rootDir;
      cfg.scannedFiles = res.data;
      if (!cfg.relPath && res.data[0]) cfg.relPath = res.data[0].relPath;
      target.subtitle = `扫描到 ${res.data.length} 个 fstab 文件`;
    });
  });

  // Scan VINTF
  root.querySelector('[data-porting-scan-vintf]')?.addEventListener('click', async () => {
    const active = app.getActivePortingBoard();
    const card = active?.cards.find((c) => c.id === app.portingSelectedCardId);
    if (!active || !card) return;
    const targetBoardId = active.id;
    const targetCardId = card.id;
    const resolved = resolveBoardInputPaths(active);
    const res = await Backend.scanPortingVintf(resolved.donorUnpacked, resolved.baseUnpacked);
    if (app.portingActiveBoardId !== targetBoardId || app.portingSelectedCardId !== targetCardId) {
      return;
    }
    if (!res.ok || !res.data) {
      if (res.error) app.showError(res.error);
      return;
    }
    patchCardCfgFor(targetBoardId, targetCardId, (cfg, target) => {
      cfg.report = res.data;
      target.subtitle = `${res.data.items.length} 项 HAL 差异`;
    });
  });

  root.querySelector<HTMLSelectElement>('[data-porting-avb-key-select]')?.addEventListener('change', (ev) => {
    const sha = (ev.currentTarget as HTMLSelectElement).value;
    const found = app.storedAVBKeys.find((k) => k.sha256 === sha);
    patchCardCfg((cfg) => {
      cfg.keySha256 = found?.sha256 || '';
      cfg.keyPath = found?.path || '';
    });
  });

  // Export image list
  root.querySelector('[data-porting-add-export-img]')?.addEventListener('click', async () => {
    const targetBoardId = app.portingActiveBoardId;
    const targetCardId = app.portingSelectedCardId;
    const res = await Backend.pickPortingInputFile('gsi');
    if (!res.ok || !res.data) return;
    patchCardCfgFor(targetBoardId, targetCardId, (cfg, target) => {
      const imgs = (Array.isArray(cfg.imagePaths) ? [...cfg.imagePaths] : []) as string[];
      if (!imgs.includes(res.data)) imgs.push(res.data);
      cfg.imagePaths = imgs;
      target.subtitle = `已选 ${imgs.length} 个导出镜像`;
    });
  });

  root.querySelectorAll<HTMLButtonElement>('[data-porting-rm-export-img]').forEach((btn) => {
    btn.addEventListener('click', () => {
      const idx = Number(btn.dataset.portingRmExportImg);
      patchCardCfg((cfg, target) => {
        const imgs = ((Array.isArray(cfg.imagePaths) ? cfg.imagePaths : []) as string[]).filter((_, i) => i !== idx);
        cfg.imagePaths = imgs;
        target.subtitle = imgs.length ? `已选 ${imgs.length} 个导出镜像` : '';
      });
    });
  });

  // SELinux avc: denied log parser -> selective checkboxes -> diff preview -> snapshot apply/rollback
  root.querySelector<HTMLTextAreaElement>('[data-selinux-log-input]')?.addEventListener('input', (ev) => {
    app.selinuxRawLogDraft = (ev.currentTarget as HTMLTextAreaElement).value;
  });

  const applyParsedSELinuxExtract = (
    targetBoardId: string,
    targetCardId: string,
    ext: {
      totalDenials: number;
      uniqueRules: number;
      cameraCount: number;
      perfCount: number;
      generalCount: number;
      rules: SELinuxAllowRule[];
    },
  ) => {
    app.selinuxDiffPreview = null;
    // IMPORTANT: never auto-check rules by default! User explicitly selects each rule.
    patchCardCfgFor(targetBoardId, targetCardId, (cfg, target) => {
      cfg.avcRules = ext.rules;
      cfg.avcSelectedIds = [];
      if (!cfg.targetPolicyRelPath) cfg.targetPolicyRelPath = 'etc/selinux/plat_sepolicy.cil';
      target.subtitle = `${ext.uniqueRules} 条候选（相机 ${ext.cameraCount} / 性能 ${ext.perfCount}）· 已选 0`;
    });
    app.showNotice(
      `解析完成：${ext.totalDenials} 条 denied → ${ext.uniqueRules} 条去重规则（默认均未勾选，请逐条核对）`,
    );
  };

  root.querySelector('[data-selinux-import-file]')?.addEventListener('click', async () => {
    const active = app.getActivePortingBoard();
    const card = active?.cards.find((c) => c.id === app.portingSelectedCardId);
    if (!active || !card) return;
    const res = await Backend.pickAndParseSELinuxDeniedLogFile();
    if (res.error) return app.showError(res.error);
    if (!res.data?.filePath) return;
    if (!res.data.extract.uniqueRules) {
      return app.showNotice('所选日志文件中未发现可解析的 avc: denied 行。');
    }
    applyParsedSELinuxExtract(active.id, card.id, res.data.extract);
  });

  root.querySelector('[data-selinux-parse-text]')?.addEventListener('click', async () => {
    const active = app.getActivePortingBoard();
    const card = active?.cards.find((c) => c.id === app.portingSelectedCardId);
    if (!active || !card) return;
    const res = await Backend.parseSELinuxDeniedLogText(app.selinuxRawLogDraft);
    if (res.error) return app.showError(res.error);
    if (!res.data) return;
    applyParsedSELinuxExtract(active.id, card.id, res.data);
  });

  root.querySelector('[data-selinux-from-adb]')?.addEventListener('click', async () => {
    const active = app.getActivePortingBoard();
    const card = active?.cards.find((c) => c.id === app.portingSelectedCardId);
    if (!active || !card) return;
    const res = await Backend.extractSELinuxRulesFromDeviceLogs();
    if (res.error) return app.showError(res.error);
    if (!res.data) return;
    applyParsedSELinuxExtract(active.id, card.id, res.data);
  });

  root.querySelector('[data-selinux-clear-rules]')?.addEventListener('click', () => {
    app.selinuxDiffPreview = null;
    patchCardCfg((cfg, target) => {
      cfg.avcRules = [];
      cfg.avcSelectedIds = [];
      target.subtitle = '';
    });
  });

  root.querySelectorAll<HTMLInputElement>('[data-selinux-rule-id]').forEach((cb) => {
    cb.addEventListener('change', () => {
      const rid = cb.dataset.selinuxRuleId!;
      app.selinuxDiffPreview = null;
      patchCardCfg((cfg, target) => {
        const set = new Set<string>(Array.isArray(cfg.avcSelectedIds) ? cfg.avcSelectedIds.map(String) : []);
        if (cb.checked) set.add(rid);
        else set.delete(rid);
        cfg.avcSelectedIds = Array.from(set);
        const total = Array.isArray(cfg.avcRules) ? cfg.avcRules.length : 0;
        target.subtitle = `${total} 条候选 · 已选 ${set.size}`;
      });
    });
  });

  root.querySelectorAll<HTMLButtonElement>('[data-selinux-group-select]').forEach((btn) => {
    btn.addEventListener('click', () => {
      const gid = btn.dataset.selinuxGroupSelect!;
      app.selinuxDiffPreview = null;
      patchCardCfg((cfg, target) => {
        const rules = (Array.isArray(cfg.avcRules) ? cfg.avcRules : []) as SELinuxAllowRule[];
        const set = new Set<string>(Array.isArray(cfg.avcSelectedIds) ? cfg.avcSelectedIds.map(String) : []);
        for (const r of rules) {
          const cat = r.category === 'camera_hal' || r.category === 'perf_hal' ? r.category : 'general';
          if (cat === gid) set.add(r.id);
        }
        cfg.avcSelectedIds = Array.from(set);
        target.subtitle = `${rules.length} 条候选 · 已选 ${set.size}`;
      });
    });
  });

  root.querySelectorAll<HTMLButtonElement>('[data-selinux-group-clear]').forEach((btn) => {
    btn.addEventListener('click', () => {
      const gid = btn.dataset.selinuxGroupClear!;
      app.selinuxDiffPreview = null;
      patchCardCfg((cfg, target) => {
        const rules = (Array.isArray(cfg.avcRules) ? cfg.avcRules : []) as SELinuxAllowRule[];
        const set = new Set<string>(Array.isArray(cfg.avcSelectedIds) ? cfg.avcSelectedIds.map(String) : []);
        for (const r of rules) {
          const cat = r.category === 'camera_hal' || r.category === 'perf_hal' ? r.category : 'general';
          if (cat === gid) set.delete(r.id);
        }
        cfg.avcSelectedIds = Array.from(set);
        target.subtitle = `${rules.length} 条候选 · 已选 ${set.size}`;
      });
    });
  });

  root.querySelector('[data-selinux-scan-files]')?.addEventListener('click', async () => {
    const active = app.getActivePortingBoard();
    const card = active?.cards.find((c) => c.id === app.portingSelectedCardId);
    if (!active || !card) return;
    const resolved = resolveBoardInputPaths(active);
    const wt = String(card.config.targetRoot || resolved.baseUnpacked || resolved.donorUnpacked || '');
    if (!wt) return app.showNotice('请先选择目标工作树目录。');
    const res = await Backend.discoverSELinuxPolicyFiles(wt);
    if (res.error) return app.showError(res.error);
    app.selinuxDiscoveredFiles = res.data ?? [];
    if (!app.selinuxDiscoveredFiles.length) app.showNotice('未在常见路径发现现成 .cil 文件，可手动填写目标相对路径。');
    app.render();
  });

  root.querySelectorAll<HTMLButtonElement>('[data-selinux-use-file]').forEach((btn) => {
    btn.addEventListener('click', () => {
      const rel = btn.dataset.selinuxUseFile!;
      app.selinuxDiffPreview = null;
      patchCardCfg((cfg) => {
        cfg.targetPolicyRelPath = rel;
      });
    });
  });

  const buildSELinuxReq = () => {
    const active = app.getActivePortingBoard();
    const card = active?.cards.find((c) => c.id === app.portingSelectedCardId);
    if (!active || !card) return null;
    const resolved = resolveBoardInputPaths(active);
    const wt = String(card.config.targetRoot || resolved.baseUnpacked || resolved.donorUnpacked || '');
    const targetRel = String(card.config.targetPolicyRelPath || 'etc/selinux/plat_sepolicy.cil');
    const rules = (Array.isArray(card.config.avcRules) ? card.config.avcRules : []) as SELinuxAllowRule[];
    const selectedIds = Array.isArray(card.config.avcSelectedIds) ? card.config.avcSelectedIds.map(String) : [];
    return {
      boardId: active.id,
      cardId: card.id,
      workTreeRoot: wt,
      targetRelPath: targetRel,
      rules,
      selectedIds,
    };
  };

  root.querySelector('[data-selinux-preview-diff]')?.addEventListener('click', async () => {
    const req = buildSELinuxReq();
    if (!req) return;
    const res = await Backend.previewSELinuxPolicyPatch(req);
    if (res.error) return app.showError(res.error);
    app.selinuxDiffPreview = res.data ?? null;
    app.render();
  });

  root.querySelector('[data-selinux-apply-patch]')?.addEventListener('click', async () => {
    const req = buildSELinuxReq();
    if (!req) return;
    await app.busyOps.run('selinux:apply', async () => {
      if (req.workTreeRoot) {
        patchCardCfg((cfg) => {
          if (!cfg.targetRoot) cfg.targetRoot = req.workTreeRoot;
        });
      }
      if (!(await app.ensureActivePortingBoardSaved('写入 SELinux 策略补丁'))) return;
      const res = await Backend.applySELinuxPolicyPatch(req);
      if (res.error) return app.showError(res.error);
      app.selinuxLastApply = res.data ?? null;
      app.selinuxDiffPreview = null;
      if (res.data) {
        patchCardCfg((_cfg, target) => {
          target.snapshotId = res.data!.snapshotId;
        });
        app.showNotice(
          `已写入 ${res.data.addedCount} 条 SELinux 规则（已创建快照 ${res.data.snapshotId}，支持随时回滚）`,
        );
      }
      app.render();
    });
  });

  root.querySelector<HTMLButtonElement>('[data-selinux-rollback-snap]')?.addEventListener('click', async (ev) => {
    const btn = ev.currentTarget as HTMLButtonElement;
    const snapId = btn.dataset.selinuxRollbackSnap || '';
    const boardId = btn.dataset.selinuxRollbackBoard || '';
    if (!snapId || !boardId) return;
    await app.busyOps.run('porting:rollback', async () => {
      const res = await Backend.rollbackPortingSnapshot(boardId, snapId);
      if (res.error) return app.showError(res.error);
      app.selinuxLastApply = null;
      app.showNotice(`已通过快照 ${snapId} 回滚 SELinux 策略修改`);
      app.render();
    });
  });
}
