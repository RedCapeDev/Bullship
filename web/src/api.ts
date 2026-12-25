export type Condition = { attr: string; op: string; value: unknown }
export type Rollout = { percent: number; stickiness?: string }
export type Variant = { value: unknown; weight: number }
export type Rule = { conditions: Condition[]; segments?: string[]; value: unknown; rollout?: Rollout; variants?: Variant[] }
export type State = { enabled: boolean; default: unknown; rules: Rule[]; version?: number }
export type StateVersion = { id: number; at: string; actor_name: string; state: State | null }
export type Change = { op: 'set_state' | 'clear_state'; flag: string; payload?: State; base_version: number; expected_version?: number }
export type Approval = { user_id: number; at: string }
export type ChangeRequest = {
  id: number
  project: string
  env: string
  title: string
  state: 'draft' | 'in_review' | 'approved' | 'scheduled' | 'applied' | 'rejected' | 'cancelled' | 'conflict' | 'failed'
  author_id: number
  changes: Change[]
  approvals: Approval[]
  scheduled_at?: string
  error?: string
  created_at: string
  updated_at: string
  revision: string
}
export type ConditionExplanation = {
  attr: string
  op: string
  expected: unknown
  actual: unknown
  missing: boolean
  matched: boolean
  segment?: string
  truncated?: boolean
}
export type RuleExplanation = {
  outcome: 'matched' | 'conditions' | 'rollout' | 'not_reached'
  conditions: ConditionExplanation[]
  missing_segments?: string[]
  rollout?: { attr: string; missing: boolean; bucket?: number; limit?: number }
}
export type Explanation = { value: unknown; reason: string; enabled: boolean; rules: RuleExplanation[] }
export type CRSettings = { project: string; env: string; enabled: boolean; required_approvals: number }
export type FlagDetails = { description: string; owner: string; purpose: '' | 'release' | 'experiment' | 'operational' | 'permission'; remove_by: string }
export type FlagView = FlagDetails & { key: string; project: string; environments: Record<string, State> }
export type Project = { key: string; name: string; description: string; visibility: 'open' | 'protected' | 'private' }
export type Env = { key: string; name: string; production: boolean }
export type Segment = { key: string; name: string; description: string; project: string; conditions: Condition[] }
export type StoredSegment = Segment & { revision: string }
export type SegmentUse = { flag: string; env: string; rule: number }

export type KeyType = 'admin' | 'server' | 'client'
export type Permission =
  | 'flag.create'
  | 'flag.update'
  | 'flag.delete'
  | 'state.write'
  | 'project.manage'
  | 'env.manage'
  | 'segment.manage'
  | 'apikey.manage'
  | 'user.manage'
  | 'changerequest.approve'
  | 'audit.read'
export type Grant = { perm: Permission; envs?: string[] }
export type Role = { key: string; name: string; type: 'root' | 'project'; grants: Grant[]; builtin?: boolean }
export type Group = { key: string; name: string; oidc_claim_value: string; members: number[] }
export type Assignment = {
  project: string
  principal_type: 'user' | 'group' | 'service_account'
  principal_id: string
  role: string
}
export type User = { id: number; email: string; name: string; root_role: string; disabled: boolean; created_at: string }
export type ServiceAccount = { id: number; name: string; root_role: string; created_at: string }

