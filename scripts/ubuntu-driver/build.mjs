import { execFileSync } from 'node:child_process'
import { mkdirSync, writeFileSync } from 'node:fs'
import path from 'node:path'
import { REPO_ROOT, resolveStorageRoot, runsPath } from '../debug/paths.mjs'
import { createTemporaryFiles } from '../debug/temporary-files.mjs'

if (process.platform !== 'win32' || process.arch !== 'x64') throw new Error('The development fixture targets Windows x86-64')
const output = runsPath(resolveStorageRoot(), 'ubuntu-driver')
mkdirSync(output, { recursive: true })
const exe = path.join(output, 'ubuntu-driver.exe')
const files = createTemporaryFiles(resolveStorageRoot())
const scratch = files.create('ubuntu-build', process.pid)
try {
  execFileSync('go', ['build', '-buildvcs=false', '-o', exe, './scripts/ubuntu-driver'], {
    cwd: REPO_ROOT, stdio: 'inherit', env: { ...process.env, TEMP: scratch, TMP: scratch, TMPDIR: scratch, GOTMPDIR: scratch },
  })
  files.close(scratch)
} catch (error) {
  console.error(`Build evidence kept in ${scratch}`)
  throw error
}
const manifest = execFileSync(exe, ['manifest'], { encoding: 'utf8' })
writeFileSync(path.join(output, 'plugin.json'), manifest)
console.log(output)
