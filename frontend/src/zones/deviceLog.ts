import { Backend } from '../bridge/backend';
import type { OmniForgeApp } from '../main';
import type { ADBDeviceInfo, DevicePackageAuditItem, LogDictEntry, UniversalModuleResult } from '../types/models';
import { esc } from '../ui/format';
import { bindSELinuxEnforcingEvents, renderSELinuxEnforcingCard } from './proPanels';

function adbSafetyBadge(safety: string): { cls: string; label: string } {
  switch (safety) {
    case 'recommended':
      return { cls: 'of-safety-recommended', label: '推荐精简' };
    case 'advanced':
      return { cls: 'of-safety-advanced', label: '进阶精简' };
    case 'expert':
      return { cls: 'of-safety-expert', label: '专家项' };
    case 'unsafe':
      return { cls: 'of-safety-unsafe', label: '高危核心' };
    default:
      return { cls: 'of-risk-unknown', label: '未收录' };
  }
}

function filterAuditItems(
  items: DevicePackageAuditItem[],
  safetyFilter: string,
  keyword: string,
  systemOnly: boolean,
): DevicePackageAuditItem[] {
  const kw = keyword.trim().toLowerCase();
  return items.filter((it) => {
    if (systemOnly && !it.isSystem) return false;
    if (safetyFilter !== 'all' && it.removalSafety !== safetyFilter) return false;
    if (!kw) return true;
    return (
      it.packageName.toLowerCase().includes(kw) ||
      (it.displayName ?? '').toLowerCase().includes(kw) ||
      (it.ecosystem ?? '').toLowerCase().includes(kw) ||
      (it.descriptionZh ?? '').toLowerCase().includes(kw) ||
      (it.apkPath ?? '').toLowerCase().includes(kw)
    );
  });
}

function renderADBPackageAuditRowsHtml(
  items: DevicePackageAuditItem[],
  safetyFilter: string,
  keyword: string,
  systemOnly: boolean,
  selectedPaths: Set<string>,
): string {
  const visible = filterAuditItems(items, safetyFilter, keyword, systemOnly);
  const shown = visible.slice(0, 200);
  const body = shown.length
    ? shown
        .map((item) => {
          const badge = adbSafetyBadge(item.removalSafety);
          const repPath = item.suggestedReplacePath || '';
          const canSelect = Boolean(repPath && item.removalSafety !== 'unsafe');
          return `
                      <tr>
                        <td>
                          ${
                            canSelect
                              ? `<input type="checkbox" data-adb-pkg-pick="${esc(repPath)}" ${selectedPaths.has(repPath) ? 'checked' : ''} />`
                              : '<span class="of-setting-sub" title="高危或非系统分区应用不支持 REPLACE">—</span>'
                          }
                        </td>
                        <td>
                          <div style="display:flex; align-items:center; flex-wrap:wrap; gap:6px;">
                            <strong>${esc(item.displayName || item.packageName)}</strong>
                            ${item.ecosystem ? `<span class="of-eco-badge">${esc(item.ecosystem)}</span>` : ''}
                            ${!item.isSystem ? '<span class="of-badge of-badge-global">第三方</span>' : ''}
                          </div>
                          <div class="of-setting-sub md3-mono" style="font-size:11.5px;">${esc(item.packageName)}</div>
                        </td>
                        <td><span class="of-risk-pill ${badge.cls}">${badge.label}</span></td>
                        <td>
                          ${item.descriptionZh ? `<div style="font-size:12px;">${esc(item.descriptionZh)}</div>` : '<div class="of-setting-sub">百科未收录，请谨慎核对</div>'}
                          ${item.impactWarningZh ? `<div style="font-size:11.5px; color:var(--of-danger); margin-top:2px;">⚠ ${esc(item.impactWarningZh)}</div>` : ''}
                          ${item.dependencies?.length ? `<div style="margin-top:2px;">${item.dependencies.map((d) => `<span class="of-dep-tag">依赖: ${esc(d)}</span>`).join('')}</div>` : ''}
                          <div class="of-setting-sub md3-mono of-prop-path" style="font-size:10.5px; margin-top:2px;">${esc(repPath || item.apkPath)}</div>
                        </td>
                      </tr>`;
        })
        .join('')
    : '<tr><td colspan="4" class="of-setting-sub" style="text-align:center; padding:14px;">当前筛选条件下无匹配应用。</td></tr>';
  const tail =
    visible.length > shown.length
      ? `<tr><td colspan="4" class="of-setting-sub" style="text-align:center;">已展示前 ${shown.length} 项（共 ${visible.length} 项），请输入关键词进一步过滤。</td></tr>`
      : '';
  return body + tail;
}

function renderADBPackageAuditCard(app: OmniForgeApp): string {
  const report = app.adbPkgAuditReport;
  const safetyFilter = app.adbPkgSafetyFilter || 'recommended';
  const systemOnly = app.adbPkgSystemOnly !== false;
  const selectedPaths = app.adbPkgSelectedPaths ?? new Set<string>();
  const lastMod = (app.state?.tasks ?? []).find((t) => t.kind === 'sysmodule_build' && t.status === 'succeeded')
    ?.resultData as UniversalModuleResult | undefined;
  const presets = app.debloatPresets ?? [];
  const selectedPresetId =
    app.selectedDebloatPresetId && presets.some((p) => p.id === app.selectedDebloatPresetId)
      ? app.selectedDebloatPresetId
      : (presets[0]?.id ?? '');

  return `
    <div class="md3-card" id="mod-adb-app-audit" style="margin-top:12px;">
      <div class="md3-card-header">
        <div>
          <h3 class="md3-card-title">ADB 只读应用审计</h3>
          <p class="md3-card-desc">只读 pm list · UAD-ng 百科 · 无损模块导出</p>
        </div>
        <div class="of-super-controls">
          <span class="of-risk-pill of-risk-low">严格只读</span>
          <button type="button" class="md3-btn md3-btn-filled md3-btn-sm" data-action="dev-pkg-audit" ${app.devSelectedSerial && !app.adbPkgAuditLoading ? '' : 'disabled'}>
            ${app.adbPkgAuditLoading ? '正在读取…' : '读取已安装应用'}
          </button>
        </div>
      </div>

      ${
        report
          ? `
        <div class="of-kpi-strip" style="margin-bottom:12px;">
          <div class="of-kpi-card">
            <span class="of-kpi-label">已安装总计</span>
            <span class="of-kpi-value" style="font-size:17px;">${report.totalCount}</span>
            <span class="of-kpi-sub">系统 ${report.systemCount} · 第三方 ${report.userCount}</span>
          </div>
          <div class="of-kpi-card">
            <span class="of-kpi-label">UAD-ng 百科命中</span>
            <span class="of-kpi-value" style="font-size:17px;">${report.knownCount}</span>
            <span class="of-kpi-sub">未收录 ${report.unknownCount} 项</span>
          </div>
          <div class="of-kpi-card">
            <span class="of-kpi-label">推荐 / 进阶精简</span>
            <span class="of-kpi-value" style="font-size:17px; color:var(--of-ok);">${report.recommendedCount} / ${report.advancedCount}</span>
            <span class="of-kpi-sub">可安全打包无损精简模块</span>
          </div>
          <div class="of-kpi-card">
            <span class="of-kpi-label">高危核心保护</span>
            <span class="of-kpi-value" style="font-size:17px; color:var(--of-danger);">${report.unsafeCount}</span>
            <span class="of-kpi-sub">专家项 ${report.expertCount}</span>
          </div>
        </div>

        <div class="of-bento-split of-bento-split-68">
          <div>
            <div class="md3-card-filled" style="padding:10px 12px; margin-bottom:10px; display:flex; justify-content:space-between; align-items:center; flex-wrap:wrap; gap:8px;">
              <div class="of-super-controls">
                <button type="button" class="md3-btn ${safetyFilter === 'recommended' ? 'md3-btn-filled' : 'md3-btn-outlined'} md3-btn-sm" data-adb-pkg-filter="recommended">推荐精简 (${report.recommendedCount})</button>
                <button type="button" class="md3-btn ${safetyFilter === 'advanced' ? 'md3-btn-filled' : 'md3-btn-outlined'} md3-btn-sm" data-adb-pkg-filter="advanced">进阶 (${report.advancedCount})</button>
                <button type="button" class="md3-btn ${safetyFilter === 'expert' ? 'md3-btn-filled' : 'md3-btn-outlined'} md3-btn-sm" data-adb-pkg-filter="expert">专家 (${report.expertCount})</button>
                <button type="button" class="md3-btn ${safetyFilter === 'unsafe' ? 'md3-btn-filled' : 'md3-btn-outlined'} md3-btn-sm" data-adb-pkg-filter="unsafe">高危核心 (${report.unsafeCount})</button>
                <button type="button" class="md3-btn ${safetyFilter === 'all' ? 'md3-btn-filled' : 'md3-btn-outlined'} md3-btn-sm" data-adb-pkg-filter="all">全部 (${report.totalCount})</button>
              </div>
              <div class="of-super-controls">
                <input type="search" class="md3-input" style="min-width:min(100%, 190px); max-width:100%; height:30px;" data-adb-pkg-kw placeholder="搜索包名 / 中文名 / 生态…" value="${esc(app.adbPkgKeyword || '')}" />
                <label style="display:flex; align-items:center; gap:5px; font-size:12px; cursor:pointer;">
                  <input type="checkbox" data-adb-pkg-sysonly ${systemOnly ? 'checked' : ''} /> 仅看系统应用
                </label>
              </div>
            </div>

            <div class="of-super-partitions" style="max-height:420px; margin:0;">
              <table class="of-table">
                <thead><tr><th style="width:36px;">选</th><th>应用与包名</th><th>安全级别</th><th>百科说明与挂载路径</th></tr></thead>
                <tbody data-role="adb-pkg-tbody">
                  ${renderADBPackageAuditRowsHtml(report.items ?? [], safetyFilter, app.adbPkgKeyword || '', systemOnly, selectedPaths)}
                </tbody>
              </table>
            </div>
          </div>

          <div class="of-bento-sticky">
            <div class="md3-card-filled">
              <div style="display:flex; justify-content:space-between; align-items:center; gap:6px; margin-bottom:8px;">
                <span style="font-weight:700; font-size:13.5px;">自定义精简方案</span>
                <span class="of-setting-sub" style="font-size:11px;">${presets.length} 个</span>
              </div>
              <div class="of-super-controls" style="margin-bottom:8px;">
                <select class="md3-input" style="flex:1; min-width:110px; height:32px;" data-adb-preset-select>
                  <option value="">${presets.length ? '选择方案…' : '暂无已存方案'}</option>
                  ${presets
                    .map((p) => {
                      const cnt = Math.max(
                        p.packages?.length ?? 0,
                        p.relPaths?.length ?? 0,
                        p.replacePaths?.length ?? 0,
                      );
                      return `<option value="${esc(p.id)}" ${p.id === selectedPresetId ? 'selected' : ''}>${esc(p.name)} (${cnt})</option>`;
                    })
                    .join('')}
                </select>
                <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-action="adb-apply-preset" ${selectedPresetId ? '' : 'disabled'}>套用</button>
                <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="adb-import-preset">导入</button>
              </div>
              <div class="of-super-controls">
                <input type="text" class="md3-input" style="flex:1; min-width:100px; height:32px;" data-adb-preset-name placeholder="新方案名称…" value="${esc(app.debloatPresetNameDraft ?? '')}" />
                <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-action="adb-save-preset" ${selectedPaths.size > 0 ? '' : 'disabled'}>存为方案</button>
              </div>
            </div>

            <div class="md3-card-filled">
              <div style="font-weight:700; font-size:14px; margin-bottom:8px;">生成模块 ZIP</div>
              <div class="of-super-controls" style="margin-bottom:10px;">
                <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-action="adb-pkg-select-recommended">勾选推荐项</button>
                ${selectedPaths.size > 0 ? '<button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="adb-pkg-clear">清空</button>' : ''}
              </div>
              <label class="of-param-field" style="margin-bottom:10px;">
                <strong>模块名称</strong>
                <input type="text" class="md3-input" data-adb-pkg-modname placeholder="OmniForge 精简模块" value="${esc(app.adbPkgModuleName || '')}" />
              </label>
              <button type="button" class="md3-btn md3-btn-filled" style="width:100%;" data-action="adb-pkg-build-module" ${selectedPaths.size > 0 ? '' : 'disabled'}>
                生成模块 ZIP（${selectedPaths.size} 项）
              </button>
              ${
                lastMod
                  ? `
                <div style="margin-top:10px; padding-top:10px; border-top:1px solid rgba(var(--md-sys-rgb-on-surface),0.08); font-size:12px;">
                  <div><strong>最近产物：</strong><code>${esc(lastMod.moduleId)}</code></div>
                  <div class="of-setting-sub md3-mono of-prop-path" style="margin:3px 0 6px;">${esc(lastMod.zipPath)}</div>
                  <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-result-dir="${esc(lastMod.outputDir)}">打开目录</button>
                </div>
              `
                  : ''
              }
            </div>
          </div>
        </div>
      `
          : '<p class="of-setting-sub" style="margin:0;">选择在线设备后点击「读取已安装应用」。</p>'
      }
    </div>`;
}

