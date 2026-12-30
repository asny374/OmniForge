import { linkedRows } from './propLinks';
import { Backend } from '../bridge/backend';
import type {
  ApiResponse,
  PartitionWorkTreeSummary,
  PropEdit,
  PropQuickPreset,
  PropRow,
  PropSnapshot,
  RecipePropEditRule,
} from '../types/models';
import { escapeHtml as esc, ReusableLogViewer } from './LogViewer';

const pageSize = 25;
const blank = (): PropEdit => ({ line: 0, key: '', value: '', delete: false });

interface PropPresetTemplate {
  id: string;
  label: string;
  key: string;
  value: string;
  desc?: string;
  custom?: boolean;
}

const CUSTOM_PROP_PRESETS_KEY = 'of_custom_prop_presets';

function loadCustomPropPresets(): PropPresetTemplate[] {
  try {
    if (typeof localStorage === 'undefined') return [];
    const raw = localStorage.getItem(CUSTOM_PROP_PRESETS_KEY);
    if (!raw) return [];
    const parsed = JSON.parse(raw);
    if (!Array.isArray(parsed)) return [];
    return parsed
      .filter((x): x is PropPresetTemplate => Boolean(x && typeof x.id === 'string' && typeof x.key === 'string'))
      .map((x) => ({
        id: x.id,
        label: String(x.label || x.key),
        key: String(x.key),
        value: String(x.value ?? ''),
        desc: x.desc ? String(x.desc) : '',
        custom: true,
      }));
  } catch {
    return [];
  }
}

function saveCustomPropPresets(list: PropPresetTemplate[]): void {
  try {
    if (typeof localStorage === 'undefined') return;
    localStorage.setItem(CUSTOM_PROP_PRESETS_KEY, JSON.stringify(list));
  } catch {
    // Ignore storage restrictions
  }
}

const PROP_PRESET_TEMPLATES: PropPresetTemplate[] = [
  { id: 'usb-adb', label: 'USB / ADB 调试', key: 'persist.sys.usb.config', value: 'mtp,adb' },
  { id: 'ro-debuggable', label: '系统调试标志', key: 'ro.debuggable', value: '1' },
  { id: 'miui-region', label: '小米区域码 (CN)', key: 'ro.miui.region', value: 'CN' },
  { id: 'timezone', label: '东八区时区', key: 'persist.sys.timezone', value: 'Asia/Shanghai' },
  { id: 'default-fps', label: '默认 120Hz 高刷', key: 'ro.vendor.display.default_fps', value: '120' },
  { id: 'bootanim-mute', label: '静音开机动画', key: 'persist.sys.bootanim.audio', value: '0' },
];

function valueLabel(value: string | null): string {
  return value === null ? '（无此项）' : JSON.stringify(value);
}

export class PropEditor {
  private container: HTMLElement | null = null;
  private latestWorkTree = '';
  private workTree = '';
  private workTrees: PartitionWorkTreeSummary[] = [];
  private discoveredFiles: string[] = [];
  private discoveredForTree = '';
  private onAddRecipeProp?: (rule: RecipePropEditRule, workTree: string) => void;
  private snapshot: PropSnapshot | null = null;
  private draft = blank();
  private query = '';
  private page = 0;
  private revision = 0;
  private busy = false;
  private auditOpen = false;
  private error = '';
  private notice = '';
  private viewer = new ReusableLogViewer({ sourceLabel: '工程属性修改记录' });

  private links: string[][] = [];
  private saved: PropEdit | null = null;
  private linkPage = 0;
  private customPresets: PropPresetTemplate[] = loadCustomPropPresets();
  private presetLabelDraft = '';
  private quickSuites: PropQuickPreset[] = [];
  private quickSuitesLoaded = false;

  public resetCustomPresets(): void {
    this.customPresets = [];
    this.presetLabelDraft = '';
    try {
      if (typeof localStorage !== 'undefined') {
        localStorage.removeItem(CUSTOM_PROP_PRESETS_KEY);
      }
    } catch {
      // Ignore storage restrictions
    }
  }

