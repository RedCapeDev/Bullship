<script lang="ts">
  import { onMount, untrack } from 'svelte'
  import {
    listPipelines,
    listReleases,
    monitorPods,
    monitorSeries,
    monitorStatus,
    monitorSummary,
    type Metric,
    type MetricRange,
    type MetricSeries,
    type MonitorPod,
    type MonitorStatus,
    type MonitorSummary,
    type Release,
  } from '../api'
  import { errMsg } from '../store.svelte'
  import MetricChart from '../monitoring/MetricChart.svelte'
  import PodTable from '../monitoring/PodTable.svelte'
  import { bytes, cores, maybe, rangeMs } from '../monitoring/format'

  const REFRESH = 30_000
  const TIMEOUT = 15_000
  const metrics: { id: Metric; title: string }[] = [
    { id: 'cpu', title: 'CPU' },
    { id: 'memory', title: 'Memory' },
    { id: 'network_rx', title: 'Network received' },
    { id: 'network_tx', title: 'Network sent' },
    { id: 'restarts', title: 'Restarts' },
  ]
  const ranges: MetricRange[] = ['1h', '6h', '24h', '7d']

  let status = $state<MonitorStatus | null>(null)
  let ns = $state('')
  let range = $state<MetricRange>('1h')
  let pod = $state('')
  let pods = $state<MonitorPod[] | null>(null)
  let summary = $state<MonitorSummary | null>(null)
  let series = $state<Partial<Record<Metric, MetricSeries>>>({})
  let releases = $state<Release[]>([])
  let names = $state<Record<string, string>>({})
  let usage = $state<Record<string, { cpu?: number; memory?: number }>>({})
  let error = $state('')
  let kubeErr = $state('')
  let promErr = $state('')
  let busy = $state(false)
  let loading = $state(false)
  let updated = $state<Date | null>(null)
  let announce = $state('')
  let order = $state<string[]>([])
  let ctl: AbortController | null = null
  let shown = ''

  const domain = $derived<[Date, Date]>([new Date((updated?.getTime() ?? Date.now()) - rangeMs[range]), updated ?? new Date()])
  const markers = $derived(releases.map((r) => ({ at: new Date(r.at), label: `${names[r.pipeline_id] ?? r.pipeline_id}, ${r.version}` })))
  const look = (p: string) => {
    const i = order.indexOf(p)
    return i >= 0 && i < 8 ? { color: `var(--series-${i + 1})`, dashed: false } : { color: 'var(--muted)', dashed: true }
  }

  async function init() {
    error = ''
    busy = true
    try {
      const [st, pipes] = await Promise.all([monitorStatus(AbortSignal.timeout(TIMEOUT)), listPipelines().catch(() => [])])
      names = Object.fromEntries(pipes.map((p) => [p.id, p.name]))
      ns = st.namespaces[0] ?? ''
      status = st
    } catch (e) {
      error = errMsg(e)
    } finally {
      busy = false
    }
  }

  async function load(background = false) {
    const st = status
    if (!st || !ns) return
    ctl?.abort()
    const c = (ctl = new AbortController())
    const signal = AbortSignal.any([c.signal, AbortSignal.timeout(TIMEOUT)])
    const q = { namespace: ns, range, pod: pod || undefined }
    busy = true
    if (!background) loading = true
    try {
      let ke = ''
      let pe = ''
      const soft = <T,>(p: Promise<T>, set: (m: string) => void) =>
        p.catch((e) => {
          if ((e as { status?: number }).status !== 502) throw e
          set(errMsg(e))
          return null
        })
      const [p, s, r, m] = await Promise.all([
        st.kube ? soft(monitorPods(ns, signal), (e) => (ke = e)) : null,
        st.kube ? soft(monitorSummary(ns, signal), (e) => (ke ||= e)) : null,
        listReleases().catch(() => ({ releases: [] })),
        st.prometheus
          ? soft(Promise.all(metrics.map((x) => monitorSeries({ ...q, metric: x.id }, signal))), (e) => (pe = e))
          : null,
      ])
      if (ctl !== c) return
      error = ''
      kubeErr = ke
      promErr = pe
      pods = p
      summary = s
      releases = r.releases
      series = m ? Object.fromEntries(metrics.map((x, i) => [x.id, m[i]])) : {}
      if (m && !pod) order = [...new Set(m.flatMap((s) => s.series.map((x) => x.pod)))].sort()
      if (m) {
        const next = pod ? { ...usage } : {}
        const last = (k: Metric) => (series[k]?.series ?? []).map((x) => [x.pod, x.points.at(-1)?.[1]] as const)
        for (const [n, v] of last('cpu')) next[n] = { ...next[n], cpu: v }
        for (const [n, v] of last('memory')) next[n] = { ...next[n], memory: v }
        usage = next
      }
      updated = new Date()
      const sig = JSON.stringify([s, p, ke, pe])
      if (shown && sig !== shown) announce = `Pod data changed at ${updated.toLocaleTimeString()}`
      shown = sig
    } catch (e) {
      if (ctl !== c || c.signal.aborted) return
      error = (e as Error).name === 'TimeoutError' ? `No answer within ${TIMEOUT / 1000} s` : errMsg(e)
    } finally {
      if (ctl === c) {
        busy = false
        loading = false
      }
    }
  }

  const retry = () => (status ? load() : init())

  function pickNamespace(v: string) {
    ns = v
    pod = ''
    pods = null
    summary = null
    series = {}
    usage = {}
    order = []
    shown = ''
  }

  onMount(() => {
    init()
    const tick = () => !document.hidden && !busy && load(true)
    const t = setInterval(tick, REFRESH)
    const vis = () => !document.hidden && updated && Date.now() - updated.getTime() >= REFRESH && tick()
    document.addEventListener('visibilitychange', vis)
    return () => {
      clearInterval(t)
      document.removeEventListener('visibilitychange', vis)
      ctl?.abort()
    }
  })

  $effect(() => {
    status
    ns
    range
    pod
    untrack(load)
  })
