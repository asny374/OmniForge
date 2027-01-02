import type {
  CloseRequestEvent,
  DiagnosticBundlePreview,
  PublicError,
  StagedUpdate,
  TaskSnapshot,
  UpdateCheckResult,
} from '../types/models';
import { esc, formatBytes, formatTaskProgressMeta, taskStatusLabel } from './format';

export function renderAlertsHtml(
  bannerError: PublicError | null,
  bannerNotice: string | null,
  startupNotice: string | null = null,
): string {
  let html = '';
  if (startupNotice) {
    html += `
      <div class="of-alert-info" role="status" style="display:flex;align-items:center;justify-content:space-between;gap:12px;">
        <div><strong>[启动状态提示]</strong> ${esc(startupNotice)}</div>
        <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-action="dismiss-startup-notice">知道了</button>
      </div>`;
  }
  if (bannerError) {
    const rulePart = bannerError.ruleId ? ` (${esc(bannerError.ruleId)})` : '';
    html += `
      <div class="of-alert-error" role="alert">
        <div><strong>[${esc(bannerError.code)}${rulePart}]</strong> ${esc(bannerError.userMessage)}</div>
        <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-action="dismiss-alert">关闭</button>
      </div>`;
  }
  if (bannerNotice) {
    html += `
      <div class="of-alert-info" style="display:flex;align-items:center;justify-content:space-between;gap:12px;">
        <span>${esc(bannerNotice)}</span>
        <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-action="dismiss-alert">知道了</button>
      </div>`;
  }
  return html;
}

export function buildFooterInnerHtml(tasks: TaskSnapshot[], appVersion: string, _goVersion?: string): string {
  const running = tasks.find((t) => t.status === 'running') ?? tasks.find((t) => t.status === 'queued');
  if (running) {
    return `
      <div style="display:flex; align-items:center; gap:12px; flex:1; min-width:0;">
        <span class="of-pulse-dot" aria-hidden="true"></span>
        <span class="of-badge of-badge-project">${esc(taskStatusLabel(running.status))}</span>
        <strong style="white-space:nowrap;">${esc(running.title)}</strong>
        <span style="color:var(--md-sys-color-on-surface-variant); overflow:hidden; text-overflow:ellipsis; white-space:nowrap;">
          ${esc(formatTaskProgressMeta(running))} (${running.percent.toFixed(0)}%)
        </span>
        <div class="md3-progress-track" style="max-width:180px;">
          <div class="md3-progress-fill" style="width:${running.percent.toFixed(0)}%;"></div>
        </div>
      </div>
      <button type="button" class="md3-btn md3-btn-danger md3-btn-sm" data-cancel-task="${esc(running.id)}">取消</button>
    `;
  }
  const latest = tasks[0];
  return `
    <div style="color:var(--md-sys-color-on-surface-variant);">
      后台队列空闲${
        latest
          ? ` · 最近任务：${esc(latest.title)}（${esc(taskStatusLabel(latest.status))}，${latest.elapsedMs} ms）`
          : ''
      }
    </div>
    <div class="md3-mono" style="color:var(--md-sys-color-on-surface-variant); font-size:11.5px;">
      OmniForge v${esc(appVersion)}
    </div>
  `;
}

export function renderResetDialogHtml(): string {
  return `
    <div class="md3-dialog-backdrop" role="dialog" aria-modal="true" aria-labelledby="reset-dlg-title">
      <div class="md3-dialog">
        <h3 id="reset-dlg-title">确认恢复默认设置？</h3>
        <p>此操作会将莫奈取色、深色模式、默认打包参数及目录配置全部重置为默认值并立即写入配置文件。已有日志与工程文件不受影响。</p>
        <div class="md3-dialog-actions">
          <button type="button" class="md3-btn md3-btn-outlined" data-action="cancel-reset">取消</button>
          <button type="button" class="md3-btn md3-btn-danger" data-action="confirm-reset">确认恢复默认</button>
        </div>
      </div>
    </div>`;
}