function kvRow(label: string, val?: string | number | null): string {
  const s = val === undefined || val === null || val === '' ? '未读到' : String(val);
  return `<tr><td style="width:140px; color:var(--md-sys-color-on-surface-variant);">${esc(label)}</td><td class="of-prop-path md3-mono">${esc(s)}</td></tr>`;
}

function renderFilteredPropsTableBody(info: ADBDeviceInfo, filter: string): string {
  const all = info.allProps ?? [];
  const q = filter.trim().toLowerCase();
  const matched = q ? all.filter((p) => p.key.toLowerCase().includes(q) || p.value.toLowerCase().includes(q)) : all;
  if (!matched.length) {
    return `<tr><td colspan="2" class="of-setting-sub">无匹配属性（共 ${all.length} 项）</td></tr>`;
  }
  const shown = matched.slice(0, 300);
  return (
    shown
      .map(
        (p) =>
          `<tr><td class="md3-mono" style="width:44%;">${esc(p.key)}</td><td class="md3-mono of-prop-path">${esc(p.value)}</td></tr>`,
      )
      .join('') +
    (matched.length > shown.length
      ? `<tr><td colspan="2" class="of-setting-sub">匹配 ${matched.length} 项，当前展示前 ${shown.length} 项；请输入更精确关键词或导出完整 JSON 查看全部。</td></tr>`
      : '')
  );
}

function renderDeviceOverviewPanel(app: OmniForgeApp, info: ADBDeviceInfo): string {
  const parts = info.partitions ?? [];
  const propsCount = info.allPropsCount ?? info.allProps?.length ?? 0;
  return `
    <div style="margin-top:12px; display:flex; flex-direction:column; gap:12px;">
      <div style="display:flex; align-items:center; justify-content:space-between; flex-wrap:wrap; gap:8px;">
        <div>
          <strong style="font-size:15px;">安卓设备全景概览 · ${esc(info.brand)} ${esc(info.model)}${info.marketName && info.marketName !== '未读到' && info.marketName !== info.model ? `（${esc(info.marketName)}）` : ''}</strong>
          <span class="of-setting-sub" style="margin-left:8px;">序列号 <code>${esc(info.serial)}</code> · 属性 ${propsCount} 项</span>
        </div>
        <div class="of-super-controls">
          ${
            info.deviceCode && info.deviceCode !== '未读到'
              ? `<button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="dev-send-scheme-model">机型带入方案匹配</button>`
              : ''
          }
          <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-action="dev-read-info">刷新设备概览</button>
          <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="dev-export-info">导出概览 (JSON)</button>
        </div>
      </div>

      <div class="of-kpi-strip">
        <div class="of-kpi-card">
          <span class="of-kpi-label">系统与代号</span>
          <span class="of-kpi-value" style="font-size:16px;">Android ${esc(info.androidVersion)} (API ${esc(info.sdkVersion)})</span>
          <span class="of-kpi-sub">${esc(info.deviceCode)} · ${esc(info.osDisplayName || '未读到')}</span>
        </div>
        <div class="of-kpi-card">
          <span class="of-kpi-label">安全与槽位</span>
          <span class="of-kpi-value" style="font-size:16px;">${esc(info.bootloaderState)}</span>
          <span class="of-kpi-sub">SELinux: ${esc(info.selinuxMode || '未读到')} · 槽位: ${esc(info.currentSlot || '无')}</span>
        </div>
        <div class="of-kpi-card">
          <span class="of-kpi-label">处理器与内存</span>
          <span class="of-kpi-value" style="font-size:16px;">${esc(info.socModel || info.socPlatform || '未读到')}</span>
          <span class="of-kpi-sub">${info.cpuCores ? `${info.cpuCores} 核` : '核心未读到'} · 内存 ${esc(info.memTotal || '未读到')}</span>
        </div>
        <div class="of-kpi-card">
          <span class="of-kpi-label">电量与 /data 存储</span>
          <span class="of-kpi-value" style="font-size:16px;">${esc(info.batteryLevel || '未读到')} · ${esc(info.batteryTemp || '未读到')}</span>
          <span class="of-kpi-sub">${esc(info.dataStorage || '未读到')}</span>
        </div>
      </div>

      <div class="of-grid-2">
        <div class="md3-card-filled" style="padding:12px 14px;">
          <strong style="display:block; margin-bottom:8px;">1. 身份与系统版本</strong>
          <div class="of-table-wrap">
          <table class="of-table">
            <tbody>
              ${kvRow('品牌 / 厂商', `${info.brand} / ${info.manufacturer || '未读到'}`)}
              ${kvRow('型号 / 市场名', `${info.model} / ${info.marketName || '未读到'}`)}
              ${kvRow('机型代号 / 主板', `${info.deviceCode} / ${info.board || '未读到'}`)}
              ${kvRow('定制系统 / 增量', `${info.osDisplayName || '未读到'} · ${info.incrementalVer || '未读到'}`)}
              ${kvRow('安全补丁', info.securityPatch)}
              ${kvRow('构建类型 / 标签', `${info.buildType || '未读到'} / ${info.buildTags || '未读到'}`)}
              ${kvRow('构建时间', info.buildDate)}
              ${kvRow('语言 / 区域 / 时区', `${info.locale || '未读到'} · ${info.region || '未读到'} · ${info.timeZone || '未读到'}`)}
              ${kvRow('构建指纹', info.buildFingerprint)}
            </tbody>
          </table>
          </div>
        </div>

        <div class="md3-card-filled" style="padding:12px 14px;">
          <strong style="display:block; margin-bottom:8px;">2. 安全、引导与分区架构</strong>
          <div class="of-table-wrap">
          <table class="of-table">
            <tbody>
              ${kvRow('Bootloader 状态', info.bootloaderState)}
              ${kvRow('Verified Boot', info.verifiedBootState)}
              ${kvRow('VBMeta 状态 / 摘要', `${info.vbmetaDeviceState || '未读到'} · ${info.vbmetaDigest || '未读到'}`)}
              ${kvRow('SELinux 模式', info.selinuxMode)}
              ${kvRow('A/B 分区 / 当前槽位', `${info.abUpdate || '未读到'} · ${info.currentSlot || '未读到'}`)}
              ${kvRow('动态分区 / Super', `${info.dynamicPartitions || '未读到'} · ${info.superPartition || '未读到'}`)}
              ${kvRow('Treble / VNDK', `${info.trebleEnabled || '未读到'} · VNDK ${info.vndkVersion || '未读到'}`)}
              ${kvRow('加密状态 / 类型', `${info.cryptoState || '未读到'} / ${info.cryptoType || '未读到'}`)}
              ${kvRow('Knox / Warranty 位', info.warrantyBit)}
              ${kvRow('Root / Shell 权限', `${info.rootStatus || '未读到'} (${info.shellUser || '未读到'})`)}
              ${kvRow('dmesg 内核日志', info.dmesgStatus)}
            </tbody>
          </table>
          </div>
        </div>
      </div>

      <div class="of-grid-2">
        <div class="md3-card-filled" style="padding:12px 14px;">
          <strong style="display:block; margin-bottom:8px;">3. 硬件、内核、屏幕、电池与网络</strong>
          <div class="of-table-wrap">
          <table class="of-table">
            <tbody>
              ${kvRow('SoC / 平台 / 硬件', `${info.socModel || '未读到'} · ${info.socPlatform || '未读到'} · ${info.hardware || '未读到'}`)}
              ${kvRow('CPU 核心 / 架构', `${info.cpuCores || '未读到'} 核 · ${info.cpuAbi || '未读到'} (${info.cpuAbiList || '未读到'})`)}
              ${kvRow('CPU 详情', info.cpuHardwareInfo)}
              ${kvRow('物理内存 / 可用', `${info.memTotal || '未读到'} / 可用 ${info.memAvailable || '未读到'}（Swap ${info.swapTotal || '未读到'}）`)}
              ${kvRow('屏幕分辨率 / DPI', `${info.screenResolution || '未读到'} · ${info.screenDensity || '未读到'}`)}
              ${kvRow('电池状态 / 温压', `${info.batteryLevel || '未读到'} (${info.batteryStatus || '未读到'}) · ${info.batteryTemp || '未读到'} · ${info.batteryVoltage || '未读到'} · 健康:${info.batteryHealth || '未读到'}`)}
              ${kvRow('IPv4 地址', info.ipAddresses)}
              ${kvRow('已装应用统计', `系统应用 ${info.systemAppCount || '未读到'} 个 · 第三方应用 ${info.userAppCount || '未读到'} 个`)}
              ${kvRow('运行时间', info.uptime)}
              ${kvRow('完整内核', info.kernelFull || info.kernelVersion)}
            </tbody>
          </table>
          </div>
        </div>

        <div class="md3-card-filled" style="padding:12px 14px;">
          <strong style="display:block; margin-bottom:8px;">4. 关键分区文件系统与容量（${parts.length} 项）</strong>
          ${
            parts.length
              ? `
            <div class="of-super-partitions" style="max-height:360px; margin-block:0;">
              <table class="of-table">
                <thead><tr><th>挂载点</th><th>文件系统</th><th>总容量</th><th>已用</th><th>可用</th><th>占用</th></tr></thead>
                <tbody>
                  ${parts
                    .map(
                      (p) => `
                    <tr>
                      <td class="md3-mono">${esc(p.mountPoint)}</td>
                      <td class="md3-mono"><strong>${esc(p.filesystem)}</strong>${p.mountFlags ? ` <span class="of-setting-sub">(${esc(p.mountFlags)})</span>` : ''}</td>
                      <td>${esc(p.size)}</td>
                      <td>${esc(p.used)}</td>
                      <td>${esc(p.available)}</td>
                      <td>${esc(p.usePercent)}</td>
                    </tr>
                  `,
                    )
                    .join('')}
                </tbody>
              </table>
            </div>`
              : '<p class="of-setting-sub">未读到分区挂载信息。</p>'
          }
        </div>
      </div>

      ${
        propsCount > 0
          ? `
        <details>
          <summary><strong>5. 全部系统属性只读检视（getprop 共 ${propsCount} 项）</strong></summary>
          <div class="of-super-controls" style="margin:6px 0 8px;">
            <input type="search" class="md3-input md3-mono" style="flex:1; min-width:min(100%, 220px); max-width:100%;" data-action="dev-prop-filter"
              placeholder="输入属性键名或值实时过滤（如 ro.boot / persist / erofs / miui）…"
              value="${esc(app.devPropFilter)}" />
          </div>
          <div class="of-super-partitions" style="max-height:300px; margin-block:0;">
            <table class="of-table">
              <thead><tr><th>属性键 (Key)</th><th>属性值 (Value)</th></tr></thead>
              <tbody data-role="dev-props-tbody">${renderFilteredPropsTableBody(info, app.devPropFilter)}</tbody>
            </table>
          </div>
        </details>`
          : ''
      }
    </div>`;
}

