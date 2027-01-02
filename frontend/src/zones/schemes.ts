import { Backend } from '../bridge/backend';
import type { OmniForgeApp } from '../main';
import type { LayerOverrides, SchemeBatchReport, SchemeDocument, SchemeRunExport } from '../types/models';
import { BUILTIN_STEPS_DICT } from '../ui/catalog';
import { esc, outputFormatLabel, renderLiveTaskBanner, sourceBadgeHtml } from '../ui/format';

export function renderSchemesZone(app: OmniForgeApp): string {
  const eff = app.state!.effective;
  const selected = app.schemes.find((item) => item.id === app.selectedSchemeId) ?? null;
  const activeScheme = app.schemes.find((item) => item.active) ?? null;
  const draftDoc = app.schemeDraftDoc;
  const variables = app.schemeCatalog?.variables ?? [
    { name: 'package_path', placeholder: '${package_path}', description: '原包文件路径' },
    { name: 'model', placeholder: '${model}', description: '机型代号' },
    { name: 'version', placeholder: '${version}', description: '系统版本号' },
    { name: 'partition', placeholder: '${partition}', description: '当前分区名' },
    { name: 'output_dir', placeholder: '${output_dir}', description: '输出目录' },
  ];
  const stepDict =
    app.schemeCatalog?.steps ??
    BUILTIN_STEPS_DICT.map((r) => ({ name: r.step, params: r.params, description: r.desc }));

  return `
    ${renderLiveTaskBanner(app.state!.tasks, new Set(['scheme_run', 'scheme_batch']))}
    <div class="md3-card">
      <div class="md3-card-header">
        <div>
          <h2 class="md3-card-title">方案库</h2>
          <p class="md3-card-desc">内置与用户 YAML 方案</p>
        </div>
        <div class="of-super-controls">
          <button type="button" class="md3-btn md3-btn-filled md3-btn-sm" data-action="scheme-import">导入 YAML 方案</button>
          <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-action="scheme-new">新建用户方案</button>
          <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="scheme-refresh">刷新</button>
        </div>
      </div>
      <p class="of-setting-sub">
        当前激活方案：<strong>${activeScheme ? `${esc(activeScheme.document.meta.name)}（${activeScheme.builtin ? '内置' : '用户'}）` : '未激活（使用全局设置）'}</strong>
        ${activeScheme ? `<button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" style="margin-left:10px;" data-scheme-activate="">取消激活方案</button>` : ''}
      </p>
      <div class="of-super-partitions" tabindex="0" aria-label="方案列表">
        <table class="of-table">
          <thead>
            <tr>
              <th>方案名称与状态</th>
              <th>适用范围</th>
              <th>参数覆盖摘要</th>
              <th>操作</th>
            </tr>
          </thead>
          <tbody>
            ${app.schemes
              .map((item) => {
                const ovr = item.document.overrides;
                const ovrParts: string[] = [];
                if (ovr?.compressionLevel !== undefined) ovrParts.push(`压缩=${ovr.compressionLevel}`);
                if (ovr?.outputFormat) ovrParts.push(`输出=${outputFormatLabel(ovr.outputFormat)}`);
                const feats = item.document.appliesTo.packageFeatures?.join(', ') || '不限特征';
                const models = item.document.appliesTo.models?.length
                  ? item.document.appliesTo.models.join(', ')
                  : '不限机型';
                const ver = item.document.appliesTo.versionRange || '不限版本';
                const srcTag =
                  item.source === 'imported'
                    ? '外部导入'
                    : item.builtin || item.source === 'builtin'
                      ? '内置 · 只读'
                      : '用户方案';
                const srcBadgeCls =
                  item.source === 'imported'
                    ? 'of-badge-project'
                    : item.builtin
                      ? 'of-badge-scheme'
                      : 'of-badge-global';
                return `<tr>
                <td>
                  <strong>${esc(item.document.meta.name)}</strong>
                  <div class="of-setting-sub">
                    <span class="of-badge ${srcBadgeCls}">${srcTag}</span>
                    ${item.sourceHash ? `<span class="of-setting-sub md3-mono" style="margin-left:4px; font-size:10.5px;">#${esc(item.sourceHash.slice(0, 8))}</span>` : ''}
                    ${item.active ? '<span class="of-badge of-badge-global" style="margin-left:4px;">当前生效</span>' : ''}
                    ${item.builtinUpdateAvailable ? `<span class="of-alert-error" style="margin-left:4px;">内置版已更新至 ${esc(item.latestBuiltinVersion ?? '')}</span>` : ''}
                  </div>
                  ${item.document.meta.description ? `<div class="of-setting-sub">${esc(item.document.meta.description)}</div>` : ''}
                </td>
                <td class="of-setting-sub">
                  特征：${esc(feats)}<br>机型：${esc(models)} · 版本：${esc(ver)}
                </td>
                <td class="of-setting-sub md3-mono">${ovrParts.length ? esc(ovrParts.join(' · ')) : '无覆盖（沿用全局）'}</td>
                <td><div class="of-super-controls">
                  <button type="button" class="md3-btn ${item.active ? 'md3-btn-outlined' : 'md3-btn-filled'} md3-btn-sm" data-scheme-activate="${item.active ? '' : esc(item.id)}">${item.active ? '取消激活' : '激活'}</button>
                  <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-scheme-select="${esc(item.id)}">${item.builtin ? '查看 / 复制编辑' : '编辑'}</button>
                  ${item.builtin ? `<button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-scheme-clone="${esc(item.id)}">复制副本</button>` : ''}
                  <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-scheme-export="${esc(item.id)}">导出 YAML</button>
                  ${
                    !item.builtin
                      ? app.deletingSchemeId === item.id
                        ? `<button type="button" class="md3-btn md3-btn-danger md3-btn-sm" data-scheme-delete-confirm="${esc(item.id)}">确认删除</button>
                       <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-scheme-delete-cancel>取消</button>`
                        : `<button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-scheme-delete="${esc(item.id)}">删除</button>`
                      : ''
                  }
                </div></td>
              </tr>`;
              })
              .join('')}
          </tbody>
        </table>
      </div>
    </div>

    ${
      draftDoc
        ? `
    <div class="md3-card">
      <div class="md3-card-header">
        <div>
          <h2 class="md3-card-title">方案编辑器 · ${selected ? esc(selected.document.meta.name) : '新建用户方案'}</h2>
          <p class="md3-card-desc">${
            selected?.builtin ? '只读内置方案，保存将另存为用户方案' : '表单 / YAML 双模式编辑 · 支持顶层 prop_links'
          }</p>
        </div>
        <div class="of-super-controls">
          <button type="button" class="md3-btn ${app.schemeEditorMode === 'form' ? 'md3-btn-filled' : 'md3-btn-outlined'} md3-btn-sm" data-scheme-editor-mode="form">表单编辑</button>
          <button type="button" class="md3-btn ${app.schemeEditorMode === 'yaml' ? 'md3-btn-filled' : 'md3-btn-outlined'} md3-btn-sm" data-scheme-editor-mode="yaml">高级 YAML 模式</button>
        </div>
      </div>
      ${app.schemeValidationError ? `<p class="of-alert-error" role="alert">${esc(app.schemeValidationError)}</p>` : ''}
      ${app.schemeValidationNotice ? `<p class="of-setting-sub" role="status">${esc(app.schemeValidationNotice)}</p>` : ''}

      ${
        app.schemeEditorMode === 'form'
          ? `
        <div class="of-grid-2" style="gap:12px;">
          <label>方案名称（必填）
            <input type="text" class="md3-input" data-sf="name" value="${esc(draftDoc.meta.name)}" />
          </label>
          <label>作者
            <input type="text" class="md3-input" data-sf="author" value="${esc(draftDoc.meta.author ?? 'user')}" />
          </label>
          <label style="grid-column:1 / -1;">方案说明
            <input type="text" class="md3-input" data-sf="description" value="${esc(draftDoc.meta.description ?? '')}" />
          </label>
          <label>包特征（逗号分隔，如 images/, flash_all*.bat）
            <input type="text" class="md3-input md3-mono" data-sf="features" value="${esc((draftDoc.appliesTo.packageFeatures ?? []).join(', '))}" />
          </label>
          <label>适用机型（逗号分隔，留空=不限）
            <input type="text" class="md3-input md3-mono" data-sf="models" value="${esc((draftDoc.appliesTo.models ?? []).join(', '))}" />
          </label>
          <label>版本区间（如 V12.* 或 >=12.0, <15.0，留空=不限）
            <input type="text" class="md3-input md3-mono" data-sf="versionRange" value="${esc(draftDoc.appliesTo.versionRange ?? '')}" />
          </label>
          <label>方案层输出形式覆盖
            <select class="md3-input" data-sf="outputFormat">
              <option value="" ${!draftDoc.overrides?.outputFormat ? 'selected' : ''}>不覆盖（沿用全局设置）</option>
              <option value="single_img" ${draftDoc.overrides?.outputFormat === 'single_img' ? 'selected' : ''}>单分区镜像 (single_img)</option>
              <option value="fastboot_tgz" ${draftDoc.overrides?.outputFormat === 'fastboot_tgz' ? 'selected' : ''}>整线刷包 (fastboot_tgz)</option>
              <option value="fastboot_script" ${draftDoc.overrides?.outputFormat === 'fastboot_script' ? 'selected' : ''}>Fastboot 脚本包 (fastboot_script)</option>
            </select>
          </label>
          <label>方案层压缩等级覆盖（0–9，留空=沿用全局）
            <input type="number" min="0" max="9" class="md3-input" data-sf="compressionLevel" value="${draftDoc.overrides?.compressionLevel ?? ''}" />
          </label>
          <div style="grid-column:1 / -1; margin-top:4px;">
            <div style="display:flex; justify-content:space-between; align-items:center; flex-wrap:wrap; gap:8px; margin-bottom:6px;">
              <strong style="font-size:13px;">可视化管线步骤编排（共 ${draftDoc.pipeline.length} 步）</strong>
              <div class="of-super-controls">
                <select class="md3-input md3-mono" data-sf-add-step-select>
                  ${stepDict.map((st) => `<option value="${esc(st.name)}">${esc(st.name)} · ${esc(st.description.slice(0, 18))}</option>`).join('')}
                </select>
                <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-action="scheme-add-step">添加步骤</button>
              </div>
            </div>
            ${
              draftDoc.pipeline.length
                ? `
              <div class="of-super-partitions" style="max-height:240px; margin:0;">
                <table class="of-table">
                  <thead><tr><th style="width:42px;">#</th><th style="width:170px;">步骤原语</th><th>分区过滤 (filter)</th><th>参数 JSON</th><th style="width:155px;">排序 / 删除</th></tr></thead>
                  <tbody>
                    ${draftDoc.pipeline
                      .map(
                        (st, idx) => `
                      <tr>
                        <td class="md3-mono">${idx + 1}</td>
                        <td class="md3-mono"><strong>${esc(st.step)}</strong></td>
                        <td><input type="text" class="md3-input md3-mono" style="width:100%;" data-sf-step-filter="${idx}" placeholder="可选，如 system, product" value="${esc((st.filter ?? []).join(', '))}" /></td>
                        <td><input type="text" class="md3-input md3-mono" style="width:100%;" data-sf-step-params="${idx}" placeholder='{"key":"val"}' value="${esc(app.schemeStepParamDrafts?.[idx] !== undefined ? app.schemeStepParamDrafts[idx] : st.params && Object.keys(st.params).length ? JSON.stringify(st.params) : '')}" /></td>
                        <td>
                          <div class="of-super-controls">
                            <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-sf-step-up="${idx}" ${idx === 0 ? 'disabled' : ''}>上移</button>
                            <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-sf-step-down="${idx}" ${idx === draftDoc.pipeline.length - 1 ? 'disabled' : ''}>下移</button>
                            <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-sf-step-del="${idx}">删</button>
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
                : '<p class="of-setting-sub">当前管线尚无步骤，请从右上角下拉选择步骤原语添加。</p>'
            }
          </div>
        </div>
        <div class="of-super-controls" style="margin-top:12px;">
          <button type="button" class="md3-btn md3-btn-filled" data-action="scheme-save-form">${selected?.builtin ? '复制并保存为用户方案' : '保存用户方案'}</button>
        </div>
      `
          : `
        <p class="of-setting-sub">可用管线固定变量：${variables.map((v) => `<code>${esc(v.placeholder)}</code>（${esc(v.description)}）`).join(' · ')}</p>
        <textarea class="md3-input md3-mono" data-scheme-yaml rows="16" style="width:100%; font-size:12px; line-height:1.5;">${esc(app.schemeDraftYaml)}</textarea>
        <div class="of-super-controls" style="margin-top:10px;">
          <button type="button" class="md3-btn md3-btn-outlined" data-action="scheme-validate-yaml">校验 YAML 格式</button>
          <button type="button" class="md3-btn md3-btn-filled" data-action="scheme-save-yaml">${selected?.builtin ? '复制并保存为用户方案' : '保存用户方案'}</button>
        </div>
      `
      }

      <details style="margin-top:14px;">
        <summary>可选干跑模拟（验证条件分支、分区过滤与变量替换，不触碰文件也不执行命令）</summary>
        <div class="of-super-controls" style="margin-top:10px;">
          <label>模拟机型 <input type="text" class="md3-input" data-dryrun-field="model" value="${esc(app.schemeDryRunModel)}" /></label>
          <label>模拟版本 <input type="text" class="md3-input" data-dryrun-field="version" value="${esc(app.schemeDryRunVersion)}" /></label>
          <label>模拟分区（逗号分隔）<input type="text" class="md3-input" data-dryrun-field="partitions" value="${esc(app.schemeDryRunPartitions)}" /></label>
          <button type="button" class="md3-btn md3-btn-tonal" data-action="scheme-dryrun">运行干跑</button>
        </div>
        ${
          app.schemeDryRunReport
            ? `
          <p class="of-setting-sub" style="margin-top:8px;">干跑状态：<strong>${app.schemeDryRunReport.valid ? '通过' : '未通过'}</strong> · 共展开 ${app.schemeDryRunReport.traces.length} 步</p>
          ${app.schemeDryRunReport.warnings?.length ? `<ul>${app.schemeDryRunReport.warnings.map((w) => `<li class="of-setting-sub">${esc(w)}</li>`).join('')}</ul>` : ''}
          <div class="of-table-wrap" style="margin-top:8px;">
          <table class="of-table">
            <thead><tr><th>#</th><th>步骤</th><th>分区</th><th>状态</th><th>解析说明</th></tr></thead>
            <tbody>
              ${app.schemeDryRunReport.traces
                .map(
                  (t) => `<tr>
                <td>${t.index}</td>
                <td class="md3-mono">${esc(t.step)}</td>
                <td class="md3-mono">${esc(t.partition ?? '—')}</td>
                <td>${t.status === 'would_run' ? '将执行' : t.status === 'skipped_condition' ? '条件跳过' : '过滤跳过'}</td>
                <td class="of-setting-sub">${esc(t.summary)}${t.resolvedParams ? ` · ${esc(JSON.stringify(t.resolvedParams))}` : ''}</td>
              </tr>`,
                )
                .join('')}
            </tbody>
          </table>
          </div>
        `
            : ''
        }
      </details>

      <div class="md3-card-filled" style="margin-top:14px; padding:12px;">
        <div style="font-weight:600; margin-bottom:6px;">执行当前方案管线</div>
        <div class="of-super-controls" style="margin-top:8px;">
          <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="scheme-pick-input">选择输入包 / 分区镜像</button>
          <input type="text" class="md3-input" style="width:min(100%, 130px); max-width:100%;" data-schemerun-field="model" placeholder="机型代号(可选)" value="${esc(app.schemeRunModel)}" />
          <input type="text" class="md3-input" style="width:min(100%, 140px); max-width:100%;" data-schemerun-field="version" placeholder="版本号(可选)" value="${esc(app.schemeRunVersion)}" />
          <input type="text" class="md3-input" style="width:min(100%, 180px); max-width:100%;" data-schemerun-field="partitions" placeholder="分区过滤(逗号分隔,可选)" value="${esc(app.schemeRunPartitions)}" />
          <button type="button" class="md3-btn md3-btn-filled md3-btn-sm" data-action="scheme-run-pipeline"
            ${app.state!.tasks.some((t) => t.kind === 'scheme_run' && (t.status === 'queued' || t.status === 'running')) ? 'disabled' : ''}>执行当前方案管线</button>
          <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-action="scheme-batch-run"
            ${!app.selectedSchemeId || app.state!.tasks.some((t) => t.kind === 'scheme_batch' && (t.status === 'queued' || t.status === 'running')) ? 'disabled' : ''} title="选择多份固件包/镜像，依次执行并生成批量执行对照表">批量选择多份固件执行</button>
        </div>
        ${(() => {
          const lastBatch = app
            .state!.tasks.filter((t) => t.kind === 'scheme_batch' && t.status === 'succeeded' && t.resultData)
            .map((t) => t.resultData as SchemeBatchReport)
            .find((r) => !app.selectedSchemeId || r.schemeId === app.selectedSchemeId);
          if (!lastBatch) return '';
          return `<div class="of-alert-info" style="margin-top:8px;">
            <div style="display:flex; justify-content:space-between; align-items:center; flex-wrap:wrap; gap:8px;">
              <span>最近批量方案执行：共 ${lastBatch.total} 份 · 成功 ${lastBatch.succeeded} · 失败 ${lastBatch.failed}</span>
              ${lastBatch.reportPath ? `<button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-result-dir="${esc(lastBatch.reportPath.replace(/[\\/][^\\/]+$/, ''))}">打开批量对照报告</button>` : ''}
            </div>
            ${
              lastBatch.items?.length
                ? `<details style="margin-top:6px;"><summary style="cursor:pointer; font-size:12px;">查看各固件执行明细 (${lastBatch.items.length})</summary>
                    <div class="of-table-wrap" style="margin-top:6px;">
                      <table class="of-table">
                        <thead><tr><th>输入文件</th><th>状态</th><th>耗时</th><th>结果</th></tr></thead>
                        <tbody>${lastBatch.items
                          .map(
                            (it) =>
                              `<tr><td class="md3-mono" style="font-size:11.5px;">${esc(it.inputPath.split(/[\\/]/).pop() || it.inputPath)}</td><td>${it.status === 'succeeded' ? '<span class="of-risk-pill of-risk-low">成功</span>' : '<span class="of-risk-pill of-risk-high">失败</span>'}</td><td class="md3-mono">${it.elapsedMs} ms</td><td class="of-setting-sub">${esc(it.message)}</td></tr>`,
                          )
                          .join('')}</tbody>
                      </table>
                    </div>
                  </details>`
                : ''
            }
          </div>`;
        })()}
        <p class="of-setting-sub of-prop-path" style="margin-top:6px;">输入文件　${esc(app.schemeRunInputPath || '未选择（纯外部命令方案可留空）')}</p>
        ${(() => {
          const lastSchemeRun = app.state!.tasks.find((t) => t.kind === 'scheme_run' && t.status === 'succeeded')
            ?.resultData as SchemeRunExport | undefined;
          if (!lastSchemeRun) return '';
          return `
            <div style="margin-top:10px;">
              <p>最近管线执行完成 · <strong>${esc(lastSchemeRun.schemeName)}</strong> · 成功 ${lastSchemeRun.succeededCount} 步 · 跳过 ${lastSchemeRun.skippedCount} 步 · 产物 ${lastSchemeRun.artifacts.length} 项</p>
              <div class="of-table-wrap" style="margin-top:6px;">
              <table class="of-table">
                <thead><tr><th>#</th><th>步骤</th><th>分区</th><th>状态</th><th>耗时</th><th>执行摘要</th></tr></thead>
                <tbody>
                  ${lastSchemeRun.steps
                    .map(
                      (st) => `<tr>
                    <td>${st.index}</td>
                    <td class="md3-mono">${esc(st.step)}</td>
                    <td class="md3-mono">${esc(st.partition || '—')}</td>
                    <td>${st.status === 'succeeded' ? '成功' : st.status === 'failed' ? '失败' : '跳过'}</td>
                    <td>${st.elapsedMs} ms</td>
                    <td class="of-setting-sub">${esc(st.summary || st.errorMessage || '')}</td>
                  </tr>`,
                    )
                    .join('')}
                </tbody>
              </table>
              </div>
              <div class="of-super-controls" style="margin-top:8px;">
                <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-result-dir="${esc(lastSchemeRun.outputDir)}">打开管线产物目录</button>
                <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-result-dir="${esc(lastSchemeRun.reportDir)}">打开执行报告目录</button>
              </div>
            </div>`;
        })()}
      </div>
    </div>`
        : ''
    }

    <div class="md3-card">
      <div class="md3-card-header">
        <div>
          <h2 class="md3-card-title">方案命中测试与生效参数</h2>
          <p class="md3-card-desc">用户 &gt; 内置 · 工程 &gt; 方案 &gt; 全局</p>
        </div>
      </div>
      <div class="of-super-controls" style="padding-bottom:12px; border-bottom:1px solid var(--md-sys-color-outline-variant);">
        <label>包特征 <input type="text" class="md3-input md3-mono" data-match-field="features" value="${esc(app.schemeMatchFeatures)}" /></label>
        <label>机型代号 <input type="text" class="md3-input" data-match-field="model" value="${esc(app.schemeMatchModel)}" /></label>
        <label>版本号 <input type="text" class="md3-input" data-match-field="version" value="${esc(app.schemeMatchVersion)}" /></label>
        <button type="button" class="md3-btn md3-btn-tonal" data-action="scheme-match-test">测试方案命中</button>
      </div>
      ${
        app.schemeMatchResult
          ? `
        <div style="margin-top:10px; padding-bottom:12px; border-bottom:1px solid var(--md-sys-color-outline-variant);">
          ${
            app.schemeMatchResult.conflict
              ? `<p class="of-alert-error">检测到多个同优先级方案冲突（${app.schemeMatchResult.candidates.length} 个候选），程序不会自动猜测，导入时将由用户手动选择。</p>`
              : app.schemeMatchResult.selected
                ? `<p>推荐命中：<strong>${esc(app.schemeMatchResult.selected.name)}</strong>（${app.schemeMatchResult.selected.builtin ? '内置' : '用户'} · 特异度 ${app.schemeMatchResult.selected.specificity} · ${esc(app.schemeMatchResult.selected.reason)}）</p>`
                : `<p class="of-setting-sub">当前输入未命中任何方案。</p>`
          }
          ${
            app.schemeMatchResult.candidates.length
              ? `<ul>${app.schemeMatchResult.candidates
                  .map(
                    (c) =>
                      `<li class="of-setting-sub">${esc(c.name)}（${c.builtin ? '内置' : '用户'} · 特异度 ${c.specificity} · ${esc(c.scopeSummary)}）</li>`,
                  )
                  .join('')}</ul>`
              : ''
          }
        </div>
      `
          : ''
      }

      <div class="of-grid-3" style="margin-top:14px;">
        <div class="md3-card-filled" style="padding:14px;">
          <div class="of-setting-label">
            <span>当前生效压缩等级</span>
            ${sourceBadgeHtml(eff.compressionLevel)}
          </div>
          <div style="font-size:20px; font-weight:700; margin-top:6px;">等级 ${eff.compressionLevel.value}</div>
        </div>
        <div class="md3-card-filled" style="padding:14px;">
          <div class="of-setting-label">
            <span>当前生效输出形式</span>
            ${sourceBadgeHtml(eff.outputFormat)}
          </div>
          <div style="font-size:16px; font-weight:700; margin-top:6px;" class="md3-mono">${esc(outputFormatLabel(eff.outputFormat.value))}</div>
        </div>
        <div class="md3-card-filled" style="padding:14px;">
          <div class="of-setting-label">
            <span>打包后解回校验</span>
            ${sourceBadgeHtml(eff.verifyAfterRepack)}
          </div>
          <div style="font-size:16px; font-weight:700; margin-top:6px;">${eff.verifyAfterRepack.value ? '已启用' : '已关闭'}</div>
        </div>
      </div>
    </div>

    <div class="md3-card">
      <div class="md3-card-header">
        <h2 class="md3-card-title">内置管线步骤字典（${stepDict.length} 项）</h2>
      </div>
      <div class="of-table-wrap">
      <table class="of-table">
        <thead>
          <tr>
            <th style="width:190px;">步骤原语 (step)</th>
            <th style="width:250px;">主要参数</th>
            <th>职责说明</th>
          </tr>
        </thead>
        <tbody>
          ${stepDict
            .map(
              (row) => `
            <tr>
              <td class="md3-mono"><strong>${esc(row.name)}</strong></td>
              <td class="md3-mono" style="color:var(--md-sys-color-on-surface-variant);">${esc(row.params)}</td>
              <td>${esc(row.description)}</td>
            </tr>`,
            )
            .join('')}
        </tbody>
      </table>
      </div>
    </div>
  `;
}

export function bindSchemesEvents(app: OmniForgeApp, root: HTMLElement): void {
  const confirmDiscardDraft = (actionLabel: string): boolean => {
    if (!app.isSchemeDraftDirty()) return true;
    return window.confirm(`当前方案存在未保存的编辑草稿，${actionLabel}将丢弃这些修改，确定继续吗？`);
  };

  // Schemes zone actions (Phase 2 Configurable Scheme System)
  root.querySelector('[data-action="scheme-refresh"]')?.addEventListener('click', () => {
    if (app.isSchemeDraftDirty()) {
      app.showNotice('当前方案有未保存草稿，已仅刷新列表并保留草稿。');
    }
    void app.reloadSchemes();
  });
  root.querySelector('[data-action="scheme-import"]')?.addEventListener('click', async () => {
    if (!confirmDiscardDraft('导入并切换到新方案')) return;
    const res = await Backend.importSchemeDialog();
    if (res.error) return app.showError(res.error);
    if (!res.data) return;
    app.showNotice(`已导入用户方案：${res.data.document.meta.name}`);
    await app.reloadSchemes(res.data.id, true);
  });
  root.querySelector('[data-action="scheme-new"]')?.addEventListener('click', () => {
    if (!confirmDiscardDraft('新建方案')) return;
    app.selectedSchemeId = '';
    app.schemeEditorMode = 'form';
    app.schemeStepParamDrafts = {};
    app.schemeDraftDoc = {
      schemaVersion: 1,
      meta: { name: '新建自定义方案', author: 'user', description: '用户自定义改包处理方案' },
      appliesTo: { packageFeatures: ['images/', 'flash_all*.bat'], models: [], versionRange: '' },
      overrides: { layerName: '新建自定义方案', compressionLevel: 6, outputFormat: 'fastboot_tgz' },
      pipeline: [
        { step: 'unpack_package', params: { format: 'auto' } },
        { step: 'repack_package', params: { format: 'fastboot_tgz' } },
        { step: 'verify_by_reunpack' },
      ],
    };
    app.schemeDraftYaml = `schema_version: 1\nmeta:\n  name: 新建自定义方案\n  author: user\n  description: 用户自定义改包处理方案\napplies_to:\n  package_features:\n    - "images/"\n    - "flash_all*.bat"\n  models: []\n  version_range: ""\noverrides:\n  layer_name: 新建自定义方案\n  compression_level: 6\n  output_format: fastboot_tgz\npipeline:\n  - step: unpack_package\n    params:\n      format: auto\n  - step: repack_package\n    params:\n      format: fastboot_tgz\n  - step: verify_by_reunpack\n`;
    app.schemeValidationNotice = '';
    app.schemeValidationError = '';
    app.schemeDryRunReport = null;
    app.render();
  });
  root.querySelectorAll<HTMLButtonElement>('[data-scheme-select]').forEach((btn) => {
    btn.addEventListener('click', () => {
      const nextId = btn.dataset.schemeSelect!;
      if (nextId === app.selectedSchemeId) return;
      if (!confirmDiscardDraft('切换方案')) return;
      app.selectSchemeForEditor(nextId);
      app.render();
    });
  });
  root.querySelectorAll<HTMLButtonElement>('[data-scheme-clone]').forEach((btn) => {
    btn.addEventListener('click', async () => {
      if (!confirmDiscardDraft('克隆并切换到新方案')) return;
      const res = await Backend.cloneBuiltinScheme(btn.dataset.schemeClone!, '');
      if (res.error) return app.showError(res.error);
      if (res.data) {
        app.showNotice(`已复制为用户方案：${res.data.document.meta.name}`);
        await app.reloadSchemes(res.data.id, true);
      }
    });
  });
  root.querySelectorAll<HTMLButtonElement>('[data-scheme-export]').forEach((btn) => {
    btn.addEventListener('click', async () => {
      const res = await Backend.exportSchemeDialog(btn.dataset.schemeExport!);
      if (res.error) return app.showError(res.error);
      if (res.data) app.showNotice(`方案已导出至：${res.data}`);
    });
  });
  root.querySelectorAll<HTMLButtonElement>('[data-scheme-activate]').forEach((btn) => {
    btn.addEventListener('click', async () => {
      const id = btn.dataset.schemeActivate ?? '';
      const res = await Backend.activateScheme(id);
      if (res.error) return app.showError(res.error);
      if (res.data) {
        app.state = res.data;
        app.showNotice(id ? '已激活方案，三层参数即时生效。' : '已取消激活方案，恢复全局设置。');
        await app.reloadSchemes();
      }
    });
  });
  root.querySelectorAll<HTMLButtonElement>('[data-scheme-delete]').forEach((btn) => {
    btn.addEventListener('click', () => {
      app.deletingSchemeId = btn.dataset.schemeDelete!;
      app.render();
    });
  });
  root.querySelector('[data-scheme-delete-cancel]')?.addEventListener('click', () => {
    app.deletingSchemeId = '';
    app.render();
  });
  root.querySelectorAll<HTMLButtonElement>('[data-scheme-delete-confirm]').forEach((btn) => {
    btn.addEventListener('click', async () => {
      const id = btn.dataset.schemeDeleteConfirm!;
      const res = await Backend.deleteUserScheme(id);
      if (res.error) return app.showError(res.error);
      app.deletingSchemeId = '';
      const deletedSelected = app.selectedSchemeId === id;
      if (deletedSelected) {
        app.selectedSchemeId = '';
        app.schemeDraftYaml = '';
        app.schemeDraftDoc = null;
      }
      app.showNotice('已删除用户方案。');
      const boot = await Backend.getBootstrapState();
      if (boot.ok && boot.data) app.state = boot.data;
      await app.reloadSchemes(undefined, deletedSelected);
    });
  });
  const splitCSV = (s: string) =>
    s
      .split(/[,，]/)
      .map((x) => x.trim())
      .filter(Boolean);

  // Live-sync form inputs into app.schemeDraftDoc so background re-renders or theme toggles never wipe unsaved edits
  if (app.schemeEditorMode === 'form' && app.schemeDraftDoc) {
    const syncOverridesInPlace = () => {
      const doc = app.schemeDraftDoc;
      if (!doc) return;
      const compEl = root.querySelector<HTMLInputElement>('[data-sf="compressionLevel"]');
      const outEl = root.querySelector<HTMLSelectElement>('[data-sf="outputFormat"]');
      const compRaw = (compEl?.value ?? '').trim();
      const outFmt = (outEl?.value ?? '').trim();
      const ovr: LayerOverrides = { layerName: doc.meta.name.trim() || doc.overrides?.layerName || '用户方案' };
      if (compRaw !== '' && !Number.isNaN(Number(compRaw))) ovr.compressionLevel = Number(compRaw);
      if (outFmt !== '') ovr.outputFormat = outFmt;
      if (doc.overrides?.verifyAfterRepack !== undefined) {
        ovr.verifyAfterRepack = doc.overrides.verifyAfterRepack;
      }
      doc.overrides =
        ovr.compressionLevel !== undefined || ovr.outputFormat || ovr.verifyAfterRepack !== undefined ? ovr : undefined;
    };

    const bindField = (name: string, apply: (v: string, doc: SchemeDocument) => void) => {
      const el = root.querySelector<HTMLInputElement | HTMLSelectElement>(`[data-sf="${name}"]`);
      const handler = () => {
        if (!app.schemeDraftDoc || !el) return;
        apply(el.value, app.schemeDraftDoc);
      };
      el?.addEventListener?.('input', handler);
      el?.addEventListener?.('change', handler);
    };

    bindField('name', (v, doc) => {
      doc.meta.name = v;
      if (doc.overrides) doc.overrides.layerName = v.trim() || doc.overrides.layerName;
    });
    bindField('author', (v, doc) => {
      doc.meta.author = v;
    });
    bindField('description', (v, doc) => {
      doc.meta.description = v;
    });
    bindField('features', (v, doc) => {
      doc.appliesTo.packageFeatures = splitCSV(v);
    });
    bindField('models', (v, doc) => {
      doc.appliesTo.models = splitCSV(v);
    });
    bindField('versionRange', (v, doc) => {
      doc.appliesTo.versionRange = v;
    });
    bindField('outputFormat', () => syncOverridesInPlace());
    bindField('compressionLevel', () => syncOverridesInPlace());

    root.querySelectorAll<HTMLInputElement>('[data-sf-step-filter]').forEach((inp) => {
      inp?.addEventListener?.('input', () => {
        const idx = Number(inp.dataset.sfStepFilter);
        const step = app.schemeDraftDoc?.pipeline[idx];
        if (!step) return;
        const list = splitCSV(inp.value);
        step.filter = list.length ? list : undefined;
      });
    });
    root.querySelectorAll<HTMLInputElement>('[data-sf-step-params]').forEach((inp) => {
      inp?.addEventListener?.('input', () => {
        const idx = Number(inp.dataset.sfStepParams);
        if (!app.schemeStepParamDrafts) app.schemeStepParamDrafts = {};
        app.schemeStepParamDrafts[idx] = inp.value;
        const step = app.schemeDraftDoc?.pipeline[idx];
        if (!step) return;
        const raw = inp.value.trim();
        if (!raw) {
          step.params = undefined;
          return;
        }
        try {
          const parsed = JSON.parse(raw);
          if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) {
            step.params = parsed as Record<string, unknown>;
          }
        } catch {
          // Keep raw text in schemeStepParamDrafts while user is typing partial JSON
        }
      });
    });
  }

  const collectFormDoc = (): { doc: SchemeDocument | null; error: string } => {
    if (!app.schemeDraftDoc) return { doc: null, error: '' };
    const doc: SchemeDocument = JSON.parse(JSON.stringify(app.schemeDraftDoc)) as SchemeDocument;
    let error = '';
    if (app.schemeEditorMode === 'form') {
      const val = (name: string) =>
        root.querySelector<HTMLInputElement | HTMLSelectElement>(`[data-sf="${name}"]`)?.value ?? '';
      const nameEl = root.querySelector<HTMLInputElement>('[data-sf="name"]');
      const nameVal = (nameEl ? nameEl.value : doc.meta.name).trim();
      doc.meta.name = nameVal;
      if (!nameVal && !error) {
        error = '方案名称（必填）不能为空。';
      }
      doc.meta.author = val('author').trim() || 'user';
      doc.meta.description = val('description').trim();
      doc.appliesTo.packageFeatures = splitCSV(val('features'));
      doc.appliesTo.models = splitCSV(val('models'));
      doc.appliesTo.versionRange = val('versionRange').trim();
      const compRaw = val('compressionLevel').trim();
      const outFmt = val('outputFormat').trim();
      const ovr: LayerOverrides = { layerName: doc.meta.name };
      if (compRaw !== '') ovr.compressionLevel = Number(compRaw);
      if (outFmt !== '') ovr.outputFormat = outFmt;
      if (doc.overrides?.verifyAfterRepack !== undefined) {
        ovr.verifyAfterRepack = doc.overrides.verifyAfterRepack;
      }
      doc.overrides =
        ovr.compressionLevel !== undefined || ovr.outputFormat || ovr.verifyAfterRepack !== undefined ? ovr : undefined;
      root.querySelectorAll<HTMLInputElement>('[data-sf-step-filter]').forEach((inp) => {
        const idx = Number(inp.dataset.sfStepFilter);
        if (doc.pipeline[idx]) {
          const list = splitCSV(inp.value);
          doc.pipeline[idx].filter = list.length ? list : undefined;
        }
      });
      root.querySelectorAll<HTMLInputElement>('[data-sf-step-params]').forEach((inp) => {
        const idx = Number(inp.dataset.sfStepParams);
        if (!doc.pipeline[idx]) return;
        const raw = inp.value.trim();
        if (!raw) {
          doc.pipeline[idx].params = undefined;
        } else {
          try {
            const parsed = JSON.parse(raw);
            if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) {
              doc.pipeline[idx].params = parsed as Record<string, unknown>;
            } else if (!error) {
              error = `第 ${idx + 1} 步（${doc.pipeline[idx].step}）参数 JSON 必须为对象（例如 {"key": "val"}）。`;
            }
          } catch (err) {
            if (!error) {
              const msg = err instanceof Error ? err.message : String(err);
              error = `第 ${idx + 1} 步（${doc.pipeline[idx].step}）参数 JSON 语法有误：${msg}`;
            }
          }
        }
      });
    }
    return { doc, error };
  };

  const syncActiveSchemeYaml = async (): Promise<string | null> => {
    if (app.schemeEditorMode === 'form') {
      const { doc, error } = collectFormDoc();
      if (error) {
        app.schemeValidationError = error;
        app.schemeValidationNotice = '';
        app.render();
        return null;
      }
      if (!doc) return app.schemeDraftYaml;
      app.schemeDraftDoc = doc;
      app.schemeStepParamDrafts = {};
      const fmtRes = await Backend.formatSchemeDocumentYAML(doc);
      if (!fmtRes.ok || !fmtRes.data) {
        app.schemeValidationError = fmtRes.error
          ? `[${fmtRes.error.code}] ${fmtRes.error.userMessage}`
          : '格式化方案 YAML 失败。';
        app.schemeValidationNotice = '';
        app.render();
        return null;
      }
      app.schemeDraftYaml = fmtRes.data;
    }
    return app.schemeDraftYaml;
  };

  root.querySelector('[data-action="scheme-add-step"]')?.addEventListener('click', () => {
    const { doc, error } = collectFormDoc();
    if (error) {
      app.schemeValidationError = error;
      app.schemeValidationNotice = '';
      app.render();
      return;
    }
    if (!doc) return;
    const sel = root.querySelector<HTMLSelectElement>('[data-sf-add-step-select]');
    const stepName = sel?.value || 'repack_image';
    doc.pipeline.push({ step: stepName });
    app.schemeDraftDoc = doc;
    app.schemeStepParamDrafts = {};
    app.schemeValidationError = '';
    app.render();
  });
  root.querySelectorAll<HTMLButtonElement>('[data-sf-step-up]').forEach((btn) => {
    btn.addEventListener('click', () => {
      const { doc, error } = collectFormDoc();
      if (error) {
        app.schemeValidationError = error;
        app.schemeValidationNotice = '';
        app.render();
        return;
      }
      const idx = Number(btn.dataset.sfStepUp);
      if (!doc || idx <= 0 || idx >= doc.pipeline.length) return;
      [doc.pipeline[idx - 1], doc.pipeline[idx]] = [doc.pipeline[idx], doc.pipeline[idx - 1]];
      app.schemeDraftDoc = doc;
      app.schemeStepParamDrafts = {};
      app.schemeValidationError = '';
      app.render();
    });
  });
  root.querySelectorAll<HTMLButtonElement>('[data-sf-step-down]').forEach((btn) => {
    btn.addEventListener('click', () => {
      const { doc, error } = collectFormDoc();
      if (error) {
        app.schemeValidationError = error;
        app.schemeValidationNotice = '';
        app.render();
        return;
      }
      const idx = Number(btn.dataset.sfStepDown);
      if (!doc || idx < 0 || idx >= doc.pipeline.length - 1) return;
      [doc.pipeline[idx], doc.pipeline[idx + 1]] = [doc.pipeline[idx + 1], doc.pipeline[idx]];
      app.schemeDraftDoc = doc;
      app.schemeStepParamDrafts = {};
      app.schemeValidationError = '';
      app.render();
    });
  });
  root.querySelectorAll<HTMLButtonElement>('[data-sf-step-del]').forEach((btn) => {
    btn.addEventListener('click', () => {
      const { doc, error } = collectFormDoc();
      if (error) {
        app.schemeValidationError = error;
        app.schemeValidationNotice = '';
        app.render();
        return;
      }
      const idx = Number(btn.dataset.sfStepDel);
      if (!doc || idx < 0 || idx >= doc.pipeline.length) return;
      doc.pipeline.splice(idx, 1);
      app.schemeDraftDoc = doc;
      app.schemeStepParamDrafts = {};
      app.schemeValidationError = '';
      app.render();
    });
  });

  root.querySelectorAll<HTMLButtonElement>('[data-scheme-editor-mode]').forEach((btn) => {
    btn.addEventListener('click', async () => {
      const nextMode = btn.dataset.schemeEditorMode as 'form' | 'yaml';
      if (nextMode === app.schemeEditorMode) return;
      if (app.schemeEditorMode === 'form' && nextMode === 'yaml') {
        const synced = await syncActiveSchemeYaml();
        if (synced === null) return;
      } else if (app.schemeEditorMode === 'yaml' && nextMode === 'form') {
        const valRes = await Backend.validateSchemeYAML(app.schemeDraftYaml);
        if (!valRes.ok || !valRes.data) {
          app.schemeValidationError = valRes.error
            ? `[${valRes.error.code}] ${valRes.error.userMessage}`
            : 'YAML 校验未通过，请修正后再切换至表单模式。';
          app.schemeValidationNotice = '';
          app.render();
          return;
        }
        app.schemeDraftDoc = valRes.data;
        app.schemeStepParamDrafts = {};
      }
      app.schemeEditorMode = nextMode;
      app.schemeValidationError = '';
      app.schemeValidationNotice = '';
      app.render();
    });
  });
  root.querySelector<HTMLTextAreaElement>('[data-scheme-yaml]')?.addEventListener('input', (ev) => {
    app.schemeDraftYaml = (ev.currentTarget as HTMLTextAreaElement).value;
  });
  root.querySelector('[data-action="scheme-validate-yaml"]')?.addEventListener('click', async () => {
    const res = await Backend.validateSchemeYAML(app.schemeDraftYaml);
    if (!res.ok || !res.data) {
      app.schemeValidationError = res.error ? `[${res.error.code}] ${res.error.userMessage}` : 'YAML 校验未通过。';
      app.schemeValidationNotice = '';
    } else {
      app.schemeDraftDoc = res.data;
      app.schemeValidationError = '';
      app.schemeValidationNotice = `校验通过：${res.data.meta.name}（schema_version=${res.data.schemaVersion}，${res.data.pipeline.length} 个顶层步骤）。`;
    }
    app.render();
  });
  root.querySelector('[data-action="scheme-save-yaml"]')?.addEventListener('click', async () => {
    await app.busyOps.run('scheme:save', async () => {
      const res = await Backend.saveUserSchemeYAML(app.selectedSchemeId, app.schemeDraftYaml);
      if (!res.ok || !res.data) {
        app.schemeValidationError = res.error ? `[${res.error.code}] ${res.error.userMessage}` : '保存方案失败。';
        app.schemeValidationNotice = '';
        app.render();
        return;
      }
      const savedMsg = `已保存用户方案：${res.data.document.meta.name}`;
      const boot = await Backend.getBootstrapState();
      if (boot.ok && boot.data) app.state = boot.data;
      await app.reloadSchemes(res.data.id);
      app.schemeValidationError = '';
      app.schemeValidationNotice = savedMsg;
      app.showNotice(savedMsg);
    });
  });
  root.querySelector('[data-action="scheme-save-form"]')?.addEventListener('click', async () => {
    await app.busyOps.run('scheme:save', async () => {
      const { doc, error } = collectFormDoc();
      if (error) {
        app.schemeValidationError = error;
        app.schemeValidationNotice = '';
        app.render();
        return;
      }
      if (!doc) return;
      app.schemeStepParamDrafts = {};
      const res = await Backend.saveUserSchemeDocument(app.selectedSchemeId, doc);
      if (!res.ok || !res.data) {
        app.schemeValidationError = res.error ? `[${res.error.code}] ${res.error.userMessage}` : '保存方案失败。';
        app.schemeValidationNotice = '';
        app.render();
        return;
      }
      const savedMsg = `已保存用户方案：${res.data.document.meta.name}`;
      const boot = await Backend.getBootstrapState();
      if (boot.ok && boot.data) app.state = boot.data;
      await app.reloadSchemes(res.data.id);
      app.schemeValidationError = '';
      app.schemeValidationNotice = savedMsg;
      app.showNotice(savedMsg);
    });
  });
  root.querySelectorAll<HTMLInputElement>('[data-dryrun-field]').forEach((inp) => {
    inp.addEventListener('input', () => {
      const k = inp.dataset.dryrunField;
      if (k === 'model') app.schemeDryRunModel = inp.value;
      else if (k === 'version') app.schemeDryRunVersion = inp.value;
      else if (k === 'partitions') app.schemeDryRunPartitions = inp.value;
    });
  });
  root.querySelector('[data-action="scheme-dryrun"]')?.addEventListener('click', async () => {
    const rawYaml = await syncActiveSchemeYaml();
    if (rawYaml === null) return;
    const parts = app.schemeDryRunPartitions
      .split(/[,，]/)
      .map((s) => s.trim())
      .filter(Boolean);
    const res = await Backend.dryRunScheme(rawYaml, {
      packagePath: 'C:/ROM/sample_fastboot.tgz',
      model: app.schemeDryRunModel.trim(),
      version: app.schemeDryRunVersion.trim(),
      partitions: parts,
      outputDir: app.state?.settings.paths.projectsDir ?? 'C:/OmniForge/out',
    });
    if (!res.ok || !res.data) {
      app.schemeValidationError = res.error ? `[${res.error.code}] ${res.error.userMessage}` : '干跑校验失败。';
      app.schemeDryRunReport = null;
    } else {
      app.schemeValidationError = '';
      app.schemeDryRunReport = res.data;
    }
    app.render();
  });
  root.querySelectorAll<HTMLInputElement>('[data-match-field]').forEach((inp) => {
    inp.addEventListener('input', () => {
      const k = inp.dataset.matchField;
      if (k === 'features') app.schemeMatchFeatures = inp.value;
      else if (k === 'model') app.schemeMatchModel = inp.value;
      else if (k === 'version') app.schemeMatchVersion = inp.value;
    });
  });
  root.querySelector('[data-action="scheme-match-test"]')?.addEventListener('click', async () => {
    const feats = app.schemeMatchFeatures
      .split(/[,，]/)
      .map((s) => s.trim())
      .filter(Boolean);
    const res = await Backend.matchSchemes({
      packageFeatures: feats,
      model: app.schemeMatchModel.trim(),
      version: app.schemeMatchVersion.trim(),
    });
    if (res.error) return app.showError(res.error);
    app.schemeMatchResult = res.data ?? null;
    app.render();
  });

  // Scheme Pipeline Runner actions (Batch 69)
  root.querySelector('[data-action="scheme-pick-input"]')?.addEventListener('click', async () => {
    const picked = await Backend.pickSchemeInputFile();
    if (picked.error) return app.showError(picked.error);
    if (picked.data) {
      app.schemeRunInputPath = picked.data;
      app.render();
    }
  });
  root.querySelectorAll<HTMLInputElement>('[data-schemerun-field]').forEach((inp) => {
    inp.addEventListener('input', () => {
      const k = inp.dataset.schemerunField;
      if (k === 'model') app.schemeRunModel = inp.value;
      else if (k === 'version') app.schemeRunVersion = inp.value;
      else if (k === 'partitions') app.schemeRunPartitions = inp.value;
    });
  });
  root.querySelector('[data-action="scheme-run-pipeline"]')?.addEventListener('click', async () => {
    await app.busyOps.run('scheme:run', async () => {
      const rawYaml = await syncActiveSchemeYaml();
      if (rawYaml === null) return;
      const trimmedYaml = rawYaml.trim();
      const targetSchemeId = app.selectedSchemeId || '';
      const executeRun = async (confirmRunCommand: boolean, approvedCommandHashes?: string[]) => {
        const parts = app.schemeRunPartitions
          .split(/[,，]/)
          .map((s) => s.trim())
          .filter(Boolean);
        const res = await Backend.runSchemePipeline({
          schemeId: targetSchemeId || undefined,
          rawYaml: trimmedYaml || undefined,
          packagePath: app.schemeRunInputPath,
          model: app.schemeRunModel.trim() || undefined,
          version: app.schemeRunVersion.trim() || undefined,
          partitions: parts.length ? parts : undefined,
          outputRoot: app.unpackOutputRoot || undefined,
          confirmRunCommand,
          approvedCommandHashes,
        });
        if (res.error) app.showError(res.error);
      };

      if (typeof Backend.inspectSchemeRunCommandsDetailed === 'function') {
        const det = await Backend.inspectSchemeRunCommandsDetailed(targetSchemeId, trimmedYaml);
        if (det.error) {
          app.showError(det.error);
          return;
        }
        if (det.data && det.data.commands.length > 0) {
          const pairs = app.approvedRunCommandPairs;
          const allApproved = det.data.commands.every((c) => pairs?.has(`${det.data!.schemeHash}:${c.hash}`));
          const hashes = det.data.commands.map((c) => c.hash);
          if (allApproved) {
            await executeRun(true, hashes);
            return;
          }
          app.pendingCmdConfirmModal = {
            title: `核对方案外部命令（${det.data.commands.length} 条）`,
            inspection: det.data,
            onConfirm: async (approved) => {
              await app.busyOps.run('scheme:run', async () => {
                await executeRun(true, approved);
              });
            },
          };
          app.render();
          return;
        }
      } else if (typeof Backend.inspectSchemeRunCommands === 'function') {
        const cmdCheck = await Backend.inspectSchemeRunCommands(targetSchemeId, trimmedYaml);
        if (cmdCheck.error) {
          app.showError(cmdCheck.error);
          return;
        }
        if (cmdCheck.data && cmdCheck.data.length > 0) {
          const listText = cmdCheck.data.map((c, idx) => `${idx + 1}. ${c}`).join('\n');
          const ok = window.confirm(
            `⚠️ 安全确认：该方案包含 ${cmdCheck.data.length} 条本地外部命令（run_command），将在本机执行：\n\n${listText}\n\n确认执行吗？`,
          );
          if (!ok) {
            app.showNotice('已取消执行包含外部命令（run_command）的方案。');
            return;
          }
          await executeRun(true);
          return;
        }
      }
      await executeRun(false);
    });
  });
  // G2: Multi-firmware batch scheme runner
  root.querySelector('[data-action="scheme-batch-run"]')?.addEventListener('click', async () => {
    const targetSchemeId = app.selectedSchemeId;
    if (!targetSchemeId) return;
    const savedEntry = app.schemes.find((s) => s.id === targetSchemeId);
    if (savedEntry && app.schemeDraftYaml.trim() && app.schemeDraftYaml.trim() !== savedEntry.rawYaml.trim()) {
      app.showError({
        code: 'OF-1002',
        userMessage: '当前方案编辑器存在未保存修改；批量执行仅读取已保存方案，请先保存方案后再批量运行。',
      });
      return;
    }
    await app.busyOps.run('scheme:run', async () => {
      const executeBatch = async (confirmRunCommand: boolean, approvedHashes: string[] = []) => {
        const picked = await Backend.pickMultipleSchemeInputs();
        if (picked.error) return app.showError(picked.error);
        if (!picked.data?.length) return;
        const outRoot = app.unpackOutputRoot || app.state?.settings.paths.projectsDir || '';
        const res =
          typeof Backend.runSchemeBatchFoldersConfirmed === 'function'
            ? await Backend.runSchemeBatchFoldersConfirmed(
                targetSchemeId,
                picked.data,
                outRoot,
                confirmRunCommand,
                approvedHashes,
              )
            : await Backend.runSchemeBatchFolders(targetSchemeId, picked.data, outRoot);
        if (res.error) return app.showError(res.error);
        app.showNotice(`已提交多固件批量方案执行任务（${picked.data.length} 份固件）`);
      };

      if (typeof Backend.inspectSchemeRunCommandsDetailed === 'function') {
        const det = await Backend.inspectSchemeRunCommandsDetailed(targetSchemeId, '');
        if (det.error) {
          app.showError(det.error);
          return;
        }
        if (det.data && det.data.commands.length > 0) {
          const pairs = app.approvedRunCommandPairs;
          const allApproved = det.data.commands.every((c) => pairs?.has(`${det.data!.schemeHash}:${c.hash}`));
          const hashes = det.data.commands.map((c) => c.hash);
          if (allApproved) {
            await executeBatch(true, hashes);
            return;
          }
          app.pendingCmdConfirmModal = {
            title: `核对批量方案外部命令（${det.data.commands.length} 条）`,
            inspection: det.data,
            onConfirm: async (approved) => {
              await app.busyOps.run('scheme:run', async () => {
                await executeBatch(true, approved);
              });
            },
          };
          app.render();
          return;
        }
      } else if (typeof Backend.inspectSchemeRunCommands === 'function') {
        const cmdCheck = await Backend.inspectSchemeRunCommands(targetSchemeId, '');
        if (cmdCheck.error) {
          app.showError(cmdCheck.error);
          return;
        }
        if (cmdCheck.data && cmdCheck.data.length > 0) {
          const listText = cmdCheck.data.map((c, idx) => `${idx + 1}. ${c}`).join('\n');
          const ok = window.confirm(
            `⚠️ 安全确认：所选批量方案包含 ${cmdCheck.data.length} 条本地外部命令（run_command），将对每份固件在本机执行：\n\n${listText}\n\n确认继续吗？`,
          );
          if (!ok) {
            app.showNotice('已取消执行包含外部命令（run_command）的批量方案。');
            return;
          }
          await executeBatch(true);
          return;
        }
      }
      await executeBatch(false);
    });
  });

  // Schemes 3-tier priority project temporary override toggle
  const updateDemoOverrides = async () => {
    const activeScheme = app.schemes.find((item) => item.active)?.document.overrides ?? null;
    const scheme: LayerOverrides | null =
      activeScheme ?? (app.demoSchemeEnabled ? (app.state?.builtinScheme ?? null) : null);
    const project: LayerOverrides | null = app.demoProjectEnabled
      ? {
          layerName: '当前工程临时覆盖',
          compressionLevel: 1,
        }
      : null;
    const res = await Backend.setLayerOverrides(scheme, project);
    if (res.ok && res.data && app.state) {
      app.state.effective = res.data;
      app.render();
    } else if (res.error) {
      app.showError(res.error);
    }
  };

  root.querySelector<HTMLInputElement>('[data-role="demo-scheme"]')?.addEventListener('change', (ev) => {
    app.demoSchemeEnabled = (ev.target as HTMLInputElement).checked;
    void updateDemoOverrides();
  });
  root.querySelector<HTMLInputElement>('[data-role="demo-project"]')?.addEventListener('change', (ev) => {
    app.demoProjectEnabled = (ev.target as HTMLInputElement).checked;
    void updateDemoOverrides();
  });
}
