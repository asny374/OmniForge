import type { FeedbackChannel, FeedbackKind, FeedbackPreview, FeedbackSubmissionResult } from '../types/models';
import { esc, formatBytes } from './format';

export interface FeedbackDraftState {
  open: boolean;
  kind: FeedbackKind;
  targetGroup: 'github' | 'email';
  channel: FeedbackChannel;
  title: string;
  description: string;
  stepsToReproduce: string;
  contact: string;
  includeAllLogs: boolean;
  uploadGist: boolean;
  showAdvanced: boolean;
  githubToken: string;
  smtpHost: string;
  smtpPort: string;
  smtpUsername: string;
  smtpPassword: string;
  smtpFrom: string;
  smtpUseTls: boolean;
  loadingPreview: boolean;
  submitting: boolean;
  errorMsg: string;
  preview: FeedbackPreview | null;
  result: FeedbackSubmissionResult | null;
}

const FB_INCLUDE_LOGS_KEY = 'of_fb_include_logs';

export function loadSavedIncludeLogsPref(): boolean {
  try {
    const raw = window.localStorage.getItem(FB_INCLUDE_LOGS_KEY);
    if (raw === '0') return false;
  } catch {
    // ignore
  }
  return true;
}

export function saveIncludeLogsPref(val: boolean): void {
  try {
    window.localStorage.setItem(FB_INCLUDE_LOGS_KEY, val ? '1' : '0');
  } catch {
    // ignore
  }
}

export function createInitialFeedbackDraft(): FeedbackDraftState {
  return {
    open: false,
    kind: 'bug',
    targetGroup: 'github',
    channel: 'github',
    title: '',
    description: '',
    stepsToReproduce: '',
    contact: '',
    includeAllLogs: loadSavedIncludeLogsPref(),
    uploadGist: false,
    showAdvanced: false,
    githubToken: '',
    smtpHost: 'smtp.gmail.com',
    smtpPort: '465',
    smtpUsername: '',
    smtpPassword: '',
    smtpFrom: '',
    smtpUseTls: true,
    loadingPreview: false,
    submitting: false,
    errorMsg: '',
    preview: null,
    result: null,
  };
}

