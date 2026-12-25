import { listEnvs, listFlags, listKeys, listProjects, listSegments, type ApiKey, type Env, type FlagView, type Project, type Segment } from './api'

export type Page = 'flags' | 'experiments' | 'segments' | 'playground' | 'projects' | 'environments' | 'change-requests' | 'insights' | 'release-templates' | 'signals' | 'webhooks' | 'apikeys' | 'users' | 'service-accounts' | 'roles' | 'pipelines' | 'runs' | 'releases' | 'audit' | 'monitoring'

// Seeded by migration0. Toggles here ask for confirmation and the environment cannot be deleted from the UI.
// ponytail: client-side guard only; move to a server-side `protected` column when more environments need it.
export const PROD = 'production'

export const ui = $state({ page: 'monitoring' as Page, project: 'all', pipeline: '', run: '', cr: '', auditFlag: '', experiment: '', dirty: false, create: '' as '' | 'flag' | 'pipeline' })
export const leave = () => !ui.dirty || confirm('Discard unsaved pipeline changes?')
export function go(page: Page, create: typeof ui.create = '') {
  if (!leave()) return
  ui.dirty = false
  ui.page = page
  ui.project = 'all'
  ui.pipeline = ''
  ui.run = ''
  ui.cr = ''
  ui.auditFlag = ''
  ui.experiment = ''
  ui.create = create
}
export const db = $state({ flags: [] as FlagView[], projects: [] as Project[], segments: [] as Segment[], envs: [] as Env[], keys: [] as ApiKey[], keysReadable: true, loaded: false })
export const toast = $state({ msg: '', tone: 'on' as 'on' | 'off' | 'err' })

export const errMsg = (e: unknown) => String(e instanceof Error ? e.message : e)
export const slug = (v: string) => v.toLowerCase().replace(/[^a-z0-9._-]+/g, '-').replace(/^-/, '')
export const pct = (n: number, d: number) => (d ? Math.round((n / d) * 100) : 0) + '%'

let timer: ReturnType<typeof setTimeout>
export function notify(msg: string, tone: typeof toast.tone = 'on') {
  clearTimeout(timer)
  toast.msg = msg
  toast.tone = tone
  timer = setTimeout(() => (toast.msg = ''), 2600)
}

export function hasStatus(error: unknown, status: number): boolean {
  return typeof error === 'object' && error !== null && 'status' in error && error.status === status
}

export async function refresh() {
  try {
    const [f, p, s, e] = await Promise.all([listFlags(), listProjects(), listSegments(), listEnvs()])
    db.flags = f
    db.projects = p
    db.segments = s
    db.envs = e
    try {
      db.keys = (await listKeys()).filter((x) => !x.revoked_at)
      db.keysReadable = true
    } catch (error) {
      if (!hasStatus(error, 403)) throw error
      db.keys = []
      db.keysReadable = false
    }
  } catch (e) {
    notify(errMsg(e), 'err')
  }
  db.loaded = true
}

// run performs one API change, reports it in a toast and reloads the data.
export async function run(action: () => Promise<unknown>, ok: string, tone: typeof toast.tone = 'on'): Promise<boolean> {
  let done = false
  try {
    await action()
    done = true
    notify(ok, tone)
  } catch (e) {
    notify(errMsg(e), 'err')
  }
  await refresh()
  return done
}

// The autofocus attribute only works on page load; forms opened later focus their first field with this attachment.
export const focus = (el: HTMLElement) => el.focus()

export const jsonInput = (value: unknown, set: (value: unknown) => void) => (el: HTMLInputElement) => {
  const text = JSON.stringify(value)
  const parse = () => {
    try {
      return { value: JSON.parse(el.value) }
    } catch {
      return null
    }
  }
  const shown = parse()
  if (!shown || JSON.stringify(shown.value) !== text) el.value = text
  el.setCustomValidity('')
  el.oninput = () => {
    const next = parse()
    el.setCustomValidity(next ? '' : 'Enter valid JSON, for example true, 10 or "text"')
    if (next) set(next.value)
  }
  el.onchange = () => {
    const next = parse()
    if (next) el.value = JSON.stringify(next.value)
  }
}