export type Graph = { nodes: GNode[]; edges: GEdge[] }
export type GNode = { id: string; type: string; label: string; params: Record<string, unknown>; position: { x: number; y: number } }
export type When = { param: string; op: '==' | '!='; value: string }
export type GEdge = { id: string; source: string; target: string; on: '' | 'success' | 'failure' | 'always'; when?: When | null }
export type PlanNode = {
  id: string
  type: string
  label: string
  params: Record<string, unknown>
  will_run: boolean
  reason: string
  error: string
  parent: string
  job?: { image: string; command: string[] | null; args: string[] | null; env: Record<string, string> | null; namespace: string; service_account: string }
}
export type Pipeline = {
  id: string
  project: string
  name: string
  version: number
  graph?: Graph
  created_at: string
  updated_at: string
  versions?: { version: number; author: string; created_at: string }[]
}
export type RunStatus = 'pending' | 'running' | 'waiting' | 'succeeded' | 'failed' | 'cancelled'
export type Step = {
  run_id: string
  node_id: string
  status: RunStatus | 'skipped'
  job_name: string
  output: Record<string, string>
  log?: string
  started_at: string | null
  finished_at: string | null
  error: string
}
export type Run = {
  id: string
  pipeline_id: string
  version: number
  parent_run_id: string
  parent_node: string
  params: Record<string, string>
  status: RunStatus
  actor: string
  created_at: string
  started_at: string | null
  finished_at: string | null
  error: string
  steps?: Step[]
}
export type Release = { pipeline_id: string; env: string; version: string; run_id: string; at: string }
export type AuditEvent = {
  id: number
  at: string
  actor_type: string
  actor_id: string
  actor_name: string
  ip: string
  user_agent: string
  type: string
  project: string
  env: string
  flag: string
  target: string
  before: unknown
  data: unknown
}
export type Point = { t: string; count: number }
export type FlagInsights = {
  flag: string
  from: string
  to: string
  granularity: 'hour' | 'day'
  total: number
  series: Point[]
  envs: Record<string, number>
  reasons: Record<string, number>
}
export type ClientInfo = { key_id: string; app: string; sdk: string; last_seen: string; requests_last_hour: number; instances: number }
export type StaleFlag = { flag: string; project: string; kind: 'unused' | 'constant' | 'overdue'; last_evaluated?: string; value?: unknown; code_references?: number; owner?: string; purpose?: string; remove_by?: string }
export type CodePlace = { path: string; line: number }
export type CodeFlagRepo = { repo: string; branch: string; commit: string; scanned_at: string; places: CodePlace[] }
export type FlagCodeReferences = { flag: string; covered: boolean; places: number; repos: CodeFlagRepo[] }
export type ReleaseMilestone = { name: string; rules: Rule[]; advance_after: string }
export type ReleaseTemplate = { key: string; name: string; description: string; milestones: ReleaseMilestone[] }
export type Safeguard = { endpoint?: string; filters?: Condition[]; query?: string; op?: '<' | '>'; value?: number; rollback: boolean }
export type MetricCheck = { safeguard: number; at?: string; value?: number; error?: string }
export type ReleasePlan = {
  id: number
  template: string
  project: string
  flag: string
  env: string
  current: number
  state: 'active' | 'paused' | 'awaiting_approval' | 'completed' | 'rolled_back'
  reason: string
  safeguards: Safeguard[]
  started_at: string
  milestone_started_at: string
  pending_cr: number | null
}
export type ReleaseView = ReleasePlan & { milestones: ReleaseMilestone[]; checks?: MetricCheck[] }
export type ReleaseVerb = 'advance' | 'pause' | 'resume' | 'rollback' | 'stop'
export type SignalEndpoint = { key: string; name: string; created_at: string; old_token_until?: string }
export type SignalRecord = { id: number; received_at: string; payload: unknown }
export type Action = { type: 'enable_flag' | 'disable_flag'; project: string; env: string; flag: string }
export type ActionSet = {
  key: string
  name: string
  endpoint: string
  filters: Condition[]
  actions: Action[]
  service_account_id: number
  cooldown_seconds: number
  enabled: boolean
  last_fired_at: string | null
  problems: ActionProblem[]
}
export type ActionProblem = { action: Action; error: string }
export type ActionSetCheck = { matches: boolean; filters: (Condition & { matches: boolean })[]; problems: ActionProblem[] }
export type ActionRun = {
  id: number
  action_set: string
  at: string
  signal_id: number
  status: 'ok' | 'failed'
  results: { action: Action; changed: boolean; error?: string }[]
}
export type Webhook = {
  key: string
  host: string
  format: 'json' | 'slack'
  events: string[]
  projects: string[]
  enabled: boolean
  created_at: string
  last_delivery_at: string | null
  last_error: string
  failing_since: string | null
  next_attempt_at: string | null
  skipped: number
}
export type WebhookInput = { url?: string; format: Webhook['format']; events: string[]; projects: string[]; enabled: boolean }
export type RunRequest = { version?: number; params: Record<string, string> }