  private showLinks(): void {
    const box = this.container?.querySelector<HTMLElement>('[data-prop-links]');
    const data = this.snapshot;
    if (!box || !data) return;
    const saved = !this.draft.key && !this.draft.line ? this.saved : null;
    const edit = saved ?? this.draft;
    if (!edit.key) {
      box.innerHTML = '';
      return;
    }
    const line = edit.delete ? 0 : edit.line;
    const matches = linkedRows(data.properties, edit.key, line, this.links);
    if (!matches.length) {
      box.innerHTML = '';
      return;
    }
    const count = Math.ceil(matches.length / 10);
    this.linkPage = Math.min(this.linkPage, count - 1);
    const rows = matches.slice(this.linkPage * 10, this.linkPage * 10 + 10);
    const original = data.properties.find((row) => row.line === line);
    const dirty = !saved && (!original || original.value !== edit.value);
    const disabled = this.busy || dirty ? 'disabled' : '';
    box.innerHTML = `<div class="md3-card-filled">
      <strong>联动提醒 · 本文件有 ${matches.length} 行需要核对</strong>
      <p class="of-prop-path">${saved ? (edit.delete ? '已删除' : '已保存') : '当前属性'} <code>${esc(edit.key)}</code>
      ${!saved && original ? ' · 原值 ' + esc(valueLabel(original.value)) : ''}</p>
      <p class="of-setting-sub">关联值可能采用不同格式。仅保存当前行，其他行保持原样。${dirty ? '保存后可逐行打开核对。' : ''}</p>
      <div class="of-super-partitions"><table class="of-table of-prop-table">
        <thead><tr><th>关联依据</th><th>属性名</th><th>当前值</th><th>行号</th></tr></thead>
        <tbody>${rows
          .map(
            (row) => `<tr><td>${esc(row.reason)}</td><td>${esc(row.key)}</td>
          <td>${esc(valueLabel(row.value))}</td><td><button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-related="${row.line}" ${disabled}>编辑第 ${row.line} 行</button></td></tr>`,
          )
          .join('')}</tbody>
      </table></div>
      ${
        count > 1
          ? `<div class="of-super-controls"><button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-shift="-1" ${this.linkPage === 0 ? 'disabled' : ''}>上一页</button>
      ${this.linkPage + 1} / ${count}<button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-shift="1" ${this.linkPage + 1 === count ? 'disabled' : ''}>下一页</button></div>`
          : ''
      }
    </div>`;
    box.querySelectorAll<HTMLButtonElement>('[data-shift]').forEach(
      (b) =>
        (b.onclick = () => {
          this.linkPage += Number(b.dataset.shift);
          this.showLinks();
        }),
    );
    box.querySelectorAll<HTMLButtonElement>('[data-related]').forEach(
      (b) =>
        (b.onclick = () => {
          const row = data.properties.find((item) => item.line === Number(b.dataset.related));
          if (!row || dirty || this.busy) return;
          this.query = '';
          this.page = Math.floor(data.properties.indexOf(row) / pageSize);
          this.selectRow(row);
        }),
    );
  }

  private selectRow(row: PropRow): void {
    this.saved = null;
    this.linkPage = 0;
    this.draft = { ...row, delete: false };
    this.render();
    this.container?.querySelector<HTMLInputElement>('[data-prop-form="edit"] [name="value"]')?.focus();
  }

  /**
   * Returns recently recorded revision edits from the currently open snapshot
   * so Recipe Capture can import them in one click.
   */
  public getSnapshotPropRules(): { workTree: string; rules: RecipePropEditRule[] } | null {
    if (!this.snapshot || !this.workTree) return null;
    const rel = this.relativePropPath(this.snapshot.path);
    const byKey = new Map<string, RecipePropEditRule>();
    for (const rev of this.snapshot.history) {
      for (const ch of rev.changes) {
        if (ch.after === null) {
          byKey.set(ch.key, { file: rel, key: ch.key, delete: true });
        } else {
          byKey.set(ch.key, { file: rel, key: ch.key, value: ch.after, delete: false });
        }
      }
    }
    return { workTree: this.workTree, rules: Array.from(byKey.values()) };
  }

  private relativePropPath(fullOrRel: string): string {
    const normFull = fullOrRel.replace(/\\/g, '/');
    const normTree = this.workTree.replace(/\\/g, '/').replace(/\/+$/, '');
    if (normTree && normFull.toLowerCase().startsWith(normTree.toLowerCase() + '/')) {
      return normFull.slice(normTree.length + 1);
    }
    return normFull.split('/').pop() || 'build.prop';
  }

  mount(
    container: HTMLElement,
    latestWorkTree: string,
    links: string[][] = [],
    workTrees: PartitionWorkTreeSummary[] = [],
    onAddRecipeProp?: (rule: RecipePropEditRule, workTree: string) => void,
    forceSwitchWorkTree = false,
  ): void {
    const prevWorkTrees = this.workTrees;
    const wasManagedWorkTree = Boolean(this.workTree && prevWorkTrees.some((w) => w.workTree === this.workTree));
    const stillManagedWorkTree = Boolean(this.workTree && workTrees.some((w) => w.workTree === this.workTree));
    const deletedManagedWorkTree = wasManagedWorkTree && !stillManagedWorkTree;

    this.links = links;
    this.container = container;
    this.workTrees = workTrees;
    this.onAddRecipeProp = onAddRecipeProp;
    const prevLatest = this.latestWorkTree;
    this.latestWorkTree = latestWorkTree;

    if (deletedManagedWorkTree || (prevLatest && !latestWorkTree && this.workTree === prevLatest)) {
      this.workTree = latestWorkTree || '';
      this.snapshot = null;
      this.auditOpen = false;
      this.draft = blank();
      this.discoveredFiles = [];
      this.discoveredForTree = '';
      this.error = '';
      this.notice = '';
    } else if (
      (forceSwitchWorkTree ||
        !this.workTree ||
        (prevLatest && prevLatest !== latestWorkTree && this.workTree === prevLatest)) &&
      latestWorkTree
    ) {
      if (this.workTree !== latestWorkTree) {
        this.workTree = latestWorkTree;
        this.snapshot = null;
        this.auditOpen = false;
        this.draft = blank();
        this.discoveredFiles = [];
        this.discoveredForTree = '';
      }
    }

    this.render();
    if (!this.quickSuitesLoaded) {
      this.quickSuitesLoaded = true;
      void Backend.listPropQuickPresets?.()
        .then((res) => {
          if (res?.ok && res.data?.length) {
            this.quickSuites = res.data;
            this.render();
          } else {
            this.quickSuitesLoaded = false;
          }
        })
        .catch(() => {
          this.quickSuitesLoaded = false;
        });
    }
    if (this.workTree && this.discoveredForTree !== this.workTree) {
      void this.discoverPropFiles(true);
    }
  }

