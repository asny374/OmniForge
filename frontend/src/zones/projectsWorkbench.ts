import { Backend } from '../bridge/backend';
import type { OmniForgeApp } from '../main';
import type {
  ComparisonEntry,
  FirmwareComparison,
  ImgToSdatResult,
  PayloadExtractExport,
  PayloadStructureExport,
  PluginRunExport,
  RemotePayloadExtractResult,
  SdatToImgResult,
  SmartUnpackResult,
  TaskCheckpoint,
  TaskSnapshot,
} from '../types/models';
import { esc, formatBytes, renderROMInfoSummary, renderWorkTreeSelectHtml } from '../ui/format';

const KNOWN_FIRMWARE_PARTS = new Set([
  'abl',
  'aop',
  'aop_config',
  'apdp',
  'apusys',
  'audio_dsp',
  'bluetooth',
  'cam_vpu',
  'cam_vpu1',
  'cam_vpu2',
  'cam_vpu3',
  'ccu',
  'cmnlib',
  'cmnlib64',
  'cpucp',
  'devcfg',
  'dpm',
  'dsp',
  'dtbo',
  'efuse',
  'featenabler',
  'frp',
  'fsc',
  'fsg',
  'gpueb',
  'gz',
  'hyp',
  'imagefv',
  'keymaster',
  'km4',
  'lk',
  'lk2',
  'logfs',
  'logo',
  'mcupm',
  'md1dsp',
  'md1img',
  'misc',
  'modem',
  'modemst1',
  'modemst2',
  'msadp',
  'multiimgoem',
  'multiimgqti',
  'mvpu_algo',
  'param',
  'persist',
  'pi_img',
  'preloader',
  'pvmfw',
  'qupfw',
  'scp',
  'sec',
  'shrm',
  'spmfw',
  'spunvm',
  'sspm',
  'storsec',
  'tee',
  'toolsfv',
  'tz',
  'tzar',
  'uefi',
  'uefisecapp',
  'vcp',
  'xbl',
  'xbl_config',
  'xbl_ramdump',
  'xbl_s',
]);

const PAYLOAD_CORE_PARTS = new Set([
  'system',
  'vendor',
  'product',
  'system_ext',
  'odm',
  'mi_ext',
  'boot',
  'init_boot',
  'vendor_boot',
]);

export type ExtractedPartitionRole = 'vendor_boot' | 'boot' | 'super' | 'vbmeta' | 'firmware' | 'filesystem';

export function classifyExtractedPartition(name: string): ExtractedPartitionRole {
  const fileName = (name.split(/[\\/]/).pop() || name).toLowerCase();
  if (/^super\.img\.\d+$/i.test(fileName)) return 'super';
  const low = fileName.replace(/\.(img|raw|bin)$/i, '');
  if (low === 'vendor_boot' || low.startsWith('vendor_boot_')) return 'vendor_boot';
  if (
    low === 'boot' ||
    low === 'init_boot' ||
    low === 'recovery' ||
    low.startsWith('boot_') ||
    low.startsWith('init_boot_') ||
    low.startsWith('recovery_')
  ) {
    return 'boot';
  }
  if (low === 'super') return 'super';
  if (low === 'vbmeta' || low.startsWith('vbmeta_')) return 'vbmeta';
  const base = low.replace(/_[ab]$/, '');
  if (KNOWN_FIRMWARE_PARTS.has(low) || KNOWN_FIRMWARE_PARTS.has(base) || base.startsWith('connsys_')) {
    return 'firmware';
  }
  return 'filesystem';
}

function renderExtractedPartitionActions(name: string, path: string, outputDir?: string): string {
  const role = classifyExtractedPartition(name);
  if (role === 'vendor_boot') {
    return `<button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-downstream-vendor-boot-unpack="${esc(path)}">拆包 vendor_boot / fstab</button>`;
  }
  if (role === 'boot') {
    return `<button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-downstream-boot-unpack="${esc(path)}">Boot 拆包</button>
      <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-downstream-root="${esc(path)}">送去 Root 注入</button>`;
  }
  if (role === 'super') {
    return `<button type="button" class="md3-btn md3-btn-filled md3-btn-sm" data-downstream-smart-unpack="${esc(path)}">穿透解包 super</button>
      <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-downstream-super="${esc(path)}">预览 super</button>`;
  }
  if (role === 'vbmeta') {
    return `<button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-inspect-partition-avb="${esc(path)}">检查 / 重签 AVB</button>`;
  }
  if (role === 'firmware') {
    return `<span class="of-badge of-badge-global">底层固件</span>${
      outputDir
        ? `<button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-result-dir="${esc(outputDir)}">打开目录</button>`
        : ''
    }`;
  }
  return `<button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-downstream-unpack="${esc(path)}">直接解包分区</button>`;
}

export function renderComparison(app: OmniForgeApp, tasks: TaskSnapshot[]): string {
  const task = tasks.find((item) => item.id === app.compareId);
  const busy = app.comparePending || task?.status === 'queued' || task?.status === 'running';
  const result = task?.status === 'succeeded' ? (task.resultData as FirmwareComparison) : undefined;
  const directory = app.compareMode === 'directory';
  const disabled = busy ? 'disabled' : '';
  const labels = { added: '新增', removed: '删除', modified: '修改' };
  const describe = (entry?: ComparisonEntry) => {
    if (!entry) return '—';
    if (entry.kind !== 'file') return `链接 → ${esc(entry.target ?? '')}`;
    const logical = entry.format === 'Sparse' ? ` · 展开 ${formatBytes(entry.logicalBytes ?? 0)}` : '';
    return `${esc(entry.format ?? '')} ${esc(entry.filesystem ?? '')} ${formatBytes(entry.bytes)}${logical}
      <br>SHA-256 ${esc(entry.sha256 ?? '')}${entry.avb ? `<br>AVB ${esc(entry.avb)}` : ''}`;
  };
  return `<div class="md3-card">
    <div class="md3-card-header"><div>
      <h2 class="md3-card-title">双包对比</h2>
      <p class="md3-card-desc">${directory ? '按相对路径与内容对比' : '按包内路径与摘要对比'}</p>
    </div></div>
    <div class="of-super-controls">
      <select class="md3-input" aria-label="对比类型" data-compare-mode ${disabled}>
        <option value="archive" ${directory ? '' : 'selected'}>小米线刷包</option>
        <option value="directory" ${directory ? 'selected' : ''}>解包目录</option>
      </select>
      <button class="md3-btn md3-btn-outlined" data-compare-swap ${disabled}>交换基准与对照</button>
      <button class="md3-btn md3-btn-filled" data-compare-run ${busy || !app.comparePaths.every(Boolean) ? 'disabled' : ''}>开始对比</button>
    </div>
    ${app.comparePaths
      .map(
        (value, i) => `<div class="of-super-controls of-compare-path">
      <button class="md3-btn md3-btn-tonal" data-compare-pick="${i}" ${disabled}>选择${i ? '对照' : '基准'}</button>
      <span class="of-prop-path">${esc(value || (directory ? '请选择分区内容目录' : '请选择 .tgz 或 .tar.gz 文件'))}</span>
    </div>`,
      )
      .join('')}
    ${busy ? `<p role="status">${esc(task?.stageText || '正在提交对比任务')} · ${Math.floor(task?.percent ?? 0)}%</p>` : ''}
    ${
      result
        ? `<p role="status">新增 ${result.added} · 删除 ${result.removed} · 修改 ${result.modified} · 相同 ${result.same}
      ${directory ? '' : ` · 分区变化 ${result.changedPartitions} / ${result.partitions}`}</p>
      ${result.leftSha256 ? `<p class="of-setting-sub of-prop-path">整包 SHA-256<br>基准　${esc(result.leftSha256)}<br>对照　${esc(result.rightSha256 ?? '')}</p>` : ''}
      <div class="of-super-controls">
        <button class="md3-btn md3-btn-outlined" data-result-dir="${esc(result.reportDir)}">打开对比报告目录</button>
        <span class="of-setting-sub">JSON / Markdown · ${result.changes?.length ? '展开条目查看两侧详情' : '条目内容一致'}</span>
      </div>
      ${result.added + result.modified + result.removed > 100 ? '<p>下方显示前 100 项变化，完整清单见报告。</p>' : ''}
      <div class="of-super-partitions of-compare-list">${(result.changes ?? [])
        .map(
          (row) => `
        <details class="of-prop-path"><summary><strong>${labels[row.status]}</strong>　${esc(row.path)}</summary>
          <p>基准　${describe(row.before)}</p><p>对照　${describe(row.after)}</p>
        </details>`,
        )
        .join('')}</div>`
        : ''
    }
  </div>`;
}

export function renderROMLookupCard(app: OmniForgeApp): string {
  const info = app.romLookupResult;
  return `
    <div class="md3-card">
      <div class="md3-card-header">
        <div>
          <h2 class="md3-card-title">机型与版本尾码速查</h2>
          <p class="md3-card-desc">离线解析机型、区域与渠道</p>
        </div>
      </div>
      <div class="of-super-controls">
        <input type="text" class="md3-input md3-mono" style="flex:1; min-width:min(100%, 240px); max-width:100%;" data-rom-lookup-input
          placeholder="例如 polaris_images_V12.5.1.0.QDGCNXM_20210707.0000.00_10.0_cn_fccb4b63b7.tgz 或 UNCMIXM"
          value="${esc(app.romLookupInput)}" />
        <button type="button" class="md3-btn md3-btn-tonal" data-action="rom-lookup">离线速查</button>
        ${info ? '<button type="button" class="md3-btn md3-btn-outlined" data-action="rom-lookup-clear">清空</button>' : ''}
      </div>
      ${
        info
          ? info.recognized
            ? renderROMInfoSummary(info, '离线解析结果')
            : '<p class="of-setting-sub" style="margin-top:8px;">未从输入中识别到已知小米机型代号、版本号或 7 位版本尾码（未知项不做猜测）。</p>'
          : ''
      }
    </div>`;
}