export type MetricKind = 'conversion' | 'value'
export type MetricDirection = 'increase' | 'decrease'
export type ExperimentMetric = { key: string; kind: MetricKind; direction: MetricDirection; primary: boolean }
export type Experiment = {
  key: string
  name: string
  project: string
  env: string
  flag: string
  rule: number
  unit_attr?: string
  control: number
  variants?: Variant[]
  metrics: ExperimentMetric[]
  state: 'draft' | 'running' | 'stopped'
  created_at: string
  started_at?: string
  stopped_at?: string
  shipped?: number
  shipping?: number
  ship_request?: number
}
export type ExperimentDraft = Pick<Experiment, 'name' | 'env' | 'flag' | 'rule' | 'control' | 'metrics'>
export type ResultStatus = 'bad_sample_ratio' | 'collecting' | 'no_difference_yet' | 'better' | 'worse'
export type Comparison = { diff: number; low: number; high: number; relative?: number; significant: boolean }
export type ExperimentArm = {
  variant: number
  value: unknown
  control: boolean
  units: number
  converted: number
  sum: number
  mean: number
  comparison?: Comparison
  status?: ResultStatus
}
export type ExperimentMetricResult = ExperimentMetric & { arms: ExperimentArm[] }
export type ExperimentResults = {
  experiment: Experiment
  status: ResultStatus
  sample_ratio: number
  mismatched: number
  metrics: ExperimentMetricResult[]
}

export type MonitorStatus = { prometheus: boolean; kube: boolean; namespaces: string[] }
export type PodContainer = {
  name: string
  image: string
  ready: boolean
  restarts: number
  cpu_request: number | null
  cpu_limit: number | null
  memory_request: number | null
  memory_limit: number | null
}
export type MonitorPod = {
  name: string
  phase: string
  ready: string
  restarts: number
  node: string
  started_at: string | null
  containers: PodContainer[]
}
export type Metric = 'cpu' | 'memory' | 'restarts' | 'network_rx' | 'network_tx'
export type MetricRange = '1h' | '6h' | '24h' | '7d'
export type MetricUnit = 'cores' | 'bytes' | 'count' | 'bytes/s'
export type MetricSeries = { unit: MetricUnit; series: { pod: string; points: [number, number][] }[] }
export type MonitorSummary = {
  pods: number | null
  running: number | null
  not_ready: number | null
  restarts_24h: number | null
  cpu_cores: number | null
  memory_bytes: number | null
}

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
  service_account_id: number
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

async function send(method: string, path: string, body?: unknown, signal?: AbortSignal, extra?: Record<string, string>): Promise<Response> {
  const headers: Record<string, string> = { ...extra }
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
    signal,
  })
  if (res.status === 401) {
    clearToken()
    for (const fn of unauthListeners) fn()
    throw new Error(await res.text())
  }
  if (!res.ok) throw Object.assign(new Error(await res.text()), { status: res.status })
  return res
}

let pending = 0
let silent = false
const pendingListeners = new Set<(n: number) => void>()

export function onPending(fn: (n: number) => void): () => void {
  pendingListeners.add(fn)
  return () => pendingListeners.delete(fn)
}

const track = (d: number) => {
  pending += d
  for (const fn of pendingListeners) fn(pending)
}

// The flag is read synchronously when call() starts, so every request started inside fn stays out of the progress bar.
export function quietly<T>(fn: () => T): T {
  silent = true
  try {
    return fn()
  } finally {
    silent = false
  }
}

async function call<T>(method: string, path: string, body?: unknown, signal?: AbortSignal, headers?: Record<string, string>): Promise<T> {
  const counted = !silent
  if (counted) track(1)
  try {
    return (await (await send(method, path, body, signal, headers)).json()) as T
  } finally {
    if (counted) track(-1)
  }
}