export function renderFeedbackModalHtml(draft: FeedbackDraftState, appVersion: string): string {
  if (!draft.open) return '';

  const p = draft.preview;
  const totalLogBytes = (p?.appLogTotalBytes ?? 0) + (p?.deviceLogTotalBytes ?? 0);
  const res = draft.result;

  const isGitHub = draft.targetGroup === 'github';
  const targetDisplay = isGitHub ? 'https://github.com/asny374/OmniForge/issues' : 'asny374yx@gmail.com';
  const submitLabel = draft.submitting
    ? '处理中…'
    : draft.channel === 'github_api'
      ? '通过 API 创建 Issue'
      : draft.channel === 'github'
        ? '打开 GitHub Issue 预填页'
        : draft.channel === 'email_smtp'
          ? '通过 SMTP 发送'
          : draft.channel === 'email_gmail'
            ? '用 Gmail 网页版撰写'
            : '用本机邮件客户端撰写';

  const rh = p?.redactionHits;
  const redactionHitSummary = rh
    ? `脱敏预检命中：共 ${rh.total} 项（序列号 ${rh.serials} / IMEI ${rh.imeis} / IP ${rh.ips} / SSID ${rh.wifiSsids} / 邮箱 ${rh.emails} / 凭据 ${rh.credentials}）`
    : '脱敏预检：统计中';

  const behaviorLines = [
    `目标：${targetDisplay}`,
    `日志：${draft.includeAllLogs ? `打包本地日志 zip（${p ? `${p.appLogFileCount} 日志 / ${p.userActionCount} 操作 / ${formatBytes(totalLogBytes)}` : '统计中'}）` : '不附带日志'}`,
    ...(draft.includeAllLogs ? [redactionHitSummary] : []),
    `凭据：Token / SMTP 密码仅本次内存使用，关闭或提交后清空，不落盘`,
    `公开性：${isGitHub ? (draft.channel === 'github_api' && draft.uploadGist ? 'Issue 与 Gist 链接在公开仓库中可见' : 'Issue 正文在公开仓库中可见') : '仅发送至指定收件邮箱'}`,
  ];

  return `
    <div class="md3-dialog-backdrop" data-feedback-backdrop role="dialog" aria-modal="true" aria-labelledby="feedback-dlg-title">
      <div class="md3-dialog of-feedback-modal">
        <div class="of-modal-head">
          <div>
            <h3 id="feedback-dlg-title" style="margin:0;">反馈 / 建议</h3>
            <div class="of-setting-sub md3-mono" style="margin-top:2px;">v${esc(appVersion || '0.0.0-dev')} · ${esc(targetDisplay)}</div>
          </div>
          <button type="button" class="of-icon-btn" data-feedback-action="close" aria-label="关闭" title="关闭 (Esc)">✕</button>
        </div>

        ${draft.errorMsg ? `<div class="of-alert-error" role="alert" style="margin-bottom:10px;">${esc(draft.errorMsg)}</div>` : ''}

        ${
          res
            ? `
          <div class="of-alert-info" style="margin-bottom:10px;">
            <div style="font-weight:600; margin-bottom:4px;">${esc(res.summary)}</div>
            <div style="display:flex; gap:8px; flex-wrap:wrap; margin-top:6px;">
              ${res.createdIssueUrl ? `<button type="button" class="md3-btn md3-btn-filled md3-btn-sm" data-feedback-open-url="${esc(res.createdIssueUrl)}">打开 Issue</button>` : ''}
              ${res.uploadedGistUrl ? `<button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-feedback-open-url="${esc(res.uploadedGistUrl)}">打开 Gist</button>` : ''}
              ${res.bundleZipPath ? `<button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-feedback-action="reveal-bundle">定位日志包 (${esc(formatBytes(res.bundleSizeBytes || 0))})</button>` : ''}
              <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-feedback-action="copy-report">复制 Markdown</button>
            </div>
          </div>
        `
            : ''
        }

        <div class="of-feedback-scroll">
          <div class="of-feedback-row-split">
            <div class="md3-segmented" role="group" aria-label="反馈类型">
              <button type="button" data-feedback-kind="bug" class="${draft.kind === 'bug' ? 'selected' : ''}">Bug</button>
              <button type="button" data-feedback-kind="suggestion" class="${draft.kind === 'suggestion' ? 'selected' : ''}">建议</button>
            </div>
            <div class="md3-segmented" role="group" aria-label="发送目标">
              <button type="button" data-feedback-group="github" class="${isGitHub ? 'selected' : ''}">GitHub Issues</button>
              <button type="button" data-feedback-group="email" class="${!isGitHub ? 'selected' : ''}">邮箱 (asny374yx@gmail.com)</button>
            </div>
          </div>

          <div class="of-feedback-channel-box">
            ${
              isGitHub
                ? `
              <div style="display:flex; align-items:center; justify-content:space-between; gap:8px; flex-wrap:wrap;">
                <span class="of-setting-sub md3-mono">asny374/OmniForge</span>
                <div class="md3-segmented" role="group" aria-label="GitHub 方式">
                  <button type="button" data-feedback-channel="github" class="${draft.channel === 'github' ? 'selected' : ''}">浏览器预填</button>
                  <button type="button" data-feedback-channel="github_api" class="${draft.channel === 'github_api' ? 'selected' : ''}">Token API</button>
                </div>
              </div>
              ${
                draft.channel === 'github_api'
                  ? `
                <div style="margin-top:8px; display:flex; flex-direction:column; gap:6px;">
                  <input id="fb-gh-token" type="password" class="md3-input md3-mono" data-feedback-field="githubToken" value="${esc(draft.githubToken)}" placeholder="GitHub PAT (public_repo / issues:write)" autocomplete="off" style="width:100%;" />
                  <label style="display:flex; align-items:center; gap:6px; font-size:12.5px; cursor:pointer;">
                    <input type="checkbox" data-feedback-field="uploadGist" ${draft.uploadGist ? 'checked' : ''} ${draft.includeAllLogs ? '' : 'disabled'} />
                    <span>附带日志上传 Secret Gist（Gist 链接会出现在公开 Issue 中）</span>
                  </label>
                </div>
              `
                  : ''
              }
            `
                : `
              <div style="display:flex; align-items:center; justify-content:space-between; gap:8px; flex-wrap:wrap;">
                <span class="of-setting-sub md3-mono">asny374yx@gmail.com</span>
                <div class="md3-segmented" role="group" aria-label="邮件方式">
                  <button type="button" data-feedback-channel="email_client" class="${draft.channel === 'email_client' ? 'selected' : ''}">邮件客户端</button>
                  <button type="button" data-feedback-channel="email_gmail" class="${draft.channel === 'email_gmail' ? 'selected' : ''}">Gmail 网页</button>
                  <button type="button" data-feedback-channel="email_smtp" class="${draft.channel === 'email_smtp' ? 'selected' : ''}">SMTP 直发</button>
                </div>
              </div>
              ${
                draft.channel === 'email_smtp'
                  ? `
                <div class="of-grid-2" style="gap:8px; margin-top:8px;">
                  <input type="text" class="md3-input md3-mono" data-feedback-field="smtpHost" value="${esc(draft.smtpHost)}" placeholder="smtp.gmail.com" style="width:100%;" />
                  <input type="number" class="md3-input md3-mono" data-feedback-field="smtpPort" value="${esc(draft.smtpPort)}" placeholder="465" style="width:100%;" />
                  <input type="text" class="md3-input" data-feedback-field="smtpUsername" value="${esc(draft.smtpUsername)}" placeholder="发件账号" style="width:100%;" />
                  <input type="password" class="md3-input" data-feedback-field="smtpPassword" value="${esc(draft.smtpPassword)}" placeholder="应用专用密码" autocomplete="off" style="width:100%;" />
                </div>
                <label style="display:flex; align-items:center; gap:6px; margin-top:6px; font-size:12px; cursor:pointer;">
                  <input type="checkbox" data-feedback-field="smtpUseTls" ${draft.smtpUseTls ? 'checked' : ''} />
                  <span>隐式 TLS（465 勾选 / 587 取消）</span>
                </label>
              `
                  : ''
              }
            `
            }
          </div>

          <div style="display:flex; flex-direction:column; gap:8px; margin-top:10px;">
            <input id="fb-title" type="text" class="md3-input" data-feedback-field="title" value="${esc(draft.title)}" placeholder="标题 *" style="width:100%;" />
            <textarea id="fb-desc" class="md3-input" rows="4" data-feedback-field="description" placeholder="${draft.kind === 'bug' ? '现象 / 错误码 / 机型 *' : '建议内容 *'}" style="width:100%; resize:vertical; font-family:inherit;">${esc(draft.description)}</textarea>
            <textarea id="fb-steps" class="md3-input" rows="2" data-feedback-field="stepsToReproduce" placeholder="${draft.kind === 'bug' ? '复现步骤（选填）' : '使用场景（选填）'}" style="width:100%; resize:vertical; font-family:inherit;">${esc(draft.stepsToReproduce)}</textarea>
            <input id="fb-contact" type="text" class="md3-input" data-feedback-field="contact" value="${esc(draft.contact)}" placeholder="联系方式（选填）" style="width:100%;" />
          </div>

          <div class="of-feedback-logs-box">
            <label style="display:flex; align-items:center; gap:8px; cursor:pointer;">
              <input type="checkbox" data-feedback-field="includeAllLogs" ${draft.includeAllLogs ? 'checked' : ''} />
              <span class="of-setting-label">附带脱敏日志包（.zip）</span>
            </label>
            <ul style="margin:6px 0 0; padding-left:18px; font-size:12px; color:var(--md-sys-color-on-surface-variant);">
              ${behaviorLines.map((l) => `<li>${esc(l)}</li>`).join('')}
            </ul>
            ${
              p?.estimatedBundleFiles?.length
                ? `<details style="margin-top:6px;">
                    <summary class="of-setting-sub" style="cursor:pointer;">展开文件清单（${p.estimatedBundleFiles.length} 项）与脱敏规则</summary>
                    <div class="of-setting-sub" style="margin-top:4px;">${esc(p.redactionNote)}</div>
                    <div class="md3-mono" style="margin-top:4px; font-size:11px; max-height:110px; overflow:auto;">${p.estimatedBundleFiles.map((f) => esc(f)).join(' · ')}</div>
                  </details>`
                : ''
            }
          </div>
        </div>

        <div class="md3-dialog-actions" style="margin-top:12px;">
          <button type="button" class="md3-btn md3-btn-outlined" data-feedback-action="close" ${draft.submitting ? 'disabled' : ''}>关闭</button>
          <button type="button" class="md3-btn md3-btn-filled" data-feedback-action="submit" ${draft.submitting ? 'disabled' : ''}>${esc(submitLabel)}</button>
        </div>
      </div>
    </div>
  `;
}
