// Material Design 3 (Material You / Monet) dynamic color generator powered by HCT color space.
// Follows Spec Section 2 GUI Specification:
//   - Seed color -> HCT tonal palettes -> full MD3 light & dark color roles
//   - Instant live switching without restart, zero hardcoded low-contrast colors

import {
  argbFromHex,
  hexFromArgb,
  themeFromSourceColor,
} from '@material/material-color-utilities';
import type { AppearanceConfig, SystemThemeInfo } from '../types/models';

export const DEFAULT_FALLBACK_SEED = '#3B68FF';

export interface ResolvedMonetTheme {
  seedHex: string;
  seedOriginLabel: string;
  isDark: boolean;
  tokens: Record<string, string>;
  previewSwatches: {
    primary: string[];
    secondary: string[];
    tertiary: string[];
    neutral: string[];
  };
}

function normalizeHex(hex: string): string {
  const trimmed = (hex || '').trim();
  if (/^#[0-9A-Fa-f]{6}$/.test(trimmed)) {
    return trimmed.toUpperCase();
  }
  return DEFAULT_FALLBACK_SEED;
}

function hexToRgbTriplet(hex: string): string {
  const clean = hex.replace('#', '');
  const r = parseInt(clean.slice(0, 2), 16);
  const g = parseInt(clean.slice(2, 4), 16);
  const b = parseInt(clean.slice(4, 6), 16);
  return `${r}, ${g}, ${b}`;
}

export function resolveActiveSeedAndDark(
  appearance: AppearanceConfig,
  sysTheme: SystemThemeInfo,
  mediaPrefersDark: boolean,
): { seedHex: string; seedOriginLabel: string; isDark: boolean } {
  let seedHex = DEFAULT_FALLBACK_SEED;
  let seedOriginLabel = '内置默认种子色';

  if (appearance.seedColorSource === 'system') {
    if (sysTheme.accentAvailable && /^#[0-9A-Fa-f]{6}$/.test(sysTheme.accentHex)) {
      seedHex = sysTheme.accentHex.toUpperCase();
      seedOriginLabel = sysTheme.accentSource;
    } else {
      seedHex = DEFAULT_FALLBACK_SEED;
      seedOriginLabel = '系统强调色未读到 · 已回退默认种子色';
    }
  } else {
    seedHex = normalizeHex(appearance.customSeedHex);
    seedOriginLabel = `用户自定义种子色 (${seedHex})`;
  }

  let isDark = false;
  if (appearance.themeMode === 'dark') {
    isDark = true;
  } else if (appearance.themeMode === 'light') {
    isDark = false;
  } else {
    isDark = sysTheme.themeAvailable ? sysTheme.systemIsDark : mediaPrefersDark;
  }

  return { seedHex, seedOriginLabel, isDark };
}