export const listFlags = (project?: string) =>
  call<FlagView[]>('GET', project ? `/api/flags?project=${encodeURIComponent(project)}` : '/api/flags')
export const putFlag = async (key: string, body: Partial<FlagDetails> & { project: string; move?: false }) => {
  await call('PUT', `/api/flags/${encodeURIComponent(key)}`, body)
}
export const deleteFlag = async (key: string) => {
  await call('DELETE', `/api/flags/${encodeURIComponent(key)}`)
}

export const listEnvs = () => call<Env[]>('GET', '/api/environments')
export const putEnv = async ({ key, ...body }: Partial<Env> & { key: string }) => {
  await call('PUT', `/api/environments/${encodeURIComponent(key)}`, body)
}
export const deleteEnv = async (key: string) => {
  await call('DELETE', `/api/environments/${encodeURIComponent(key)}`)
}

export const putState = (env: string, flag: string, st: State) =>
  call<State>('PUT', `/api/environments/${encodeURIComponent(env)}/flags/${encodeURIComponent(flag)}`, st, undefined, {
    'If-Match': `"${st.version ?? 0}"`,
  })

export const flagHistory = (env: string, flag: string, cursor?: number) =>
  call<StateVersion[]>('GET', `/api/environments/${encodeURIComponent(env)}/flags/${encodeURIComponent(flag)}/history${qs({ cursor })}`)

export const explainFlag = (env: string, flag: string, ctx: unknown) =>
  call<Explanation>('POST', `/api/environments/${encodeURIComponent(env)}/explain/${encodeURIComponent(flag)}`, ctx)

export const listProjects = () => call<Project[]>('GET', '/api/projects')
export const putProject = (p: Project) =>
  call<Project>('PUT', `/api/projects/${encodeURIComponent(p.key)}`, {
    name: p.name,
    description: p.description,
    visibility: p.visibility,
  })
export const deleteProject = async (key: string) => {
  await call('DELETE', `/api/projects/${encodeURIComponent(key)}`)
}

export const listSegments = () => call<StoredSegment[]>('GET', '/api/segments')
export const putSegment = (segment: Segment, revision?: string) =>
  call<StoredSegment>('PUT', `/api/segments/${encodeURIComponent(segment.key)}`, segment, undefined, revision ? { 'If-Match': `"${revision}"` } : undefined)
export const deleteSegment = async (key: string) => {
  await call('DELETE', `/api/segments/${encodeURIComponent(key)}`)
}
export const segmentUsage = (key: string) =>
  call<SegmentUse[]>('GET', `/api/segments/${encodeURIComponent(key)}/usage`)

export const getRoles = () => call<Role[]>('GET', '/api/roles')
export const putRole = (role: Role) => call<Role>('PUT', `/api/roles/${encodeURIComponent(role.key)}`, role)
export const deleteRole = async (key: string) => {
  await call('DELETE', `/api/roles/${encodeURIComponent(key)}`)
}
export const getGroups = () => call<Group[]>('GET', '/api/groups')
export const putGroup = (group: Group) => call<Group>('PUT', `/api/groups/${encodeURIComponent(group.key)}`, group)
export const deleteGroup = async (key: string) => {
  await call('DELETE', `/api/groups/${encodeURIComponent(key)}`)
}
export const getAccess = (project: string) =>
  call<Assignment[]>('GET', `/api/projects/${encodeURIComponent(project)}/access`)
export const putAccess = (project: string, assignments: Assignment[]) =>
  call<Assignment[]>('PUT', `/api/projects/${encodeURIComponent(project)}/access`, assignments)
export const listUsers = () => call<User[]>('GET', '/api/users')
export const createUser = (b: { email: string; name: string; password: string; root_role: string }) =>
  call<User>('POST', '/api/users', b)
export const updateUser = (id: number, b: { name?: string; root_role?: string; password?: string; disabled?: boolean }) =>
  call<User>('PUT', `/api/users/${id}`, b)
