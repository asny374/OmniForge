// Reusable LogViewer Component (Spec Section 5 & Section 7: 已定 查看器复用).
// Shared across:
//   1. Application Runtime Logs (程序运行日志) — active in Phase 1 Batch 1
//   2. Device ADB Logcat Stream (设备日志) — Phase 3
//   3. Project Operation Audit Trail (工程操作留痕) — Phase 1 subsequent batch
//
// Performance design (Spec Section 7):
//   - Backend sends batched chunks every 120ms; frontend coalesces updates via requestAnimationFrame.
//   - Renders bounded visible window (latest MAX_RENDERED_ROWS) to prevent DOM bloat under burst traffic.
//   - Supports severity filter, tag filter, keyword/regex search + match highlighting, pause/resume, bookmarks, and export.

import type { LogEntry, LogFilter, LogLevel } from '../types/models';

const MAX_BUFFER_ENTRIES = 5000;
const MAX_RENDERED_ROWS = 400;

export interface LogViewerOptions {
  sourceLabel: string;
  defaultExpandDetails?: boolean;
  enableTranslationToggle?: boolean;
  defaultShowTranslation?: boolean;
  onExport?: (filter: LogFilter) => Promise<void>;
  onExportBundle?: (filter: LogFilter) => Promise<void>;
  onFeedback?: () => void;
  onOpenDir?: () => Promise<void>;
  currentLogLevel?: LogLevel;
  onChangeLogLevel?: (level: LogLevel) => Promise<void>;
  onError?: (msg: string) => void;
}

export function escapeHtml(raw: string): string {
  return raw.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;');
}

function highlightMatches(text: string, keyword: string, useRegex: boolean): string {
  const escaped = escapeHtml(text);
  const kw = keyword.trim();
  if (!kw) return escaped;

  try {
    const pattern = useRegex ? new RegExp(kw, 'gi') : new RegExp(kw.replace(/[.*+?^${}()|[\]\\]/g, '\\$&'), 'gi');
    // Match against raw text segments and escape safely
    let result = '';
    let lastIndex = 0;
    let match: RegExpExecArray | null;
    let guard = 0;
    while ((match = pattern.exec(text)) !== null && guard < 200) {
      guard++;
      if (match[0].length === 0) {
        pattern.lastIndex++;
        continue;
      }
      result += escapeHtml(text.slice(lastIndex, match.index));
      result += `<mark class="md3-log-mark">${escapeHtml(match[0])}</mark>`;
      lastIndex = match.index + match[0].length;
    }
    result += escapeHtml(text.slice(lastIndex));
    return result;
  } catch {
    return escaped;
  }
}

const LEVEL_RANK: Record<string, number> = {
  ALL: -1,
  DEBUG: 0,
  INFO: 1,
  WARN: 2,
  ERROR: 3,
};

export class ReusableLogViewer {
  private entries: LogEntry[] = [];
  private pendingPaused: LogEntry[] = [];
  private bookmarks = new Set<number>();
  private detailOverrides = new Map<number, boolean>();

  private minLevel: 'ALL' | LogLevel = 'ALL';
  private tagFilter = '';
  private keyword = '';
  private taskIdFilter = '';
  private slowOnly = false;
  private userActionOnly = false;
  private useRegex = false;
  private bookmarksOnly = false;
  private expandAllDetails = false;
  private showTranslation = false;
  private translatedOnly = false;
  private paused = false;
  private currentLogLevel: LogLevel = 'INFO';

  private containerEl: HTMLElement | null = null;
  private listEl: HTMLElement | null = null;
  private statusEl: HTMLElement | null = null;
  private pauseBtnEl: HTMLButtonElement | null = null;
  private bookmarkChipEl: HTMLButtonElement | null = null;
  private rafPending = false;
  private pendingScrollToBottom = false;

  private readonly opts: LogViewerOptions;

  constructor(opts: LogViewerOptions) {
    this.opts = opts;
    this.expandAllDetails = Boolean(opts.defaultExpandDetails);
    this.showTranslation = Boolean(opts.defaultShowTranslation);
    if (opts.currentLogLevel) {
      this.currentLogLevel = opts.currentLogLevel;
    }
  }

