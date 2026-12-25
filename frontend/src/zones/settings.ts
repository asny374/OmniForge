import { Backend } from '../bridge/backend';
import type { OmniForgeApp } from '../main';
import type { ThemeMode } from '../types/models';
import { PRECHECK_RULES_META, SEED_PRESETS } from '../ui/catalog';
import { esc, pathRowHtml, sourceBadgeHtml, swatchRowHtml } from '../ui/format';

export function renderSettingsZone(app: OmniForgeApp): string {
  const st = app.state!;
  const cfg = st.settings;
  const eff = st.effective;
  const monet = app.monet!;

  return `
    <!-- 1. MD3 Monet Dynamic Color & Dark Mode -->
    <div class="md3-card">
      <div class="md3-card-header">
        <h2 class="md3-card-title">外观与主题配色</h2>
        <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="refresh-systheme">重新读取系统色</button>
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
                : '<strong>未读到</strong>（自动使用内置默认种子色 #3B68FF）'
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

    <!-- 2. Precheck Rules P1-P8 -->
    <div class="md3-card">
      <div class="md3-card-header">
        <h2 class="md3-card-title">预检规则开关（P1–P8）</h2>
      </div>
      ${PRECHECK_RULES_META.map((rule) => {
        const checked = cfg.precheckRules[rule.id] !== false;
        const sourced = eff.precheckRules[rule.id];
        return `
          <div class="of-setting-row">
            <div>
              <div class="of-setting-label">
                <span class="md3-mono"><strong>${esc(rule.id)}</strong></span>
                <span>${esc(rule.title)}</span>
                ${sourceBadgeHtml(sourced)}
              </div>
              <div class="of-setting-sub">${esc(rule.behavior)}</div>
            </div>
            <label class="md3-switch" title="切换 ${esc(rule.id)} 全局默认开关">
              <input type="checkbox" data-precheck-rule="${esc(rule.id)}" ${checked ? 'checked' : ''} />
              <span class="md3-switch-track"></span>
              <span class="md3-switch-thumb"></span>
            </label>
          </div>`;
      }).join('')}
    </div>

    <!-- 3. Repack Default Parameters -->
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
    </div>

    <!-- 5. Factory Reset -->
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
  root.querySelector('[data-action="refresh-systheme"]')?.addEventListener('click', async () => {
    const res = await Backend.refreshSystemTheme();
    if (res.ok && res.data && app.state) {
      app.state.systemTheme = res.data;
      app.reapplyTheme();
      app.showNotice(
        res.data.accentAvailable
          ? `已同步系统强调色：${res.data.accentHex}`
          : '系统强调色未读到，已保持默认回退色。',
      );
    }
  });

  root.querySelectorAll<HTMLButtonElement>('[data-theme-mode]').forEach((btn) => {
    btn.addEventListener('click', () => {
      const mode = btn.dataset.themeMode as ThemeMode;
      void app.saveSettings((d) => {
        d.appearance.themeMode = mode;
      });
    });
  });

  root.querySelectorAll<HTMLButtonElement>('[data-seed-src]').forEach((btn) => {
    btn.addEventListener('click', () => {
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
      void app.saveSettings((d) => {
        d.appearance.seedColorSource = 'custom';
        d.appearance.customSeedHex = hex;
      });
    });
  });

  root.querySelector<HTMLInputElement>('[data-role="seed-picker"]')?.addEventListener('change', (ev) => {
    const val = (ev.target as HTMLInputElement).value;
    void app.saveSettings((d) => {
      d.appearance.seedColorSource = 'custom';
      d.appearance.customSeedHex = val;
    });
  });

  root.querySelector<HTMLInputElement>('[data-role="seed-hex-input"]')?.addEventListener('change', (ev) => {
    const val = (ev.target as HTMLInputElement).value.trim();
    if (!/^#[0-9A-Fa-f]{6}$/.test(val)) {
      app.showError({ code: 'OF-1005', userMessage: '请输入有效的 6 位十六进制颜色值（如 #3B68FF）。' });
      return;
    }
    void app.saveSettings((d) => {
      d.appearance.seedColorSource = 'custom';
      d.appearance.customSeedHex = val.toUpperCase();
    });
  });

  root.querySelectorAll<HTMLInputElement>('[data-precheck-rule]').forEach((chk) => {
    chk.addEventListener('change', () => {
      const ruleId = chk.dataset.precheckRule;
      if (!ruleId) return;
      void app.saveSettings((d) => {
        d.precheckRules[ruleId] = chk.checked;
      });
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
      const cur =
        key === 'logDir'
          ? app.state.settings.logging.logDir
          : app.state.settings.paths[key];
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

  root.querySelectorAll<HTMLButtonElement>('[data-open-path]').forEach((btn) => {
    btn.addEventListener('click', async () => {
      const p = btn.dataset.openPath;
      if (!p) return;
      const res = await Backend.openDirectory(p);
      if (!res.ok && res.error) app.showError(res.error);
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

}
