export type ParamKind = 'text' | 'number' | 'bool' | 'textarea' | 'env' | 'flag' | 'pipeline' | 'list' | 'map' | 'select'
export type ParamDef = { key: string; label: string; kind: ParamKind; required?: boolean; default?: unknown; options?: string[] }
export type Block = { group: string; label: string; params: ParamDef[]; summary: (p: Record<string, unknown>) => string }

const str = (v: unknown) => (v === undefined || v === null ? '' : String(v))
const join = (...parts: unknown[]) => parts.filter((x) => x || x === 0).map(str).join(' ')

export const blocks: Record<string, Block> = {
  start: {
    group: 'Flow',
    label: 'Start',
    params: [],
    summary: (p) => (Array.isArray(p.params) ? p.params.map((x) => str((x as { name?: unknown }).name)).join(', ') : ''),
  },
  approval: {
    group: 'Flow',
    label: 'Approval',
    params: [{ key: 'message', label: 'Message', kind: 'textarea' }],
    summary: (p) => str(p.message),
  },
  wait: {
    group: 'Flow',
    label: 'Wait',
    params: [{ key: 'seconds', label: 'Seconds', kind: 'number', required: true, default: 60 }],
    summary: (p) => (p.seconds === undefined ? '' : `${str(p.seconds)}s`),
  },
  subflow: {
    group: 'Flow',
    label: 'Subflow',
    params: [
      { key: 'pipeline', label: 'Pipeline', kind: 'pipeline', required: true },
      { key: 'version', label: 'Version', kind: 'number', required: true, default: 1 },
      { key: 'params', label: 'Child parameters', kind: 'map' },
    ],
    summary: (p) => join(p.pipeline, p.version !== undefined && `v${str(p.version)}`),
  },
  window: {
    group: 'Gates',
    label: 'Window',
    params: [
      { key: 'days', label: 'Days', kind: 'text', required: true, default: 'mon-fri' },
      { key: 'from', label: 'From (HH:MM UTC)', kind: 'text', required: true, default: '09:00' },
      { key: 'to', label: 'To (HH:MM UTC)', kind: 'text', required: true, default: '17:00' },
      { key: 'mode', label: 'Mode', kind: 'select', options: ['wait', 'fail'], default: 'wait' },
    ],
    summary: (p) => join(p.days, p.from && p.to && `${str(p.from)}-${str(p.to)}`),
  },
  metric_gate: {
    group: 'Gates',
    label: 'Metric gate',
    params: [
      { key: 'url', label: 'Prometheus URL', kind: 'text', required: true },
      { key: 'query', label: 'Query', kind: 'textarea', required: true },
      { key: 'op', label: 'Operator', kind: 'select', options: ['<', '>'], required: true, default: '<' },
      { key: 'value', label: 'Value', kind: 'number', required: true },
      { key: 'for', label: 'For (s)', kind: 'number' },
      { key: 'interval', label: 'Interval (s)', kind: 'number' },
    ],
    summary: (p) => join(p.query, p.op, p.value),
  },
  flag: {
    group: 'Flags',
    label: 'Set flag',
    params: [
      { key: 'env', label: 'Environment', kind: 'env', required: true },
      { key: 'flag', label: 'Flag', kind: 'flag', required: true },
      { key: 'enabled', label: 'Enabled', kind: 'bool', required: true, default: true },
      { key: 'default', label: 'Default value', kind: 'text' },
    ],
    summary: (p) => join(p.flag, p.env && `in ${str(p.env)}`, p.enabled ? 'on' : 'off'),
  },
  flag_gate: {
    group: 'Flags',
    label: 'Flag gate',
    params: [
      { key: 'env', label: 'Environment', kind: 'env', required: true },
      { key: 'flag', label: 'Flag', kind: 'flag', required: true },
      { key: 'enabled', label: 'Enabled', kind: 'bool', required: true, default: true },
      { key: 'timeout', label: 'Timeout (s)', kind: 'number' },
    ],
    summary: (p) => join(p.flag, p.env && `in ${str(p.env)}`, p.enabled ? 'on' : 'off'),
  },
  http: {
    group: 'Notify',
    label: 'HTTP call',
    params: [
      { key: 'method', label: 'Method', kind: 'select', options: ['GET', 'POST', 'PUT', 'PATCH', 'DELETE'], default: 'POST' },
      { key: 'url', label: 'URL', kind: 'text', required: true },
      { key: 'body', label: 'Body', kind: 'textarea' },
      { key: 'expect', label: 'Expected status', kind: 'number' },
    ],
    summary: (p) => join(p.method, p.url),
  },
  promote: {
    group: 'Release',
    label: 'Promote',
    params: [
      { key: 'env', label: 'Environment', kind: 'env', required: true },
      { key: 'version', label: 'Version', kind: 'text', required: true },
    ],
    summary: (p) => join(p.version, p.env && `to ${str(p.env)}`),
  },
  rollback: {
    group: 'Release',
    label: 'Rollback',
    params: [{ key: 'env', label: 'Environment', kind: 'env', required: true }],
    summary: (p) => str(p.env),
  },
  container: {
    group: 'Kubernetes',
    label: 'Container',
    params: [
      { key: 'image', label: 'Image', kind: 'text', required: true },
      { key: 'command', label: 'Command', kind: 'list' },
      { key: 'args', label: 'Arguments', kind: 'list' },
      { key: 'env', label: 'Environment variables', kind: 'map' },
      { key: 'namespace', label: 'Namespace', kind: 'text' },
      { key: 'secret_env', label: 'Secret for env', kind: 'text' },
      { key: 'timeout', label: 'Timeout (s)', kind: 'number' },
    ],
    summary: (p) => join(p.image, Array.isArray(p.command) && p.command.join(' ')),
  },
  helm: {
    group: 'Kubernetes',
    label: 'Helm',
    params: [
      { key: 'release', label: 'Release', kind: 'text', required: true },
      { key: 'chart', label: 'Chart', kind: 'text', required: true },
      { key: 'version', label: 'Chart version', kind: 'text' },
      { key: 'namespace', label: 'Namespace', kind: 'text', required: true },
      { key: 'values', label: 'Values (YAML)', kind: 'textarea' },
    ],
    summary: (p) => join(p.release, p.chart, p.namespace && `in ${str(p.namespace)}`),
  },
  kubectl: {
    group: 'Kubernetes',
    label: 'kubectl apply',
    params: [
      { key: 'manifest', label: 'Manifest (YAML)', kind: 'textarea', required: true },
      { key: 'namespace', label: 'Namespace', kind: 'text' },
    ],
    summary: (p) => str(p.namespace),
  },
  rollout_status: {
    group: 'Kubernetes',
    label: 'Rollout status',
    params: [
      { key: 'kind', label: 'Kind', kind: 'text', required: true, default: 'deployment' },
      { key: 'name', label: 'Name', kind: 'text', required: true },
      { key: 'namespace', label: 'Namespace', kind: 'text' },
      { key: 'timeout', label: 'Timeout (s)', kind: 'number' },
    ],
    summary: (p) => join(p.kind && p.name && `${str(p.kind)}/${str(p.name)}`, p.namespace),
  },
  build: {
    group: 'Build',
    label: 'Build image',
    params: [
      { key: 'context', label: 'Context (git URL)', kind: 'text', required: true },
      { key: 'dockerfile', label: 'Dockerfile', kind: 'text', default: 'Dockerfile' },
      { key: 'image', label: 'Image', kind: 'text', required: true },
      { key: 'secret', label: 'Registry secret', kind: 'text' },
    ],
    summary: (p) => str(p.image),
  },
  script: {
    group: 'Build',
    label: 'Script',
    params: [
      { key: 'image', label: 'Image', kind: 'text' },
      { key: 'script', label: 'Script (${...} is not expanded; run params are env $BS_PARAM_<NAME>)', kind: 'textarea', required: true },
    ],
    summary: (p) => str(p.script).split('\n')[0],
  },
}

