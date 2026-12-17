import React, { useEffect, useRef, useState } from 'react'
import { Cpu, Monitor, HardDrive, Wrench } from 'lucide-react'
import { RangeField, SetGroup, SetRow } from '../ui/settings'
import { t } from '../i18n'
import { applyDriverSettingChange, driverSettingValues } from '../lib/driverSettings'
import type { DriverSummary, HostReport, Locale, VMInfo } from '../types'
import { Button } from '../ui/controls'
import { Modal } from '../ui/dialog'
import { api } from '../wails'
import { SchemaForm } from './SchemaForm'

const groups = [
  { id: 'compute', label: 'catCompute', icon: Cpu, keys: ['cpus','memory_mib'] },
  { id: 'display', label: 'catGraphics', icon: Monitor, keys: ['gpu','display','display_width','display_height','sdl_scaling'] },
  { id: 'storage', label: 'catStorageNet', icon: HardDrive, keys: ['iso','iso_sha256','ssh_port','port_forwards'] },
  { id: 'advanced', label: 'catAdvanced', icon: Wrench, keys: ['graphics_recovery'] },
] as const

export const DriverVMSettings: React.FC<{ host?: HostReport; onSaved: () => void; locale: Locale; vm: VMInfo; onClose: () => void; onError: (title: string, error: unknown) => void }> = ({ host, onSaved, locale, vm, onClose, onError }) => {
  const [category, setCategory] = useState<string>('compute')
  const [driver, setDriver] = useState<DriverSummary>()
  const [values, setValues] = useState<Record<string, unknown>>({})
  const [changes, setChanges] = useState<Record<string, unknown>>({})
  const baseline = useRef<Record<string, unknown>>({})
  const [busy, setBusy] = useState(false)
  const reportError = useRef(onError)
  reportError.current = onError
  const currentLocale = useRef(locale)
  currentLocale.current = locale
  useEffect(() => {
    let current = true
    setDriver(undefined)
    setValues({})
    setChanges({})
    baseline.current = {}
    api.ListDrivers().then((drivers) => {
      const found = drivers?.find((d) => d.id === vm.driver_id)
      if (current && !found) throw new Error(t(currentLocale.current, 'failGeneric'))
      if (current && found) {
        const initial = driverSettingValues(found, vm)
        baseline.current = initial
        setDriver(found)
        setValues(initial)
      }
    }).catch((err) => { if (current) reportError.current(t(currentLocale.current, 'failGeneric'), err) })
    return () => { current = false }
  }, [vm.driver_id, vm.name])
  const change = (next: Record<string, unknown>, patch: Record<string, unknown>) => {
    setValues(next)
    setChanges((previous) => applyDriverSettingChange(baseline.current, previous, patch))
  }
  const save = async () => {
    setBusy(true)
    try {
      if (Object.keys(changes).length > 0) await api.ApplyDriverVMSettings(vm.driver_id, vm.name, changes)
      onSaved()
      onClose()
    } catch (err) { onError(t(locale, 'failGeneric'), err) }
    finally { setBusy(false) }
  }
  if (!driver) return null
  const schema = driver.settings_schema
  const linux = vm.driver_id === 'community.driver.reims-linux' && !!schema
  const disabled = busy || vm.state !== 'stopped'
  const count = Object.keys(changes).length
  const pages = groups.filter(g => g.keys.some(k => schema?.properties[k]))
  const page = pages.find(g => g.id === category) ?? pages[0]
  const form = (keys?: readonly string[]) => schema && <SchemaForm locale={locale}
    schema={schema} hideFields={keys && Object.keys(schema.properties).filter(k => !keys.includes(k))}
    hideGroupHeader={!!keys} values={values} onChange={change} disabled={disabled} />
  const range = (key: string) => {
    const cpu = key === 'cpus'
    const scale = cpu ? 1 : 1024
    const value = Number(values[key] ?? scale) / scale
    const max = Math.max(value, cpu ? host?.logical_cpus || 16 : Math.floor((host?.total_ram_gb || 16) * 0.85), 2)
    const label = t(locale, cpu ? 'vcpus' : 'guestMemory')
    return <SetRow key={key} disabled={disabled} title={label} dirty={key in changes} block={
      <RangeField value={value} label={label} min={1} max={max} step={cpu ? 1 : 0.25} unit={cpu ? t(locale, 'coresUnit') : 'GB'}
        marks={[1, 2, 4, 6, 8, 12, 16, 24, 32, 48, 64].filter(n => n <= max).map(n => ({ value: n, label: String(n) }))}
        onChange={n => change({ ...values, [key]: Math.round(n * scale) }, { [key]: Math.round(n * scale) })} />
    } />
  }
  const split = linux && page
  return <Modal title={vm.name} className={split ? 'settings-dialog linux-settings' : undefined}
    subtitle={split ? [t(locale, vm.state === 'running' ? 'state_running' : 'state_stopped'), t(locale, 'appliesNextStart')].join(' · ') : undefined}
    closeLabel={t(locale, 'close')} onClose={onClose} dismissable={!busy}>
    {split ? <div className="settings-split">
      <nav className="settings-nav" aria-label={t(locale, 'settings')}>
        {pages.map(({ id, label, icon: Icon }) => <button key={id} type="button" className="nav-item rg-p-nav-item"
          aria-current={page.id === id ? 'page' : undefined} onClick={() => setCategory(id)}>
          <span className={'nav-icon-badge nav-icon-cat-' + id}><Icon size={14} /></span>
          <span className="nav-label">{t(locale, label)}</span>
        </button>)}
      </nav>
      <div className="settings-pane" key={page.id}>
        <h2 className="settings-pane-title">{t(locale, page.label)}</h2>
        <SetGroup>{page.id === 'compute' ? page.keys.filter(k => schema?.properties[k]).map(range) : form(page.keys)}</SetGroup>
      </div>
    </div> : <div className="dialog-body">{form()}</div>}
    <div className="dialog-foot">
      <span className="foot-status muted">{count ? t(locale, 'pendingChanges', { n: count }) : t(locale, 'noChanges')}</span>
      <Button onClick={onClose} disabled={busy}>{t(locale, 'cancel')}</Button>
      <Button variant="primary" busy={busy} disabled={!count || disabled} onClick={() => void save()}>{t(locale, 'save')}</Button>
    </div>
  </Modal>
}
