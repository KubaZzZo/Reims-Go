import type { DriverSummary, VMInfo } from '../types'

/** Only schema-owned values are sent back; VM metadata is never a setting. */
export function driverSettingValues(driver: DriverSummary, vm: VMInfo): Record<string, unknown> {
  const values: Record<string, unknown> = {}
  const data = vm.driver_data ?? {}
  const nested = data.settings
  const settings = nested && typeof nested === 'object' && !Array.isArray(nested)
    ? nested as Record<string, unknown> : data
  for (const [key, prop] of Object.entries(driver.settings_schema?.properties ?? {})) {
    if (Object.prototype.hasOwnProperty.call(settings, key)) values[key] = settings[key]
    else if (prop.default !== undefined) values[key] = prop.default
  }
  return values
}

export function applyDriverSettingChange(
  baseline: Record<string, unknown>,
  changes: Record<string, unknown>,
  next: Record<string, unknown>,
  patch: Record<string, unknown>,
): { values: Record<string, unknown>; changes: Record<string, unknown> } {
  const merged = { ...changes }
  for (const [key, value] of Object.entries(patch)) {
    if (Object.is(value, baseline[key])) delete merged[key]
    else merged[key] = value
  }
  return { values: next, changes: merged }
}
