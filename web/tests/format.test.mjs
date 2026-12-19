import { test } from 'node:test'
import assert from 'node:assert/strict'
import { rollingRange, validPassword, size, percent, datetime, period } from '../src/format.ts'

test('partial time buckets display whole units', () => {
  assert.equal(period(600), '10 分钟')
  assert.equal(period(4200), '1 小时 10 分钟')
  assert.equal(period(86400), '1 天')
  assert.equal(period(95400), '1 天 2 小时 30 分钟')
})

test('rolling windows include the current minute and exclude the next minute', () => {
  assert.deepEqual(rollingRange(3600, 3610_000), {from: 60, to: 3660})
  const now = new Date()
  assert.equal(Date.parse(datetime(now.getTime()/1000)), Math.floor(now.getTime()/60000)*60000)
})
test('password length uses UTF-8 bytes', () => {
  assert.ok(validPassword('abcdefghijkl'))
  assert.ok(validPassword('你好世界'))
  assert.ok(!validPassword(' '.repeat(12)))
  assert.ok(!validPassword('a'.repeat(257)))
  assert.ok(!validPassword('密码'))
})
test('figures distinguish missing data and small values', () => {
  assert.equal(size(-1), '未知')
  assert.equal(size(0), '0 B')
  assert.equal(size(1536), '1.5 KiB')
  assert.equal(percent(0,0),'—')
  assert.equal(percent(1,100000),'< 0.1%')
  assert.equal(percent(1,2),'50.0%')
})
