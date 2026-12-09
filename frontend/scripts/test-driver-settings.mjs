import assert from 'node:assert/strict'
import test from 'node:test'
import { loadTestModule } from './load-test-module.mjs'

const { applyDriverSettingChange, driverSettingValues } = await loadTestModule(`export * from './lib/driverSettings'`)
const { vmFeatures, guestFamilyOf } = await loadTestModule(`export * from './lib/endpoints'`)

test('nested driver settings preserve falsy values and use only declared settings', () => {
  const driver = { settings_schema: { properties: { cpus: { default: 2 }, network: { default: true }, iso: { default: 'installer.iso' }, ssh_port: { default: 22 } } } }
  const vm = { driver_data: { settings: { cpus: 4, memory_mib: 8192, network: false, iso: '', iso_sha256: 'abc', ssh_port: 0, display: '' }, state: 'running' } }
  const nestedSchema = { settings_schema: { properties: Object.fromEntries(['cpus', 'memory_mib', 'iso', 'iso_sha256', 'gpu', 'display', 'ssh_port', 'network'].map((key) => [key, {}])) } }
  assert.deepEqual(driverSettingValues(nestedSchema, vm), { cpus: 4, memory_mib: 8192, iso: '', iso_sha256: 'abc', display: '', ssh_port: 0, network: false })
  assert.deepEqual(driverSettingValues(driver, vm), { cpus: 4, network: false, iso: '', ssh_port: 0 })
})

test('legacy flat settings remain readable and absent settings use schema defaults', () => {
  const driver = { settings_schema: { properties: { enabled: { default: true }, count: { default: 8 }, path: { default: 'x' }, omitted: {} } } }
  assert.deepEqual(driverSettingValues(driver, { driver_data: { enabled: false, count: 0, path: '' } }), { enabled: false, count: 0, path: '' })
})

test('settings modal state tracks only changed fields for save', () => {
  const original = { cpus: 4, memory_mib: 8192, gpu: false }
  const changes = applyDriverSettingChange(original, {}, { cpus: 6 })
  assert.deepEqual(changes, { cpus: 6 })
  assert.deepEqual(applyDriverSettingChange(original, changes, { cpus: 4 }), {})
  assert.deepEqual(applyDriverSettingChange(original, changes, { gpu: true }), { cpus: 6, gpu: true })
})

test('schema form renders nested and legacy settings without replacing falsy values with defaults', async () => {
  globalThis.window = {}
  try {
    const { render } = await loadTestModule(`
      import { createElement } from 'react'
      import { renderToStaticMarkup } from 'react-dom/server.edge'
      import { TooltipProvider } from './ui/controls'
      import { SchemaForm } from './components/SchemaForm'
      import { driverSettingValues } from './lib/driverSettings'
      export function render(driver, vm) {
        return renderToStaticMarkup(createElement(TooltipProvider, null,
          createElement(SchemaForm, { locale: 'en-US', schema: driver.settings_schema,
            values: driverSettingValues(driver, vm), onChange: () => {} })))
      }
    `)
    const driver = { settings_schema: { properties: {
      cpus: { type: 'integer', title: { 'en-US': 'CPUs' } },
      memory_mib: { type: 'integer', title: { 'en-US': 'Memory' } },
      iso: { type: 'string', title: { 'en-US': 'ISO' }, default: 'installer.iso' },
      gpu: { type: 'boolean', title: { 'en-US': 'GPU' }, default: true },
      ssh_port: { type: 'integer', title: { 'en-US': 'SSH port' }, default: 22 },
    } } }
    const settings = { cpus: 4, memory_mib: 8192, iso: '', gpu: false, ssh_port: 0 }
    for (const data of [settings, { settings }]) {
      const markup = render(driver, { driver_data: data })
      assert.match(markup, /aria-label="CPUs"[^>]*value="4"/)
      assert.match(markup, /aria-label="Memory"[^>]*value="8192"/)
      assert.match(markup, /aria-label="ISO"[^>]*value=""/)
      assert.match(markup, /aria-label="SSH port"[^>]*value="0"/)
      assert.match(markup, /type="checkbox" role="switch" aria-label="GPU"\/>/)
      assert.doesNotMatch(markup, /installer.iso/)
    }
  } finally {
    delete globalThis.window
  }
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