  public setCurrentLogLevel(level: LogLevel): void {
    this.currentLogLevel = level;
    if (this.containerEl) {
      this.containerEl.querySelectorAll<HTMLButtonElement>('button[data-capture-lvl]').forEach((b) => {
        const target = b.dataset.captureLvl;
        b.classList.toggle('selected', target === 'DEBUG' ? level === 'DEBUG' : level !== 'DEBUG');
      });
    }
  }

  public focusErrorFilter(errorCode?: string, taskId?: string): void {
    this.minLevel = 'WARN';
    this.keyword = (errorCode || '').trim();
    this.taskIdFilter = (taskId || '').trim();
    this.tagFilter = '';
    this.useRegex = false;
    this.slowOnly = false;
    this.userActionOnly = false;
    this.bookmarksOnly = false;
    this.expandAllDetails = true;
    this.detailOverrides.clear();

    if (this.containerEl) {
      this.containerEl.querySelectorAll<HTMLButtonElement>('button[data-lvl]').forEach((b) => {
        b.classList.toggle('selected', b.dataset.lvl === 'WARN');
      });
      const kwInput = this.containerEl.querySelector<HTMLInputElement>('[data-role="kw"]');
      if (kwInput) kwInput.value = this.keyword;
      const taskInput = this.containerEl.querySelector<HTMLInputElement>('[data-role="taskid"]');
      if (taskInput) taskInput.value = this.taskIdFilter;
      const tagSel = this.containerEl.querySelector<HTMLSelectElement>('[data-role="tag"]');
      if (tagSel) tagSel.value = '';
      const regexBtn = this.containerEl.querySelector<HTMLButtonElement>('[data-role="regex"]');
      regexBtn?.classList.toggle('active', false);
      const errChip = this.containerEl.querySelector<HTMLButtonElement>('[data-role="only-err"]');
      errChip?.classList.toggle('active', true);
      const slowChip = this.containerEl.querySelector<HTMLButtonElement>('[data-role="slow-only"]');
      slowChip?.classList.toggle('active', false);
      const userActChip = this.containerEl.querySelector<HTMLButtonElement>('[data-role="user-action-only"]');
      userActChip?.classList.toggle('active', false);
      const expandChip = this.containerEl.querySelector<HTMLButtonElement>('[data-role="expand-all"]');
      expandChip?.classList.toggle('active', true);
      this.bookmarkChipEl?.classList.toggle('active', false);
    }
    this.scheduleRender(true);
  }

  private pruneMetadata(): void {
    if (this.bookmarks.size === 0 && this.detailOverrides.size === 0) return;
    if (this.entries.length === 0 && this.pendingPaused.length === 0) {
      this.bookmarks.clear();
      this.detailOverrides.clear();
      return;
    }
    const validIds = new Set<number>();
    for (const e of this.entries) validIds.add(e.id);
    for (const e of this.pendingPaused) validIds.add(e.id);
    for (const id of this.bookmarks) {
      if (!validIds.has(id)) this.bookmarks.delete(id);
    }
    for (const id of this.detailOverrides.keys()) {
      if (!validIds.has(id)) this.detailOverrides.delete(id);
    }
  }

  private isDetailExpanded(entry: LogEntry): boolean {
    const override = this.detailOverrides.get(entry.id);
    if (override !== undefined) return override;
    return this.expandAllDetails || entry.level === 'WARN' || entry.level === 'ERROR';
  }

  public setEntries(initial: LogEntry[]): void {
    this.entries = initial.slice(-MAX_BUFFER_ENTRIES);
    this.pendingPaused = [];
    this.pruneMetadata();
    this.updateToolbarCounters();
    this.scheduleRender(true);
  }

  public appendBatch(batch: LogEntry[]): void {
    if (!batch || batch.length === 0) return;
    if (this.paused) {
      this.pendingPaused.push(...batch);
      if (this.pendingPaused.length > MAX_BUFFER_ENTRIES) {
        this.pendingPaused = this.pendingPaused.slice(-MAX_BUFFER_ENTRIES);
        this.pruneMetadata();
      }
      this.updateToolbarCounters();
      return;
    }
    this.entries.push(...batch);
    if (this.entries.length > MAX_BUFFER_ENTRIES) {
      this.entries = this.entries.slice(-MAX_BUFFER_ENTRIES);
      this.pruneMetadata();
    }
    this.scheduleRender(true);
  }

