import { esc } from './format';

export interface OnboardingStepDef {
  id: string;
  badge: string;
  title: string;
  subtitle: string;
  highlights: Array<{ icon: string; heading: string; desc: string }>;
  tips: string[];
  quickJump?: { label: string; zone: string; tab?: string };
}

export const ONBOARDING_STEPS: OnboardingStepDef[] = [
  {
    id: 'welcome',
    badge: '第 1 / 5 步 · 认识工作台',
    title: '欢迎使用 OmniForge — Windows Android ROM 工作台',
    subtitle:
      'OmniForge 是一款面向 Windows 11 x64 的本机 ROM 解包、改包、可视化移植、回打包与 AVB 重签集成环境，所有核心操作均在本地完成。',
    highlights: [
      {
        icon: '🧭',
        heading: 'IDE 四区联动骨架',
        desc: '左栏「项目/分区树」(Ctrl+B) 管理供体/底包/分区；中区标签页切换各类专业工具；右栏「属性检查器」(Ctrl+Alt+B) 查看选中项详情；底栏「日志控制台」(Ctrl+J) 实时跟踪每一步执行。',
      },
      {
        icon: '⌨️',
        heading: '全局快速直达 (Ctrl+K)',
        desc: '随时按 Ctrl+K 搜索任意功能（如 payload、Super、AVB、SELinux、预设库、反馈等），一键跳转到对应模块。',
      },
      {
        icon: '🛡️',
        heading: '数据与程序严格隔离',
        desc: '所有设置、工程目录、AVB 密钥库、方案/配方与日志都独立保存在 OmniForge_Data/ 中；后续在线更新仅替换程序文件，绝不覆盖您的个人数据。',
      },
    ],
    tips: [
      '支持直接将任意 ROM 压缩包、payload.bin、super.img、boot.img 等文件拖入窗口，程序会自动识别并给出推荐操作。',
    ],
  },
  {
    id: 'unpack',
    badge: '第 2 / 5 步 · 导入与解包',
    title: '整包、OTA、单分区与厂商专有格式全流程处理',
    subtitle: '无论手头是完整线刷包、卡刷 OTA 包，还是单独的分区镜像，都能直接导入体检并解包。',
    highlights: [
      {
        icon: '📦',
        heading: '整包与 OTA 工具集',
        desc: '支持小米 TGZ/ZIP 线刷包解析、payload.bin 分区提取与结构生成、HTTP Range 远程 URL 单分区直提（不用下整包即可提 boot）、sdat2img/.dat.br 转换与深度双包差异对比。',
      },
      {
        icon: '🧱',
        heading: '分区与文件系统能力边界',
        desc: 'ext4 / EROFS 分区支持完整浏览、编辑与回打包；Super 动态分区支持穿透解包、容量预估与 lpmake 重组；F2FS 分区支持只读体检与文件提取。',
      },
      {
        icon: '🧩',
        heading: '三大内置厂商插件',
        desc: '内置三星 Odin (.tar/.md5)、华为 UPDATE.APP 与 OPPO OFP/OPS/OZIP（OZIP 只读解密提取）插件，与主程序分离运行、随时可扩展。',
      },
    ],
    tips: ['操作任何原厂 ROM 前，请务必保留一份完整原包备份；导出成品建议始终选择全新输出目录。'],
    quickJump: { label: '稍后去「整包 / OTA」看看', zone: 'projects', tab: 'packages' },
  },
  {
    id: 'porting',
    badge: '第 3 / 5 步 · 可视化移植看板',
    title: '四列自由编排移植看板 + 41 条内置方案预设库',
    subtitle: '把跨机移植拆成清晰可见、可随时修改和回滚的卡片流水线，不锁死任何操作顺序。',
    highlights: [
      {
        icon: '🗂️',
        heading: '四列自由编排（输入 → 决策 → 修改 → 输出）',
        desc: '输入列绑定供体/底包/外部文件；决策列做分区对照、Prop 合并、VINTF 与 ELF 缺失库分析；修改列执行文件/目录补丁、精简、SELinux 与 Boot 修补；输出列自动完成回打包、Super 重组、AVB 重签与线刷包导出。',
      },
      {
        icon: '📚',
        heading: '41 条 A–J 分类预设（默认全不勾选）',
        desc: '涵盖跨品牌修复、GSI 修复、Prop/VINTF、SELinux、Super/文件系统、AVB、单功能依赖补齐、Boot/Ramdisk 与发布保底导出。插入后每条规则透明可改可删，所有改动均带快照与一键回滚。',
      },
      {
        icon: '📋',
        heading: '诚实边界提示',
        desc: '所有预置移植方案均标注「未真机验证」，工具不会替您隐藏风险或伪造兼容通过；未命中规则、外部工具缺失或分区超限都会明文报告。',
      },
    ],
    tips: ['可将调通的看板一键导出为「移植配方」备份或分享给他人，导入时会先展示完整 Diff 与脚本安全确认。'],
    quickJump: { label: '进入「移植看板」', zone: 'porting' },
  },
  {
    id: 'modding',
    badge: '第 4 / 5 步 · 改包、AVB 与设备诊断',
    title: '改包注入、AVB 离线重签、外部工具链与 ADB 实时日志',
    subtitle: '日常做官改、精简、Root 注入或排错抓日志，全都在同一套界面里协同完成。',
    highlights: [
      {
        icon: '🔧',
        heading: '改包与注入套件',
        desc: '支持 Prop 联动编辑、预装应用精简、一键生成 Magisk/KernelSU 通用模块、离线 Boot/Init_Boot Root 注入、强开 ADB 调试、开机动画/字体替换、APK 资源编译对齐重签与修改配方批量重放。',
      },
      {
        icon: '🔐',
        heading: 'AVB 重签与外部工具链探测',
        desc: '支持 vbmeta 离线重签与 boot AVB2 Hash Footer 写入；可在设置页配置或自动探测 magiskboot / aapt2 / apksigner / zipalign / secilc，缺失时会明确提示放置路径。',
      },
      {
        icon: '📱',
        heading: 'ADB 实时日志中文翻译 & SELinux 补规则',
        desc: '内置常见报错与崩溃的实时中文翻译词典；可从 logcat/dmesg 一键提取 avc: denied 拒绝项，生成 .cil/.te 候选规则（默认不勾选、带 Diff 预览与快照回滚）。',
      },
    ],
    tips: ['刷机前请自行确认目标机型的 Bootloader 解锁状态、信任公钥与 ARB/防回滚版本限制。'],
  },
  {
    id: 'ops',
    badge: '第 5 / 5 步 · 后台运行、更新与一键反馈',
    title: '托盘后台运行、自动检查更新、操作日志与一键反馈',
    subtitle: '最后花几秒了解日常护航功能，并确认您的默认偏好设置即可开始使用。',
    highlights: [
      {
        icon: '🔔',
        heading: '系统托盘后台继续运行',
        desc: '解包或重打包大镜像时点击右上角 × 会最小化到系统托盘继续在后台跑完，任务结束后通过 Windows 系统通知提醒您。',
      },
      {
        icon: '⬆️',
        heading: '启动自动检查更新 & 安全原地升级',
        desc: '启动时自动在后台查询 GitHub Releases 新版本并弹出更新提醒；在线更新强制校验 SHA256SUMS.txt，且完整保留 OmniForge_Data。',
      },
      {
        icon: '📝',
        heading: '全流程操作日志 & 一键反馈',
        desc: '程序运行日志会自动记录您的操作轨迹（可按「仅用户操作」筛选）。遇到 Bug 或有好建议，点击顶栏反馈按钮即可一键提交到 GitHub 或作者邮箱 asny374yx@gmail.com，并自动打包上传全部脱敏日志。',
      },
    ],
    tips: ['之后随时可以点击顶部栏的「？」图标或在「设置」中重新打开本引导。'],
  },
];