  private async discoverPropFiles(autoOpenFirst: boolean, allowWhileBusy = false): Promise<void> {
    const tree = this.workTree;
    if (!tree) return;
    this.discoveredForTree = tree;
    try {
      const res = await Backend.listPropFiles(tree);
      if (this.workTree !== tree) return;
      if (!res.ok || !res.data) {
        this.discoveredFiles = [];
        this.render();
        return;
      }
      this.discoveredFiles = res.data;
      if (autoOpenFirst && !this.snapshot && res.data.length > 0) {
        const firstFile = res.data[0];
        const readRes = await Backend.readProp(tree, firstFile);
        if (this.workTree !== tree || this.snapshot || (!allowWhileBusy && this.busy)) return;
        if (readRes.ok && readRes.data) {
          this.load(readRes.data, true);
        } else {
          this.error = readRes.error?.userMessage ?? '自动打开属性文件失败，请选择其他文件。';
        }
      }
    } catch (err) {
      if (this.workTree !== tree) return;
      this.discoveredFiles = [];
      this.error = err instanceof Error ? err.message : String(err);
    }
    this.render();
  }

  private renderRowsHtml(data: PropSnapshot): {
    html: string;
    totalFiltered: number;
    lastPage: number;
    visible: PropRow[];
  } {
    const keyword = this.query.trim().toLowerCase();
    const rows = data.properties.filter(
      (row) => !keyword || row.key.toLowerCase().includes(keyword) || row.value.toLowerCase().includes(keyword),
    );
    const lastPage = Math.max(0, Math.ceil(rows.length / pageSize) - 1);
    this.page = Math.max(0, Math.min(lastPage, this.page));
    const visible = rows.slice(this.page * pageSize, (this.page + 1) * pageSize);
    const disabled = this.busy ? 'disabled' : '';
    const html =
      visible
        .map(
          (row) => `
      <tr>
        <td class="md3-mono">${esc(row.key)}</td>
        <td class="md3-mono">${esc(row.value)}</td>
        <td>${row.line}</td>
        <td><button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-prop-line="${row.line}" ${disabled}>编辑</button></td>
      </tr>`,
        )
        .join('') || '<tr><td colspan="4">没有匹配的属性。</td></tr>';
    return { html, totalFiltered: rows.length, lastPage, visible };
  }

