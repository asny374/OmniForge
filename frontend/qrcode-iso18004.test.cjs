'use strict';

const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const ts = require('typescript');

function loadTs(relPath) {
  const fullPath = path.join(__dirname, relPath);
  const source = fs.readFileSync(fullPath, 'utf8');
  const transpiled = ts.transpileModule(source, {
    compilerOptions: {
      module: ts.ModuleKind.CommonJS,
      target: ts.ScriptTarget.ES2022,
    },
    fileName: fullPath,
  }).outputText;
  const mod = { exports: {} };
  const fn = vm.runInThisContext(`(function (exports, require, module, __filename, __dirname) {\n${transpiled}\n})`, {
    filename: fullPath,
  });
  fn(mod.exports, require, mod, fullPath, path.dirname(fullPath));
  return mod.exports;
}

// ISO/IEC 18004 Table 9 parameters for Error Correction Level L, Versions 1..25:
// [totalCodewords, ecPerBlock, g1Blocks, g1DataCW, g2Blocks, g2DataCW]
const EC_TABLE_L = [
  [0, 0, 0, 0, 0, 0],
  [26, 7, 1, 19, 0, 0],
  [44, 10, 1, 34, 0, 0],
  [70, 15, 1, 55, 0, 0],
  [100, 20, 1, 80, 0, 0],
  [134, 26, 1, 108, 0, 0],
  [172, 18, 2, 68, 0, 0],
  [196, 20, 2, 78, 0, 0],
  [242, 24, 2, 97, 0, 0],
  [292, 30, 2, 116, 0, 0],
  [346, 18, 2, 68, 2, 69],
  [404, 20, 4, 81, 0, 0],
  [466, 24, 2, 92, 2, 93],
  [532, 26, 4, 107, 0, 0],
  [581, 30, 3, 115, 1, 116],
  [655, 22, 5, 87, 1, 88],
  [733, 24, 5, 98, 1, 99],
  [815, 28, 1, 107, 5, 108],
  [901, 30, 5, 120, 1, 121],
  [991, 28, 3, 113, 4, 114],
  [1085, 28, 3, 107, 5, 108],
  [1156, 28, 4, 116, 4, 117],
  [1258, 28, 2, 111, 7, 112],
  [1364, 30, 4, 121, 5, 122],
  [1474, 30, 6, 117, 4, 118],
  [1588, 26, 8, 106, 4, 107],
];

const ALIGNMENT_POSITIONS = [
  [],
  [],
  [6, 18],
  [6, 22],
  [6, 26],
  [6, 30],
  [6, 34],
  [6, 22, 38],
  [6, 24, 42],
  [6, 26, 46],
  [6, 28, 50],
  [6, 30, 54],
  [6, 32, 58],
  [6, 34, 62],
  [6, 26, 46, 66],
  [6, 26, 48, 70],
  [6, 26, 50, 74],
  [6, 30, 54, 78],
  [6, 30, 56, 82],
  [6, 30, 58, 86],
  [6, 34, 62, 90],
  [6, 28, 50, 72, 94],
  [6, 26, 50, 74, 98],
  [6, 30, 54, 78, 102],
  [6, 28, 54, 80, 106],
  [6, 32, 58, 84, 110],
];

const GF_EXP = new Uint8Array(512);
const GF_LOG = new Uint8Array(256);
(() => {
  let x = 1;
  for (let i = 0; i < 255; i++) {
    GF_EXP[i] = x;
    GF_LOG[x] = i;
    x <<= 1;
    if (x & 0x100) x ^= 0x11d;
  }
  for (let i = 255; i < 512; i++) GF_EXP[i] = GF_EXP[i - 255];
})();

function gfMul(a, b) {
  if (a === 0 || b === 0) return 0;
  return GF_EXP[GF_LOG[a] + GF_LOG[b]];
}

function bchRemainder(val, poly, polyDegree) {
  let rem = val;
  for (let bit = 30; bit >= polyDegree; bit--) {
    if ((rem >>> bit) & 1) {
      rem ^= poly << (bit - polyDegree);
    }
  }
  return rem;
}