export function renderExtendedPrecheckCard(app: OmniForgeApp, recentWorkTree: string): string {
  const effRules = app.state!.effective.precheckRules;
  const ruleState = (id: string) => (effRules[id]?.value !== false ? '已启用' : '已关闭');
  const ruleBadge = (id: string) =>
    `<span class="of-badge ${effRules[id]?.value !== false ? 'of-badge-scheme' : 'of-badge-global'}">${id} ${ruleState(id)}</span>`;
  const workTree = app.extPcWorkTree || recentWorkTree || app.getActiveEditWorkTree?.() || '';
  const rep = app.extPcReport;
  const statusLabel = (s: string) =>
    s === 'passed' ? '通过' : s === 'warning' ? '警告' : s === 'blocked' ? '拦截' : '已关闭';

  return `
    <div class="md3-card">
      <div class="md3-card-header">
        <div>
          <h2 class="md3-card-title">扩展预检（P5–P8）</h2>
          <p class="md3-card-desc">EROFS 内核 · ARB · 三星 Knox · OTA 签名</p>
        </div>
        <div class="of-super-controls">
          ${ruleBadge('P5')} ${ruleBadge('P6')} ${ruleBadge('P7')} ${ruleBadge('P8')}
        </div>
      </div>

      <div class="of-grid-2" style="gap:12px;">
        <div class="md3-card-filled" style="padding:12px;">
          <div style="font-weight:600; margin-bottom:6px;">P5 · EROFS 压缩与目标内核兼容</div>
          <div class="of-super-controls">
            ${renderWorkTreeSelectHtml(app.partitionWorkTrees, workTree, 'data-extpc-wt-select', '从已解包分区选择…')}
            <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-extpc-pick="worktree">手动选目录</button>
            <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-extpc-pick="boot">选原包 boot/kernel</button>
            ${app.extPcBootImage ? '<button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-extpc-clear="boot">清除内核图</button>' : ''}
            ${
              app.devInfo?.kernelVersion && app.devInfo.kernelVersion !== '未读到'
                ? `<button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-action="extpc-use-adb-kernel">带入已连设备内核 (${esc(app.devInfo.kernelVersion.split(/[- ]/)[0])})</button>`
                : ''
            }
          </div>
          <p class="of-setting-sub of-prop-path" style="margin-top:4px;">分区目录　${esc(workTree || '未选择')}</p>
          <p class="of-setting-sub of-prop-path">内核镜像　${esc(app.extPcBootImage || '未选择（可手填目标内核版本）')}</p>
          <input type="text" class="md3-input md3-mono" style="width:100%; margin-top:4px;" data-extpc-field="kernelVer" placeholder="或手填目标内核版本，如 5.10.168（big pcluster 需 >= 5.13）" value="${esc(app.extPcKernelVer)}" />
        </div>

        <div class="md3-card-filled" style="padding:12px;">
          <div style="font-weight:600; margin-bottom:6px;">P6 · ARB / Rollback Index 对比</div>
          <div class="of-super-controls">
            <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-extpc-pick="baseAvb">选择原包 vbmeta/镜像</button>
            <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-extpc-pick="candAvb">选择新包 vbmeta/镜像</button>
            ${app.extPcBaseAVB || app.extPcCandAVB ? '<button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-extpc-clear="avb">清除镜像</button>' : ''}
          </div>
          <p class="of-setting-sub of-prop-path" style="margin-top:4px;">原包基线　${esc(app.extPcBaseAVB || '未选择')}</p>
          <p class="of-setting-sub of-prop-path">新包镜像　${esc(app.extPcCandAVB || '未选择')}</p>
          <input type="text" class="md3-input md3-mono" style="width:100%; margin-top:4px;" data-extpc-field="deviceArb" placeholder="设备当前 rollback 值（留空将诚实标注「未检」）" value="${esc(app.extPcDeviceARB)}" />
        </div>

        <div class="md3-card-filled" style="padding:12px;">
          <div style="font-weight:600; margin-bottom:6px;">P7 · 三星专项（Binary 位与 Knox 熔断确认）</div>
          <label style="display:flex;align-items:center;gap:6px;font-size:12.5px;margin-bottom:6px;">
            <input type="checkbox" data-extpc-field="samsungActive" ${app.extPcSamsungActive ? 'checked' : ''} />
            <span>启用三星专项检查</span>
          </label>
          <div style="display:flex; flex-direction:column; gap:6px;">
            <input type="text" class="md3-input md3-mono" data-extpc-field="samsungBase" placeholder="原包版本号/文件名（如 AP_G998BXXS9EWH1）" value="${esc(app.extPcSamsungBase)}" />
            <input type="text" class="md3-input md3-mono" data-extpc-field="samsungCand" placeholder="新包版本号/文件名（如 AP_G998BXXU8EWA1）" value="${esc(app.extPcSamsungCand)}" />
            <input type="text" class="md3-input" data-extpc-field="samsungKnox" placeholder="手动输入：我已知晓Knox熔断风险" value="${esc(app.extPcSamsungKnox)}" />
          </div>
        </div>

        <div class="md3-card-filled" style="padding:12px;">
          <div style="font-weight:600; margin-bottom:6px;">P8 · OTA ZIP 签名检查（testkey 警告）</div>
          <div class="of-super-controls">
            <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-extpc-pick="ota">选择 OTA ZIP 文件</button>
            ${app.extPcOTAZip ? '<button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-extpc-clear="ota">清除 ZIP</button>' : ''}
          </div>
          <p class="of-setting-sub of-prop-path" style="margin-top:6px;">目标 ZIP　${esc(app.extPcOTAZip || '未选择')}</p>
          <p class="of-setting-sub">检测 OTA 证书是否为 AOSP testkey。</p>
        </div>
      </div>

      <div class="of-super-controls" style="margin-top:12px;">
        <button type="button" class="md3-btn md3-btn-filled" data-action="run-extended-precheck">执行 P5–P8 扩展预检</button>
        ${rep ? `<button type="button" class="md3-btn md3-btn-outlined" data-result-dir="${esc(rep.reportDir)}">打开预检报告目录</button>` : ''}
      </div>

      ${
        rep
          ? `
        <div style="margin-top:12px;">
          <p class="${rep.blockingCount > 0 ? 'of-alert-error' : ''}">
            扩展预检结果：<strong>${rep.passed ? '无拦截项' : `存在 ${rep.blockingCount} 项拦截`}</strong> · 警告 ${rep.warningCount} 项 · 未检/无法比较 ${rep.uncomparableCount} 项
          </p>
          <div class="of-table-wrap" style="margin-top:8px;">
          <table class="of-table">
            <thead>
              <tr><th style="width:72px;">规则</th><th>检查项</th><th style="width:90px;">状态</th><th>详细结论</th></tr>
            </thead>
            <tbody>
              ${rep.rules
                .map(
                  (r) => `<tr>
                <td class="md3-mono"><strong>${esc(r.ruleId)}</strong></td>
                <td>${esc(r.name)}</td>
                <td><span class="of-badge ${r.status === 'blocked' ? 'of-badge-project' : r.status === 'warning' ? 'of-badge-global' : 'of-badge-scheme'}">${esc(statusLabel(r.status))}</span></td>
                <td>
                  ${
                    r.findings.length
                      ? `<ul style="margin:0; padding-left:16px;">${r.findings.map((f) => `<li class="of-setting-sub ${f.severity === 'blocking' ? 'of-alert-error' : ''}">${esc(f.message)}</li>`).join('')}</ul>`
                      : '<span class="of-setting-sub">无异常项</span>'
                  }
                </td>
              </tr>`,
                )
                .join('')}
            </tbody>
          </table>
          </div>
          <div class="of-setting-sub" style="margin-top:8px; display:flex; flex-direction:column; gap:4px;">
            ${rep.p5 ? `<div><strong>P5 读取详情：</strong>分区 ${esc(rep.p5.partition || '未指定')}（${esc(rep.p5.filesystem || '未指定')}）· 压缩 ${esc(rep.p5.compressor || 'none')} · pcluster ${rep.p5.pclusterBytes ?? 0} B · 目标内核 ${esc(rep.p5.kernel.versionString)}</div>` : ''}
            ${rep.p6 ? `<div><strong>P6 读取详情：</strong>原包 rollback=${esc(rep.p6.baselineRollback)} · 新包 rollback=${esc(rep.p6.candidateRollback)} · 设备当前值=${esc(rep.p6.deviceRollback)}（${rep.p6.deviceStatus === 'unchecked' ? '未检' : rep.p6.deviceStatus === 'blocked' ? '拦截' : '通过'}）</div>` : ''}
            ${rep.p7 ? `<div><strong>P7 读取详情：</strong>原包 Binary=${esc(rep.p7.baseline.found ? `${rep.p7.baseline.binaryChar}(${rep.p7.baseline.binaryLevel})` : '未读到')} · 新包 Binary=${esc(rep.p7.candidate.found ? `${rep.p7.candidate.binaryChar}(${rep.p7.candidate.binaryLevel})` : '未读到')} · Knox 手动确认=${rep.p7.knoxConfirmed ? '已确认' : '未确认'}</div>` : ''}
            ${rep.p8 ? `<div><strong>P8 读取详情：</strong>OTA ZIP=${rep.p8.isOtaZip ? '是' : '否'} · testkey=${rep.p8.testKeyDetected ? '已检出（官方 recovery 不认）' : '未检出'} · 证书数=${rep.p8.certificates?.length ?? 0}${rep.p8.certificates?.[0] ? `（首张 SHA-256 ${esc(rep.p8.certificates[0].sha256.slice(0, 16))}…）` : ''}</div>` : ''}
          </div>
        </div>
      `
          : ''
      }
    </div>`;
}

export function renderPluginHostCard(app: OmniForgeApp, tasks: TaskSnapshot[], outputRoot: string): string {
  const ws = app.pluginWorkspace;
  const plugins = ws?.plugins ?? [];
  const selected = plugins.find((p) => p.id === app.selectedPluginId && p.status === 'ready') ?? null;
  const busy = tasks.some((t) => t.kind === 'plugin_task' && (t.status === 'queued' || t.status === 'running'));
  const lastRun = tasks.find((t) => t.kind === 'plugin_task' && t.status === 'succeeded')?.resultData as
    PluginRunExport | undefined;

  return `
    <div class="md3-card">
      <div class="md3-card-header">
        <div>
          <h2 class="md3-card-title">厂商插件（协议 v${ws?.protocolVersion ?? 1}）</h2>
          <p class="md3-card-desc">三星 Odin · 华为 UPDATE.APP · OPPO OFP/OPS/OZIP</p>
        </div>
        <div class="of-super-controls">
          <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-action="plugin-refresh">扫描插件</button>
          <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="plugin-open-dir">打开 plugins 目录</button>
        </div>
      </div>
      ${ws?.pluginDirs?.length ? `<p class="of-setting-sub of-prop-path">扫描目录　${esc(ws.pluginDirs.join(' ； '))}</p>` : ''}
      ${
        plugins.length
          ? `
        <div class="of-super-partitions" style="margin-top:8px;">
          <table class="of-table">
            <thead><tr><th>插件名称与版本</th><th>格式特征与任务</th><th style="width:110px;">协议状态</th><th style="width:100px;">操作</th></tr></thead>
            <tbody>
              ${plugins
                .map((p) => {
                  const isSel = p.id === app.selectedPluginId;
                  const statusText =
                    p.status === 'ready' ? '就绪' : p.status === 'protocol_mismatch' ? '协议不匹配' : '异常';
                  const badgeCls = p.status === 'ready' ? 'of-badge-scheme' : 'of-badge-project';
                  return `<tr ${isSel ? 'style="background:var(--md-sys-color-surface-container-high);"' : ''}>
                  <td>
                    <strong>${esc(p.manifest?.name || p.fileName)}</strong>
                    ${p.manifest?.version ? `<span class="of-badge of-badge-global md3-mono">v${esc(p.manifest.version)}</span>` : ''}
                    <div class="of-setting-sub of-prop-path">${esc(p.binaryPath)}</div>
                  </td>
                  <td class="of-setting-sub">
                    ${
                      p.manifest
                        ? `
                      <div>格式：${esc(p.manifest.format_features?.join(', ') || '未声明')}</div>
                      <div>任务：${esc(p.manifest.supported_tasks?.join(', ') || '任意')}</div>
                    `
                        : `[${esc(p.errorCode || 'OF-6001')}] ${esc(p.errorMessage || '探测失败')}`
                    }
                  </td>
                  <td><span class="of-badge ${badgeCls}">${esc(statusText)}</span></td>
                  <td>
                    ${
                      p.status === 'ready'
                        ? `<button type="button" class="md3-btn ${isSel ? 'md3-btn-filled' : 'md3-btn-tonal'} md3-btn-sm" data-plugin-select="${esc(p.id)}">${isSel ? '已选中' : '选中'}</button>`
                        : `<span class="of-setting-sub">已拦截</span>`
                    }
                  </td>
                </tr>`;
                })
                .join('')}
            </tbody>
          </table>
        </div>
      `
          : '<p class="of-setting-sub" style="margin-top:6px;">plugins/ 目录暂无插件，放入 .exe 后扫描。</p>'
      }

      ${
        selected
          ? (() => {
              const pid = (selected.id || selected.fileName || '').toLowerCase();
              const presets: { label: string; task: string; json: string }[] = pid.includes('samsung')
                ? [
                    { label: '体检 Odin tar.md5', task: 'inspect', json: '{"verify": true}' },
                    { label: '解包并自动解压 LZ4', task: 'unpack', json: '{"verify": true, "decompress_lz4": true}' },
                    { label: '回打包 tar.md5', task: 'repack', json: '{"compress_lz4": false}' },
                  ]
                : pid.includes('huawei')
                  ? [
                      { label: '体检 UPDATE.APP', task: 'inspect', json: '{"verify_crc": true}' },
                      { label: '解包全部分区', task: 'unpack', json: '{"verify_crc": true}' },
                      { label: '封装 UPDATE.APP', task: 'repack', json: '{}' },
                    ]
                  : pid.includes('oppo')
                    ? [
                        { label: '识别 OFP/OPS/OZIP 结构', task: 'inspect', json: '{}' },
                        { label: '解密解包并生成 super_map', task: 'unpack', json: '{"verify": true}' },
                        { label: '校验/重组导出', task: 'repack', json: '{}' },
                      ]
                    : [
                        { label: '默认体检 (verify)', task: 'inspect', json: '{"verify": true}' },
                        { label: '默认解包', task: 'unpack', json: '{}' },
                      ];
              return `
        <div class="md3-card-filled" style="margin-top:10px; padding:12px;">
          <div style="font-weight:600; margin-bottom:6px;">执行插件任务：${esc(selected.manifest?.name || selected.fileName)}</div>
          ${
            selected.manifest?.supported_tasks?.length
              ? `
            <div class="of-super-controls" style="margin-bottom:6px;">
              <span class="of-setting-sub">任务类型：</span>
              ${selected.manifest.supported_tasks.map((t) => `<button type="button" class="md3-btn ${app.pluginTaskType.trim() === t ? 'md3-btn-filled' : 'md3-btn-tonal'} md3-btn-sm" data-plugin-task="${esc(t)}">${esc(t)}</button>`).join('')}
            </div>`
              : ''
          }
          <div class="of-super-controls" style="margin-bottom:8px;">
            <span class="of-setting-sub">常用场景预设：</span>
            ${presets.map((pr) => `<button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-plugin-preset-task="${esc(pr.task)}" data-plugin-preset-json="${esc(pr.json)}">${esc(pr.label)}</button>`).join('')}
          </div>
          <div class="of-super-controls">
            <input type="text" class="md3-input md3-mono" style="width:min(100%, 140px); max-width:100%;" data-plugin-field="taskType" placeholder="task_type (如 unpack)" value="${esc(app.pluginTaskType)}" />
            <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="plugin-pick-input">选择输入文件</button>
            <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="plugin-pick-dir">选择输入目录</button>
            <input type="text" class="md3-input md3-mono" style="flex:1; min-width:min(100%, 200px); max-width:100%;" data-plugin-field="paramsJson" placeholder='可选 JSON 参数，如 {"verify": true}' value="${esc(app.pluginParamsJson)}" />
            <button type="button" class="md3-btn md3-btn-filled md3-btn-sm" data-action="plugin-run" ${app.pluginInputPath && app.pluginTaskType.trim() && !busy ? '' : 'disabled'}>运行插件任务</button>
          </div>
          <p class="of-setting-sub of-prop-path" style="margin-top:6px;">输入路径　${esc(app.pluginInputPath || '未选择')} · 输出目录：${esc(outputRoot)}</p>
        </div>`;
            })()
          : ''
      }

      ${
        lastRun
          ? `
        <div class="md3-card-filled" style="margin-top:10px; padding:10px 12px;">
          <div style="display:flex; justify-content:space-between; align-items:center; flex-wrap:wrap; gap:8px;">
            <span>最近插件任务完成 · <strong>${esc(lastRun.pluginName)}</strong>（${esc(lastRun.taskType)}）· 产出 ${lastRun.result.artifacts.length} 项 · 耗时 ${lastRun.elapsedMs} ms${lastRun.result.summary ? ` · ${esc(lastRun.result.summary)}` : ''}</span>
            <div class="of-super-controls">
              <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-result-dir="${esc(lastRun.outputDir)}">打开产物目录</button>
              <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-result-dir="${esc(lastRun.reportDir)}">打开报告</button>
            </div>
          </div>
          ${
            lastRun.result.artifacts.length
              ? `
            <div class="of-super-partitions" style="max-height:190px; margin-top:8px;">
              <table class="of-table">
                <thead><tr><th>产出文件</th><th>直接送入下游工作台</th></tr></thead>
                <tbody>
                  ${lastRun.result.artifacts
                    .slice(0, 60)
                    .map((art) => {
                      const base = (art.split(/[\\/]/).pop() || art).toLowerCase();
                      const isImg = base.endsWith('.img') || base.endsWith('.raw') || base.endsWith('.bin');
                      return `<tr>
                      <td class="md3-mono of-prop-path">${esc(art.split(/[\\/]/).pop() || art)}</td>
                      <td>
                        <div class="of-super-controls">
                          ${isImg ? renderExtractedPartitionActions(base, art, lastRun.outputDir) : '<span class="of-setting-sub">—</span>'}
                        </div>
                      </td>
                    </tr>`;
                    })
                    .join('')}
                </tbody>
              </table>
            </div>`
              : ''
          }
        </div>`
          : ''
      }
    </div>`;
}