  public currentFilter(): LogFilter {
    const filter: LogFilter = {
      minLevel: this.minLevel === 'ALL' ? 'DEBUG' : this.minLevel,
      tag: this.userActionOnly ? 'user_action' : this.tagFilter.trim(),
      keyword: this.keyword.trim(),
      useRegex: this.useRegex,
      afterId: 0,
      limit: MAX_BUFFER_ENTRIES,
    };
    if (this.taskIdFilter.trim()) {
      filter.taskId = this.taskIdFilter.trim();
    }
    if (this.slowOnly) {
      filter.minDurationMs = 500;
    }
    if (this.bookmarksOnly) {
      filter.onlyIds = this.bookmarks.size > 0 ? Array.from(this.bookmarks) : [0];
    }
    if (this.opts.enableTranslationToggle) {
      if (this.translatedOnly) filter.translatedOnly = true;
      if (this.showTranslation || this.translatedOnly) filter.includeTranslation = true;
    }
    return filter;
  }

  public mount(container: HTMLElement): void {
    this.containerEl = container;
    const onlyErrActive = this.minLevel === 'WARN' || this.minLevel === 'ERROR';
    container.innerHTML = `
      <div class="of-logviewer-wrap">
        <div class="of-logviewer-toolbar">
          <div class="of-logviewer-filters">
            <div class="md3-segmented" role="group" aria-label="日志级别过滤">
              ${(['ALL', 'DEBUG', 'INFO', 'WARN', 'ERROR'] as const)
                .map(
                  (lvl) => `
                <button type="button" data-lvl="${lvl}" class="${this.minLevel === lvl ? 'selected' : ''}">
                  ${lvl === 'ALL' ? '全部' : lvl}
                </button>`,
                )
                .join('')}
            </div>
            <button type="button" class="of-chip ${onlyErrActive ? 'active' : ''}" data-role="only-err" title="快速仅显示 WARN 和 ERROR 异常记录">⚠ 仅异常 (WARN+ERROR)</button>
            <button type="button" class="of-chip ${this.userActionOnly ? 'active' : ''}" data-role="user-action-only" title="仅显示用户界面操作轨迹日志 (user_action)">👤 仅用户操作</button>
            <button type="button" class="of-chip ${this.slowOnly ? 'active' : ''}" data-role="slow-only" title="仅显示耗时 ≥ 500ms 的慢操作">🐢 慢操作 (>500ms)</button>
            <input type="text" class="md3-input md3-mono" data-role="taskid" placeholder="完整 Task ID" title="精确匹配任务 ID，部分匹配请用关键词搜索" value="${escapeHtml(this.taskIdFilter)}" style="width: 128px; max-width: 100%;" />
            <input type="text" class="md3-input" data-role="tag" placeholder="按模块/标签过滤..." value="${escapeHtml(this.tagFilter)}" style="width: 136px; max-width: 100%;" />
            <input type="text" class="md3-input" data-role="kw" placeholder="${this.opts.enableTranslationToggle ? '搜索英文或中文翻译 / 错误码...' : '搜索关键词 / 源码位置 / OF-xxxx...'}" value="${escapeHtml(this.keyword)}" style="width: 195px; max-width: 100%;" />
            <button type="button" class="of-chip ${this.useRegex ? 'active' : ''}" data-role="regex" title="启用正则表达式匹配">.* 正则</button>
            <button type="button" class="of-chip ${this.bookmarksOnly ? 'active' : ''}" data-role="bookmarks">★ 书签 (${this.bookmarks.size})</button>
            ${
              this.opts.enableTranslationToggle
                ? `<button type="button" class="of-chip ${this.showTranslation ? 'active' : ''}" data-role="toggle-zh" title="在英文原始日志下方实时显示中文释义（不修改原始日志）">译 中文翻译</button>
                   <button type="button" class="of-chip ${this.translatedOnly ? 'active' : ''}" data-role="only-zh" title="仅显示已命中中文翻译的日志行">仅看已译</button>`
                : ''
            }
            <button type="button" class="of-chip ${this.expandAllDetails ? 'active' : ''}" data-role="expand-all" title="展开全部日志的技术详情字段">展开详情</button>
          </div>
          <div class="of-logviewer-filters">
            <span class="of-top-subtitle" data-role="status"></span>
            ${
              this.opts.onChangeLogLevel
                ? `<div class="md3-segmented" role="group" aria-label="日志采集级别" title="实时切换底层日志采集级别">
                    <button type="button" data-capture-lvl="DEBUG" class="${this.currentLogLevel === 'DEBUG' ? 'selected' : ''}">DEBUG</button>
                    <button type="button" data-capture-lvl="INFO" class="${this.currentLogLevel !== 'DEBUG' ? 'selected' : ''}">INFO</button>
                  </div>`
                : ''
            }
            <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-role="pause">
              ${this.paused ? '继续滚动' : '暂停滚动'}
            </button>
            ${
              this.opts.onOpenDir
                ? `<button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-role="opendir">打开日志目录</button>`
                : ''
            }
            ${
              this.opts.onExport
                ? `<button type="button" class="md3-btn md3-btn-filled md3-btn-sm" data-role="export">导出日志</button>`
                : ''
            }
            ${
              this.opts.onExportBundle
                ? `<button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-role="export-bundle" title="打包导出包含日志、环境信息与诊断上下文的 .zip">导出诊断包 (.zip)</button>`
                : ''
            }
            ${
              this.opts.onFeedback
                ? `<button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-role="open-feedback" title="一键反馈问题或建议并打包上传全部日志">反馈问题 / 上传日志</button>`
                : ''
            }
          </div>
        </div>
        <div class="of-logviewer-list" data-role="list"></div>
      </div>
    `;

    this.listEl = container.querySelector('[data-role="list"]');
    this.statusEl = container.querySelector('[data-role="status"]');
    this.pauseBtnEl = container.querySelector('[data-role="pause"]');
    this.bookmarkChipEl = container.querySelector('[data-role="bookmarks"]');

    const onlyErrBtn = container.querySelector<HTMLButtonElement>('[data-role="only-err"]');
    const syncLevelButtons = () => {
      container.querySelectorAll<HTMLButtonElement>('button[data-lvl]').forEach((b) => {
        b.classList.toggle('selected', b.dataset.lvl === this.minLevel);
      });
      onlyErrBtn?.classList.toggle('active', this.minLevel === 'WARN' || this.minLevel === 'ERROR');
    };

    // Bind level filter buttons
    container.querySelectorAll<HTMLButtonElement>('button[data-lvl]').forEach((btn) => {
      btn.addEventListener('click', () => {
        this.minLevel = (btn.dataset.lvl as 'ALL' | LogLevel) || 'ALL';
        syncLevelButtons();
        this.scheduleRender(false);
      });
    });

    onlyErrBtn?.addEventListener('click', () => {
      this.minLevel = this.minLevel === 'WARN' || this.minLevel === 'ERROR' ? 'ALL' : 'WARN';
      syncLevelButtons();
      this.scheduleRender(false);
    });

    const userActOnlyBtn = container.querySelector<HTMLButtonElement>('[data-role="user-action-only"]');
    userActOnlyBtn?.addEventListener('click', () => {
      this.userActionOnly = !this.userActionOnly;
      userActOnlyBtn.classList.toggle('active', this.userActionOnly);
      this.scheduleRender(false);
    });

    const slowOnlyBtn = container.querySelector<HTMLButtonElement>('[data-role="slow-only"]');
    slowOnlyBtn?.addEventListener('click', () => {
      this.slowOnly = !this.slowOnly;
      slowOnlyBtn.classList.toggle('active', this.slowOnly);
      this.scheduleRender(false);
    });

    const taskIdInput = container.querySelector<HTMLInputElement>('[data-role="taskid"]');
    taskIdInput?.addEventListener('input', () => {
      this.taskIdFilter = taskIdInput.value;
      this.scheduleRender(false);
    });

    const tagInput = container.querySelector<HTMLInputElement>('[data-role="tag"]');
    tagInput?.addEventListener('input', () => {
      this.tagFilter = tagInput.value;
      this.scheduleRender(false);
    });

    const kwInput = container.querySelector<HTMLInputElement>('[data-role="kw"]');
    kwInput?.addEventListener('input', () => {
      this.keyword = kwInput.value;
      this.scheduleRender(false);
    });

    const regexBtn = container.querySelector<HTMLButtonElement>('[data-role="regex"]');
    regexBtn?.addEventListener('click', () => {
      this.useRegex = !this.useRegex;
      regexBtn.classList.toggle('active', this.useRegex);
      this.scheduleRender(false);
    });

    this.bookmarkChipEl?.addEventListener('click', () => {
      this.bookmarksOnly = !this.bookmarksOnly;
      this.bookmarkChipEl?.classList.toggle('active', this.bookmarksOnly);
      this.scheduleRender(false);
    });

    const expandAllBtn = container.querySelector<HTMLButtonElement>('[data-role="expand-all"]');
    expandAllBtn?.addEventListener('click', () => {
      this.expandAllDetails = !this.expandAllDetails;
      this.detailOverrides.clear();
      expandAllBtn.classList.toggle('active', this.expandAllDetails);
      this.scheduleRender(false);
    });

    const toggleZhBtn = container.querySelector<HTMLButtonElement>('[data-role="toggle-zh"]');
    toggleZhBtn?.addEventListener('click', () => {
      this.showTranslation = !this.showTranslation;
      toggleZhBtn.classList.toggle('active', this.showTranslation);
      this.scheduleRender(false);
    });

    const onlyZhBtn = container.querySelector<HTMLButtonElement>('[data-role="only-zh"]');
    onlyZhBtn?.addEventListener('click', () => {
      this.translatedOnly = !this.translatedOnly;
      onlyZhBtn.classList.toggle('active', this.translatedOnly);
      this.scheduleRender(false);
    });

    container.querySelectorAll<HTMLButtonElement>('button[data-capture-lvl]').forEach((btn) => {
      btn.addEventListener('click', () => {
        const next = (btn.dataset.captureLvl as LogLevel) || 'INFO';
        this.setCurrentLogLevel(next);
        void this.opts.onChangeLogLevel?.(next);
      });
    });

    this.pauseBtnEl?.addEventListener('click', () => {
      this.paused = !this.paused;
      if (!this.paused && this.pendingPaused.length > 0) {
        this.entries.push(...this.pendingPaused);
        if (this.entries.length > MAX_BUFFER_ENTRIES) {
          this.entries = this.entries.slice(-MAX_BUFFER_ENTRIES);
        }
        this.pendingPaused = [];
        this.pruneMetadata();
      }
      this.updateToolbarCounters();
      this.scheduleRender(!this.paused);
    });

    container.querySelector('[data-role="opendir"]')?.addEventListener('click', () => {
      void this.opts.onOpenDir?.();
    });

    container.querySelector('[data-role="export"]')?.addEventListener('click', () => {
      void this.opts.onExport?.(this.currentFilter());
    });

    container.querySelector('[data-role="export-bundle"]')?.addEventListener('click', () => {
      void this.opts.onExportBundle?.(this.currentFilter());
    });

    container.querySelector('[data-role="open-feedback"]')?.addEventListener('click', () => {
      this.opts.onFeedback?.();
    });

    // Event delegation for row bookmark, detail expand & diagnostic copy
    this.listEl?.addEventListener('click', (ev) => {
      const target = ev.target as HTMLElement;
      const starBtn = target.closest<HTMLButtonElement>('[data-star-id]');
      if (starBtn) {
        const id = Number(starBtn.dataset.starId);
        if (this.bookmarks.has(id)) {
          this.bookmarks.delete(id);
        } else {
          this.bookmarks.add(id);
        }
        this.updateToolbarCounters();
        this.scheduleRender(false);
        return;
      }

      const copyBtn = target.closest<HTMLButtonElement>('[data-copy-id]');
      if (copyBtn) {
        const id = Number(copyBtn.dataset.copyId);
        const entry = this.entries.find((x) => x.id === id);
        if (entry) {
          const payload = JSON.stringify(
            {
              id: entry.id,
              timestamp: entry.timestamp,
              level: entry.level,
              tag: entry.tag,
              caller: entry.caller,
              goroutineId: entry.goroutineId,
              taskId: entry.taskId,
              durationMs: entry.durationMs,
              errorCode: entry.errorCode,
              message: entry.message,
              detail: entry.detail,
              source: entry.source,
            },
            null,
            2,
          );
          if (typeof navigator !== 'undefined' && navigator.clipboard?.writeText) {
            void navigator.clipboard
              .writeText(payload)
              .then(() => {
                copyBtn.textContent = '已复制';
                setTimeout(() => {
                  if (copyBtn.isConnected) copyBtn.textContent = '复制诊断';
                }, 1400);
              })
              .catch(() => {});
          }
        }
        return;
      }

      const detailToggle = target.closest<HTMLElement>('[data-detail-id]');
      if (detailToggle) {
        const id = Number(detailToggle.dataset.detailId);
        const entry = this.entries.find((x) => x.id === id);
        if (entry) {
          this.detailOverrides.set(id, !this.isDetailExpanded(entry));
          this.scheduleRender(false);
        }
      }
    });

    this.renderNow(true);
  }

