// Global frontend user operation logger.
// Captures UI navigation, button/action triggers, switches, and dialog actions into the unified
// Go applog ring & disk logs (tag="user_action", source="user") while strictly avoiding secrets.

import { Backend } from '../bridge/backend';
import type { UserActionEvent } from '../types/models';

const FLUSH_INTERVAL_MS = 450;
const MAX_QUEUE_SIZE = 40;

let queue: UserActionEvent[] = [];
let flushTimer: number | null = null;
let installedRoot: HTMLElement | null = null;
let lastDedupKey = '';
let lastDedupTime = 0;

function cleanLabel(raw: string | null | undefined, maxLen = 72): string {
  const s = (raw || '').replace(/\s+/g, ' ').trim();
  if (!s) return '';
  return s.length > maxLen ? `${s.slice(0, maxLen - 1)}…` : s;
}

function isSensitiveElement(el: HTMLElement): boolean {
  if (el instanceof HTMLInputElement) {
    if (el.type === 'password') return true;
    const hint = `${el.name || ''} ${el.id || ''} ${el.dataset.role || ''} ${el.dataset.feedbackField || ''} ${el.placeholder || ''}`;
    if (/pass|token|secret|keystore|smtp/i.test(hint)) return true;
  }
  return false;
}

function describeInteractiveTarget(el: HTMLElement): { action: string; target: string; detail: string } | null {
  const btn = el.closest<HTMLElement>(
    'button, [role="tab"], [data-action], [data-zone], [data-sidebar-project-tab], [data-porting-action], [data-ide-jump-tool], [data-open-path], [data-preset-id], [data-feedback-action], [data-onboarding-action]',
  );
  if (btn) {
    const label =
      cleanLabel(btn.getAttribute('aria-label')) ||
      cleanLabel(btn.textContent) ||
      cleanLabel(btn.getAttribute('title')) ||
      '按钮';
    const attrs: string[] = [];
    const pickAttr = (name: string) => {
      const v = btn.getAttribute(name);
      if (v) attrs.push(`${name}=${cleanLabel(v, 48)}`);
    };
    pickAttr('data-zone');
    pickAttr('data-sidebar-project-tab');
    pickAttr('data-action');
    pickAttr('data-porting-action');
    pickAttr('data-ide-jump-tool');
    pickAttr('data-feedback-action');
    pickAttr('data-onboarding-action');
    pickAttr('data-role');

    const target = attrs[0] || btn.tagName.toLowerCase();
    const detail = attrs.join(' ');
    return {
      action: `点击「${label}」`,
      target,
      detail,
    };
  }
  return null;
}

export function recordUserAction(action: string, target = 'ui', detail = ''): void {
  const cleanAct = cleanLabel(action, 200);
  if (!cleanAct) return;

  const now = Date.now();
  const dedupKey = `${cleanAct}|${target}|${detail}`;
  if (dedupKey === lastDedupKey && now - lastDedupTime < 250) {
    return;
  }
  lastDedupKey = dedupKey;
  lastDedupTime = now;

  queue.push({
    action: cleanAct,
    target: cleanLabel(target, 120),
    detail: cleanLabel(detail, 400),
  });
  if (queue.length >= MAX_QUEUE_SIZE) {
    void flushUserActionsNow();
    return;
  }
  if (flushTimer === null && typeof window !== 'undefined') {
    flushTimer = window.setTimeout(() => {
      flushTimer = null;
      void flushUserActionsNow();
    }, FLUSH_INTERVAL_MS);
  }
}

export async function flushUserActionsNow(): Promise<void> {
  if (flushTimer !== null && typeof window !== 'undefined') {
    window.clearTimeout(flushTimer);
    flushTimer = null;
  }
  if (queue.length === 0) return;
  const batch = queue;
  queue = [];
  try {
    await Backend.logUserActionBatch(batch);
  } catch {
    // Telemetry must never interrupt normal user interactions
  }
}

export function installGlobalUserActionTracker(rootEl: HTMLElement): void {
  if (installedRoot === rootEl) return;
  installedRoot = rootEl;

  rootEl.addEventListener(
    'click',
    (ev) => {
      const target = ev.target as HTMLElement | null;
      if (!target) return;
      const desc = describeInteractiveTarget(target);
      if (desc) {
        recordUserAction(desc.action, desc.target, desc.detail);
      }
    },
    true,
  );

  rootEl.addEventListener(
    'change',
    (ev) => {
      const target = ev.target as HTMLElement | null;
      if (!target || isSensitiveElement(target)) return;
      if (target instanceof HTMLInputElement && (target.type === 'checkbox' || target.type === 'radio')) {
        const labelEl = target.closest('label');
        const label =
          cleanLabel(target.getAttribute('aria-label')) ||
          cleanLabel(labelEl?.textContent) ||
          cleanLabel(target.dataset.role) ||
          '开关选项';
        recordUserAction(
          `${target.checked ? '开启' : '关闭'}「${label}」`,
          target.dataset.role ? `data-role=${target.dataset.role}` : target.type,
          `checked=${target.checked}`,
        );
      } else if (target instanceof HTMLSelectElement) {
        const selectedText = cleanLabel(target.options[target.selectedIndex]?.textContent || target.value, 64);
        const role = target.dataset.role || target.name || target.id || 'select';
        recordUserAction(`切换下拉选项「${selectedText}」`, `select:${role}`, `value=${cleanLabel(target.value, 64)}`);
      }
    },
    true,
  );
}
