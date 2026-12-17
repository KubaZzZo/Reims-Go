import assert from 'node:assert/strict'
import test from 'node:test'
import { loadTestModule } from './load-test-module.mjs'

const lib = await loadTestModule(`
  export { uptimeOrigin } from './components/vmPage/uptime'
  export { formatUptime } from './lib/format'
`)

test('a jittery stats poll does not reset the one-second clock', () => {
  assert.equal(lib.uptimeOrigin(0, 7, 7950), 0)
  assert.equal(lib.uptimeOrigin(0, 9, 8500), 0)
  assert.equal(lib.uptimeOrigin(0, 2, 18000), 16000)
  assert.equal(lib.uptimeOrigin(0, 60, 12000), -48000)
})

test('the uptime still shows seconds at hour boundaries', () => {
  assert.equal(lib.formatUptime(3599, 'zh-CN'), '59 分 59 秒')
  assert.equal(lib.formatUptime(3600, 'zh-CN'), '1 小时 0 分 0 秒')
  assert.equal(lib.formatUptime(3601, 'zh-CN'), '1 小时 0 分 1 秒')
})
