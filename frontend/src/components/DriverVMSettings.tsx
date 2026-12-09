import React, { useEffect, useRef, useState } from 'react'
import { t } from '../i18n'
import { driverSettingValues } from '../lib/driverSettings'
import type { DriverSummary, Locale, VMInfo } from '../types'
import { Button } from '../ui/controls'
import { Modal } from '../ui/dialog'
import { api } from '../wails'
import { SchemaForm } from './SchemaForm'

export const DriverVMSettings: React.FC<{ locale: Locale; vm: VMInfo; onClose: () => void; onError: (title: string, error: unknown) => void }> = ({ locale, vm, onClose, onError }) => {
  const [driver, setDriver] = useState<DriverSummary>()
  const [values, setValues] = useState<Record<string, unknown>>({})
  const [busy, setBusy] = useState(false)
  const reportError = useRef(onError)
  reportError.current = onError
  useEffect(() => {
    let current = true
    api.ListDrivers().then((drivers) => {
      const found = drivers?.find((d) => d.id === vm.driver_id)
      if (current && found) { setDriver(found); setValues(driverSettingValues(found, vm)) }
    }).catch((err) => { if (current) reportError.current(t(locale, 'failGeneric'), err) })
    return () => { current = false }
  }, [vm, locale])
  const save = async () => {
    setBusy(true)
    try {
      await api.ApplyDriverVMSettings(vm.driver_id, vm.name, values)
      onClose()
    } catch (err) { onError(t(locale, 'failGeneric'), err) }
    finally { setBusy(false) }
  }
  return <Modal title={vm.name} closeLabel={t(locale, 'close')} onClose={onClose} dismissable={!busy}>
    <div className="dialog-body">
      {driver?.settings_schema && <SchemaForm locale={locale} schema={driver.settings_schema} values={values} onChange={setValues} disabled={busy || vm.state !== 'stopped'} />}
    </div>
    <div className="dialog-foot"><Button onClick={onClose} disabled={busy}>{t(locale, 'cancel')}</Button><Button variant="primary" busy={busy} disabled={!driver?.settings_schema || vm.state !== 'stopped'} onClick={() => void save()}>{t(locale, 'save')}</Button></div>
  </Modal>
}