export function renderFactoryDialogHtml(factoryError: string, factoryResetting: boolean, confirmText = ''): string {
  const canSubmit = !factoryResetting && confirmText === '恢复出厂设置';
  return `
    <div class="md3-dialog-backdrop" role="dialog" aria-modal="true" aria-labelledby="factory-dlg-title">
      <form class="md3-dialog" data-action="factory-reset">
        <h3 id="factory-dlg-title">恢复出厂设置</h3>
        <p>将永久清空 OmniForge_Data 内除内置文件外的全部数据（包括所有工程与产物、历史运行日志、第三方方案、缓存与内部索引，以及登记在外部目录的工程），并将全局设置和内置方案恢复为随程序提供的默认版本。外部目录的源镜像及已安装的厂商插件会保留。</p>
        <p class="of-alert-error">本地 AVB 密钥库中的加密副本也会被永久删除，请确认已另存原始私钥。</p>
        ${factoryError ? `<p class="of-alert-error" role="alert">${esc(factoryError)}</p>` : ''}
        ${
          factoryResetting
            ? '<p role="status">正在清理工程和配置…</p>'
            : `
          <label for="factory-confirmation">输入「恢复出厂设置」以确认</label>
          <input id="factory-confirmation" name="confirmation" class="md3-input" autocomplete="off" value="${esc(confirmText)}" required />`
        }
        <div class="md3-dialog-actions">
          <button type="button" class="md3-btn md3-btn-outlined" data-action="cancel-factory-reset" ${factoryResetting ? 'disabled' : ''}>取消</button>
          <button type="submit" class="md3-btn md3-btn-danger" ${canSubmit ? '' : 'disabled'}>永久清理并重置</button>
        </div>
      </form>
    </div>`;
}

export function renderDiagnosticExportDialogHtml(preview: DiagnosticBundlePreview, exporting: boolean): string {
  const fileItems = preview.files.map((name) => `<li class="md3-mono">${esc(name)}</li>`).join('');
  const rh = preview.redactionHits;
  const hitSummary = rh
    ? `<p class="of-setting-sub md3-mono" style="margin:4px 0 8px;">脱敏预检命中：共 ${rh.total} 项（序列号 ${rh.serials} / IMEI ${rh.imeis} / IP ${rh.ips} / SSID ${rh.wifiSsids} / 邮箱 ${rh.emails} / 凭据 ${rh.credentials}）</p>`
    : '';
  return `
    <div class="md3-dialog-backdrop" role="dialog" aria-modal="true" aria-labelledby="diag-export-dlg-title">
      <div class="md3-dialog">
        <h3 id="diag-export-dlg-title">确认导出诊断包 (.zip)</h3>
        <p>${esc(preview.redactionNote)}</p>
        ${hitSummary}
        <p style="margin:6px 0 4px; font-weight:600;">将包含以下文件（日志 ${preview.entryCount} 条，任务 ${preview.taskCount} 项）：</p>
        <ul style="margin:0 0 12px; padding-left:18px; max-height:180px; overflow:auto;">${fileItems}</ul>
        <div class="md3-dialog-actions">
          <button type="button" class="md3-btn md3-btn-outlined" data-action="cancel-diag-export" ${exporting ? 'disabled' : ''}>取消</button>
          <button type="button" class="md3-btn md3-btn-filled" data-action="confirm-diag-export" ${exporting ? 'disabled' : ''}>${exporting ? '正在导出…' : '确认并选择保存位置'}</button>
        </div>
      </div>
    </div>`;
}

