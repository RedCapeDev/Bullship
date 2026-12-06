export type Rule = { conditions: { attr: string; op: string; value: unknown }[]; value: unknown }
export type State = { enabled: boolean; default: unknown; rules: Rule[] }
export type FlagView = { key: string; description: string; project: string; environments: Record<string, State> }
export type Project = { key: string; name: string; description: string }
export type Env = { key: string; name: string }

export type KeyType = 'admin' | 'server' | 'client'

export interface ApiKey {
  id: string
  name: string
  type: KeyType
  env: string
  projects: string[]
  prefix: string
  created_at: string
  last_used_at: string | null
  revoked_at: string | null
  static: boolean
}

const TOKEN_KEY = 'bullship_token'
const unauthListeners = new Set<() => void>()

export function getToken(): string | null {
  try {
    return localStorage.getItem(TOKEN_KEY)
  } catch {
    return null
  }
}

export function setToken(t: string): void {
  try {
    localStorage.setItem(TOKEN_KEY, t)
  } catch {
    // Ignore storage errors.
  }
}

export function clearToken(): void {
  try {
    localStorage.removeItem(TOKEN_KEY)
  } catch {
    // Ignore storage errors.
  }
}

export function onUnauthorized(fn: () => void): () => void {
  unauthListeners.add(fn)
  return () => unauthListeners.delete(fn)
}

async function call<T>(method: string, path: string, body?: unknown): Promise<T> {
  const headers: Record<string, string> = {}
  if (body !== undefined) {
    headers['Content-Type'] = 'application/json'
  }
  const token = getToken()
  if (token) {
    headers['Authorization'] = `Bearer ${token}`
  }
  const res = await fetch(path, {
    method,
    headers: Object.keys(headers).length > 0 ? headers : undefined,
    body: body === undefined ? undefined : JSON.stringify(body),
  })
  if (res.status === 401) {
    clearToken()
    for (const fn of unauthListeners) fn()
    throw new Error(await res.text())
  }
  if (!res.ok) throw new Error(await res.text())
  return (await res.json()) as T
}

export const listFlags = (project?: string) =>
  call<FlagView[]>('GET', project ? `/api/flags?project=${encodeURIComponent(project)}` : '/api/flags')
export const putFlag = async (key: string, description: string, project?: string) => {
  await call('PUT', `/api/flags/${encodeURIComponent(key)}`, { description, project })
}
export const deleteFlag = async (key: string) => {
  await call('DELETE', `/api/flags/${encodeURIComponent(key)}`)
}

export const listEnvs = () => call<Env[]>('GET', '/api/environments')
export const putEnv = async (key: string, name: string) => {
  await call('PUT', `/api/environments/${encodeURIComponent(key)}`, { name })
}
export const deleteEnv = async (key: string) => {
  await call('DELETE', `/api/environments/${encodeURIComponent(key)}`)
}

export const putState = (env: string, flag: string, st: State) =>
  call<State>('PUT', `/api/environments/${encodeURIComponent(env)}/flags/${encodeURIComponent(flag)}`, st)

export const listProjects = () => call<Project[]>('GET', '/api/projects')
export const putProject = (p: Project) =>
  call<Project>('PUT', `/api/projects/${encodeURIComponent(p.key)}`, { name: p.name, description: p.description })
export const deleteProject = async (key: string) => {
  await call('DELETE', `/api/projects/${encodeURIComponent(key)}`)
}

export const listKeys = () => call<ApiKey[]>('GET', '/api/api-keys')
export const createKey = (b: { name: string; type: KeyType; env?: string; projects?: string[] }) =>
  call<{ key: ApiKey; token: string }>('POST', '/api/api-keys', b)
export const revokeKey = async (id: string) => {
  await call('DELETE', `/api/api-keys/${encodeURIComponent(id)}`)
}
