<script lang="ts">
  import Diff from '@lucide/svelte/icons/diff'
  import { onMount } from 'svelte'
  import { listPipelines, listReleases, type Env, type Pipeline, type Release } from '../api'
  import { errMsg, notify, ui } from '../store.svelte'
  import Skeleton from '../Skeleton.svelte'

  let pipes = $state<Pipeline[]>([])
  let envs = $state<Env[]>([])
  let releases = $state<Release[]>([])
  let a = $state('')
  let b = $state('')
  let loading = $state(true)

  const cell = (p: string, e: string) => releases.find((r) => r.pipeline_id === p && r.env === e)
  const differs = (p: string) => !!a && !!b && cell(p, a)?.version !== cell(p, b)?.version

  function ago(t: string) {
    const s = Math.max(0, Math.round((Date.now() - Date.parse(t)) / 1000))
    if (s < 60) return `${s}s ago`
    if (s < 3600) return `${Math.floor(s / 60)}m ago`
    if (s < 86400) return `${Math.floor(s / 3600)}h ago`
    return `${Math.floor(s / 86400)}d ago`
  }

  onMount(async () => {
    try {
      const [p, r] = await Promise.all([listPipelines(), listReleases()])
      pipes = p
      envs = r.envs
      releases = r.releases
    } catch (e) {
      notify(errMsg(e), 'err')
    }
    loading = false
  })

  function openRun(id: string) {
    ui.run = id
    ui.page = 'runs'
  }
</script>

<div class="page">
  <header class="head">
    <div>
      <h1>Releases</h1>
      <p>Live version per pipeline and environment</p>
    </div>
    <div class="cmp">
      <span class="dim">Compare</span>
      <select aria-label="First environment" bind:value={a}>
        <option value="">-</option>
        {#each envs as e (e.key)}<option value={e.key}>{e.name || e.key}</option>{/each}
      </select>
      <select aria-label="Second environment" bind:value={b}>
        <option value="">-</option>
        {#each envs as e (e.key)}<option value={e.key}>{e.name || e.key}</option>{/each}
      </select>
    </div>
  </header>

  <div class="table" aria-busy={loading}>
    <div class="grid" style="--cols: minmax(0,1.4fr) repeat({Math.max(envs.length, 1)}, minmax(0,1fr))">
      <div class="tr th"><span>Pipeline</span>{#each envs as e (e.key)}<span>{e.name || e.key}</span>{/each}</div>
      {#if loading}
        <Skeleton rows={4} cols={3} />
      {:else}
      {#each pipes as p (p.id)}
        <div class="tr" class:diff={differs(p.id)}>
          <div class="cell"><b>{p.name}{#if differs(p.id)} <span class="neq" title="Versions differ"><Diff size={14} aria-label="Versions differ" /></span>{/if}</b><small class="dim">{p.project}</small></div>
          {#each envs as e (e.key)}
            {@const r = cell(p.id, e.key)}
            <div class="cell">
              {#if r}
                <b class="mono">{r.version}</b>
                <small class="dim">{ago(r.at)}, <button class="link" type="button" onclick={() => openRun(r.run_id)}>run</button></small>
              {:else}
                <span class="dim">none</span>
              {/if}
            </div>
          {/each}
        </div>
      {:else}
        <div class="empty"><b>No pipelines yet</b>Create one to get started.</div>
      {/each}
      {/if}
    </div>
  </div>
</div>

<style>
  .cmp {
    display: flex;
    gap: 8px;
    align-items: center;
  }
  .tr {
    transition: background-color var(--dur) var(--ease-out);
  }
  .diff {
    background: var(--accent-wash);
  }
  .neq {
    display: inline-flex;
    vertical-align: -2px;
    color: var(--accent-text);
  }
</style>