const DICT_CATEGORY_LABELS: Record<string, string> = {
  all: '全部分类',
  custom: '自定义',
  crash: '崩溃异常',
  avb: 'AVB 校验',
  selinux: 'SELinux',
  boot: '开机引导',
  filesystem: '文件系统',
  linker: '动态链接',
  activity: '进程与活动',
  ui_graphics: 'UI 与渲染',
  art: 'ART 性能',
  power: '电源温控',
  network: '网络蓝牙',
  media: '音视频相机',
  system: '系统守护',
  root: 'Root 框架',
  vendor: '厂商平台',
};

const QUICK_TRANSLATE_SAMPLES: { label: string; line: string }[] = [
  {
    label: 'SELinux 拦截',
    line: '12-16 10:12:03.421   512   512 W auditd  : type=1400 audit(0.0:18): avc: denied { read } for scontext=u:r:system_server:s0 tcontext=u:object_r:unlabeled:s0 tclass=file',
  },
  {
    label: '主线程丢帧',
    line: '12-16 10:12:04.112  4210  4210 I Choreographer: Skipped 48 frames!  The application may be doing too much work on its main thread.',
  },
  {
    label: 'SO 动态库缺失',
    line: '12-16 10:12:05.008  3100  3100 E linker  : dlopen failed: library "libvendor_cam.so" not found',
  },
  {
    label: '进程死亡',
    line: '12-16 10:12:06.230  1420  2180 I ActivityManager: Process com.android.systemui (pid 2890) has died: pers PER',
  },
  {
    label: '挂载失败',
    line: '12-16 10:12:07.880   412   412 E fs_mgr  : Failed to mount /vendor on /mnt/vendor: Invalid argument',
  },
];

function dictCategoryLabel(cat: string): string {
  return DICT_CATEGORY_LABELS[cat] || cat;
}

function filterDictEntries(
  dict: LogDictEntry[],
  filter: string,
  category: string,
): { entry: LogDictEntry; origIndex: number }[] {
  const kw = filter.trim().toLowerCase();
  const res: { entry: LogDictEntry; origIndex: number }[] = [];
  for (let i = 0; i < dict.length; i++) {
    const e = dict[i];
    if (category && category !== 'all' && e.category !== category) continue;
    if (
      kw &&
      !e.keyword.toLowerCase().includes(kw) &&
      !e.translation.toLowerCase().includes(kw) &&
      !e.category.toLowerCase().includes(kw)
    ) {
      continue;
    }
    res.push({ entry: e, origIndex: i });
  }
  return res;
}

function renderFilteredDictTableBody(
  dict: LogDictEntry[],
  filter: string,
  category: string,
): { html: string; shown: number; totalMatched: number } {
  const matched = filterDictEntries(dict, filter, category);
  const sliced = matched.slice(0, 120);
  if (sliced.length === 0) {
    return {
      html: `<tr><td colspan="4" class="of-setting-sub" style="text-align:center; padding:12px;">当前筛选条件下无匹配词条</td></tr>`,
      shown: 0,
      totalMatched: 0,
    };
  }
  const rows = sliced
    .map(
      ({ entry: e, origIndex }) => `
    <tr>
      <td class="md3-mono">${esc(e.keyword)}</td>
      <td>${esc(e.translation)}</td>
      <td class="of-setting-sub">${e.match === 'regex' ? '正则' : '子串'} · ${esc(dictCategoryLabel(e.category))}</td>
      <td><button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-dev-dict-del="${origIndex}">删除</button></td>
    </tr>
  `,
    )
    .join('');
  const tail =
    matched.length > sliced.length
      ? `<tr><td colspan="4" class="of-setting-sub" style="text-align:center;">已显示前 ${sliced.length} 条（共命中 ${matched.length} 条），请输入关键词进一步缩小范围。</td></tr>`
      : '';
  return { html: rows + tail, shown: sliced.length, totalMatched: matched.length };
}

async function syncRetranslateCurrentLogs(app: OmniForgeApp, silentWhenEmpty = true): Promise<void> {
  const res = await Backend.retranslateCurrentDeviceLogs();
  if (res.error) {
    app.showError(res.error);
    return;
  }
  if (!res.data) return;
  if (res.data.totalLines > 0) {
    app.deviceLogViewer.setEntries(res.data.entries ?? []);
    if (!silentWhenEmpty) {
      const pct = Math.round((res.data.translatedLines / res.data.totalLines) * 100);
      app.showNotice(
        `已用最新词典与句式引擎重新翻译 ${res.data.translatedLines}/${res.data.totalLines} 行（覆盖率 ${pct}%）`,
      );
    }
  } else if (!silentWhenEmpty) {
    app.showNotice('当前日志区暂无已捕获或回放的日志行。');
  }
}