export const deleteUser = async (id: number) => {
  await call('DELETE', `/api/users/${id}`)
}
export const listServiceAccounts = () => call<ServiceAccount[]>('GET', '/api/service-accounts')
export const createServiceAccount = (b: { name: string; root_role: string }) =>
  call<ServiceAccount>('POST', '/api/service-accounts', b)
export const updateServiceAccount = (id: number, b: { name: string; root_role: string }) =>
  call<ServiceAccount>('PUT', `/api/service-accounts/${id}`, b)
export const deleteServiceAccount = async (id: number) => {
  await call('DELETE', `/api/service-accounts/${id}`)
}
export const createServiceAccountKey = (id: number, name: string) =>
  call<{ key: ApiKey; token: string }>('POST', `/api/service-accounts/${id}/keys`, { name })

export const listKeys = () => call<ApiKey[]>('GET', '/api/api-keys')
export const createKey = (b: { name: string; type: KeyType; env?: string; projects?: string[] }) =>
  call<{ key: ApiKey; token: string }>('POST', '/api/api-keys', b)
export const revokeKey = async (id: string) => {
  await call('DELETE', `/api/api-keys/${encodeURIComponent(id)}`)
}

export const login = (email: string, password: string) =>
  call<{ id: number; email: string; name: string; root_role: string }>('POST', '/api/auth/login', { email, password })
export const authMethods = () => call<{ oidc: boolean }>('GET', '/api/auth/methods')
export const changePassword = (current_password: string, new_password: string) =>
  call<{ ok: boolean }>('POST', '/api/auth/password', { current_password, new_password })
export const logout = () => call<{ ok: boolean }>('POST', '/api/auth/logout')
export const me = () => call<{ id: string; name: string; root_role: string }>('GET', '/api/auth/me')

const pid = (id: string) => `/api/pipelines/${encodeURIComponent(id)}`
const rid = (id: string) => `/api/runs/${encodeURIComponent(id)}`
const qs = (q: Record<string, string | number | undefined>) => {
  const p = new URLSearchParams()
  for (const [k, v] of Object.entries(q)) if (v !== undefined && v !== '') p.set(k, String(v))
  const s = p.toString()
  return s ? `?${s}` : ''
}

export const listCRs = (filters: { project?: string; env?: string; state?: string } = {}) =>
  call<ChangeRequest[]>('GET', `/api/change-requests${qs(filters)}`)
export const getCR = (id: number) => call<ChangeRequest>('GET', `/api/change-requests/${id}`)
export const createCR = (body: {
  project: string
  env: string
  title: string
  changes: Array<Omit<Change, 'base_version'>>
  scheduled_at?: string
}) =>
  call<ChangeRequest>('POST', '/api/change-requests', body)
export const updateCR = (id: number, body: { title: string; changes: Change[] }) =>
  call<ChangeRequest>('PUT', `/api/change-requests/${id}`, body)
export const crAction = (id: number, action: string, body?: unknown) =>
  call<ChangeRequest>('POST', `/api/change-requests/${id}/${encodeURIComponent(action)}`, body)
export const getCRSettings = (project: string, env: string) =>
  call<CRSettings>('GET', `/api/projects/${encodeURIComponent(project)}/environments/${encodeURIComponent(env)}/change-requests`)
export const putCRSettings = (settings: CRSettings) =>
  call<CRSettings>(
    'PUT',
    `/api/projects/${encodeURIComponent(settings.project)}/environments/${encodeURIComponent(settings.env)}/change-requests`,
    settings,
  )

export const flagInsights = (key: string, from?: Date, to?: Date) =>
  call<FlagInsights>('GET', `/api/insights/flags/${encodeURIComponent(key)}${qs({ from: from?.toISOString(), to: to?.toISOString() })}`)
export const sparklines = (days: number) => call<Record<string, number[]>>('GET', `/api/insights/sparklines${qs({ days })}`)
export const listClients = () => call<ClientInfo[]>('GET', '/api/insights/clients')
export const listStale = () => call<StaleFlag[]>('GET', '/api/insights/stale')
export const flagCodeReferences = (key: string) =>
  call<FlagCodeReferences>('GET', `/api/flags/${encodeURIComponent(key)}/code-references`)

