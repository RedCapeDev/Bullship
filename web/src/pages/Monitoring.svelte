<script lang="ts">
  import { onMount, untrack, type Component } from 'svelte'
  import {
    listEvents,
    listPipelines,
    listReleases,
    listRuns,
    monitorPods,
    monitorSeries,
    monitorStatus,
    monitorSummary,
    quietly,
    type AuditEvent,
    type Metric,
    type MetricRange,
    type MetricSeries,
    type MonitorPod,
    type MonitorStatus,
    type MonitorSummary,
    type Release,
    type Run,
  } from '../api'
  import { db, errMsg, go, onInProduction, type Page } from '../store.svelte'
  import MetricChart from '../monitoring/MetricChart.svelte'
  import PodTable from '../monitoring/PodTable.svelte'
  import CountUp from '../monitoring/CountUp.svelte'
  import Skeleton from '../Skeleton.svelte'
  import Spinner from '../Spinner.svelte'
  import { age, bytes, cores, rangeMs } from '../monitoring/format'
  import { rise } from '../motion'
  import ArrowDown from '@lucide/svelte/icons/arrow-down'
  import ArrowUp from '@lucide/svelte/icons/arrow-up'
  import ArrowUpRight from '@lucide/svelte/icons/arrow-up-right'
  import Box from '@lucide/svelte/icons/box'
  import ChartLine from '@lucide/svelte/icons/chart-line'
  import CircleAlert from '@lucide/svelte/icons/circle-alert'
  import CirclePlay from '@lucide/svelte/icons/circle-play'
  import Cpu from '@lucide/svelte/icons/cpu'
  import Flag from '@lucide/svelte/icons/flag'
  import Info from '@lucide/svelte/icons/info'
  import FolderKanban from '@lucide/svelte/icons/folder-kanban'
  import Layers from '@lucide/svelte/icons/layers'
  import ToggleRight from '@lucide/svelte/icons/toggle-right'
  import KeyRound from '@lucide/svelte/icons/key-round'
  import MemoryStick from '@lucide/svelte/icons/memory-stick'
  import Minus from '@lucide/svelte/icons/minus'
  import RefreshCw from '@lucide/svelte/icons/refresh-cw'
  import Rocket from '@lucide/svelte/icons/rocket'
  import RotateCcw from '@lucide/svelte/icons/rotate-ccw'
  import ScrollText from '@lucide/svelte/icons/scroll-text'
  import ServerOff from '@lucide/svelte/icons/server-off'
  import Workflow from '@lucide/svelte/icons/workflow'

  const whole = (v: number) => String(Math.round(v))
  const REFRESH = 30_000
  const TIMEOUT = 15_000
  const DAY = 86_400_000
  const metrics: { id: Metric; title: string }[] = [
    { id: 'cpu', title: 'CPU' },
    { id: 'memory', title: 'Memory' },
    { id: 'network_rx', title: 'Network received' },
    { id: 'network_tx', title: 'Network sent' },
    { id: 'restarts', title: 'Restarts' },
  ]
  const ranges: MetricRange[] = ['1h', '6h', '24h', '7d']
  const actions: { label: string; icon: Component; page: Page; create?: 'flag' | 'pipeline' }[] = [
    { label: 'New pipeline', icon: Workflow, page: 'pipelines', create: 'pipeline' },
    { label: 'New flag', icon: Flag, page: 'flags', create: 'flag' },
    { label: 'Run pipeline', icon: CirclePlay, page: 'pipelines' },
    { label: 'Releases', icon: Rocket, page: 'releases' },
    { label: 'Audit', icon: ScrollText, page: 'audit' },
    { label: 'API keys', icon: KeyRound, page: 'apikeys' },
  ]
  const verbs: Record<string, string> = {
    'pipeline.created': 'created a pipeline',
    'pipeline.saved': 'saved a pipeline',
    'pipeline.deleted': 'deleted a pipeline',
    'run.started': 'started a run',
    'run.finished': 'finished a run',
    'run.cancelled': 'cancelled a run',
    'step.approved': 'approved a step',
    'step.rejected': 'rejected a step',
    'release.promoted': 'promoted a release',
    'flag.set_by_pipeline': 'set a flag from a pipeline',
  }
  const verb = (t: string) => verbs[t] ?? (t.startsWith('http.') ? `sent a ${t.slice(5)} request` : t)
  const initials = (n: string) =>
    n
      .split(/[^A-Za-z0-9]+/)
      .filter(Boolean)
      .slice(0, 2)
      .map((w) => w[0].toUpperCase())
      .join('') || '?'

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
  let runs = $state<Run[] | null>(null)
  let events = $state<AuditEvent[] | null>(null)
  let pipeErr = $state('')
  let now = $state(new Date())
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

  const today0 = $derived(new Date(now.getFullYear(), now.getMonth(), now.getDate()).getTime())
  const within = (r: Run, from: number) => {
    const t = Date.parse(r.created_at)
    return t >= from && t < from + DAY
  }
  const today = $derived((runs ?? []).filter((r) => within(r, today0)))
  const yesterday = $derived((runs ?? []).filter((r) => within(r, today0 - DAY)))
  const failed = (rs: Run[]) => rs.filter((r) => r.status === 'failed').length
  const finishedToday = $derived(today.filter((r) => r.status === 'succeeded' || r.status === 'failed' || r.status === 'cancelled'))
  const okToday = $derived(today.filter((r) => r.status === 'succeeded').length)
  const split = $derived.by(() => {
    const all = runs ?? []
    const ok = all.filter((r) => r.status === 'succeeded').length
    const bad = failed(all)
    return { total: all.length, parts: [
      { key: 'ok', label: 'Succeeded', n: ok },
      { key: 'bad', label: 'Failed', n: bad },
      { key: 'other', label: 'Other', n: all.length - ok - bad },
    ] }
  })
  const share = (n: number) => (split.total ? Math.round((n / split.total) * 100) : 0)
  const latest = $derived([...releases].sort((a, b) => Date.parse(b.at) - Date.parse(a.at)))
  const prodOn = $derived(db.flags.filter(onInProduction).length)
  const dateLine = $derived(now.toLocaleDateString(undefined, { weekday: 'long', day: 'numeric', month: 'long', year: 'numeric' }))

  async function init() {
    error = ''
    busy = true
    try {
      const st = await monitorStatus(AbortSignal.timeout(TIMEOUT))
      ns = st.namespaces[0] ?? ''
      status = st
    } catch (e) {
      error = errMsg(e)
    } finally {
      busy = false
    }
  }

  async function loadPipes(background = false) {
    const all = () => Promise.all([listRuns(undefined, 200), listEvents({ limit: 50 }), listReleases(), listPipelines()])
    try {
      const [r, e, rel, pipes] = await (background ? quietly(all) : all())
      runs = r
      events = e.filter((x) => !x.type.startsWith('http.')).slice(0, 6)
      releases = rel.releases
      names = Object.fromEntries(pipes.map((p) => [p.id, p.name]))
      pipeErr = ''
    } catch (e) {
      pipeErr = errMsg(e)
      runs ??= []
      events ??= []
    }
    now = new Date()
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
      const all = () => Promise.all([
        st.kube ? soft(monitorPods(ns, signal), (e) => (ke = e)) : null,
        st.kube ? soft(monitorSummary(ns, signal), (e) => (ke ||= e)) : null,
        st.prometheus
          ? soft(Promise.all(metrics.map((x) => monitorSeries({ ...q, metric: x.id }, signal))), (e) => (pe = e))
          : null,
      ])
      const [p, s, m] = await (background ? quietly(all) : all())
      if (ctl !== c) return
      error = ''
      kubeErr = ke
      promErr = pe
      pods = p
      summary = s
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
  const refreshAll = () => {
    loadPipes()
    retry()
  }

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
    loadPipes()
    const tick = () => {
      if (document.hidden) return
      loadPipes(true)
      if (!busy) load(true)
    }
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

{#snippet delta(cur: number, before: number, worse: boolean)}
  {@const d = cur - before}
  {@const good = worse ? d < 0 : d > 0}
  <span class="delta" class:bad={worse && d > 0} class:down={!good && !(worse && d > 0)}>
    {#if d > 0}<ArrowUp size={12} strokeWidth={2.4} />{:else if d < 0}<ArrowDown size={12} strokeWidth={2.4} />{:else}<Minus size={12} strokeWidth={2.4} />{/if}
    <span class="sr">{d > 0 ? 'up' : d < 0 ? 'down' : 'no change,'}</span>{Math.abs(d)}
  </span>
  <small>vs yesterday</small>
{/snippet}

{#snippet notice(icon: Component, title: string, body: string, code = '')}
  {@const Icon = icon}
  <div class="notice">
    <Icon size={18} />
    <div><b>{title}</b><small>{body}{#if code}{' '}<code>{code}</code>{/if}</small></div>
  </div>
{/snippet}

<div class="page home">
  <p class="sr" aria-live="polite">{announce}</p>
  <header class="head">
    <div>
      <h1>Welcome back</h1>
      <p>Here is what your pipelines, flags and pods are doing today, {dateLine}.</p>
    </div>
    <button class="secondary" type="button" onclick={refreshAll} disabled={loading} aria-busy={loading} aria-label="Refresh now">
      {#if loading}<Spinner />{/if}<RefreshCw size={15} />Refresh
    </button>
  </header>

  <nav class="quick" aria-label="Quick actions">
    {#each actions as a, i (a.label)}
      <button type="button" class:lead={i === 0} onclick={() => go(a.page, a.create)} in:rise={{ delay: i * 30 }}>
        <a.icon size={22} strokeWidth={1.7} />{a.label}
      </button>
    {/each}
  </nav>

  {#if error}
    <div class="notice err" role="alert">
      <CircleAlert size={18} />
      <div><b>Could not load monitoring data</b><small>{error}</small></div>
      <button class="secondary" type="button" onclick={retry} disabled={loading} aria-busy={loading}>{#if loading}<Spinner />{/if}Retry</button>
    </div>
  {/if}

  <div class="duo">
    <div class="stack">
    <section class="card" aria-labelledby="h-cluster">
      <div class="card-head">
        <div>
          <h2 class="title" id="h-cluster">Cluster</h2>
          {#if updated}<span class="dim">Updated {updated.toLocaleTimeString()}</span>{/if}
        </div>
        <select aria-label="Namespace" value={ns} onchange={(e) => pickNamespace(e.currentTarget.value)} disabled={!status?.namespaces.length}>
          {#each status?.namespaces ?? [] as n (n)}<option value={n}>{n}</option>{/each}
        </select>
      </div>

      {#if status && !status.namespaces.length}
        {@render notice(Info, 'No namespaces to monitor', 'Set the namespaces to watch in', 'BULLSHIP_MONITOR_NAMESPACES')}
      {/if}
      {#if status && !status.kube}
        {@render notice(ServerOff, 'No Kubernetes access', 'Bullship has no Kubernetes client. Run it in a cluster with pod read access.')}
      {:else if kubeErr}
        {@render notice(ServerOff, 'No Kubernetes access', `The Kubernetes API did not answer: ${kubeErr}`)}
      {/if}

      {#if !status && busy}
        <div class="tiles" aria-busy="true">
          {#each Array(5) as _, i (i)}<Skeleton h="118px" label={i ? '' : 'Loading'} />{/each}
        </div>
      {:else if status?.kube && !kubeErr}
        <div class="tiles" aria-label="Summary" role="group" aria-busy={!summary && busy}>
          {#if summary || !busy}
            <div class="stat">
              <small>Pods running</small>
              <b><CountUp value={summary?.running} format={whole} /><span>&nbsp;/ <CountUp value={summary?.pods} format={whole} /></span></b>
              <Box class="ico" size={22} strokeWidth={1.5} />
            </div>
            <div class="stat">
              <small>Not ready</small>
              <b class:warn={!!summary?.not_ready}><CountUp value={summary?.not_ready} format={whole} /></b>
              <CircleAlert class="ico" size={22} strokeWidth={1.5} />
            </div>
            <div class="stat">
              <small>Restarts, 24 h</small>
              <b class:warn={!!summary?.restarts_24h}><CountUp value={summary?.restarts_24h} format={whole} /></b>
              <RotateCcw class="ico" size={22} strokeWidth={1.5} />
            </div>
            <div class="stat">
              <small>CPU in use</small>
              <b><CountUp value={summary?.cpu_cores} format={cores} /></b>
              <Cpu class="ico" size={22} strokeWidth={1.5} />
            </div>
            <div class="stat">
              <small>Memory in use</small>
              <b><CountUp value={summary?.memory_bytes} format={bytes} /></b>
              <MemoryStick class="ico" size={22} strokeWidth={1.5} />
            </div>
          {:else}
            {#each Array(5) as _, i (i)}<Skeleton h="118px" label={i ? '' : 'Loading'} />{/each}
          {/if}
        </div>
      {/if}
    </section>

    <section class="card" aria-labelledby="h-flags">
      <div class="card-head">
        <h2 class="title" id="h-flags">Feature flags</h2>
        <button class="go-label" type="button" onclick={() => go('flags')}>Open flags<span class="go"><ArrowUpRight size={16} /></span></button>
      </div>
      <div class="tiles" role="group" aria-label="Flag summary" aria-busy={!db.loaded}>
        {#if db.loaded}
          <div class="stat"><small>Flags</small><b>{db.flags.length}</b><Flag class="ico" size={22} strokeWidth={1.5} /></div>
          <div class="stat">
            <small>On in production</small>
            <b>{prodOn}<span>&nbsp;/ {db.flags.length}</span></b>
            <ToggleRight class="ico" size={22} strokeWidth={1.5} />
            <div class="stripes" role="img" aria-label="{prodOn} of {db.flags.length} flags on in production">
              <i style:--p={db.flags.length ? prodOn / db.flags.length : 0}></i>
            </div>
          </div>
          <div class="stat"><small>Projects</small><b>{db.projects.length}</b><FolderKanban class="ico" size={22} strokeWidth={1.5} /></div>
          <div class="stat"><small>Environments</small><b>{db.envs.length}</b><Layers class="ico" size={22} strokeWidth={1.5} /></div>
        {:else}
          {#each Array(4) as _, i (i)}<Skeleton h="118px" label={i ? '' : 'Loading flags'} />{/each}
        {/if}
      </div>
    </section>
    </div>

    <section class="card" aria-labelledby="h-activity">
      <div class="card-head">
        <h2 class="title" id="h-activity">Activity</h2>
        <button class="go-label" type="button" onclick={() => go('audit')}>View all<span class="go"><ArrowUpRight size={16} /></span></button>
      </div>
      {#if !events}
        <Skeleton h="260px" label="Loading activity" />
      {:else}
        <ul class="feed">
          {#each events as e (e.id)}
            <li>
              <span class="avatar" aria-hidden="true">{initials(e.actor_name)}</span>
              <div>
                <p><b>{e.actor_name}</b> {verb(e.type)}</p>
                <small class="mono">{e.target}</small>
              </div>
              <time datetime={e.at} title={new Date(e.at).toLocaleString()}>{age(e.at)} ago</time>
            </li>
          {:else}
            <li class="none">No events yet. Changes to pipelines, runs and releases show up here.</li>
          {/each}
        </ul>
      {/if}
    </section>
  </div>

  {#if pipeErr}
    <div class="notice err" role="alert">
      <CircleAlert size={18} />
      <div><b>Could not load pipeline activity</b><small>{pipeErr}</small></div>
    </div>
  {/if}

  <div class="trio">
    <section class="card accent" aria-labelledby="h-runs">
      <div class="card-head">
        <h2 class="title" id="h-runs">Runs today</h2>
        <button class="go" type="button" aria-label="Open runs" onclick={() => go('runs')}><ArrowUpRight size={16} /></button>
      </div>
      {#if !runs}
        <Skeleton h="120px" label="Loading runs" />
      {:else}
        <div class="big">
          <b>{today.length}</b>
          <div class="trend">{@render delta(today.length, yesterday.length, false)}</div>
        </div>
        <div class="meter">
          <p>
            <span>Succeeded</span>
            <span>{finishedToday.length ? `${okToday} of ${finishedToday.length} finished` : 'No finished runs yet'}</span>
          </p>
          <div class="stripes" role="img" aria-label="{okToday} of {finishedToday.length} finished runs succeeded today">
            <i style:--p={finishedToday.length ? okToday / finishedToday.length : 0}></i>
          </div>
        </div>
      {/if}
    </section>

    <section class="card" aria-labelledby="h-status">
      <div class="card-head">
        <h2 class="title" id="h-status">Run status</h2>
        <span class="dim">Last {split.total} runs</span>
      </div>
      {#if !runs}
        <Skeleton h="120px" label="Loading run status" />
      {:else}
        <div class="big">
          <b class:bad={failed(today) > 0}>{failed(today)}</b>
          <div class="trend"><small class="lbl">Failed today</small>{@render delta(failed(today), failed(yesterday), true)}</div>
        </div>
        {#if split.total}
          <div class="seg" role="img" aria-label={split.parts.map((p) => `${p.label} ${p.n}`).join(', ')}>
            {#each split.parts.filter((p) => p.n) as p (p.key)}
              <span class={p.key} style:flex-grow={p.n}>{share(p.n) >= 12 ? `${share(p.n)}%` : ''}</span>
            {/each}
          </div>
        {/if}
        <ul class="legend">
          {#each split.parts as p (p.key)}
            <li><i class={p.key}></i><span>{p.label}</span><b>{p.n}</b><small>{share(p.n)}%</small></li>
          {/each}
        </ul>
      {/if}
    </section>

    <section class="card steel" aria-labelledby="h-release">
      <div class="card-head">
        <h2 class="title" id="h-release">Latest release</h2>
        <button class="go" type="button" aria-label="Open releases" onclick={() => go('releases')}><ArrowUpRight size={16} /></button>
      </div>
      {#if !runs}
        <Skeleton h="120px" label="Loading releases" />
      {:else if latest.length}
        {@const r = latest[0]}
        <div class="release">
          <b>{r.version}</b>
          <p>{names[r.pipeline_id] ?? r.pipeline_id} in <span class="env">{r.env}</span></p>
          <small>{age(r.at)} ago</small>
        </div>
        {#if latest.length > 1}
          <ul class="older">
            {#each latest.slice(1, 3) as o (o.pipeline_id + o.env)}
              <li><span class="mono">{o.version}</span><span class="clip">{names[o.pipeline_id] ?? o.pipeline_id}, {o.env}</span><small>{age(o.at)}</small></li>
            {/each}
          </ul>
        {/if}
      {:else}
        <p class="none">No releases yet. A pipeline with a Promote block records one.</p>
      {/if}
    </section>
  </div>

  <section class="card" aria-labelledby="h-history">
    <div class="card-head">
      <div>
        <h2 class="title" id="h-history">History</h2>
        {#if pod}
          <span class="filter">
            Showing <b class="mono">{pod}</b>
            <button class="sm" type="button" onclick={() => (pod = '')}>All pods</button>
          </span>
        {:else if status?.prometheus && !promErr}
          <span class="dim">Top 10 pods by latest value. Select a pod in the table to focus</span>
        {/if}
      </div>
      <select aria-label="Range" bind:value={range} disabled={!status?.prometheus}>
        {#each ranges as r (r)}<option value={r}>Last {r}</option>{/each}
      </select>
    </div>
    {#if promErr}
      {@render notice(CircleAlert, 'Prometheus query failed', promErr)}
    {/if}
    {#if status && !status.prometheus}
      {@render notice(ChartLine, 'Charts need Prometheus', 'See CPU, memory, network and restart history after you set', 'BULLSHIP_PROMETHEUS_URL')}
    {:else if !status && busy}
      <Skeleton h="290px" label="Loading charts" />
    {:else if status?.prometheus && !promErr}
      <div class="charts" aria-busy={busy && metrics.some((m) => !series[m.id])}>
        {#each metrics as m (m.id)}
          {@const d = series[m.id]}
          {#if d}
            <MetricChart title={m.title} data={d} {range} {domain} {markers} {look} />
          {:else if busy}
            <Skeleton h="290px" label="Loading {m.title}" />
          {/if}
        {/each}
      </div>
    {/if}
  </section>

  {#if status?.kube && !kubeErr}
    <section class="card pods" aria-labelledby="h-pods" aria-busy={!pods && busy}>
      <div class="card-head"><h2 class="title" id="h-pods">Pods</h2>{#if pods}<span class="dim">{pods.length} in {ns}</span>{/if}</div>
      {#if pods}
        <PodTable {pods} {usage} selected={pod} onselect={status.prometheus ? (p) => (pod = p) : undefined} />
      {:else if busy}
        <Skeleton h="220px" label="Loading pods" />
      {/if}
    </section>
  {/if}
</div>

<style>
  .home {
    gap: 20px;
  }
  .home .head h1 {
    font-size: 30px;
  }
  .quick {
    display: grid;
    grid-template-columns: repeat(auto-fit, minmax(140px, 1fr));
    gap: 14px;
  }
  .quick button {
    height: 92px;
    display: flex;
    flex-direction: column;
    align-items: center;
    justify-content: center;
    gap: 10px;
    border-radius: var(--r-card);
    border: 1px solid var(--line);
    background: var(--surface);
    color: var(--soft);
    font-size: var(--text-sm);
    font-weight: 600;
    transition: background-color var(--dur-fast) var(--ease-out), border-color var(--dur-fast) var(--ease-out), color var(--dur-fast) var(--ease-out), transform var(--dur) var(--ease-out);
  }
  .quick button :global(svg) {
    color: var(--accent-text);
  }
  .quick button:hover {
    background: var(--panel);
    border-color: var(--line-strong);
    color: var(--strong);
    transform: translateY(-2px);
  }
  .quick button.lead {
    background: var(--accent);
    border-color: var(--accent);
    color: var(--on-accent);
  }
  .quick button.lead :global(svg) {
    color: var(--on-accent);
  }
  .quick button.lead:hover {
    background: var(--accent-hover);
  }
  .duo {
    display: grid;
    grid-template-columns: minmax(0, 1.75fr) minmax(320px, 1fr);
    gap: 20px;
  }
  .stack {
    display: flex;
    flex-direction: column;
    gap: 20px;
    min-width: 0;
  }
  .stack > .card:last-child {
    flex: 1;
  }
  .accent .big > b {
    color: var(--on-accent);
  }
  .stat .stripes {
    height: 8px;
  }
  .trio {
    display: grid;
    grid-template-columns: repeat(auto-fit, minmax(280px, 1fr));
    gap: 20px;
  }
  .tiles {
    display: grid;
    grid-template-columns: repeat(auto-fit, minmax(150px, 1fr));
    gap: 12px;
  }
  .stat {
    position: relative;
    min-height: 118px;
    padding: 16px 18px;
    border-radius: var(--r-tile);
    background: var(--panel);
    display: flex;
    flex-direction: column;
    justify-content: space-between;
    gap: 10px;
  }
  .stat small {
    font-size: var(--text-xs);
    font-weight: 500;
    color: var(--label);
  }
  .stat b {
    font-family: var(--font-heading);
    font-size: 30px;
    font-weight: 600;
    letter-spacing: -0.02em;
    color: var(--strong);
    white-space: nowrap;
  }
  .stat b span {
    font-size: var(--text-lg);
    font-weight: 500;
    color: var(--faint);
  }
  .stat b.warn {
    color: var(--warn);
  }
  .stat :global(.ico) {
    position: absolute;
    top: 14px;
    right: 14px;
    color: var(--icon-faint);
  }
  .feed {
    margin: 0;
    padding: 0;
    list-style: none;
    display: flex;
    flex-direction: column;
    gap: 8px;
  }
  .feed li {
    display: flex;
    align-items: center;
    gap: 12px;
    padding: 10px 12px;
    border-radius: var(--r-card);
    background: var(--panel);
    min-width: 0;
  }
  .feed .avatar {
    width: 34px;
    height: 34px;
    background: var(--steel-deep);
    color: var(--on-steel);
  }
  .feed li > div {
    flex: 1;
    min-width: 0;
    display: flex;
    flex-direction: column;
    gap: 2px;
  }
  .feed p {
    margin: 0;
    font-size: var(--text-sm);
    color: var(--soft);
    overflow-wrap: anywhere;
  }
  .feed p b {
    color: var(--strong);
    font-weight: 600;
  }
  .feed small {
    font-size: var(--text-xs);
    color: var(--muted);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .feed time {
    flex: none;
    font-size: var(--text-xs);
    color: var(--muted);
    font-variant-numeric: tabular-nums;
  }
  .feed li.none,
  .none {
    margin: 0;
    font-size: var(--text-sm);
    color: var(--muted);
  }
  .feed li.none {
    padding: 24px 16px;
    justify-content: center;
    text-align: center;
  }
  .big {
    display: flex;
    align-items: flex-end;
    gap: 16px;
    flex-wrap: wrap;
  }
  .big > b {
    font-family: var(--font-heading);
    font-size: 52px;
    line-height: 1;
    font-weight: 600;
    letter-spacing: -0.03em;
    color: var(--strong);
    font-variant-numeric: tabular-nums;
  }
  .big > b.bad {
    color: var(--danger);
  }
  .trend {
    display: flex;
    align-items: center;
    gap: 8px;
    flex-wrap: wrap;
    padding-bottom: 6px;
  }
  .trend small {
    font-size: var(--text-xs);
    color: var(--muted);
  }
  .trend .lbl {
    flex-basis: 100%;
    color: var(--label);
  }
  .accent .trend small,
  .accent .meter p {
    color: var(--on-accent-soft);
  }
  .meter {
    margin-top: auto;
    display: flex;
    flex-direction: column;
    gap: 8px;
  }
  .meter p {
    margin: 0;
    display: flex;
    justify-content: space-between;
    gap: 8px;
    font-size: var(--text-sm);
    font-variant-numeric: tabular-nums;
  }
  .seg {
    display: flex;
    gap: 2px;
    height: 34px;
    border-radius: var(--r-field);
    overflow: hidden;
  }
  .seg span {
    flex-basis: 0;
    min-width: 6px;
    display: grid;
    place-items: center;
    font-size: var(--text-xs);
    font-weight: 600;
    font-variant-numeric: tabular-nums;
  }
  .seg .ok,
  .legend i.ok {
    background: var(--accent);
    color: var(--on-accent);
  }
  .seg .bad,
  .legend i.bad {
    background: var(--navy-950) var(--hatch);
    color: var(--strong);
    box-shadow: inset 0 0 0 1px var(--line-strong);
  }
  .seg .other,
  .legend i.other {
    background: var(--steel);
    color: var(--on-accent);
  }
  .legend {
    margin: 0;
    padding: 0;
    list-style: none;
    display: grid;
    grid-template-columns: repeat(3, minmax(0, 1fr));
    gap: 10px;
  }
  .legend li {
    display: grid;
    grid-template-columns: auto 1fr;
    align-items: center;
    column-gap: 6px;
    row-gap: 2px;
  }
  .legend i {
    width: 10px;
    height: 10px;
    border-radius: 3px;
  }
  .legend span {
    font-size: var(--text-xs);
    color: var(--label);
  }
  .legend b {
    grid-column: 1 / -1;
    font-family: var(--font-heading);
    font-size: 20px;
    font-weight: 600;
    color: var(--strong);
    font-variant-numeric: tabular-nums;
  }
  .legend small {
    grid-column: 1 / -1;
    font-size: var(--text-xs);
    color: var(--muted);
  }
  .release {
    display: flex;
    flex-direction: column;
    gap: 6px;
  }
  .release b {
    font-family: var(--font-heading);
    font-size: 40px;
    line-height: 1.05;
    font-weight: 600;
    letter-spacing: -0.02em;
    color: var(--strong);
    overflow-wrap: anywhere;
  }
  .release p {
    margin: 0;
    font-size: var(--text-md);
    color: var(--on-steel);
  }
  .release .env {
    display: inline-flex;
    height: 22px;
    padding: 0 9px;
    align-items: center;
    border-radius: 999px;
    background: var(--accent);
    color: var(--on-accent);
    font-size: var(--text-xs);
    font-weight: 600;
  }
  .release small {
    font-size: var(--text-xs);
    color: var(--on-steel);
  }
  .older {
    margin: auto 0 0;
    padding: 12px 0 0;
    list-style: none;
    display: flex;
    flex-direction: column;
    gap: 8px;
    border-top: 1px solid var(--white-20);
  }
  .older li {
    display: grid;
    grid-template-columns: auto minmax(0, 1fr) auto;
    gap: 10px;
    align-items: baseline;
    font-size: var(--text-sm);
    color: var(--on-steel);
  }
  .filter {
    display: flex;
    align-items: center;
    gap: 6px;
    font-size: var(--text-sm);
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
  .pods :global(.table) {
    padding: 0;
    border: 0;
    border-radius: 0;
    background: none;
  }
  @media (max-width: 1180px) {
    .duo {
      grid-template-columns: minmax(0, 1fr);
    }
  }
  @media (prefers-reduced-motion: reduce) {
    .quick button:hover {
      transform: none;
    }
  }
</style>
