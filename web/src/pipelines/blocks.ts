import Flag from '@lucide/svelte/icons/flag'
import Gauge from '@lucide/svelte/icons/gauge'
import GitFork from '@lucide/svelte/icons/git-fork'
import Hammer from '@lucide/svelte/icons/hammer'
import Rocket from '@lucide/svelte/icons/rocket'
import Send from '@lucide/svelte/icons/send'
import ShipWheel from '@lucide/svelte/icons/ship-wheel'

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

export const groupLook: Record<string, { tone: string; icon: typeof Flag }> = {
  Flow: { tone: 'var(--tone-flow)', icon: GitFork },
  Gates: { tone: 'var(--tone-gates)', icon: Gauge },
  Flags: { tone: 'var(--tone-flags)', icon: Flag },
  Notify: { tone: 'var(--tone-notify)', icon: Send },
  Release: { tone: 'var(--tone-release)', icon: Rocket },
  Kubernetes: { tone: 'var(--tone-kube)', icon: ShipWheel },
  Build: { tone: 'var(--tone-build)', icon: Hammer },
}

export const missing = (type: string, p: Record<string, unknown>) =>
  (blocks[type]?.params ?? []).filter((d) => d.required && (p[d.key] === undefined || p[d.key] === null || p[d.key] === '')).map((d) => d.label)
