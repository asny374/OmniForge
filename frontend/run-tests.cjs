'use strict';

const fs = require('node:fs');
const path = require('node:path');
const { spawnSync } = require('node:child_process');

const dir = __dirname;
const files = fs
  .readdirSync(dir)
  .filter((name) => name.endsWith('.test.cjs'))
  .sort();

if (files.length === 0) {
  console.error('No *.test.cjs files found in', dir);
  process.exit(1);
}

for (const file of files) {
  console.log(`=== Running ${file} ===`);
  const res = spawnSync(process.execPath, [path.join(dir, file)], {
    cwd: path.resolve(dir, '..'),
    stdio: 'inherit',
  });
  if (res.status !== 0) {
    process.exit(res.status ?? 1);
  }
}
