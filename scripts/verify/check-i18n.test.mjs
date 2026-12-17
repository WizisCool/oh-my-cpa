/** Exercises punctuation and URL-template exemptions in the i18n checker. */
import assert from 'node:assert/strict';
import test from 'node:test';
import { hasCjkHalfWidthParens, hasCjkHalfWidthPunctuation } from './check-i18n.ts';

test('hasCjkHalfWidthPunctuation allows literal URL templates while rejecting Chinese prose punctuation', () => {
  // Valid URL templates and ratios embedded in Chinese copy.
  assert.equal(hasCjkHalfWidthPunctuation('地址：http://{host}:{port}'), false);
  assert.equal(hasCjkHalfWidthPunctuation('地址：http://localhost:{port}'), false);
  assert.equal(hasCjkHalfWidthPunctuation('代理：socks5://{user}:{pass}@{host}:{port}（可选）'), false);
  assert.equal(hasCjkHalfWidthPunctuation('对比度达到 {floor}:1'), false);
  assert.equal(hasCjkHalfWidthPunctuation('访问 https://example.com/a?x=1&y=2，然后重试。'), false);
  assert.equal(hasCjkHalfWidthPunctuation('{n, plural, other {共 # 条}}'), false);

  // Half-width punctuation in surrounding Chinese prose or directly trailing a URL.
  assert.equal(hasCjkHalfWidthPunctuation('地址: http://{host}:{port}'), true);
  assert.equal(hasCjkHalfWidthPunctuation('地址:http://{host}:{port}'), true);
  assert.equal(hasCjkHalfWidthPunctuation('访问 https://example.com/a, 请稍后'), true);
  assert.equal(hasCjkHalfWidthPunctuation('请检查 https://example.com?'), true);
  assert.equal(hasCjkHalfWidthPunctuation('无法连接, 请重试'), true);
  assert.equal(hasCjkHalfWidthPunctuation('当前 UA: {val}'), true);
  assert.equal(hasCjkHalfWidthPunctuation('{name}: 已更新'), true);
});

test('hasCjkHalfWidthParens allows intervals, protocol shorthands, and regex flags', () => {
  assert.equal(hasCjkHalfWidthParens('支持 HTTP(S) 与 SOCKS5(H) 代理'), false);
  assert.equal(hasCjkHalfWidthParens('范围 [0, 1)'), false);
  assert.equal(hasCjkHalfWidthParens('前缀 (?i) 忽略大小写'), false);
  assert.equal(hasCjkHalfWidthParens('配置(可选)'), true);
});
