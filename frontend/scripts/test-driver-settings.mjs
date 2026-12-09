import assert from 'node:assert/strict'
import test from 'node:test'
import { loadTestModule } from './load-test-module.mjs'

const { driverSettingValues } = await loadTestModule(`export * from './lib/driverSettings'`)
const { vmFeatures, guestFamilyOf } = await loadTestModule(`export * from './lib/endpoints'`)

test('Ubuntu settings preserve falsy values and use only declared settings', () => {
  const driver = { settings_schema: { properties: { cpus: { default: 2 }, network: { default: true }, iso: { default: 'installer.iso' }, ssh_port: { default: 22 } } } }
  const vm = { driver_data: { cpus: 4, network: false, iso: '', ssh_port: 0, qemu_path: 'private.exe', state: 'running' } }
  assert.deepEqual(driverSettingValues(driver, vm), { cpus: 4, network: false, iso: '', ssh_port: 0 })
})

test('Ubuntu capabilities expose console without macOS storage or recovery actions', () => {
  const vm = { driver_id: 'dev.reims.driver.ubuntu', capabilities: ['qmp', 'ssh', 'uefi_iso'], guest_os: { family: 'linux', distro: 'Ubuntu' } }
  const features = vmFeatures(vm)
  assert.equal(guestFamilyOf(vm), 'linux')
  assert.equal(features.screenshot, true)
  assert.equal(features.sendText, true)
  for (const field of ['macos', 'hosted', 'snapshot', 'clone', 'resize', 'affinity', 'suspend']) assert.equal(features[field], false)
  assert.equal(vmFeatures({ driver_id: 'builtin.driver.reims-macos' }).snapshot, true)
})