export interface OnboardingModalState {
  open: boolean;
  stepIndex: number;
  checkOnStartup: boolean;
  autoPromptOnNewVersion: boolean;
  saving: boolean;
}

export function renderOnboardingModalHtml(state: OnboardingModalState, appVersion: string): string {
  if (!state.open) return '';

  const total = ONBOARDING_STEPS.length;
  const idx = Math.max(0, Math.min(total - 1, state.stepIndex));
  const step = ONBOARDING_STEPS[idx];
  const isFirst = idx === 0;
  const isLast = idx === total - 1;

  return `
    <div class="md3-dialog-backdrop" data-onboarding-backdrop role="dialog" aria-modal="true" aria-labelledby="onboarding-dlg-title">
      <div class="md3-dialog of-onboarding-modal">
        <div class="of-modal-head">
          <div>
            <span class="of-badge of-badge-project">${esc(step.badge)}</span>
            <h3 id="onboarding-dlg-title" style="margin:6px 0 2px; font-size:18px;">${esc(step.title)}</h3>
            <div class="of-setting-sub">${esc(step.subtitle)}</div>
          </div>
          <button type="button" class="of-icon-btn" data-onboarding-action="skip" aria-label="跳过引导" title="跳过并关闭引导">✕</button>
        </div>

        <!-- Step progress pills -->
        <div class="of-onboarding-steps-bar" role="tablist" aria-label="引导步骤">
          ${ONBOARDING_STEPS.map(
            (s, i) => `
            <button type="button" class="of-onboarding-step-pill ${i === idx ? 'active' : i < idx ? 'done' : ''}"
              data-onboarding-goto="${i}" title="${esc(s.title)}">
              <span class="of-onboarding-step-num">${i + 1}</span>
              <span class="of-onboarding-step-label">${esc(s.badge.split('·')[1]?.trim() || s.title)}</span>
            </button>`,
          ).join('')}
        </div>

        <!-- Highlights Grid -->
        <div class="of-onboarding-body">
          <div class="of-onboarding-cards">
            ${step.highlights
              .map(
                (h) => `
              <div class="of-onboarding-card">
                <div class="of-onboarding-card-icon" aria-hidden="true">${h.icon}</div>
                <div class="of-onboarding-card-content">
                  <div class="of-onboarding-card-title">${esc(h.heading)}</div>
                  <div class="of-onboarding-card-desc">${esc(h.desc)}</div>
                </div>
              </div>`,
              )
              .join('')}
          </div>

          ${
            step.tips.length > 0
              ? `<div class="of-alert-info" style="margin-top:12px;">
                  <strong>使用提示：</strong>${step.tips.map((t) => esc(t)).join(' ')}
                </div>`
              : ''
          }

          ${
            isLast
              ? `
            <div class="of-onboarding-prefs">
              <div class="of-setting-label" style="margin-bottom:6px;">快速确认常用偏好（之后可在设置中随时更改）</div>
              <label style="display:flex; align-items:center; gap:8px; font-size:13px; margin-bottom:6px; cursor:pointer;">
                <input type="checkbox" data-onboarding-pref="checkOnStartup" ${state.checkOnStartup ? 'checked' : ''} />
                <span>打开程序时自动在后台检查新版本（OmniForge v${esc(appVersion || '0.0.0-dev')}）</span>
              </label>
              <label style="display:flex; align-items:center; gap:8px; font-size:13px; cursor:pointer;">
                <input type="checkbox" data-onboarding-pref="autoPromptOnNewVersion" ${state.autoPromptOnNewVersion ? 'checked' : ''} />
                <span>发现新版本时主动弹出更新提示框（支持一键下载校验并原地安全更新）</span>
              </label>
            </div>
          `
              : ''
          }
        </div>

        <div class="md3-dialog-actions" style="justify-content:space-between; margin-top:14px;">
          <div style="display:flex; gap:8px; align-items:center;">
            <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-onboarding-action="skip" ${state.saving ? 'disabled' : ''}>跳过引导</button>
            ${
              step.quickJump && !isLast
                ? `<button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-onboarding-jump-zone="${esc(step.quickJump.zone)}" data-onboarding-jump-tab="${esc(step.quickJump.tab || '')}" ${state.saving ? 'disabled' : ''}>${esc(step.quickJump.label)}</button>`
                : ''
            }
          </div>
          <div style="display:flex; gap:8px; align-items:center;">
            ${
              !isFirst
                ? `<button type="button" class="md3-btn md3-btn-outlined" data-onboarding-action="prev" ${state.saving ? 'disabled' : ''}>上一步</button>`
                : ''
            }
            ${
              isLast
                ? `<button type="button" class="md3-btn md3-btn-filled" data-onboarding-action="finish" ${state.saving ? 'disabled' : ''}>${state.saving ? '正在保存…' : '完成引导并开始使用'}</button>`
                : `<button type="button" class="md3-btn md3-btn-filled" data-onboarding-action="next">下一步 (${idx + 2}/${total})</button>`
            }
          </div>
        </div>
      </div>
    </div>
  `;
}
