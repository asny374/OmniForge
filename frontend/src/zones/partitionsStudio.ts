import { Backend } from '../bridge/backend';
import type { OmniForgeApp } from '../main';
import type {
  AVBImageInspection,
  BatchUnpackResult,
  BootRepackExport,
  ErofsRepackResult,
  Ext4LayoutResult,
  Ext4RepackResult,
  F2FSExtractResult,
  FastbootExport,
  PartitionWorkTreeSummary,
  PayloadExtractExport,
  RemotePayloadExtractResult,
  SdatToImgResult,
  SmartUnpackResult,
  SuperBatchExport,
  SuperExport,
  SuperLayout,
  SuperRepackResult,
  TaskSnapshot,
  VendorBootRepackResult,
} from '../types/models';
import { renderAVBOverview } from '../ui/avbRenderers';
import { esc, formatBytes, formatTaskProgressMeta } from '../ui/format';

const STUDIO_TASK_KINDS = new Set([
  'smart_unpack',
  'partition_unpack',
  'partition_unpack_batch',
  'f2fs_extract',
  'ext4_repack',
  'ext4_layout',
  'erofs_repack',
  'super_preview',
  'super_extract',
  'super_extract_batch',
  'super_repack',
  'boot_unpack',
  'boot_repack',
  'vendor_boot_unpack',
  'vendor_boot_repack',
  'avb_inspect',
]);

interface RecentExtractedImage {
  path: string;
  name: string;
  origin: string;
}

function collectRecentExtractedImages(tasks: TaskSnapshot[]): RecentExtractedImage[] {
  const seen = new Set<string>();
  const out: RecentExtractedImage[] = [];
  const push = (rawPath: string | undefined, origin: string) => {
    if (!rawPath) return;
    const trimmed = rawPath.trim();
    if (!trimmed || !/\.img$/i.test(trimmed)) return;
    const key = trimmed.toLowerCase();
    if (seen.has(key)) return;
    seen.add(key);
    out.push({
      path: trimmed,
      name: trimmed.split(/[\\/]/).pop() || trimmed,
      origin,
    });
  };
  for (const t of tasks) {
    if (t.status !== 'succeeded' || !t.resultData) continue;
    if (out.length >= 12) break;
    if (t.kind === 'fastboot_extract') {
      const r = t.resultData as FastbootExport;
      push(r.imagePath, '线刷包');
    } else if (t.kind === 'payload_extract') {
      const r = t.resultData as PayloadExtractExport;
      for (const p of r.report?.partitions ?? []) {
        push(p.outputPath, 'payload');
        if (out.length >= 12) break;
      }
    } else if (t.kind === 'payload_remote_extract') {
      const r = t.resultData as RemotePayloadExtractResult;
      for (const p of r.partitions ?? []) {
        push(p.outputPath, '远程 OTA');
        if (out.length >= 12) break;
      }
    } else if (t.kind === 'super_extract') {
      const r = t.resultData as SuperExport;
      push(r.imagePath, 'super');
    } else if (t.kind === 'super_extract_batch') {
      const r = t.resultData as SuperBatchExport;
      for (const it of r.items ?? []) {
        push(it.imagePath, 'super');
        if (out.length >= 12) break;
      }
    } else if (t.kind === 'sdat_to_img') {
      const r = t.resultData as SdatToImgResult;
      push(r.outputPath, 'sdat');
    } else if (t.kind === 'smart_unpack') {
      const r = t.resultData as SmartUnpackResult;
      for (const it of r.items ?? []) {
        if (it.sourcePath && it.status === 'extracted_only') {
          push(it.sourcePath, '智能解包');
        }
        if (out.length >= 12) break;
      }
    }
  }
  return out;
}