export const groups = [...new Set(Object.values(blocks).map((b) => b.group))]

export const groupLook: Record<string, { tone: string; icon: string }> = {
  Flow: { tone: '#a3acbb', icon: 'M5 3.5v9l7.5-4.5z' },
  Gates: { tone: '#b39cf5', icon: 'M3 13.5v-11M13 13.5v-11M3 6h10M3 10h10' },
  Flags: { tone: '#4fc9c0', icon: 'M4 14V2.5M4 3h8l-1.75 3L12 9H4' },
  Notify: { tone: '#f08cc0', icon: 'M14 2 7 9M14 2l-4.5 12L7 9 2 6.5z' },
  Release: { tone: '#e6b85c', icon: 'M8 10V2.5M5 5.5l3-3 3 3M2.5 9.5v4h11v-4' },
  Kubernetes: { tone: '#8a9cf6', icon: 'M8 1.75 13.5 4.75v6.5L8 14.25 2.5 11.25v-6.5zM2.5 4.75 8 7.75l5.5-3M8 7.75v6.5' },
  Build: { tone: '#c3d26b', icon: 'M8 2 14 5 8 8 2 5zM2 8l6 3 6-3M2 11l6 3 6-3' },
}

export const missing = (type: string, p: Record<string, unknown>) =>
  (blocks[type]?.params ?? []).filter((d) => d.required && (p[d.key] === undefined || p[d.key] === null || p[d.key] === '')).map((d) => d.label)
