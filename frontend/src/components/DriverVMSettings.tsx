import React, { useEffect, useRef, useState } from 'react'
import { t } from '../i18n'
import { applyDriverSettingChange, driverSettingValues } from '../lib/driverSettings'
import type { DriverSummary, Locale, VMInfo } from '../types'
import { Button } from '../ui/controls'
import { Modal } from '../ui/dialog'
import { api } from '../wails'
import { SchemaForm } from './SchemaForm'

export const DriverVMSettings: React.FC<{ locale: Locale; vm: VMInfo; onClose: () => void; onError: (title: string, error: unknown) => void }> = ({ locale, vm, onClose, onError }) => {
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
      onClose()
    } catch (err) { onError(t(locale, 'failGeneric'), err) }
    finally { setBusy(false) }
  }
  return <Modal title={vm.name} closeLabel={t(locale, 'close')} onClose={onClose} dismissable={!busy}>
    <div className="dialog-body">
      {driver?.settings_schema && <SchemaForm locale={locale} schema={driver.settings_schema} values={values} onChange={change} disabled={busy || vm.state !== 'stopped'} />}
    </div>
    <div className="dialog-foot"><Button onClick={onClose} disabled={busy}>{t(locale, 'cancel')}</Button><Button variant="primary" busy={busy} disabled={!driver?.settings_schema || vm.state !== 'stopped'} onClick={() => void save()}>{t(locale, 'save')}</Button></div>
  </Modal>
}