export function renderUpdateApplyDialogHtml(
  staged: StagedUpdate,
  installDir: string,
  dataRoot: string,
  applying: boolean,
): string {
  const shortSha =
    staged.actualSha256.length > 20
      ? `${staged.actualSha256.slice(0, 12)}…${staged.actualSha256.slice(-8)}`
      : staged.actualSha256;
  const pluginList =
    staged.pluginFiles && staged.pluginFiles.length > 0 ? staged.pluginFiles.join('、') : '无内置插件变更';
  return `
    <div class="md3-dialog-backdrop" role="dialog" aria-modal="true" aria-labelledby="update-apply-dlg-title">
      <div class="md3-dialog">
        <h3 id="update-apply-dlg-title">确认退出并原地更新到 ${esc(staged.tag || `v${staged.version}`)}？</h3>
        <p>更新包已通过 <code>${esc(staged.checksumSource || 'SHA256SUMS.txt')}</code> 完整性校验（<code>${esc(shortSha)}</code>），包含主程序 <code>OmniForge.exe</code> 与内置插件（${esc(pluginList)}）。</p>
        <p style="margin:6px 0;">
          <strong>替换范围：</strong>仅替换程序目录 <code>${esc(installDir || '当前目录')}</code> 中的 <code>OmniForge.exe</code> 与内置 <code>plugins/</code>，失败会自动回滚。
        </p>
        <p class="of-alert-info" style="margin:8px 0;">
          <strong>用户数据完全保留：</strong>数据目录 <code>${esc(dataRoot)}</code>（含全局设置、工程目录、AVB 密钥库、方案/配方、日志及用户自定义插件）和外部工程文件夹均不会被修改或删除。
        </p>
        <p style="font-size:12.5px; color:var(--md-sys-color-on-surface-variant);">点击确认后程序将自动退出、原地完成替换并重新启动新版本。</p>
        <div class="md3-dialog-actions">
          <button type="button" class="md3-btn md3-btn-outlined" data-action="cancel-update-apply" ${applying ? 'disabled' : ''}>暂不更新</button>
          <button type="button" class="md3-btn md3-btn-filled" data-action="confirm-update-apply" ${applying ? 'disabled' : ''}>${applying ? '正在启动更新…' : '立即退出并更新'}</button>
        </div>
      </div>
    </div>`;
}

export function renderCloseConfirmDialogHtml(req: CloseRequestEvent, rememberChoice: boolean): string {
  const isBusy = req.activeTasks > 0;
  const isBusyOnly = req.reason === 'busy_exit';
  const title = isBusy ? `当前有 ${req.activeTasks} 项后台任务正在运行` : '关闭窗口时要如何处理？';
  const titles = (req.activeTaskTitles ?? []).slice(0, 5);
  const moreCount = Math.max(0, (req.activeTaskTitles?.length ?? 0) - titles.length);

  return `
    <div class="md3-dialog-backdrop" role="dialog" aria-modal="true" aria-labelledby="close-confirm-dlg-title">
      <div class="md3-dialog">
        <h3 id="close-confirm-dlg-title">${esc(title)}</h3>
        ${
          isBusy
            ? `<p class="of-alert-error" style="margin:8px 0;">
                直接退出将立即中断正在执行的打包/解包/移植任务，可能导致输出文件不完整。建议选择<strong>最小化到系统托盘</strong>让任务在后台安全跑完（完成后会自动弹窗提醒）。
              </p>
              ${
                titles.length > 0
                  ? `<ul style="margin:6px 0 10px; padding-left:18px; font-size:12.5px; color:var(--md-sys-color-on-surface-variant);">
                      ${titles.map((t) => `<li>${esc(t)}</li>`).join('')}
                      ${moreCount > 0 ? `<li>…以及其余 ${moreCount} 项排队任务</li>` : ''}
                    </ul>`
                  : ''
              }`
            : `<p>您可以将 OmniForge 最小化到系统托盘继续保持后台就绪，或直接完全退出程序。</p>`
        }
        ${
          !isBusyOnly
            ? `<label style="display:flex; align-items:center; gap:8px; margin:10px 0 6px; font-size:13px; cursor:pointer; user-select:none;">
                <input type="checkbox" data-role="close-prompt-remember" ${rememberChoice ? 'checked' : ''} />
                <span>记住我的选择，下次点击关闭按钮不再询问（可在设置中随时修改）</span>
              </label>`
            : ''
        }
        <div class="md3-dialog-actions" style="flex-wrap:wrap;">
          <button type="button" class="md3-btn md3-btn-outlined" data-action="close-prompt-cancel">取消</button>
          <button type="button" class="md3-btn md3-btn-danger" data-action="close-prompt-exit">${isBusy ? '强制中断并退出' : '完全退出程序'}</button>
          <button type="button" class="md3-btn md3-btn-filled" data-action="close-prompt-hide">最小化到托盘后台运行</button>
        </div>
      </div>
    </div>`;
}