  private render(): void {
    if (!this.container?.isConnected) return;
    const data = this.snapshot;
    const disabled = this.busy ? 'disabled' : '';
    const tableData = data ? this.renderRowsHtml(data) : null;
    const currentRel = data ? this.relativePropPath(data.path) : '';

    this.container.innerHTML = `
      <div class="md3-card-header">
        <div>
          <h2 class="md3-card-title">属性编辑</h2>
          <p class="md3-card-desc">build.prop / prop.default · 联动核对 · 历史回退</p>
        </div>
        <div class="of-super-controls">
          ${
            this.workTrees.length
              ? `
            <select class="md3-input" data-prop-wt-select ${disabled} aria-label="选择已解包分区">
              <option value="">选择已解包分区…</option>
              ${this.workTrees.map((w) => `<option value="${esc(w.workTree)}" ${w.workTree === this.workTree ? 'selected' : ''}>${esc(w.partition || '分区')} · ${esc(w.projectName)} (${esc(w.filesystem)})</option>`).join('')}
            </select>`
              : ''
          }
          <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-prop-action="project" ${disabled}>手动选目录</button>
          <button type="button" class="md3-btn md3-btn-filled md3-btn-sm" data-prop-action="open" ${disabled}>浏览其他 .prop</button>
        </div>
      </div>

      ${this.workTree ? `<p class="of-setting-sub of-prop-path">当前分区：${esc(this.workTree)}</p>` : ''}

      ${
        this.discoveredFiles.length
          ? `
        <div class="of-super-controls" style="margin:6px 0 8px;">
          <span class="of-setting-sub">发现 ${this.discoveredFiles.length} 个属性文件：</span>
          ${this.discoveredFiles
            .slice(0, 12)
            .map(
              (rel) => `
            <button type="button" class="md3-btn ${currentRel === rel ? 'md3-btn-filled' : 'md3-btn-tonal'} md3-btn-sm md3-mono" data-prop-quick="${esc(rel)}" ${disabled}>${esc(rel)}</button>
          `,
            )
            .join('')}
          ${
            this.discoveredFiles.length > 12
              ? `
            <select class="md3-input md3-mono" data-prop-quick-select ${disabled}>
              <option value="">更多属性文件 (${this.discoveredFiles.length - 12})…</option>
              ${this.discoveredFiles
                .slice(12)
                .map(
                  (rel) => `<option value="${esc(rel)}" ${currentRel === rel ? 'selected' : ''}>${esc(rel)}</option>`,
                )
                .join('')}
            </select>`
              : ''
          }
        </div>`
          : this.workTree
            ? '<p class="of-setting-sub">该分区工作树中未自动扫描到 *.prop 文件，可点击「浏览其他 .prop」手动选择。</p>'
            : ''
      }

      ${this.error ? `<p class="of-alert-error" role="alert">${esc(this.error)}</p>` : ''}
      ${this.notice ? `<p class="of-setting-sub" role="status">${esc(this.notice)}</p>` : ''}
      ${this.busy ? '<p class="of-setting-sub" role="status">正在处理属性文件…</p>' : ''}

      ${
        data && tableData
          ? `
        <div class="of-bento-split of-bento-split-68" style="margin-top:8px;">
          <div>
            <p class="md3-mono of-prop-path" style="margin:0 0 8px;">${esc(data.path)} · 共 ${data.properties.length} 条属性</p>
            <form data-prop-form="search" class="of-super-controls" style="margin-bottom:8px;">
              <input type="search" class="md3-input" style="flex:1; min-width:220px;" name="query" value="${esc(this.query)}" placeholder="实时搜索属性名或值（如 region / model / density）…" />
              <span class="of-setting-sub" data-prop-match-count>匹配 ${tableData.totalFiltered} 条</span>
              <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-prop-action="reload" ${disabled}>重新读取</button>
            </form>
            <div class="of-super-partitions" tabindex="0" aria-label="属性列表" style="margin:0;">
              <table class="of-table of-prop-table">
                <thead><tr><th scope="col">属性名</th><th scope="col">值</th><th scope="col">行</th><th scope="col">操作</th></tr></thead>
                <tbody data-prop-tbody>${tableData.html}</tbody>
              </table>
            </div>
            <div class="of-super-controls" data-prop-pager style="margin-top:8px; ${tableData.lastPage > 0 ? '' : 'display:none;'}">
              <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-prop-action="prev" ${this.page <= 0 ? 'disabled' : ''}>上一页</button>
              <span data-prop-page-text>第 ${this.page + 1} / ${tableData.lastPage + 1} 页</span>
              <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-prop-action="next" ${this.page >= tableData.lastPage ? 'disabled' : ''}>下一页</button>
            </div>
            <form data-prop-form="edit" class="of-prop-edit" style="margin-top:12px;">
              <fieldset ${disabled}>
                <legend>${this.draft.line ? `编辑第 ${this.draft.line} 行` : '新增属性'}</legend>
                <label>属性名 <input class="md3-input md3-mono" name="key" value="${esc(this.draft.key)}" required ${this.draft.line ? 'readonly' : ''}></label>
                <label>值 <input class="md3-input md3-mono" name="value" value="${esc(this.draft.value)}"></label>
                <div class="of-super-controls">
                  <button type="submit" class="md3-btn md3-btn-filled">保存</button>
                  ${this.onAddRecipeProp ? `<button type="button" class="md3-btn md3-btn-tonal" data-prop-action="send-recipe" ${this.draft.key.trim() ? '' : 'disabled'}>添加到修改配方</button>` : ''}
                  ${
                    this.draft.line
                      ? `
                    <button type="button" class="md3-btn md3-btn-outlined" data-prop-action="new">新增属性</button>
                    <button type="button" class="md3-btn md3-btn-outlined" data-prop-action="delete">删除该行</button>`
                      : ''
                  }
                </div>
              </fieldset>
            </form>
            ${this.auditOpen && data.history.length ? '<div data-prop-audit class="of-prop-audit" style="margin-top:10px;"></div>' : ''}
          </div>

          <div class="of-bento-sticky">
            <div data-prop-links aria-live="polite"></div>

            <div class="md3-card-filled">
              <div style="display:flex; justify-content:space-between; align-items:center; gap:6px; margin-bottom:8px;">
                <span style="font-weight:700; font-size:13.5px;">常用预设</span>
                <span class="of-setting-sub" style="font-size:11px;">内置 ${PROP_PRESET_TEMPLATES.length} · 自定义 ${this.customPresets.length}</span>
              </div>
              <div class="of-super-controls" style="margin-bottom:8px;">
                <input type="text" class="md3-input" style="flex:1; min-width:96px; height:30px; font-size:12px;" data-prop-preset-label placeholder="预设简称（选填）" value="${esc(this.presetLabelDraft)}" ${disabled} />
                <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-prop-preset-save ${disabled}>+ 存当前输入为预设</button>
              </div>
              <div class="of-preset-grid">
                ${[...this.customPresets, ...PROP_PRESET_TEMPLATES]
                  .map((p) =>
                    p.custom
                      ? `
                  <div style="position:relative;">
                    <button type="button" class="of-preset-btn" style="width:100%; padding-right:26px;" data-prop-preset="${esc(p.id)}" ${disabled}>
                      <span style="font-weight:600; font-size:12.5px;">${esc(p.label)}</span>
                      <span class="md3-mono" style="font-size:11px; color:var(--md-sys-color-primary);">${esc(p.key)}=${esc(p.value)}</span>
                    </button>
                    <button type="button" data-prop-preset-del="${esc(p.id)}" title="删除自定义预设" aria-label="删除预设 ${esc(p.label)}"
                      style="position:absolute; top:5px; right:5px; width:20px; height:20px; border:none; border-radius:6px; background:transparent; color:var(--md-sys-color-on-surface-variant); cursor:pointer; font-weight:700; line-height:1;" ${disabled}>×</button>
                  </div>`
                      : `
                  <button type="button" class="of-preset-btn" data-prop-preset="${esc(p.id)}" ${disabled}>
                    <span style="font-weight:600; font-size:12.5px;">${esc(p.label)}</span>
                    <span class="md3-mono" style="font-size:11px; color:var(--md-sys-color-primary);">${esc(p.key)}=${esc(p.value)}</span>
                  </button>`,
                  )
                  .join('')}
              </div>
              ${
                this.quickSuites.length
                  ? `<div style="margin-top:10px; padding-top:8px; border-top:1px solid rgba(var(--md-sys-rgb-on-surface),0.08);">
                      <div style="font-weight:700; font-size:12.5px; margin-bottom:6px;">一键安全组合预设</div>
                      <div style="display:flex; flex-direction:column; gap:6px;">
                        ${this.quickSuites
                          .map(
                            (s) =>
                              `<button type="button" class="of-preset-btn" data-prop-quick-suite="${esc(s.id)}" title="${esc(s.description)}" ${disabled}>
                                <span style="font-weight:600; font-size:12px;">${esc(s.name)} <span class="of-badge of-badge-global" style="font-size:10px;">${esc(s.category)}</span></span>
                                <span class="of-setting-sub" style="font-size:11px;">${esc(s.description)}</span>
                              </button>`,
                          )
                          .join('')}
                      </div>
                    </div>`
                  : ''
              }
            </div>

            <div class="md3-card-filled">
              <div style="font-weight:700; font-size:13.5px; margin-bottom:6px;">历史版本与原布局导出</div>
              ${
                data.history.length
                  ? `
                <div style="display:flex; flex-direction:column; gap:8px; margin-bottom:10px;">
                  <label class="of-param-field">
                    <strong>历史修订（共 ${data.history.length} 次）</strong>
                    <select class="md3-input" data-prop-revision ${disabled}>
                      <option value="0">首次修改前</option>
                      ${data.history
                        .slice()
                        .reverse()
                        .map(
                          (entry) =>
                            `<option value="${entry.id}" ${entry.id === this.revision ? 'selected' : ''}>修订 ${entry.id} · ${esc(new Date(entry.time).toLocaleString('zh-CN'))}</option>`,
                        )
                        .join('')}
                    </select>
                  </label>
                  <div class="of-super-controls">
                    <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-prop-action="restore" ${disabled}>恢复所选版本</button>
                    <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-prop-action="audit">${this.auditOpen ? '收起修改记录' : '查看修改记录'}</button>
                    <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-prop-action="export" ${disabled}>导出全部记录</button>
                  </div>
                </div>
              `
                  : '<p class="of-setting-sub" style="margin:0 0 10px;">保存后自动记录历史版本。</p>'
              }
              <div style="padding-top:10px; border-top:1px solid rgba(var(--md-sys-rgb-on-surface),0.08);">
                <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" style="width:100%;" data-prop-action="preserve-layout" ${disabled}>原布局导出 (Raw ext4)</button>
                <p class="of-setting-sub" style="margin:6px 0 0; font-size:11.5px;">仅写回原数据块，不改其余扇区。</p>
              </div>
            </div>
          </div>
        </div>
      `
          : ''
      }
    `;
    this.bind(tableData?.visible ?? []);
    this.showLinks();
    const audit = this.container.querySelector<HTMLElement>('[data-prop-audit]');
    if (audit && data) {
      this.viewer.setEntries(
        data.history.map((entry) => ({
          id: entry.id,
          timestamp: entry.time,
          level: 'INFO',
          tag: 'prop',
          source: 'audit',
          message:
            entry.action === 'restore'
              ? `修订 ${entry.id} · 恢复${entry.restoreId ? `修订 ${entry.restoreId}` : '首次修改前'}`
              : `修订 ${entry.id} · ${entry.edit?.key ?? '修改属性'}${entry.edit?.line ? `（第 ${entry.edit.line} 行）` : ''}`,
          detail: entry.changes
            .map((change) => `${change.key}  ${valueLabel(change.before)} → ${valueLabel(change.after)}`)
            .join('\n'),
        })),
      );
      this.viewer.mount(audit);
    }
  }