const tpl = (key: string) => `/api/release-templates/${encodeURIComponent(key)}`
const rel = (env: string, flag: string) => `/api/environments/${encodeURIComponent(env)}/flags/${encodeURIComponent(flag)}/release`
export const releaseTemplates = {
  list: () => call<ReleaseTemplate[]>('GET', '/api/release-templates'),
  put: ({ key, ...body }: ReleaseTemplate) => call<ReleaseTemplate>('PUT', tpl(key), body),
  del: async (key: string) => {
    await call('DELETE', tpl(key))
  },
}
export async function getRelease(env: string, flag: string): Promise<ReleaseView | null> {
  try {
    return await call<ReleaseView>('GET', rel(env, flag))
  } catch (e) {
    if (typeof e === 'object' && e !== null && 'status' in e && e.status === 404) return null
    throw e
  }
}
export const startRelease = (env: string, flag: string, template: string, safeguards: Safeguard[]) =>
  call<ReleasePlan>('POST', rel(env, flag), { template, safeguards })
export const releaseAction = (env: string, flag: string, verb: ReleaseVerb) =>
  verb === 'stop' ? call<ReleasePlan>('DELETE', rel(env, flag)) : call<ReleasePlan>('POST', `${rel(env, flag)}/${verb}`)

const sep = (key: string) => `/api/signal-endpoints/${encodeURIComponent(key)}`
const asp = (key: string) => `/api/action-sets/${encodeURIComponent(key)}`
export const signalEndpoints = {
  list: () => call<SignalEndpoint[]>('GET', '/api/signal-endpoints'),
  put: (key: string, name: string) => call<SignalEndpoint & { token?: string }>('PUT', sep(key), { name }),
  rotate: (key: string, keep_old_seconds: number) =>
    call<SignalEndpoint & { token: string }>('POST', `${sep(key)}/rotate`, { keep_old_seconds }),
  del: async (key: string) => {
    await call('DELETE', sep(key))
  },
  signals: (key: string) => call<SignalRecord[]>('GET', `${sep(key)}/signals`),
}
export const actionSets = {
  list: () => call<ActionSet[]>('GET', '/api/action-sets'),
  put: (set: Omit<ActionSet, 'last_fired_at' | 'problems'>) => call<ActionSet>('PUT', asp(set.key), set),
  del: async (key: string) => {
    await call('DELETE', asp(key))
  },
  runs: (key: string) => call<ActionRun[]>('GET', `${asp(key)}/runs`),
  check: (key: string, payload: unknown) => call<ActionSetCheck>('POST', `${asp(key)}/check`, { payload }),
}

const exp = (key: string) => `/api/experiments/${encodeURIComponent(key)}`
export const experiments = {
  list: () => call<Experiment[]>('GET', '/api/experiments'),
  put: (key: string, body: ExperimentDraft) => call<Experiment>('PUT', exp(key), body),
  del: async (key: string) => {
    await call('DELETE', exp(key))
  },
  start: (key: string) => call<Experiment>('POST', `${exp(key)}/start`),
  stop: (key: string) => call<Experiment>('POST', `${exp(key)}/stop`),
  ship: (key: string, variant: number) => call<Experiment>('POST', `${exp(key)}/ship`, { variant }),
  results: (key: string) => call<ExperimentResults>('GET', `${exp(key)}/results`),
}

export const listPipelines = () => call<Pipeline[]>('GET', '/api/pipelines')
export const getPipeline = (id: string) => call<Pipeline>('GET', pid(id))
export const getPipelineVersion = (id: string, v: number) => call<Graph>('GET', `${pid(id)}/versions/${v}`)
export const createPipeline = (b: { project: string; name: string; graph: Graph }) => call<Pipeline>('POST', '/api/pipelines', b)
export const savePipeline = (id: string, graph: Graph) => call<Pipeline>('PUT', pid(id), { graph })
export const deletePipeline = async (id: string) => {
  await call('DELETE', pid(id))
}
export const planPipeline = (id: string, b: RunRequest) => call<{ nodes: PlanNode[] }>('POST', `${pid(id)}/plan`, b)
export const startRun = (id: string, b: RunRequest) => call<Run>('POST', `${pid(id)}/runs`, b)