  public unmount(): void {
    this.containerEl = null;
    this.listEl = null;
    this.statusEl = null;
    this.pauseBtnEl = null;
    this.bookmarkChipEl = null;
  }

  private scheduleRender(scrollToBottom: boolean): void {
    this.pendingScrollToBottom = this.pendingScrollToBottom || scrollToBottom;
    if (!this.listEl || this.rafPending) return;
    this.rafPending = true;
    requestAnimationFrame(() => {
      this.rafPending = false;
      const shouldScroll = this.pendingScrollToBottom;
      this.pendingScrollToBottom = false;
      this.renderNow(shouldScroll);
    });
  }

  private updateToolbarCounters(): void {
    if (this.bookmarkChipEl) {
      this.bookmarkChipEl.textContent = `★ 书签 (${this.bookmarks.size})`;
    }
    if (this.pauseBtnEl) {
      if (this.paused) {
        const queuedCount = this.pendingPaused.length;
        this.pauseBtnEl.textContent = queuedCount > 0 ? `继续滚动 (暂存 +${queuedCount})` : '继续滚动 (已暂停)';
      } else {
        this.pauseBtnEl.textContent = '暂停滚动';
      }
    }
  }

  private filterEntries(): { matched: LogEntry[]; regexErr: string | null } {
    let compiledRe: RegExp | null = null;
    const kw = this.keyword.trim();
    if (this.useRegex && kw) {
      try {
        compiledRe = new RegExp(kw, 'i');
      } catch {
        return { matched: [], regexErr: '正则表达式语法有误' };
      }
    }

    const minR = LEVEL_RANK[this.minLevel] ?? -1;
    const tagLower = this.tagFilter.trim().toLowerCase();
    const taskLower = this.taskIdFilter.trim().toLowerCase();
    const kwLower = kw.toLowerCase();

    const out: LogEntry[] = [];
    for (const e of this.entries) {
      if (this.bookmarksOnly && !this.bookmarks.has(e.id)) continue;
      if (this.translatedOnly && !(e.translation && e.translation.trim())) continue;
      if ((LEVEL_RANK[e.level] ?? 1) < minR) continue;
      if (this.userActionOnly && e.tag !== 'user_action' && e.source !== 'user') continue;
      if (this.slowOnly && (!e.durationMs || e.durationMs < 500)) continue;
      if (taskLower && (e.taskId || '').toLowerCase() !== taskLower) continue;
      if (tagLower && !e.tag.toLowerCase().includes(tagLower)) continue;
      if (kw) {
        const hay = `${e.message} ${e.translation || ''} ${e.tag} ${e.errorCode || ''} ${e.detail || ''} ${e.caller || ''} ${e.taskId || ''}`;
        if (compiledRe) {
          if (!compiledRe.test(hay)) continue;
        } else if (!hay.toLowerCase().includes(kwLower)) {
          continue;
        }
      }
      out.push(e);
    }
    return { matched: out, regexErr: null };
  }