function maskBit(mask, r, c) {
  switch (mask) {
    case 0:
      return (r + c) % 2 === 0;
    case 1:
      return r % 2 === 0;
    case 2:
      return c % 3 === 0;
    case 3:
      return (r + c) % 3 === 0;
    case 4:
      return (Math.floor(r / 2) + Math.floor(c / 3)) % 2 === 0;
    case 5:
      return ((r * c) % 2) + ((r * c) % 3) === 0;
    case 6:
      return (((r * c) % 2) + ((r * c) % 3)) % 2 === 0;
    case 7:
      return (((r + c) % 2) + ((r * c) % 3)) % 2 === 0;
    default:
      throw new Error(`invalid mask ${mask}`);
  }
}

// Independent ISO/IEC 18004 decoder & validator for Byte-mode Level-L QR matrices.
function decodeAndVerifyQRCode(qr) {
  assert.ok(qr && typeof qr === 'object', 'QR result must be an object');
  const { version, size, modules } = qr;
  assert.equal(size, version * 4 + 17, 'size must equal version * 4 + 17');
  assert.equal(modules.length, size, 'row count must equal size');
  for (let r = 0; r < size; r++) {
    assert.equal(modules[r].length, size, `row ${r} width must equal size`);
  }

  // 1. Mandatory dark module at (row = size - 8, col = 8) (ISO/IEC 18004 Section 7.9)
  assert.equal(modules[size - 8][8], true, 'dark module at [size-8][8] must be true');

  // 2. Read Format Information Copy 1 (top-left around finder, MSB=bit14 at (8,0) .. LSB=bit0 at (0,8))
  // ISO/IEC 18004 Figure 25
  const copy1Coords = [
    [0, 8], // bit 0 (LSB)
    [1, 8], // bit 1
    [2, 8], // bit 2
    [3, 8], // bit 3
    [4, 8], // bit 4
    [5, 8], // bit 5
    [7, 8], // bit 6
    [8, 8], // bit 7
    [8, 7], // bit 8
    [8, 5], // bit 9
    [8, 4], // bit 10
    [8, 3], // bit 11
    [8, 2], // bit 12
    [8, 1], // bit 13
    [8, 0], // bit 14 (MSB)
  ];
  let fmt1 = 0;
  for (let i = 0; i < 15; i++) {
    const [r, c] = copy1Coords[i];
    if (modules[r][c]) fmt1 |= 1 << i;
  }

  // 3. Read Format Information Copy 2 (top-right row 8 bits 0..7 + bottom-left col 8 bits 8..14)
  // ISO/IEC 18004 Figure 25
  const copy2Coords = [
    [8, size - 1], // bit 0 (LSB)
    [8, size - 2], // bit 1
    [8, size - 3], // bit 2
    [8, size - 4], // bit 3
    [8, size - 5], // bit 4
    [8, size - 6], // bit 5
    [8, size - 7], // bit 6
    [8, size - 8], // bit 7
    [size - 7, 8], // bit 8
    [size - 6, 8], // bit 9
    [size - 5, 8], // bit 10
    [size - 4, 8], // bit 11
    [size - 3, 8], // bit 12
    [size - 2, 8], // bit 13
    [size - 1, 8], // bit 14 (MSB)
  ];
  let fmt2 = 0;
  for (let i = 0; i < 15; i++) {
    const [r, c] = copy2Coords[i];
    if (modules[r][c]) fmt2 |= 1 << i;
  }

  assert.equal(
    fmt1,
    fmt2,
    `ISO/IEC 18004 format info copies must match (copy1=0x${fmt1.toString(16)}, copy2=0x${fmt2.toString(16)})`,
  );

  const unmaskedFmt = fmt1 ^ 0x5412;
  assert.equal(
    bchRemainder(unmaskedFmt, 0x537, 10),
    0,
    `format info 0x${fmt1.toString(16)} failed BCH(15,5) syndrome check`,
  );
  const ecLevel = (unmaskedFmt >>> 13) & 0b11;
  const mask = (unmaskedFmt >>> 10) & 0b111;
  assert.equal(ecLevel, 0b01, `expected EC level L (01), got ${ecLevel.toString(2)}`);

  // 4. Version Information verification for version >= 7 (ISO/IEC 18004 Figure 26)
  if (version >= 7) {
    let verBL = 0;
    let verTR = 0;
    for (let i = 0; i < 18; i++) {
      const a = size - 11 + (i % 3);
      const b = Math.floor(i / 3);
      if (modules[a][b]) verBL |= 1 << i;
      if (modules[b][a]) verTR |= 1 << i;
    }
    assert.equal(verBL, verTR, 'bottom-left and top-right version info blocks must match');
    assert.equal(bchRemainder(verBL, 0x1f25, 12), 0, 'version info failed BCH(18,6) syndrome check');
    assert.equal(verBL >>> 12, version, 'decoded version info must match qr.version');
  }

  // 5. Build standard function-module mask and verify timing patterns
  const isFunc = Array.from({ length: size }, () => Array(size).fill(false));
  const markRect = (r0, c0, r1, c1) => {
    for (let r = Math.max(0, r0); r <= Math.min(size - 1, r1); r++) {
      for (let c = Math.max(0, c0); c <= Math.min(size - 1, c1); c++) {
        isFunc[r][c] = true;
      }
    }
  };
  markRect(0, 0, 8, 8);
  markRect(0, size - 8, 8, size - 1);
  markRect(size - 8, 0, size - 1, 8);
  for (let i = 0; i < size; i++) {
    isFunc[6][i] = true;
    isFunc[i][6] = true;
  }
  for (let i = 8; i < size - 8; i++) {
    assert.equal(modules[6][i], i % 2 === 0, `horizontal timing pattern mismatch at col ${i}`);
    assert.equal(modules[i][6], i % 2 === 0, `vertical timing pattern mismatch at row ${i}`);
  }
  const align = ALIGNMENT_POSITIONS[version];
  const lastAlign = align.length - 1;
  for (let i = 0; i < align.length; i++) {
    for (let j = 0; j < align.length; j++) {
      if ((i === 0 && j === 0) || (i === 0 && j === lastAlign) || (i === lastAlign && j === 0)) continue;
      const ar = align[i];
      const ac = align[j];
      for (let dr = -2; dr <= 2; dr++) {
        for (let dc = -2; dc <= 2; dc++) {
          const wantDark = Math.max(Math.abs(dr), Math.abs(dc)) !== 1;
          assert.equal(
            modules[ar + dr][ac + dc],
            wantDark,
            `alignment pattern mismatch at v${version} (${ar + dr},${ac + dc})`,
          );
        }
      }
      markRect(ar - 2, ac - 2, ar + 2, ac + 2);
    }
  }
  if (version >= 7) {
    markRect(size - 11, 0, size - 9, 5);
    markRect(0, size - 11, 5, size - 9);
  }

  // 6. Read unmasked data + EC codewords in ISO/IEC 18004 zigzag order
  const [totalCW, ecPerBlock, g1b, g1d, g2b, g2d] = EC_TABLE_L[version];
  const rawBits = [];
  for (let right = size - 1; right >= 1; right -= 2) {
    if (right === 6) right = 5;
    const upward = ((right + 1) & 2) === 0;
    for (let vert = 0; vert < size; vert++) {
      const r = upward ? size - 1 - vert : vert;
      for (let j = 0; j < 2; j++) {
        const c = right - j;
        if (isFunc[r][c]) continue;
        const bit = modules[r][c] !== maskBit(mask, r, c);
        rawBits.push(bit ? 1 : 0);
      }
    }
  }
  assert.ok(rawBits.length >= totalCW * 8, `insufficient data bits for v${version}`);

  const codewords = new Uint8Array(totalCW);
  for (let i = 0; i < totalCW; i++) {
    let b = 0;
    for (let k = 0; k < 8; k++) b = (b << 1) | rawBits[i * 8 + k];
    codewords[i] = b;
  }

  // 7. De-interleave blocks and verify Reed-Solomon syndromes == 0 for every block
  const blocks = [];
  for (let i = 0; i < g1b; i++) blocks.push({ data: new Uint8Array(g1d), ec: new Uint8Array(ecPerBlock) });
  for (let i = 0; i < g2b; i++) blocks.push({ data: new Uint8Array(g2d), ec: new Uint8Array(ecPerBlock) });

  let pos = 0;
  const maxDataLen = Math.max(g1d, g2d);
  for (let i = 0; i < maxDataLen; i++) {
    for (const blk of blocks) {
      if (i < blk.data.length) blk.data[i] = codewords[pos++];
    }
  }
  for (let i = 0; i < ecPerBlock; i++) {
    for (const blk of blocks) {
      blk.ec[i] = codewords[pos++];
    }
  }
  assert.equal(pos, totalCW, 'de-interleaving must consume all codewords');

  for (let bi = 0; bi < blocks.length; bi++) {
    const full = new Uint8Array(blocks[bi].data.length + ecPerBlock);
    full.set(blocks[bi].data, 0);
    full.set(blocks[bi].ec, blocks[bi].data.length);
    for (let r = 0; r < ecPerBlock; r++) {
      const root = GF_EXP[r];
      let evalVal = 0;
      for (let k = 0; k < full.length; k++) {
        evalVal = gfMul(evalVal, root) ^ full[k];
      }
      assert.equal(evalVal, 0, `RS syndrome != 0 for v${version} block ${bi} root alpha^${r}`);
    }
  }

  // 8. Decode Byte-mode bit stream back to UTF-8 string
  const dataBits = [];
  for (const blk of blocks) {
    for (let i = 0; i < blk.data.length; i++) {
      for (let k = 7; k >= 0; k--) dataBits.push((blk.data[i] >>> k) & 1);
    }
  }
  let cursor = 0;
  const readBits = (n) => {
    let v = 0;
    for (let i = 0; i < n; i++) v = (v << 1) | dataBits[cursor++];
    return v;
  };
  const mode = readBits(4);
  assert.equal(mode, 0b0100, `expected Byte mode indicator (0100), got ${mode.toString(2)}`);
  const countBits = version <= 9 ? 8 : 16;
  const byteLen = readBits(countBits);
  const outBytes = new Uint8Array(byteLen);
  for (let i = 0; i < byteLen; i++) outBytes[i] = readBits(8);

  return new TextDecoder().decode(outBytes);
}

