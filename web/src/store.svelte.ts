import { listEnvs, listFlags, listKeys, listProjects, listSegments, type ApiKey, type Env, type FlagView, type Project, type StoredSegment } from './api'

const pages = ['flags', 'experiments', 'segments', 'playground', 'projects', 'environments', 'change-requests', 'insights', 'release-templates', 'signals', 'webhooks', 'apikeys', 'users', 'service-accounts', 'roles', 'pipelines', 'runs', 'releases', 'audit', 'monitoring'] as const
export type Page = (typeof pages)[number]

export const ui = $state({ page: 'monitoring' as Page, project: 'all', flag: '', pipeline: '', run: '', cr: '', auditFlag: '', experiment: '', dirty: false, create: '' as '' | 'flag' | 'pipeline' })
export const leave = () => !ui.dirty || confirm('Discard unsaved pipeline changes?')
export function go(page: Page, create: typeof ui.create = '') {
  if (!leave()) return false
  ui.dirty = false
  ui.page = page
  ui.project = 'all'
  ui.flag = ''
  ui.pipeline = ''
  ui.run = ''
  ui.cr = ''
  ui.auditFlag = ''
  ui.experiment = ''
  ui.create = create
  return true
}

const openObject: Partial<Record<Page, 'flag' | 'experiment' | 'pipeline' | 'run' | 'cr'>> = {
  flags: 'flag',
  experiments: 'experiment',
  pipelines: 'pipeline',
  runs: 'run',
  'change-requests': 'cr',
}

export function link() {
  const field = openObject[ui.page]
  const id = field && ui[field]
  return `#/${ui.page}${id ? '/' + encodeURIComponent(id) : ''}`
}

function decode(text: string) {
  try {
    return decodeURIComponent(text)
  } catch {
    return ''
  }
}

export function openLink(hash: string) {
  const [, name = '', id = ''] = hash.split('/')
  const page = pages.find((p) => p === name)
  if (page && hash !== link()) {
    const project = page === ui.page ? ui.project : 'all'
    if (!go(page)) return history.pushState(null, '', link())
    ui.project = project
    const field = openObject[page]
    if (field) ui[field] = decode(id)
  }
  history.replaceState(null, '', link())
}
export const db = $state({ flags: [] as FlagView[], projects: [] as Project[], segments: [] as StoredSegment[], envs: [] as Env[], keys: [] as ApiKey[], keysReadable: true, loaded: false, failed: false })
export const onInProduction = (flag: FlagView) => db.envs.some((e) => e.production && flag.environments[e.key]?.enabled)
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
    db.failed = false
    try {
      db.keys = (await listKeys()).filter((x) => !x.revoked_at)
      db.keysReadable = true
    } catch (error) {
      if (!hasStatus(error, 403)) throw error
      db.keys = []
      db.keysReadable = false
    }
  } catch (e) {
    db.failed = true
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