  private isDraftDirty(): boolean {
    if (!this.snapshot) return Boolean(this.draft.key.trim() || this.draft.value.trim());
    const edit = this.draft;
    if (!edit.key.trim() && !edit.value.trim()) return false;
    const original = edit.line > 0 ? this.snapshot.properties.find((row) => row.line === edit.line) : undefined;
    if (!original) return Boolean(edit.key.trim() || edit.value.trim());
    return original.value !== edit.value || original.key !== edit.key;
  }

  private confirmDiscardDraft(actionLabel: string): boolean {
    if (!this.isDraftDirty()) return true;
    return window.confirm(`当前 Prop 编辑框有未保存改动，确定要放弃改动并${actionLabel}吗？`);
  }

  private bindRowButtons(scope: ParentNode, visible: PropRow[]): void {
    scope.querySelectorAll<HTMLButtonElement>('[data-prop-line]').forEach((button) => {
      button.addEventListener('click', () => {
        const row = visible.find((item) => item.line === Number(button.dataset.propLine));
        if (!row) return;
        if (row.line !== this.draft.line && !this.confirmDiscardDraft('切换选中行')) return;
        this.selectRow(row);
      });
    });
  }

  private bind(visible: PropRow[]): void {
    const root = this.container!;
    const on = (name: string, fn: () => void) =>
      root.querySelector(`[data-prop-action="${name}"]`)?.addEventListener('click', fn);

    root.querySelector<HTMLSelectElement>('[data-prop-wt-select]')?.addEventListener('change', (ev) => {
      const selectEl = ev.currentTarget as HTMLSelectElement;
      const next = selectEl.value;
      if (!next || next === this.workTree) return;
      if (!this.confirmDiscardDraft('切换工作树')) {
        selectEl.value = this.workTree;
        return;
      }
      this.workTree = next;
      this.snapshot = null;
      this.auditOpen = false;
      this.draft = blank();
      this.discoveredFiles = [];
      this.discoveredForTree = '';
      this.render();
      void this.discoverPropFiles(true);
    });

    root.querySelectorAll<HTMLButtonElement>('[data-prop-quick]').forEach((btn) => {
      btn.addEventListener('click', () => {
        if (!this.confirmDiscardDraft('切换 .prop 文件')) return;
        void this.perform(async () => {
          const tree = this.workTree;
          const rel = btn.dataset.propQuick!;
          const data = this.unwrap(await Backend.readProp(tree, rel));
          if (this.workTree !== tree) return;
          this.load(data, true);
        });
      });
    });

    root.querySelector<HTMLSelectElement>('[data-prop-quick-select]')?.addEventListener('change', (ev) => {
      const selectEl = ev.currentTarget as HTMLSelectElement;
      const rel = selectEl.value;
      if (!rel) return;
      if (!this.confirmDiscardDraft('切换 .prop 文件')) {
        selectEl.value = this.snapshot ? this.relativePropPath(this.snapshot.path) : '';
        return;
      }
      void this.perform(async () => {
        const tree = this.workTree;
        const data = this.unwrap(await Backend.readProp(tree, rel));
        if (this.workTree !== tree) return;
        this.load(data, true);
      });
    });

    on(
      'project',
      () =>
        void this.perform(async () => {
          if (await this.chooseDirectory()) {
            await this.discoverPropFiles(true, true);
          }
        }),
    );
    on(
      'open',
      () =>
        void this.perform(async () => {
          if (!this.workTree) {
            if (this.latestWorkTree) this.workTree = this.latestWorkTree;
            else if (!(await this.chooseDirectory())) return;
          }
          const tree = this.workTree;
          const file = this.unwrap(await Backend.pickPropFile(tree), '');
          if (file && this.workTree === tree) {
            const data = this.unwrap(await Backend.readProp(tree, file));
            if (this.workTree === tree) this.load(data, true);
          }
        }),
    );
    on('reload', () => {
      if (!this.confirmDiscardDraft('重新加载当前文件')) return;
      void this.perform(async () => {
        const tree = this.workTree;
        const snap = this.snapshot;
        if (!snap || !tree) return;
        const data = this.unwrap(await Backend.readProp(tree, snap.path));
        if (this.workTree === tree) this.load(data);
      });
    });
    on(
      'preserve-layout',
      () =>
        void this.perform(async () => {
          const tree = this.workTree;
          const data = this.snapshot;
          if (!data || !tree) return;
          const source = this.unwrap(await Backend.pickImageToolFile(false), '');
          if (!source || this.workTree !== tree) return;
          this.unwrap(await Backend.exportExt4Layout(tree, data.path, data.sha256, source));
          this.notice = '已提交保留布局导出。完成后可在「分区与镜像 → 回打包」区查看成品。';
        }),
    );
    on('send-recipe', () => {
      if (!this.snapshot || !this.draft.key.trim() || !this.onAddRecipeProp) return;
      this.onAddRecipeProp(
        {
          file: this.relativePropPath(this.snapshot.path),
          key: this.draft.key.trim(),
          value: this.draft.value,
          delete: false,
        },
        this.workTree,
      );
      this.notice = `已将 ${this.draft.key.trim()} 添加到「修改配方」草稿中（可切至顶部「修改配方」查看）。`;
      this.render();
    });
    on('new', () => {
      this.saved = null;
      this.linkPage = 0;
      this.draft = blank();
      this.render();
    });
    on('delete', () => void this.save(true));
    on('prev', () => {
      this.page = Math.max(0, this.page - 1);
      this.render();
    });
    on('next', () => {
      this.page++;
      this.render();
    });
    on('audit', () => {
      this.auditOpen = !this.auditOpen;
      this.render();
    });
    on(
      'restore',
      () =>
        void this.perform(async () => {
          const tree = this.workTree;
          const snap = this.snapshot;
          if (!snap || !tree) return;
          const data = this.unwrap(await Backend.restoreProp(tree, snap.path, snap.sha256, this.revision));
          if (this.workTree !== tree) return;
          this.load(data);
          this.notice = '已恢复所选版本。';
        }),
    );
    on(
      'export',
      () =>
        void this.perform(async () => {
          const tree = this.workTree;
          const snap = this.snapshot;
          if (!snap || !tree) return;
          const dest = this.unwrap(await Backend.exportPropHistory(tree, snap.path), '');
          if (this.workTree !== tree) return;
          if (dest) this.notice = `修改记录已导出到 ${dest}`;
        }),
    );
    root.querySelector<HTMLSelectElement>('[data-prop-revision]')?.addEventListener('change', (event) => {
      this.revision = Number((event.currentTarget as HTMLSelectElement).value);
    });

    root.querySelector<HTMLInputElement>('[data-prop-preset-label]')?.addEventListener('input', (ev) => {
      this.presetLabelDraft = (ev.currentTarget as HTMLInputElement).value;
    });

    root.querySelector<HTMLButtonElement>('[data-prop-preset-save]')?.addEventListener('click', () => {
      const key = this.draft.key.trim();
      if (!key) {
        this.error = '请先在左侧表单填写属性名后再存为预设。';
        this.render();
        return;
      }
      const value = this.draft.value;
      const label = this.presetLabelDraft.trim() || key;
      const item: PropPresetTemplate = {
        id: `custom-${Date.now()}-${Math.random().toString(36).slice(2, 6)}`,
        label,
        key,
        value,
        custom: true,
      };
      this.customPresets = [item, ...this.customPresets.filter((p) => !(p.key === key && p.label === label))];
      saveCustomPropPresets(this.customPresets);
      this.presetLabelDraft = '';
      this.error = '';
      this.notice = `已保存自定义预设「${label}」`;
      this.render();
    });

    root.querySelectorAll<HTMLButtonElement>('[data-prop-preset-del]').forEach((btn) => {
      btn.addEventListener('click', (ev) => {
        ev.stopPropagation();
        const id = btn.dataset.propPresetDel!;
        this.customPresets = this.customPresets.filter((p) => p.id !== id);
        saveCustomPropPresets(this.customPresets);
        this.notice = '已删除自定义预设。';
        this.render();
      });
    });

    root.querySelectorAll<HTMLButtonElement>('[data-prop-preset]').forEach((btn) => {
      btn.addEventListener('click', () => {
        const tpl = [...this.customPresets, ...PROP_PRESET_TEMPLATES].find((p) => p.id === btn.dataset.propPreset);
        if (!tpl || !this.snapshot) return;
        const existing = this.snapshot.properties.find((r) => r.key === tpl.key);
        this.saved = null;
        this.linkPage = 0;
        this.draft = {
          line: existing ? existing.line : 0,
          key: tpl.key,
          value: tpl.value,
          delete: false,
        };
        this.notice = existing
          ? `已填入预设「${tpl.label}」（覆盖第 ${existing.line} 行），点击「保存」生效。`
          : `已填入预设「${tpl.label}」（新增），点击「保存」生效。`;
        this.render();
        this.container?.querySelector<HTMLInputElement>('[data-prop-form="edit"] [name="value"]')?.focus();
      });
    });

    this.bindRowButtons(root, visible);

    // Zero-flicker instant live filtering on input
    const search = root.querySelector<HTMLFormElement>('[data-prop-form="search"]');
    const searchInput = search?.querySelector<HTMLInputElement>('[name="query"]');
    search?.addEventListener('submit', (event) => {
      event.preventDefault();
    });
    searchInput?.addEventListener('input', () => {
      if (!this.snapshot) return;
      this.query = searchInput.value;
      this.page = 0;
      const next = this.renderRowsHtml(this.snapshot);
      const tbody = root.querySelector<HTMLElement>('[data-prop-tbody]');
      if (tbody) {
        tbody.innerHTML = next.html;
        this.bindRowButtons(tbody, next.visible);
      }
      const countEl = root.querySelector<HTMLElement>('[data-prop-match-count]');
      if (countEl) countEl.textContent = `匹配 ${next.totalFiltered} 条`;
      const pager = root.querySelector<HTMLElement>('[data-prop-pager]');
      if (pager) pager.style.display = next.lastPage > 0 ? '' : 'none';
      const pageText = root.querySelector<HTMLElement>('[data-prop-page-text]');
      if (pageText) pageText.textContent = `第 ${this.page + 1} / ${next.lastPage + 1} 页`;
      const prevBtn = root.querySelector<HTMLButtonElement>('[data-prop-action="prev"]');
      if (prevBtn) prevBtn.disabled = this.page <= 0;
      const nextBtn = root.querySelector<HTMLButtonElement>('[data-prop-action="next"]');
      if (nextBtn) nextBtn.disabled = this.page >= next.lastPage;
    });

    const edit = root.querySelector<HTMLFormElement>('[data-prop-form="edit"]');
    edit?.addEventListener('input', () => {
      const form = new FormData(edit);
      this.saved = null;
      if (this.draft.key !== form.get('key')) this.linkPage = 0;
      this.draft.key = String(form.get('key') ?? '');
      this.draft.value = String(form.get('value') ?? '');
      const sendBtn = root.querySelector<HTMLButtonElement>('[data-prop-action="send-recipe"]');
      if (sendBtn) sendBtn.disabled = !this.draft.key.trim();
      this.showLinks();
    });
    edit?.addEventListener('submit', (event) => {
      event.preventDefault();
      void this.save(false);
    });

    root.querySelectorAll<HTMLButtonElement>('[data-prop-quick-suite]').forEach((btn) => {
      btn.addEventListener('click', () => {
        const suite = this.quickSuites.find((s) => s.id === btn.dataset.propQuickSuite);
        const startTree = this.workTree;
        const startSnap = this.snapshot;
        if (!suite || !startSnap || !startTree) return;
        void this.perform(async () => {
          let snap = startSnap;
          let applied = 0;
          try {
            for (const [k, v] of Object.entries(suite.props)) {
              if (this.workTree !== startTree) {
                throw new Error('已切换分区目录，已中止剩余预设项写入。');
              }
              const existing = snap.properties.find((r) => r.key === k);
              snap = this.unwrap(
                await Backend.editProp(startTree, snap.path, snap.sha256, {
                  line: existing?.line ?? 0,
                  key: k,
                  value: v,
                  delete: false,
                }),
              );
              applied++;
            }
          } finally {
            if (applied > 0 && this.workTree === startTree) this.load(snap);
          }
          if (this.workTree === startTree) {
            this.notice = `已一键套用安全预设「${suite.name}」（逐项写入 ${applied} 项属性，均已记录可逐步撤销历史）。`;
          }
        });
      });
    });
  }

