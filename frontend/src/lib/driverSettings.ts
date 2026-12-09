import type { DriverSummary, VMInfo } from '../types'

/** Only schema-owned values are sent back; VM metadata is never a setting. */
export function driverSettingValues(driver: DriverSummary, vm: VMInfo): Record<string, unknown> {
  const values: Record<string, unknown> = {}
  for (const [key, prop] of Object.entries(driver.settings_schema?.properties ?? {})) {
    values[key] = vm.driver_data?.[key] ?? prop.default
  }
  return values
}