export function renderDeviceLogZone(app: OmniForgeApp): string {
  const st = app.devLogStatus;
  const info = app.devInfo;
  const analysis = app.devAnalysis;
  return `
    <div class="md3-card">
      <div class="md3-card-header">
        <div>
          <h2 class="md3-card-title">ADB 设备概览与日志（只读）</h2>
          <p class="md3-card-desc">只读获取设备参数与实时 logcat</p>
        </div>
        <div class="of-super-controls">
          <button type="button" class="md3-btn ${app.devBackend === 'adb_server_tcp' ? 'md3-btn-filled' : 'md3-btn-tonal'} md3-btn-sm" data-dev-backend="adb_server_tcp">内置 ADB 协议</button>
          <button type="button" class="md3-btn ${app.devBackend === 'adb_cli' ? 'md3-btn-filled' : 'md3-btn-tonal'} md3-btn-sm" data-dev-backend="adb_cli">官方 adb.exe</button>
          <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="dev-refresh">刷新设备</button>
        </div>
      </div>

      <div class="of-super-controls" style="margin-top:8px;">
        ${
          app.devBackend === 'adb_server_tcp'
            ? `<input type="text" class="md3-input md3-mono" style="width:min(100%, 180px); max-width:100%;" data-dev-field="serverAddr" placeholder="127.0.0.1:5037" value="${esc(app.devServerAddr)}" />`
            : `<input type="text" class="md3-input md3-mono" style="width:min(100%, 220px); max-width:100%;" data-dev-field="adbPath" placeholder="adb 或完整 adb.exe 路径" value="${esc(app.devADBPath)}" />`
        }
        <select class="md3-input" style="min-width:min(100%, 210px); max-width:100%;" data-dev-select="serial">
          <option value="">${app.devDevices.length ? '选择已连接设备…' : '暂无在线设备（可刷新或无线连接）'}</option>
          ${app.devDevices.map((d) => `<option value="${esc(d.serial)}" ${app.devSelectedSerial === d.serial ? 'selected' : ''}>${esc(d.serial)} [${esc(d.state)}] ${esc(d.model || d.device || '')}</option>`).join('')}
        </select>
        <button type="button" class="md3-btn md3-btn-filled md3-btn-sm" data-action="dev-read-info" ${app.devSelectedSerial ? '' : 'disabled'}>读取设备全景概览</button>
        <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-action="dev-forceadb-diagnose" ${app.devSelectedSerial && !app.devForceADBDiagBusy ? '' : 'disabled'}>${app.devForceADBDiagBusy ? '体检中…' : '强开 ADB 分层体检'}</button>
      </div>
      <div class="of-super-controls" style="margin-top:6px;">
        <span class="of-setting-sub" style="font-size:11.5px;">无线调试：</span>
        <input type="text" class="md3-input md3-mono" style="width:min(100%, 170px); max-width:100%;" data-dev-field="wirelessAddr" placeholder="无线 IP:端口" value="${esc(app.devWirelessAddr)}" />
        <input type="text" class="md3-input md3-mono" style="width:110px;" data-dev-field="wirelessCode" placeholder="配对码(选填)" value="${esc(app.devWirelessCode)}" />
        <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="dev-pair" ${app.devWirelessAddr && app.devWirelessCode ? '' : 'disabled'}>无线配对</button>
        <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="dev-connect" ${app.devWirelessAddr ? '' : 'disabled'}>无线连接</button>
        <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="dev-wireless-save" ${app.devWirelessAddr ? '' : 'disabled'} title="保存到常用无线 ADB 历史">收藏地址</button>
      </div>

      ${
        (app.savedWirelessADB ?? []).length
          ? `<div class="of-super-controls" style="margin-top:6px;">
              <span class="of-setting-sub" style="font-size:11.5px;">常用无线设备：</span>
              ${(app.savedWirelessADB ?? [])
                .map(
                  (w) =>
                    `<span class="of-chip" style="gap:6px;">
                      <button type="button" style="border:none;background:transparent;color:inherit;cursor:pointer;padding:0;font-size:11.5px;" data-dev-wireless-pick="${esc(w.addr)}">${esc(w.label ? `${w.label} (${w.addr})` : w.addr)}</button>
                      <button type="button" style="border:none;background:transparent;color:inherit;cursor:pointer;padding:0 2px;font-weight:700;" data-dev-wireless-del="${esc(w.addr)}" title="删除">×</button>
                    </span>`,
                )
                .join('')}
            </div>`
          : ''
      }

      ${
        app.devSelectedSerial
          ? `<div class="of-super-controls" style="margin-top:6px;">
              <span class="of-setting-sub" style="font-size:11.5px;">只读拉取实机配置送去双包对比：</span>
              <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm md3-mono" data-dev-pull-compare="/system/build.prop">build.prop</button>
              <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm md3-mono" data-dev-pull-compare="/vendor/build.prop">vendor/build.prop</button>
              <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm md3-mono" data-dev-pull-compare="/vendor/etc/vintf/manifest.xml">vintf/manifest.xml</button>
            </div>`
          : ''
      }

      ${info ? renderDeviceOverviewPanel(app, info) : `<p class="of-setting-sub" style="margin-top:8px;">连接设备后点击「刷新设备」或「读取设备全景概览」。</p>`}

      ${
        app.devForceADBDiag
          ? `<div class="md3-card-filled" style="margin-top:10px; padding:10px 14px;">
              <div style="display:flex; justify-content:space-between; align-items:center; flex-wrap:wrap; gap:8px;">
                <div>
                  <strong>强开 ADB 双层体检（Prop 层 vs USB Gadget 层）</strong>
                  <span class="of-risk-pill ${app.devForceADBDiag.status === 'ok' ? 'of-risk-low' : 'of-risk-high'}" style="margin-left:6px;">
                    ${app.devForceADBDiag.status === 'ok' ? '正常' : app.devForceADBDiag.status === 'prop_blocked' ? 'Prop / adbd 层阻塞' : app.devForceADBDiag.status === 'gadget_blocked' ? 'USB Gadget 层阻塞' : '未读取'}
                  </span>
                </div>
                <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="dev-forceadb-clear">关闭</button>
              </div>
              <p style="margin:6px 0 4px; font-size:12.5px;">${esc(app.devForceADBDiag.summary)}</p>
              ${
                app.devForceADBDiag.findings?.length
                  ? `<ul style="margin:4px 0 6px; padding-left:18px; font-size:12px;">${app.devForceADBDiag.findings.map((f) => `<li>${esc(f)}</li>`).join('')}</ul>`
                  : ''
              }
              ${
                app.devForceADBDiag.suggestions?.length
                  ? `<div class="of-setting-sub" style="font-size:12px;"><strong>排查建议：</strong>${app.devForceADBDiag.suggestions.map((s) => esc(s)).join('；')}</div>`
                  : ''
              }
            </div>`
          : ''
      }

      <div class="of-super-controls" style="margin-top:12px; padding-top:12px; border-top:1px solid rgba(var(--md-sys-rgb-on-surface), 0.08);">
        <input type="text" class="md3-input md3-mono" style="width:min(100%, 200px); max-width:100%;" data-dev-field="filterSpec" placeholder="可选 logcat 过滤 (如 *:W)" value="${esc(app.devFilterSpec)}" />
        <button type="button" class="md3-btn md3-btn-filled md3-btn-sm" data-action="dev-start-capture" ${app.devSelectedSerial ? '' : 'disabled'} style="${st.capturing ? 'display:none;' : ''}">开始实时抓取</button>
        <button type="button" class="md3-btn md3-btn-danger md3-btn-sm" data-action="dev-stop-capture" style="${st.capturing ? '' : 'display:none;'}">停止抓取</button>
        <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="dev-load-replay">打开日志回放 (.log)</button>
        <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-action="dev-analyze" ${st.totalLines > 0 ? '' : 'disabled'}>运行崩溃与开机分析</button>
        <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-action="dev-extract-selinux" ${st.totalLines > 0 ? '' : 'disabled'}>提取 SELinux 策略 (.te)</button>
        <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-action="dev-retranslate" ${st.totalLines > 0 ? '' : 'disabled'}>重译当前日志</button>
        <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="dev-export-raw" ${st.totalLines > 0 || st.sourceFile ? '' : 'disabled'}>导出原始日志</button>
        <button type="button" class="md3-btn md3-btn-filled md3-btn-sm" data-action="dev-export-translated" ${st.totalLines > 0 || st.sourceFile ? '' : 'disabled'}>导出中文翻译版</button>
        <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-action="dev-export-help-bundle" ${st.totalLines > 0 || st.sourceFile ? '' : 'disabled'} title="自动脱敏序列号/IMEI/MAC/IP/用户名，导出单页求助报告">导出脱敏求助报告 (.md)</button>
        <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="dev-open-dir">打开日志目录</button>
      </div>

      <p class="of-setting-sub" style="margin-top:6px;">
        状态：<strong data-role="devlog-live-status">${st.capturing ? '抓取中' : '已停止'} · 已捕获 ${st.totalLines} 行 · 崩溃标记 ${st.crashCount} 条${st.droppedLines > 0 ? ` · ⚠ UI 丢行 ${st.droppedLines}` : ' · 零丢行'}</strong>
        ${st.sourceFile ? ` · 当前文件：<code>${esc(st.sourceFile)}</code>` : ''}
        <span data-role="devlog-live-error" style="color:var(--md-sys-color-error);">${st.lastError ? ` · ${esc(st.lastError)}` : ''}</span>
      </p>

      ${
        analysis
          ? `
        <div class="md3-card-filled" style="margin-top:10px; padding:10px 12px;">
          <div style="display:flex; flex-wrap:wrap; gap:12px; font-size:12.5px; margin-bottom:6px;">
            <strong>崩溃与开机分析结果（共 ${analysis.totalLines} 行）</strong>
            <span style="${analysis.crashCount > 0 ? 'color:var(--md-sys-color-error); font-weight:600;' : ''}">崩溃/致命标记：${analysis.crashCount} 条</span>
            <span>开机完成标志 (sys.boot_completed=1)：${analysis.bootCompleted ? '已到达' : '未读到'}</span>
            <span>圈出开机异常段落：${analysis.bootFailureSegments.length} 段</span>
          </div>
          ${analysis.bootMilestones.length ? `<p class="of-setting-sub">开机里程碑：${esc(analysis.bootMilestones.join(' → '))}</p>` : ''}
          ${
            analysis.bootTimeline?.length
              ? (() => {
                  const maxMs = Math.max(1, ...analysis.bootTimeline.map((s) => s.offsetMs));
                  return `<div class="of-boot-waterfall">
                    <div style="font-size:12px; font-weight:600; margin-bottom:6px;">开机阶段耗时瀑布流</div>
                    ${analysis.bootTimeline
                      .map((s) => {
                        const pct = Math.max(4, Math.min(100, (s.offsetMs / maxMs) * 100));
                        return `<div class="of-boot-wf-row">
                          <span class="of-boot-wf-stage">${esc(s.stageName)}</span>
                          <div class="of-boot-wf-track"><div class="of-boot-wf-bar" style="width:${pct.toFixed(1)}%;"></div></div>
                          <span class="md3-mono of-boot-wf-time">+${s.offsetMs}ms (Δ${s.deltaMs}ms)</span>
                        </div>`;
                      })
                      .join('')}
                  </div>`;
                })()
              : ''
          }
          ${
            analysis.crashes.length
              ? `
            <div class="of-super-partitions" style="max-height:160px; margin-top:6px;">
              <table class="of-table">
                <thead><tr><th>行号</th><th>时间</th><th>类型</th><th>标签</th><th>摘要</th></tr></thead>
                <tbody>
                  ${analysis.crashes
                    .slice(0, 50)
                    .map(
                      (c) => `
                    <tr>
                      <td class="md3-mono">#${c.lineId}</td>
                      <td class="md3-mono">${esc(c.timestamp)}</td>
                      <td><strong style="color:var(--md-sys-color-error);">${esc(c.kind)}</strong></td>
                      <td class="md3-mono">${esc(c.tag)}</td>
                      <td>${esc(c.summary)}</td>
                    </tr>
                  `,
                    )
                    .join('')}
                </tbody>
              </table>
            </div>`
              : '<p class="of-setting-sub" style="margin-top:4px;">未检出 FATAL / panic / bootloop / avc denied 异常。</p>'
          }
          ${
            analysis.portingDiagnostics?.length
              ? `<div style="margin-top:10px; display:flex; flex-direction:column; gap:6px;">
                  <strong style="font-size:12.5px;">高频移植 / 卡米自动排错诊断（命中 ${analysis.portingDiagnostics.length} 类）</strong>
                  ${analysis.portingDiagnostics
                    .map(
                      (d) => `
                    <div class="of-diag-hint of-diag-hint-${esc(d.severity)} ${d.filterKeyword ? 'of-diag-hint-clickable' : ''}" data-dev-diag-kw="${esc(d.filterKeyword || '')}" title="${esc(d.sampleLine || '点击定位相关日志')}">
                      <div style="display:flex; justify-content:space-between; align-items:center; gap:8px;">
                        <strong>${esc(d.title)}</strong>
                        <span class="of-badge of-badge-global">命中 ${d.hits} 次${d.sampleLineId ? ` · 首见 #${d.sampleLineId}` : ''}</span>
                      </div>
                      <div style="font-size:12px; margin-top:3px;">${esc(d.suggestion)}</div>
                      ${d.sampleLine ? `<div class="of-setting-sub md3-mono" style="font-size:11px; margin-top:3px; overflow:hidden; text-overflow:ellipsis; white-space:nowrap;" title="${esc(d.sampleLine)}">${esc(d.sampleLine)}</div>` : ''}
                    </div>`,
                    )
                    .join('')}
                </div>`
              : ''
          }
          ${
            analysis.bootFailureSegments.length
              ? `
            <div style="margin-top:8px;">
              ${analysis.bootFailureSegments
                .map(
                  (seg) => `
                <details style="margin-top:4px;">
                  <summary style="cursor:pointer; font-size:12.5px;"><strong>${esc(seg.title)}</strong>（#${seg.startLineId}–#${seg.endLineId} · ${esc(seg.reason)}）</summary>
                  <pre class="md3-mono" style="margin:4px 0 0; padding:8px; background:var(--md-sys-color-surface-container-lowest); border-radius:6px; overflow-x:auto; font-size:11.5px;">${esc(seg.lines.join('\n'))}</pre>
                </details>
              `,
                )
                .join('')}
            </div>`
              : ''
          }
        </div>`
          : ''
      }

      ${(() => {
        const se = app.devSELinuxExtract || analysis?.selinuxExtract;
        const extractBlock =
          se && se.uniqueRules
            ? `
          <div class="md3-card-filled" style="margin-top:10px; padding:10px 14px;">
            <div style="display:flex; justify-content:space-between; align-items:center; flex-wrap:wrap; gap:8px;">
              <div>
                <strong>SELinux avc: denied 策略自动提取</strong>
                <span class="of-badge of-badge-scheme" style="margin-left:6px;">拦截 ${se.totalDenials} 条 → 合并去重 ${se.uniqueRules} 条 allow 规则</span>
              </div>
              <div class="of-super-controls">
                <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="dev-copy-selinux">一键复制</button>
                <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-action="dev-send-selinux-porting">发送到移植看板 SELinux 卡</button>
                <button type="button" class="md3-btn md3-btn-filled md3-btn-sm" data-action="dev-export-selinux">导出 .te 策略文件</button>
              </div>
            </div>
            ${
              se.rules?.length
                ? `<div class="of-super-partitions" style="max-height:140px; margin-top:8px;">
                    <table class="of-table">
                      <thead><tr><th style="width:70px;">风险</th><th>规则摘要</th><th>安全提示</th></tr></thead>
                      <tbody>${se.rules
                        .slice(0, 40)
                        .map((r) => {
                          const cls =
                            r.riskLevel === 'high'
                              ? 'of-risk-high'
                              : r.riskLevel === 'medium'
                                ? 'of-risk-warn'
                                : 'of-risk-low';
                          const lbl = r.riskLevel === 'high' ? '高危' : r.riskLevel === 'medium' ? '中风险' : '低风险';
                          return `<tr><td><span class="of-risk-pill ${cls}">${lbl}</span></td><td class="md3-mono" style="font-size:11px;">${esc(r.ruleText)}</td><td class="of-setting-sub" style="font-size:11.5px;">${esc(r.riskNote || '')}</td></tr>`;
                        })
                        .join('')}</tbody>
                    </table>
                  </div>`
                : ''
            }
            <textarea class="md3-input md3-mono" style="width:100%; height:110px; padding:8px; margin-top:8px; font-size:11.5px;" readonly>${esc(se.policyText)}</textarea>
          </div>`
            : '';
        return `${extractBlock}${renderSELinuxEnforcingCard(app)}`;
      })()}
    </div>

    ${renderADBPackageAuditCard(app)}

    <div class="md3-card" style="margin-top:12px;">
      <div data-role="devicelog-viewer-mount" style="min-height:360px;"></div>
    </div>

    <div class="md3-card" style="margin-top:12px;">
      <div class="md3-card-header">
        <div>
          <h3 class="md3-card-title">离线日志翻译词典（${app.devDict.length} 条）</h3>
          <p class="of-setting-sub">实时翻译 logcat 英文行，支持搜索中文定位</p>
        </div>
        <div class="of-super-controls">
          <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-action="dev-dict-merge" title="保留你的自定义词条，并补齐最新内置词库">合并最新内置词库</button>
          <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="dev-dict-import">导入 JSON</button>
          <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="dev-dict-export">导出 JSON</button>
          <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="dev-dict-reset">恢复默认词典</button>
        </div>
      </div>

      <div class="md3-card-filled" style="margin-top:10px; padding:10px 12px;">
        <div style="display:flex; flex-wrap:wrap; align-items:center; justify-content:space-between; gap:8px; margin-bottom:6px;">
          <strong style="font-size:12.5px;">实时翻译测试（粘贴任意英文 logcat 行验证效果）</strong>
          <div style="display:flex; flex-wrap:wrap; gap:6px;">
            ${QUICK_TRANSLATE_SAMPLES.map((s, idx) => `<button type="button" class="of-chip" style="height:24px; font-size:11.5px;" data-dev-sample="${idx}">${esc(s.label)}</button>`).join('')}
          </div>
        </div>
        <div class="of-super-controls">
          <input type="text" class="md3-input md3-mono" style="flex:1; min-width:min(100%, 240px); max-width:100%;" data-dev-field="transTest" placeholder="例如：12-16 10:12:04.112 4210 4210 I Choreographer: Skipped 48 frames!" value="${esc(app.devTransTestInput)}" />
          <button type="button" class="md3-btn md3-btn-filled md3-btn-sm" data-action="dev-trans-test">立即试译</button>
        </div>
        <div data-role="dev-trans-preview" class="of-log-zh" style="margin-top:8px; ${app.devTransTestOutput ? '' : 'display:none;'}">
          <span class="of-log-zh-badge">译</span>
          <span>${esc(app.devTransTestOutput)}</span>
        </div>
      </div>

      <div class="of-super-controls" style="margin-top:10px;">
        <input type="text" class="md3-input md3-mono" style="width:min(100%, 180px); max-width:100%;" data-dev-field="dictKw" placeholder="新增英文关键词 / 正则" value="${esc(app.devDictNewKw)}" />
        <input type="text" class="md3-input" style="flex:1; min-width:min(100%, 220px); max-width:100%;" data-dev-field="dictTrans" placeholder="对应中文解释" value="${esc(app.devDictNewTrans)}" />
        <input type="text" class="md3-input" style="width:100px;" data-dev-field="dictCat" placeholder="分类" value="${esc(app.devDictNewCat)}" />
        <select class="md3-input" data-dev-select="dictMatch">
          <option value="substring" ${app.devDictNewMatch === 'substring' ? 'selected' : ''}>子串匹配</option>
          <option value="regex" ${app.devDictNewMatch === 'regex' ? 'selected' : ''}>正则匹配</option>
        </select>
        <button type="button" class="md3-btn md3-btn-filled md3-btn-sm" data-action="dev-dict-add" ${app.devDictNewKw.trim() && app.devDictNewTrans.trim() ? '' : 'disabled'}>新增词条</button>
      </div>

      ${(() => {
        const cats = Array.from(new Set(app.devDict.map((e) => e.category))).sort();
        const tbl = renderFilteredDictTableBody(app.devDict, app.devDictFilter, app.devDictCategory);
        return `
        <div class="of-super-controls" style="margin-top:8px;">
          <input type="text" class="md3-input" style="width:min(100%, 240px); max-width:100%;" data-action="dev-dict-filter" placeholder="搜索词典关键词或中文释义..." value="${esc(app.devDictFilter)}" />
          <select class="md3-input" data-dev-select="dictCatFilter">
            <option value="all" ${app.devDictCategory === 'all' ? 'selected' : ''}>全部分类 (${app.devDict.length})</option>
            ${cats.map((c) => `<option value="${esc(c)}" ${app.devDictCategory === c ? 'selected' : ''}>${esc(dictCategoryLabel(c))}</option>`).join('')}
          </select>
          <span class="of-setting-sub" data-role="dev-dict-count">命中 ${tbl.totalMatched} / ${app.devDict.length} 条</span>
        </div>
        <div class="of-super-partitions" style="max-height:260px; margin-top:8px;">
          <table class="of-table">
            <thead><tr><th>关键词</th><th>中文释义</th><th>方式 / 分类</th><th>操作</th></tr></thead>
            <tbody data-role="dev-dict-tbody">
              ${tbl.html}
            </tbody>
          </table>
        </div>`;
      })()}
    </div>`;
}

