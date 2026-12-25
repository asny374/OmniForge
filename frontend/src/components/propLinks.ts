import type { PropRow } from '../types/models';

const miui = (suffix: string) => ['ro.miui.', 'ro.vendor.miui.'].map((p) => p + suffix);
const build = (suffix: string) =>
  ['', 'system.', 'vendor.', 'product.', 'odm.', 'system_ext.', 'bootimage.'].map((p) => 'ro.' + p + 'build.' + suffix);

const groups: [string, string[]][] = [
  [
    '地区与定制版本',
    [...miui('region'), ...miui('cust_variant'), 'ro.product.locale.region', 'ro.product.locale', 'persist.sys.locale'],
  ],
  ['移动网络代码', [...miui('mcc'), ...miui('mnc')]],
  ['定制硬件', miui('cust_hardware')],
  [
    '系统版本',
    [
      'ro.miui.ui.version.name',
      'ro.miui.ui.version.code',
      'ro.mi.os.version.name',
      'ro.mi.os.version.code',
      'ro.mi.os.version.incremental',
      ...build('version.incremental'),
      'ro.build.display.id',
    ],
  ],
  [
    'Android 版本',
    [
      ...build('version.release'),
      ...build('version.release_or_codename'),
      ...build('version.sdk'),
      ...build('version.codename'),
    ],
  ],
  [
    '构建标识',
    [
      ...build('id'),
      ...build('fingerprint'),
      ...build('version.incremental'),
      'ro.build.description',
      'ro.build.display.id',
    ],
  ],
  ['安全补丁日期', [...build('version.security_patch'), 'ro.vendor.build.security_patch']],
  [
    '语言与地区',
    [
      'ro.product.locale',
      'ro.product.locale.language',
      'ro.product.locale.region',
      'persist.sys.locale',
      'persist.sys.language',
      'persist.sys.country',
    ],
  ],
];

export function linkedRows(rows: PropRow[], key: string, exclude: number, custom: string[][]) {
  const reasons = new Map<string, string[]>();
  function include(label: string, keys: string[]) {
    if (!keys.includes(key)) return;
    for (const other of keys) {
      if (other !== key) reasons.set(other, [...(reasons.get(other) ?? []), label]);
    }
  }
  for (const [label, keys] of groups) include(label, keys);
  custom.forEach((keys, i) => include('方案规则 ' + (i + 1), keys));
  reasons.set(key, ['重复声明']);
  return rows
    .filter((row) => row.line !== exclude && reasons.has(row.key))
    .map((row) => ({ ...row, reason: reasons.get(row.key)!.join('、') }));
}
