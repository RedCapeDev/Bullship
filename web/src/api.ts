export type Rule = { conditions: { attr: string; op: string; value: unknown }[]; value: unknown }
export type State = { enabled: boolean; default: unknown; rules: Rule[] }
export type FlagView = { key: string; description: string; project: string; environments: Record<string, State> }
export type Project = { key: string; name: string; description: string }
export type Env = { key: string; name: string }

async function call<T>(method: string, path: string, body?: unknown): Promise<T> {
  const res = await fetch(path, {
    method,
    headers: body === undefined ? undefined : { 'Content-Type': 'application/json' },
    body: body === undefined ? undefined : JSON.stringify(body),
  })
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
