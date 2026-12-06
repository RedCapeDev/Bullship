<script lang="ts">
  import type { MonitorPod } from '../api'
  import { age, bytes, cores, resources } from './format'

  let {
    pods,
    usage,
    selected,
    onselect,
  }: {
    pods: MonitorPod[]
    usage: Record<string, { cpu?: number; memory?: number }>
    selected: string
    onselect?: (pod: string) => void
  } = $props()

  const tone: Record<string, string> = { Running: 'on', Pending: 'warn', Failed: 'err', Unknown: 'err' }
  const notReady = (r: string) => {
    const [a, b] = r.split('/')
    return a !== b
  }
</script>

{#snippet meter(p: MonitorPod, kind: 'cpu' | 'memory')}
  {@const r = resources(p, kind)}
  {@const u = usage[p.name]?.[kind]}
  {@const f = kind === 'cpu' ? cores : bytes}
  {@const max = r.limit ?? r.request}
  <div class="meter">
    <span class="track">
      {#if max && u != null}
        <i class:hot={u > max * 0.9} style:width="{Math.min(100, (u / max) * 100)}%"></i>
      {/if}
      {#if r.limit && r.request}
        <em style:left="{Math.min(100, (r.request / r.limit) * 100)}%"></em>
      {/if}
    </span>
    <small>
      {u == null ? 'n/a' : f(u)}<span class="dim"
        >{#if r.request != null}, req {f(r.request)}{/if}{#if r.limit != null}, lim {f(r.limit)}{/if}{#if r.request == null && r.limit == null}, no request{/if}</span
      >
    </small>
  </div>
{/snippet}

<div class="table">
  <table>
    <caption class="sr">Pods.{onselect ? ' Select a pod name to filter the charts to that pod.' : ''}</caption>
    <thead>
      <tr>
        <th scope="col">Pod</th>
        <th scope="col">Phase</th>
        <th scope="col">Ready</th>
        <th scope="col" class="num">Restarts</th>
        <th scope="col">Node</th>
        <th scope="col" class="num">Age</th>
        <th scope="col">CPU</th>
        <th scope="col">Memory</th>
      </tr>
    </thead>
    <tbody>
      {#each pods as p (p.name)}
        <tr class:sel={selected === p.name}>
          <th scope="row">
            {#if onselect}
              <button class="link mono" type="button" aria-pressed={selected === p.name} onclick={() => onselect(selected === p.name ? '' : p.name)}>
                {p.name}
              </button>
            {:else}
              <span class="mono">{p.name}</span>
            {/if}
          </th>
          <td><span class="phase {tone[p.phase] ?? ''}">{p.phase}</span></td>
          <td class="mono" class:warn={notReady(p.ready)}>{p.ready}</td>
          <td class="num mono" class:warn={p.restarts > 0}>{p.restarts}</td>
          <td class="clip dim">{p.node || 'n/a'}</td>
          <td class="num mono dim" title={p.started_at ?? ''}>{age(p.started_at)}</td>
          <td>{@render meter(p, 'cpu')}</td>
          <td>{@render meter(p, 'memory')}</td>
        </tr>
      {:else}
        <tr><td colspan="8"><div class="empty"><b>No pods</b>This namespace has no pods.</div></td></tr>
      {/each}
    </tbody>
  </table>
</div>

<style>
  table {
    width: 100%;
    min-width: 980px;
    border-collapse: collapse;
    font-size: 13px;
  }
  th,
  td {
    padding: 10px 14px;
    text-align: left;
    border-bottom: 1px solid var(--line-soft);
    white-space: nowrap;
  }
  thead th {
    height: 40px;
    padding-top: 0;
    padding-bottom: 0;
    font-size: 11px;
    font-weight: 600;
    letter-spacing: 0.07em;
    text-transform: uppercase;
    color: var(--faint);
    border-bottom-color: var(--line);
  }
  tbody th {
    font-weight: 400;
  }
  tbody tr:hover {
    background: var(--row-hover);
  }
  tr.sel {
    background: var(--accent-wash);
  }
  tbody tr:last-child > * {
    border-bottom: 0;
  }
  .num {
    text-align: right;
    font-variant-numeric: tabular-nums;
  }
  .clip {
    max-width: 180px;
  }
  .link {
    font-size: 12.5px;
  }
  .warn {
    color: var(--warn);
  }
  .phase {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    color: var(--soft);
  }
  .phase::before {
    content: '';
    width: 7px;
    height: 7px;
    border-radius: 50%;
    background: var(--faint);
  }
  .phase.on::before {
    background: var(--on);
  }
  .phase.warn::before {
    background: var(--warn);
  }
  .phase.err::before {
    background: var(--danger);
  }
  .meter {
    display: flex;
    flex-direction: column;
    gap: 5px;
    min-width: 150px;
  }
  .track {
    position: relative;
    width: 120px;
    height: 8px;
    border-radius: 999px;
    background: var(--chip);
  }
  .track i {
    display: block;
    height: 100%;
    border-radius: 999px;
    background: var(--accent);
  }
  .track i.hot {
    background: var(--warn);
  }
  .track em {
    position: absolute;
    top: -3px;
    width: 2px;
    height: 14px;
    border-radius: 1px;
    background: var(--soft);
  }
  .meter small {
    font-family: var(--mono);
    font-size: 11.5px;
    color: var(--soft);
  }
  .sr {
    position: absolute;
    width: 1px;
    height: 1px;
    overflow: hidden;
    clip-path: inset(50%);
    white-space: nowrap;
  }
</style>