export function renderPayloadCard(app: OmniForgeApp, tasks: TaskSnapshot[], outputRoot: string): string {
  const mode = app.payloadMode || 'local';
  const busyExtract = tasks.some(
    (t) =>
      (t.kind === 'payload_extract' || t.kind === 'payload_remote_extract' || t.kind === 'smart_unpack') &&
      (t.status === 'queued' || t.status === 'running'),
  );
  const busyStruct = tasks.some(
    (t) => t.kind === 'payload_generate' && (t.status === 'queued' || t.status === 'running'),
  );
  const lastExtract = tasks.find((t) => t.kind === 'payload_extract' && t.status === 'succeeded')?.resultData as
    PayloadExtractExport | undefined;
  const lastRemoteExtract = tasks.find((t) => t.kind === 'payload_remote_extract' && t.status === 'succeeded')
    ?.resultData as RemotePayloadExtractResult | undefined;
  const lastSmartLocal = tasks
    .filter((t) => t.kind === 'smart_unpack' && t.status === 'succeeded' && t.resultData)
    .map((t) => t.resultData as SmartUnpackResult)
    .find((r) => r.origin === 'payload');
  const lastSmartRemote = tasks
    .filter((t) => t.kind === 'smart_unpack' && t.status === 'succeeded' && t.resultData)
    .map((t) => t.resultData as SmartUnpackResult)
    .find((r) => r.origin === 'remote_payload' || r.origin === 'payload_remote');
  const lastStruct = tasks.find((t) => t.kind === 'payload_generate' && t.status === 'succeeded')?.resultData as
    PayloadStructureExport | undefined;
  const insp = mode === 'remote' ? app.payloadRemoteInspect : app.payloadInspect;
  const selectedSet = mode === 'remote' ? app.payloadRemoteSelectedParts : app.payloadSelectedParts;

  const renderRemoteSection = () => `
    <div class="md3-card-filled" style="margin-top:8px; padding:12px 14px;">
      <div style="display:flex; justify-content:space-between; align-items:center; flex-wrap:wrap; gap:8px; margin-bottom:8px;">
        <div>
          <strong>远程 HTTP Range 单分区直提</strong>
          <span class="of-badge of-badge-scheme" style="margin-left:6px;">免下整包</span>
        </div>
        <span class="of-setting-sub">按 Range 分段直提并支持一键穿透解包</span>
      </div>
      <div class="of-super-controls">
        <input type="url" class="md3-input md3-mono" style="flex:1; min-width:min(100%, 240px); max-width:100%;" data-payload-field="remoteUrl"
          placeholder="粘贴支持 Range 的 http(s):// OTA ZIP 或 payload.bin 直链…" value="${esc(app.payloadRemoteUrl)}" />
        <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-action="payload-remote-probe" ${app.payloadRemoteUrl.trim() && !app.payloadRemoteProbing ? '' : 'disabled'}>
          ${app.payloadRemoteProbing ? '正在远程探测…' : '远程探测分区清单'}
        </button>
        <button type="button" class="md3-btn md3-btn-filled md3-btn-sm" data-action="payload-remote-extract-unpack"
          ${insp && !insp.isIncremental && selectedSet.size > 0 && !busyExtract ? '' : 'disabled'}>提取并直接解包所选分区 (${selectedSet.size})</button>
        <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="payload-remote-extract"
          ${insp && !insp.isIncremental && selectedSet.size > 0 && !busyExtract ? '' : 'disabled'}>仅提取 .img (${selectedSet.size})</button>
      </div>
    </div>

    ${
      insp
        ? `
      <div class="md3-card-filled" style="margin-top:8px; padding:10px 12px;">
        <div style="display:flex; flex-wrap:wrap; gap:10px; font-size:12.5px; margin-bottom:6px;">
          <span><strong>CrAU v${insp.formatVersion}</strong>（块 ${insp.blockSize} B）</span>
          <span>远端体积：<strong>${formatBytes(insp.fileSize)}</strong></span>
          <span>安全补丁：${esc(insp.securityPatchLevel)}</span>
          <span>类型：${insp.isIncremental ? '增量 OTA（拦截）' : '全量 OTA'}</span>
          <span>共 ${insp.partitions.length} 个分区（展开 ${formatBytes(insp.totalExtractedBytes)}）</span>
        </div>
        <div class="of-super-controls" style="margin-bottom:6px;">
          <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-action="payload-select-core">勾选核心可改分区</button>
          <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-action="payload-remote-boot-only">仅选 boot / init_boot / vendor_boot</button>
          <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="payload-select-all">全选分区</button>
          <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="payload-select-none">全不选</button>
          <input type="text" class="md3-input md3-mono" style="flex:1; min-width:min(100%, 180px); max-width:100%;" data-payload-field="xzTool" placeholder="可选：外部 xz.exe 路径（默认纯 Go）" value="${esc(app.payloadXZToolPath)}" />
          <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="payload-pick-xz">浏览 xz.exe</button>
        </div>
        <div class="of-super-partitions" style="max-height:240px;">
          <table class="of-table">
            <thead><tr><th>选</th><th>分区名</th><th>大小</th><th>操作数 / 编码</th><th>清单 SHA-256</th></tr></thead>
            <tbody>
              ${insp.partitions
                .map(
                  (p) => `
                <tr>
                  <td><input type="checkbox" data-payload-part="${esc(p.name)}" ${selectedSet.has(p.name) ? 'checked' : ''} /></td>
                  <td class="md3-mono"><strong>${esc(p.name)}</strong></td>
                  <td>${formatBytes(p.sizeBytes)}</td>
                  <td class="of-setting-sub">${p.opCount} · ${esc(p.codecs.join(', '))}</td>
                  <td class="md3-mono of-setting-sub">${esc(p.declaredSha256 ? p.declaredSha256.slice(0, 16) + '…' : '未声明')}</td>
                </tr>
              `,
                )
                .join('')}
            </tbody>
          </table>
        </div>
      </div>
    `
        : ''
    }

    ${lastSmartRemote && app.renderSmartUnpackResultCard ? app.renderSmartUnpackResultCard(lastSmartRemote, '远程 OTA 一键提取并解包完成') : ''}

    ${
      lastRemoteExtract
        ? (() => {
            const savedPct =
              lastRemoteExtract.archiveTotalBytes > 0
                ? Math.max(0, (1 - lastRemoteExtract.httpBytesTransferred / lastRemoteExtract.archiveTotalBytes) * 100)
                : 0;
            return `
      <div class="md3-card-filled" style="margin-top:8px; padding:10px 12px;">
        <div style="display:flex; justify-content:space-between; align-items:center; flex-wrap:wrap; gap:8px;">
          <div>
            <strong>远程 HTTP Range 单分区提取完成</strong>
            <span class="of-risk-pill of-risk-low" style="margin-left:6px;">
              实传 ${formatBytes(lastRemoteExtract.httpBytesTransferred)} / 远端整包 ${formatBytes(lastRemoteExtract.archiveTotalBytes)}（节省 ${savedPct.toFixed(1)}% 流量 · ${lastRemoteExtract.httpRequests} 次请求）
            </span>
          </div>
          <div class="of-super-controls">
            ${lastRemoteExtract.partitions?.length ? `<button type="button" class="md3-btn md3-btn-filled md3-btn-sm" data-action="payload-batch-unpack-extracted" data-payload-origin="remote" ${busyExtract ? 'disabled' : ''}>一键批量解包全部已提取分区</button>` : ''}
            <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-result-dir="${esc(lastRemoteExtract.outputDir)}">打开提取分区目录</button>
            ${lastRemoteExtract.reportDir ? `<button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-result-dir="${esc(lastRemoteExtract.reportDir)}">打开报告</button>` : ''}
          </div>
        </div>
        ${
          lastRemoteExtract.partitions?.length
            ? `
          <div class="of-super-partitions" style="max-height:190px; margin-top:8px;">
            <table class="of-table">
              <thead><tr><th>分区</th><th>体积 / 吞吐</th><th>SHA-256</th><th>直达下一步</th></tr></thead>
              <tbody>
                ${lastRemoteExtract.partitions
                  .map(
                    (p) => `<tr>
                    <td class="md3-mono"><strong>${esc(p.name)}</strong></td>
                    <td class="of-setting-sub">${formatBytes(p.sizeBytes)} · ${p.throughputMbs.toFixed(1)} MB/s</td>
                    <td class="md3-mono of-setting-sub">${esc(p.actualSha256.slice(0, 14))}…</td>
                    <td>
                      <div class="of-super-controls">
                        ${renderExtractedPartitionActions(p.name, p.outputPath, lastRemoteExtract.outputDir)}
                      </div>
                    </td>
                  </tr>`,
                  )
                  .join('')}
              </tbody>
            </table>
          </div>`
            : ''
        }
      </div>`;
          })()
        : ''
    }
  `;

  return `
    <div class="md3-card">
      <div class="md3-card-header">
        <div>
          <h3 class="md3-card-title">OTA payload.bin</h3>
          <p class="of-setting-sub">本地提取与一键解包 / 远程 HTTP Range 单分区直提</p>
        </div>
        <div class="of-seg-tabs" role="tablist" aria-label="payload 模式切换">
          <button type="button" role="tab" aria-selected="${mode === 'local'}" class="of-seg-tab ${mode === 'local' ? 'active' : ''}" data-payload-mode="local">本地 payload.bin / ZIP</button>
          <button type="button" role="tab" aria-selected="${mode === 'remote'}" class="of-seg-tab ${mode === 'remote' ? 'active' : ''}" data-payload-mode="remote">远程 URL 单分区直提 (HTTP Range)</button>
        </div>
      </div>

      ${
        mode === 'remote'
          ? renderRemoteSection()
          : `
        <div class="of-super-controls">
          <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="payload-pick">选择 payload.bin / OTA ZIP</button>
          <button type="button" class="md3-btn md3-btn-filled md3-btn-sm" data-action="payload-extract-unpack" ${insp && !insp.isIncremental && selectedSet.size > 0 && !busyExtract ? '' : 'disabled'}>提取并直接解包所选分区 (${selectedSet.size})</button>
          <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="payload-extract" ${insp && !insp.isIncremental && selectedSet.size > 0 && !busyExtract ? '' : 'disabled'}>仅提取 .img (${selectedSet.size})</button>
          <span class="of-setting-sub of-prop-path" style="flex:1;">输入包：${esc(app.payloadInputPath || '未选择')} · 输出目录：${esc(outputRoot)}</span>
        </div>

        ${
          insp
            ? `
          <div class="md3-card-filled" style="margin-top:8px; padding:10px 12px;">
            <div style="display:flex; flex-wrap:wrap; gap:10px; font-size:12.5px; margin-bottom:6px;">
              <span><strong>CrAU v${insp.formatVersion}</strong>（块 ${insp.blockSize} B）</span>
              <span>容器：${insp.containerKind === 'ota_zip' ? 'OTA ZIP（零拷贝直读）' : '独立 payload.bin'}</span>
              <span>安全补丁：${esc(insp.securityPatchLevel)}</span>
              <span>类型：${insp.isIncremental ? '增量 OTA（需原厂基线，当前拦截）' : '全量 OTA'}</span>
              <span>共 ${insp.partitions.length} 个分区（展开 ${formatBytes(insp.totalExtractedBytes)}）</span>
            </div>
            <div class="of-super-controls" style="margin-bottom:6px;">
              <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-action="payload-select-core">勾选核心可改分区</button>
              <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="payload-select-all">全选分区</button>
              <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="payload-select-none">全不选</button>
              <input type="text" class="md3-input md3-mono" style="flex:1; min-width:min(100%, 200px); max-width:100%;" data-payload-field="xzTool" placeholder="可选：外部原生 xz.exe 路径（留空默认纯 Go XZ 解码）" value="${esc(app.payloadXZToolPath)}" />
              <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="payload-pick-xz">浏览 xz.exe</button>
              ${app.payloadXZToolPath ? '<button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="payload-clear-xz">清空</button>' : ''}
            </div>
            <div class="of-super-partitions" style="max-height:220px;">
              <table class="of-table">
                <thead><tr><th>选</th><th>分区名</th><th>大小</th><th>操作数 / 编码</th><th>清单 SHA-256</th></tr></thead>
                <tbody>
                  ${insp.partitions
                    .map(
                      (p) => `
                    <tr>
                      <td><input type="checkbox" data-payload-part="${esc(p.name)}" ${selectedSet.has(p.name) ? 'checked' : ''} /></td>
                      <td class="md3-mono">${esc(p.name)}</td>
                      <td>${formatBytes(p.sizeBytes)}</td>
                      <td class="of-setting-sub">${p.opCount} · ${esc(p.codecs.join(', '))}</td>
                      <td class="md3-mono of-setting-sub">${esc(p.declaredSha256 ? p.declaredSha256.slice(0, 16) + '…' : '未声明')}</td>
                    </tr>
                  `,
                    )
                    .join('')}
                </tbody>
              </table>
            </div>
          </div>
        `
            : ''
        }

        ${lastSmartLocal && app.renderSmartUnpackResultCard ? app.renderSmartUnpackResultCard(lastSmartLocal, 'OTA payload.bin 一键提取并解包完成') : ''}

        ${
          lastExtract
            ? `
          <div class="md3-card-filled" style="margin-top:8px; padding:10px 12px;">
            <div style="display:flex; justify-content:space-between; align-items:center; flex-wrap:wrap; gap:8px;">
              <span><strong>payload.bin 提取完成</strong> · ${lastExtract.report.partitions.length} 个分区全部 SHA-256 校验通过 · XZ 路径：<code>${esc(lastExtract.report.xzDecoderMode)}</code> · 平均吞吐 ${lastExtract.report.overallThroughputMbs.toFixed(1)} MB/s</span>
              <div class="of-super-controls">
                ${lastExtract.report.partitions.length ? `<button type="button" class="md3-btn md3-btn-filled md3-btn-sm" data-action="payload-batch-unpack-extracted" data-payload-origin="local" ${busyExtract ? 'disabled' : ''}>一键批量解包全部已提取分区</button>` : ''}
                <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-result-dir="${esc(lastExtract.outputDir)}">打开提取分区目录</button>
                <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-result-dir="${esc(lastExtract.reportDir)}">打开提取报告</button>
              </div>
            </div>
            ${
              lastExtract.report.partitions.length
                ? `
              <div class="of-super-partitions" style="max-height:200px; margin-top:8px;">
                <table class="of-table">
                  <thead><tr><th>分区</th><th>体积 / 吞吐</th><th>SHA-256</th><th>直达下一步</th></tr></thead>
                  <tbody>
                    ${lastExtract.report.partitions
                      .map(
                        (p) => `<tr>
                        <td class="md3-mono"><strong>${esc(p.name)}</strong></td>
                        <td class="of-setting-sub">${formatBytes(p.sizeBytes)} · ${p.throughputMbs.toFixed(1)} MB/s</td>
                        <td class="md3-mono of-setting-sub">${esc(p.actualSha256.slice(0, 14))}…</td>
                        <td>
                          <div class="of-super-controls">
                            ${renderExtractedPartitionActions(p.name, p.outputPath, lastExtract.outputDir)}
                          </div>
                        </td>
                      </tr>`,
                      )
                      .join('')}
                  </tbody>
                </table>
              </div>`
                : ''
            }
          </div>
        `
            : ''
        }

        <div class="md3-card-filled" style="margin-top:10px; padding:10px 12px;">
          <div style="font-weight:600; margin-bottom:4px;">payload.bin 结构封装（无厂商签名）</div>
          <p style="font-size:12.5px; color:var(--md-sys-color-error); margin-bottom:6px;">仅封装 CrAU v2 测试结构，不含厂商签名。</p>
          <div class="of-super-controls">
            <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="payload-pick-struct">选择待封装分区镜像 (${app.payloadStructInputs.length})</button>
            ${app.payloadStructInputs.length ? '<button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="payload-clear-struct">清空列表</button>' : ''}
            <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-action="payload-generate-struct" ${app.payloadStructInputs.length > 0 && !busyStruct ? '' : 'disabled'}>生成无签名结构 payload.bin</button>
          </div>
          ${
            app.payloadStructInputs.length
              ? `
            <div class="of-super-controls" style="margin-top:6px;">
              ${app.payloadStructInputs
                .map(
                  (fp, idx) => `
                <span class="of-chip md3-mono" style="gap:6px;">
                  <span>${esc(fp.split(/[\\/]/).pop() || fp)}</span>
                  <button type="button" style="border:none;background:transparent;color:inherit;cursor:pointer;padding:0 2px;font-weight:700;" data-payload-rm-struct="${idx}" title="移除">×</button>
                </span>
              `,
                )
                .join('')}
            </div>`
              : ''
          }
          ${
            lastStruct
              ? `
            <div style="margin-top:6px;">
              <span class="of-setting-sub">已生成结构 payload.bin（${lastStruct.result.partitionCount} 分区 · ${formatBytes(lastStruct.result.outputSize)} · 回读通过 · 未签名）</span>
              <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" style="margin-left:8px;" data-result-dir="${esc(lastStruct.outputDir)}">打开结构产物目录</button>
            </div>`
              : ''
          }
        </div>
      `
      }
    </div>`;
}