export function bindDeviceLogEvents(app: OmniForgeApp, root: HTMLElement): void {
  root.querySelectorAll<HTMLButtonElement>('[data-dev-backend]').forEach((btn) => {
    btn.addEventListener('click', () => {
      const b = btn.dataset.devBackend;
      if (b === 'adb_server_tcp' || b === 'adb_cli') {
        app.devBackend = b;
        app.render();
      }
    });
  });
  root.querySelectorAll<HTMLInputElement>('[data-dev-field]').forEach((inp) => {
    inp.addEventListener('input', () => {
      const f = inp.dataset.devField;
      if (f === 'serverAddr') app.devServerAddr = inp.value;
      else if (f === 'adbPath') app.devADBPath = inp.value;
      else if (f === 'wirelessAddr') app.devWirelessAddr = inp.value;
      else if (f === 'wirelessCode') app.devWirelessCode = inp.value;
      else if (f === 'filterSpec') app.devFilterSpec = inp.value;
      else if (f === 'dictKw') app.devDictNewKw = inp.value;
      else if (f === 'dictTrans') app.devDictNewTrans = inp.value;
      else if (f === 'dictCat') app.devDictNewCat = inp.value;
      else if (f === 'transTest') app.devTransTestInput = inp.value;
      const addBtn = root.querySelector<HTMLButtonElement>('[data-action="dev-dict-add"]');
      if (addBtn) addBtn.disabled = !(app.devDictNewKw.trim() && app.devDictNewTrans.trim());
      const pairBtn = root.querySelector<HTMLButtonElement>('[data-action="dev-pair"]');
      if (pairBtn) pairBtn.disabled = !(app.devWirelessAddr.trim() && app.devWirelessCode.trim());
      const connBtn = root.querySelector<HTMLButtonElement>('[data-action="dev-connect"]');
      if (connBtn) connBtn.disabled = !app.devWirelessAddr.trim();
      const saveWirelessBtn = root.querySelector<HTMLButtonElement>('[data-action="dev-wireless-save"]');
      if (saveWirelessBtn) saveWirelessBtn.disabled = !app.devWirelessAddr.trim();
    });
  });
  const propFilterInput = root.querySelector<HTMLInputElement>('[data-action="dev-prop-filter"]');
  const propTbody = root.querySelector<HTMLElement>('[data-role="dev-props-tbody"]');
  propFilterInput?.addEventListener('input', () => {
    app.devPropFilter = propFilterInput.value;
    if (propTbody && app.devInfo) {
      propTbody.innerHTML = renderFilteredPropsTableBody(app.devInfo, app.devPropFilter);
    }
  });
  root.querySelector('[data-action="dev-send-scheme-model"]')?.addEventListener('click', () => {
    const code = app.devInfo?.deviceCode ?? '';
    if (!code || code === '未读到') return;
    app.schemeMatchModel = code;
    app.romLookupInput = code;
    app.switchZone('schemes');
    app.showNotice(`已将设备机型代号 ${code} 带入方案命中测试。`);
  });
  root.querySelectorAll<HTMLSelectElement>('[data-dev-select]').forEach((sel) => {
    sel.addEventListener('change', () => {
      const key = sel.dataset.devSelect;
      if (key === 'serial') {
        if (app.devSelectedSerial !== sel.value) {
          app.devSelectedSerial = sel.value;
          app.devInfo = null;
          app.devForceADBDiag = null;
          app.adbPkgAuditReport = null;
          app.adbPkgSelectedPaths.clear();
        }
        app.render();
      } else if (key === 'dictMatch') {
        app.devDictNewMatch = sel.value === 'regex' ? 'regex' : 'substring';
      } else if (key === 'dictCatFilter') {
        app.devDictCategory = sel.value || 'all';
        const tbody = root.querySelector<HTMLElement>('[data-role="dev-dict-tbody"]');
        const cnt = root.querySelector<HTMLElement>('[data-role="dev-dict-count"]');
        const tbl = renderFilteredDictTableBody(app.devDict, app.devDictFilter, app.devDictCategory);
        if (tbody) tbody.innerHTML = tbl.html;
        if (cnt) cnt.textContent = `命中 ${tbl.totalMatched} / ${app.devDict.length} 条`;
      }
    });
  });
  root.querySelector('[data-action="dev-refresh"]')?.addEventListener('click', async () => {
    const seq = ++app.devRefreshSeq;
    const prevSerial = app.devSelectedSerial;
    const res = await Backend.listADBDevices(app.devBackend, app.devADBPath, app.devServerAddr);
    if (seq !== app.devRefreshSeq) return;
    if (res.error) return app.showError(res.error);
    app.devDevices = res.data ?? [];
    if (!app.devDevices.some((d) => d.serial === app.devSelectedSerial)) {
      app.devSelectedSerial = app.devDevices[0]?.serial ?? '';
    }
    const activeDev = app.devDevices.find((d) => d.serial === app.devSelectedSerial);
    if (!activeDev || activeDev.state !== 'device' || app.devSelectedSerial !== prevSerial) {
      app.devInfo = null;
      app.devForceADBDiag = null;
      app.adbPkgAuditReport = null;
      app.adbPkgSelectedPaths.clear();
    }
    // Auto-read full device overview when an authorized online device is selected
    if (activeDev && activeDev.state === 'device') {
      const targetSerial = activeDev.serial;
      const infoRes = await Backend.getADBDeviceInfo(app.devBackend, app.devADBPath, app.devServerAddr, targetSerial);
      if (seq !== app.devRefreshSeq) return;
      if (app.devSelectedSerial === targetSerial && infoRes.ok && infoRes.data) {
        app.devInfo = infoRes.data;
      }
    }
    app.showNotice(`已扫描到 ${app.devDevices.length} 台 ADB 设备`);
    app.render();
  });
  root.querySelector('[data-action="dev-pair"]')?.addEventListener('click', async () => {
    const res = await Backend.pairADBWireless(
      app.devBackend,
      app.devADBPath,
      app.devServerAddr,
      app.devWirelessAddr,
      app.devWirelessCode,
    );
    if (res.error) return app.showError(res.error);
    app.showNotice(`无线配对响应：${res.data || '完成'}`);
  });
  root.querySelector('[data-action="dev-connect"]')?.addEventListener('click', async () => {
    const res = await Backend.connectADBWireless(
      app.devBackend,
      app.devADBPath,
      app.devServerAddr,
      app.devWirelessAddr,
    );
    if (res.error) return app.showError(res.error);
    app.showNotice(`无线连接响应：${res.data || '完成'}`);
    const list = await Backend.listADBDevices(app.devBackend, app.devADBPath, app.devServerAddr);
    if (list.ok && list.data) {
      app.devDevices = list.data;
      if (!app.devSelectedSerial && app.devDevices[0]) app.devSelectedSerial = app.devDevices[0].serial;
    }
    app.render();
  });
  root.querySelectorAll('[data-action="dev-read-info"]').forEach((btn) => {
    btn.addEventListener('click', async () => {
      const targetSerial = app.devSelectedSerial;
      if (!targetSerial) return;
      const res = await Backend.getADBDeviceInfo(app.devBackend, app.devADBPath, app.devServerAddr, targetSerial);
      if (app.devSelectedSerial !== targetSerial) return;
      if (res.error) return app.showError(res.error);
      app.devInfo = res.data ?? null;
      app.render();
    });
  });
  root.querySelector('[data-action="dev-export-info"]')?.addEventListener('click', async () => {
    if (!app.devInfo) return;
    const res = await Backend.exportDeviceInfoDialog(app.devInfo);
    if (res.error) return app.showError(res.error);
    if (res.data) app.showNotice(`设备全景概览已导出至：${res.data}`);
  });

  // ADB Read-Only Package Audit + UAD-ng Encyclopedia events
  root.querySelector('[data-action="dev-pkg-audit"]')?.addEventListener('click', async () => {
    const targetSerial = app.devSelectedSerial;
    if (!targetSerial || app.adbPkgAuditLoading) return;
    app.adbPkgAuditLoading = true;
    app.render();
    try {
      const res = await Backend.auditADBInstalledPackages(
        app.devBackend,
        app.devServerAddr,
        app.devADBPath,
        targetSerial,
      );
      if (app.devSelectedSerial !== targetSerial) return;
      if (res.error) return app.showError(res.error);
      app.adbPkgAuditReport = res.data ?? null;
      app.adbPkgSelectedPaths?.clear();
      app.showNotice(
        `只读审计完成：共 ${res.data?.totalCount ?? 0} 个应用（百科命中 ${res.data?.knownCount ?? 0} · 推荐精简 ${res.data?.recommendedCount ?? 0}）`,
      );
    } finally {
      app.adbPkgAuditLoading = false;
      app.render();
    }
  });
  root.querySelectorAll<HTMLButtonElement>('[data-adb-pkg-filter]').forEach((btn) => {
    btn.addEventListener('click', () => {
      app.adbPkgSafetyFilter = (btn.dataset.adbPkgFilter || 'all') as typeof app.adbPkgSafetyFilter;
      app.render();
    });
  });
  const bindAdbPkgPickCheckboxes = (container: ParentNode) => {
    container.querySelectorAll<HTMLInputElement>('[data-adb-pkg-pick]').forEach((cb) => {
      cb.addEventListener('change', () => {
        const p = cb.dataset.adbPkgPick!;
        if (cb.checked) app.adbPkgSelectedPaths.add(p);
        else app.adbPkgSelectedPaths.delete(p);
        app.render();
      });
    });
  };
  root.querySelector<HTMLInputElement>('[data-adb-pkg-kw]')?.addEventListener('input', (ev) => {
    if (app.imeComposing) return;
    const el = ev.currentTarget as HTMLInputElement;
    app.adbPkgKeyword = el.value;
    const tbody = root.querySelector<HTMLElement>('[data-role="adb-pkg-tbody"]');
    if (tbody && app.adbPkgAuditReport) {
      tbody.innerHTML = renderADBPackageAuditRowsHtml(
        app.adbPkgAuditReport.items ?? [],
        app.adbPkgSafetyFilter || 'recommended',
        app.adbPkgKeyword,
        app.adbPkgSystemOnly !== false,
        app.adbPkgSelectedPaths ?? new Set<string>(),
      );
      bindAdbPkgPickCheckboxes(tbody);
      return;
    }
    const start = el.selectionStart ?? el.value.length;
    const end = el.selectionEnd ?? el.value.length;
    app.render();
    const next = document.querySelector<HTMLInputElement>('[data-adb-pkg-kw]');
    if (next) {
      next.focus();
      next.setSelectionRange(start, end);
    }
  });
  root.querySelector<HTMLInputElement>('[data-adb-pkg-sysonly]')?.addEventListener('change', (ev) => {
    app.adbPkgSystemOnly = (ev.currentTarget as HTMLInputElement).checked;
    app.render();
  });
  bindAdbPkgPickCheckboxes(root);
  root.querySelector('[data-action="adb-pkg-select-recommended"]')?.addEventListener('click', () => {
    for (const it of app.adbPkgAuditReport?.items ?? []) {
      if (it.removalSafety === 'recommended' && it.suggestedReplacePath) {
        app.adbPkgSelectedPaths.add(it.suggestedReplacePath);
      }
    }
    app.render();
  });
  root.querySelector('[data-action="adb-pkg-clear"]')?.addEventListener('click', () => {
    app.adbPkgSelectedPaths.clear();
    app.render();
  });
  root.querySelector<HTMLInputElement>('[data-adb-pkg-modname]')?.addEventListener('input', (ev) => {
    app.adbPkgModuleName = (ev.currentTarget as HTMLInputElement).value;
  });
  root.querySelector('[data-action="adb-pkg-build-module"]')?.addEventListener('click', async () => {
    if (!app.adbPkgSelectedPaths.size) return;
    const outRoot = app.unpackOutputRoot || app.state?.settings.paths.projectsDir || '';
    const modName =
      (app.adbPkgModuleName || '').trim() ||
      `OmniForge 无损精简模块 (${app.devInfo?.deviceCode || app.devSelectedSerial || 'device'})`;
    const res = await Backend.buildModuleFromADBPackageAudit(Array.from(app.adbPkgSelectedPaths), modName, outRoot);
    if (res.error) app.showError(res.error);
    else app.showNotice(`已提交无损 Systemless 精简模块生成任务（${app.adbPkgSelectedPaths.size} 项）`);
  });
  root.querySelector<HTMLSelectElement>('[data-adb-preset-select]')?.addEventListener('change', (ev) => {
    app.selectedDebloatPresetId = (ev.currentTarget as HTMLSelectElement).value;
    app.render();
  });
  root.querySelector<HTMLInputElement>('[data-adb-preset-name]')?.addEventListener('input', (ev) => {
    app.debloatPresetNameDraft = (ev.currentTarget as HTMLInputElement).value;
  });
  root.querySelector('[data-action="adb-apply-preset"]')?.addEventListener('click', () => {
    const presets = app.debloatPresets ?? [];
    const targetId =
      app.selectedDebloatPresetId && presets.some((p) => p.id === app.selectedDebloatPresetId)
        ? app.selectedDebloatPresetId
        : (presets[0]?.id ?? '');
    const preset = presets.find((p) => p.id === targetId);
    if (!preset || !app.adbPkgAuditReport) return;
    const normMount = (s: string) => s.trim().replace(/\\/g, '/').replace(/\/+$/, '').toLowerCase();
    const pkgSet = new Set((preset.packages ?? []).map((s) => s.trim().toLowerCase()).filter(Boolean));
    const repSet = new Set((preset.replacePaths ?? []).map(normMount).filter(Boolean));
    let matched = 0;
    for (const it of app.adbPkgAuditReport.items ?? []) {
      if (!it.isSystem || it.removalSafety === 'unsafe' || !it.suggestedReplacePath) continue;
      const hit = pkgSet.has(it.packageName.trim().toLowerCase()) || repSet.has(normMount(it.suggestedReplacePath));
      if (hit) {
        app.adbPkgSelectedPaths.add(it.suggestedReplacePath);
        matched++;
      }
    }
    app.showNotice(`已套用方案「${preset.name}」：匹配勾选 ${matched} 项`);
    app.render();
  });
  root.querySelector('[data-action="adb-import-preset"]')?.addEventListener('click', async () => {
    const res = await Backend.importDebloatPresetDialog();
    if (res.error) return app.showError(res.error);
    if (!res.data) return;
    app.selectedDebloatPresetId = res.data.id;
    await app.reloadDebloatPresets(false);
    app.showNotice(`已导入精简方案「${res.data.name}」`);
    app.render();
  });
  root.querySelector('[data-action="adb-save-preset"]')?.addEventListener('click', async () => {
    if (!app.adbPkgSelectedPaths.size) return;
    const picked = (app.adbPkgAuditReport?.items ?? []).filter(
      (it) => it.suggestedReplacePath && app.adbPkgSelectedPaths.has(it.suggestedReplacePath),
    );
    const packages = Array.from(new Set(picked.map((it) => it.packageName).filter(Boolean)));
    const replacePaths = Array.from(app.adbPkgSelectedPaths);
    const name =
      (app.debloatPresetNameDraft ?? '').trim() ||
      (app.adbPkgModuleName ?? '').trim() ||
      `ADB 精简方案 (${replacePaths.length}项)`;
    const res = await Backend.saveDebloatPreset({
      id: '',
      name,
      mode: 'module',
      packages,
      replacePaths,
      updatedAt: '',
    });
    if (res.error) return app.showError(res.error);
    if (res.data) {
      app.debloatPresetNameDraft = '';
      app.selectedDebloatPresetId = res.data.id;
      await app.reloadDebloatPresets(false);
      app.showNotice(`已保存精简方案「${res.data.name}」（${replacePaths.length} 项）`);
      app.render();
    }
  });
  root.querySelector('[data-action="dev-start-capture"]')?.addEventListener('click', async () => {
    if (!app.devSelectedSerial) return;
    await app.busyOps.run('dev:start-capture', async () => {
      const res = await Backend.startDeviceLogCapture(
        app.devBackend,
        app.devADBPath,
        app.devServerAddr,
        app.devSelectedSerial,
        app.devFilterSpec,
      );
      if (res.error) {
        app.showError(res.error);
        return;
      }
      // Only clear prior replay/capture logs & analysis AFTER capture actually started!
      app.devCaptureSeq++;
      app.deviceLogViewer.setEntries([]);
      app.devAnalysis = null;
      app.devSELinuxExtract = null;
      app.resetSELinuxEnforcingState();
      if (res.data) app.devLogStatus = res.data;
      app.render();
    });
  });
  root.querySelector('[data-action="dev-stop-capture"]')?.addEventListener('click', async () => {
    const capSeq = app.devCaptureSeq;
    const res = await Backend.stopDeviceLogCapture();
    if (res.error) return app.showError(res.error);
    if (res.data) app.devLogStatus = res.data;
    const ana = await Backend.analyzeCurrentDeviceLogs();
    if (capSeq !== app.devCaptureSeq) return;
    if (ana.ok && ana.data) app.devAnalysis = ana.data;
    app.resetSELinuxEnforcingState();
    app.render();
  });
  root.querySelector('[data-action="dev-load-replay"]')?.addEventListener('click', async () => {
    if (app.devLogStatus.capturing) {
      app.showNotice('请先停止实时抓取，再载入离线日志回放（避免实时流与回放数据混合）。');
      return;
    }
    const res = await Backend.loadDeviceLogFileDialog();
    if (res.error) return app.showError(res.error);
    if (!res.data?.sourceFile) return;
    app.deviceLogViewer.setEntries(res.data.entries ?? []);
    app.devAnalysis = res.data.analysis ?? null;
    app.devSELinuxExtract = res.data.analysis?.selinuxExtract?.uniqueRules ? res.data.analysis.selinuxExtract : null;
    app.resetSELinuxEnforcingState();
    app.devLogStatus = res.data.status;
    app.showNotice(`已载入回放日志：${res.data.sourceFile}（${res.data.entries.length} 行）`);
    app.render();
  });
  root.querySelector('[data-action="dev-analyze"]')?.addEventListener('click', async () => {
    const res = await Backend.analyzeCurrentDeviceLogs();
    if (res.error) return app.showError(res.error);
    app.devAnalysis = res.data ?? null;
    if (res.data?.selinuxExtract?.uniqueRules) {
      app.devSELinuxExtract = res.data.selinuxExtract;
    }
    app.resetSELinuxEnforcingState();
    app.render();
  });
  root.querySelector('[data-action="dev-forceadb-diagnose"]')?.addEventListener('click', async () => {
    const targetSerial = app.devSelectedSerial;
    if (!targetSerial || app.devForceADBDiagBusy) return;
    app.devForceADBDiagBusy = true;
    app.render();
    try {
      const res = await Backend.diagnoseDeviceForceADB(app.devBackend, app.devADBPath, app.devServerAddr, targetSerial);
      if (app.devSelectedSerial !== targetSerial) return;
      if (res.error) return app.showError(res.error);
      app.devForceADBDiag = res.data ?? null;
      app.showNotice(res.data?.summary || '强开 ADB 分层体检完成');
    } finally {
      app.devForceADBDiagBusy = false;
      app.render();
    }
  });
  root.querySelector('[data-action="dev-forceadb-clear"]')?.addEventListener('click', () => {
    app.devForceADBDiag = null;
    app.render();
  });
  root.querySelector('[data-action="dev-extract-selinux"]')?.addEventListener('click', async () => {
    const res = await Backend.extractSELinuxRulesFromDeviceLogs();
    if (res.error) return app.showError(res.error);
    app.devSELinuxExtract = res.data ?? null;
    app.resetSELinuxEnforcingState();
    if (!res.data?.uniqueRules) {
      app.showNotice('当前日志中未发现可解析的 avc: denied 拦截记录。');
    } else {
      app.showNotice(
        `已提取并合并 ${res.data.uniqueRules} 条 SELinux allow 规则（共 ${res.data.totalDenials} 次拦截）。`,
      );
    }
    app.render();
  });
  root.querySelector('[data-action="dev-export-selinux"]')?.addEventListener('click', async () => {
    const res = await Backend.exportSELinuxRulesDialog();
    if (res.error) return app.showError(res.error);
    if (res.data) app.showNotice(`SELinux .te 策略已导出至：${res.data}`);
  });
  root.querySelector('[data-action="dev-copy-selinux"]')?.addEventListener('click', async () => {
    const se = app.devSELinuxExtract || app.devAnalysis?.selinuxExtract;
    if (!se?.policyText) return;
    try {
      await navigator.clipboard.writeText(se.policyText);
      app.showNotice(`已复制 ${se.uniqueRules} 条 SELinux allow 规则到剪贴板。`);
    } catch {
      app.showNotice('无法自动写入剪贴板，请在文本框中手动全选复制。');
    }
  });
  root.querySelectorAll<HTMLElement>('[data-dev-diag-kw]').forEach((el) => {
    el.addEventListener('click', () => {
      const kw = el.dataset.devDiagKw || '';
      if (!kw) return;
      const mount = root.querySelector<HTMLElement>('[data-role="devicelog-viewer-mount"]');
      const searchInput = mount?.querySelector<HTMLInputElement>('input[type="search"], input[placeholder*="搜索"]');
      if (searchInput) {
        searchInput.value = kw;
        searchInput.dispatchEvent(new Event('input', { bubbles: true }));
      }
      mount?.scrollIntoView({ behavior: 'smooth', block: 'start' });
    });
  });
  root.querySelector('[data-action="dev-send-selinux-porting"]')?.addEventListener('click', async () => {
    const se = app.devSELinuxExtract || app.devAnalysis?.selinuxExtract;
    if (!se?.policyText) return;
    await app.ensurePortingLoaded();
    const board = app.getActivePortingBoard();
    if (!board) {
      app.showNotice('请先在「移植看板」中创建一个看板，再发送 SELinux 策略。');
      app.switchZone('porting');
      return;
    }
    const boardName = board.name;
    app.mutateActivePortingBoard((b) => {
      let seCard = b.cards.find((c) => c.type === 'modify_selinux');
      if (!seCard) {
        seCard = {
          id: `card-${Date.now().toString(36)}`,
          type: 'modify_selinux',
          column: 'modify',
          title: 'SELinux 处理',
          status: 'configured',
          enabled: true,
          config: {},
        };
        b.cards.push(seCard);
      }
      const prev = String(seCard.config.inlineRules || '')
        .split(/\r?\n/)
        .map((l) => l.trim())
        .filter(Boolean);
      const next = se.policyText
        .split(/\r?\n/)
        .map((l) => l.trim())
        .filter(Boolean);
      const merged = Array.from(new Set([...prev, ...next]));
      seCard.config = {
        ...seCard.config,
        inlineRules: merged.join('\n'),
      };
      seCard.status = 'configured';
      seCard.subtitle = `已合并 ${se.uniqueRules} 条 AVC allow 策略`;
      app.portingSelectedCardId = seCard.id;
      app.ideRightCollapsed = false;
      try {
        window.localStorage.setItem('of_ide_right_collapsed', '0');
      } catch {
        // ignore
      }
    });
    app.switchZone('porting');
    app.showNotice(
      `已将 ${se.uniqueRules} 条 SELinux 规则（已去重合并）发送至看板「${boardName}」的 SELinux 处理卡片。`,
    );
  });
  root.querySelector('[data-action="dev-retranslate"]')?.addEventListener('click', async () => {
    await syncRetranslateCurrentLogs(app, false);
  });
  const runPreview = async (line: string) => {
    const trimmed = line.trim();
    if (!trimmed) {
      app.showNotice('请先输入一条日志样本再试译。');
      return;
    }
    app.devTransTestInput = trimmed;
    const res = await Backend.previewLogTranslation(trimmed);
    if (res.error) return app.showError(res.error);
    app.devTransTestOutput = res.data || '（该行暂未匹配到内置句式、词典或已知安卓模块，可在下方新增自定义词条）';
    const previewEl = root.querySelector<HTMLElement>('[data-role="dev-trans-preview"]');
    if (previewEl) {
      previewEl.style.display = 'flex';
      const span = previewEl.querySelector('span:last-child');
      if (span) span.textContent = app.devTransTestOutput;
    }
    const testInput = root.querySelector<HTMLInputElement>('[data-dev-field="transTest"]');
    if (testInput && testInput.value !== trimmed) testInput.value = trimmed;
  };
  root.querySelector('[data-action="dev-trans-test"]')?.addEventListener('click', () => {
    void runPreview(app.devTransTestInput);
  });
  root.querySelectorAll<HTMLButtonElement>('[data-dev-sample]').forEach((btn) => {
    btn.addEventListener('click', () => {
      const idx = Number(btn.dataset.devSample);
      const sample = QUICK_TRANSLATE_SAMPLES[idx];
      if (sample) void runPreview(sample.line);
    });
  });
  const dictFilterInput = root.querySelector<HTMLInputElement>('[data-action="dev-dict-filter"]');
  dictFilterInput?.addEventListener('input', () => {
    app.devDictFilter = dictFilterInput.value;
    const tbody = root.querySelector<HTMLElement>('[data-role="dev-dict-tbody"]');
    const cnt = root.querySelector<HTMLElement>('[data-role="dev-dict-count"]');
    const tbl = renderFilteredDictTableBody(app.devDict, app.devDictFilter, app.devDictCategory);
    if (tbody) tbody.innerHTML = tbl.html;
    if (cnt) cnt.textContent = `命中 ${tbl.totalMatched} / ${app.devDict.length} 条`;
  });
  root.querySelector('[data-action="dev-export-raw"]')?.addEventListener('click', async () => {
    const res = await Backend.exportDeviceLogsDialog(false);
    if (res.error) return app.showError(res.error);
    if (res.data?.outputPath) app.showNotice(`原始设备日志已导出：${res.data.outputPath}`);
  });
  root.querySelector('[data-action="dev-export-translated"]')?.addEventListener('click', async () => {
    const res = await Backend.exportDeviceLogsDialog(true);
    if (res.error) return app.showError(res.error);
    if (res.data?.outputPath)
      app.showNotice(
        `翻译版日志已导出：${res.data.outputPath}（命中 ${res.data.matchedLines}/${res.data.totalLines} 行）`,
      );
  });
  // E1: Redacted help bundle export
  root.querySelector('[data-action="dev-export-help-bundle"]')?.addEventListener('click', async () => {
    const res = await Backend.exportRedactedHelpBundleDialog(app.devInfo ?? null);
    if (res.error) return app.showError(res.error);
    if (res.data) app.showNotice(`脱敏求助报告已导出：${res.data}`);
  });
  // E4: Wireless ADB history save / pick / delete
  root.querySelector('[data-action="dev-wireless-save"]')?.addEventListener('click', async () => {
    const addr = app.devWirelessAddr.trim();
    if (!addr) return;
    const label = app.devInfo?.model && app.devInfo.model !== '未读到' ? app.devInfo.model : '';
    const res = await Backend.saveWirelessADB(addr, label);
    if (res.error) return app.showError(res.error);
    app.savedWirelessADB = res.data ?? [];
    app.showNotice(`已收藏无线 ADB 地址：${addr}`);
    app.render();
  });
  root.querySelectorAll<HTMLButtonElement>('[data-dev-wireless-pick]').forEach((btn) => {
    btn.addEventListener('click', async () => {
      const addr = btn.dataset.devWirelessPick!;
      app.devWirelessAddr = addr;
      const res = await Backend.connectADBWireless(app.devBackend, app.devADBPath, app.devServerAddr, addr);
      if (res.error) return app.showError(res.error);
      app.showNotice(`已尝试重连无线设备：${addr}`);
      const list = await Backend.listADBDevices(app.devBackend, app.devADBPath, app.devServerAddr);
      if (list.ok && list.data) app.devDevices = list.data;
      app.render();
    });
  });
  root.querySelectorAll<HTMLButtonElement>('[data-dev-wireless-del]').forEach((btn) => {
    btn.addEventListener('click', async () => {
      const addr = btn.dataset.devWirelessDel!;
      const res = await Backend.deleteWirelessADB(addr);
      if (res.ok && res.data) {
        app.savedWirelessADB = res.data;
        app.render();
      }
    });
  });
  // E3: Pull read-only device config straight into Deep Compare
  root.querySelectorAll<HTMLButtonElement>('[data-dev-pull-compare]').forEach((btn) => {
    btn.addEventListener('click', async () => {
      const remotePath = btn.dataset.devPullCompare!;
      const res = await Backend.pullDeviceConfigForDiff(
        app.devBackend,
        app.devADBPath,
        app.devServerAddr,
        app.devSelectedSerial,
        remotePath,
      );
      if (res.error) return app.showError(res.error);
      if (res.data) {
        const wantPart = remotePath.toLowerCase().startsWith('/vendor/') ? 'vendor' : 'system';
        const matchedWt =
          app.partitionWorkTrees.find((w) => (w.partition || '').toLowerCase() === wantPart)?.workTree ||
          app.studioWorkTree ||
          app.partitionWorkTrees[0]?.workTree ||
          '';
        app.compareMode = 'directory';
        app.comparePaths = [res.data, matchedWt];
        app.compareId = '';
        app.compareSelectedPaths.clear();
        app.compareExportResult = null;
        app.compareInspectPath = '';
        app.compareInspectDiff = null;
        app.projectTab = 'packages';
        app.activeToolByTab.packages = 'mod-compare';
        app.switchZone('projects');
        app.showNotice(`已只读拉取实机 ${remotePath} 并载入深度对比基准侧！`);
      }
    });
  });
  root.querySelector('[data-action="dev-open-dir"]')?.addEventListener('click', async () => {
    const res = await Backend.openDeviceLogDirectory();
    if (res.error) app.showError(res.error);
  });
  root.querySelector('[data-action="dev-dict-add"]')?.addEventListener('click', async () => {
    if (app.devDictBusy || !app.devDictNewKw.trim() || !app.devDictNewTrans.trim()) return;
    app.devDictBusy = true;
    try {
      const next: LogDictEntry[] = [
        {
          keyword: app.devDictNewKw.trim(),
          translation: app.devDictNewTrans.trim(),
          category: app.devDictNewCat.trim() || 'custom',
          match: app.devDictNewMatch,
        },
        ...app.devDict,
      ];
      const res = await Backend.saveLogDictionary(next);
      if (res.error) return app.showError(res.error);
      app.devDict = res.data ?? next;
      app.devDictNewKw = '';
      app.devDictNewTrans = '';
      await syncRetranslateCurrentLogs(app, true);
      app.showNotice('已新增词条并自动同步翻译引擎');
      app.render();
    } finally {
      app.devDictBusy = false;
    }
  });
  // Event delegation so delete buttons keep working even after live filtering updates tbody
  root.querySelector<HTMLElement>('[data-role="dev-dict-tbody"]')?.addEventListener('click', async (ev) => {
    if (app.devDictBusy) return;
    const btn = (ev.target as HTMLElement).closest<HTMLButtonElement>('[data-dev-dict-del]');
    if (!btn) return;
    const idx = Number(btn.dataset.devDictDel);
    if (Number.isNaN(idx) || idx < 0 || idx >= app.devDict.length) return;
    const targetEntry = app.devDict[idx];
    app.devDictBusy = true;
    btn.disabled = true;
    try {
      const next = app.devDict.filter((entry, i) => !(i === idx && entry === targetEntry));
      const res = await Backend.saveLogDictionary(next);
      if (res.error) return app.showError(res.error);
      app.devDict = res.data ?? next;
      await syncRetranslateCurrentLogs(app, true);
      app.render();
    } finally {
      btn.disabled = false;
      app.devDictBusy = false;
    }
  });
  root.querySelector('[data-action="dev-dict-merge"]')?.addEventListener('click', async () => {
    if (app.devDictBusy) return;
    app.devDictBusy = true;
    try {
      const res = await Backend.mergeBuiltinLogDictionary();
      if (res.error) return app.showError(res.error);
      if (res.data) {
        app.devDict = res.data.entries ?? [];
        await syncRetranslateCurrentLogs(app, true);
        app.showNotice(
          `已合并最新内置词库：新增 ${res.data.addedCount} 条，当前共 ${app.devDict.length} 条（自定义词条已完整保留）`,
        );
        app.render();
      }
    } finally {
      app.devDictBusy = false;
    }
  });
  root.querySelector('[data-action="dev-dict-reset"]')?.addEventListener('click', async () => {
    if (app.devDictBusy) return;
    if (!window.confirm('确定恢复默认内置词典吗？你手动新增的自定义词条将被覆盖清除。')) return;
    app.devDictBusy = true;
    try {
      const res = await Backend.resetLogDictionary();
      if (res.error) return app.showError(res.error);
      app.devDict = res.data ?? [];
      await syncRetranslateCurrentLogs(app, true);
      app.showNotice(`已恢复 ${app.devDict.length} 条默认内置关键词词典`);
      app.render();
    } finally {
      app.devDictBusy = false;
    }
  });
  root.querySelector('[data-action="dev-dict-import"]')?.addEventListener('click', async () => {
    if (app.devDictBusy) return;
    app.devDictBusy = true;
    try {
      const res = await Backend.importLogDictionaryDialog();
      if (res.error) return app.showError(res.error);
      if (res.data && res.data.length > 0) {
        app.devDict = res.data;
        await syncRetranslateCurrentLogs(app, true);
        app.showNotice(`已导入并保存 ${app.devDict.length} 条关键词词典`);
        app.render();
      }
    } finally {
      app.devDictBusy = false;
    }
  });
  root.querySelector('[data-action="dev-dict-export"]')?.addEventListener('click', async () => {
    const res = await Backend.exportLogDictionaryDialog();
    if (res.error) return app.showError(res.error);
    if (res.data) app.showNotice(`词典已导出至：${res.data}`);
  });
  bindSELinuxEnforcingEvents(app, root);
}
