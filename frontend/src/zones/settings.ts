import { Backend } from '../bridge/backend';
import type { OmniForgeApp } from '../main';
import { DEFAULT_FALLBACK_SEED, markUserChosenTheme } from '../theme/monet';
import type { CloseAction, ThemeMode } from '../types/models';
import { SEED_PRESETS } from '../ui/catalog';
import { esc, formatBytes, pathRowHtml, sourceBadgeHtml, swatchRowHtml } from '../ui/format';

const GITHUB_RELEASES_URL = 'https://github.com/asny374/OmniForge/releases';

function renderUpdateStatusPanelHtml(app: OmniForgeApp): string {
  const st = app.state!;
  const dlTask = st.tasks.find((t) => t.kind === 'app_update' && (t.status === 'running' || t.status === 'queued'));
  const chk = app.updateCheck;
  const staged = app.stagedUpdate;

  if (app.updateChecking && !chk) {
    return `<div class="of-setting-sub" style="margin-top:12px;">正在连接 GitHub Releases 检查最新版本…</div>`;
  }
  if (!chk) {
    if (staged) {
      return `
        <div style="margin-top:12px; padding:12px 14px; border-radius:12px; border:1px solid var(--md-sys-color-outline-variant); background:var(--md-sys-color-surface-container-low);">
          <div style="display:flex; align-items:center; gap:8px; flex-wrap:wrap;">
            <span class="of-badge of-badge-project">已有待安装更新 ${esc(staged.tag)}</span>
            <span class="of-setting-sub">已完成 SHA-256 校验，可离线直接原地安装（保留 OmniForge_Data/）。</span>
          </div>
          <div style="margin-top:10px; display:flex; align-items:center; gap:8px; flex-wrap:wrap;">
            <button type="button" class="md3-btn md3-btn-filled md3-btn-sm" data-action="ask-apply-update">立即退出并安装 ${esc(staged.tag)}</button>
            <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="open-release-url">前往 GitHub Releases</button>
          </div>
        </div>
      `;
    }
    return `<div class="of-setting-sub" style="margin-top:12px;">点击上方「检查更新」可查询 GitHub Releases 最新版本。</div>`;
  }
  if (chk.skipped && chk.isDevBuild) {
    return `
      <div style="margin-top:12px; padding:12px 14px; border-radius:12px; border:1px solid var(--md-sys-color-outline-variant); background:var(--md-sys-color-surface-container-low);">
        <div style="display:flex; align-items:center; justify-content:space-between; gap:10px; flex-wrap:wrap;">
          <div style="display:flex; align-items:center; gap:8px; flex-wrap:wrap;">
            <span class="of-badge of-badge-scheme">开发构建</span>
            <span>当前为本地开发构建（<code>v${esc(chk.currentVersion)}</code>），已跳过自动更新检查。</span>
          </div>
          <span class="of-setting-sub">检查时间：${esc(chk.checkedAt)}</span>
        </div>
        <div style="margin-top:10px; display:flex; align-items:center; gap:8px; flex-wrap:wrap;">
          <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="open-release-url">前往 GitHub Releases</button>
        </div>
      </div>
    `;
  }

  const badgeHtml = chk.updateAvailable
    ? `<span class="of-badge of-badge-project">发现新版本 ${esc(chk.latestTag)}</span>`
    : chk.isDevBuild
      ? `<span class="of-badge of-badge-scheme">开发构建 · 最新正式版 ${esc(chk.latestTag)}</span>`
      : `<span class="of-badge of-badge-global">已是最新版本</span>`;

  const publishedShort = chk.publishedAt ? chk.publishedAt.slice(0, 10) : '';
  const sizeLabel = chk.assetSizeBytes ? formatBytes(chk.assetSizeBytes) : '';
  const stagedMatches = staged && staged.version === chk.latestVersion;
  const canInPlaceDownload = Boolean(chk.assetName && chk.assetDownloadUrl && chk.checksumsUrl);
  const shortSha =
    stagedMatches && staged.actualSha256.length > 20
      ? `${staged.actualSha256.slice(0, 12)}…${staged.actualSha256.slice(-8)}`
      : stagedMatches
        ? staged.actualSha256
        : '';

  return `
    <div style="margin-top:12px; padding:12px 14px; border-radius:12px; border:1px solid var(--md-sys-color-outline-variant); background:var(--md-sys-color-surface-container-low);">
      <div style="display:flex; align-items:center; justify-content:space-between; gap:10px; flex-wrap:wrap;">
        <div style="display:flex; align-items:center; gap:8px; flex-wrap:wrap;">
          ${badgeHtml}
          <strong>${esc(chk.releaseName || chk.latestTag)}</strong>
          ${publishedShort ? `<span class="of-setting-sub">发布于 ${esc(publishedShort)}</span>` : ''}
          ${chk.assetName ? `<span class="of-setting-sub md3-mono">${esc(chk.assetName)}${sizeLabel ? ` (${esc(sizeLabel)})` : ''}</span>` : ''}
        </div>
        <span class="of-setting-sub">上次检查：${esc(chk.checkedAt)}</span>
      </div>

      ${
        chk.releaseNotes
          ? `<pre class="md3-mono" style="margin:10px 0 0; padding:10px 12px; max-height:180px; overflow:auto; white-space:pre-wrap; word-break:break-word; border-radius:8px; background:var(--md-sys-color-surface-container); font-size:12px; line-height:1.5;">${esc(chk.releaseNotes)}</pre>`
          : ''
      }

      ${
        dlTask
          ? `<div data-role="update-download-progress" style="margin-top:10px; display:flex; align-items:center; gap:10px; flex-wrap:wrap;">
              <span class="of-pulse-dot" aria-hidden="true"></span>
              <span class="of-setting-sub" data-role="update-dl-stage">${esc(dlTask.stageText)} (${dlTask.percent.toFixed(0)}%)</span>
              <div class="md3-progress-track" style="max-width:220px;">
                <div class="md3-progress-fill" data-role="update-dl-bar" style="width:${dlTask.percent.toFixed(0)}%;"></div>
              </div>
            </div>`
          : ''
      }

      ${
        stagedMatches
          ? `<div class="of-alert-info" style="margin-top:10px;">
              已下载并通过 <code>${esc(staged.checksumSource || 'SHA256SUMS.txt')}</code> 校验（<code>${esc(shortSha)}</code> · ${staged.fileCount} 个程序文件）。更新时仅替换 <code>OmniForge.exe</code> 与内置 <code>plugins/</code>，<code>OmniForge_Data/</code> 与工程文件保持不变。
            </div>`
          : ''
      }

      <div style="margin-top:10px; display:flex; align-items:center; gap:8px; flex-wrap:wrap;">
        ${
          stagedMatches
            ? `<button type="button" class="md3-btn md3-btn-filled md3-btn-sm" data-action="ask-apply-update">立即退出并安装 ${esc(chk.latestTag)}</button>`
            : (chk.updateAvailable || chk.isDevBuild) && canInPlaceDownload
              ? `<button type="button" class="md3-btn md3-btn-filled md3-btn-sm" data-action="download-update" ${dlTask ? 'disabled' : ''}>${dlTask ? '正在下载校验…' : `下载并校验 ${esc(chk.latestTag)}`}</button>`
              : ''
        }
        ${
          chk.releaseUrl
            ? `<button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="open-release-url">前往 Release 页面</button>`
            : ''
        }
        ${
          (chk.updateAvailable || chk.isDevBuild) && !canInPlaceDownload
            ? `<span class="of-setting-sub">该版本缺少自动校验清单，请前往 Release 页面手动下载后覆盖程序文件。</span>`
            : ''
        }
      </div>
    </div>
  `;
}

