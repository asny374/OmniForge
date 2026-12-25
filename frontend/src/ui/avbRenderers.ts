import type {
  AVBOverview,
  AVBTrustAudit,
  FastbootProjectBaseline,
  FastbootRepackResult,
  FastbootSuperBaseline,
  HashAuditReport,
} from '../types/models';
import { describeAVBFlags, esc, formatBytes } from './format';

export function renderFastbootBaseline(checks: NonNullable<FastbootRepackResult['avb']['baseline']>): string {
  const regressions = checks.filter((check) => check.result === 'regression').length;
  const previous = checks.filter((check) => check.result === 'preexisting').length;
  const unknown = checks.filter((check) => check.result === 'unconfirmed').length;
  const kinds = { trust: '签名链', hash: '摘要', hashtree: '哈希树' };
  const labels = {
    regression: '新增问题',
    retained: '保持通过',
    preexisting: '原包已有问题',
    resolved: '已经修复',
    unconfirmed: '未能比较',
  };
  return `<details ${regressions || previous || unknown ? 'open' : ''}>
    <summary>原包基线对比 · ${checks.length} 项 · ${regressions} 项新增问题 · ${previous} 项原包已有问题 · ${unknown} 项未能比较</summary>
    <ul>${checks
      .map(
        (check) => `<li class="of-prop-path">
      ${esc(check.member)} · ${esc(kinds[check.kind])} · ${esc(labels[check.result])}
      ${check.vbmeta ? ` · ${esc(check.vbmeta)}` : ''}
      ${check.repairIssue ? `<p class="of-setting-sub">${esc(check.repairIssue)}</p>` : ''}</li>`,
      )
      .join('')}</ul>
  </details>`;
}

export function renderTrustAudit(audit: AVBTrustAudit, title: string): string {
  const verified = audit.entries.filter((entry) => entry.status === 'verified').length;
  const mismatched = audit.entries.filter((entry) => entry.status === 'mismatch').length;
  const labels = { verified: '匹配且验签通过', mismatch: '不匹配或验签失败', unchecked: '未确认' };
  return `<details ${verified !== audit.entries.length ? 'open' : ''}>
    <summary>${esc(title)} · ${verified} 项通过 · ${mismatched} 项不一致 · ${audit.entries.length - verified - mismatched} 项未确认</summary>
    <p class="of-setting-sub of-prop-path">所选公钥 SHA-256 ${esc(audit.anchorSha256)}</p>
    <ul>${audit.entries
      .map(
        (entry) =>
          `<li class="of-prop-path">${entry.parent ? `${esc(entry.parent)} → ` : ''}${esc(entry.member || entry.partition || '顶层 vbmeta')}
        · ${esc(labels[entry.status])}${entry.reason ? `（${esc(entry.reason)}）` : ''}</li>`,
      )
      .join('')}</ul>
    <p class="of-setting-sub">结果基于所选公钥和包内可确认的节点。设备实际信任公钥与回滚值仍未验证。</p>
  </details>`;
}

export function renderHashAudit(audit: HashAuditReport, title: string): string {
  const matched = audit.entries.filter((entry) => entry.status === 'match').length;
  const mismatched = audit.entries.filter((entry) => entry.status === 'mismatch').length;
  const labels = { match: '一致', mismatch: '不一致', unchecked: '未检' };
  return `<details ${mismatched ? 'open' : ''}>
    <summary>${esc(title)} · ${matched} 项一致 · ${mismatched} 项不一致 · ${audit.entries.length - matched - mismatched} 项未检</summary>
    ${mismatched ? '<p class="of-alert-error" role="alert">部分镜像的摘要或哈希树不一致。</p>' : ''}
    <p class="of-setting-sub">内容核对依据包内声明。设备信任链和 FEC 纠错数据未检。</p>
    <ul>${audit.entries
      .map(
        (entry) =>
          `<li class="of-prop-path">${esc(entry.member)} · ${entry.kind === 'hashtree' ? '哈希树' : '摘要'} · ${esc(labels[entry.status])}
      ${entry.reason ? `（${esc(entry.reason)}）` : ''} · ${esc(entry.vbmetaMember)}
      ${entry.vbmetaStatus !== 'valid' ? ' · vbmeta 未通过包内验签确认' : ''}</li>`,
      )
      .join('')}</ul>
  </details>`;
}

