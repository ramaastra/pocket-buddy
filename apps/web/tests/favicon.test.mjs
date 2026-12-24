import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';
import { test } from 'node:test';

const layout = await readFile(new URL('../app/layout.tsx', import.meta.url), 'utf8');
const favicon = await readFile(new URL('../public/favicon.svg', import.meta.url), 'utf8');

test('shared layout declares cache-busted SVG and PNG favicon assets', () => {
  assert.match(layout, /url: '\/favicon\.svg\?v=1', type: 'image\/svg\+xml'/);
  assert.match(layout, /url: '\/favicon-32\.png\?v=1', type: 'image\/png', sizes: '32x32'/);
});

test('standalone favicon preserves the branded wallet mark colors and viewBox', () => {
  assert.match(favicon, /viewBox="0 0 64 64"/);
  for (const color of ['#a994f5', '#9078dc', '#c4b2ff', '#c7f478', '#80dfd0', '#31443a']) {
    assert.ok(favicon.includes(color), `favicon should preserve ${color}`);
  }
});