export function renderSettingsZone(app: OmniForgeApp): string {
  const st = app.state!;
  const cfg = st.settings;
  const eff = st.effective;
  const monet = app.monet!;
  const behavior = cfg.behavior ?? {
    closeAction: 'minimize_to_tray' as CloseAction,
    confirmExitWhenBusy: true,
    notifyOnBackgroundTask: true,
    showMinimizeTip: true,
  };

  return `
    <!-- 1. MD3 Monet Dynamic Color & Dark Mode -->
    <div class="md3-card">
      <div class="md3-card-header">
        <h2 class="md3-card-title">外观与主题配色</h2>
        <div class="of-super-controls">
          <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-action="reset-orange-theme">默认暖橙深色</button>
          <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="refresh-systheme">重新读取系统色</button>
        </div>
      </div>

      <div class="of-setting-row">
        <div>
          <div class="of-setting-label">深色模式</div>
          <div class="of-setting-sub">系统状态：${
            st.systemTheme.themeAvailable ? (st.systemTheme.systemIsDark ? '深色' : '浅色') : '未读到'
          }</div>
        </div>
        <div class="md3-segmented" role="group" aria-label="深色模式选择">
          ${(
            [
              ['system', '跟随系统'],
              ['light', '浅色'],
              ['dark', '深色'],
            ] as Array<[ThemeMode, string]>
          )
            .map(
              ([val, label]) => `
            <button type="button" data-theme-mode="${val}" class="${cfg.appearance.themeMode === val ? 'selected' : ''}">
              ${label}
            </button>`,
            )
            .join('')}
        </div>
      </div>

      <div class="of-setting-row">
        <div>
          <div class="of-setting-label">莫奈种子色来源</div>
          <div class="of-setting-sub">
            Windows 系统强调色状态：${
              st.systemTheme.accentAvailable
                ? `<strong>${esc(st.systemTheme.accentHex)}</strong>（${esc(st.systemTheme.accentSource)}）`
                : '<strong>未读到</strong>（自动使用内置默认暖橙种子色 #E87A24）'
            }
          </div>
        </div>
        <div class="md3-segmented" role="group" aria-label="种子色来源">
          <button type="button" data-seed-src="system" class="${cfg.appearance.seedColorSource === 'system' ? 'selected' : ''}">Windows 系统色</button>
          <button type="button" data-seed-src="custom" class="${cfg.appearance.seedColorSource === 'custom' ? 'selected' : ''}">自定义种子色</button>
        </div>
      </div>

      <div class="of-setting-row">
        <div class="of-setting-label">自定义种子色</div>
        <div style="display:flex; align-items:center; gap:10px; flex-wrap:wrap;">
          ${SEED_PRESETS.map(
            (hex) => `
            <button
              type="button"
              class="of-seed-preset ${cfg.appearance.seedColorSource === 'custom' && cfg.appearance.customSeedHex.toUpperCase() === hex ? 'active' : ''}"
              style="background:${hex};"
              data-seed-preset="${hex}"
              title="应用种子色 ${hex}"
            ></button>`,
          ).join('')}
          <input type="color" value="${esc(cfg.appearance.customSeedHex)}" data-role="seed-picker" style="width:36px; height:32px; border:none; background:transparent; cursor:pointer;" title="自由拾取种子色" />
          <input type="text" class="md3-input md3-mono" value="${esc(cfg.appearance.customSeedHex)}" data-role="seed-hex-input" maxlength="7" style="width:98px;" />
        </div>
      </div>

      <div style="margin-top:14px; padding-top:12px; border-top:1px solid var(--md-sys-color-outline-variant);">
        <div class="of-setting-sub" style="margin-bottom:8px;">当前激活 HCT 色阶预览（种子色 ${esc(monet.seedHex)} · ${esc(monet.seedOriginLabel)}）</div>
        <div class="of-grid-2">
          <div class="of-swatch-group">
            ${swatchRowHtml('Primary', monet.previewSwatches.primary)}
            ${swatchRowHtml('Secondary', monet.previewSwatches.secondary)}
          </div>
          <div class="of-swatch-group">
            ${swatchRowHtml('Tertiary', monet.previewSwatches.tertiary)}
            ${swatchRowHtml('Neutral', monet.previewSwatches.neutral)}
          </div>
        </div>
      </div>
    </div>

    <!-- 2. Repack Default Parameters -->
    <div class="md3-card">
      <div class="md3-card-header">
        <h2 class="md3-card-title">打包默认参数</h2>
      </div>

      <div class="of-setting-row">
        <div>
          <div class="of-setting-label">
            <span>默认压缩等级 (0–9)</span>
            ${sourceBadgeHtml(eff.compressionLevel)}
          </div>
          <div class="of-setting-sub">全局 ${cfg.repackDefaults.compressionLevel} · 当前生效 ${eff.compressionLevel.value}</div>
        </div>
        <select class="md3-select" data-role="compression-level">
          ${[0, 1, 2, 3, 4, 5, 6, 7, 8, 9]
            .map(
              (lvl) =>
                `<option value="${lvl}" ${cfg.repackDefaults.compressionLevel === lvl ? 'selected' : ''}>等级 ${lvl}</option>`,
            )
            .join('')}
        </select>
      </div>

      <div class="of-setting-row">
        <div class="of-setting-label">
          <span>默认成品输出形式</span>
          ${sourceBadgeHtml(eff.outputFormat)}
        </div>
        <select class="md3-select" data-role="output-format">
          <option value="single_img" ${cfg.repackDefaults.outputFormat === 'single_img' ? 'selected' : ''}>单分区镜像 (img)</option>
          <option value="fastboot_tgz" ${cfg.repackDefaults.outputFormat === 'fastboot_tgz' ? 'selected' : ''}>整线刷包 (tgz / flash_all)</option>
          <option value="fastboot_script" ${cfg.repackDefaults.outputFormat === 'fastboot_script' ? 'selected' : ''}>Fastboot 脚本包</option>
        </select>
      </div>

      <div class="of-setting-row">
        <div class="of-setting-label">
          <span>打包后自动解回校验</span>
          ${sourceBadgeHtml(eff.verifyAfterRepack)}
        </div>
        <label class="md3-switch">
          <input type="checkbox" data-role="verify-repack" ${cfg.repackDefaults.verifyAfterRepack ? 'checked' : ''} />
          <span class="md3-switch-track"></span>
          <span class="md3-switch-thumb"></span>
        </label>
      </div>
    </div>

    <!-- 4. Application Runtime Logging & Directories -->
    <div class="md3-card">
      <div class="md3-card-header">
        <div>
          <h2 class="md3-card-title">运行日志与工作目录</h2>
          <p class="md3-card-desc">配置文件位于 <code>${esc(st.configPath)}</code>。</p>
        </div>
        <div style="display:flex; gap:8px; flex-wrap:wrap;">
          <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-action="goto-applogs">打开运行日志面板</button>
          <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="open-log-dir">打开日志目录</button>
        </div>
      </div>

      <div class="of-setting-row">
        <div class="of-setting-label">程序日志采集级别</div>
        <select class="md3-select" data-role="log-level">
          ${(['DEBUG', 'INFO', 'WARN', 'ERROR'] as const)
            .map((lvl) => `<option value="${lvl}" ${cfg.logging.level === lvl ? 'selected' : ''}>${lvl}</option>`)
            .join('')}
        </select>
      </div>

      <div class="of-setting-row">
        <div>
          <div class="of-setting-label">单日志文件滚动上限 (MB)</div>
          <div class="of-setting-sub">超限或跨天自动切分</div>
        </div>
        <select class="md3-select" data-role="log-maxsize">
          ${[5, 10, 20, 50, 100]
            .map((mb) => `<option value="${mb}" ${cfg.logging.maxSizeMB === mb ? 'selected' : ''}>${mb} MB</option>`)
            .join('')}
        </select>
      </div>

      ${pathRowHtml('程序日志保存目录', cfg.logging.logDir, 'logDir')}
      ${pathRowHtml('工程默认存放目录', cfg.paths.projectsDir, 'projectsDir')}
      ${pathRowHtml('内嵌工具仓运行解压目录', cfg.paths.toolsWorkDir, 'toolsWorkDir')}

      <div id="settings-external-tools" style="margin-top:14px; padding-top:12px; border-top:1px solid var(--md-sys-color-outline-variant);">
        <div style="display:flex; justify-content:space-between; align-items:center; flex-wrap:wrap; gap:8px; margin-bottom:8px;">
          <div>
            <div class="of-setting-label">外部工具链路径（magiskboot / aapt2 / apksigner / zipalign / secilc）</div>
            <div class="of-setting-sub">留空时按顺序自动查找：<code>${esc(cfg.paths.toolsWorkDir)}\\external\\</code> → 系统 PATH → Android SDK <code>build-tools</code>。找不到时会明确提示缺失项与放置位置。</div>
          </div>
          <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="refresh-external-tools">重新探测工具</button>
        </div>
        ${(
          [
            ['magiskboot', 'magiskboot', cfg.paths.magiskbootPath || ''],
            ['aapt2', 'aapt2', cfg.paths.aapt2Path || ''],
            ['apksigner', 'apksigner', cfg.paths.apksignerPath || ''],
            ['zipalign', 'zipalign', cfg.paths.zipalignPath || ''],
            ['secilc', 'secilc', cfg.paths.secilcPath || ''],
          ] as Array<['magiskboot' | 'aapt2' | 'apksigner' | 'zipalign' | 'secilc', string, string]>
        )
          .map(([toolKey, label, configured]) => {
            const stItem = (app.externalTools ?? []).find((t) => t.name === toolKey);
            const found = Boolean(stItem?.found);
            const sourceText =
              stItem?.source === 'configured'
                ? '手动指定'
                : stItem?.source === 'external_dir'
                  ? 'tools_runtime\\external'
                  : stItem?.source === 'android_sdk'
                    ? 'Android SDK'
                    : stItem?.source === 'path'
                      ? '系统 PATH'
                      : '未找到';
            return `
              <div class="of-setting-row" style="align-items:flex-start;">
                <div style="min-width:200px; flex:1;">
                  <div style="display:flex; align-items:center; gap:6px; flex-wrap:wrap;">
                    <span class="of-setting-label">${esc(label)}</span>
                    <span class="of-badge ${found ? 'of-badge-global' : 'of-badge-project'}">${found ? `已就绪 · ${sourceText}` : '未找到'}</span>
                  </div>
                  <div class="of-setting-sub md3-mono" style="word-break:break-all; margin-top:2px;">
                    ${found ? esc(stItem?.path || '') : esc(stItem?.hint || `请配置 ${label} 路径或放入 ${cfg.paths.toolsWorkDir}\\external\\`)}
                  </div>
                </div>
                <div style="display:flex; gap:6px; align-items:center; flex-wrap:wrap;">
                  <input type="text" class="md3-input md3-mono" style="width:min(100%, 240px); height:30px; font-size:12px;"
                    data-ext-tool-input="${toolKey}" value="${esc(configured)}" placeholder="留空自动探测，或填入绝对路径" />
                  <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-ext-tool-pick="${toolKey}">选择</button>
                  <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-ext-tool-save="${toolKey}">保存</button>
                  ${configured ? `<button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-ext-tool-clear="${toolKey}">清空</button>` : ''}
                </div>
              </div>`;
          })
          .join('')}
      </div>

      <div class="of-setting-row">
        <div>
          <div class="of-setting-label">成品导出命名模板</div>
          <div class="of-setting-sub">变量：<code>{model}</code> <code>{version}</code> <code>{region}</code> <code>{date}</code> <code>{time}</code> <code>{datetime}</code> <code>{format}</code></div>
          ${app.templatePreviewText ? `<div class="of-setting-sub md3-mono" style="margin-top:4px;">示例预览：<strong>${esc(app.templatePreviewText)}.tgz</strong></div>` : ''}
        </div>
        <div style="display:flex; gap:8px; align-items:center; flex-wrap:wrap; max-width:100%;">
          <input type="text" class="md3-input md3-mono" data-role="name-template" value="${esc(app.nameTemplateDraft ?? cfg.paths.outputNameTemplate)}" style="width:min(100%, 240px); max-width:100%;" />
          <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="preview-template">预览</button>
          <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-action="save-template">保存模板</button>
        </div>
      </div>
      <div class="of-setting-row">
        <div>
          <div class="of-setting-label">配置迁移包（设置 + 方案 + 配方）</div>
          <div class="of-setting-sub">换机或重装时可将 <code>settings.yaml</code>、用户方案与修改配方打包为单个 zip；导入时自动备份同名文件并按本机 <code>OmniForge_Data</code> 重定位路径。</div>
        </div>
        <div style="display:flex; gap:8px; flex-wrap:wrap;">
          <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="export-migration-pack">导出迁移包</button>
          <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-action="import-migration-pack">导入迁移包</button>
        </div>
      </div>
    </div>

    <!-- 5. App Version & Safe In-Place Updates -->
    <div class="md3-card of-mod-anchor ${app.highlightedAnchor === 'settings-updates' ? 'of-mod-highlight' : ''}" id="settings-updates">
      <div class="md3-card-header">
        <div>
          <h2 class="md3-card-title">程序版本与检查更新</h2>
          <p class="md3-card-desc">
            当前版本 <strong>v${esc(st.appVersion || '0.0.0-dev')}</strong> · 运行时 <code>${esc(st.goVersion || '')}</code>
          </p>
        </div>
        <div style="display:flex; gap:8px; flex-wrap:wrap;">
          <button type="button" class="md3-btn md3-btn-filled md3-btn-sm" data-action="check-updates" ${app.updateChecking ? 'disabled' : ''}>${app.updateChecking ? '检查中…' : '检查更新'}</button>
          <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="open-app-dir">打开程序目录</button>
          <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="open-releases-page">GitHub Releases</button>
        </div>
      </div>

      <div class="of-setting-row">
        <div>
          <div class="of-setting-label">启动时自动检查更新</div>
          <div class="of-setting-sub">打开程序时自动在后台查询 GitHub Releases 最新版本；离线或网络不可用时不会弹出报错。</div>
        </div>
        <label class="md3-switch">
          <input type="checkbox" data-role="check-updates-startup" ${cfg.updates?.checkOnStartup !== false ? 'checked' : ''} />
          <span class="md3-switch-track"></span>
          <span class="md3-switch-thumb"></span>
        </label>
      </div>

      <div class="of-setting-row">
        <div>
          <div class="of-setting-label">发现新版本时主动弹出更新提示框</div>
          <div class="of-setting-sub">后台自动检查发现新版本时弹窗展示更新日志并支持一键下载；关闭后仅在顶栏显示徽章提示。</div>
        </div>
        <label class="md3-switch">
          <input type="checkbox" data-role="update-auto-prompt" ${cfg.updates?.autoPromptOnNewVersion !== false ? 'checked' : ''} />
          <span class="md3-switch-track"></span>
          <span class="md3-switch-thumb"></span>
        </label>
      </div>

      <div class="of-setting-row">
        <div>
          <div class="of-setting-label">后台定时检查频率</div>
          <div class="of-setting-sub">程序驻留系统托盘或长时间运行时，按设定周期在后台检查 GitHub 新版本。</div>
        </div>
        <select class="md3-select" data-role="update-periodic-hours">
          ${[
            [0, '仅启动时检查（关闭定时）'],
            [6, '每 6 小时（推荐）'],
            [12, '每 12 小时'],
            [24, '每 24 小时'],
          ]
            .map(
              ([h, lbl]) =>
                `<option value="${h}" ${(cfg.updates?.periodicCheckHours ?? 6) === h ? 'selected' : ''}>${lbl}</option>`,
            )
            .join('')}
        </select>
      </div>

      ${
        cfg.updates?.skippedVersion
          ? `<div class="of-setting-row">
              <div>
                <div class="of-setting-label">已跳过自动弹窗的版本</div>
                <div class="of-setting-sub">当前已忽略 <code>v${esc(cfg.updates.skippedVersion)}</code> 的自动弹窗提醒。</div>
              </div>
              <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="clear-skipped-version">恢复提醒</button>
            </div>`
          : ''
      }

      <div class="of-setting-row">
        <div>
          <div class="of-setting-label">原地更新数据保护说明</div>
          <div class="of-setting-sub">
            程序目录：<code>${esc(st.installDir || '')}</code><br />
            数据目录：<code>${esc(st.dataRoot)}</code><br />
            在线更新强制校验 <code>SHA256SUMS.txt</code>，且仅替换 <code>OmniForge.exe</code> 与内置 <code>plugins/</code>，<strong>不会改动 <code>OmniForge_Data/</code>（配置、工程、AVB 密钥、日志与用户插件）及外部工程文件夹</strong>。如手动更新，请先退出程序后仅覆盖程序文件。
          </div>
        </div>
      </div>

      ${renderUpdateStatusPanelHtml(app)}
    </div>

    <!-- 5.2 Help, First-Run Guide & One-Click Feedback -->
    <div class="md3-card of-mod-anchor ${app.highlightedAnchor === 'settings-help-feedback' ? 'of-mod-highlight' : ''}" id="settings-help-feedback">
      <div class="md3-card-header">
        <div>
          <h2 class="md3-card-title">新手引导与问题建议反馈</h2>
          <p class="md3-card-desc">随时重温 5 步详细介绍引导，或一键将 Bug / 功能建议与全部脱敏日志发送至 GitHub 或作者邮箱 <code>asny374yx@gmail.com</code>。</p>
        </div>
      </div>

      <div class="of-setting-row">
        <div>
          <div class="of-setting-label">首次使用引导与功能详解</div>
          <div class="of-setting-sub">涵盖 IDE 布局、整包/分区解包、可视化移植看板与 41 条预设库、改包/AVB/ADB 日志及后台托盘机制。</div>
        </div>
        <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-action="settings-open-onboarding">重新打开使用引导</button>
      </div>

      <div class="of-setting-row">
        <div>
          <div class="of-setting-label">一键反馈问题或建议（附带全部程序与操作日志）</div>
          <div class="of-setting-sub">自动收集全部程序日志、用户操作轨迹（<code>user_action</code>）、任务快照与运行环境并脱敏，支持 GitHub Issues 与作者邮箱 <code>asny374yx@gmail.com</code>。</div>
        </div>
        <div style="display:flex; gap:8px; flex-wrap:wrap;">
          <button type="button" class="md3-btn md3-btn-filled md3-btn-sm" data-action="settings-feedback-github">反馈到 GitHub</button>
          <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="settings-feedback-email">发送到作者邮箱</button>
        </div>
      </div>
    </div>

    <!-- 5.5 Window Close & System Tray Behavior -->
    <div class="md3-card of-mod-anchor ${app.highlightedAnchor === 'settings-behavior' ? 'of-mod-highlight' : ''}" id="settings-behavior">
      <div class="md3-card-header">
        <div>
          <h2 class="md3-card-title">窗口关闭与系统托盘</h2>
          <p class="md3-card-desc">配置点击窗口关闭按钮 (×) 时的行为、后台任务退出保护与托盘完成通知。</p>
        </div>
        <div style="display:flex; gap:8px; flex-wrap:wrap;">
          <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-action="hide-to-tray">立即最小化到托盘</button>
          <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="quit-app">完全退出程序</button>
        </div>
      </div>

      <div class="of-setting-row">
        <div>
          <div class="of-setting-label">点击窗口关闭按钮 (×) 时</div>
          <div class="of-setting-sub">最小化到托盘后，所有解包/回打包/移植与设备日志采集任务都会继续在后台运行；单击托盘图标或重新双击程序即可恢复窗口。</div>
        </div>
        <div class="md3-segmented" role="group" aria-label="关闭按钮行为">
          ${(
            [
              ['minimize_to_tray', '最小化到托盘'],
              ['ask', '每次询问'],
              ['exit', '直接退出'],
            ] as Array<[CloseAction, string]>
          )
            .map(
              ([val, label]) => `
            <button type="button" data-close-action="${val}" class="${behavior.closeAction === val ? 'selected' : ''}">
              ${label}
            </button>`,
            )
            .join('')}
        </div>
      </div>

      <div class="of-setting-row">
        <div>
          <div class="of-setting-label">有后台任务运行时，退出前二次确认</div>
          <div class="of-setting-sub">即使设为「直接退出」或从托盘右键点击退出，只要队列中仍有运行/排队中的任务，也会先弹窗提示改用托盘后台运行。</div>
        </div>
        <label class="md3-switch">
          <input type="checkbox" data-role="behavior-confirm-busy" ${behavior.confirmExitWhenBusy ? 'checked' : ''} />
          <span class="md3-switch-track"></span>
          <span class="md3-switch-thumb"></span>
        </label>
      </div>

      <div class="of-setting-row">
        <div>
          <div class="of-setting-label">后台任务完成或失败时发送托盘气泡提醒</div>
          <div class="of-setting-sub">窗口隐藏到系统托盘期间，任务结束将自动弹出 Windows 系统通知，点击通知即可恢复主窗口。</div>
        </div>
        <label class="md3-switch">
          <input type="checkbox" data-role="behavior-notify-task" ${behavior.notifyOnBackgroundTask ? 'checked' : ''} />
          <span class="md3-switch-track"></span>
          <span class="md3-switch-thumb"></span>
        </label>
      </div>

      <div class="of-setting-row">
        <div>
          <div class="of-setting-label">每次启动首次最小化到托盘时显示提醒</div>
          <div class="of-setting-sub">首次隐藏至系统托盘时弹出一次提示，避免误以为程序已关闭。</div>
        </div>
        <label class="md3-switch">
          <input type="checkbox" data-role="behavior-minimize-tip" ${behavior.showMinimizeTip ? 'checked' : ''} />
          <span class="md3-switch-track"></span>
          <span class="md3-switch-thumb"></span>
        </label>
      </div>
    </div>

    <!-- 6. OmniForge_Data Subdirectory Usage & Safe Cleanup -->
    <div class="md3-card of-mod-anchor ${app.highlightedAnchor === 'settings-cleanup' ? 'of-mod-highlight' : ''}" id="settings-cleanup">
      <div class="md3-card-header">
        <div>
          <h2 class="md3-card-title">运行数据占用与一键安全清理</h2>
          <p class="md3-card-desc">
            ${
              app.dataCleanupSummary
                ? `可清理项总占用 <strong>${esc(formatBytes(app.dataCleanupSummary.totalBytes))}</strong>，其中过期可释放 <strong>${esc(formatBytes(app.dataCleanupSummary.cleanableBytes))}</strong>（统计时间 ${esc(app.dataCleanupSummary.scannedAt)}）`
                : '查看 OmniForge_Data 各可清理子目录（日志、设备日志、历史报告、断点、更新缓存）占用。'
            }
          </p>
        </div>
        <div style="display:flex; gap:8px; flex-wrap:wrap;">
          <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="refresh-data-cleanup" ${app.dataCleanupBusy ? 'disabled' : ''}>刷新统计</button>
          <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-action="run-data-cleanup" ${app.dataCleanupBusy || !app.dataCleanupSummary || app.dataCleanupSummary.cleanableBytes <= 0 ? 'disabled' : ''}>${app.dataCleanupBusy ? '正在清理…' : '一键清理旧数据（留近 7 天 / 10 份）'}</button>
        </div>
      </div>

      <div class="of-setting-sub" style="margin-bottom:10px;">
        ${esc(app.dataCleanupSummary?.protectedNote || '清理绝不删除工程目录 (projects/)、方案 (schemes/)、配方 (recipes/)、全局设置 (config/)、AVB 密钥库和自定义插件 (plugins/)；应用日志轮转保持现状。')}
      </div>

      ${
        app.dataCleanupSummary
          ? app.dataCleanupSummary.buckets
              .map(
                (b) => `
          <div class="of-setting-row">
            <div>
              <div class="of-setting-label">
                <span>${esc(b.label)}</span>
                <span class="of-badge ${b.cleanableBytes > 0 ? 'of-badge-project' : 'of-badge-global'}">${esc(formatBytes(b.sizeBytes))} · ${b.fileCount} 个文件</span>
              </div>
              <div class="of-setting-sub">${esc(b.retentionRule)}</div>
            </div>
            <div class="of-setting-sub md3-mono" style="white-space:nowrap;">
              ${b.cleanableBytes > 0 ? `可清理 ${esc(formatBytes(b.cleanableBytes))}（${b.cleanableFiles} 项）` : '无需清理'}
            </div>
          </div>`,
              )
              .join('')
          : `<div class="of-setting-sub">点击「刷新统计」查看各子目录空间占用。</div>`
      }
    </div>

    <!-- 7. Factory Reset -->
    <div class="md3-card" style="display:flex; align-items:center; justify-content:space-between; flex-wrap:wrap; gap:12px 16px;">
      <div>
        <h2 class="md3-card-title">恢复默认设置</h2>
        <p class="md3-card-desc">重置全局设置（保留工程与日志）</p>
      </div>
      <button type="button" class="md3-btn md3-btn-danger" data-action="ask-reset">恢复默认</button>
    </div>
    <div class="md3-card" style="display:flex; align-items:center; justify-content:space-between; flex-wrap:wrap; gap:12px 16px;">
      <div>
        <h2 class="md3-card-title">恢复出厂设置</h2>
        <p class="md3-card-desc">清空工程、产物、密钥、配置与用户方案</p>
      </div>
      <button type="button" class="md3-btn md3-btn-danger" data-action="ask-factory-reset">恢复出厂</button>
    </div>
  `;
}