</script>

<div class="page">
  <p class="sr" aria-live="polite">{announce}</p>
  <header class="head">
    <div>
      <h1>Monitoring</h1>
      <p>
        Pod health and resource use{#if updated}<span>, updated {updated.toLocaleTimeString()}</span>{/if}
      </p>
    </div>
    <div class="controls">
      <label>
        <span>Namespace</span>
        <select value={ns} onchange={(e) => pickNamespace(e.currentTarget.value)} disabled={!status?.namespaces.length}>
          {#each status?.namespaces ?? [] as n (n)}<option value={n}>{n}</option>{/each}
        </select>
      </label>
      <label>
        <span>Range</span>
        <select bind:value={range}>
          {#each ranges as r (r)}<option value={r}>Last {r}</option>{/each}
        </select>
      </label>
      <button class="secondary" type="button" onclick={retry} disabled={loading} aria-label="Refresh now">
        {loading ? 'Loading…' : 'Refresh'}
      </button>
    </div>
  </header>

  {#if error}
    <div class="notice err" role="alert">
      <div><b>Could not load monitoring data</b><small>{error}</small></div>
      <button class="secondary" type="button" onclick={retry} disabled={loading}>Retry</button>
    </div>
  {/if}

  {#if status && !status.namespaces.length}
    <div class="notice"><div><b>No namespaces to monitor</b><small>Set <code>BULLSHIP_MONITOR_NAMESPACES</code> on the server.</small></div></div>
  {/if}
  {#if status && !status.kube}
    <div class="notice"><div><b>No Kubernetes access</b><small>Bullship has no Kubernetes client. Run it in a cluster with pod read access.</small></div></div>
  {:else if kubeErr}
    <div class="notice"><div><b>No Kubernetes access</b><small>The Kubernetes API did not answer: {kubeErr}</small></div></div>
  {/if}
  {#if promErr}
    <div class="notice"><div><b>Prometheus query failed</b><small>{promErr}</small></div></div>
  {/if}
  {#if status && !status.prometheus}
    <div class="notice"><div><b>Charts need Prometheus</b><small>Set <code>BULLSHIP_PROMETHEUS_URL</code> to see CPU, memory, network and restart history.</small></div></div>
  {/if}

  {#if !status && busy}
    <section class="tiles" aria-label="Summary" aria-busy="true">
      <span class="sr">Loading</span>
      {#each Array(5) as _, i (i)}<div class="tile skel"></div>{/each}
    </section>
  {:else if status?.kube && !kubeErr}
    <section class="tiles" aria-label="Summary" aria-busy={!summary && busy}>
      {#if summary || !busy}
        <div class="tile"><small>Pods running</small><b>{maybe(summary?.running, String)}<span>&nbsp;/ {maybe(summary?.pods, String)}</span></b></div>
        <div class="tile"><small>Not ready</small><b class:warn={!!summary?.not_ready}>{maybe(summary?.not_ready, String)}</b></div>
        <div class="tile"><small>Restarts, 24 h</small><b class:warn={!!summary?.restarts_24h}>{maybe(summary?.restarts_24h, String)}</b></div>
        <div class="tile"><small>CPU in use</small><b>{maybe(summary?.cpu_cores, cores)}</b></div>
        <div class="tile"><small>Memory in use</small><b>{maybe(summary?.memory_bytes, bytes)}</b></div>
      {:else}
        <span class="sr">Loading</span>
        {#each Array(5) as _, i (i)}<div class="tile skel"></div>{/each}
      {/if}
    </section>
  {/if}

  {#if status?.prometheus && !promErr}
    <section class="charts-head">
      <h2>History</h2>
      {#if pod}
        <span class="filter">
          Showing <b class="mono">{pod}</b>
          <button class="sm" type="button" onclick={() => (pod = '')}>All pods</button>
        </span>
      {:else}
        <span class="dim">Top 10 pods by latest value. Select a pod in the table to focus</span>
      {/if}
    </section>
    <div class="charts" aria-busy={busy && metrics.some((m) => !series[m.id])}>
      {#each metrics as m (m.id)}
        {@const d = series[m.id]}
        {#if d}
          <MetricChart title={m.title} data={d} {range} {domain} {markers} {look} />
        {:else if busy}
          <div class="chart-skel skel"><span class="sr">Loading {m.title}</span></div>
        {/if}
      {/each}
    </div>
  {/if}

  {#if status?.kube && !kubeErr}
    <section class="pods" aria-busy={!pods && busy}>
      <h2>Pods</h2>
      {#if pods}
        <PodTable {pods} {usage} selected={pod} onselect={status.prometheus ? (p) => (pod = p) : undefined} />
      {:else if busy}
        <div class="table-skel skel"><span class="sr">Loading pods</span></div>
      {/if}
    </section>
  {/if}
</div>

<style>
  .controls {
    display: flex;
    align-items: flex-end;
    gap: 10px;
    flex-wrap: wrap;
  }
  .controls label {
    display: flex;
    flex-direction: column;
    gap: 5px;
    font-size: 11.5px;
    color: var(--label);
  }
  .controls select {
    min-width: 120px;
  }
  .notice {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 16px;
    padding: 14px 16px;
    border-radius: 12px;
    border: 1px solid var(--line-strong);
    background: var(--panel);
  }
  .notice b::before {
    content: '';
    display: inline-block;
    width: 7px;
    height: 7px;
    margin: 0 8px 1px 0;
    border-radius: 50%;
    background: var(--info);
  }
  .notice.err b::before {
    background: var(--danger);
  }
  .notice div {
    display: flex;
    flex-direction: column;
    gap: 3px;
  }
  .notice b {
    font-size: 13.5px;
    font-weight: 600;
    color: var(--strong);
  }
  .notice small {
    font-size: 12.5px;
    color: var(--muted);
  }
  code {
    font-family: var(--mono);
    font-size: 12px;
    color: var(--soft);
  }
  .tiles {
    display: grid;
    grid-template-columns: repeat(auto-fit, minmax(160px, 1fr));
    gap: 12px;
  }
  .tile {
    min-height: 82px;
    padding: 14px 16px;
    border-radius: 12px;
    background: var(--surface);
    border: 1px solid var(--line);
    display: flex;
    flex-direction: column;
    gap: 8px;
  }
  .tile small {
    font-size: 12px;
    color: var(--label);
  }
  .tile b {
    font-size: 24px;
    font-weight: 600;
    letter-spacing: -0.02em;
    color: var(--strong);
  }
  .tile b span {
    font-size: 15px;
    font-weight: 500;
    color: var(--faint);
  }
  .tile b.warn {
    color: var(--warn);
  }
  h2 {
    margin: 0;
    font-size: 14px;
    font-weight: 600;
    color: var(--strong);
  }
  .charts-head {
    display: flex;
    align-items: baseline;
    gap: 14px;
    flex-wrap: wrap;
    margin-bottom: -10px;
  }
  .filter {
    display: flex;
    align-items: center;
    gap: 6px;
    font-size: 12.5px;
    color: var(--muted);
  }
  .filter b {
    color: var(--strong);
    font-weight: 500;
  }
  .charts {
    display: grid;
    grid-template-columns: repeat(auto-fill, minmax(min(100%, 440px), 1fr));
    gap: 12px;
  }
  .pods {
    display: flex;
    flex-direction: column;
    gap: 12px;
  }
  .skel {
    border-radius: 12px;
    border: 1px solid var(--line);
    background: linear-gradient(90deg, var(--surface) 0%, var(--hover) 50%, var(--surface) 100%) 0 0 / 200% 100%;
    animation: shimmer 1.4s ease-in-out infinite;
  }
  .chart-skel {
    height: 290px;
  }
  .table-skel {
    height: 220px;
  }
  .sr {
    position: absolute;
    width: 1px;
    height: 1px;
    overflow: hidden;
    clip-path: inset(50%);
    white-space: nowrap;
  }
  @keyframes shimmer {
    to {
      background-position: -200% 0;
    }
  }
  @media (prefers-reduced-motion: reduce) {
    .skel {
      animation: none;
    }
  }
</style>