function main() {
  const { encodeQRCode } = loadTs('src/ui/qrcode.ts');

  const cases = [
    { name: 'v1 short ASCII', text: 'HELLO' },
    { name: 'v3 share code', text: 'OMNIFORGE-PORT-V1:H4sIAAAAAAAA_demo_payload_test_12345' },
    { name: 'UTF-8 Chinese payload', text: 'OmniForge 移植配方：小米 14 Ultra -> HyperOS 2.0' },
    { name: 'v7+ with version info', text: 'OMNIFORGE-PORT-V1:' + 'A'.repeat(160) },
    { name: 'v10+ with 16-bit byte count', text: 'OMNIFORGE-PORT-V1:' + 'B0123456789'.repeat(28) },
    { name: 'v21+ multi-group RS payload', text: 'OMNIFORGE-PORT-V1:' + 'XYZ9876543210'.repeat(72) },
  ];

  for (const tc of cases) {
    const qr = encodeQRCode(tc.text);
    assert.ok(qr, `encodeQRCode returned null for ${tc.name}`);
    const decoded = decodeAndVerifyQRCode(qr);
    assert.equal(decoded, tc.text, `decoded text mismatch for ${tc.name}`);
  }

  // Exhaustively verify every supported QR version 1..25 at max capacity (and boundary sizes)
  for (let v = 1; v < EC_TABLE_L.length; v++) {
    const [, , g1b, g1d, g2b, g2d] = EC_TABLE_L[v];
    const totalDataCW = g1b * g1d + g2b * g2d;
    const countBits = v <= 9 ? 8 : 16;
    const maxBytes = Math.floor((totalDataCW * 8 - 4 - countBits) / 8);
    const payload =
      `V${v}:` +
      '0123456789abcdefghijklmnopqrstuvwxyz'.repeat(Math.ceil(maxBytes / 36)).slice(0, maxBytes - `V${v}:`.length);
    const qr = encodeQRCode(payload);
    assert.ok(qr, `encodeQRCode returned null for v${v} max payload (${maxBytes} bytes)`);
    assert.equal(qr.version, v, `expected version ${v} for ${maxBytes}-byte payload`);
    const decoded = decodeAndVerifyQRCode(qr);
    assert.equal(decoded, payload, `round-trip decode mismatch for v${v}`);
  }

  // Payload exceeding v25 capacity must return null gracefully
  assert.equal(encodeQRCode('X'.repeat(2000)), null, 'oversized payload should return null');

  console.log('ISO/IEC 18004 QR code format/version/RS/payload round-trip checks passed');
}

main();