export function renderAVBOverview(audit: AVBOverview, title = 'AVB 体检'): string {
  if (!audit.vbmeta.length) {
    return '<p class="of-setting-sub">AVB 体检未找到可定位的 vbmeta 节点。未关联的分区仍为未检。</p>';
  }
  const status = {
    valid: '内置公钥验签通过',
    unsigned: '无签名',
    invalid: '内置公钥验签失败',
    unsupported: '暂不支持该验签算法',
  };
  const kinds = { hash: '哈希', hashtree: '哈希树', chain: '链式分区' };
  const footers = audit.vbmeta.filter((entry) => entry.footer).length;
  const unavailable = audit.vbmeta.filter((entry) => !entry.metadata).length;
  return `
    <details>
      <summary>${esc(title)} · ${audit.vbmeta.length} 个节点${footers ? ` · ${footers} 个内嵌 Footer` : ''}${unavailable ? ` · ${unavailable} 个未读到` : ''}</summary>
      <p class="of-setting-sub">设备信任链、设备回滚值和未关联分区仍为未检。</p>
      ${audit.vbmeta
        .map((entry) => {
          const meta = entry.metadata;
          const parents = audit.references.filter((ref) => ref.kind === 'chain' && ref.member === entry.member);
          return `<p class="of-prop-path"><strong>${esc(entry.member)}</strong>${entry.kind === 'footer' ? ' · AVB Footer' : ''}</p>
          ${
            entry.footer
              ? `<p class="of-setting-sub">原始数据 ${formatBytes(entry.footer.originalBytes)} ·
            vbmeta 偏移 ${entry.footer.vbmetaOffset.toLocaleString()} B · 长度 ${formatBytes(entry.footer.vbmetaBytes)}</p>`
              : ''
          }
          ${
            parents.length
              ? `<p class="of-setting-sub of-prop-path">父节点 ${parents
                  .map(
                    (ref) =>
                      esc(ref.vbmetaMember) +
                      (ref.rollbackLocation === undefined ? '' : `（回滚位置 ${ref.rollbackLocation}）`),
                  )
                  .join('、')}</p>`
              : ''
          }
          ${
            meta
              ? `<p class="of-setting-sub">${esc(meta.algorithm)} · ${esc(status[meta.signatureStatus])}
            · 回滚索引 ${esc(meta.rollbackIndex)} · 头部位置 ${meta.rollbackLocation}
            ${meta.flags ? `· flags ${esc(describeAVBFlags(meta.flags))}` : ''}</p>
            ${meta.knownTestKey ? '<p class="of-alert-error">公钥匹配已知 AOSP 测试密钥</p>' : ''}
            ${
              meta.descriptors.length
                ? `<ul>${meta.descriptors
                    .map(
                      (desc) =>
                        `<li>${esc(desc.partition)} · ${esc(kinds[desc.kind])}${desc.rollbackLocation === undefined ? '' : ` · 回滚位置 ${desc.rollbackLocation}`}</li>`,
                    )
                    .join('')}</ul>`
                : '<p class="of-setting-sub">未找到分区描述符。</p>'
            }`
              : `<p class="of-setting-sub">${esc(entry.issue ?? '元数据未读取')}</p>`
          }`;
        })
        .join('')}
      ${
        audit.references.some((ref) => ref.keyMatches === false)
          ? '<p class="of-setting-sub">至少一项链描述符中的公钥与包内对应 vbmeta 的公钥不一致。</p>'
          : ''
      }
    </details>`;
}

export function renderFastbootPartitionBaseline(partitions: FastbootProjectBaseline['partitions']): string {
  if (!partitions?.length) return '';
  return `<details>
    <summary>原包文件系统分区 · ${partitions.length} 项</summary>
    <ul>${partitions
      .map((item) => {
        const name =
          item.slot === undefined
            ? item.member
            : `${item.member} · 槽位 ${item.slot}${item.partition ? ` · ${item.partition}` : ''}`;
        return `<li class="of-prop-path">${esc(name)}${item.filesystem ? ` · ${esc(item.filesystem)}` : ''}${item.issue ? ` · ${esc(item.issue)}` : ''}</li>`;
      })
      .join('')}</ul>
  </details>`;
}