export function bindSettingsEvents(app: OmniForgeApp, root: HTMLElement): void {
  // Settings Zone actions
  root.querySelector('[data-action="reset-orange-theme"]')?.addEventListener('click', () => {
    markUserChosenTheme(true);
    void app.saveSettings((d) => {
      d.appearance.themeMode = 'dark';
      d.appearance.seedColorSource = 'custom';
      d.appearance.customSeedHex = DEFAULT_FALLBACK_SEED;
    });
  });

  root.querySelector('[data-action="refresh-systheme"]')?.addEventListener('click', async () => {
    const res = await Backend.refreshSystemTheme();
    if (res.ok && res.data && app.state) {
      app.state.systemTheme = res.data;
      app.reapplyTheme();
      app.showNotice(
        res.data.accentAvailable ? `已同步系统强调色：${res.data.accentHex}` : '系统强调色未读到，已保持默认回退色。',
      );
    }
  });

  root.querySelectorAll<HTMLButtonElement>('[data-theme-mode]').forEach((btn) => {
    btn.addEventListener('click', () => {
      markUserChosenTheme(true);
      const mode = btn.dataset.themeMode as ThemeMode;
      void app.saveSettings((d) => {
        d.appearance.themeMode = mode;
      });
    });
  });

  root.querySelectorAll<HTMLButtonElement>('[data-seed-src]').forEach((btn) => {
    btn.addEventListener('click', () => {
      markUserChosenTheme(true);
      const src = btn.dataset.seedSrc as 'system' | 'custom';
      void app.saveSettings((d) => {
        d.appearance.seedColorSource = src;
      });
    });
  });

  root.querySelectorAll<HTMLButtonElement>('[data-seed-preset]').forEach((btn) => {
    btn.addEventListener('click', () => {
      const hex = btn.dataset.seedPreset;
      if (!hex) return;
      markUserChosenTheme(true);
      void app.saveSettings((d) => {
        d.appearance.seedColorSource = 'custom';
        d.appearance.customSeedHex = hex;
      });
    });
  });

  root.querySelector<HTMLInputElement>('[data-role="seed-picker"]')?.addEventListener('change', (ev) => {
    const val = (ev.target as HTMLInputElement).value;
    markUserChosenTheme(true);
    void app.saveSettings((d) => {
      d.appearance.seedColorSource = 'custom';
      d.appearance.customSeedHex = val;
    });
  });

  root.querySelector<HTMLInputElement>('[data-role="seed-hex-input"]')?.addEventListener('change', (ev) => {
    const val = (ev.target as HTMLInputElement).value.trim();
    if (!/^#[0-9A-Fa-f]{6}$/.test(val)) {
      app.showError({ code: 'OF-1005', userMessage: '请输入有效的 6 位十六进制颜色值（如 #E87A24）。' });
      return;
    }
    markUserChosenTheme(true);
    void app.saveSettings((d) => {
      d.appearance.seedColorSource = 'custom';
      d.appearance.customSeedHex = val.toUpperCase();
    });
  });

  root.querySelector<HTMLSelectElement>('[data-role="compression-level"]')?.addEventListener('change', (ev) => {
    const lvl = Number((ev.target as HTMLSelectElement).value);
    void app.saveSettings((d) => {
      d.repackDefaults.compressionLevel = lvl;
    });
  });

  root.querySelector<HTMLSelectElement>('[data-role="output-format"]')?.addEventListener('change', (ev) => {
    const fmt = (ev.target as HTMLSelectElement).value as 'single_img' | 'fastboot_tgz' | 'fastboot_script';
    void app.saveSettings((d) => {
      d.repackDefaults.outputFormat = fmt;
    });
  });

  root.querySelector<HTMLInputElement>('[data-role="verify-repack"]')?.addEventListener('change', (ev) => {
    const checked = (ev.target as HTMLInputElement).checked;
    void app.saveSettings((d) => {
      d.repackDefaults.verifyAfterRepack = checked;
    });
  });

  root.querySelector<HTMLSelectElement>('[data-role="log-level"]')?.addEventListener('change', (ev) => {
    const lvl = (ev.target as HTMLSelectElement).value as 'DEBUG' | 'INFO' | 'WARN' | 'ERROR';
    void app.saveSettings((d) => {
      d.logging.level = lvl;
    });
  });

  root.querySelector<HTMLSelectElement>('[data-role="log-maxsize"]')?.addEventListener('change', (ev) => {
    const mb = Number((ev.target as HTMLSelectElement).value);
    void app.saveSettings((d) => {
      d.logging.maxSizeMB = mb;
    });
  });

  root.querySelector('[data-action="open-log-dir"]')?.addEventListener('click', async () => {
    const res = await Backend.openLogDirectory();
    if (!res.ok && res.error) app.showError(res.error);
  });

  root.querySelectorAll<HTMLButtonElement>('[data-browse-path]').forEach((btn) => {
    btn.addEventListener('click', async () => {
      if (!app.state) return;
      const key = btn.dataset.browsePath as 'logDir' | 'projectsDir' | 'toolsWorkDir';
      const cur = key === 'logDir' ? app.state.settings.logging.logDir : app.state.settings.paths[key];
      const res = await Backend.pickDirectoryDialog('选择目录（支持中文与空格路径）', cur);
      if (!res.ok) {
        if (res.error) app.showError(res.error);
        return;
      }
      if (!res.data) return; // Cancelled
      await app.saveSettings((d) => {
        if (key === 'logDir') {
          d.logging.logDir = res.data;
        } else {
          d.paths[key] = res.data;
        }
      });
    });
  });

  root.querySelector<HTMLInputElement>('[data-role="name-template"]')?.addEventListener('input', (ev) => {
    app.nameTemplateDraft = (ev.currentTarget as HTMLInputElement).value;
  });

  root.querySelector('[data-action="save-template"]')?.addEventListener('click', async () => {
    const inp = root.querySelector<HTMLInputElement>('[data-role="name-template"]');
    if (!inp) return;
    const val = (app.nameTemplateDraft ?? inp.value).trim();
    if (!val) {
      app.showError({ code: 'OF-1005', userMessage: '成品命名模板不能为空。' });
      return;
    }
    const ok = await app.saveSettings((d) => {
      d.paths.outputNameTemplate = val;
    });
    if (ok) {
      app.nameTemplateDraft = val;
      app.showNotice('成品命名模板已保存。');
    }
  });

  root.querySelector<HTMLInputElement>('[data-role="check-updates-startup"]')?.addEventListener('change', (ev) => {
    const checked = (ev.target as HTMLInputElement).checked;
    void app
      .saveSettings((d) => {
        if (!d.updates) {
          d.updates = { checkOnStartup: checked, autoPromptOnNewVersion: true, periodicCheckHours: 6 };
        } else {
          d.updates.checkOnStartup = checked;
        }
      })
      .then(() => app.schedulePeriodicUpdateCheck());
  });

  root.querySelector<HTMLInputElement>('[data-role="update-auto-prompt"]')?.addEventListener('change', (ev) => {
    const checked = (ev.target as HTMLInputElement).checked;
    void app.saveSettings((d) => {
      if (!d.updates) {
        d.updates = { checkOnStartup: true, autoPromptOnNewVersion: checked, periodicCheckHours: 6 };
      } else {
        d.updates.autoPromptOnNewVersion = checked;
      }
    });
  });

  root.querySelector<HTMLSelectElement>('[data-role="update-periodic-hours"]')?.addEventListener('change', (ev) => {
    const hours = Number((ev.target as HTMLSelectElement).value);
    void app
      .saveSettings((d) => {
        if (!d.updates) {
          d.updates = { checkOnStartup: true, autoPromptOnNewVersion: true, periodicCheckHours: hours };
        } else {
          d.updates.periodicCheckHours = hours;
        }
      })
      .then(() => app.schedulePeriodicUpdateCheck());
  });

  root.querySelector('[data-action="clear-skipped-version"]')?.addEventListener('click', async () => {
    await app.saveSettings((d) => {
      if (d.updates) d.updates.skippedVersion = '';
    });
    app.showNotice('已恢复新版本自动弹窗提醒。');
  });

  root.querySelector('[data-action="settings-open-onboarding"]')?.addEventListener('click', () => {
    app.openOnboardingModal(0);
  });

  root.querySelector('[data-action="settings-feedback-github"]')?.addEventListener('click', () => {
    void app.openFeedbackModal('bug', 'github');
  });

  root.querySelector('[data-action="settings-feedback-email"]')?.addEventListener('click', () => {
    void app.openFeedbackModal('bug', 'email');
  });

  const ensureBehavior = (d: NonNullable<typeof app.state>['settings']) => {
    if (!d.behavior) {
      d.behavior = {
        closeAction: 'minimize_to_tray',
        confirmExitWhenBusy: true,
        notifyOnBackgroundTask: true,
        showMinimizeTip: true,
      };
    }
    return d.behavior;
  };

  root.querySelectorAll<HTMLButtonElement>('[data-close-action]').forEach((btn) => {
    btn.addEventListener('click', () => {
      const action = btn.dataset.closeAction as CloseAction;
      void app.saveSettings((d) => {
        ensureBehavior(d).closeAction = action;
      });
    });
  });

  root.querySelector<HTMLInputElement>('[data-role="behavior-confirm-busy"]')?.addEventListener('change', (ev) => {
    const checked = (ev.target as HTMLInputElement).checked;
    void app.saveSettings((d) => {
      ensureBehavior(d).confirmExitWhenBusy = checked;
    });
  });

  root.querySelector<HTMLInputElement>('[data-role="behavior-notify-task"]')?.addEventListener('change', (ev) => {
    const checked = (ev.target as HTMLInputElement).checked;
    void app.saveSettings((d) => {
      ensureBehavior(d).notifyOnBackgroundTask = checked;
    });
  });

  root.querySelector<HTMLInputElement>('[data-role="behavior-minimize-tip"]')?.addEventListener('change', (ev) => {
    const checked = (ev.target as HTMLInputElement).checked;
    void app.saveSettings((d) => {
      ensureBehavior(d).showMinimizeTip = checked;
    });
  });

  root.querySelector('[data-action="hide-to-tray"]')?.addEventListener('click', async () => {
    const res = await Backend.hideToTray();
    if (!res.ok && res.error) app.showError(res.error);
  });

  root.querySelector('[data-action="quit-app"]')?.addEventListener('click', async () => {
    if (!(await app.flushBeforeExit('完全退出程序'))) return;
    const res = await Backend.quitApp(false);
    if (!res.ok && res.error) app.showError(res.error);
  });

  root.querySelector('[data-action="check-updates"]')?.addEventListener('click', () => {
    void app.checkForUpdates(false);
  });

  root.querySelector('[data-action="download-update"]')?.addEventListener('click', () => {
    void app.downloadStagedUpdate();
  });

  root.querySelector('[data-action="ask-apply-update"]')?.addEventListener('click', () => {
    if (!app.stagedUpdate) return;
    app.showUpdateApplyConfirm = true;
    app.render();
  });

  root.querySelectorAll('[data-action="open-release-url"]').forEach((btn) => {
    btn.addEventListener('click', async () => {
      const url = app.updateCheck?.releaseUrl || GITHUB_RELEASES_URL;
      const res = await Backend.openExternalURL(url);
      if (!res.ok && res.error) app.showError(res.error);
    });
  });

  root.querySelector('[data-action="open-releases-page"]')?.addEventListener('click', async () => {
    const res = await Backend.openExternalURL(GITHUB_RELEASES_URL);
    if (!res.ok && res.error) app.showError(res.error);
  });

  root.querySelector('[data-action="open-app-dir"]')?.addEventListener('click', async () => {
    const res = await Backend.openAppDirectory();
    if (!res.ok && res.error) app.showError(res.error);
  });

  root.querySelector('[data-action="refresh-external-tools"]')?.addEventListener('click', () => {
    void app.reloadExternalTools(true);
  });

  const saveExtToolPath = async (toolKey: string, nextPath: string) => {
    await app.saveSettings((d) => {
      if (toolKey === 'magiskboot') d.paths.magiskbootPath = nextPath;
      else if (toolKey === 'aapt2') d.paths.aapt2Path = nextPath;
      else if (toolKey === 'apksigner') d.paths.apksignerPath = nextPath;
      else if (toolKey === 'zipalign') d.paths.zipalignPath = nextPath;
      else if (toolKey === 'secilc') d.paths.secilcPath = nextPath;
    });
    await app.reloadExternalTools(false);
  };

  root.querySelectorAll<HTMLButtonElement>('[data-ext-tool-pick]').forEach((btn) => {
    btn.addEventListener('click', async () => {
      const toolKey = btn.dataset.extToolPick!;
      const picked = await Backend.pickExternalToolBinary(toolKey);
      if (picked.error) return app.showError(picked.error);
      if (!picked.data) return;
      await saveExtToolPath(toolKey, picked.data);
      app.showNotice(`已配置 ${toolKey} 路径`);
    });
  });

  root.querySelectorAll<HTMLButtonElement>('[data-ext-tool-save]').forEach((btn) => {
    btn.addEventListener('click', async () => {
      const toolKey = btn.dataset.extToolSave!;
      const inp = root.querySelector<HTMLInputElement>(`[data-ext-tool-input="${toolKey}"]`);
      const val = inp?.value.trim() ?? '';
      await saveExtToolPath(toolKey, val);
      app.showNotice(val ? `已保存 ${toolKey} 路径` : `已切回 ${toolKey} 自动探测`);
    });
  });

  root.querySelectorAll<HTMLButtonElement>('[data-ext-tool-clear]').forEach((btn) => {
    btn.addEventListener('click', async () => {
      const toolKey = btn.dataset.extToolClear!;
      await saveExtToolPath(toolKey, '');
      app.showNotice(`已清空 ${toolKey} 手动路径（将使用自动探测）`);
    });
  });

  root.querySelector('[data-action="export-migration-pack"]')?.addEventListener('click', async () => {
    const res = await Backend.exportSettingsMigrationPackDialog();
    if (!res.ok) {
      if (res.error) app.showError(res.error);
      return;
    }
    if (!res.data?.zipPath) return;
    app.showNotice(
      `已导出配置迁移包（方案 ${res.data.schemeCount} 份，配方 ${res.data.recipeCount} 份）：${res.data.zipPath}`,
    );
  });

  root.querySelector('[data-action="import-migration-pack"]')?.addEventListener('click', async () => {
    const res = await Backend.importSettingsMigrationPackDialog();
    if (!res.ok) {
      if (res.error) app.showError(res.error);
      return;
    }
    if (!res.data?.zipPath) return;
    await Promise.all([app.reloadSchemes(), app.reloadRecipes(), app.reloadDataCleanup(false)]);
    const reloc =
      res.data.relocatedFields && res.data.relocatedFields.length > 0
        ? `；已自动重定位本机路径：${res.data.relocatedFields.join('、')}`
        : '';
    const missing =
      res.data.missingPaths && res.data.missingPaths.length > 0
        ? `；注意：以下外部目录在本机不存在，请在下方路径设置中调整：${res.data.missingPaths.join('、')}`
        : '';
    const bak = res.data.backupDir ? `；旧文件已备份至 ${res.data.backupDir}` : '';
    app.showNotice(
      `已导入配置迁移包（方案 ${res.data.schemeCount} 份，配方 ${res.data.recipeCount} 份${reloc}${missing}${bak}）。`,
    );
  });

  root.querySelector('[data-action="refresh-data-cleanup"]')?.addEventListener('click', async () => {
    await app.reloadDataCleanup(true);
    app.showNotice('已刷新 OmniForge_Data 运行数据空间统计。');
  });

  root.querySelector('[data-action="run-data-cleanup"]')?.addEventListener('click', async () => {
    if (app.dataCleanupBusy) return;
    app.dataCleanupBusy = true;
    app.render();
    try {
      const res = await Backend.runDataCleanup(7, 10);
      if (!res.ok) {
        if (res.error) app.showError(res.error);
        return;
      }
      app.dataCleanupSummary = res.data.summary;
      app.showNotice(
        res.data.removedCount > 0
          ? `已完成安全清理：删除 ${res.data.removedCount} 项过期文件，释放 ${formatBytes(res.data.freedBytes)}（工程、方案、配方、设置与自定义插件均已完整保留）。`
          : '当前没有符合清理条件的过期数据（近 7 天 / 近 10 份及所有受保护数据均已保留）。',
      );
    } finally {
      app.dataCleanupBusy = false;
      app.render();
    }
  });
}
