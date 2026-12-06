import type { MetricRange, MetricUnit, MonitorPod } from '../api'

const trim = (v: number, d: number) => String(Number(v.toFixed(d)))

const finite = (f: (v: number) => string) => (v: number) => (Number.isFinite(v) ? f(v) : 'n/a')

export const cores = finite((v) => {
  if (v === 0) return '0'
  const m = Math.round(v * 1000)
  if (Math.abs(m) < 1000) return `${m}m`
  const c = trim(v, 2)
  return `${c} ${c === '1' ? 'core' : 'cores'}`
})

const units = ['B', 'KiB', 'MiB', 'GiB', 'TiB']
export const bytes = finite((v) => {
  let i = 0
  while (Math.abs(v) >= 1024 && i < units.length - 1) {
    v /= 1024
    i++
  }
  return `${trim(v, v >= 100 || i === 0 ? 0 : 1)} ${units[i]}`
})

export const byUnit: Record<MetricUnit, (v: number) => string> = {
  cores,
  bytes,
  'bytes/s': finite((v) => `${bytes(v)}/s`),
  count: finite((v) => trim(v, 0)),
}

export const maybe = (v: number | null | undefined, f: (v: number) => string) => (v == null || !Number.isFinite(v) ? 'n/a' : f(v))

const tick: Record<MetricRange, Intl.DateTimeFormatOptions> = {
  '1h': { hour: '2-digit', minute: '2-digit' },
  '6h': { hour: '2-digit', minute: '2-digit' },
  '24h': { hour: '2-digit', minute: '2-digit' },
  '7d': { weekday: 'short', day: 'numeric' },
}
export const timeTick = (range: MetricRange) => (d: Date) => d.toLocaleString(undefined, tick[range])
export const timeFull = (d: Date) => d.toLocaleString(undefined, { dateStyle: 'medium', timeStyle: 'short' })

export const rangeMs: Record<MetricRange, number> = { '1h': 3_600_000, '6h': 21_600_000, '24h': 86_400_000, '7d': 604_800_000 }

export function age(t: string | null) {
  const at = t ? Date.parse(t) : NaN
  if (!Number.isFinite(at)) return 'n/a'
  const s = Math.max(0, Math.round((Date.now() - at) / 1000))
  if (s < 60) return `${s}s`
  if (s < 3600) return `${Math.floor(s / 60)}m`
  if (s < 86400) return `${Math.floor(s / 3600)}h`
  return `${Math.floor(s / 86400)}d`
}

export function resources(p: MonitorPod, kind: 'cpu' | 'memory') {
  const req = p.containers.map((c) => c[`${kind}_request`])
  const lim = p.containers.map((c) => c[`${kind}_limit`])
  const sum = (xs: (number | null)[]) => xs.reduce<number>((a, b) => a + (b ?? 0), 0)
  return {
    request: req.some((x) => x != null) ? sum(req) : null,
    limit: lim.length > 0 && lim.every((x) => x != null) ? sum(lim) : null,
  }
}
