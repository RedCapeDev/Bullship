<script lang="ts">
  import 'layerchart/core.css'
  import { LineChart } from 'layerchart'
  import type { AnyScale } from 'layerchart/utils/scales.svelte'
  import { onMount } from 'svelte'
  import { SvelteSet } from 'svelte/reactivity'
  import { DUR, still } from '../motion'
  import type { MetricRange, MetricSeries } from '../api'
  import { byUnit, timeFull, timeTick } from './format'

  type Marker = { at: Date; label: string }
  type Row = { t: Date; v: Record<string, number> }

  let {
    title,
    data,
    range,
    domain,
    markers,
    look,
  }: {
    title: string
    data: MetricSeries
    range: MetricRange
    domain: [Date, Date]
    markers: Marker[]
    look: (pod: string) => { color: string; dashed: boolean }
  } = $props()

  const hidden = new SvelteSet<string>()
  let intro = $state(!still)

  onMount(() => {
    const t = setTimeout(() => (intro = false), DUR.enter + 100)
    return () => clearTimeout(t)
  })
  const fmt = $derived(byUnit[data.unit])

  const rows = $derived.by(() => {
    const at = new Map<number, Row>()
    for (const s of data.series)
      for (const [t, v] of s.points) {
        let r = at.get(t)
        if (!r) at.set(t, (r = { t: new Date(t), v: {} }))
        r.v[s.pod] = v
      }
    return [...at.values()].sort((a, b) => +a.t - +b.t)
  })

  const series = $derived(
    data.series.map((s) => {
      const l = look(s.pod)
      return {
        key: s.pod,
        label: s.pod,
        value: (d: Row) => d.v[s.pod],
        color: l.color,
        selected: data.series.length < 2 || !hidden.has(s.pod),
        props: l.dashed ? { 'stroke-dasharray': '4 3' } : {},
      }
    }),
  )

  const inRange = $derived(markers.filter((m) => m.at >= domain[0] && m.at <= domain[1]))

  const summary = $derived.by(() => {
    if (!data.series.length) return `${title}: no data in this range.`
    const last = data.series
      .map((s) => ({ pod: s.pod, v: s.points.at(-1)?.[1] }))
      .filter((x): x is { pod: string; v: number } => x.v != null && Number.isFinite(x.v))
      .sort((a, b) => b.v - a.v)
    const values = data.series.flatMap((s) => s.points.map((p) => p[1])).filter(Number.isFinite)
    const peak = values.length ? `Peak ${fmt(Math.max(...values))}.` : 'No values.'
    const top = last[0] ? ` Highest latest value: ${last[0].pod} at ${fmt(last[0].v)}.` : ''
    const n = (k: number, w: string) => `${k} ${w}${k === 1 ? '' : 's'}`
    return `${title}, ${n(data.series.length, 'pod')}.${top} ${peak} ${n(inRange.length, 'release')} in range.`
  })

  function toggle(pod: string) {
    if (hidden.has(pod)) hidden.delete(pod)
    else hidden.add(pod)
  }
</script>

<figure class="chart" aria-label={summary}>
  <figcaption>
    <b>{title}</b>
    <small>{data.unit}</small>
  </figcaption>
  {#if data.series.length}
    <div class="plot" class:intro aria-hidden="true">
      <LineChart
        data={rows}
        x="t"
        xDomain={domain}
        {series}
        padding={{ top: 18, right: 14, bottom: 26, left: 62 }}
        grid={{ x: false, y: true }}
        annotations={inRange.map((m) => ({
          type: 'line' as const,
          x: m.at,
          label: m.label,
          labelPlacement: 'top-right' as const,
          labelXOffset: 4,
        }))}
        props={{
          spline: { 'stroke-width': 2, 'stroke-linejoin': 'round', 'stroke-linecap': 'round' },
          yAxis: {
            format: fmt,
            ticks: data.unit === 'count' ? (s: AnyScale) => s.ticks?.(4).filter(Number.isInteger) : 4,
          },
          xAxis: { format: timeTick(range), ticks: 6 },
          tooltip: { header: { format: timeFull }, item: { format: fmt } },
        }}
      />
    </div>
    {#if data.series.length > 1}
      <div class="legend" role="group" aria-label="{title} series">
        {#each data.series as s (s.pod)}
          {@const l = look(s.pod)}
          <button type="button" aria-pressed={!hidden.has(s.pod)} onclick={() => toggle(s.pod)}>
            <i style:border-color={l.color} class:dashed={l.dashed}></i>{s.pod}
          </button>
        {/each}
      </div>
    {/if}
  {:else}
    <p class="none">No data in this range.</p>
  {/if}
</figure>

<style>
  .chart {
    margin: 0;
    min-width: 0;
    padding: 16px 18px 12px;
    background: var(--panel);
    border-radius: var(--r-tile);
    display: flex;
    flex-direction: column;
    gap: 8px;
  }
  figcaption {
    display: flex;
    align-items: baseline;
    gap: 8px;
  }
  figcaption b {
    font-size: var(--text-xs);
    font-weight: 600;
    color: var(--strong);
  }
  figcaption small {
    font-size: var(--text-xs);
    color: var(--faint);
  }
  .plot {
    height: 200px;
    --color-surface-100: var(--surface);
    --color-surface-300: var(--surface);
    --color-surface-content: var(--text);
    --color-primary: var(--accent);
  }
  .plot.intro :global(.lc-path) {
    animation: draw var(--dur-enter) var(--ease-out) both;
  }
  @keyframes draw {
    from {
      clip-path: inset(0 100% 0 0);
    }
    to {
      clip-path: inset(0 0 0 0);
    }
  }
  .plot :global(.lc-axis-tick-label),
  .plot :global(.lc-text) {
    font-size: var(--text-xs);
    fill: var(--muted);
    font-variant-numeric: tabular-nums;
  }
  .plot :global(.lc-grid-x-line),
  .plot :global(.lc-grid-y-line) {
    stroke: var(--line-strong);
    stroke-dasharray: 2 4;
  }
  .plot :global(.lc-annotation-line) {
    stroke: var(--soft);
    stroke-dasharray: 3 3;
    opacity: 0.8;
  }
  .plot :global(.lc-annotation-line-label) {
    fill: var(--soft);
    font-size: var(--text-xs);
  }
  :global(.lc-tooltip-root) {
    --color-surface-100: var(--panel);
    --color-surface-300: var(--panel);
    --color-surface-content: var(--text);
  }
  :global(.lc-tooltip-container[data-variant='default']) {
    border: 1px solid var(--line-strong);
    border-radius: 14px !important;
    box-shadow: var(--shadow);
    font-size: var(--text-xs) !important;
  }
  .legend {
    display: flex;
    flex-wrap: wrap;
    gap: 2px 4px;
  }
  .legend button {
    display: flex;
    align-items: center;
    gap: 6px;
    height: 28px;
    padding: 0 10px;
    border: 0;
    border-radius: 999px;
    background: transparent;
    color: var(--soft);
    font-family: var(--mono);
    font-size: var(--text-xs);
  }
  .legend button:hover {
    background: var(--hover);
  }
  .legend button[aria-pressed='false'] {
    color: var(--faint);
    text-decoration: line-through;
  }
  .legend button[aria-pressed='false'] i {
    opacity: 0.35;
  }
  .legend i {
    width: 14px;
    border-top: 2px solid;
    border-radius: 1px;
  }
  .legend i.dashed {
    border-top-style: dashed;
  }
  .none {
    margin: 0;
    height: 200px;
    display: grid;
    place-items: center;
    font-size: var(--text-sm);
    color: var(--faint);
  }
</style>
