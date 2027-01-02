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
    includeAllLogs: true,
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
  const submitLabel = draft.submitting
    ? '正在打包全部日志并提交…'
    : draft.channel === 'github_api'
      ? '一键直传 GitHub Issue + 全量日志'
      : draft.channel === 'github'
        ? '一键打包日志并打开 GitHub Issue'
        : draft.channel === 'email_smtp'
          ? '一键通过 SMTP 直发到作者邮箱'
          : draft.channel === 'email_gmail'
            ? '打包日志并用 Gmail 网页版发送'
            : '打包日志并打开邮件客户端发送';

  return `
    <div class="md3-dialog-backdrop" data-feedback-backdrop role="dialog" aria-modal="true" aria-labelledby="feedback-dlg-title">
      <div class="md3-dialog of-feedback-modal">
        <div class="of-modal-head">
          <div>
            <h3 id="feedback-dlg-title" style="margin:0;">问题反馈与功能建议</h3>
            <div class="of-setting-sub" style="margin-top:3px;">
              OmniForge v${esc(appVersion || '0.0.0-dev')} · 支持一键提交到 GitHub Issues 或作者邮箱 <code>asny374yx@gmail.com</code>
            </div>
          </div>
          <button type="button" class="of-icon-btn" data-feedback-action="close" aria-label="关闭反馈窗口" title="关闭 (Esc)">✕</button>
        </div>

        ${draft.errorMsg ? `<div class="of-alert-error" role="alert" style="margin-bottom:10px;">${esc(draft.errorMsg)}</div>` : ''}

        ${
          res
            ? `
          <div class="of-alert-info" style="margin-bottom:12px;">
            <div style="font-weight:600; margin-bottom:4px;">${esc(res.summary)}</div>
            ${
              res.nextSteps && res.nextSteps.length > 0
                ? `<ul style="margin:6px 0 8px; padding-left:18px; font-size:12.5px;">
                    ${res.nextSteps.map((s) => `<li>${esc(s)}</li>`).join('')}
                  </ul>`
                : ''
            }
            <div style="display:flex; gap:8px; flex-wrap:wrap; margin-top:8px;">
              ${
                res.createdIssueUrl
                  ? `<button type="button" class="md3-btn md3-btn-filled md3-btn-sm" data-feedback-open-url="${esc(res.createdIssueUrl)}">打开已创建的 GitHub Issue</button>`
                  : ''
              }
              ${
                res.uploadedGistUrl
                  ? `<button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-feedback-open-url="${esc(res.uploadedGistUrl)}">查看上传的全量日志 Gist</button>`
                  : ''
              }
              ${
                res.bundleZipPath
                  ? `<button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-feedback-action="reveal-bundle">定位全量日志包 (${esc(formatBytes(res.bundleSizeBytes || 0))})</button>`
                  : ''
              }
              <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-feedback-action="copy-report">复制完整反馈与日志摘要</button>
            </div>
          </div>
        `
            : ''
        }

        <div class="of-feedback-scroll">
          <!-- 1. Feedback Type & Target Channel -->
          <div class="of-feedback-row-split">
            <div>
              <div class="of-setting-label" style="margin-bottom:6px;">反馈类型</div>
              <div class="md3-segmented" role="group" aria-label="反馈类型">
                <button type="button" data-feedback-kind="bug" class="${draft.kind === 'bug' ? 'selected' : ''}">🐛 问题反馈 (Bug)</button>
                <button type="button" data-feedback-kind="suggestion" class="${draft.kind === 'suggestion' ? 'selected' : ''}">💡 功能建议</button>
              </div>
            </div>
            <div>
              <div class="of-setting-label" style="margin-bottom:6px;">发送目标</div>
              <div class="md3-segmented" role="group" aria-label="发送目标">
                <button type="button" data-feedback-group="github" class="${isGitHub ? 'selected' : ''}">GitHub Issues</button>
                <button type="button" data-feedback-group="email" class="${!isGitHub ? 'selected' : ''}">作者邮箱 (Gmail)</button>
              </div>
            </div>
          </div>

          <!-- 2. Sub-channel mode -->
          <div class="of-feedback-channel-box">
            ${
              isGitHub
                ? `
              <div style="display:flex; align-items:center; justify-content:space-between; gap:8px; flex-wrap:wrap;">
                <div class="of-setting-sub">
                  目标仓库：<code>asny374/OmniForge</code>（GitHub Issues）
                </div>
                <div class="md3-segmented" role="group" aria-label="GitHub 提交方式">
                  <button type="button" data-feedback-channel="github" class="${draft.channel === 'github' ? 'selected' : ''}">浏览器一键预填（推荐）</button>
                  <button type="button" data-feedback-channel="github_api" class="${draft.channel === 'github_api' ? 'selected' : ''}">Token API 直传</button>
                </div>
              </div>
              <div class="of-setting-sub" style="margin-top:6px;">
                ${
                  draft.channel === 'github'
                    ? '自动打包全部程序日志与用户操作日志为 .zip 并在资源管理器中高亮定位，同时打开已预填标题和日志摘要的 GitHub Issue 页面（可直接把日志包拖入文本框上传）。'
                    : '使用您的 GitHub Personal Access Token 自动将全部脱敏日志上传为 Secret Gist 并直接创建 Issue（Token 仅本次内存使用，关闭或提交后立即清空，绝不落盘）。注意：Gist 链接会附在公开仓库 Issue 正文中，访问该 Issue 的人均可查看该脱敏日志；若含敏感固件信息建议改用作者邮箱渠道。'
                }
              </div>
              ${
                draft.channel === 'github_api'
                  ? `
                <div style="margin-top:8px;">
                  <label class="of-setting-sub" for="fb-gh-token" style="display:block; margin-bottom:4px;">GitHub Personal Access Token（需 <code>public_repo</code>，附带 Gist 全量日志需 <code>gist</code> 权限）</label>
                  <input id="fb-gh-token" type="password" class="md3-input md3-mono" data-feedback-field="githubToken" value="${esc(draft.githubToken)}" placeholder="ghp_xxxxxxxxxxxxxxxxxxxx 或 github_pat_..." autocomplete="off" style="width:100%;" />
                </div>
              `
                  : ''
              }
            `
                : `
              <div style="display:flex; align-items:center; justify-content:space-between; gap:8px; flex-wrap:wrap;">
                <div class="of-setting-sub">
                  收件人：<code>asny374yx@gmail.com</code>
                </div>
                <div class="md3-segmented" role="group" aria-label="邮件发送方式">
                  <button type="button" data-feedback-channel="email_client" class="${draft.channel === 'email_client' ? 'selected' : ''}">本机邮件客户端</button>
                  <button type="button" data-feedback-channel="email_gmail" class="${draft.channel === 'email_gmail' ? 'selected' : ''}">Gmail 网页版</button>
                  <button type="button" data-feedback-channel="email_smtp" class="${draft.channel === 'email_smtp' ? 'selected' : ''}">SMTP 直发附件</button>
                </div>
              </div>
              <div class="of-setting-sub" style="margin-top:6px;">
                ${
                  draft.channel === 'email_smtp'
                    ? '通过您自己的发件箱 SMTP 服务器直接将反馈正文 + 完整日志 .zip 附件发送至 asny374yx@gmail.com（密码仅本次使用，绝不落盘或写入日志）。'
                    : '自动打包全部程序日志与用户操作日志为 .zip 并在资源管理器中高亮定位，同时打开已填好收件人 asny374yx@gmail.com 与日志摘要的写信界面（拖入该 .zip 即可发送全部日志）。'
                }
              </div>
              ${
                draft.channel === 'email_smtp'
                  ? `
                <div class="of-grid-2" style="gap:8px; margin-top:8px;">
                  <div>
                    <label class="of-setting-sub" style="display:block; margin-bottom:2px;">SMTP 服务器</label>
                    <input type="text" class="md3-input md3-mono" data-feedback-field="smtpHost" value="${esc(draft.smtpHost)}" placeholder="smtp.gmail.com / smtp.qq.com" style="width:100%;" />
                  </div>
                  <div>
                    <label class="of-setting-sub" style="display:block; margin-bottom:2px;">端口（465 TLS / 587 STARTTLS）</label>
                    <input type="number" class="md3-input md3-mono" data-feedback-field="smtpPort" value="${esc(draft.smtpPort)}" placeholder="465" style="width:100%;" />
                  </div>
                  <div>
                    <label class="of-setting-sub" style="display:block; margin-bottom:2px;">发件邮箱账号</label>
                    <input type="text" class="md3-input" data-feedback-field="smtpUsername" value="${esc(draft.smtpUsername)}" placeholder="yourname@gmail.com" style="width:100%;" />
                  </div>
                  <div>
                    <label class="of-setting-sub" style="display:block; margin-bottom:2px;">应用专用密码 / 授权码</label>
                    <input type="password" class="md3-input" data-feedback-field="smtpPassword" value="${esc(draft.smtpPassword)}" placeholder="不会保存到本地" autocomplete="off" style="width:100%;" />
                  </div>
                </div>
                <label style="display:flex; align-items:center; gap:6px; margin-top:6px; font-size:12.5px; cursor:pointer;">
                  <input type="checkbox" data-feedback-field="smtpUseTls" ${draft.smtpUseTls ? 'checked' : ''} />
                  <span>使用隐式 SSL/TLS（端口 465 勾选，端口 587 取消以使用 STARTTLS）</span>
                </label>
              `
                  : ''
              }
            `
            }
          </div>

          <!-- 3. Form Fields -->
          <div style="display:flex; flex-direction:column; gap:10px; margin-top:10px;">
            <div>
              <label class="of-setting-label" for="fb-title" style="display:block; margin-bottom:4px;">标题 *</label>
              <input id="fb-title" type="text" class="md3-input" data-feedback-field="title" value="${esc(draft.title)}"
                placeholder="${draft.kind === 'bug' ? '简述遇到的问题，例如：Super 回打包时报错 OF-xxxx' : '简述您的功能建议，例如：希望支持批量导入 xxx'}"
                style="width:100%;" />
            </div>

            <div>
              <label class="of-setting-label" for="fb-desc" style="display:block; margin-bottom:4px;">${draft.kind === 'bug' ? '问题现象与详情 *' : '建议内容与理由 *'}</label>
              <textarea id="fb-desc" class="md3-input" rows="4" data-feedback-field="description"
                placeholder="${draft.kind === 'bug' ? '请描述发生了什么、涉及什么机型/ROM 格式或报错信息…' : '请描述您希望增加什么能力，以及它在什么场景下能帮到您…'}"
                style="width:100%; resize:vertical; font-family:inherit;">${esc(draft.description)}</textarea>
            </div>

            <div>
              <label class="of-setting-label" for="fb-steps" style="display:block; margin-bottom:4px;">${draft.kind === 'bug' ? '复现步骤（选填）' : '期望交互 / 补充说明（选填）'}</label>
              <textarea id="fb-steps" class="md3-input" rows="2" data-feedback-field="stepsToReproduce"
                placeholder="${draft.kind === 'bug' ? '1. 导入 xxx 包  2. 点击 xxx  3. 出现报错…（程序已自动记录操作轨迹）' : '选填：可补充参考工具或具体交互细节…'}"
                style="width:100%; resize:vertical; font-family:inherit;">${esc(draft.stepsToReproduce)}</textarea>
            </div>

            <div>
              <label class="of-setting-label" for="fb-contact" style="display:block; margin-bottom:4px;">您的联系方式（选填，方便回复跟进）</label>
              <input id="fb-contact" type="text" class="md3-input" data-feedback-field="contact" value="${esc(draft.contact)}"
                placeholder="邮箱、GitHub 用户名或社区账号" style="width:100%;" />
            </div>
          </div>

          <!-- 4. All-Logs Bundle Preview -->
          <div class="of-feedback-logs-box">
            <label style="display:flex; align-items:flex-start; gap:8px; cursor:pointer;">
              <input type="checkbox" data-feedback-field="includeAllLogs" ${draft.includeAllLogs ? 'checked' : ''} style="margin-top:3px;" />
              <div style="flex:1;">
                <div class="of-setting-label">打包并上传全部程序日志与用户操作日志（强烈建议勾选）</div>
                <div class="of-setting-sub" style="margin-top:2px;">
                  ${
                    draft.loadingPreview
                      ? '正在统计本地日志文件与操作记录…'
                      : p
                        ? `将自动收集全部 <strong>${p.appLogFileCount}</strong> 个程序日志文件、<strong>${p.ringEntryCount}</strong> 条运行记录（含 <strong>${p.userActionCount}</strong> 条用户操作轨迹）、<strong>${p.deviceLogFileCount}</strong> 份设备日志与 <strong>${p.taskCount}</strong> 项任务快照（原始日志约 ${esc(formatBytes(totalLogBytes))}）。`
                        : '将自动收集全部程序日志、用户操作日志、运行环境与任务快照。'
                  }
                </div>
                <div class="of-setting-sub" style="margin-top:4px; opacity:0.88;">
                  ${esc(p?.redactionNote || '自动脱敏本机用户路径与密码/Token 等敏感字段。')}
                </div>
              </div>
            </label>
          </div>
        </div>

        <div class="md3-dialog-actions" style="margin-top:14px;">
          <button type="button" class="md3-btn md3-btn-outlined" data-feedback-action="close" ${draft.submitting ? 'disabled' : ''}>关闭</button>
          <button type="button" class="md3-btn md3-btn-filled" data-feedback-action="submit" ${draft.submitting ? 'disabled' : ''}>${esc(submitLabel)}</button>
        </div>
      </div>
    </div>
  `;
}