export function renderSdatCard(app: OmniForgeApp, tasks: TaskSnapshot[], outputRoot: string): string {
  const busyToImg = tasks.some(
    (t) =>
      (t.kind === 'sdat_to_img' || t.kind === 'sdat_zip_batch' || t.kind === 'smart_unpack') &&
      (t.status === 'queued' || t.status === 'running'),
  );
  const busyToSdat = tasks.some((t) => t.kind === 'img_to_sdat' && (t.status === 'queued' || t.status === 'running'));
  const lastToImg = tasks.find((t) => t.kind === 'sdat_to_img' && t.status === 'succeeded')?.resultData as
    SdatToImgResult | undefined;
  const lastSmartSdat = tasks
    .filter(
      (t) => (t.kind === 'smart_unpack' || t.kind === 'sdat_zip_batch') && t.status === 'succeeded' && t.resultData,
    )
    .map((t) => t.resultData as SmartUnpackResult)
    .find((r) => r.origin === 'sdat' || r.origin === 'sdat_zip');
  const lastToSdat = tasks.find((t) => t.kind === 'img_to_sdat' && t.status === 'succeeded')?.resultData as
    ImgToSdatResult | undefined;
  const srcMode = app.sdatSourceMode || 'files';
  const tl = app.sdatTransferInfo;
  const zipSelected = app.sdatZipSelectedParts ?? new Set<string>();

  const canRunSdatToImg = !busyToImg && Boolean(app.sdatTransferPath && app.sdatDataPath);
  const canRunSdatZipBatch = !busyToImg && Boolean(app.sdatZipPath && zipSelected.size > 0);

  return `
    <div class="md3-card">
      <div class="md3-card-header">
        <div>
          <h2 class="md3-card-title">sdat2img / img2sdat</h2>
          <p class="md3-card-desc">.new.dat / .new.dat.br / ZIP 双向转换</p>
        </div>
        <div class="of-super-controls">
          <input type="text" class="md3-input md3-mono" style="width:min(100%, 240px); max-width:100%; height:32px;" data-sdat-field="brotliTool"
            placeholder="可选：外部 brotli.exe 路径" value="${esc(app.sdatBrotliPath)}" />
          <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="sdat-pick-brotli">浏览 brotli.exe</button>
          ${app.sdatBrotliPath ? '<button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="sdat-clear-brotli">清空</button>' : ''}
        </div>
      </div>

      <p class="of-setting-sub of-prop-path" style="margin:0 0 12px;">默认输出目录：${esc(outputRoot)}</p>

      <div class="of-grid-2">
        <div class="md3-card-filled" style="display:flex; flex-direction:column; gap:10px;">
          <div style="display:flex; justify-content:space-between; align-items:center; flex-wrap:wrap; gap:8px;">
            <div>
              <strong style="font-size:14.5px;">sdat2img（→ Raw .img）</strong>
            </div>
            <div class="of-seg-tabs">
              <button type="button" class="of-seg-tab ${srcMode === 'files' ? 'active' : ''}" data-sdat-src-mode="files">独立文件</button>
              <button type="button" class="of-seg-tab ${srcMode === 'zip' ? 'active' : ''}" data-sdat-src-mode="zip">卡刷包 ZIP</button>
            </div>
          </div>

          ${
            srcMode === 'files'
              ? `
            <div class="of-super-controls">
              <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-action="sdat-pick-transfer">选择 .transfer.list</button>
              <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="sdat-pick-data">选择 .new.dat / .new.dat.br</button>
            </div>
            <div class="of-setting-sub of-prop-path">transfer.list：${esc(app.sdatTransferPath || '未选择')}</div>
            <div class="of-setting-sub of-prop-path">数据文件：${esc(app.sdatDataPath || '未选择（选完 transfer.list 会尝试自动匹配）')}</div>
            ${
              tl
                ? `
              <div style="padding:8px 10px; border-radius:9px; background:var(--md-sys-color-surface-container-low); border:1px solid rgba(var(--md-sys-rgb-on-surface),0.08); font-size:12px;">
                <div><strong>Transfer List v${tl.version}</strong> · 总块数 ${tl.totalBlocks.toLocaleString()} · 预计输出 <strong>${formatBytes(tl.outputBytes)}</strong></div>
                <div class="of-setting-sub" style="margin-top:2px;">指令 ${tl.commandCount} 条 · new ${tl.newBlockCount.toLocaleString()} · zero ${tl.zeroBlockCount.toLocaleString()} · erase ${tl.eraseBlockCount.toLocaleString()} ${tl.isBrotli ? '· <strong style="color:var(--md-sys-color-primary);">Brotli (.br)</strong>' : ''}</div>
              </div>
            `
                : ''
            }
          `
              : `
            <div class="of-super-controls">
              <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-action="sdat-pick-zip">选择卡刷包 ZIP</button>
              ${
                app.sdatZipPartitions.length
                  ? `
                <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="sdat-zip-select-all">全选分区</button>
                <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="sdat-zip-select-none">全不选</button>
              `
                  : ''
              }
            </div>
            <div class="of-setting-sub of-prop-path">卡刷包 ZIP：${esc(app.sdatZipPath || '未选择')}</div>
            ${
              app.sdatZipPartitions.length
                ? `
              <div class="of-super-controls" style="padding:8px 10px; border-radius:9px; background:var(--md-sys-color-surface-container-low); border:1px solid rgba(var(--md-sys-rgb-on-surface),0.08);">
                ${app.sdatZipPartitions
                  .map(
                    (p) => `
                  <label style="display:inline-flex; align-items:center; gap:5px; font-size:12.5px; cursor:pointer; padding:2px 6px;">
                    <input type="checkbox" data-sdat-zip-part-cb="${esc(p)}" ${zipSelected.has(p) ? 'checked' : ''} />
                    <span class="md3-mono">${esc(p)}</span>
                  </label>
                `,
                  )
                  .join('')}
              </div>
            `
                : ''
            }
            ${app.sdatZipPath && !app.sdatZipPartitions.length ? '<div class="of-setting-sub" style="color:var(--of-warn);">未在该 ZIP 中扫描到 *.transfer.list 块级分区。</div>' : ''}
          `
          }

          ${
            srcMode === 'zip'
              ? `
            <div class="of-super-controls">
              <button type="button" class="md3-btn md3-btn-filled" data-action="sdat-zip-batch-unpack" ${canRunSdatZipBatch ? '' : 'disabled'}>
                ${busyToImg ? '正在批量转换并解包…' : `批量转换并直接解包所选分区 (${zipSelected.size})`}
              </button>
              <button type="button" class="md3-btn md3-btn-outlined" data-action="sdat-zip-batch-img" ${canRunSdatZipBatch ? '' : 'disabled'}>
                仅批量转换为 .img (${zipSelected.size})
              </button>
            </div>
          `
              : `
            <button type="button" class="md3-btn md3-btn-filled" data-action="sdat-to-img-run" ${canRunSdatToImg ? '' : 'disabled'}>
              ${busyToImg ? '正在转换为 Raw .img…' : '执行 sdat2img（输出 Raw .img）'}
            </button>
          `
          }

          ${lastSmartSdat && app.renderSmartUnpackResultCard ? app.renderSmartUnpackResultCard(lastSmartSdat, '卡刷包 sdat 批量转换与解包完成') : ''}

          ${
            lastToImg
              ? (() => {
                  const outDir = lastToImg.outputDir || lastToImg.outputPath.replace(/[\\/][^\\/]+$/, '');
                  return `
            <div style="padding:10px 12px; border-radius:10px; background:var(--md-sys-color-surface-container-low); border:1px solid rgba(var(--md-sys-rgb-on-surface),0.09);">
              <div style="font-weight:600; font-size:13px;">sdat2img 转换完成 · ${esc(lastToImg.partition)} (${formatBytes(lastToImg.outputBytes)})</div>
              <div class="of-setting-sub md3-mono of-prop-path" style="margin:4px 0;">${esc(lastToImg.outputPath)}</div>
              <div class="of-setting-sub md3-mono" style="font-size:11px; margin-bottom:8px;">SHA-256 ${esc(lastToImg.sha256.slice(0, 20))}… · 写入 ${lastToImg.blocksWritten.toLocaleString()} 块</div>
              <div class="of-super-controls">
                <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-downstream-unpack="${esc(lastToImg.outputPath)}">直接解包此分区</button>
                ${outDir ? `<button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-result-dir="${esc(outDir)}">打开输出目录</button>` : ''}
              </div>
            </div>`;
                })()
              : ''
          }
        </div>

        <div class="md3-card-filled" style="display:flex; flex-direction:column; gap:10px;">
          <div>
            <strong style="font-size:14.5px;">img2sdat（→ v4 .new.dat）</strong>
          </div>

          <div class="of-super-controls">
            <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-action="img2sdat-pick-img">选择 Raw .img 镜像</button>
            <input type="text" class="md3-input md3-mono" style="width:min(100%, 160px); max-width:100%;" data-sdat-field="imgPartition"
              placeholder="分区名（如 system）" value="${esc(app.imgToSdatPartition)}" />
          </div>
          <div class="of-setting-sub of-prop-path">源镜像：${esc(app.imgToSdatInputPath || '未选择')}</div>

          <label style="display:flex; align-items:center; gap:7px; font-size:12.5px; cursor:pointer;">
            <input type="checkbox" data-sdat-field="compressBrotli" ${app.imgToSdatBrotli ? 'checked' : ''} />
            <span>同时调用 Brotli 压缩输出 <code>.new.dat.br</code>（需系统 PATH 或上方指定 <code>brotli.exe</code>）</span>
          </label>

          <button type="button" class="md3-btn md3-btn-filled" data-action="img-to-sdat-run" ${app.imgToSdatInputPath && app.imgToSdatPartition.trim() && !busyToSdat ? '' : 'disabled'}>
            ${busyToSdat ? '正在封装 sdat v4…' : '执行 img2sdat（生成 v4 .new.dat）'}
          </button>

          ${
            lastToSdat
              ? (() => {
                  const outDir = lastToSdat.outputDir || lastToSdat.transferListPath.replace(/[\\/][^\\/]+$/, '');
                  return `
            <div style="padding:10px 12px; border-radius:10px; background:var(--md-sys-color-surface-container-low); border:1px solid rgba(var(--md-sys-rgb-on-surface),0.09);">
              <div style="font-weight:600; font-size:13px;">img2sdat 封装完成 · ${esc(lastToSdat.partition)}</div>
              <div class="of-setting-sub" style="margin:4px 0;">总块数 ${lastToSdat.totalBlocks.toLocaleString()} · 非零块 ${lastToSdat.nonZeroBlocks.toLocaleString()} · 体积 ${formatBytes(lastToSdat.outputBytes)}</div>
              <div class="of-setting-sub md3-mono of-prop-path" style="font-size:11px;">${esc(lastToSdat.transferListPath)}</div>
              <div class="of-setting-sub md3-mono of-prop-path" style="font-size:11px;">${esc(lastToSdat.brotliPath || lastToSdat.newDatPath)}</div>
              ${outDir ? `<div class="of-super-controls" style="margin-top:8px;"><button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-result-dir="${esc(outDir)}">打开输出目录</button></div>` : ''}
            </div>`;
                })()
              : ''
          }
        </div>
      </div>
    </div>`;
}