export function renderNewVersionDialogHtml(
  chk: UpdateCheckResult,
  staged: StagedUpdate | null,
  downloading: boolean,
): string {
  const publishedShort = chk.publishedAt ? chk.publishedAt.slice(0, 10) : '';
  const sizeLabel = chk.assetSizeBytes ? formatBytes(chk.assetSizeBytes) : '';
  const stagedMatches = Boolean(staged && staged.version === chk.latestVersion);
  const canInPlaceDownload = Boolean(chk.assetName && chk.assetDownloadUrl && chk.checksumsUrl);

  return `
    <div class="md3-dialog-backdrop" data-update-prompt-backdrop role="dialog" aria-modal="true" aria-labelledby="new-ver-dlg-title">
      <div class="md3-dialog" style="max-width:560px;">
        <div style="display:flex; align-items:flex-start; justify-content:space-between; gap:12px;">
          <div>
            <span class="of-badge of-badge-project">发现新版本 ${esc(chk.latestTag)}</span>
            <h3 id="new-ver-dlg-title" style="margin:6px 0 2px;">${esc(chk.releaseName || `OmniForge ${chk.latestTag}`)}</h3>
            <div class="of-setting-sub">
              当前版本 <code>v${esc(chk.currentVersion)}</code> → 最新版本 <code>${esc(chk.latestTag)}</code>
              ${publishedShort ? ` · 发布于 ${esc(publishedShort)}` : ''}
              ${sizeLabel ? ` · ${esc(sizeLabel)}` : ''}
            </div>
          </div>
          <button type="button" class="of-icon-btn" data-action="dismiss-update-prompt" aria-label="稍后再说" title="关闭 (Esc)">✕</button>
        </div>

        ${
          chk.releaseNotes
            ? `<pre class="md3-mono" style="margin:12px 0; padding:10px 12px; max-height:220px; overflow:auto; white-space:pre-wrap; word-break:break-word; border-radius:10px; background:var(--md-sys-color-surface-container-low); border:1px solid var(--md-sys-color-outline-variant); font-size:12px; line-height:1.55;">${esc(chk.releaseNotes)}</pre>`
            : `<p style="margin:10px 0;">新版本已发布到 GitHub Releases，支持一键下载校验并原地安全升级。</p>`
        }

        <div class="of-alert-info" style="margin:8px 0;">
          原地更新会校验 <code>SHA256SUMS.txt</code>，仅替换 <code>OmniForge.exe</code> 与内置插件，<strong>不会改动 <code>OmniForge_Data/</code> 与工程文件</strong>。
        </div>

        <div class="md3-dialog-actions" style="justify-content:space-between; flex-wrap:wrap; margin-top:12px;">
          <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="skip-update-version">跳过此版本</button>
          <div style="display:flex; gap:8px; flex-wrap:wrap;">
            <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="dismiss-update-prompt">稍后再说</button>
            ${
              chk.releaseUrl
                ? `<button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-action="open-release-url">查看 Release</button>`
                : ''
            }
            ${
              stagedMatches
                ? `<button type="button" class="md3-btn md3-btn-filled md3-btn-sm" data-action="prompt-apply-update">立即退出并安装 ${esc(chk.latestTag)}</button>`
                : canInPlaceDownload
                  ? `<button type="button" class="md3-btn md3-btn-filled md3-btn-sm" data-action="prompt-download-update" ${downloading ? 'disabled' : ''}>${downloading ? '正在下载校验…' : `立即下载并校验 ${esc(chk.latestTag)}`}</button>`
                  : ''
            }
          </div>
        </div>
      </div>
    </div>`;
}