export function computeMonetTheme(
  appearance: AppearanceConfig,
  sysTheme: SystemThemeInfo,
  mediaPrefersDark: boolean,
): ResolvedMonetTheme {
  const { seedHex, seedOriginLabel, isDark } = resolveActiveSeedAndDark(
    appearance,
    sysTheme,
    mediaPrefersDark,
  );

  const sourceArgb = argbFromHex(seedHex);
  const m3 = themeFromSourceColor(sourceArgb);
  const p = m3.palettes.primary;
  const s = m3.palettes.secondary;
  const t = m3.palettes.tertiary;
  const n = m3.palettes.neutral;
  const nv = m3.palettes.neutralVariant;
  const e = m3.palettes.error;

  const tone = (pal: { tone(t: number): number }, val: number): string =>
    hexFromArgb(pal.tone(val)).toUpperCase();

  const tokens: Record<string, string> = isDark
    ? {
        '--md-sys-color-primary': tone(p, 80),
        '--md-sys-color-on-primary': tone(p, 20),
        '--md-sys-color-primary-container': tone(p, 30),
        '--md-sys-color-on-primary-container': tone(p, 90),

        '--md-sys-color-secondary': tone(s, 80),
        '--md-sys-color-on-secondary': tone(s, 20),
        '--md-sys-color-secondary-container': tone(s, 30),
        '--md-sys-color-on-secondary-container': tone(s, 90),

        '--md-sys-color-tertiary': tone(t, 80),
        '--md-sys-color-on-tertiary': tone(t, 20),
        '--md-sys-color-tertiary-container': tone(t, 30),
        '--md-sys-color-on-tertiary-container': tone(t, 90),

        '--md-sys-color-error': tone(e, 80),
        '--md-sys-color-on-error': tone(e, 20),
        '--md-sys-color-error-container': tone(e, 30),
        '--md-sys-color-on-error-container': tone(e, 90),

        '--md-sys-color-surface': tone(n, 10),
        '--md-sys-color-surface-dim': tone(n, 8),
        '--md-sys-color-surface-bright': tone(n, 26),
        '--md-sys-color-surface-container-lowest': tone(n, 7),
        '--md-sys-color-surface-container-low': tone(n, 13),
        '--md-sys-color-surface-container': tone(n, 16),
        '--md-sys-color-surface-container-high': tone(n, 20),
        '--md-sys-color-surface-container-highest': tone(n, 24),

        '--md-sys-color-on-surface': tone(n, 92),
        '--md-sys-color-on-surface-variant': tone(nv, 76),
        '--md-sys-color-outline': tone(nv, 56),
        '--md-sys-color-outline-variant': tone(nv, 28),

        '--md-sys-color-inverse-surface': tone(n, 90),
        '--md-sys-color-inverse-on-surface': tone(n, 20),
        '--md-sys-color-inverse-primary': tone(p, 40),
        '--md-sys-color-scrim': 'rgba(0, 0, 0, 0.56)',
      }
    : {
        '--md-sys-color-primary': tone(p, 40),
        '--md-sys-color-on-primary': tone(p, 100),
        '--md-sys-color-primary-container': tone(p, 90),
        '--md-sys-color-on-primary-container': tone(p, 10),

        '--md-sys-color-secondary': tone(s, 40),
        '--md-sys-color-on-secondary': tone(s, 100),
        '--md-sys-color-secondary-container': tone(s, 90),
        '--md-sys-color-on-secondary-container': tone(s, 10),

        '--md-sys-color-tertiary': tone(t, 40),
        '--md-sys-color-on-tertiary': tone(t, 100),
        '--md-sys-color-tertiary-container': tone(t, 90),
        '--md-sys-color-on-tertiary-container': tone(t, 10),

        '--md-sys-color-error': tone(e, 40),
        '--md-sys-color-on-error': tone(e, 100),
        '--md-sys-color-error-container': tone(e, 90),
        '--md-sys-color-on-error-container': tone(e, 10),

        '--md-sys-color-surface': tone(n, 96),
        '--md-sys-color-surface-dim': tone(n, 90),
        '--md-sys-color-surface-bright': tone(n, 100),
        '--md-sys-color-surface-container-lowest': tone(n, 100),
        '--md-sys-color-surface-container-low': tone(n, 100),
        '--md-sys-color-surface-container': tone(n, 98),
        '--md-sys-color-surface-container-high': tone(n, 94),
        '--md-sys-color-surface-container-highest': tone(n, 91),

        '--md-sys-color-on-surface': tone(n, 10),
        '--md-sys-color-on-surface-variant': tone(nv, 35),
        '--md-sys-color-outline': tone(nv, 55),
        '--md-sys-color-outline-variant': tone(nv, 84),

        '--md-sys-color-inverse-surface': tone(n, 20),
        '--md-sys-color-inverse-on-surface': tone(n, 95),
        '--md-sys-color-inverse-primary': tone(p, 80),
        '--md-sys-color-scrim': 'rgba(0, 0, 0, 0.42)',
      };

  // RGB helper triplets for MD3 state layers (hover 8%, focus/press 12%)
  tokens['--md-sys-rgb-primary'] = hexToRgbTriplet(tokens['--md-sys-color-primary']);
  tokens['--md-sys-rgb-on-surface'] = hexToRgbTriplet(tokens['--md-sys-color-on-surface']);
  tokens['--md-sys-rgb-error'] = hexToRgbTriplet(tokens['--md-sys-color-error']);

  return {
    seedHex,
    seedOriginLabel,
    isDark,
    tokens,
    previewSwatches: {
      primary: [20, 40, 60, 80, 90].map((v) => tone(p, v)),
      secondary: [20, 40, 60, 80, 90].map((v) => tone(s, v)),
      tertiary: [20, 40, 60, 80, 90].map((v) => tone(t, v)),
      neutral: [10, 22, 50, 90, 96].map((v) => tone(n, v)),
    },
  };
}

export function applyMonetThemeToDocument(resolved: ResolvedMonetTheme): void {
  const root = document.documentElement;
  root.dataset.theme = resolved.isDark ? 'dark' : 'light';
  root.style.colorScheme = resolved.isDark ? 'dark' : 'light';
  for (const [key, val] of Object.entries(resolved.tokens)) {
    root.style.setProperty(key, val);
  }
}