export function renderActiveStudioTasksBanner(tasks: TaskSnapshot[]): string {
  const active = tasks.filter(
    (t) => STUDIO_TASK_KINDS.has(t.kind) && (t.status === 'running' || t.status === 'queued'),
  );
  if (!active.length) return '';
  return `
    <div class="of-studio-progress" role="status" aria-live="polite">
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

function resolveSelectedWorkTree(app: OmniForgeApp): PartitionWorkTreeSummary | undefined {
  if (app.studioWorkTree) {
    return app.partitionWorkTrees.find((w) => w.workTree === app.studioWorkTree);
  }
  return app.partitionWorkTrees[0];
}

export function renderPartitionStudioCard(
  app: OmniForgeApp,
  tasks: TaskSnapshot[],
  outRoot: string,
  mode: 'all' | 'unpack' | 'repack' = 'all',
): string {
  const lastUnpack = tasks.find((t) => t.kind === 'partition_unpack' && t.status === 'succeeded' && t.resultData)
    ?.resultData as
    | {
        partitionName: string;
        filesystem: string;
        fileCount: number;
        projectDir?: string;
        workTreeDir: string;
        contextDir: string;
      }
    | undefined;
  const lastSmartUnpack = tasks.find((t) => t.kind === 'smart_unpack' && t.status === 'succeeded' && t.resultData)
    ?.resultData as SmartUnpackResult | undefined;
  const lastBatch = tasks.find((t) => t.kind === 'partition_unpack_batch' && t.status === 'succeeded' && t.resultData)
    ?.resultData as BatchUnpackResult | undefined;
  const lastF2FS = tasks.find((t) => t.kind === 'f2fs_extract' && t.status === 'succeeded' && t.resultData)
    ?.resultData as F2FSExtractResult | undefined;
  const lastExt4 = tasks.find((t) => t.kind === 'ext4_repack' && t.status === 'succeeded' && t.resultData)
    ?.resultData as Ext4RepackResult | undefined;
  const lastLayout = tasks.find((t) => t.kind === 'ext4_layout' && t.status === 'succeeded' && t.resultData)
    ?.resultData as Ext4LayoutResult | undefined;
  const lastErofs = tasks.find((t) => t.kind === 'erofs_repack' && t.status === 'succeeded' && t.resultData)
    ?.resultData as ErofsRepackResult | undefined;
  const lastAVBImage = tasks.find((t) => t.kind === 'avb_inspect' && t.status === 'succeeded' && t.resultData)
    ?.resultData as AVBImageInspection | undefined;
  const recentExtracted = collectRecentExtractedImages(tasks);

  const selected = resolveSelectedWorkTree(app);
  const activeWorkTree = app.studioWorkTree || selected?.workTree || lastUnpack?.workTreeDir || '';
  const matchingUnpack = lastUnpack?.workTreeDir === activeWorkTree ? lastUnpack : undefined;
  const activeFs =
    selected?.filesystem || (app.studioWorkTree ? app.studioManualFilesystem : '') || matchingUnpack?.filesystem || '';
  const activePart =
    selected?.partition || (app.studioWorkTree ? app.studioManualPartition : '') || matchingUnpack?.partitionName || '';
  const targetFSChoice = app.repackTargetFS || 'keep';
  const effectiveTargetFs = targetFSChoice === 'keep' ? activeFs : targetFSChoice;
  const isCrossFS = Boolean(activeFs && effectiveTargetFs && effectiveTargetFs !== activeFs);
  const hasRepacked = Boolean(
    (lastExt4 && activePart && lastExt4.partition === activePart) ||
    (lastErofs && activePart && lastErofs.partition === activePart),
  );
  const q = app.studioQuickInspect;
  const f2fs = app.f2fsInspect;
  const isBusy = tasks.some(
    (t) =>
      (t.kind === 'smart_unpack' ||
        t.kind === 'partition_unpack' ||
        t.kind === 'partition_unpack_batch' ||
        t.kind === 'f2fs_extract' ||
        t.kind === 'ext4_repack' ||
        t.kind === 'erofs_repack') &&
      (t.status === 'queued' || t.status === 'running'),
  );

  const defaultOutName = activePart ? `${activePart}.img` : 'partition.img';
  const outNameVal = app.repackOutName || defaultOutName;
  const pclusterBig = effectiveTargetFs === 'erofs' && app.erofsPCluster > 4096;

  const unpackCard = `
    <div class="md3-card" id="mod-unpack">
      <div class="md3-card-header">
        <div>
          <h2 class="md3-card-title">分区解包工作台</h2>
          <p class="md3-card-desc">ext4 / EROFS / Sparse / F2FS</p>
        </div>
        <div class="of-super-controls">
          <button type="button" class="md3-btn md3-btn-tonal" data-action="studio-quick-inspect" ${isBusy ? 'disabled' : ''}>极速识别</button>
          <button type="button" class="md3-btn md3-btn-tonal" data-action="studio-f2fs-pick" ${isBusy ? 'disabled' : ''}>提取 F2FS</button>
          <button type="button" class="md3-btn md3-btn-outlined" data-action="studio-inspect-dtbo">体检 DTBO</button>
          <button type="button" class="md3-btn md3-btn-outlined" data-inspect-partition-avb="">检查 AVB</button>
          <button type="button" class="md3-btn md3-btn-filled" data-action="studio-unpack-multi" ${isBusy ? 'disabled' : ''}>选择镜像解包</button>
        </div>
      </div>

      <div class="of-super-controls" style="margin-bottom:8px;">
        <span class="of-setting-sub of-prop-path" style="flex:1;" aria-label="解包项目存放位置">输出目录：${esc(outRoot)}</span>
        <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="pick-unpack-output">更改位置</button>
        ${app.unpackOutputRoot ? '<button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="reset-unpack-output">恢复默认</button>' : ''}
      </div>

      ${
        recentExtracted.length
          ? `
        <div class="md3-card-filled of-recent-imgs-strip">
          <div style="display:flex; justify-content:space-between; align-items:center; flex-wrap:wrap; gap:6px 8px;">
            <strong style="font-size:13px;">最近提取的镜像（一键直达解包）</strong>
            <span class="of-setting-sub">自动识别 ext4 / EROFS / super / boot / vendor_boot / F2FS</span>
          </div>
          <div class="of-recent-imgs-grid">
            ${recentExtracted
              .map(
                (it) => `
              <div class="of-recent-img-chip" title="${esc(it.path)}">
                <span class="of-badge of-badge-global">${esc(it.origin)}</span>
                <span class="md3-mono" style="font-weight:600;">${esc(it.name)}</span>
                <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" style="min-height:24px; height:auto; padding:2px 8px; font-size:11px;" data-studio-smart-unpack="${esc(it.path)}" ${isBusy ? 'disabled' : ''}>智能解包</button>
                <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" style="min-height:24px; height:auto; padding:2px 8px; font-size:11px;" data-inspect-partition-avb="${esc(it.path)}">检查 AVB</button>
              </div>
            `,
              )
              .join('')}
          </div>
        </div>
      `
          : ''
      }

      ${lastSmartUnpack && app.renderSmartUnpackResultCard ? app.renderSmartUnpackResultCard(lastSmartUnpack, '最近智能解包结果') : ''}

      ${
        f2fs
          ? `
        <div class="md3-card-filled" style="padding:12px 14px; margin-bottom:10px;">
          <div style="display:flex; justify-content:space-between; align-items:center; flex-wrap:wrap; gap:8px; margin-bottom:6px;">
            <div>
              <strong>F2FS 镜像只读体检</strong>
              <span class="of-badge of-badge-scheme" style="margin-left:6px;">F2FS 只读</span>
              <span class="of-badge of-badge-global">${formatBytes(f2fs.logicalBytes)}</span>
            </div>
            <div class="of-super-controls">
              <button type="button" class="md3-btn md3-btn-filled md3-btn-sm" data-action="studio-f2fs-extract" ${isBusy ? 'disabled' : ''}>立即提取 F2FS（只读）</button>
              <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="studio-f2fs-clear">关闭</button>
            </div>
          </div>
          <div class="of-setting-sub of-prop-path">${esc(f2fs.sourcePath)}</div>
          <div class="of-setting-sub" style="margin-top:4px; display:flex; flex-wrap:wrap; gap:12px;">
            <span>块大小：${f2fs.blockSize} B</span>
            <span>总块数：${f2fs.blockCount.toLocaleString()}</span>
            <span>有效块：${f2fs.validBlocks.toLocaleString()}</span>
            <span>Segment：${f2fs.segmentCount.toLocaleString()}</span>
            ${f2fs.volumeLabel ? `<span>卷标：${esc(f2fs.volumeLabel)}</span>` : ''}
            ${f2fs.uuid ? `<span class="md3-mono">UUID：${esc(f2fs.uuid)}</span>` : ''}
          </div>
        </div>
      `
          : ''
      }

      ${
        lastF2FS
          ? `
        <div class="md3-card-filled" style="padding:10px 14px; margin-bottom:10px;">
          <div style="display:flex; justify-content:space-between; align-items:center; flex-wrap:wrap; gap:8px;">
            <div>
              <strong>F2FS 只读提取完成</strong>
              <span class="of-badge of-badge-scheme" style="margin-left:6px;">文件 ${lastF2FS.filesExtracted} · 目录 ${lastF2FS.dirsExtracted} · 符号链接 ${lastF2FS.symlinksExtracted}</span>
              <span class="of-badge of-badge-global">${formatBytes(lastF2FS.bytesExtracted)}</span>
            </div>
            <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-result-dir="${esc(lastF2FS.outputDir)}">打开提取目录</button>
          </div>
          <div class="of-setting-sub of-prop-path" style="margin-top:4px;">源镜像：${esc(lastF2FS.sourcePath)} → ${esc(lastF2FS.outputDir)}</div>
        </div>
      `
          : ''
      }

      ${
        q
          ? `
        <div class="md3-card-filled" style="padding:12px 14px; margin-bottom:10px;">
          <div style="display:flex; justify-content:space-between; align-items:center; flex-wrap:wrap; gap:8px; margin-bottom:6px;">
            <div>
              <strong>镜像极速识别结果</strong>
              <span class="of-badge of-badge-scheme" style="margin-left:6px;">${esc((q.filesystem || '未知格式').toUpperCase())}</span>
              <span class="of-badge of-badge-global">${q.isSparse ? 'Android Sparse' : 'Raw'}</span>
              ${q.filesystem === 'erofs' ? `<span class="of-badge of-badge-global">${q.isCompressed ? '已启用压缩' : '未压缩'}</span>` : ''}
              ${q.hasSharedBlocks ? `<span class="of-risk-pill of-risk-high" style="margin-left:4px;">含 shared_blocks (不可直接 rw 挂载)</span>` : ''}
            </div>
            <div class="of-super-controls">
              ${
                q.hasSharedBlocks
                  ? `<button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-studio-unshare-blocks="${esc(q.path)}" ${app.sharedBlocksRepairBusy ? 'disabled' : ''}>${app.sharedBlocksRepairBusy ? '解除中…' : '解除 shared_blocks'}</button>`
                  : ''
              }
              <button type="button" class="md3-btn md3-btn-filled md3-btn-sm" data-studio-unpack-path="${esc(q.path)}" ${isBusy ? 'disabled' : ''}>立即解包此镜像</button>
              <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-inspect-partition-avb="${esc(q.path)}">检查 AVB</button>
              <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="studio-clear-inspect">关闭</button>
            </div>
          </div>
          ${
            app.sharedBlocksRepairResult
              ? `<div style="margin:6px 0 8px; padding:8px 10px; border-radius:8px; border:1px solid var(--md-sys-color-outline-variant); font-size:12px;">
                  <div><strong>shared_blocks 解除校验通过</strong> · 方式：<code>${esc(app.sharedBlocksRepairResult.method)}</code></div>
                  <div class="of-setting-sub md3-mono" style="margin-top:3px;">ro_compat: ${esc(app.sharedBlocksRepairResult.beforeRoCompatHex)} → ${esc(app.sharedBlocksRepairResult.afterRoCompatHex)} · 文件数 ${app.sharedBlocksRepairResult.beforeFileCount} → ${app.sharedBlocksRepairResult.afterFileCount} · Digest 一致 (${esc(app.sharedBlocksRepairResult.afterDigest.slice(0, 16))})</div>
                  <div class="of-setting-sub md3-mono of-prop-path" style="margin-top:3px;">输出：${esc(app.sharedBlocksRepairResult.outputImage)}</div>
                </div>`
              : ''
          }
          ${
            q.warnings?.length
              ? `<div class="of-warn-banner" style="margin:6px 0 8px;">${q.warnings.map((w) => `<div>⚠ ${esc(w)}</div>`).join('')}</div>`
              : ''
          }
          <div class="of-setting-sub of-prop-path">${esc(q.path)}</div>
          <div class="of-setting-sub" style="margin-top:4px; display:flex; flex-wrap:wrap; gap:12px;">
            <span>文件体积：${formatBytes(q.fileBytes)}</span>
            <span>逻辑容量：${formatBytes(q.logicalBytes)}</span>
            <span>块大小：${q.blockSize} B</span>
            ${q.volumeLabel ? `<span>卷标：${esc(q.volumeLabel)}</span>` : ''}
            ${q.sparseBlockSize ? `<span>Sparse 块：${q.sparseBlockSize} B</span>` : ''}
            ${q.uuid ? `<span class="md3-mono">UUID：${esc(q.uuid)}</span>` : ''}
          </div>
        </div>
      `
          : ''
      }

      ${
        app.dtboInspect
          ? `
        <div class="md3-card-filled" style="padding:12px 14px; margin-bottom:10px;">
          <div style="display:flex; justify-content:space-between; align-items:center; flex-wrap:wrap; gap:8px; margin-bottom:6px;">
            <div>
              <strong>DTBO 镜像只读体检</strong>
              <span class="of-badge ${app.dtboInspect.magicValid ? 'of-badge-scheme' : 'of-badge-project'}" style="margin-left:6px;">${app.dtboInspect.magicValid ? 'Magic 有效 (0xd7b7ab1e)' : 'Magic 无效'}</span>
              <span class="of-badge of-badge-global">${app.dtboInspect.entryCount} 个叠加表 · ${formatBytes(app.dtboInspect.fileBytes)}</span>
            </div>
            <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="studio-clear-dtbo">关闭</button>
          </div>
          <div class="of-setting-sub of-prop-path">${esc(app.dtboInspect.summary)} · ${esc(app.dtboInspect.path)}</div>
          ${
            app.dtboInspect.entries?.length
              ? `<div class="of-super-partitions" style="max-height:150px; margin-top:6px;">
                  <table class="of-table">
                    <thead><tr><th>#</th><th>DT ID</th><th>Rev</th><th>大小</th><th>偏移</th></tr></thead>
                    <tbody>${app.dtboInspect.entries
                      .slice(0, 32)
                      .map(
                        (e) =>
                          `<tr><td>${e.index}</td><td class="md3-mono">0x${e.id.toString(16)}</td><td class="md3-mono">0x${e.rev.toString(16)}</td><td>${formatBytes(e.size)}</td><td class="md3-mono">0x${e.offset.toString(16)}</td></tr>`,
                      )
                      .join('')}</tbody>
                  </table>
                </div>`
              : ''
          }
        </div>`
          : ''
      }

      ${
        app.externalDiffReport
          ? `
        <div class="md3-card-filled" style="padding:12px 14px; margin-bottom:10px;">
          <div style="display:flex; justify-content:space-between; align-items:center; flex-wrap:wrap; gap:8px; margin-bottom:6px;">
            <div>
              <strong>工作树外部改动体检 · ${esc(app.externalDiffReport.partition)}</strong>
              <span class="of-badge of-badge-scheme" style="margin-left:6px;">新增 ${app.externalDiffReport.addedCount}</span>
              <span class="of-badge of-badge-global">删除 ${app.externalDiffReport.removedCount}</span>
              ${app.externalDiffReport.unlabeledCount > 0 ? `<span class="of-risk-pill of-risk-warn">缺标签 ${app.externalDiffReport.unlabeledCount}</span>` : ''}
            </div>
            <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="studio-clear-ext-diff">关闭</button>
          </div>
          <div class="of-setting-sub">${esc(app.externalDiffReport.summary)}</div>
          ${
            app.externalDiffReport.items?.length
              ? `<div class="of-super-partitions" style="max-height:160px; margin-top:6px;">
                  <table class="of-table">
                    <thead><tr><th style="width:82px;">状态</th><th>相对路径</th><th>说明</th></tr></thead>
                    <tbody>${app.externalDiffReport.items
                      .slice(0, 60)
                      .map(
                        (it) =>
                          `<tr><td><span class="of-diff-tag of-diff-tag-${it.status === 'removed' ? 'removed' : it.status === 'added' ? 'added' : 'modified'}">${esc(it.status)}</span></td><td class="md3-mono" style="font-size:11.5px;">${esc(it.relPath)}</td><td class="of-setting-sub">${esc(it.warning || (it.hasSelinux ? 'SELinux 已匹配' : '将按父目录自动补齐'))}</td></tr>`,
                      )
                      .join('')}</tbody>
                  </table>
                </div>`
              : ''
          }
        </div>`
          : ''
      }

      ${
        lastBatch
          ? `
        <div class="md3-card-filled" style="padding:10px 14px; margin-bottom:10px;">
          <div style="font-weight:600; font-size:13px; margin-bottom:6px;">
            最近批量解包结果：成功 ${lastBatch.succeeded} / ${lastBatch.total}${lastBatch.failed ? `（失败 ${lastBatch.failed}）` : ''}
          </div>
          <div class="of-super-partitions" style="max-height:170px; margin:0;">
            <table class="of-table">
              <thead><tr><th>源镜像</th><th>分区 / 格式</th><th>文件数</th><th>结果</th><th>操作</th></tr></thead>
              <tbody>
                ${lastBatch.items
                  .map(
                    (it) => `
                  <tr>
                    <td class="of-prop-path">${esc(it.sourcePath.split(/[\\/]/).pop() || it.sourcePath)}</td>
                    <td>${it.partitionName ? `${esc(it.partitionName)} · ${esc(it.filesystem || '')}` : '—'}</td>
                    <td>${it.fileCount ?? '—'}</td>
                    <td style="${it.status === 'failed' ? 'color:var(--md-sys-color-error);' : ''}">${it.status === 'succeeded' ? '成功' : esc(it.errorMessage || '失败')}</td>
                    <td>
                      ${
                        it.workTreeDir
                          ? `
                        <div class="of-super-controls">
                          <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-studio-select-wt="${esc(it.workTreeDir)}">选中</button>
                          <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-result-dir="${esc(it.workTreeDir)}">目录</button>
                        </div>`
                          : '—'
                      }
                    </td>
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

      ${
        lastAVBImage
          ? `
        <details class="md3-card-filled" open style="padding:10px 14px; margin-bottom:10px;">
          <summary style="cursor:pointer; font-weight:600;">镜像 AVB 检查结果 · ${esc(lastAVBImage.path.split(/[\\/]/).pop() || lastAVBImage.path)}</summary>
          <div id="partition-avb-result" style="margin-top:8px;">
            <p class="of-setting-sub of-prop-path">${esc(lastAVBImage.path)} · ${lastAVBImage.sparse ? 'Android Sparse' : 'Raw'} · 逻辑 ${formatBytes(lastAVBImage.logicalBytes)}</p>
            ${lastAVBImage.footer ? `<p class="of-setting-sub">检测到 AVB 尾部，原镜像大小 ${formatBytes(lastAVBImage.footer.originalBytes)}，vbmeta 偏移 ${lastAVBImage.footer.vbmetaOffset.toLocaleString()} 字节。</p>` : ''}
            ${
              lastAVBImage.metadata
                ? renderAVBOverview({
                    vbmeta: [
                      {
                        member: lastAVBImage.kind === 'footer' ? '尾部指向的 vbmeta' : '独立 vbmeta',
                        metadata: lastAVBImage.metadata,
                      },
                    ],
                    references: [],
                  })
                : '<p class="of-setting-sub">该镜像未发现 AVB 尾部或独立 vbmeta 文件头。</p>'
            }
            ${
              lastAVBImage.checks?.length
                ? `<ul>${lastAVBImage.checks
                    .map(
                      (check) =>
                        `<li>${esc(check.partition)} · ${check.kind === 'hashtree' ? '哈希树' : '摘要'} · ${{ match: '一致', mismatch: '不一致', unchecked: '未检' }[check.status]}${check.reason ? `（${esc(check.reason)}）` : ''}</li>`,
                    )
                    .join('')}</ul>`
                : ''
            }
          </div>
        </details>
      `
          : ''
      }

      <div style="display:flex; justify-content:space-between; align-items:center; flex-wrap:wrap; gap:8px; margin-top:12px;">
        <h3 style="margin:0; font-size:14.5px; font-weight:600;">已解包分区工程（${app.partitionWorkTrees.length}）</h3>
        <div class="of-super-controls">
          <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="studio-refresh-wt">刷新</button>
          <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="studio-pick-wt">手动选目录</button>
        </div>
      </div>

      ${
        app.partitionWorkTrees.length
          ? `
        <div class="of-super-partitions" style="max-height:240px;">
          <table class="of-table">
            <thead>
              <tr>
                <th>分区 / 工程名</th>
                <th>文件系统与原格式</th>
                <th>原逻辑容量 / 压缩</th>
                <th>节点数</th>
                <th>快捷操作</th>
              </tr>
            </thead>
            <tbody>
              ${app.partitionWorkTrees
                .map((w) => {
                  const isSel = w.workTree === activeWorkTree;
                  return `
                  <tr class="of-worktree-row ${isSel ? 'selected' : ''}">
                    <td>
                      <div style="font-weight:600;">${esc(w.partition || '分区')}</div>
                      <div class="of-setting-sub of-prop-path">${esc(w.projectName)}</div>
                    </td>
                    <td>
                      <span class="of-badge ${w.filesystem === 'erofs' ? 'of-badge-scheme' : 'of-badge-global'}">${esc((w.filesystem || '').toUpperCase())}</span>
                      <span class="of-badge of-badge-global">${w.wasSparse ? 'Sparse' : 'Raw'}</span>
                    </td>
                    <td class="of-setting-sub">
                      ${w.logicalBytes ? formatBytes(w.logicalBytes) : '—'}
                      ${w.compressor ? ` · ${esc(w.compressor)}` : ''}
                      ${w.pclusterBytes ? ` (${w.pclusterBytes}B)` : ''}
                    </td>
                    <td class="md3-mono">${w.fileCount ?? '—'}</td>
                    <td>
                      <div class="of-super-controls">
                        <button type="button" class="md3-btn ${isSel ? 'md3-btn-filled' : 'md3-btn-tonal'} md3-btn-sm" data-studio-select-wt="${esc(w.workTree)}">${isSel ? '当前工程' : '选中'}</button>
                        <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-studio-jump-repack="${esc(w.workTree)}">回打包</button>
                        <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-studio-ext-diff="${esc(w.workTree)}" title="扫描资源管理器手动增删的文件与缺失标签">改动体检</button>
                        <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-result-dir="${esc(w.workTree)}">文件</button>
                        <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-studio-jump-edit="prop" data-wt="${esc(w.workTree)}">Prop</button>
                        <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-studio-jump-edit="debloat" data-wt="${esc(w.workTree)}">精简</button>
                        <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-studio-jump-edit="semantic" data-wt="${esc(w.workTree)}">资源</button>
                      </div>
                    </td>
                  </tr>`;
                })
                .join('')}
            </tbody>
          </table>
        </div>
      `
          : `
        <div class="md3-card-filled" style="padding:14px; margin-top:10px; text-align:center;">
          <p class="of-setting-sub" style="margin:0;">暂无已解包分区，点击「选择镜像解包」开始。</p>
        </div>
      `
      }
    </div>`;

  const repackCard = `
    <div class="md3-card" id="mod-repack">
      <div class="md3-card-header">
        <div>
          <h2 class="md3-card-title">自定义回打包</h2>
          <p class="md3-card-desc">锁定上下文 · 支持 EROFS ↔ ext4 互转</p>
        </div>
        ${
          activeWorkTree
            ? `
          <div class="of-super-controls">
            <span class="of-badge of-badge-scheme">${esc(activePart || '分区')}</span>
            <span class="of-badge of-badge-global">${esc((activeFs || '待识别').toUpperCase())}${isCrossFS ? ` → ${esc(effectiveTargetFs.toUpperCase())}` : ''}</span>
          </div>`
            : ''
        }
      </div>

      <div class="of-stepper" aria-label="解打包三步流水线">
        <div class="of-step-node ${activeWorkTree ? 'done' : 'active'}">
          <span class="of-step-num">1</span>
          <div>
            <div style="font-weight:600; font-size:13px;">已解包与上下文锁定</div>
            <div class="of-setting-sub">${activeWorkTree ? `${esc(activePart)} · 上下文就绪` : '请先解包或选中分区'}</div>
          </div>
        </div>
        <div class="of-step-node ${activeWorkTree ? 'done' : ''}">
          <span class="of-step-num">2</span>
          <div>
            <div style="font-weight:600; font-size:13px;">目录修改与编辑</div>
            <div class="of-setting-sub">文件增删 / Prop / 精简 / 动画</div>
          </div>
        </div>
        <div class="of-step-node ${hasRepacked ? 'done' : activeWorkTree ? 'active' : ''}">
          <span class="of-step-num">3</span>
          <div>
            <div style="font-weight:600; font-size:13px;">自定义回打包与回读验证</div>
            <div class="of-setting-sub">${hasRepacked ? '已生成并回读校验通过' : '缺失权限与标签将自动补齐默认值'}</div>
          </div>
        </div>
      </div>

      <div style="margin-top:12px;">
          ${
            activeWorkTree
              ? `
            <div class="md3-card-filled" style="padding:14px 16px;">
              <div style="display:flex; justify-content:space-between; align-items:center; flex-wrap:wrap; gap:8px;">
                <div class="of-super-controls" style="flex:1; min-width:0;">
                  <strong style="font-size:12.5px;">切换分区：</strong>
                  <select class="md3-input" style="max-width:280px; height:32px;" data-repack-wt-switch ${isBusy ? 'disabled' : ''}>
                    ${app.partitionWorkTrees
                      .map(
                        (w) =>
                          `<option value="${esc(w.workTree)}" ${w.workTree === activeWorkTree ? 'selected' : ''}>${esc(w.partition || w.projectName)} · ${esc(w.projectName)} (${esc((w.filesystem || '').toUpperCase())})</option>`,
                      )
                      .join('')}
                  </select>
                  <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="studio-pick-wt" ${isBusy ? 'disabled' : ''}>手动选目录</button>
                </div>
                <div class="of-super-controls">
                  <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-result-dir="${esc(activeWorkTree)}">打开文件目录</button>
                  ${selected?.contextDir ? `<button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-result-dir="${esc(selected.contextDir)}">查看锁定上下文</button>` : ''}
                </div>
              </div>
              <div class="of-setting-sub of-prop-path" style="margin-top:6px;">当前工作树：<span class="md3-mono" title="${esc(activeWorkTree)}">${esc(activeWorkTree)}</span></div>

              <div class="of-param-grid">
                <label class="of-param-field">
                  <strong>目标文件系统（Cross-FS 互转）</strong>
                  <select class="md3-input" data-repack-field="targetFS">
                    <option value="keep" ${targetFSChoice === 'keep' ? 'selected' : ''}>沿用原格式${activeFs ? `（${activeFs.toUpperCase()}）` : ''}</option>
                    <option value="ext4" ${targetFSChoice === 'ext4' ? 'selected' : ''}>转为 ext4（可读写 · 适合二次挂载修改）</option>
                    <option value="erofs" ${targetFSChoice === 'erofs' ? 'selected' : ''}>转为 EROFS（高压缩只读 · 节省 Super 空间）</option>
                  </select>
                </label>

                <label class="of-param-field">
                  <strong>输出容器格式</strong>
                  <select class="md3-input" data-repack-field="sparseMode">
                    <option value="keep" ${app.repackSparseMode === 'keep' ? 'selected' : ''}>沿用原镜像格式${selected ? `（${selected.wasSparse ? 'Sparse' : 'Raw'}）` : ''}</option>
                    <option value="raw" ${app.repackSparseMode === 'raw' ? 'selected' : ''}>强制 Raw 原始镜像</option>
                    <option value="sparse" ${app.repackSparseMode === 'sparse' ? 'selected' : ''}>强制 Android Sparse 镜像</option>
                  </select>
                </label>

                ${
                  effectiveTargetFs === 'ext4'
                    ? `
                  <label class="of-param-field">
                    <strong>ext4 镜像容量策略</strong>
                    <select class="md3-input" data-repack-field="ext4SizeMode">
                      <option value="keep" ${app.ext4SizeMode === 'keep' ? 'selected' : ''}>沿用原分区容量${selected?.logicalBytes ? `（${formatBytes(selected.logicalBytes)}）` : ''}</option>
                      <option value="auto" ${app.ext4SizeMode === 'auto' ? 'selected' : ''}>自动扩容（实际内容 + 预留余量）</option>
                      <option value="custom" ${app.ext4SizeMode === 'custom' ? 'selected' : ''}>自定义固定容量（MiB）</option>
                    </select>
                  </label>
                  ${
                    app.ext4SizeMode === 'auto'
                      ? `
                    <label class="of-param-field">
                      <strong>自动扩容余量（MiB）</strong>
                      <input type="number" min="4" max="2048" step="4" class="md3-input" data-repack-field="ext4AutoMarginMiB" value="${app.ext4AutoMarginMiB}" />
                    </label>`
                      : ''
                  }
                  ${
                    app.ext4SizeMode === 'custom'
                      ? `
                    <label class="of-param-field">
                      <strong>自定义目标容量（MiB）</strong>
                      <input type="number" min="8" max="16384" step="4" class="md3-input" data-repack-field="ext4CustomSizeMiB" value="${app.ext4CustomSizeMiB}" />
                    </label>`
                      : ''
                  }
                `
                    : effectiveTargetFs === 'erofs'
                      ? `
                  <label class="of-param-field">
                    <strong>EROFS 压缩算法（-z）</strong>
                    <div style="display:flex; gap:6px;">
                      <select class="md3-input" style="flex:1;" data-repack-field="erofsCompressor">
                        <option value="" ${app.erofsCompressor === '' ? 'selected' : ''}>沿用原压缩参数${selected?.compressor ? `（${esc(selected.compressor)}）` : '（缺省将报错）'}</option>
                        ${(() => {
                          const opts = app.erofsAlgoReport?.options ?? [];
                          const fallback = [
                            { algo: 'lz4hc,4', source: '默认内置', detail: '' },
                            { algo: 'lz4hc,9', source: '默认内置', detail: '' },
                            { algo: 'lz4hc,12', source: '默认内置', detail: '' },
                            { algo: 'lz4', source: '默认内置', detail: '' },
                            { algo: 'lzma', source: '需内核支持', detail: '' },
                            { algo: 'zstd', source: '需内核支持', detail: '' },
                            { algo: 'none', source: '无压缩', detail: '' },
                          ];
                          const merged = opts.length ? [...opts] : fallback;
                          const seen = new Set(merged.map((o) => o.algo));
                          for (const d of fallback) {
                            if (!seen.has(d.algo)) {
                              seen.add(d.algo);
                              merged.push(d);
                            }
                          }
                          if (app.erofsCompressor && !seen.has(app.erofsCompressor)) {
                            merged.unshift({ algo: app.erofsCompressor, source: '当前指定', detail: '' });
                          }
                          return merged
                            .map(
                              (o) =>
                                `<option value="${esc(o.algo)}" ${app.erofsCompressor === o.algo ? 'selected' : ''}>${esc(o.algo)} [${esc(o.source)}${o.detail ? ` · ${esc(o.detail)}` : ''}]</option>`,
                            )
                            .join('');
                        })()}
                      </select>
                      <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="studio-probe-erofs-algos" title="扫描内核 config / .ko 模块推导可用算法与来源">探测算法</button>
                    </div>
                  </label>
                  <label class="of-param-field">
                    <strong>pcluster 块大小</strong>
                    <select class="md3-input" data-repack-field="erofsPCluster">
                      <option value="0" ${app.erofsPCluster === 0 ? 'selected' : ''}>沿用原值${selected?.pclusterBytes ? `（${selected.pclusterBytes} B）` : ''}</option>
                      <option value="4096" ${app.erofsPCluster === 4096 ? 'selected' : ''}>4096 B（兼容所有 EROFS 内核）</option>
                      <option value="8192" ${app.erofsPCluster === 8192 ? 'selected' : ''}>8192 B（big pcluster，需内核 ≥ 5.13）</option>
                      <option value="16384" ${app.erofsPCluster === 16384 ? 'selected' : ''}>16384 B（big pcluster，需内核 ≥ 5.13）</option>
                      <option value="32768" ${app.erofsPCluster === 32768 ? 'selected' : ''}>32768 B（big pcluster，需内核 ≥ 5.13）</option>
                      <option value="65536" ${app.erofsPCluster === 65536 ? 'selected' : ''}>65536 B（big pcluster，需内核 ≥ 5.13）</option>
                    </select>
                  </label>
                `
                      : ''
                }

                <label class="of-param-field">
                  <strong>输出文件名</strong>
                  <input type="text" class="md3-input md3-mono" data-repack-field="outName" placeholder="${esc(defaultOutName)}" value="${esc(outNameVal)}" />
                </label>
              </div>

              ${
                isCrossFS
                  ? `
                <div class="of-warn-banner" style="margin:6px 0 10px;">
                  <div><strong>跨文件系统转换提醒：${esc(activeFs.toUpperCase())} → ${esc(effectiveTargetFs.toUpperCase())}</strong></div>
                  <div>刷入转换后的分区镜像前，必须同步修改 <code>vendor_boot</code> 或 <code>vendor/etc/fstab.*</code> 中对应挂载点的文件系统类型（改为 <code>${esc(effectiveTargetFs)}</code>），否则开机将因挂载失败卡第一屏！</div>
                  <div class="of-super-controls">
                    <button type="button" class="md3-btn md3-btn-filled md3-btn-sm" data-action="studio-autofix-crossfs-fstab" data-crossfs-part="${esc(activePart)}" data-crossfs-target="${esc(effectiveTargetFs)}">一键联动修补 fstab (${esc(effectiveTargetFs)})</button>
                    <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-action="studio-jump-fstab">手动前往 fstab 修补器</button>
                  </div>
                </div>
              `
                  : ''
              }

              <div class="of-super-controls" style="margin:6px 0 8px;">
                <span class="of-setting-sub">常用防卡米预设：</span>
                <button type="button" class="md3-btn ${app.repackTargetFS === 'erofs' && app.erofsCompressor === 'lz4hc,4' ? 'md3-btn-filled' : 'md3-btn-tonal'} md3-btn-sm" data-repack-preset="erofs_lz4hc4">EROFS lz4hc,4 省空间</button>
                <button type="button" class="md3-btn ${app.repackTargetFS === 'ext4' && app.ext4SizeMode === 'auto' ? 'md3-btn-filled' : 'md3-btn-outlined'} md3-btn-sm" data-repack-preset="ext4_compat">转 ext4 兼容老机型 (自动扩容)</button>
                <button type="button" class="md3-btn ${app.repackTargetFS === 'keep' ? 'md3-btn-tonal' : 'md3-btn-outlined'} md3-btn-sm" data-repack-preset="keep_orig">恢复原格式</button>
              </div>

              ${
                effectiveTargetFs === 'erofs' &&
                (app.erofsCompressor === 'lzma' || app.erofsCompressor === 'zstd' || app.erofsCompressor === 'none')
                  ? `<div class="of-warn-banner" style="margin:4px 0 8px;">
                      <div>⚠ <strong>EROFS 压缩算法提醒：</strong>当前选择了 <code>${esc(app.erofsCompressor)}</code>。多数 Android 内核默认仅稳定支持 <code>lz4hc</code>（推荐 <code>lz4hc,4</code> 或 <code>lz4hc,9</code>），<code>lzma/zstd</code> 若内核未编入解码器会导致直接卡第一屏，<code>none</code> 则极易撑爆 super 分区。</div>
                    </div>`
                  : ''
              }

              ${pclusterBig ? `<p class="of-setting-sub" style="color:var(--md-sys-color-error); margin:4px 0 8px;">注意：已设置 big pcluster（${app.erofsPCluster} B），旧版 5.10/5.4 内核可能无法挂载，请自行确认目标设备内核支持。</p>` : ''}

              ${!effectiveTargetFs ? `<p class="of-setting-sub" style="color:var(--md-sys-color-error); margin:4px 0 8px;">未能识别当前手动目录的文件系统类型，请在上方「目标文件系统」下拉框中选择 ext4 或 EROFS，或确认所选目录为有效的已解包分区工作树。</p>` : ''}

              <div class="of-super-controls" style="margin-top:8px;">
                <button type="button" class="md3-btn md3-btn-filled" data-action="studio-repack-run" ${isBusy ? 'disabled' : ''}>
                  ${
                    isCrossFS
                      ? `跨文件系统转换并回打包为 ${effectiveTargetFs.toUpperCase()}`
                      : `按以上参数回打包 ${effectiveTargetFs === 'erofs' ? 'EROFS' : effectiveTargetFs === 'ext4' ? 'ext4' : '（待识别文件系统）'}`
                  }
                </button>
              </div>
            </div>
          `
              : `
            <div class="md3-card-filled" style="padding:16px;">
              <p class="of-setting-sub" style="margin:0 0 10px;">请先选中已解包工程，或手动选择目录。</p>
              <div class="of-super-controls">
                <button type="button" class="md3-btn md3-btn-outlined" data-repack-partition="" data-filesystem="ext4">选择 ext4 目录直接打包</button>
                <button type="button" class="md3-btn md3-btn-outlined" data-repack-partition="" data-filesystem="erofs">选择 EROFS 目录直接打包</button>
              </div>
            </div>
          `
          }

          ${
            lastLayout
              ? `
            <div class="md3-card-filled" style="padding:10px 14px; margin-top:10px;">
              <p style="margin:0 0 4px;"><strong>原布局保留成品</strong> · ${esc(lastLayout.relativePath)} · ${formatBytes(lastLayout.imageBytes)}</p>
              <p class="of-setting-sub" style="margin:0 0 6px;">文件 ${lastLayout.oldFileBytes} → ${lastLayout.newFileBytes} B · 整图变动 ${lastLayout.changedBytes} B</p>
              ${lastLayout.filesystemWarning ? `<p class="of-setting-sub">${esc(lastLayout.filesystemWarning)}</p>` : ''}
              <div class="of-super-controls">
                <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-result-dir="${esc(lastLayout.outputDir)}">打开成品目录</button>
                ${lastLayout.reportDir !== lastLayout.outputDir ? `<button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-result-dir="${esc(lastLayout.reportDir)}">校验报告</button>` : ''}
              </div>
            </div>
          `
              : ''
          }

          ${
            lastExt4
              ? `
            <div class="md3-card-filled" style="padding:10px 14px; margin-top:10px;">
              <div style="display:flex; justify-content:space-between; align-items:center; flex-wrap:wrap; gap:8px;">
                <strong>ext4 回打包验收通过 · ${esc(lastExt4.partition)}</strong>
                <div>
                  <span class="of-badge of-badge-scheme">${lastExt4.sparse ? 'Android Sparse' : 'Raw'}</span>
                  <span class="of-badge of-badge-global">${formatBytes(lastExt4.imageBytes)}</span>
                </div>
              </div>
              <p class="of-setting-sub of-prop-path" style="margin:4px 0;">成品：${esc(lastExt4.imagePath)}</p>
              <p class="of-setting-sub" style="margin:0 0 6px;">
                文件 ${lastExt4.filesVerified} · 权限 ${lastExt4.nodesVerified} · 符号链接 ${lastExt4.symlinksVerified} · 硬链接 ${lastExt4.hardLinksVerified} ·
                SELinux ${lastExt4.labelledNodes}${lastExt4.unlabelledNodes ? `（无标签 ${lastExt4.unlabelledNodes}）` : ''} · 能力位 ${lastExt4.capabilityNodes}
              </p>
              <div class="of-super-controls">
                <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-result-dir="${esc(lastExt4.outputDir)}">打开成品目录</button>
                ${lastExt4.reportDir !== lastExt4.outputDir ? `<button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-result-dir="${esc(lastExt4.reportDir)}">校验报告</button>` : ''}
                <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-sim-super-img="${esc(lastExt4.imagePath)}" data-sim-super-part="${esc(lastExt4.partition)}">模拟放入 Super 空间</button>
                <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-inspect-partition-avb="${esc(lastExt4.imagePath)}">检查成品 AVB</button>
              </div>
            </div>
          `
              : ''
          }

          ${
            lastErofs
              ? `
            <div class="md3-card-filled" style="padding:10px 14px; margin-top:10px;">
              <div style="display:flex; justify-content:space-between; align-items:center; flex-wrap:wrap; gap:8px;">
                <strong>EROFS 回打包解回验收通过 · ${esc(lastErofs.partition)}</strong>
                <div>
                  <span class="of-badge of-badge-scheme">${lastErofs.sparse ? 'Android Sparse' : 'Raw'}</span>
                  <span class="of-badge of-badge-global">${formatBytes(lastErofs.outcome.imageBytes)}</span>
                  <span class="of-badge of-badge-global">${esc(lastErofs.outcome.compressor)}</span>
                </div>
              </div>
              <p class="of-setting-sub of-prop-path" style="margin:4px 0;">成品：${esc(lastErofs.outcome.imagePath)}</p>
              <p class="of-setting-sub" style="margin:0 0 6px;">
                文件 ${lastErofs.filesChecked} · 权限 ${lastErofs.fsConfigMatched} · 符号链接 ${lastErofs.symlinksMatched} ·
                SELinux ${lastErofs.selinuxMatched}${lastErofs.unlabelledNodes ? `（无标签 ${lastErofs.unlabelledNodes}）` : ''}
              </p>
              <div class="of-super-controls">
                <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-result-dir="${esc(lastErofs.outputDir)}">打开成品目录</button>
                ${lastErofs.reportDir !== lastErofs.outputDir ? `<button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-result-dir="${esc(lastErofs.reportDir)}">校验报告</button>` : ''}
                <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-sim-super-img="${esc(lastErofs.outcome.imagePath)}" data-sim-super-part="${esc(lastErofs.partition)}">模拟放入 Super 空间</button>
                <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-inspect-partition-avb="${esc(lastErofs.outcome.imagePath)}">检查成品 AVB</button>
              </div>
            </div>
          `
              : ''
          }

          ${
            app.superFitResult
              ? `
            <div class="${app.superFitResult.willOverflow ? 'of-warn-banner' : 'of-alert-info'}" style="margin-top:10px; display:flex; justify-content:space-between; align-items:center; flex-wrap:wrap; gap:8px;">
              <div>
                <strong>Super 空间预演 · ${esc(app.superFitResult.partitionName)}</strong>：${esc(app.superFitResult.summary)}
              </div>
              <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="studio-clear-super-fit">关闭</button>
            </div>
          `
              : ''
          }
      </div>
    </div>`;

  if (mode === 'unpack') return unpackCard;
  if (mode === 'repack') return repackCard;
  return `${unpackCard}\n${repackCard}`;
}

export function renderSuperStudioCard(app: OmniForgeApp, tasks: TaskSnapshot[], outRoot: string): string {
  const preview = tasks.find((task) => task.id === app.superPreviewId)?.resultData as SuperLayout | undefined;
  const exported = tasks.find((task) => task.kind === 'super_extract' && task.status === 'succeeded' && task.resultData)
    ?.resultData as SuperExport | undefined;
  const batchExport = tasks.find(
    (task) => task.kind === 'super_extract_batch' && task.status === 'succeeded' && task.resultData,
  )?.resultData as SuperBatchExport | undefined;
  const repacked = tasks.find((task) => task.kind === 'super_repack' && task.status === 'succeeded' && task.resultData)
    ?.resultData as SuperRepackResult | undefined;
  const superBusy = tasks.some(
    (t) =>
      (t.kind === 'super_extract' || t.kind === 'super_extract_batch' || t.kind === 'super_repack') &&
      (t.status === 'queued' || t.status === 'running'),
  );

  // Collect recently built partition images so users can one-click assign them into super!
  const builtPartitions = new Map<string, string>();
  for (const t of tasks) {
    if (t.status !== 'succeeded' || !t.resultData) continue;
    if (t.kind === 'ext4_repack' || t.kind === 'ext4_layout') {
      const r = t.resultData as Ext4RepackResult | Ext4LayoutResult;
      if (r.partition && r.imagePath && !builtPartitions.has(r.partition.toLowerCase())) {
        builtPartitions.set(r.partition.toLowerCase(), r.imagePath);
      }
    } else if (t.kind === 'erofs_repack') {
      const r = t.resultData as ErofsRepackResult;
      if (r.partition && r.outcome?.imagePath && !builtPartitions.has(r.partition.toLowerCase())) {
        builtPartitions.set(r.partition.toLowerCase(), r.outcome.imagePath);
      }
    }
  }

  const findBuiltMatch = (partName: string): string | undefined => {
    const low = partName.toLowerCase();
    const base = low.replace(/_[ab]$/, '');
    return builtPartitions.get(low) ?? builtPartitions.get(base);
  };

  const segColors = ['#4F8CFF', '#38BDF8', '#818CF8', '#34D399', '#F59E0B', '#F472B6', '#A78BFA'];
  const renderSuperCapacityVisual = (layout: SuperLayout): string => {
    const totalCap = layout.devices.reduce((acc, d) => acc + d.sizeBytes, 0) || layout.logicalBytes || 1;
    const nonEmpty = layout.partitions.filter((p) => p.sizeBytes > 0);
    const usedBytes = nonEmpty.reduce((acc, p) => acc + p.sizeBytes, 0);
    const freeBytes = Math.max(0, totalCap - usedBytes);
    const isAligned = layout.devices.every((d) => d.alignment === 1048576 || d.alignment === 0);
    return `
      <div class="md3-card-filled" style="margin-top:10px;">
        <div style="display:flex; justify-content:space-between; align-items:center; flex-wrap:wrap; gap:8px; margin-bottom:8px;">
          <div style="font-weight:600; font-size:13px;">
            Super 动态分区容量图 · <span class="md3-mono">${formatBytes(totalCap)}</span>
            <span class="of-setting-sub" style="margin-left:8px;">${layout.sparse ? 'Android Sparse' : 'Raw'} · 槽位 ${layout.slot}/${layout.geometry.slotCount} · 块 ${layout.geometry.logicalBlockSize.toLocaleString()} B</span>
          </div>
          <div style="display:flex; gap:6px; flex-wrap:wrap;">
            ${isAligned ? '<span class="of-risk-pill of-risk-low">1 MiB 对齐 ✓</span>' : ''}
            <span class="of-badge of-badge-global">已分配 ${formatBytes(usedBytes)} / 空闲 ${formatBytes(freeBytes)}</span>
          </div>
        </div>
        <div class="of-super-cap-bar" role="img" aria-label="Super 分区容量占比">
          ${nonEmpty
            .map((p, idx) => {
              const pct = Math.max(1.2, (p.sizeBytes / totalCap) * 100);
              const color = segColors[idx % segColors.length];
              return `<div class="of-super-cap-seg" style="width:${pct.toFixed(2)}%; background:${color};" title="${esc(p.name)}: ${formatBytes(p.sizeBytes)}"></div>`;
            })
            .join('')}
          ${freeBytes > 0 ? `<div class="of-super-cap-seg" style="flex:1; background:rgba(var(--md-sys-rgb-on-surface),0.12);" title="可用空间: ${formatBytes(freeBytes)}"></div>` : ''}
        </div>
        <div class="of-super-cap-legend">
          ${nonEmpty
            .slice(0, 8)
            .map(
              (p, idx) => `
            <span class="of-super-cap-legend-item">
              <span class="of-super-cap-swatch" style="background:${segColors[idx % segColors.length]};"></span>
              <span class="md3-mono">${esc(p.name)}</span>
              <span>${formatBytes(p.sizeBytes)}</span>
            </span>`,
            )
            .join('')}
          ${freeBytes > 0 ? `<span class="of-super-cap-legend-item"><span class="of-super-cap-swatch" style="background:rgba(var(--md-sys-rgb-on-surface),0.2);"></span><span>可用空间 ${formatBytes(freeBytes)}</span></span>` : ''}
        </div>
        <details style="margin-top:8px;">
          <summary>分组容量上限与物理设备信息（${layout.groups.length} 组 · 元数据区 ${layout.geometry.metadataMaxBytes.toLocaleString()} B）</summary>
          <ul style="margin:6px 0;">${layout.groups.map((group) => `<li>${esc(group.name)} · ${group.maximumBytes ? formatBytes(group.maximumBytes) : '未设组容量限制'}</li>`).join('')}</ul>
          <ul style="margin:6px 0;">${layout.devices.map((device) => `<li>${esc(device.name)} · ${formatBytes(device.sizeBytes)} · 对齐 ${device.alignment.toLocaleString()} B · 偏移 ${device.alignmentOffset.toLocaleString()} B</li>`).join('')}</ul>
        </details>
      </div>`;
  };

  return `
    <div class="md3-card">
      <div class="md3-card-header">
        <div>
          <h2 class="md3-card-title">Super 动态分区</h2>
          <p class="md3-card-desc">批量提取 · 多分区替换 · 重新封装</p>
        </div>
        <form data-action="preview-super" class="of-super-controls">
          <label style="font-size:12.5px;">槽位 <input class="md3-input" style="width:68px; height:34px;" data-super-slot type="number" min="0"
            max="${preview ? preview.geometry.slotCount - 1 : 4294967295}" step="1" required value="${esc(app.superSlot)}"></label>
          <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-action="pick-super">选择 super 镜像</button>
          <button type="submit" class="md3-btn md3-btn-filled md3-btn-sm" ${app.superSource ? '' : 'disabled'}>读取布局预览</button>
        </form>
      </div>
      ${app.superSource ? `<p class="md3-mono of-setting-sub" style="overflow-wrap:anywhere; margin:0 0 6px;">当前镜像：${esc(app.superSource)}</p>` : ''}

      ${
        preview
          ? `
        ${renderSuperCapacityVisual(preview)}

        <div class="of-bento-split" style="margin-top:14px;">
          <div>
            <div class="of-super-controls" style="margin-bottom:8px;">
              <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-action="super-extract-batch"
                ${app.superSelectedExtract.size > 0 && !superBusy ? '' : 'disabled'}>批量提取所选分区 (${app.superSelectedExtract.size})</button>
              <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="super-select-all">全选可提取</button>
              <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="super-select-none">取消勾选</button>
            </div>

            <div class="of-super-partitions" tabindex="0" aria-label="逻辑分区列表" style="margin:0;">
              <table class="of-table">
                <thead><tr><th style="width:38px;">选</th><th>逻辑分区</th><th>分组</th><th>当前大小</th><th>操作</th></tr></thead>
                <tbody>
                  ${
                    preview.partitions.length
                      ? preview.partitions
                          .map((part) => {
                            const queuedPath = app.superMultiReplacements.get(part.name);
                            const builtMatch = findBuiltMatch(part.name);
                            const canExtract = !part.unavailable && part.sizeBytes > 0;
                            return `
                      <tr ${queuedPath ? 'class="of-worktree-row selected"' : ''}>
                        <td>
                          ${canExtract ? `<input type="checkbox" data-super-mark="${esc(part.name)}" ${app.superSelectedExtract.has(part.name) ? 'checked' : ''} />` : '—'}
                        </td>
                        <td>
                          <div style="font-weight:600;">${esc(part.name)}</div>
                          ${queuedPath ? `<div class="of-setting-sub of-prop-path" style="color:var(--md-sys-color-primary);">待替换：${esc(queuedPath)}</div>` : ''}
                        </td>
                        <td class="of-setting-sub">${esc(part.group)}</td>
                        <td class="md3-mono">${formatBytes(part.sizeBytes)}</td>
                        <td>
                          ${
                            part.unavailable
                              ? `<span class="of-setting-sub">${esc(part.unavailable)}</span>`
                              : `
                            <div class="of-super-controls">
                              <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-super-extract="${esc(part.name)}" ${superBusy ? 'disabled' : ''}>提取</button>
                              <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-super-queue-pick="${esc(part.name)}">${queuedPath ? '更换' : '排队替换'}</button>
                              ${!queuedPath && builtMatch ? `<button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-super-queue-built="${esc(part.name)}" data-built-path="${esc(builtMatch)}">用刚打包成品</button>` : ''}
                              ${queuedPath ? `<button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-super-queue-remove="${esc(part.name)}">移除</button>` : ''}
                            </div>`
                          }
                        </td>
                      </tr>`;
                          })
                          .join('')
                      : '<tr><td colspan="5">该槽位没有逻辑分区。</td></tr>'
                  }
                </tbody>
              </table>
            </div>
          </div>

          <div class="of-bento-sticky">
            <div class="md3-card-filled">
              <div style="display:flex; justify-content:space-between; align-items:center; gap:8px; margin-bottom:10px;">
                <strong style="font-size:14px;">重组队列与导出配置</strong>
                ${app.superMultiReplacements.size > 0 ? `<button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="super-clear-replacements">清空 (${app.superMultiReplacements.size})</button>` : ''}
              </div>
              ${
                app.superMultiReplacements.size > 0
                  ? `
                <div style="display:flex; flex-direction:column; gap:6px; margin-bottom:12px;">
                  ${Array.from(app.superMultiReplacements.entries())
                    .map(
                      ([pName, pPath]) => `
                    <div style="display:flex; justify-content:space-between; align-items:center; gap:8px; padding:8px 10px; border-radius:9px; background:var(--md-sys-color-surface-container-low); border:1px solid rgba(var(--md-sys-rgb-on-surface),0.09);">
                      <div style="min-width:0;">
                        <div style="font-weight:600; font-size:12.5px;">${esc(pName)}</div>
                        <div class="of-setting-sub of-prop-path" style="font-size:11px;">${esc(pPath.split(/[\\/]/).pop() || pPath)}</div>
                      </div>
                      <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-super-queue-remove="${esc(pName)}">移出</button>
                    </div>`,
                    )
                    .join('')}
                </div>
              `
                  : `<p class="of-setting-sub" style="margin:0 0 10px;">未加入替换项，将按原逻辑分区结构重新封装。</p>`
              }

              <label class="of-param-field" style="margin-bottom:10px;">
                <strong>输出容器格式</strong>
                <select class="md3-input" data-super-opt="sparseMode">
                  <option value="keep" ${app.superSparseMode === 'keep' ? 'selected' : ''}>沿用原格式（${preview.sparse ? 'Android Sparse' : 'Raw'}）</option>
                  <option value="raw" ${app.superSparseMode === 'raw' ? 'selected' : ''}>强制 Raw 原始镜像</option>
                  <option value="sparse" ${app.superSparseMode === 'sparse' ? 'selected' : ''}>强制 Android Sparse 镜像</option>
                </select>
              </label>

              <label style="display:flex; align-items:flex-start; gap:7px; cursor:pointer; font-size:12.5px; margin-bottom:12px;">
                <input type="checkbox" style="margin-top:3px;" data-super-opt="allowResize" ${app.superAllowResize ? 'checked' : ''} />
                <span>允许动态调整分区大小</span>
              </label>

              <div style="display:flex; flex-direction:column; gap:8px;">
                <button type="button" class="md3-btn md3-btn-filled" style="width:100%;" data-action="super-repack-studio" ${superBusy ? 'disabled' : ''}>
                  ${app.superMultiReplacements.size ? `开始重组 super（替换 ${app.superMultiReplacements.size} 个分区）` : '按原分区重组 super.img'}
                </button>
              </div>
              <div class="of-setting-sub" style="margin-top:8px; font-size:11.5px; line-height:1.5;">
                防超限提示：若重组时提示 super 空间不足，可优先：① 在「预装应用精简」中清理冗余 APK；② 移除多余的 <code>product</code> 分区内容；③ 在回打包页将大分区转为 <code>EROFS lz4hc,4</code> 压缩。
              </div>
              <div class="of-setting-sub of-prop-path" style="margin-top:6px; font-size:11.5px;">输出目录：${esc(outRoot)}</div>
            </div>
          </div>
        </div>
      `
          : ''
      }

      ${
        batchExport
          ? `
        <div class="md3-card-filled" style="padding:10px 14px; margin-top:10px;">
          <div style="display:flex; justify-content:space-between; align-items:center; flex-wrap:wrap; gap:8px; margin-bottom:6px;">
            <strong>已批量提取 ${batchExport.items.length} 个逻辑分区</strong>
            <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-result-dir="${esc(batchExport.outputDir)}">打开提取目录</button>
          </div>
          <div class="of-super-partitions" style="max-height:170px; margin:0;">
            <table class="of-table">
              <thead><tr><th>分区</th><th>大小</th><th>SHA-256</th><th>下一步</th></tr></thead>
              <tbody>
                ${batchExport.items
                  .map(
                    (it) => `
                  <tr>
                    <td class="md3-mono">${esc(it.partition.name)}</td>
                    <td>${formatBytes(it.partition.sizeBytes)}</td>
                    <td class="md3-mono of-setting-sub">${esc(it.sha256.slice(0, 16))}…</td>
                    <td>
                      <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-studio-unpack-path="${esc(it.imagePath)}">直接解包此分区</button>
                    </td>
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

      ${
        exported
          ? `
        <div class="md3-card-filled" style="padding:10px 14px; margin-top:10px;">
          <p style="margin:0 0 4px;"><strong>已提取 ${esc(exported.partition.name)}</strong> · ${formatBytes(exported.partition.sizeBytes)}</p>
          <p class="of-setting-sub md3-mono" style="overflow-wrap:anywhere; margin:0 0 6px;">SHA-256 ${esc(exported.sha256)}</p>
          <div class="of-super-controls">
            ${exported.imagePath ? `<button type="button" class="md3-btn md3-btn-filled md3-btn-sm" data-studio-unpack-path="${esc(exported.imagePath)}">直接解包此分区</button>` : ''}
            <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-result-dir="${esc(exported.outputDir)}">打开提取目录</button>
          </div>
        </div>
      `
          : ''
      }

      ${
        repacked
          ? `
        <div class="md3-card-filled" style="padding:10px 14px; margin-top:10px;">
          <p style="margin:0 0 4px;">
            <strong>super 重组与全分区回读通过</strong> · ${repacked.sparse ? 'Android Sparse' : 'Raw'} · ${formatBytes(repacked.sizeBytes)} · 已核对 ${Object.keys(repacked.partitionHashes).length} 个分区
            ${repacked.replacement ? ` · 已替换：${esc(repacked.replacement)}` : ''}
          </p>
          <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-result-dir="${esc(repacked.outputDir)}">打开重组产物与报告</button>
        </div>
      `
          : ''
      }
    </div>`;
}

export function renderBootStudioCard(app: OmniForgeApp, tasks: TaskSnapshot[], outRoot: string): string {
  const subTab = app.bootStudioSubTab || 'boot';
  const busy = tasks.some(
    (t) =>
      (t.kind === 'boot_unpack' ||
        t.kind === 'boot_repack' ||
        t.kind === 'vendor_boot_unpack' ||
        t.kind === 'vendor_boot_repack') &&
      (t.status === 'queued' || t.status === 'running'),
  );
  const lastRepack = tasks.find((t) => t.kind === 'boot_repack' && t.status === 'succeeded' && t.resultData)
    ?.resultData as BootRepackExport | undefined;
  const lastVendorRepack = tasks.find(
    (t) => t.kind === 'vendor_boot_repack' && t.status === 'succeeded' && t.resultData,
  )?.resultData as VendorBootRepackResult | undefined;
  const selected =
    app.bootWorkDirs.find((b) => b.workDir === app.selectedBootWorkDir) ??
    (app.selectedBootWorkDir
      ? ({
          workDir: app.selectedBootWorkDir,
          projectName: app.selectedBootWorkDir.split(/[\\/]/).pop() || '外部 Boot 目录',
          ramdiskDir: `${app.selectedBootWorkDir}/ramdisk`,
          modTime: '',
          meta: {
            schemaVersion: 1,
            sourcePath: app.selectedBootWorkDir,
            sourceSha256: '',
            originalFileSize: 0,
            headerVersion: 0,
            pageSize: 0,
            rawOsVersion: 0,
            osVersion: '',
            securityPatchLevel: '',
            cmdline: app.bootRepackCmdline || '',
            ramdiskFormat: 'keep',
            ramdiskExtracted: true,
            ramdiskEntryCount: 0,
            hasKernel: true,
            hasRamdisk: true,
            hasSecond: false,
            hasRecoveryDtbo: false,
            hasDtb: false,
            hasBootSignature: false,
            hasAvbFooter: false,
            kernelBanner: '',
          },
        } as (typeof app.bootWorkDirs)[number])
      : app.bootWorkDirs[0]);
  const vendorDirs = app.vendorBootWorkDirs ?? [];
  const selectedVendor =
    vendorDirs.find((v) => v.workDir === app.selectedVendorBootWorkDir) ??
    (app.selectedVendorBootWorkDir
      ? ({
          workDir: app.selectedVendorBootWorkDir,
          projectName: app.selectedVendorBootWorkDir.split(/[\\/]/).pop() || '外部 Vendor_Boot 目录',
          headerVersion: 0,
          pageSize: 0,
          ramdiskCount: 0,
          hasBootconfig: false,
          hasDtb: false,
          fstabCount: 0,
          cmdline: app.vendorBootCmdline || '',
          bootconfig: app.vendorBootConfig || '',
        } as (typeof vendorDirs)[number])
      : vendorDirs[0]);

  const fstabFiles = app.fstabFiles ?? [];
  const selectedFstab = fstabFiles.find((f) => f.relPath === app.selectedFstabRelPath) ?? fstabFiles[0];
  const fstabQuickDirs: { label: string; dir: string }[] = [
    ...vendorDirs.map((v) => ({ label: `Vendor_Boot · ${v.projectName}`, dir: v.workDir })),
    ...(app.partitionWorkTrees ?? []).map((w) => ({
      label: `分区 ${w.partition || w.projectName} (${w.filesystem})`,
      dir: w.workTree,
    })),
  ];

  const mbTool = (app.externalTools ?? []).find((t) => t.name === 'magiskboot');
  const mbReady = Boolean(mbTool?.found);
  const bootEngine = app.bootEngine === 'magiskboot' ? 'magiskboot' : 'builtin';

  const renderBootEngineBar = () => `
    <div style="display:flex; align-items:center; justify-content:space-between; flex-wrap:wrap; gap:8px; margin-bottom:10px; padding:8px 10px; border-radius:10px; background:var(--md-sys-color-surface-container-low); border:1px solid var(--of-border-subtle);">
      <div style="display:flex; align-items:center; gap:8px; flex-wrap:wrap;">
        <span style="font-size:12px; font-weight:600;">解包/打包引擎</span>
        <select class="md3-select" style="height:28px; font-size:12px;" data-boot-engine-select>
          <option value="builtin" ${bootEngine === 'builtin' ? 'selected' : ''}>内置纯 Go 引擎（默认）</option>
          <option value="magiskboot" ${bootEngine === 'magiskboot' ? 'selected' : ''}>外部 magiskboot（完整兼容原厂变体）</option>
        </select>
        <span class="of-badge ${mbReady ? 'of-badge-global' : 'of-badge-project'}">magiskboot: ${mbReady ? '已就绪' : '未配置'}</span>
      </div>
      ${
        !mbReady && bootEngine === 'magiskboot'
          ? `<button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="boot-open-ext-tools-settings">前往设置配置 magiskboot</button>`
          : mbReady
            ? `<span class="of-setting-sub md3-mono" style="font-size:11px; max-width:320px; overflow:hidden; text-overflow:ellipsis; white-space:nowrap;" title="${esc(mbTool?.path || '')}">${esc(mbTool?.path || '')}</span>`
            : ''
      }
    </div>`;

  const renderBootTab = () => `
    ${renderBootEngineBar()}
    <div style="display:flex; justify-content:space-between; align-items:center; flex-wrap:wrap; gap:8px; margin-bottom:10px;">
      <p class="of-setting-sub" style="margin:0;">Android Boot v0–v4 解包与回打包（支持内置引擎与外部 magiskboot）</p>
      <div class="of-super-controls">
        <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="boot-studio-refresh">刷新列表</button>
        <button type="button" class="md3-btn md3-btn-filled md3-btn-sm" data-action="boot-studio-unpack" ${busy ? 'disabled' : ''}>选择 boot / init_boot 解包</button>
      </div>
    </div>

    ${
      app.bootWorkDirs.length
        ? `
      <div class="of-super-partitions" style="max-height:180px;">
        <table class="of-table">
          <thead><tr><th>工程目录</th><th>Header / OS</th><th>Ramdisk 格式与条目</th><th>组件</th><th>操作</th></tr></thead>
          <tbody>
            ${app.bootWorkDirs
              .map((b) => {
                const isSel = selected?.workDir === b.workDir;
                return `
                <tr class="of-worktree-row ${isSel ? 'selected' : ''}">
                  <td>
                    <div style="font-weight:600;">${esc(b.projectName)} ${b.meta.engine === 'magiskboot' ? '<span class="of-badge of-badge-scheme" style="font-size:10px;">magiskboot</span>' : ''}</div>
                    <div class="of-setting-sub of-prop-path">${esc(b.meta.sourcePath.split(/[\\/]/).pop() || '')}</div>
                  </td>
                  <td class="of-setting-sub">v${b.meta.headerVersion} · OS ${esc(b.meta.osVersion)} (${esc(b.meta.securityPatchLevel)})</td>
                  <td class="of-setting-sub">${esc(b.meta.ramdiskFormat)} · ${b.meta.ramdiskEntryCount} 项</td>
                  <td class="md3-mono of-setting-sub">${esc((b.meta.components || []).join(', ') || '—')}</td>
                  <td>
                    <div class="of-super-controls">
                      <button type="button" class="md3-btn ${isSel ? 'md3-btn-filled' : 'md3-btn-tonal'} md3-btn-sm" data-boot-select="${esc(b.workDir)}">${isSel ? '已选中' : '选中'}</button>
                      <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-result-dir="${esc(b.workDir)}">目录</button>
                    </div>
                  </td>
                </tr>`;
              })
              .join('')}
          </tbody>
        </table>
      </div>
    `
        : `<p class="of-setting-sub">暂无已解包的 Boot 工程。点击右上角按钮选择 <code>boot.img</code> 或 <code>init_boot.img</code>（输出至 ${esc(outRoot)}）。</p>`
    }

    ${
      selected
        ? `
      <div class="md3-card-filled" style="padding:12px 14px; margin-top:10px;">
        <div style="display:flex; justify-content:space-between; align-items:center; flex-wrap:wrap; gap:8px; margin-bottom:6px;">
          <div>
            <strong>当前 Boot 工程：${esc(selected.projectName)}</strong>
            <span class="of-badge of-badge-scheme" style="margin-left:6px;">Header v${selected.meta.headerVersion}</span>
            ${selected.meta.hasAvbFooter ? `<span class="of-badge of-badge-global">原图含 AVB Footer</span>` : ''}
          </div>
          <div class="of-super-controls">
            <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-inspect-boot-ko="${esc(selected.workDir)}" data-inspect-boot-banner="${esc(selected.meta.kernelBanner || '')}">体检 .ko 驱动 vermagic</button>
            <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-result-dir="${esc(selected.workDir)}">打开工程目录</button>
            ${selected.ramdiskDir ? `<button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-result-dir="${esc(selected.ramdiskDir)}">编辑 ramdisk 目录</button>` : ''}
          </div>
        </div>
        <div class="of-setting-sub" style="margin-bottom:8px;">
          内核版本：${esc(selected.meta.kernelBanner || '未读到')} · 原大小：${formatBytes(selected.meta.originalFileSize)} · 页大小：${selected.meta.pageSize} B
        </div>
        ${
          app.bootModulesReport && app.bootModulesReport.workDir === selected.workDir
            ? `<div style="margin-bottom:8px; padding:8px 10px; border-radius:8px; background:var(--md-sys-color-surface-container-low); border:1px solid var(--of-border-subtle);">
                <div style="display:flex; justify-content:space-between; align-items:center; gap:8px;">
                  <strong>.ko 内核驱动体检：${esc(app.bootModulesReport.summary)}</strong>
                  <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="boot-ko-clear">关闭</button>
                </div>
                ${
                  app.bootModulesReport.modules.length
                    ? `<div class="of-super-partitions" style="max-height:150px; margin-top:6px;">
                        <table class="of-table">
                          <thead><tr><th>模块</th><th>vermagic</th><th>状态</th></tr></thead>
                          <tbody>${app.bootModulesReport.modules
                            .slice(0, 40)
                            .map(
                              (m) =>
                                `<tr><td class="md3-mono" style="font-size:11.5px;" title="${esc(m.relPath)}">${esc(m.fileName || m.relPath.split('/').pop() || m.relPath)}</td><td class="md3-mono of-setting-sub" style="font-size:11px;">${esc(m.vermagic || '—')}</td><td>${m.vermagicMatches ? '<span class="of-risk-pill of-risk-low">匹配</span>' : `<span class="of-risk-pill of-risk-high">${esc(m.warning || '不匹配')}</span>`}</td></tr>`,
                            )
                            .join('')}</tbody>
                        </table>
                      </div>`
                    : ''
                }
              </div>`
            : ''
        }
        ${
          selected.meta.headerVersion >= 3
            ? `<div class="of-alert-info" style="margin:0 0 8px; font-size:11.5px;">
                <strong>Boot Header v${selected.meta.headerVersion} 提醒：</strong>请保持与目标分区原大小（${formatBytes(selected.meta.originalFileSize)}）对齐；若重签 AVB Footer，请核对 <code>com.android.build.boot.os_version</code> / <code>security_patch</code> 属性并确保输出镜像不超过原物理分区大小。
              </div>`
            : ''
        }
        <div class="of-param-grid">
          <label class="of-param-field" style="grid-column: 1 / -1;">
            <strong>内核启动参数 (cmdline)</strong>
            <input type="text" class="md3-input md3-mono" data-boot-field="cmdline" placeholder="直接修改启动参数；删空或勾选下方清空选项即可清除原 cmdline" value="${esc(app.bootRepackCmdline)}" ${app.bootRepackClearCmdline ? 'disabled' : ''} />
          </label>
          <label class="of-param-field">
            <strong>Ramdisk 回压格式</strong>
            <select class="md3-input" data-boot-field="ramdiskFormat">
              <option value="keep" ${app.bootRepackRamdiskFmt === 'keep' ? 'selected' : ''}>沿用原格式（${esc(selected.meta.ramdiskFormat)}）</option>
              <option value="gzip" ${app.bootRepackRamdiskFmt === 'gzip' ? 'selected' : ''}>gzip（通用兼容）</option>
              <option value="lz4_legacy" ${app.bootRepackRamdiskFmt === 'lz4_legacy' ? 'selected' : ''}>lz4_legacy（现代高通/联发科常见）</option>
              <option value="lz4_frame" ${app.bootRepackRamdiskFmt === 'lz4_frame' ? 'selected' : ''}>lz4_frame（标准 LZ4 帧）</option>
              <option value="cpio_raw" ${app.bootRepackRamdiskFmt === 'cpio_raw' ? 'selected' : ''}>cpio_raw（不压缩）</option>
            </select>
          </label>
        </div>
        <div class="of-super-controls" style="margin-top:8px;">
          <label style="display:flex; align-items:center; gap:6px; font-size:12.5px; cursor:pointer;">
            <input type="checkbox" data-boot-field="clearCmdline" ${app.bootRepackClearCmdline ? 'checked' : ''} />
            <span>清空内核启动参数 (cmdline)</span>
          </label>
          <label style="display:flex; align-items:center; gap:6px; font-size:12.5px; cursor:pointer;">
            <input type="checkbox" data-boot-field="padToOriginal" ${app.bootRepackPadOriginal ? 'checked' : ''} />
            <span>按原镜像分区体积（${formatBytes(selected.meta.originalFileSize)}）补零对齐并防越界</span>
          </label>
          <button type="button" class="md3-btn md3-btn-filled" data-action="boot-studio-repack" ${busy ? 'disabled' : ''}>回打包 Boot 并回读校验</button>
        </div>
      </div>
    `
        : ''
    }

    ${
      lastRepack
        ? `
      <div class="md3-card-filled" style="padding:10px 14px; margin-top:10px;">
        <p style="margin:0 0 4px;">
          <strong>Boot 回打包回读校验通过</strong> · Header v${lastRepack.headerVersion} · ${formatBytes(lastRepack.imageBytes)} · Ramdisk ${esc(lastRepack.ramdiskFormat)}（${lastRepack.ramdiskEntries} 项）
        </p>
        <p class="of-setting-sub md3-mono of-prop-path" style="margin:0 0 4px;">Cmdline：${lastRepack.cmdline ? esc(lastRepack.cmdline) : '（已清空）'}</p>
        <p class="of-setting-sub md3-mono of-prop-path" style="margin:0 0 6px;">SHA-256 ${esc(lastRepack.imageSha256)}</p>
        <div class="of-super-controls">
          <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-result-dir="${esc(lastRepack.outputDir)}">打开成品与报告目录</button>
          <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-inspect-partition-avb="${esc(lastRepack.imagePath)}">检查 AVB</button>
        </div>
      </div>
    `
        : ''
    }
  `;

  const renderVendorBootTab = () => `
    ${renderBootEngineBar()}
    <div style="display:flex; justify-content:space-between; align-items:center; flex-wrap:wrap; gap:8px; margin-bottom:10px;">
      <p class="of-setting-sub" style="margin:0;">vendor_boot v3/v4 · Ramdisk / DTB / bootconfig（支持内置引擎与外部 magiskboot）</p>
      <div class="of-super-controls">
        <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="vboot-refresh">刷新列表</button>
        <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-action="vboot-inspect" ${busy ? 'disabled' : ''}>体检 vendor_boot</button>
        <button type="button" class="md3-btn md3-btn-filled md3-btn-sm" data-action="vboot-unpack" ${busy ? 'disabled' : ''}>选择 vendor_boot.img 解包</button>
      </div>
    </div>

    ${
      app.vendorBootInspect
        ? `
      <div class="md3-card-filled" style="padding:10px 14px; margin-bottom:10px;">
        <div style="display:flex; justify-content:space-between; align-items:center; flex-wrap:wrap; gap:8px;">
          <div>
            <strong>Vendor_Boot 体检结果</strong>
            <span class="of-badge of-badge-scheme" style="margin-left:6px;">Header v${app.vendorBootInspect.headerVersion}</span>
            <span class="of-badge of-badge-global">${formatBytes(app.vendorBootInspect.fileSize)}</span>
            ${app.vendorBootInspect.hasAvbFooter ? '<span class="of-badge of-badge-global">含 AVB Footer</span>' : ''}
          </div>
          <div class="of-super-controls">
            <button type="button" class="md3-btn md3-btn-filled md3-btn-sm" data-vboot-unpack-path="${esc(app.vendorBootInspect.path)}" ${busy ? 'disabled' : ''}>立即解包</button>
            <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="vboot-clear-inspect">关闭</button>
          </div>
        </div>
        <div class="of-setting-sub of-prop-path" style="margin-top:4px;">${esc(app.vendorBootInspect.path)}</div>
        <div class="of-setting-sub" style="margin-top:4px; display:flex; flex-wrap:wrap; gap:12px;">
          <span>页大小：${app.vendorBootInspect.pageSize} B</span>
          <span>Vendor Ramdisk：${formatBytes(app.vendorBootInspect.vendorRamdiskSize)} (${esc(app.vendorBootInspect.ramdiskFormat)})</span>
          <span>DTB：${formatBytes(app.vendorBootInspect.dtbSize)}</span>
          ${app.vendorBootInspect.bootconfigSize ? `<span>Bootconfig：${app.vendorBootInspect.bootconfigSize} B</span>` : ''}
          ${app.vendorBootInspect.ramdiskFragments?.length ? `<span>v4 分片表：${app.vendorBootInspect.ramdiskFragments.length} 项</span>` : ''}
        </div>
      </div>
    `
        : ''
    }

    ${
      vendorDirs.length
        ? `
      <div class="of-super-partitions" style="max-height:180px;">
        <table class="of-table">
          <thead><tr><th>Vendor_Boot 工程</th><th>Header / 页</th><th>Ramdisk 分片</th><th>Bootconfig / DTB / fstab</th><th>操作</th></tr></thead>
          <tbody>
            ${vendorDirs
              .map((v) => {
                const isSel = selectedVendor?.workDir === v.workDir;
                return `
                <tr class="of-worktree-row ${isSel ? 'selected' : ''}">
                  <td>
                    <div style="font-weight:600;">${esc(v.projectName)}</div>
                    <div class="of-setting-sub of-prop-path">${esc(v.workDir)}</div>
                  </td>
                  <td class="of-setting-sub">v${v.headerVersion} · ${v.pageSize} B</td>
                  <td class="of-setting-sub">${v.ramdiskCount} 个分片</td>
                  <td class="of-setting-sub">${v.hasBootconfig ? '含 bootconfig' : '无 bootconfig'} · ${v.hasDtb ? '含 DTB' : '无 DTB'} · fstab ${v.fstabCount}</td>
                  <td>
                    <div class="of-super-controls">
                      <button type="button" class="md3-btn ${isSel ? 'md3-btn-filled' : 'md3-btn-tonal'} md3-btn-sm" data-vboot-select="${esc(v.workDir)}">${isSel ? '已选中' : '选中'}</button>
                      <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-vboot-to-fstab="${esc(v.workDir)}">修补 fstab</button>
                      <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-result-dir="${esc(v.workDir)}">目录</button>
                    </div>
                  </td>
                </tr>`;
              })
              .join('')}
          </tbody>
        </table>
      </div>
    `
        : `<p class="of-setting-sub">暂无已解包的 Vendor_Boot 工程。点击上方「选择 vendor_boot.img 解包」开始。</p>`
    }

    ${
      selectedVendor
        ? `
      <div class="md3-card-filled" style="padding:12px 14px; margin-top:10px;">
        <div style="display:flex; justify-content:space-between; align-items:center; flex-wrap:wrap; gap:8px; margin-bottom:8px;">
          <div>
            <strong>当前 Vendor_Boot：${esc(selectedVendor.projectName)}</strong>
            <span class="of-badge of-badge-scheme" style="margin-left:6px;">v${selectedVendor.headerVersion}</span>
            ${selectedVendor.fstabCount > 0 ? `<span class="of-badge of-badge-global">发现 ${selectedVendor.fstabCount} 个 fstab</span>` : ''}
          </div>
          <div class="of-super-controls">
            <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-vboot-check-budget="${esc(selectedVendor.workDir)}">检查分区预算</button>
            <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-inspect-boot-ko="${esc(selectedVendor.workDir)}" data-inspect-boot-banner="${esc((app.bootWorkDirs.find((b) => b.workDir === app.selectedBootWorkDir) ?? app.bootWorkDirs[0])?.meta.kernelBanner || '')}">体检 .ko 驱动 vermagic</button>
            <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-vboot-to-fstab="${esc(selectedVendor.workDir)}">扫描并修补此目录 fstab</button>
            <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-result-dir="${esc(selectedVendor.workDir)}">打开工程目录</button>
          </div>
        </div>
        ${
          app.vendorBootBudget && app.vendorBootBudget.workDir === selectedVendor.workDir
            ? `<div style="margin-bottom:8px; padding:8px 10px; border-radius:8px; background:var(--md-sys-color-surface-container-low); border:1px solid ${app.vendorBootBudget.overBudget ? 'var(--md-sys-color-error)' : 'var(--md-sys-color-outline-variant)'}; font-size:12px;">
                <div style="display:flex; justify-content:space-between; align-items:center; gap:8px; flex-wrap:wrap;">
                  <strong>vendor_boot v${app.vendorBootBudget.headerVersion} 空间预算：${app.vendorBootBudget.overBudget ? `超出 ${formatBytes(app.vendorBootBudget.overflowBytes)} (${app.vendorBootBudget.overflowBytes} B)` : `余量 ${formatBytes(app.vendorBootBudget.remainingBytes)}`}</strong>
                  <span class="of-setting-sub md3-mono">估算 ${formatBytes(app.vendorBootBudget.estimatedBytes)} / 上限 ${app.vendorBootBudget.partitionLimitBytes > 0 ? formatBytes(app.vendorBootBudget.partitionLimitBytes) : '未知'} (${esc(app.vendorBootBudget.limitSource)})</span>
                </div>
                ${
                  app.vendorBootBudget.fragments?.length
                    ? `<div class="of-setting-sub md3-mono" style="margin-top:4px;">Ramdisk 分片：${app.vendorBootBudget.fragments.map((fr) => `${esc(fr.name)}[${esc(fr.typeName)}]=${formatBytes(fr.size)}`).join(' · ')}</div>`
                    : ''
                }
              </div>`
            : ''
        }
        ${
          app.bootModulesReport && app.bootModulesReport.workDir === selectedVendor.workDir
            ? `<div style="margin-bottom:8px; padding:8px 10px; border-radius:8px; background:var(--md-sys-color-surface-container-low); border:1px solid var(--of-border-subtle);">
                <div style="display:flex; justify-content:space-between; align-items:center; gap:8px;">
                  <strong>.ko 内核驱动体检：${esc(app.bootModulesReport.summary)}</strong>
                  <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="boot-ko-clear">关闭</button>
                </div>
                ${
                  app.bootModulesReport.modules.length
                    ? `<div class="of-super-partitions" style="max-height:160px; margin-top:6px;">
                        <table class="of-table">
                          <thead><tr><th>模块</th><th>vermagic</th><th>状态</th></tr></thead>
                          <tbody>${app.bootModulesReport.modules
                            .slice(0, 40)
                            .map(
                              (m) =>
                                `<tr><td class="md3-mono" style="font-size:11.5px;" title="${esc(m.relPath)}">${esc(m.fileName || m.relPath.split('/').pop() || m.relPath)}</td><td class="md3-mono of-setting-sub" style="font-size:11px;">${esc(m.vermagic || '—')}</td><td>${m.vermagicMatches ? '<span class="of-risk-pill of-risk-low">匹配</span>' : `<span class="of-risk-pill of-risk-high">${esc(m.warning || '不匹配')}</span>`}</td></tr>`,
                            )
                            .join('')}</tbody>
                        </table>
                      </div>`
                    : ''
                }
              </div>`
            : ''
        }

        <div class="of-param-grid">
          <label class="of-param-field" style="grid-column: 1 / -1;">
            <strong>Vendor Cmdline 覆盖</strong>
            <input type="text" class="md3-input md3-mono" data-vboot-field="cmdline" placeholder="直接修改启动参数；删空或勾选下方清空选项即可清除原 cmdline" value="${esc(app.vendorBootCmdline)}" ${app.vendorBootClearCmdline ? 'disabled' : ''} />
          </label>
          <label class="of-param-field">
            <strong>Ramdisk 回压格式</strong>
            <select class="md3-input" data-vboot-field="ramdiskFormat">
              <option value="keep" ${app.vendorBootRamdiskFmt === 'keep' ? 'selected' : ''}>沿用原格式</option>
              <option value="lz4_legacy" ${app.vendorBootRamdiskFmt === 'lz4_legacy' ? 'selected' : ''}>lz4_legacy</option>
              <option value="lz4_frame" ${app.vendorBootRamdiskFmt === 'lz4_frame' ? 'selected' : ''}>lz4_frame</option>
              <option value="gzip" ${app.vendorBootRamdiskFmt === 'gzip' ? 'selected' : ''}>gzip</option>
              <option value="cpio_raw" ${app.vendorBootRamdiskFmt === 'cpio_raw' ? 'selected' : ''}>cpio_raw</option>
            </select>
          </label>
          <label class="of-param-field">
            <strong>分区上限覆盖（字节，0 = 自动读取）</strong>
            <input type="number" min="0" step="4096" class="md3-input md3-mono" data-vboot-field="maxPartitionBytes" value="${app.vendorBootMaxBytes}" />
          </label>
        </div>

        <label class="of-param-field" style="margin-top:6px;">
          <strong>bootconfig.txt 编辑（v4 启动配置，每行 key = value）</strong>
          <textarea class="md3-input md3-mono" rows="4" style="height:auto; padding:8px 10px;" data-vboot-field="bootconfig" placeholder="androidboot.hardware = qcom ...">${esc(app.vendorBootConfig)}</textarea>
        </label>

        <div class="of-super-controls" style="margin-top:10px;">
          <label style="display:flex; align-items:center; gap:6px; font-size:12.5px; cursor:pointer;">
            <input type="checkbox" data-vboot-field="clearCmdline" ${app.vendorBootClearCmdline ? 'checked' : ''} />
            <span>清空 Vendor Cmdline</span>
          </label>
          <label style="display:flex; align-items:center; gap:6px; font-size:12.5px; cursor:pointer;">
            <input type="checkbox" data-vboot-field="useBootconfig" ${app.vendorBootUseConfig ? 'checked' : ''} />
            <span>使用上方文本框覆盖 bootconfig.txt</span>
          </label>
          <label style="display:flex; align-items:center; gap:6px; font-size:12.5px; cursor:pointer;">
            <input type="checkbox" data-vboot-field="padToOriginal" ${app.vendorBootPadOriginal ? 'checked' : ''} />
            <span>补零对齐至原镜像大小</span>
          </label>
          <label style="display:flex; align-items:center; gap:6px; font-size:12.5px; cursor:pointer;">
            <input type="checkbox" data-vboot-field="blockOnOverflow" ${app.vendorBootBlockOnOverflow ? 'checked' : ''} />
            <span>超限禁止回打包</span>
          </label>
          <button type="button" class="md3-btn md3-btn-filled" data-action="vboot-repack" ${busy ? 'disabled' : ''}>回打包 Vendor_Boot (v3/v4)</button>
        </div>
      </div>
    `
        : ''
    }

    ${
      lastVendorRepack
        ? (() => {
            const outDir = lastVendorRepack.outputDir || lastVendorRepack.imagePath.replace(/[\\/][^\\/]+$/, '');
            return `
      <div class="md3-card-filled" style="padding:10px 14px; margin-top:10px;">
        <p style="margin:0 0 4px;">
          <strong>Vendor_Boot 回打包校验通过</strong> · Header v${lastVendorRepack.headerVersion} · ${formatBytes(lastVendorRepack.imageBytes)} · 分片 ${lastVendorRepack.fragmentCount}${lastVendorRepack.overflowBytes && lastVendorRepack.overflowBytes > 0 ? ` · <span style="color:var(--md-sys-color-error);">超出预算 ${formatBytes(lastVendorRepack.overflowBytes)}</span>` : ''}
        </p>
        ${
          lastVendorRepack.warnings?.length
            ? `<ul class="of-alert-error" style="margin:4px 0 6px; padding-left:18px; font-size:12px;">${lastVendorRepack.warnings.map((w) => `<li>${esc(w)}</li>`).join('')}</ul>`
            : ''
        }
        <p class="of-setting-sub md3-mono of-prop-path" style="margin:0 0 4px;">Cmdline：${lastVendorRepack.cmdline ? esc(lastVendorRepack.cmdline) : '（已清空）'}</p>
        <p class="of-setting-sub md3-mono of-prop-path" style="margin:0 0 6px;">${esc(lastVendorRepack.imagePath)} · SHA-256 ${esc(lastVendorRepack.imageSha256)}</p>
        <div class="of-super-controls">
          ${outDir ? `<button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-result-dir="${esc(outDir)}">打开成品目录</button>` : ''}
          <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-inspect-partition-avb="${esc(lastVendorRepack.imagePath)}">检查 AVB</button>
        </div>
      </div>`;
          })()
        : ''
    }
  `;

  const renderFstabTab = () => `
    <div style="display:flex; justify-content:space-between; align-items:center; flex-wrap:wrap; gap:8px; margin-bottom:10px;">
      <p class="of-setting-sub" style="margin:0;">去 AVB / 去加密 / erofs ↔ ext4（自动备份 .bak）</p>
    </div>

    <div class="of-super-controls" style="margin-bottom:10px;">
      ${
        fstabQuickDirs.length
          ? `
        <select class="md3-input" style="min-width:min(100%, 240px); max-width:100%;" data-fstab-dir-select>
          <option value="">快捷选择已解包 vendor_boot / 分区目录…</option>
          ${fstabQuickDirs.map((d) => `<option value="${esc(d.dir)}" ${app.fstabRootDir === d.dir ? 'selected' : ''}>${esc(d.label)}</option>`).join('')}
        </select>`
          : ''
      }
      <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="fstab-pick-dir">手动选目录</button>
      <button type="button" class="md3-btn md3-btn-filled md3-btn-sm" data-action="fstab-scan" ${app.fstabRootDir ? '' : 'disabled'}>扫描 fstab.*</button>
    </div>
    ${app.fstabRootDir ? `<p class="of-setting-sub of-prop-path" style="margin:0 0 10px;">扫描根目录：${esc(app.fstabRootDir)}</p>` : ''}

    ${
      fstabFiles.length
        ? `
      <div class="of-super-controls" style="margin-bottom:10px;">
        <span class="of-setting-sub">发现 ${fstabFiles.length} 个 fstab 文件：</span>
        ${fstabFiles
          .map(
            (f) => `
          <button type="button" class="md3-btn ${selectedFstab?.relPath === f.relPath ? 'md3-btn-filled' : 'md3-btn-tonal'} md3-btn-sm md3-mono" data-fstab-select="${esc(f.relPath)}">
            ${esc(f.relPath)} (AVB:${f.avbCount} · 加密:${f.encryptionCount})
          </button>
        `,
          )
          .join('')}
      </div>

      ${
        selectedFstab
          ? `
        <div class="of-bento-split of-bento-split-65">
          <div>
            <div class="of-super-partitions" style="margin:0; max-height:420px;">
              <table class="of-table">
                <thead><tr><th>行</th><th>挂载点</th><th>文件系统</th><th>标记</th><th>fs_mgr 标志</th></tr></thead>
                <tbody>
                  ${selectedFstab.entries
                    .map(
                      (e) => `
                    <tr>
                      <td class="md3-mono">${e.line}</td>
                      <td class="md3-mono"><strong>${esc(e.mountPoint)}</strong><div class="of-setting-sub of-prop-path" style="font-size:10.5px;">${esc(e.src)}</div></td>
                      <td class="md3-mono"><span class="of-badge ${e.fsType === 'erofs' ? 'of-badge-scheme' : 'of-badge-global'}">${esc(e.fsType)}</span></td>
                      <td>
                        <div style="display:flex; gap:4px; flex-wrap:wrap;">
                          ${e.hasAvb ? '<span class="of-risk-pill of-risk-high">AVB</span>' : ''}
                          ${e.hasEncryption ? '<span class="of-risk-pill of-risk-unknown">加密</span>' : ''}
                          ${!e.hasAvb && !e.hasEncryption ? '<span class="of-setting-sub">—</span>' : ''}
                        </div>
                      </td>
                      <td class="md3-mono of-prop-path" style="font-size:11px;">${esc(e.fsMgrFlags)}</td>
                    </tr>
                  `,
                    )
                    .join('')}
                </tbody>
              </table>
            </div>
          </div>

          <div class="of-bento-sticky">
            <div class="md3-card-filled">
              <div style="font-weight:700; font-size:14px; margin-bottom:8px;">可视化修补选项</div>
              <div style="display:flex; flex-direction:column; gap:8px; margin-bottom:12px;">
                <label style="display:flex; align-items:flex-start; gap:7px; font-size:12.5px; cursor:pointer;">
                  <input type="checkbox" style="margin-top:2px;" data-fstab-opt="disableAvb" ${app.fstabDisableAVB ? 'checked' : ''} />
                  <span><strong>去除 AVB 校验标志</strong>（移除 <code>avb</code> / <code>avb_keys</code> / <code>verify</code>）</span>
                </label>
                <label style="display:flex; align-items:flex-start; gap:7px; font-size:12.5px; cursor:pointer;">
                  <input type="checkbox" style="margin-top:2px;" data-fstab-opt="disableEncryption" ${app.fstabDisableEnc ? 'checked' : ''} />
                  <span><strong>去除 Data 分区强制加密</strong>（移除 <code>fileencryption</code> / <code>forceencrypt</code> 等）</span>
                </label>
                <label class="of-param-field">
                  <strong>文件系统类型互转（Cross-FS）</strong>
                  <select class="md3-input" data-fstab-opt="convertFs">
                    <option value="none" ${app.fstabConvertFs === 'none' ? 'selected' : ''}>不更改文件系统类型</option>
                    <option value="erofs_to_ext4" ${app.fstabConvertFs === 'erofs_to_ext4' ? 'selected' : ''}>erofs → ext4（配合改包转可读写）</option>
                    <option value="ext4_to_erofs" ${app.fstabConvertFs === 'ext4_to_erofs' ? 'selected' : ''}>ext4 → erofs（配合高压缩只读）</option>
                  </select>
                </label>
                ${
                  app.fstabConvertFs === 'ext4_to_erofs'
                    ? `<label style="display:flex; align-items:flex-start; gap:7px; font-size:12.5px; cursor:pointer;">
                        <input type="checkbox" style="margin-top:2px;" data-fstab-opt="insertExt4Fallback" ${app.fstabInsertExt4Fallback ? 'checked' : ''} />
                        <span><strong>保留/插入 ext4 回退挂载行</strong>（跨 FS 兼容防卡第一屏）</span>
                      </label>`
                    : ''
                }
                <label class="of-param-field">
                  <strong>限定挂载点（可选，逗号分隔）</strong>
                  <input type="text" class="md3-input md3-mono" data-fstab-opt="mountPoints" placeholder="留空表示全部（如 /system, /product, /vendor）" value="${esc(app.fstabTargetMounts)}" />
                </label>
              </div>
              <div style="display:flex; flex-direction:column; gap:6px;">
                <button type="button" class="md3-btn md3-btn-filled" style="width:100%;" data-action="fstab-apply"
                  ${app.fstabDisableAVB || app.fstabDisableEnc || app.fstabConvertFs !== 'none' ? '' : 'disabled'}>应用修补并生成 Diff</button>
                <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" style="width:100%;" data-action="fstab-validate-consistency">校验 fstab 与已解包分区类型一致</button>
              </div>
            </div>
            ${
              app.fstabConsistencyReport
                ? `<div class="md3-card-filled" style="margin-top:8px; font-size:12px;">
                    <div style="font-weight:700;">类型一致性校验（已核对 ${app.fstabConsistencyReport.checked} 个分区）：${app.fstabConsistencyReport.consistent ? '全部一致' : `发现 ${app.fstabConsistencyReport.issues.length} 处不一致`}</div>
                    ${
                      app.fstabConsistencyReport.issues.length
                        ? `<ul style="margin:4px 0 0; padding-left:16px;">${app.fstabConsistencyReport.issues.map((is) => `<li><code>${esc(is.mountPoint)}</code> (L${is.line})：fstab=<code>${esc(is.fstabType)}</code> ≠ 实际=<code>${esc(is.actualType)}</code></li>`).join('')}</ul>`
                        : app.fstabConsistencyReport.checked === 0
                          ? '<div class="of-setting-sub" style="margin-top:3px; color:var(--md-sys-color-error);">未匹配到任何已解包分区（请先解包对应分区镜像后再核对）。</div>'
                          : '<div class="of-setting-sub" style="margin-top:3px;">已校验所有匹配的已解包分区在 fstab 中存在对应 fs_type 挂载行。</div>'
                    }
                  </div>`
                : ''
            }

            ${
              app.fstabLastPatch
                ? `
              <div class="md3-card-filled">
                <div style="font-weight:700; font-size:13px;">修补完成 · 改动 ${app.fstabLastPatch.changedLines} 行</div>
                <div class="of-setting-sub of-prop-path" style="margin-top:4px; font-size:11px;">备份文件：${esc(app.fstabLastPatch.backupPath)}</div>
                ${
                  app.fstabLastPatch.diffPreview?.length
                    ? `
                  <pre class="of-diff-box">${app.fstabLastPatch.diffPreview
                    .map((line) => {
                      const cls = line.startsWith('+')
                        ? 'of-diff-line-add'
                        : line.startsWith('-')
                          ? 'of-diff-line-del'
                          : '';
                      return `<span class="${cls}">${esc(line)}</span>`;
                    })
                    .join('')}</pre>
                `
                    : '<p class="of-setting-sub" style="margin-top:6px;">无符合条件的修改行。</p>'
                }
              </div>
            `
                : ''
            }
          </div>
        </div>
      `
          : ''
      }
    `
        : `<div class="md3-card-filled" style="text-align:center; padding:18px;"><p class="of-setting-sub" style="margin:0;">请选择包含 <code>fstab.*</code> 的解包目录（如 <code>vendor_boot</code> 或 <code>vendor</code>）并点击「扫描 fstab.*」。</p></div>`
    }
  `;

  return `
    <div class="md3-card" id="mod-boot-studio">
      <div class="md3-card-header">
        <div>
          <h2 class="md3-card-title">Boot / Vendor_Boot 与 fstab</h2>
          <p class="md3-card-desc">boot / init_boot / vendor_boot (v3/v4) / fstab</p>
        </div>
        <div class="of-seg-tabs" role="tablist" aria-label="Boot 工作台子功能">
          <button type="button" role="tab" aria-selected="${subTab === 'boot'}" class="of-seg-tab ${subTab === 'boot' ? 'active' : ''}" data-boot-subtab="boot">Boot / Init_boot</button>
          <button type="button" role="tab" aria-selected="${subTab === 'vendor_boot'}" class="of-seg-tab ${subTab === 'vendor_boot' ? 'active' : ''}" data-boot-subtab="vendor_boot">Vendor_Boot (v3/v4)</button>
          <button type="button" role="tab" aria-selected="${subTab === 'fstab'}" class="of-seg-tab ${subTab === 'fstab' ? 'active' : ''}" data-boot-subtab="fstab">fstab 可视化修补</button>
        </div>
      </div>

      ${subTab === 'vendor_boot' ? renderVendorBootTab() : subTab === 'fstab' ? renderFstabTab() : renderBootTab()}
    </div>`;
}

export function bindPartitionsStudioEvents(app: OmniForgeApp, root: HTMLElement): void {
  root.querySelector('[data-action="studio-quick-inspect"]')?.addEventListener('click', async () => {
    const picked = await Backend.pickImageToolFile(false);
    if (picked.error) return app.showError(picked.error);
    if (!picked.data) return;
    const res = await Backend.inspectPartitionImageQuick(picked.data);
    if (!res.ok || !res.data) {
      if (res.error) app.showError(res.error);
      return;
    }
    app.studioQuickInspect = res.data;
    app.sharedBlocksRepairResult = null;
    app.render();
  });

  root.querySelector('[data-action="studio-clear-inspect"]')?.addEventListener('click', () => {
    app.studioQuickInspect = null;
    app.sharedBlocksRepairResult = null;
    app.render();
  });

  root.querySelectorAll<HTMLButtonElement>('[data-studio-unshare-blocks]').forEach((btn) => {
    btn.addEventListener('click', async () => {
      const src = btn.dataset.studioUnshareBlocks!;
      if (!src || app.sharedBlocksRepairBusy) return;
      const ts = new Date().toISOString().replace(/[-:T]/g, '').slice(0, 14);
      const baseName = (src.split(/[\\/]/).pop() || 'partition.img').replace(/\.img$/i, '');
      const outDir = (app.unpackOutputRoot || '').trim().replace(/[\\/]+$/, '');
      const outPath = outDir
        ? `${outDir}/${baseName}.unshared-${ts}.img`
        : `${src.replace(/\.img$/i, '')}.unshared-${ts}.img`;
      app.sharedBlocksRepairBusy = true;
      app.render();
      try {
        const res = await Backend.unshareExt4SharedBlocks(src, outPath);
        if (!res.ok) {
          if (res.error) app.showError(res.error);
          return;
        }
        app.sharedBlocksRepairResult = res.data;
        app.showNotice(`shared_blocks 已解除并验证文件清单一致：${res.data.outputImage}`);
      } finally {
        app.sharedBlocksRepairBusy = false;
        app.render();
      }
    });
  });

  root.querySelector('[data-action="studio-probe-erofs-algos"]')?.addEventListener('click', async () => {
    const bootDir =
      app.selectedVendorBootWorkDir ||
      app.selectedBootWorkDir ||
      app.vendorBootWorkDirs?.[0]?.workDir ||
      app.bootWorkDirs?.[0]?.workDir ||
      '';
    const res = await Backend.detectErofsCompressionSupport(bootDir, app.erofsCompressor || '');
    if (!res.ok) {
      if (res.error) app.showError(res.error);
      return;
    }
    app.erofsAlgoReport = res.data;
    app.showNotice(`已探测 ${res.data.options.length} 种 EROFS 压缩算法（推荐 ${res.data.recommended}）`);
    app.render();
  });

  // F2FS Read-Only Inspect & Extract
  root.querySelector('[data-action="studio-f2fs-pick"]')?.addEventListener('click', async () => {
    const picked = await Backend.pickImageToolFile(false);
    if (picked.error) return app.showError(picked.error);
    if (!picked.data) return;
    const res = await Backend.inspectF2FSImage(picked.data);
    if (!res.ok || !res.data) {
      if (res.error) app.showError(res.error);
      return;
    }
    app.f2fsInspect = res.data;
    app.render();
  });

  root.querySelector('[data-action="studio-f2fs-extract"]')?.addEventListener('click', async () => {
    if (!app.f2fsInspect?.sourcePath) return;
    const res = await Backend.extractF2FSImage(app.f2fsInspect.sourcePath, app.unpackOutputRoot);
    if (res.error) app.showError(res.error);
    else app.showNotice('已提交 F2FS 只读提取任务。');
  });

  root.querySelector('[data-action="studio-f2fs-clear"]')?.addEventListener('click', () => {
    app.f2fsInspect = null;
    app.render();
  });

  root.querySelector('[data-action="studio-unpack-multi"]')?.addEventListener('click', async () => {
    const picked = await Backend.pickImageFilesMulti();
    if (picked.error) return app.showError(picked.error);
    const files = picked.data ?? [];
    if (!files.length) return;
    const res = await Backend.smartUnpackImages(files, true, app.unpackOutputRoot);
    if (res.error) app.showError(res.error);
    else app.showNotice(`已提交智能路由解包任务（${files.length} 个镜像，自动识别分区 / super / boot / vendor_boot）`);
  });

  root.querySelectorAll<HTMLButtonElement>('[data-studio-smart-unpack]').forEach((btn) => {
    btn.addEventListener('click', async () => {
      const src = btn.dataset.studioSmartUnpack!;
      const res = await Backend.smartUnpackImages([src], true, app.unpackOutputRoot);
      if (res.error) app.showError(res.error);
      else app.showNotice(`已提交智能解包任务：${src.split(/[\\/]/).pop()}`);
    });
  });

  root.querySelectorAll<HTMLButtonElement>('[data-studio-unpack-path]').forEach((btn) => {
    btn.addEventListener('click', async () => {
      const src = btn.dataset.studioUnpackPath!;
      const res = await Backend.unpackPartition(src, app.unpackOutputRoot);
      if (res.error) app.showError(res.error);
      else app.showNotice('已提交解包任务，完成后将自动出现在下方已解包分区列表中。');
    });
  });

  root.querySelector('[data-action="studio-refresh-wt"]')?.addEventListener('click', () => {
    void app.reloadPartitionWorkTrees(true);
  });

  root.querySelector('[data-action="studio-pick-wt"]')?.addEventListener('click', async () => {
    const picked = await Backend.pickDirectoryDialog(
      '选择已解包工程 work 下的分区目录',
      app.state?.settings.paths.projectsDir ?? '',
    );
    if (picked.error) return app.showError(picked.error);
    if (!picked.data) return;
    const dir = picked.data;
    app.studioWorkTree = dir;
    app.repackOutName = '';
    app.studioManualFilesystem = '';
    app.studioManualPartition = '';
    const sel = resolveSelectedWorkTree(app);
    app.studioWorkTreeManual = !sel;
    app.render();
  });

  const resetRepackPreset = () => {
    app.repackOutName = '';
    app.repackTargetFS = 'keep';
    app.repackSparseMode = 'keep';
    app.erofsCompressor = '';
    app.erofsPCluster = 0;
    app.ext4SizeMode = 'keep';
  };

  root.querySelector<HTMLSelectElement>('[data-repack-wt-switch]')?.addEventListener('change', (ev) => {
    const wt = (ev.currentTarget as HTMLSelectElement).value;
    if (!wt) return;
    app.studioWorkTree = wt;
    app.studioWorkTreeManual = false;
    app.studioManualFilesystem = '';
    app.studioManualPartition = '';
    resetRepackPreset();
    app.render();
  });

  root.querySelectorAll<HTMLButtonElement>('[data-studio-select-wt]').forEach((btn) => {
    btn.addEventListener('click', () => {
      const wt = btn.dataset.studioSelectWt!;
      app.studioWorkTree = wt;
      app.studioWorkTreeManual = false;
      app.studioManualFilesystem = '';
      app.studioManualPartition = '';
      resetRepackPreset();
      app.render();
    });
  });

  root.querySelectorAll<HTMLButtonElement>('[data-studio-jump-repack]').forEach((btn) => {
    btn.addEventListener('click', () => {
      const wt = btn.dataset.studioJumpRepack!;
      app.studioWorkTree = wt;
      app.studioWorkTreeManual = false;
      app.studioManualFilesystem = '';
      app.studioManualPartition = '';
      resetRepackPreset();
      app.projectTab = 'partitions';
      app.activeToolByTab.partitions = 'mod-repack';
      app.highlightedAnchor = 'mod-repack';
      app.render();
    });
  });

  root.querySelectorAll<HTMLButtonElement>('[data-studio-jump-edit]').forEach((btn) => {
    btn.addEventListener('click', () => {
      const target = btn.dataset.studioJumpEdit!;
      const wt = btn.dataset.wt!;
      if (app.studioWorkTree !== wt) {
        app.studioWorkTree = wt;
        app.studioWorkTreeManual = false;
        app.studioManualFilesystem = '';
        app.studioManualPartition = '';
        app.repackOutName = '';
      }
      if (target === 'prop') app.propForceSwitch = true;
      if (target === 'debloat' && app.debloatWorkTree !== wt) {
        app.debloatWorkTree = wt;
        app.debloatScanId = '';
        app.debloatSelected.clear();
        app.debloatRemoveConfirmed = false;
        app.debloatLastChecklist = null;
      }
      if (target === 'semantic' && app.semanticWorkTree !== wt) {
        app.semanticWorkTree = wt;
        app.semanticScan = null;
        app.semanticOdexSelected.clear();
      }
      app.projectTab = 'edit';
      const anchorMap: Record<string, string> = { prop: 'mod-prop', debloat: 'mod-debloat', semantic: 'mod-semantic' };
      app.highlightedAnchor = anchorMap[target] || '';
      app.render();
      if (app.highlightedAnchor) {
        requestAnimationFrame(() => {
          document.getElementById(app.highlightedAnchor)?.scrollIntoView({ behavior: 'smooth', block: 'start' });
        });
      }
    });
  });

  root.querySelectorAll<HTMLInputElement | HTMLSelectElement>('[data-repack-field]').forEach((el) => {
    const handler = () => {
      const f = el.dataset.repackField!;
      if (f === 'targetFS') {
        app.repackTargetFS = el.value as 'keep' | 'ext4' | 'erofs';
        app.render();
      } else if (f === 'sparseMode') {
        app.repackSparseMode = el.value as 'keep' | 'raw' | 'sparse';
      } else if (f === 'ext4SizeMode') {
        app.ext4SizeMode = el.value as 'keep' | 'auto' | 'custom';
        app.render();
      } else if (f === 'ext4AutoMarginMiB') {
        app.ext4AutoMarginMiB = Math.max(4, Number(el.value) || 32);
      } else if (f === 'ext4CustomSizeMiB') {
        app.ext4CustomSizeMiB = Math.max(8, Number(el.value) || 512);
      } else if (f === 'erofsCompressor') {
        app.erofsCompressor = el.value;
        app.render();
      } else if (f === 'erofsPCluster') {
        app.erofsPCluster = Number(el.value) || 0;
        app.render();
      } else if (f === 'outName') {
        app.repackOutName = el.value;
      }
    };
    el.addEventListener(el.tagName === 'SELECT' ? 'change' : 'input', handler);
  });

  root.querySelectorAll<HTMLButtonElement>('[data-repack-preset]').forEach((btn) => {
    btn.addEventListener('click', () => {
      const preset = btn.dataset.repackPreset;
      if (preset === 'erofs_lz4hc4') {
        app.repackTargetFS = 'erofs';
        app.erofsCompressor = 'lz4hc,4';
        app.erofsPCluster = 4096;
        app.showNotice(
          '已套用预设：EROFS lz4hc,4（4096 B pcluster，高兼容省空间）。若原分区为 ext4 请同步修改 fstab！',
        );
      } else if (preset === 'ext4_compat') {
        app.repackTargetFS = 'ext4';
        app.ext4SizeMode = 'auto';
        app.ext4AutoMarginMiB = 64;
        app.showNotice('已套用预设：ext4 自动扩容（+64 MiB 余量）。若原分区为 EROFS 请同步修改 fstab！');
      } else if (preset === 'keep_orig') {
        app.repackTargetFS = 'keep';
        app.repackSparseMode = 'keep';
        app.erofsCompressor = '';
        app.erofsPCluster = 0;
        app.ext4SizeMode = 'keep';
        app.showNotice('已恢复沿用原分区文件系统与压缩参数。');
      }
      app.render();
    });
  });

  root.querySelector('[data-action="studio-jump-fstab"]')?.addEventListener('click', () => {
    app.bootStudioSubTab = 'fstab';
    app.projectTab = 'partitions';
    app.highlightedAnchor = 'mod-boot-studio';
    app.render();
  });

  root.querySelector('[data-action="studio-repack-run"]')?.addEventListener('click', async () => {
    const sel = resolveSelectedWorkTree(app);
    const workTree = app.studioWorkTree || sel?.workTree || '';
    if (!workTree) return;
    const fs = sel?.filesystem || (app.studioWorkTree ? app.studioManualFilesystem : '') || '';
    const part = sel?.partition || (app.studioWorkTree ? app.studioManualPartition : '') || '';
    const outName = app.repackOutName.trim() || (part ? `${part}.img` : 'partition.img');
    const targetFSChoice = app.repackTargetFS || 'keep';
    const ext4Req = {
      workTree,
      outputSparseMode: app.repackSparseMode,
      sizeMode: app.ext4SizeMode,
      autoMarginMiB: app.ext4AutoMarginMiB,
      customSizeMiB: app.ext4CustomSizeMiB,
      outputFileName: outName,
    };
    const erofsReq = {
      workTree,
      outputSparseMode: app.repackSparseMode,
      compressor: app.erofsCompressor,
      pclusterBytes: app.erofsPCluster,
      outputFileName: outName,
    };

    if (targetFSChoice !== 'keep' && (!fs || targetFSChoice !== fs)) {
      const res = await Backend.convertPartitionFilesystem(workTree, targetFSChoice, ext4Req, erofsReq);
      if (res.error) app.showError(res.error);
      else
        app.showNotice(`已提交跨文件系统转换任务（${(fs || 'AUTO').toUpperCase()} → ${targetFSChoice.toUpperCase()}）`);
      return;
    }

    const effectiveFs = targetFSChoice === 'keep' ? fs : targetFSChoice;
    if (effectiveFs === 'erofs') {
      const res = await Backend.repackErofsWithOptions(erofsReq);
      if (res.error) app.showError(res.error);
    } else if (effectiveFs === 'ext4') {
      const res = await Backend.repackExt4WithOptions(ext4Req);
      if (res.error) app.showError(res.error);
    } else {
      app.showError({
        code: 'OF-1005',
        userMessage:
          '未能识别当前目录的文件系统类型，请在上方「目标文件系统」中选择 ext4 或 EROFS，或确认所选目录包含有效的解包上下文。',
      });
    }
  });

  // Super Studio events (multi-extract + multi-replace + sparse/resize options)
  root.querySelectorAll<HTMLInputElement>('[data-super-mark]').forEach((cb) => {
    cb.addEventListener('change', () => {
      const name = cb.dataset.superMark!;
      if (cb.checked) app.superSelectedExtract.add(name);
      else app.superSelectedExtract.delete(name);
      app.render();
    });
  });

  root.querySelector('[data-action="super-select-all"]')?.addEventListener('click', () => {
    const preview = app.state?.tasks.find((t) => t.id === app.superPreviewId)?.resultData as SuperLayout | undefined;
    if (!preview) return;
    for (const p of preview.partitions) {
      if (!p.unavailable && p.sizeBytes > 0) app.superSelectedExtract.add(p.name);
    }
    app.render();
  });

  root.querySelector('[data-action="super-select-none"]')?.addEventListener('click', () => {
    app.superSelectedExtract.clear();
    app.render();
  });

  root.querySelector('[data-action="super-extract-batch"]')?.addEventListener('click', async () => {
    if (!app.superPreviewId || !app.superSelectedExtract.size) return;
    const res = await Backend.extractSuperPartitionsBatch(
      app.superPreviewId,
      [...app.superSelectedExtract],
      app.unpackOutputRoot,
    );
    if (res.error) app.showError(res.error);
  });

  root.querySelectorAll<HTMLButtonElement>('[data-super-queue-pick]').forEach((btn) => {
    btn.addEventListener('click', async () => {
      const part = btn.dataset.superQueuePick!;
      const picked = await Backend.pickImageToolFile(false);
      if (picked.error) return app.showError(picked.error);
      if (!picked.data) return;
      app.superMultiReplacements.set(part, picked.data);
      app.render();
    });
  });

  root.querySelectorAll<HTMLButtonElement>('[data-super-queue-built]').forEach((btn) => {
    btn.addEventListener('click', () => {
      const part = btn.dataset.superQueueBuilt!;
      const path = btn.dataset.builtPath!;
      app.superMultiReplacements.set(part, path);
      app.render();
    });
  });

  root.querySelectorAll<HTMLButtonElement>('[data-super-queue-remove]').forEach((btn) => {
    btn.addEventListener('click', () => {
      app.superMultiReplacements.delete(btn.dataset.superQueueRemove!);
      app.render();
    });
  });

  root.querySelector('[data-action="super-clear-replacements"]')?.addEventListener('click', () => {
    app.superMultiReplacements.clear();
    app.render();
  });

  root.querySelectorAll<HTMLInputElement | HTMLSelectElement>('[data-super-opt]').forEach((el) => {
    el.addEventListener('change', () => {
      const k = el.dataset.superOpt!;
      if (k === 'sparseMode') app.superSparseMode = el.value as 'keep' | 'raw' | 'sparse';
      else if (k === 'allowResize') {
        app.superAllowResize = (el as HTMLInputElement).checked;
      }
    });
  });

  root.querySelector('[data-action="super-repack-studio"]')?.addEventListener('click', async () => {
    if (!app.superPreviewId) return;
    const repls = Array.from(app.superMultiReplacements, ([partition, path]) => ({ partition, path }));
    const res = await Backend.repackSuperWithOptions(
      app.superPreviewId,
      repls,
      app.superSparseMode,
      app.superAllowResize,
      app.unpackOutputRoot,
    );
    if (res.error) app.showError(res.error);
  });

  // Boot / Init_boot Studio events + v2.0.0 B1-B5 bindings
  root.querySelector('[data-action="studio-inspect-dtbo"]')?.addEventListener('click', async () => {
    const picked = await Backend.pickDTBOFile();
    if (picked.error) return app.showError(picked.error);
    if (!picked.data) return;
    const res = await Backend.inspectDTBOImage(picked.data);
    if (res.error) return app.showError(res.error);
    app.dtboInspect = res.data ?? null;
    app.render();
  });
  root.querySelector('[data-action="studio-clear-dtbo"]')?.addEventListener('click', () => {
    app.dtboInspect = null;
    app.render();
  });
  root.querySelectorAll<HTMLButtonElement>('[data-studio-ext-diff]').forEach((btn) => {
    btn.addEventListener('click', async () => {
      const wt = btn.dataset.studioExtDiff!;
      const res = await Backend.diffWorkTreeExternalChanges(wt);
      if (res.error) return app.showError(res.error);
      app.externalDiffReport = res.data ?? null;
      if (app.activeZone !== 'projects' && !(await app.switchZone('projects'))) return;
      app.projectTab = 'partitions';
      app.activeToolByTab.partitions = 'mod-unpack';
      if (res.data) app.showNotice(res.data.summary);
      app.render();
    });
  });
  root.querySelector('[data-action="studio-clear-ext-diff"]')?.addEventListener('click', () => {
    app.externalDiffReport = null;
    app.render();
  });
  root.querySelectorAll<HTMLButtonElement>('[data-sim-super-img]').forEach((btn) => {
    btn.addEventListener('click', async () => {
      const imgPath = btn.dataset.simSuperImg!;
      const partName = btn.dataset.simSuperPart || 'system';
      let superPath = app.superSource;
      if (!superPath) {
        const picked = await Backend.pickImageToolFile(false);
        if (picked.error) return app.showError(picked.error);
        if (!picked.data) return;
        superPath = picked.data;
      }
      const res = await Backend.simulateSuperFit(imgPath, partName, superPath);
      if (res.error) return app.showError(res.error);
      app.superFitResult = res.data ?? null;
      if (res.data) app.showNotice(res.data.summary);
      app.render();
    });
  });
  root.querySelector('[data-action="studio-clear-super-fit"]')?.addEventListener('click', () => {
    app.superFitResult = null;
    app.render();
  });
  root.querySelector('[data-action="studio-autofix-crossfs-fstab"]')?.addEventListener('click', async (ev) => {
    const btn = ev.currentTarget as HTMLButtonElement;
    const part = btn.dataset.crossfsPart || '';
    const targetFs = btn.dataset.crossfsTarget || 'ext4';
    await app.busyOps.run('studio:autofix-fstab', async () => {
      let dir = app.fstabRootDir || app.vendorBootWorkDirs?.[0]?.workDir || '';
      if (!dir) {
        const picked = await Backend.pickDirectoryDialog(
          '选择包含 fstab.* 的已解包 vendor_boot 或 vendor 目录',
          app.state?.settings.paths.projectsDir ?? '',
        );
        if (picked.error) return app.showError(picked.error);
        dir = picked.data || '';
      }
      if (!dir) return;
      const res = await Backend.autoFixCrossFSFstab(dir, part, targetFs, true);
      if (res.error) return app.showError(res.error);
      if (res.data) {
        app.fstabRootDir = dir;
        app.fstabLastPatch = null;
        const scanned = await Backend.scanFstabInDir(dir);
        if (scanned.ok && scanned.data) {
          app.fstabFiles = scanned.data;
          app.selectedFstabRelPath = scanned.data[0]?.relPath ?? '';
        }
        app.showNotice(res.data.summary);
        app.render();
      }
    });
  });
  root.querySelectorAll<HTMLButtonElement>('[data-inspect-boot-ko]').forEach((btn) => {
    btn.addEventListener('click', async () => {
      const dir = btn.dataset.inspectBootKo!;
      const banner = btn.dataset.inspectBootBanner || '';
      const res = await Backend.inspectBootModules(dir, banner);
      if (res.error) return app.showError(res.error);
      app.bootModulesReport = res.data ?? null;
      if (res.data) app.showNotice(res.data.summary);
      app.render();
    });
  });
  root.querySelector('[data-action="boot-ko-clear"]')?.addEventListener('click', () => {
    app.bootModulesReport = null;
    app.render();
  });

  root.querySelector('[data-action="boot-studio-refresh"]')?.addEventListener('click', () => {
    void app.reloadBootWorkDirs(true);
  });

  root.querySelector<HTMLSelectElement>('[data-boot-engine-select]')?.addEventListener('change', (ev) => {
    const val = (ev.currentTarget as HTMLSelectElement).value;
    app.bootEngine = val === 'magiskboot' ? 'magiskboot' : 'builtin';
    app.render();
  });

  root.querySelector('[data-action="boot-open-ext-tools-settings"]')?.addEventListener('click', () => {
    void app.switchZone('settings');
  });

  root.querySelector('[data-action="boot-studio-unpack"]')?.addEventListener('click', async () => {
    const picked = await Backend.pickBootImageFile();
    if (picked.error) return app.showError(picked.error);
    if (!picked.data) return;
    const res =
      app.bootEngine === 'magiskboot'
        ? await Backend.unpackBootImageWithEngine(picked.data, app.unpackOutputRoot, 'magiskboot')
        : await Backend.unpackBootImage(picked.data, app.unpackOutputRoot);
    if (res.error) app.showError(res.error);
  });

  root.querySelectorAll<HTMLButtonElement>('[data-boot-select]').forEach((btn) => {
    btn.addEventListener('click', () => {
      const dir = btn.dataset.bootSelect!;
      app.selectedBootWorkDir = dir;
      const item = app.bootWorkDirs.find((b) => b.workDir === dir);
      app.bootRepackCmdline = item?.meta.cmdline ?? '';
      app.bootRepackClearCmdline = false;
      app.bootRepackRamdiskFmt = 'keep';
      app.render();
    });
  });

  root.querySelectorAll<HTMLInputElement | HTMLSelectElement>('[data-boot-field]').forEach((el) => {
    const handler = () => {
      const f = el.dataset.bootField!;
      if (f === 'cmdline') app.bootRepackCmdline = el.value;
      else if (f === 'clearCmdline') {
        app.bootRepackClearCmdline = (el as HTMLInputElement).checked;
        app.render();
      } else if (f === 'ramdiskFormat') app.bootRepackRamdiskFmt = el.value;
      else if (f === 'padToOriginal') app.bootRepackPadOriginal = (el as HTMLInputElement).checked;
    };
    el.addEventListener(
      el.tagName === 'SELECT' || (el as HTMLInputElement).type === 'checkbox' ? 'change' : 'input',
      handler,
    );
  });

  root.querySelector('[data-action="boot-studio-repack"]')?.addEventListener('click', async () => {
    const sel = app.bootWorkDirs.find((b) => b.workDir === app.selectedBootWorkDir) ?? app.bootWorkDirs[0];
    const targetDir = sel?.workDir || app.selectedBootWorkDir;
    if (!targetDir) return;
    const origCmdline = sel?.meta.cmdline ?? '';
    const shouldClearCmdline = Boolean(
      app.bootRepackClearCmdline || (app.bootRepackCmdline.trim() === '' && Boolean(origCmdline.trim())),
    );
    const res = await Backend.repackBootImage({
      workDir: targetDir,
      engine: sel?.meta.engine || app.bootEngine,
      cmdlineOverride: shouldClearCmdline ? '' : app.bootRepackCmdline,
      clearCmdline: shouldClearCmdline,
      ramdiskFormat: app.bootRepackRamdiskFmt,
      padToOriginal: app.bootRepackPadOriginal,
    });
    if (res.error) app.showError(res.error);
  });

  // Boot Studio Sub-tab switching (Boot / Vendor_Boot / fstab)
  root.querySelectorAll<HTMLButtonElement>('[data-boot-subtab]').forEach((btn) => {
    btn.addEventListener('click', () => {
      const t = btn.dataset.bootSubtab;
      if (t === 'boot' || t === 'vendor_boot' || t === 'fstab') {
        app.bootStudioSubTab = t;
        app.render();
      }
    });
  });

  // Vendor_Boot (v3/v4) events
  root.querySelector('[data-action="vboot-refresh"]')?.addEventListener('click', () => {
    void app.reloadVendorBootWorkDirs?.(true);
  });
  root.querySelector('[data-action="vboot-inspect"]')?.addEventListener('click', async () => {
    const picked = await Backend.pickBootImageFile();
    if (picked.error) return app.showError(picked.error);
    if (!picked.data) return;
    const res = await Backend.inspectVendorBoot(picked.data);
    if (res.error) return app.showError(res.error);
    app.vendorBootInspect = res.data ?? null;
    app.render();
  });
  root.querySelector('[data-action="vboot-clear-inspect"]')?.addEventListener('click', () => {
    app.vendorBootInspect = null;
    app.render();
  });
  root.querySelector('[data-action="vboot-unpack"]')?.addEventListener('click', async () => {
    const picked = await Backend.pickBootImageFile();
    if (picked.error) return app.showError(picked.error);
    if (!picked.data) return;
    const res =
      app.bootEngine === 'magiskboot'
        ? await Backend.unpackVendorBootWithEngine(picked.data, app.unpackOutputRoot, 'magiskboot')
        : await Backend.unpackVendorBoot(picked.data, app.unpackOutputRoot);
    if (res.error) app.showError(res.error);
    else app.showNotice('已提交 vendor_boot 解包任务。');
  });
  root.querySelectorAll<HTMLButtonElement>('[data-vboot-unpack-path]').forEach((btn) => {
    btn.addEventListener('click', async () => {
      const path = btn.dataset.vbootUnpackPath!;
      const res =
        app.bootEngine === 'magiskboot'
          ? await Backend.unpackVendorBootWithEngine(path, app.unpackOutputRoot, 'magiskboot')
          : await Backend.unpackVendorBoot(path, app.unpackOutputRoot);
      if (res.error) app.showError(res.error);
      else app.showNotice('已提交 vendor_boot 解包任务。');
    });
  });
  root.querySelectorAll<HTMLButtonElement>('[data-vboot-select]').forEach((btn) => {
    btn.addEventListener('click', () => {
      const dir = btn.dataset.vbootSelect!;
      app.selectedVendorBootWorkDir = dir;
      app.syncVendorBootWorkDirDraft(dir);
      app.render();
    });
  });
  root.querySelectorAll<HTMLButtonElement>('[data-vboot-to-fstab]').forEach((btn) => {
    btn.addEventListener('click', async () => {
      const dir = btn.dataset.vbootToFstab!;
      app.fstabRootDir = dir;
      app.fstabLastPatch = null;
      app.bootStudioSubTab = 'fstab';
      const res = await Backend.scanFstabInDir(dir);
      if (res.error) app.showError(res.error);
      else {
        app.fstabFiles = res.data ?? [];
        app.selectedFstabRelPath = app.fstabFiles[0]?.relPath ?? '';
      }
      app.render();
    });
  });
  root
    .querySelectorAll<HTMLInputElement | HTMLSelectElement | HTMLTextAreaElement>('[data-vboot-field]')
    .forEach((el) => {
      const handler = () => {
        const f = el.dataset.vbootField!;
        if (f === 'cmdline') app.vendorBootCmdline = el.value;
        else if (f === 'clearCmdline') {
          app.vendorBootClearCmdline = (el as HTMLInputElement).checked;
          app.render();
        } else if (f === 'bootconfig') {
          app.vendorBootConfig = el.value;
          app.vendorBootUseConfig = true;
          const useChk = root.querySelector<HTMLInputElement>('[data-vboot-field="useBootconfig"]');
          if (useChk) useChk.checked = true;
        } else if (f === 'ramdiskFormat') app.vendorBootRamdiskFmt = el.value;
        else if (f === 'useBootconfig') app.vendorBootUseConfig = (el as HTMLInputElement).checked;
        else if (f === 'padToOriginal') app.vendorBootPadOriginal = (el as HTMLInputElement).checked;
        else if (f === 'maxPartitionBytes') {
          app.vendorBootMaxBytes = Math.max(0, Number(el.value) || 0);
          const selDir = app.selectedVendorBootWorkDir || app.vendorBootWorkDirs?.[0]?.workDir || '';
          if (selDir) void app.refreshVendorBootBudget(selDir);
        } else if (f === 'blockOnOverflow') app.vendorBootBlockOnOverflow = (el as HTMLInputElement).checked;
      };
      const isChange = el.tagName === 'SELECT' || (el as HTMLInputElement).type === 'checkbox';
      el.addEventListener(isChange ? 'change' : 'input', handler);
    });
  root.querySelectorAll<HTMLButtonElement>('[data-vboot-check-budget]').forEach((btn) => {
    btn.addEventListener('click', async () => {
      const dir = btn.dataset.vbootCheckBudget!;
      const res = await Backend.inspectVendorBootBudget(dir, app.vendorBootMaxBytes || 0);
      if (!res.ok) {
        if (res.error) app.showError(res.error);
        return;
      }
      app.vendorBootBudget = res.data;
      app.render();
    });
  });
  root.querySelector('[data-action="vboot-repack"]')?.addEventListener('click', async () => {
    const vendorDirs = app.vendorBootWorkDirs ?? [];
    const sel = vendorDirs.find((v) => v.workDir === app.selectedVendorBootWorkDir) ?? vendorDirs[0];
    const targetDir = sel?.workDir || app.selectedVendorBootWorkDir;
    if (!targetDir) return;
    const origCmdline = sel?.cmdline ?? '';
    const shouldClearCmdline = Boolean(
      app.vendorBootClearCmdline || (app.vendorBootCmdline.trim() === '' && Boolean(origCmdline.trim())),
    );
    const res = await Backend.repackVendorBoot(
      targetDir,
      {
        engine: sel?.engine || app.bootEngine,
        cmdlineOverride: shouldClearCmdline ? '' : app.vendorBootCmdline,
        clearCmdline: shouldClearCmdline,
        bootconfigOverride: app.vendorBootConfig,
        useBootconfigOverride: app.vendorBootUseConfig,
        ramdiskFormat: app.vendorBootRamdiskFmt,
        padToOriginal: app.vendorBootPadOriginal,
        maxPartitionBytes: app.vendorBootMaxBytes || 0,
        blockOnOverflow: app.vendorBootBlockOnOverflow,
      },
      app.unpackOutputRoot,
    );
    if (res.error) app.showError(res.error);
    else app.showNotice('已提交 vendor_boot 回打包任务。');
  });

  // Visual fstab Patcher events
  root.querySelector<HTMLSelectElement>('[data-fstab-dir-select]')?.addEventListener('change', (ev) => {
    const dir = (ev.currentTarget as HTMLSelectElement).value;
    if (!dir) return;
    app.fstabRootDir = dir;
    app.fstabFiles = [];
    app.selectedFstabRelPath = '';
    app.fstabLastPatch = null;
    app.fstabConsistencyReport = null;
    app.render();
  });
  root.querySelector('[data-action="fstab-pick-dir"]')?.addEventListener('click', async () => {
    const picked = await Backend.pickDirectoryDialog(
      '选择包含 fstab.* 的解包目录',
      app.state?.settings.paths.projectsDir ?? '',
    );
    if (picked.error) return app.showError(picked.error);
    if (!picked.data) return;
    app.fstabRootDir = picked.data;
    app.fstabFiles = [];
    app.selectedFstabRelPath = '';
    app.fstabLastPatch = null;
    app.fstabConsistencyReport = null;
    app.render();
  });
  root.querySelector('[data-action="fstab-scan"]')?.addEventListener('click', async () => {
    if (!app.fstabRootDir) return;
    const res = await Backend.scanFstabInDir(app.fstabRootDir);
    if (res.error) return app.showError(res.error);
    app.fstabFiles = res.data ?? [];
    app.selectedFstabRelPath = app.fstabFiles[0]?.relPath ?? '';
    app.fstabLastPatch = null;
    app.fstabConsistencyReport = null;
    if (!app.fstabFiles.length) app.showNotice('该目录下未发现 fstab.* 文件。');
    app.render();
  });
  root.querySelectorAll<HTMLButtonElement>('[data-fstab-select]').forEach((btn) => {
    btn.addEventListener('click', () => {
      app.selectedFstabRelPath = btn.dataset.fstabSelect!;
      app.fstabLastPatch = null;
      app.fstabConsistencyReport = null;
      app.render();
    });
  });
  root.querySelectorAll<HTMLInputElement | HTMLSelectElement>('[data-fstab-opt]').forEach((el) => {
    const handler = () => {
      const k = el.dataset.fstabOpt!;
      if (k === 'disableAvb') {
        app.fstabDisableAVB = (el as HTMLInputElement).checked;
        app.render();
      } else if (k === 'disableEncryption') {
        app.fstabDisableEnc = (el as HTMLInputElement).checked;
        app.render();
      } else if (k === 'convertFs') {
        app.fstabConvertFs = el.value as 'none' | 'erofs_to_ext4' | 'ext4_to_erofs';
        app.render();
      } else if (k === 'insertExt4Fallback') {
        app.fstabInsertExt4Fallback = (el as HTMLInputElement).checked;
      } else if (k === 'mountPoints') {
        app.fstabTargetMounts = el.value;
      }
    };
    const isChange = el.tagName === 'SELECT' || (el as HTMLInputElement).type === 'checkbox';
    el.addEventListener(isChange ? 'change' : 'input', handler);
  });
  root.querySelector('[data-action="fstab-validate-consistency"]')?.addEventListener('click', async () => {
    const fstabFiles = app.fstabFiles ?? [];
    const sel = fstabFiles.find((f) => f.relPath === app.selectedFstabRelPath) ?? fstabFiles[0];
    if (!app.fstabRootDir || !sel) return;
    const actualMap: Record<string, string> = {};
    for (const wt of app.partitionWorkTrees ?? []) {
      if (wt.partition && wt.filesystem) {
        actualMap[wt.partition] = wt.filesystem;
      }
    }
    if (Object.keys(actualMap).length === 0) {
      app.showNotice('当前工程中尚无已解包分区工作树，无法比对 fstab 文件系统类型，请先解包至少一个分区镜像。');
      return;
    }
    const res = await Backend.validateFstabConsistency(app.fstabRootDir, sel.relPath, actualMap);
    if (!res.ok) {
      if (res.error) app.showError(res.error);
      return;
    }
    app.fstabConsistencyReport = res.data;
    app.render();
  });
  root.querySelector('[data-action="fstab-apply"]')?.addEventListener('click', async () => {
    const fstabFiles = app.fstabFiles ?? [];
    const sel = fstabFiles.find((f) => f.relPath === app.selectedFstabRelPath) ?? fstabFiles[0];
    if (!app.fstabRootDir || !sel) return;
    const convertFrom =
      app.fstabConvertFs === 'erofs_to_ext4' ? 'erofs' : app.fstabConvertFs === 'ext4_to_erofs' ? 'ext4' : '';
    const convertTo =
      app.fstabConvertFs === 'erofs_to_ext4' ? 'ext4' : app.fstabConvertFs === 'ext4_to_erofs' ? 'erofs' : '';
    const mounts = app.fstabTargetMounts
      .split(/[,，\s]+/)
      .map((s) => s.trim())
      .filter(Boolean);
    const res = await Backend.patchFstabInDir(app.fstabRootDir, sel.relPath, {
      disableAvb: app.fstabDisableAVB,
      disableEncryption: app.fstabDisableEnc,
      convertFsFrom: convertFrom || undefined,
      convertFsTo: convertTo || undefined,
      targetMountPoints: mounts.length ? mounts : undefined,
      insertExt4Fallback: app.fstabConvertFs === 'ext4_to_erofs' ? app.fstabInsertExt4Fallback : false,
    });
    if (res.error) return app.showError(res.error);
    if (res.data) {
      app.fstabLastPatch = res.data;
      app.fstabConsistencyReport = null;
      const rescanned = await Backend.scanFstabInDir(app.fstabRootDir);
      if (rescanned.ok && rescanned.data) app.fstabFiles = rescanned.data;
      if (res.data.changedLines > 0) {
        app.showNotice(`已完成 fstab 修补（修改 ${res.data.changedLines} 行，原文件已备份为 .bak）`);
      } else {
        app.showNotice('未检出需要修改的 fstab 挂载项（修改 0 行，原文件保持未改动）。');
      }
      app.render();
    }
  });
}