  private renderNow(scrollToBottom: boolean): void {
    if (!this.listEl) return;
    this.updateToolbarCounters();

    const { matched, regexErr } = this.filterEntries();
    if (this.statusEl) {
      if (regexErr) {
        this.statusEl.textContent = regexErr;
      } else {
        const shown = Math.min(matched.length, MAX_RENDERED_ROWS);
        let zhStat = '';
        if (this.opts.enableTranslationToggle && matched.length > 0) {
          let zhCount = 0;
          for (const e of matched) {
            if (e.translation && e.translation.trim()) zhCount++;
          }
          const pct = Math.round((zhCount / matched.length) * 100);
          zhStat = ` · 已译 ${zhCount} 条 (${pct}%)`;
        }
        this.statusEl.textContent = `${this.opts.sourceLabel} · 匹配 ${matched.length} 条${zhStat}${
          matched.length > shown ? ` (显示最新 ${shown} 条)` : ''
        }`;
      }
    }

    if (regexErr) {
      this.listEl.innerHTML = `<div style="padding: 24px; text-align: center; color: var(--md-sys-color-error);">${escapeHtml(regexErr)}</div>`;
      return;
    }

    if (matched.length === 0) {
      this.listEl.innerHTML = `<div style="padding: 32px; text-align: center; color: var(--md-sys-color-on-surface-variant);">当前过滤条件下暂无日志记录</div>`;
      return;
    }

    const visibleSlice = matched.slice(-MAX_RENDERED_ROWS);
    const htmlRows = visibleSlice
      .map((e) => {
        const starred = this.bookmarks.has(e.id);
        const showDetail = this.isDetailExpanded(e);
        const codePrefix = e.errorCode
          ? `<span class="of-badge of-badge-project of-log-chip">${escapeHtml(e.errorCode)}</span>`
          : '';
        const taskBadge = e.taskId
          ? `<span class="of-badge of-badge-scheme md3-mono of-log-chip" title="关联任务 ID">${highlightMatches(e.taskId, this.keyword, this.useRegex)}</span>`
          : '';
        const goroutineBadge = e.goroutineId
          ? `<span class="of-log-meta md3-mono" title="Go 协程 ID">g#${e.goroutineId}</span>`
          : '';
        const durationBadge =
          e.durationMs && e.durationMs > 0
            ? `<span class="of-log-meta md3-mono ${e.durationMs >= 500 ? 'of-log-slow' : ''}" title="操作耗时">${e.durationMs}ms</span>`
            : '';
        const callerBadge = e.caller
          ? `<span class="of-log-caller md3-mono" title="源码位置">${highlightMatches(e.caller, this.keyword, this.useRegex)}</span>`
          : '';
        const hasDetail = Boolean(e.detail && e.detail.trim());
        const msgHtml = highlightMatches(e.message, this.keyword, this.useRegex);
        const tagHtml = highlightMatches(e.tag, this.keyword, this.useRegex);
        const tsDisplay = e.timestamp.replace('T', ' ').slice(0, 23);

        return `
          <div class="of-log-row">
            <button type="button" class="of-log-star ${starred ? 'bookmarked' : ''}" data-star-id="${e.id}" title="切换书签">
              ${starred ? '★' : '☆'}
            </button>
            <span class="of-log-ts">${escapeHtml(tsDisplay)}</span>
            <span class="of-log-lvl of-log-lvl-${escapeHtml(e.level)}">${escapeHtml(e.level)}</span>
            <span class="of-log-tag" title="${escapeHtml(e.tag)}">${tagHtml}</span>
            <div class="of-log-msg">
              ${codePrefix}${taskBadge}${goroutineBadge}${durationBadge}${callerBadge}${msgHtml}
              ${
                hasDetail
                  ? `<button type="button" class="of-chip of-log-action-chip" data-detail-id="${e.id}">
                      ${showDetail ? '收起详情' : '技术详情'}
                    </button>`
                  : ''
              }
              <button type="button" class="of-chip of-log-action-chip" data-copy-id="${e.id}" title="复制本条日志完整诊断帧 (JSON)">复制诊断</button>
              ${
                this.showTranslation && e.translation && e.translation.trim()
                  ? `<div class="of-log-zh"><span class="of-log-zh-badge">译</span><span>${highlightMatches(e.translation, this.keyword, this.useRegex)}</span></div>`
                  : ''
              }
              ${
                hasDetail && showDetail
                  ? `<div class="of-log-detail">${highlightMatches(e.detail || '', this.keyword, this.useRegex)}</div>`
                  : ''
              }
            </div>
          </div>`;
      })
      .join('');

    this.listEl.innerHTML = htmlRows;
    if (scrollToBottom && !this.paused) {
      this.listEl.scrollTop = this.listEl.scrollHeight;
    }
  }
}