export function renderFastbootSuperBaseline(supers: FastbootProjectBaseline['super']): string {
  if (supers == null) return '<p class="of-setting-sub">此报告生成时未检查 super 布局。重新体检即可补齐。</p>';
  if (!supers.length) return '';
  const states: Record<FastbootSuperBaseline['status'], string> = {
    complete: '布局已检查',
    partial: '部分检查',
    unchecked: '未检',
  };
  return `<details>
    <summary>原包 super 布局 · ${supers.length} 个镜像</summary>
    ${supers
      .map(
        (item) => `<details>
      <summary class="of-prop-path">${esc(item.member)}${item.shards?.length ? ` · ${item.shards.length} 个分片` : ''} · ${states[item.status]}</summary>
      ${item.issue ? `<p class="of-setting-sub">${esc(item.issue)}</p>` : ''}
      ${item.shards?.length ? `<ul>${item.shards.map((shard) => `<li class="of-prop-path">${esc(shard)}</li>`).join('')}</ul>` : ''}
      ${item.slots
        .map((slot) => {
          const layout = slot.layout;
          return `<details>
          <summary>槽位 ${slot.slot} · ${states[slot.status]}</summary>
          ${slot.issue ? `<p class="of-setting-sub">${esc(slot.issue)}</p>` : ''}
          ${
            layout
              ? `<p class="of-setting-sub">${layout.sparse ? 'Android Sparse' : 'Raw'} · ${item.shards?.length ? '分片合计' : '文件'} ${formatBytes(layout.fileBytes)}
            · 逻辑 ${formatBytes(layout.logicalBytes)} · 逻辑块 ${formatBytes(layout.geometry.logicalBlockSize)}
            ${layout.geometry.backup ? ' · 使用备份几何' : ''}${layout.metadataBackup ? ' · 使用备份元数据' : ''}</p>
          <div class="of-super-partitions" tabindex="0" aria-label="原包 super 槽位 ${slot.slot} 的逻辑分区">
            <table class="of-table"><thead><tr><th scope="col">逻辑分区</th><th scope="col">分组</th><th scope="col">容量</th><th scope="col">布局说明</th></tr></thead>
              <tbody>${layout.partitions
                .map(
                  (part) => `<tr><td>${esc(part.name)}</td><td>${esc(part.group)}</td>
                <td>${formatBytes(part.sizeBytes)}</td><td>${esc(part.unavailable ?? '')}</td></tr>`,
                )
                .join('')}</tbody>
            </table>
          </div>`
              : ''
          }
        </details>`;
        })
        .join('')}
    </details>`,
      )
      .join('')}
  </details>`;
}

export function renderFastbootProjectBaseline(baseline: FastbootProjectBaseline): string {
  const noReference = new Set(baseline.noReference);
  const mismatched = baseline.content.entries.filter((entry) => entry.status === 'mismatch').length;
  return `<details>
    <summary>原包体检基线 · ${baseline.images.length} 个分区 · ${mismatched} 项摘要不一致</summary>
    <p class="of-setting-sub">${esc(new Date(baseline.checkedAt).toLocaleString('zh-CN'))} · 原包 ${formatBytes(baseline.sourceBytes)}</p>
    <div class="of-super-partitions" tabindex="0" aria-label="原包体检分区清单">
      <table class="of-table">
        <thead><tr><th scope="col">分区</th><th scope="col">容器与大小</th><th scope="col">包内 AVB 关联</th></tr></thead>
        <tbody>${baseline.images
          .map(
            (image) => `<tr>
          <td class="of-prop-path">${esc(image.member)}</td>
          <td>${image.formatIssue ? '容器头异常' : image.sparse ? 'Android Sparse' : 'Raw'} · ${formatBytes(image.bytes)}
            ${image.sparse && !image.formatIssue ? `<div class="of-setting-sub">逻辑 ${formatBytes(image.logicalBytes)}</div>` : ''}</td>
          <td>${noReference.has(image.member) ? '未找到可关联的引用' : '有包内 AVB 记录'}</td>
        </tr>`,
          )
          .join('')}</tbody>
      </table>
    </div>
    ${renderAVBOverview(baseline.metadata, '原包 AVB 元数据和回滚索引')}
    ${baseline.content.entries.length ? renderHashAudit(baseline.content, '原包 AVB 内容核对') : ''}
    ${baseline.trust ? renderTrustAudit(baseline.trust, '原包可信公钥核对') : ''}
    ${renderFastbootSuperBaseline(baseline.super)}
    ${renderFastbootPartitionBaseline(baseline.partitions)}
    <p class="of-setting-sub">未检项目 · ${baseline.unchecked.map(esc).join('、')}</p>
    <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-result-dir="${esc(baseline.reportDir)}">打开体检报告目录</button>
  </details>`;
}