  private async chooseDirectory(): Promise<boolean> {
    const dir = this.unwrap(
      await Backend.pickDirectoryDialog('选择工程 work 下的解包分区目录', this.workTree || this.latestWorkTree),
      '',
    );
    if (!dir) return false;
    this.workTree = dir;
    this.snapshot = null;
    this.auditOpen = false;
    this.draft = blank();
    this.discoveredFiles = [];
    this.discoveredForTree = '';
    return true;
  }

  private async save(remove: boolean): Promise<void> {
    const before = this.snapshot;
    const startTree = this.workTree;
    if (!before) return;
    const edit = { ...this.draft, delete: remove };
    if (remove) edit.value = '';
    await this.perform(async () => {
      const data = this.unwrap(await Backend.editProp(startTree, before.path, before.sha256, edit));
      if (this.workTree !== startTree) return;
      this.load(data);
      if (data.sha256 !== before.sha256) {
        this.saved = { ...edit, line: edit.line || data.properties.find((row) => row.key === edit.key)?.line || 0 };
      }
      this.notice = data.sha256 === before.sha256 ? '属性值与当前内容一致。' : '已保存修改。';
    });
  }

  private load(snapshot: PropSnapshot, newFile = false): void {
    this.saved = null;
    this.linkPage = 0;
    this.snapshot = snapshot;
    this.draft = blank();
    this.revision = snapshot.history.at(-2)?.id ?? 0;
    if (newFile) {
      this.query = '';
      this.page = 0;
      this.auditOpen = false;
      this.viewer = new ReusableLogViewer({ sourceLabel: '工程属性修改记录' });
    }
  }

  private async perform(work: () => Promise<void>): Promise<void> {
    if (this.busy) return;
    this.busy = true;
    this.error = '';
    this.notice = '';
    this.render();
    try {
      await work();
    } catch (err) {
      this.error = err instanceof Error ? err.message : String(err);
    } finally {
      this.busy = false;
      this.render();
    }
  }

  private unwrap<T>(response: ApiResponse<T>, fallback?: T): T {
    if (response.ok && response.data !== undefined) return response.data;
    if (response.ok && fallback !== undefined) return fallback;
    const error = response.error;
    throw new Error(error ? `[${error.code}] ${error.userMessage}` : '属性文件操作失败。');
  }
}