export function renderCheckpointAndAuditCard(app: OmniForgeApp): string {
  const resumableCount = app.taskCheckpoints.filter((c) => c.status === 'interrupted' || c.status === 'failed').length;
  const statusLabel = (s: TaskCheckpoint['status']) => {
    if (s === 'interrupted') return '已中断 · 可断点续做';
    if (s === 'failed') return '失败 · 可断点重试';
    if (s === 'in_progress') return '进行中';
    return '已完成';
  };
  return `
    <div class="md3-card">
      <div class="md3-card-header">
        <div>
          <h3 class="md3-card-title">断点续做与操作留痕</h3>
        </div>
        <div class="of-super-controls">
          <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="cp-refresh">刷新检查点 (${app.taskCheckpoints.length})</button>
          <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="cp-clear-done">清除已完成</button>
          <button type="button" class="md3-btn ${app.showProjectAudit ? 'md3-btn-filled' : 'md3-btn-tonal'} md3-btn-sm" data-action="audit-toggle">${app.showProjectAudit ? '收起操作留痕' : '查看操作留痕'}</button>
        </div>
      </div>

      ${resumableCount > 0 ? `<p style="color:var(--md-sys-color-primary); font-size:12.5px; margin-top:6px;">发现 ${resumableCount} 个未完成断点任务，点击「断点续做」将核验磁盘已有成品并跳过已完成步骤。</p>` : ''}

      ${
        app.taskCheckpoints.length
          ? `
        <div class="of-super-partitions" style="max-height:220px; margin-top:8px;">
          <table class="of-table">
            <thead><tr><th>任务</th><th>进度</th><th>状态</th><th>操作</th></tr></thead>
            <tbody>
              ${app.taskCheckpoints
                .map(
                  (cp) => `
                <tr>
                  <td>
                    <div><strong>${esc(cp.title)}</strong></div>
                    <div class="of-setting-sub of-prop-path">${esc(cp.outputDir)}</div>
                    ${cp.lastError ? `<div class="of-setting-sub" style="color:var(--md-sys-color-error);">${esc(cp.lastError)}</div>` : ''}
                  </td>
                  <td class="md3-mono">${cp.completedCount} / ${cp.totalCount} (${cp.percent.toFixed(0)}%)${cp.resumedTimes > 0 ? ` · 续${cp.resumedTimes}次` : ''}</td>
                  <td>${esc(statusLabel(cp.status))}</td>
                  <td>
                    <div class="of-super-controls">
                      ${cp.status === 'interrupted' || cp.status === 'failed' ? `<button type="button" class="md3-btn md3-btn-filled md3-btn-sm" data-cp-resume="${esc(cp.id)}">断点续做</button>` : ''}
                      <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-result-dir="${esc(cp.outputDir)}">目录</button>
                      <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-cp-delete="${esc(cp.id)}">删除</button>
                    </div>
                  </td>
                </tr>
              `,
                )
                .join('')}
            </tbody>
          </table>
        </div>
      `
          : '<p class="of-setting-sub" style="margin-top:6px;">暂无任务检查点</p>'
      }

      ${
        app.showProjectAudit
          ? `
        <div style="margin-top:12px; padding-top:10px; border-top:1px solid var(--md-sys-color-outline-variant);">
          <div style="display:flex; justify-content:space-between; align-items:center; margin-bottom:6px;">
            <strong>工程操作留痕</strong>
            <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="audit-refresh">刷新留痕</button>
          </div>
          <div data-role="audit-logviewer-mount" style="min-height:300px;"></div>
        </div>`
          : ''
      }
    </div>`;
}

export function renderWorkspaceStorageCard(app: OmniForgeApp): string {
  const storage = app.workspaceStorage;
  return `
    <div class="md3-card">
      <div class="md3-card-header">
        <h2 class="md3-card-title">工程空间管理</h2>
        <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="refresh-workspace-storage">刷新</button>
      </div>
      ${
        storage
          ? `
        <p class="of-setting-sub">
          共 <strong>${storage.itemCount}</strong> 个受管工程/产物目录，合计占用 <strong>${formatBytes(storage.totalBytes)}</strong>
          ${storage.disk ? ` · 所在磁盘剩余 <strong>${formatBytes(storage.disk.freeBytes)}</strong> / 总计 ${formatBytes(storage.disk.totalBytes)}` : ''}
        </p>
        ${
          storage.items.length
            ? `
          <div class="of-super-partitions" tabindex="0" aria-label="工程与产物空间列表">
            <table class="of-table">
              <thead><tr><th>目录与类型</th><th>占用空间</th><th>文件数</th><th>操作</th></tr></thead>
              <tbody>
                ${storage.items
                  .map(
                    (item) => `<tr>
                  <td>
                    <strong class="md3-mono">${esc(item.name)}</strong>
                    <div class="of-setting-sub">${esc(item.kindLabel)} · <span class="of-prop-path">${esc(item.path)}</span></div>
                  </td>
                  <td><strong>${formatBytes(item.sizeBytes)}</strong></td>
                  <td>${item.fileCount}</td>
                  <td><div class="of-super-controls">
                    <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-result-dir="${esc(item.path)}">打开目录</button>
                    ${
                      app.deletingWorkspacePath === item.path
                        ? `<button type="button" class="md3-btn md3-btn-danger md3-btn-sm" data-ws-delete-confirm="${esc(item.path)}">确认删除（释放 ${formatBytes(item.sizeBytes)}）</button>
                         <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-ws-delete-cancel>取消</button>`
                        : `<button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-ws-delete="${esc(item.path)}">删除</button>`
                    }
                  </div></td>
                </tr>`,
                  )
                  .join('')}
              </tbody>
            </table>
          </div>
        `
            : '<p class="of-setting-sub">当前没有已登记的工程或产物目录。</p>'
        }
      `
          : '<p class="of-setting-sub">正在读取工程空间占用…</p>'
      }
    </div>`;
}