export const listRuns = (pipeline?: string, limit?: number) => call<Run[]>('GET', `/api/runs${qs({ pipeline, limit })}`)
export const getRun = (id: string) => call<Run>('GET', rid(id))
export const cancelRun = async (id: string) => {
  await call('POST', `${rid(id)}/cancel`)
}
export const decideStep = async (run: string, node: string, approve: boolean, comment: string) => {
  await call('POST', `${rid(run)}/steps/${encodeURIComponent(node)}/approve`, { approve, comment })
}
export const stepLog = async (run: string, node: string) =>
  (await call<{ log: string }>('GET', `${rid(run)}/steps/${encodeURIComponent(node)}/log`)).log

export const listReleases = () => call<{ envs: Env[]; releases: Release[] }>('GET', '/api/releases')
export type AuditQuery = {
  type?: string
  target?: string
  project?: string
  env?: string
  flag?: string
  actor?: string
  from?: string
  to?: string
  limit?: number
  cursor?: number
  before?: number
}
export const listEvents = (q: AuditQuery = {}) =>
  call<AuditEvent[]>('GET', `/api/events${qs(q)}`)
export const exportEvents = async (q: AuditQuery = {}) =>
  (await send('GET', `/api/events/export${qs(q)}`)).blob()

const hook = (key: string) => `/api/webhooks/${encodeURIComponent(key)}`

export const webhooks = {
  list: () => call<Webhook[]>('GET', '/api/webhooks'),
  events: () => call<string[]>('GET', '/api/webhook-events'),
  put: (key: string, input: WebhookInput) => call<Webhook & { secret?: string }>('PUT', hook(key), input),
  test: (key: string) => call<{ ok: boolean; error?: string }>('POST', `${hook(key)}/test`),
  rotate: (key: string) => call<Webhook & { secret: string }>('POST', `${hook(key)}/rotate`),
  del: async (key: string) => {
    await call('DELETE', hook(key))
  },
}

export const monitorStatus = (signal?: AbortSignal) => call<MonitorStatus>('GET', '/api/monitor/status', undefined, signal)
export const monitorPods = (namespace: string, signal?: AbortSignal) =>
  call<MonitorPod[]>('GET', `/api/monitor/pods${qs({ namespace })}`, undefined, signal)
export const monitorSummary = (namespace: string, signal?: AbortSignal) =>
  call<MonitorSummary>('GET', `/api/monitor/summary${qs({ namespace })}`, undefined, signal)
export const monitorSeries = (q: { namespace: string; metric: Metric; range: MetricRange; pod?: string }, signal?: AbortSignal) =>
  call<MetricSeries>('GET', `/api/monitor/series${qs(q)}`, undefined, signal)

// EventSource cannot send the Authorization header, and the token must never go in a URL, so SSE is read from fetch.
export function streamRun(id: string, onRun: (r: Run) => void, onerror?: (e: unknown) => void): () => void {
  const ctl = new AbortController()
  ;(async () => {
    const res = await send('GET', `${rid(id)}/stream`, undefined, ctl.signal)
    const reader = res.body!.pipeThrough(new TextDecoderStream()).getReader()
    let buf = ''
    for (;;) {
      const { value, done } = await reader.read()
      if (done) return
      buf += value.replace(/\r\n?/g, '\n')
      let i
      while ((i = buf.indexOf('\n\n')) >= 0) {
        const lines = buf.slice(0, i).split('\n')
        buf = buf.slice(i + 2)
        const event = lines.find((l) => l.startsWith('event:'))?.slice(6).trim() || 'message'
        const data = lines.filter((l) => l.startsWith('data:')).map((l) => l.slice(5).replace(/^ /, '')).join('\n')
        if (event === 'run' && data) onRun(JSON.parse(data) as Run)
      }
    }
  })().catch((e) => ctl.signal.aborted || onerror?.(e))
  return () => ctl.abort()
}