export function bindProjectsWorkbenchEvents(app: OmniForgeApp, root: HTMLElement): void {
  // Extended Precheck P5-P8 actions
  root.querySelector<HTMLSelectElement>('[data-extpc-wt-select]')?.addEventListener('change', (ev) => {
    app.extPcWorkTree = (ev.currentTarget as HTMLSelectElement).value;
    app.render();
  });
  root.querySelector('[data-action="extpc-use-adb-kernel"]')?.addEventListener('click', () => {
    const raw = app.devInfo?.kernelVersion ?? '';
    const m = raw.match(/\d+\.\d+(?:\.\d+)?/);
    if (m) {
      app.extPcKernelVer = m[0];
      app.showNotice(`已带入已连接设备内核版本：${m[0]}`);
      app.render();
    }
  });
  root.querySelectorAll<HTMLButtonElement>('[data-extpc-pick]').forEach((btn) => {
    btn.addEventListener('click', async () => {
      const kind = btn.dataset.extpcPick!;
      if (kind === 'worktree') {
        const picked = await Backend.pickDirectoryDialog(
          '选择要执行 P5 EROFS 兼容检查的已解包分区目录',
          app.state?.settings.paths.projectsDir ?? '',
        );
        if (picked.error) return app.showError(picked.error);
        if (picked.data) {
          app.extPcWorkTree = picked.data;
          app.render();
        }
      } else if (kind === 'boot') {
        const picked = await Backend.pickExtendedPrecheckFile('boot');
        if (picked.error) return app.showError(picked.error);
        if (picked.data) {
          app.extPcBootImage = picked.data;
          app.render();
        }
      } else if (kind === 'baseAvb' || kind === 'candAvb') {
        const picked = await Backend.pickExtendedPrecheckFile('avb');
        if (picked.error) return app.showError(picked.error);
        if (picked.data) {
          if (kind === 'baseAvb') app.extPcBaseAVB = picked.data;
          else app.extPcCandAVB = picked.data;
          app.render();
        }
      } else if (kind === 'ota') {
        const picked = await Backend.pickExtendedPrecheckFile('ota');
        if (picked.error) return app.showError(picked.error);
        if (picked.data) {
          app.extPcOTAZip = picked.data;
          app.render();
        }
      }
    });
  });
  root.querySelectorAll<HTMLButtonElement>('[data-extpc-clear]').forEach((btn) => {
    btn.addEventListener('click', () => {
      const what = btn.dataset.extpcClear!;
      if (what === 'boot') app.extPcBootImage = '';
      else if (what === 'avb') {
        app.extPcBaseAVB = '';
        app.extPcCandAVB = '';
      } else if (what === 'ota') app.extPcOTAZip = '';
      app.render();
    });
  });
  root.querySelectorAll<HTMLInputElement>('[data-extpc-field]').forEach((inp) => {
    const f = inp.dataset.extpcField!;
    if (inp.type === 'checkbox') {
      inp.addEventListener('change', () => {
        if (f === 'samsungActive') app.extPcSamsungActive = inp.checked;
      });
    } else {
      inp.addEventListener('input', () => {
        if (f === 'kernelVer') app.extPcKernelVer = inp.value;
        else if (f === 'deviceArb') app.extPcDeviceARB = inp.value;
        else if (f === 'samsungBase') app.extPcSamsungBase = inp.value;
        else if (f === 'samsungCand') app.extPcSamsungCand = inp.value;
        else if (f === 'samsungKnox') app.extPcSamsungKnox = inp.value;
      });
    }
  });
  root.querySelector('[data-action="run-extended-precheck"]')?.addEventListener('click', async () => {
    const workTree = app.extPcWorkTree || app.getActiveEditWorkTree();
    const res = await Backend.runExtendedPrecheck({
      workTree: workTree || undefined,
      bootImagePath: app.extPcBootImage || undefined,
      targetKernelVersion: app.extPcKernelVer.trim() || undefined,
      baselineAvbImagePath: app.extPcBaseAVB || undefined,
      candidateAvbImagePath: app.extPcCandAVB || undefined,
      deviceRollbackText: app.extPcDeviceARB.trim() || undefined,
      samsungActive: app.extPcSamsungActive,
      samsungBaselineVersion: app.extPcSamsungBase.trim() || undefined,
      samsungCandidateVersion: app.extPcSamsungCand.trim() || undefined,
      samsungKnoxConfirmation: app.extPcSamsungKnox.trim() || undefined,
      otaZipPath: app.extPcOTAZip || undefined,
    });
    if (res.error) return app.showError(res.error);
    if (res.data) {
      app.extPcReport = res.data;
      if (res.data.blockingCount > 0) {
        app.showNotice(`扩展预检完成：存在 ${res.data.blockingCount} 项拦截、${res.data.warningCount} 项警告。`);
      } else {
        app.showNotice(`扩展预检完成：无拦截项（警告 ${res.data.warningCount} 项）。`);
      }
      app.render();
    }
  });

  // Checkpoints & Project Audit LogViewer actions (Batch 75)
  root.querySelector('[data-action="cp-refresh"]')?.addEventListener('click', async () => {
    const res = await Backend.listTaskCheckpoints();
    if (res.error) return app.showError(res.error);
    app.taskCheckpoints = res.data ?? [];
    app.render();
  });
  root.querySelector('[data-action="cp-clear-done"]')?.addEventListener('click', async () => {
    const res = await Backend.clearCompletedCheckpoints();
    if (res.error) return app.showError(res.error);
    const list = await Backend.listTaskCheckpoints();
    if (list.ok && list.data) app.taskCheckpoints = list.data;
    app.showNotice(`已清除 ${res.data ?? 0} 条已完成检查点记录`);
    app.render();
  });
  root.querySelectorAll<HTMLButtonElement>('[data-cp-resume]').forEach((btn) => {
    btn.addEventListener('click', async () => {
      const id = btn.dataset.cpResume!;
      const res = await Backend.resumeTaskCheckpoint(id);
      if (res.error) return app.showError(res.error);
      app.showNotice('已提交断点续做任务（将自动跳过已校验完成的步骤）');
      const list = await Backend.listTaskCheckpoints();
      if (list.ok && list.data) app.taskCheckpoints = list.data;
      app.render();
    });
  });
  root.querySelectorAll<HTMLButtonElement>('[data-cp-delete]').forEach((btn) => {
    btn.addEventListener('click', async () => {
      const id = btn.dataset.cpDelete!;
      const res = await Backend.deleteTaskCheckpoint(id);
      if (res.error) return app.showError(res.error);
      app.taskCheckpoints = app.taskCheckpoints.filter((c) => c.id !== id);
      app.render();
    });
  });
  root.querySelector('[data-action="audit-toggle"]')?.addEventListener('click', async () => {
    app.showProjectAudit = !app.showProjectAudit;
    if (!app.showProjectAudit) {
      app.auditLogViewer.unmount();
      app.render();
      return;
    }
    const res = await Backend.getProjectAuditEntries();
    if (res.ok && res.data) app.auditLogViewer.setEntries(res.data);
    app.render();
  });
  root.querySelector('[data-action="audit-refresh"]')?.addEventListener('click', async () => {
    const res = await Backend.getProjectAuditEntries();
    if (res.error) return app.showError(res.error);
    app.auditLogViewer.setEntries(res.data ?? []);
    app.showNotice(`已刷新 ${res.data?.length ?? 0} 条工程操作留痕`);
  });

  // OTA payload.bin actions (Local & Remote HTTP Range)
  root.querySelectorAll<HTMLButtonElement>('[data-payload-mode]').forEach((btn) => {
    btn.addEventListener('click', () => {
      const m = btn.dataset.payloadMode;
      if (m === 'local' || m === 'remote') {
        app.payloadMode = m;
        app.render();
      }
    });
  });
  root.querySelector<HTMLInputElement>('[data-payload-field="remoteUrl"]')?.addEventListener('input', (ev) => {
    app.payloadRemoteUrl = (ev.target as HTMLInputElement).value;
    const probeBtn = root.querySelector<HTMLButtonElement>('[data-action="payload-remote-probe"]');
    if (probeBtn) probeBtn.disabled = !app.payloadRemoteUrl.trim() || app.payloadRemoteProbing;
  });
  root.querySelector('[data-action="payload-remote-probe"]')?.addEventListener('click', async () => {
    const url = app.payloadRemoteUrl.trim();
    if (!url || app.payloadRemoteProbing) return;
    app.payloadRemoteProbing = true;
    app.render();
    try {
      const res = await Backend.inspectRemotePayloadURL(url);
      if (res.error) {
        app.payloadRemoteInspect = null;
        app.payloadRemoteSelectedParts.clear();
        app.showError(res.error);
        return;
      }
      app.payloadRemoteInspect = res.data ?? null;
      app.payloadRemoteSelectedParts.clear();
      // Default to pre-selecting boot / init_boot if present so users save maximum bandwidth
      for (const p of app.payloadRemoteInspect?.partitions ?? []) {
        const low = p.name.toLowerCase();
        if (low === 'boot' || low === 'init_boot') app.payloadRemoteSelectedParts.add(p.name);
      }
      app.showNotice(`远程探测成功：共 ${app.payloadRemoteInspect?.partitions.length ?? 0} 个分区`);
    } finally {
      app.payloadRemoteProbing = false;
      app.render();
    }
  });
  root.querySelector('[data-action="payload-remote-boot-only"]')?.addEventListener('click', () => {
    app.payloadRemoteSelectedParts.clear();
    for (const p of app.payloadRemoteInspect?.partitions ?? []) {
      const low = p.name.toLowerCase();
      if (low === 'boot' || low === 'init_boot' || low === 'vendor_boot') {
        app.payloadRemoteSelectedParts.add(p.name);
      }
    }
    app.render();
  });
  root.querySelector('[data-action="payload-remote-extract"]')?.addEventListener('click', async () => {
    const url = app.payloadRemoteUrl.trim();
    if (!url || app.payloadRemoteSelectedParts.size === 0) return;
    const res = await Backend.extractRemotePayloadPartitions(
      {
        url,
        partitions: Array.from(app.payloadRemoteSelectedParts),
        xzToolPath: app.payloadXZToolPath.trim() || undefined,
      },
      app.unpackOutputRoot || app.state?.settings.paths.projectsDir || '',
    );
    if (res.error) app.showError(res.error);
    else app.showNotice(`已提交远程 HTTP Range 单分区提取任务（${app.payloadRemoteSelectedParts.size} 个分区）`);
  });
  root.querySelector('[data-action="payload-remote-extract-unpack"]')?.addEventListener('click', async () => {
    const url = app.payloadRemoteUrl.trim();
    if (!url || app.payloadRemoteSelectedParts.size === 0) return;
    const res = await Backend.extractAndUnpackRemotePayload(
      {
        url,
        partitions: Array.from(app.payloadRemoteSelectedParts),
        xzToolPath: app.payloadXZToolPath.trim() || undefined,
      },
      app.unpackOutputRoot || app.state?.settings.paths.projectsDir || '',
      true,
    );
    if (res.error) app.showError(res.error);
    else app.showNotice(`已提交远程提取并一键解包任务（${app.payloadRemoteSelectedParts.size} 个分区）`);
  });
  root.querySelector('[data-action="payload-select-core"]')?.addEventListener('click', () => {
    const isRemote = app.payloadMode === 'remote';
    const insp = isRemote ? app.payloadRemoteInspect : app.payloadInspect;
    const target = isRemote ? app.payloadRemoteSelectedParts : app.payloadSelectedParts;
    target.clear();
    for (const p of insp?.partitions ?? []) {
      const base = p.name.toLowerCase().replace(/_[ab]$/, '');
      if (PAYLOAD_CORE_PARTS.has(p.name.toLowerCase()) || PAYLOAD_CORE_PARTS.has(base)) {
        target.add(p.name);
      }
    }
    app.render();
  });
  root.querySelector('[data-action="payload-extract-unpack"]')?.addEventListener('click', async () => {
    if (!app.payloadInputPath || app.payloadSelectedParts.size === 0) return;
    const res = await Backend.extractAndUnpackPayload(
      app.payloadInputPath,
      Array.from(app.payloadSelectedParts),
      app.unpackOutputRoot || app.state?.settings.paths.projectsDir || '',
      app.payloadXZToolPath.trim(),
      true,
    );
    if (res.error) app.showError(res.error);
    else app.showNotice(`已提交 payload.bin 提取并直接解包任务（${app.payloadSelectedParts.size} 个分区）`);
  });
  root.querySelectorAll<HTMLButtonElement>('[data-action="payload-batch-unpack-extracted"]').forEach((btn) => {
    btn.addEventListener('click', async () => {
      const origin = btn.dataset.payloadOrigin || 'local';
      const tasks = app.state?.tasks ?? [];
      let paths: string[] = [];
      if (origin === 'remote') {
        const last = tasks.find((t) => t.kind === 'payload_remote_extract' && t.status === 'succeeded')?.resultData as
          RemotePayloadExtractResult | undefined;
        paths = (last?.partitions ?? []).map((p) => p.outputPath).filter(Boolean);
      } else {
        const last = tasks.find((t) => t.kind === 'payload_extract' && t.status === 'succeeded')?.resultData as
          PayloadExtractExport | undefined;
        paths = (last?.report?.partitions ?? []).map((p) => p.outputPath).filter(Boolean);
      }
      if (!paths.length) return;
      const outRoot = app.unpackOutputRoot || app.state?.settings.paths.projectsDir || '';
      const res = await Backend.smartUnpackImages(paths, true, outRoot);
      if (res.error) app.showError(res.error);
      else app.showNotice(`已提交一键批量智能解包任务（${paths.length} 个已提取分区）`);
    });
  });

  root.querySelector('[data-action="payload-pick"]')?.addEventListener('click', async () => {
    const picked = await Backend.pickPayloadFile();
    if (picked.error) return app.showError(picked.error);
    if (!picked.data) return;
    app.payloadInputPath = picked.data;
    const insp = await Backend.inspectPayload(picked.data);
    if (insp.error) {
      app.payloadInspect = null;
      app.payloadSelectedParts.clear();
      app.showError(insp.error);
    } else {
      app.payloadInspect = insp.data ?? null;
      app.payloadSelectedParts = new Set((app.payloadInspect?.partitions ?? []).map((p) => p.name));
    }
    app.render();
  });
  root.querySelector('[data-action="payload-select-all"]')?.addEventListener('click', () => {
    if (app.payloadMode === 'remote') {
      app.payloadRemoteSelectedParts = new Set((app.payloadRemoteInspect?.partitions ?? []).map((p) => p.name));
    } else {
      app.payloadSelectedParts = new Set((app.payloadInspect?.partitions ?? []).map((p) => p.name));
    }
    app.render();
  });
  root.querySelector('[data-action="payload-select-none"]')?.addEventListener('click', () => {
    if (app.payloadMode === 'remote') app.payloadRemoteSelectedParts.clear();
    else app.payloadSelectedParts.clear();
    app.render();
  });
  root.querySelectorAll<HTMLInputElement>('[data-payload-part]').forEach((cb) => {
    cb.addEventListener('change', () => {
      const name = cb.dataset.payloadPart!;
      const target = app.payloadMode === 'remote' ? app.payloadRemoteSelectedParts : app.payloadSelectedParts;
      if (cb.checked) target.add(name);
      else target.delete(name);
      app.render();
    });
  });

  // sdat2img / img2sdat actions
  root.querySelectorAll<HTMLButtonElement>('[data-sdat-src-mode]').forEach((btn) => {
    btn.addEventListener('click', () => {
      const m = btn.dataset.sdatSrcMode;
      if (m === 'files' || m === 'zip') {
        app.sdatSourceMode = m;
        app.render();
      }
    });
  });
  root.querySelectorAll<HTMLInputElement>('[data-sdat-field]').forEach((inp) => {
    const f = inp.dataset.sdatField!;
    if (inp.type === 'checkbox') {
      inp.addEventListener('change', () => {
        if (f === 'compressBrotli') app.imgToSdatBrotli = inp.checked;
      });
    } else {
      inp.addEventListener('input', () => {
        if (f === 'brotliTool') {
          app.sdatBrotliPath = inp.value;
          try {
            if (inp.value.trim()) window.localStorage?.setItem('of_sdat_brotli_path', inp.value.trim());
            else window.localStorage?.removeItem('of_sdat_brotli_path');
          } catch {
            /* ignore storage restrictions */
          }
        } else if (f === 'imgPartition') {
          app.imgToSdatPartition = inp.value;
          const runBtn = root.querySelector<HTMLButtonElement>('[data-action="img-to-sdat-run"]');
          if (runBtn) runBtn.disabled = !(app.imgToSdatInputPath && app.imgToSdatPartition.trim());
        }
      });
    }
  });
  root.querySelector('[data-action="sdat-pick-brotli"]')?.addEventListener('click', async () => {
    const picked = await Backend.pickBrotliBinary();
    if (picked.error) return app.showError(picked.error);
    if (picked.data) {
      app.sdatBrotliPath = picked.data;
      try {
        window.localStorage?.setItem('of_sdat_brotli_path', picked.data);
      } catch {
        /* noop */
      }
      app.render();
    }
  });
  root.querySelector('[data-action="sdat-clear-brotli"]')?.addEventListener('click', () => {
    app.sdatBrotliPath = '';
    try {
      window.localStorage?.removeItem('of_sdat_brotli_path');
    } catch {
      /* noop */
    }
    app.render();
  });
  root.querySelector('[data-action="sdat-pick-transfer"]')?.addEventListener('click', async () => {
    const picked = await Backend.pickSdatFile('选择 *.transfer.list 文件');
    if (picked.error) return app.showError(picked.error);
    if (!picked.data) return;
    app.sdatTransferPath = picked.data;
    const insp = await Backend.inspectSdatTransferList(picked.data);
    if (insp.error) {
      app.sdatTransferInfo = null;
      app.showError(insp.error);
    } else {
      app.sdatTransferInfo = insp.data ?? null;
      if (insp.data?.dataPath) app.sdatDataPath = insp.data.dataPath;
    }
    app.render();
  });
  root.querySelector('[data-action="sdat-pick-data"]')?.addEventListener('click', async () => {
    const picked = await Backend.pickSdatFile('选择 *.new.dat 或 *.new.dat.br 文件');
    if (picked.error) return app.showError(picked.error);
    if (picked.data) {
      app.sdatDataPath = picked.data;
      if (typeof Backend.inspectCompanionTransferList === 'function') {
        const comp = await Backend.inspectCompanionTransferList(picked.data);
        if (comp.ok && comp.data) {
          app.sdatTransferPath = comp.data.transferListPath;
          app.sdatTransferInfo = comp.data;
        }
      }
      app.render();
    }
  });
  root.querySelector('[data-action="sdat-pick-zip"]')?.addEventListener('click', async () => {
    const picked = await Backend.pickSdatFile('选择包含 *.new.dat[.br] 的卡刷包 ZIP');
    if (picked.error) return app.showError(picked.error);
    if (!picked.data) return;
    app.sdatZipPath = picked.data;
    const parts = await Backend.inspectZipSdatPartitions(picked.data);
    if (parts.error) {
      app.sdatZipPartitions = [];
      app.sdatZipPartition = '';
      app.sdatZipSelectedParts?.clear();
      app.showError(parts.error);
    } else {
      app.sdatZipPartitions = parts.data ?? [];
      app.sdatZipPartition = app.sdatZipPartitions[0] ?? '';
      app.sdatZipSelectedParts = new Set(app.sdatZipPartitions);
    }
    app.render();
  });
  root.querySelectorAll<HTMLInputElement>('[data-sdat-zip-part-cb]').forEach((cb) => {
    cb.addEventListener('change', () => {
      const part = cb.dataset.sdatZipPartCb!;
      if (!app.sdatZipSelectedParts) app.sdatZipSelectedParts = new Set<string>();
      if (cb.checked) app.sdatZipSelectedParts.add(part);
      else app.sdatZipSelectedParts.delete(part);
      app.render();
    });
  });
  root.querySelector('[data-action="sdat-zip-select-all"]')?.addEventListener('click', () => {
    app.sdatZipSelectedParts = new Set(app.sdatZipPartitions);
    app.render();
  });
  root.querySelector('[data-action="sdat-zip-select-none"]')?.addEventListener('click', () => {
    app.sdatZipSelectedParts?.clear();
    app.render();
  });
  root.querySelector('[data-action="sdat-zip-batch-unpack"]')?.addEventListener('click', async () => {
    const selected = Array.from(app.sdatZipSelectedParts ?? []);
    if (!app.sdatZipPath || !selected.length) return;
    const outRoot = app.unpackOutputRoot || app.state?.settings.paths.projectsDir || '';
    const res = await Backend.runSdatZipBatch(app.sdatZipPath, selected, app.sdatBrotliPath.trim(), true, outRoot);
    if (res.error) app.showError(res.error);
    else app.showNotice(`已提交卡刷包批量转换并解包任务（${selected.length} 个分区）`);
  });
  root.querySelector('[data-action="sdat-zip-batch-img"]')?.addEventListener('click', async () => {
    const selected = Array.from(app.sdatZipSelectedParts ?? []);
    if (!app.sdatZipPath || !selected.length) return;
    const outRoot = app.unpackOutputRoot || app.state?.settings.paths.projectsDir || '';
    const res = await Backend.runSdatZipBatch(app.sdatZipPath, selected, app.sdatBrotliPath.trim(), false, outRoot);
    if (res.error) app.showError(res.error);
    else app.showNotice(`已提交卡刷包批量转换 .img 任务（${selected.length} 个分区）`);
  });
  root.querySelector('[data-action="sdat-to-img-run"]')?.addEventListener('click', async () => {
    const outRoot = app.unpackOutputRoot || app.state?.settings.paths.projectsDir || '';
    const req =
      app.sdatSourceMode === 'zip'
        ? {
            zipPath: app.sdatZipPath,
            partition: app.sdatZipPartition,
            brotliToolPath: app.sdatBrotliPath.trim() || undefined,
          }
        : {
            transferListPath: app.sdatTransferPath,
            dataPath: app.sdatDataPath,
            brotliToolPath: app.sdatBrotliPath.trim() || undefined,
          };
    const res = await Backend.runSdatToImg(req, outRoot);
    if (res.error) app.showError(res.error);
    else app.showNotice('已提交 sdat2img 转换任务。');
  });
  root.querySelector('[data-action="img2sdat-pick-img"]')?.addEventListener('click', async () => {
    const picked = await Backend.pickImageToolFile(false);
    if (picked.error) return app.showError(picked.error);
    if (!picked.data) return;
    app.imgToSdatInputPath = picked.data;
    const base = (picked.data.split(/[\\/]/).pop() || 'system.img').replace(/\.img$/i, '');
    if (!app.imgToSdatPartition.trim()) app.imgToSdatPartition = base || 'system';
    app.render();
  });
  root.querySelector('[data-action="img-to-sdat-run"]')?.addEventListener('click', async () => {
    if (!app.imgToSdatInputPath || !app.imgToSdatPartition.trim()) return;
    const outRoot = app.unpackOutputRoot || app.state?.settings.paths.projectsDir || '';
    const res = await Backend.runImgToSdat(
      {
        inputImagePath: app.imgToSdatInputPath,
        partition: app.imgToSdatPartition.trim(),
        compressBrotli: app.imgToSdatBrotli,
        brotliToolPath: app.sdatBrotliPath.trim() || undefined,
      },
      outRoot,
    );
    if (res.error) app.showError(res.error);
    else app.showNotice('已提交 img2sdat 封装任务。');
  });
  root.querySelector<HTMLInputElement>('[data-payload-field="xzTool"]')?.addEventListener('input', (ev) => {
    app.payloadXZToolPath = (ev.target as HTMLInputElement).value;
  });
  root.querySelector('[data-action="payload-pick-xz"]')?.addEventListener('click', async () => {
    const picked = await Backend.pickXZBinary();
    if (picked.error) return app.showError(picked.error);
    if (picked.data) {
      app.payloadXZToolPath = picked.data;
      app.render();
    }
  });
  root.querySelector('[data-action="payload-clear-xz"]')?.addEventListener('click', () => {
    app.payloadXZToolPath = '';
    app.render();
  });
  root.querySelector('[data-action="payload-clear-struct"]')?.addEventListener('click', () => {
    app.payloadStructInputs = [];
    app.render();
  });
  root.querySelectorAll<HTMLButtonElement>('[data-payload-rm-struct]').forEach((btn) => {
    btn.addEventListener('click', () => {
      const idx = Number(btn.dataset.payloadRmStruct);
      if (idx >= 0 && idx < app.payloadStructInputs.length) {
        app.payloadStructInputs.splice(idx, 1);
        app.render();
      }
    });
  });

  // Downstream one-click jump actions shared by Payload & Vendor Plugins
  root.querySelectorAll<HTMLButtonElement>('[data-downstream-unpack]').forEach((btn) => {
    btn.addEventListener('click', async () => {
      const src = btn.dataset.downstreamUnpack!;
      app.projectTab = 'partitions';
      app.highlightedAnchor = 'mod-unpack';
      app.render();
      const res = await Backend.unpackPartition(src, app.unpackOutputRoot);
      if (res.error) app.showError(res.error);
      else app.showNotice(`已跳转至分区工作台并提交解包：${src.split(/[\\/]/).pop()}`);
    });
  });
  root.querySelectorAll<HTMLButtonElement>('[data-downstream-super]').forEach((btn) => {
    btn.addEventListener('click', async () => {
      const src = btn.dataset.downstreamSuper!;
      const res = await Backend.previewSuper(src, 0);
      if (res.error) return app.showError(res.error);
      app.clearSuperSelectionState();
      app.superSource = src;
      app.superSlot = '0';
      app.superPreviewId = res.data ?? '';
      app.projectTab = 'partitions';
      app.highlightedAnchor = 'mod-super';
      app.render();
      requestAnimationFrame(() =>
        document.getElementById('mod-super')?.scrollIntoView({ behavior: 'smooth', block: 'start' }),
      );
    });
  });
  root.querySelectorAll<HTMLButtonElement>('[data-downstream-boot-unpack]').forEach((btn) => {
    btn.addEventListener('click', async () => {
      const src = btn.dataset.downstreamBootUnpack!;
      app.bootStudioSubTab = 'boot';
      app.projectTab = 'partitions';
      app.highlightedAnchor = 'mod-boot-studio';
      app.render();
      const res = await Backend.unpackBootImage(src, app.unpackOutputRoot);
      if (res.error) app.showError(res.error);
      else {
        app.showNotice(`已跳转至 Boot 拆包工作台并提交解包：${src.split(/[\\/]/).pop()}`);
        requestAnimationFrame(() =>
          document.getElementById('mod-boot-studio')?.scrollIntoView({ behavior: 'smooth', block: 'start' }),
        );
      }
    });
  });
  root.querySelectorAll<HTMLButtonElement>('[data-downstream-vendor-boot-unpack]').forEach((btn) => {
    btn.addEventListener('click', async () => {
      const src = btn.dataset.downstreamVendorBootUnpack!;
      app.bootStudioSubTab = 'vendor_boot';
      app.projectTab = 'partitions';
      app.highlightedAnchor = 'mod-boot-studio';
      app.render();
      const res = await Backend.unpackVendorBoot(src, app.unpackOutputRoot);
      if (res.error) app.showError(res.error);
      else {
        app.showNotice(`已跳转至 Vendor_Boot 工作台并提交解包：${src.split(/[\\/]/).pop()}`);
        requestAnimationFrame(() =>
          document.getElementById('mod-boot-studio')?.scrollIntoView({ behavior: 'smooth', block: 'start' }),
        );
      }
    });
  });
  root.querySelectorAll<HTMLButtonElement>('[data-downstream-smart-unpack]').forEach((btn) => {
    btn.addEventListener('click', async () => {
      const src = btn.dataset.downstreamSmartUnpack!;
      const outRoot = app.unpackOutputRoot || app.state?.settings.paths.projectsDir || '';
      const res = await Backend.smartUnpackImages([src], true, outRoot);
      if (res.error) app.showError(res.error);
      else app.showNotice(`已提交智能穿透解包任务：${src.split(/[\\/]/).pop()}`);
    });
  });
  root.querySelectorAll<HTMLButtonElement>('[data-downstream-root]').forEach((btn) => {
    btn.addEventListener('click', async () => {
      const src = btn.dataset.downstreamRoot!;
      app.rootBootPath = src;
      const insp = await Backend.inspectBootImage(src);
      app.rootBootInfo = insp.ok ? (insp.data ?? null) : null;
      app.projectTab = 'edit';
      app.highlightedAnchor = 'mod-root';
      app.render();
      requestAnimationFrame(() =>
        document.getElementById('mod-root')?.scrollIntoView({ behavior: 'smooth', block: 'start' }),
      );
    });
  });
  root.querySelector('[data-action="payload-extract"]')?.addEventListener('click', async () => {
    if (!app.payloadInputPath || app.payloadSelectedParts.size === 0) return;
    const res = await Backend.extractPayloadPartitions(
      app.payloadInputPath,
      Array.from(app.payloadSelectedParts),
      app.unpackOutputRoot || app.state?.settings.paths.projectsDir || '',
      app.payloadXZToolPath.trim(),
    );
    if (res.error) app.showError(res.error);
    else app.showNotice(`已提交 payload.bin 分区提取任务（${app.payloadSelectedParts.size} 个分区）`);
  });
  root.querySelector('[data-action="payload-pick-struct"]')?.addEventListener('click', async () => {
    const picked = await Backend.pickPayloadPartitionImages();
    if (picked.error) return app.showError(picked.error);
    if (picked.data) {
      app.payloadStructInputs = picked.data;
      app.render();
    }
  });
  root.querySelector('[data-action="payload-generate-struct"]')?.addEventListener('click', async () => {
    if (app.payloadStructInputs.length === 0) return;
    const res = await Backend.generatePayloadStructure(
      app.payloadStructInputs,
      app.unpackOutputRoot || app.state?.settings.paths.projectsDir || '',
    );
    if (res.error) app.showError(res.error);
    else app.showNotice('已提交 payload.bin 结构生成任务（无厂商签名）');
  });

  // Plugin Host actions (Batch 66)
  root.querySelector('[data-action="plugin-refresh"]')?.addEventListener('click', () => {
    void app.reloadPlugins(true);
  });
  root.querySelector('[data-action="plugin-open-dir"]')?.addEventListener('click', async () => {
    const res = await Backend.openPluginsDirectory();
    if (res.error) app.showError(res.error);
  });
  root.querySelectorAll<HTMLButtonElement>('[data-plugin-select]').forEach((btn) => {
    btn.addEventListener('click', () => {
      app.selectedPluginId = btn.dataset.pluginSelect!;
      const found = app.pluginWorkspace?.plugins.find((p) => p.id === app.selectedPluginId);
      if (found?.manifest?.supported_tasks?.[0]) {
        app.pluginTaskType = found.manifest.supported_tasks[0];
      }
      app.render();
    });
  });
  root.querySelectorAll<HTMLButtonElement>('[data-plugin-task]').forEach((btn) => {
    btn.addEventListener('click', () => {
      app.pluginTaskType = btn.dataset.pluginTask || 'inspect';
      app.render();
    });
  });
  root.querySelectorAll<HTMLButtonElement>('[data-plugin-preset-task]').forEach((btn) => {
    btn.addEventListener('click', () => {
      app.pluginTaskType = btn.dataset.pluginPresetTask || 'inspect';
      app.pluginParamsJson = btn.dataset.pluginPresetJson || '';
      app.render();
    });
  });
  root.querySelectorAll<HTMLInputElement>('[data-plugin-field]').forEach((inp) => {
    const f = inp.dataset.pluginField!;
    inp.addEventListener('input', () => {
      if (f === 'taskType') app.pluginTaskType = inp.value;
      else if (f === 'paramsJson') app.pluginParamsJson = inp.value;
      const runBtn = root.querySelector<HTMLButtonElement>('[data-action="plugin-run"]');
      if (runBtn) runBtn.disabled = !(app.pluginInputPath && app.pluginTaskType.trim());
    });
  });
  root.querySelector('[data-action="plugin-pick-input"]')?.addEventListener('click', async () => {
    const picked = await Backend.pickPluginInputFile();
    if (picked.error) return app.showError(picked.error);
    if (picked.data) {
      app.pluginInputPath = picked.data;
      await app.autoSelectPluginForInput?.(picked.data);
      app.render();
    }
  });
  root.querySelector('[data-action="plugin-pick-dir"]')?.addEventListener('click', async () => {
    const picked = await Backend.pickDirectoryDialog(
      '选择要传给插件的输入目录（如解包后的回打包目录）',
      app.state?.settings.paths.projectsDir ?? '',
    );
    if (picked.error) return app.showError(picked.error);
    if (picked.data) {
      app.pluginInputPath = picked.data;
      app.render();
    }
  });
  root.querySelector('[data-action="plugin-run"]')?.addEventListener('click', async () => {
    if (!app.selectedPluginId || !app.pluginInputPath || !app.pluginTaskType.trim()) return;
    const res = await Backend.runPluginTask({
      pluginId: app.selectedPluginId,
      taskType: app.pluginTaskType.trim(),
      inputPath: app.pluginInputPath,
      outputRoot: app.unpackOutputRoot,
      paramsJson: app.pluginParamsJson.trim() || undefined,
    });
    if (res.error) app.showError(res.error);
  });

  // Workspace storage & ROM quick lookup actions (Batch 57)
  root.querySelector('[data-action="refresh-workspace-storage"]')?.addEventListener('click', () => {
    void app.refreshWorkspaceStorage(true);
  });
  root.querySelectorAll<HTMLButtonElement>('[data-ws-delete]').forEach((btn) => {
    btn.addEventListener('click', () => {
      app.deletingWorkspacePath = btn.dataset.wsDelete!;
      app.render();
    });
  });
  root.querySelector('[data-ws-delete-cancel]')?.addEventListener('click', () => {
    app.deletingWorkspacePath = '';
    app.render();
  });
  root.querySelectorAll<HTMLButtonElement>('[data-ws-delete-confirm]').forEach((btn) => {
    btn.addEventListener('click', async () => {
      const target = btn.dataset.wsDeleteConfirm!;
      btn.disabled = true;
      const res = await Backend.deleteWorkspaceItem(target);
      app.deletingWorkspacePath = '';
      if (!res.ok || !res.data) {
        if (res.error) app.showError(res.error);
        app.render();
        return;
      }
      app.workspaceStorage = res.data;
      const normPath = (s: string) => s.replace(/\\/g, '/').replace(/\/+$/, '').toLowerCase();
      const targetNorm = normPath(target);
      const isDeletedPath = (p: string) => {
        if (!p) return false;
        const np = normPath(p);
        return np === targetNorm || np.startsWith(targetNorm + '/');
      };
      const [fbList] = await Promise.all([
        Backend.listFastbootProjects(),
        app.reloadPartitionWorkTrees(false),
        app.reloadBootWorkDirs(false),
        app.reloadVendorBootWorkDirs(false),
      ]);
      if (fbList.ok && fbList.data) {
        app.fastbootProjects = fbList.data;
        if (app.fastbootProject && !fbList.data.some((p) => p.id === app.fastbootProject?.id)) {
          app.fastbootProject = null;
          app.fastbootBaseline = null;
        }
      }
      if (app.studioWorkTree && isDeletedPath(app.studioWorkTree)) {
        app.studioWorkTree = app.partitionWorkTrees[0]?.workTree ?? '';
        app.studioWorkTreeManual = false;
        app.studioManualFilesystem = '';
        app.studioManualPartition = '';
        app.partitionPrecheck = null;
        app.ext4ForceExport = false;
      }
      if (app.partitionPrecheck && isDeletedPath(app.partitionPrecheck.workTreeDir)) {
        app.partitionPrecheck = null;
      }
      if (app.debloatWorkTree && isDeletedPath(app.debloatWorkTree)) {
        app.debloatWorkTree = '';
        app.debloatScanId = '';
        app.debloatSelected.clear();
        app.debloatRemoveConfirmed = false;
        app.debloatLastChecklist = null;
      }
      if (app.semanticWorkTree && isDeletedPath(app.semanticWorkTree)) {
        app.semanticWorkTree = '';
        app.semanticScan = null;
        app.semanticOdexSelected.clear();
        app.semanticNotice = '';
      }
      if (app.sysModWorkTree && isDeletedPath(app.sysModWorkTree)) {
        app.sysModWorkTree = '';
        app.sysModDiff = null;
        app.sysModSelectedFiles.clear();
        app.sysModSelectedProps.clear();
      }
      if (app.recipeDraftWorkTree && isDeletedPath(app.recipeDraftWorkTree)) {
        app.recipeDraftWorkTree = '';
      }
      if (app.recipeReplayTarget && isDeletedPath(app.recipeReplayTarget)) {
        app.recipeReplayTarget = '';
        app.recipeCompat = null;
      }
      if (app.extPcWorkTree && isDeletedPath(app.extPcWorkTree)) {
        app.extPcWorkTree = '';
        app.extPcReport = null;
      }
      if (app.fstabRootDir && isDeletedPath(app.fstabRootDir)) {
        app.fstabRootDir = '';
        app.fstabFiles = [];
        app.selectedFstabRelPath = '';
        app.fstabLastPatch = null;
      }
      if (app.selectedBootWorkDir && isDeletedPath(app.selectedBootWorkDir)) {
        app.selectedBootWorkDir = app.bootWorkDirs[0]?.workDir ?? '';
        app.bootRepackCmdline = app.bootWorkDirs[0]?.meta.cmdline ?? '';
        app.bootRepackClearCmdline = false;
      }
      if (app.selectedVendorBootWorkDir && isDeletedPath(app.selectedVendorBootWorkDir)) {
        app.selectedVendorBootWorkDir = app.vendorBootWorkDirs[0]?.workDir ?? '';
        app.vendorBootCmdline = app.vendorBootWorkDirs[0]?.cmdline ?? '';
        app.vendorBootConfig = app.vendorBootWorkDirs[0]?.bootconfig ?? '';
        app.vendorBootClearCmdline = false;
      }
      for (const p of [...app.batchReplayTargets]) {
        if (isDeletedPath(p)) app.batchReplayTargets.delete(p);
      }
      app.batchExtraTargets = app.batchExtraTargets.filter((p) => !isDeletedPath(p));
      app.showNotice('已安全删除所选工程/产物目录并释放磁盘空间。');
    });
  });
  root.querySelector<HTMLInputElement>('[data-rom-lookup-input]')?.addEventListener('input', (ev) => {
    app.romLookupInput = (ev.currentTarget as HTMLInputElement).value;
  });
  root.querySelector('[data-action="rom-lookup"]')?.addEventListener('click', async () => {
    const res = await Backend.inspectROMIdentifier(app.romLookupInput);
    if (res.error) return app.showError(res.error);
    app.romLookupResult = res.data ?? null;
    app.render();
  });
  root.querySelector('[data-action="rom-lookup-clear"]')?.addEventListener('click', () => {
    app.romLookupInput = '';
    app.romLookupResult = null;
    app.render();
  });
  root.querySelector('[data-action="preview-template"]')?.addEventListener('click', async () => {
    const input = root.querySelector<HTMLInputElement>('[data-role="name-template"]');
    if (input) app.nameTemplateDraft = input.value;
    const tpl = (app.nameTemplateDraft ?? input?.value ?? '').trim() || '{model}_{version}_{date}';
    const res = await Backend.previewOutputNameTemplate(tpl, app.fastbootSource || '', 'tgz');
    if (res.error) return app.showError(res.error);
    app.templatePreviewText = res.data ?? '';
    app.render();
  });
}
