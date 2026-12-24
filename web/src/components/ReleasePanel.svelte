<script lang="ts">
  import { onMount } from 'svelte'
  import { getRelease, releaseAction, releaseTemplates, startRelease, type ReleaseTemplate, type ReleaseVerb, type ReleaseView, type Safeguard } from '../api'
  import { errMsg, go, notify, ui } from '../store.svelte'
  import Spinner from '../Spinner.svelte'

  let { env, flag, onchange }: { env: string; flag: string; onchange: () => unknown } = $props()

  let plan = $state<ReleaseView | null>(null)
  let templates = $state<ReleaseTemplate[]>([])
  let template = $state('')
  let safeguards = $state('')
  let loading = $state(true)
  let busy = $state('')
  let error = $state('')
  let now = $state(Date.now())

  const unfinished = $derived(!!plan && ['active', 'paused', 'awaiting_approval'].includes(plan.state))
  const due = $derived.by(() => {
    if (plan?.state !== 'active') return null
    const after = plan.milestones[plan.current]?.advance_after
    if (!after) return null
    return new Date(plan.milestone_started_at).getTime() + millis(after)
  })

  const units: Record<string, number> = { ns: 1e-6, us: 1e-3, µs: 1e-3, ms: 1, s: 1000, m: 60000, h: 3600000 }

  function millis(duration: string) {
    let total = 0
    for (const [, n, unit] of duration.matchAll(/([\d.]+)(ns|us|µs|ms|s|m|h)/g)) total += Number(n) * units[unit]
    return total
  }

  function left(ms: number) {
    if (ms <= 0) return 'due now'
    const s = Math.ceil(ms / 1000)
    const h = Math.floor(s / 3600)
    const m = Math.floor((s % 3600) / 60)
    return h ? `in ${h}h ${m}m` : m ? `in ${m}m ${s % 60}s` : `in ${s}s`
  }

  onMount(() => {
    void load()
    let seen = 0
    const tick = setInterval(() => {
      now = Date.now()
      if (due && due !== seen && now > due + 2000 && !busy && !loading) {
        seen = due
        void changed()
      }
    }, 1000)
    return () => clearInterval(tick)
  })

  async function load() {
    loading = true
    error = ''
    try {
      ;[plan, templates] = await Promise.all([getRelease(env, flag), releaseTemplates.list()])
      template ||= templates[0]?.key ?? ''
    } catch (e) {
      error = errMsg(e)
    } finally {
      loading = false
    }
  }

  async function changed() {
    const before = `${plan?.current}/${plan?.state}`
    await load()
    if (`${plan?.current}/${plan?.state}` !== before) await onchange()
  }

  async function run(name: string, request: () => Promise<unknown>, done: string) {
    busy = name
    error = ''
    try {
      await request()
      await load()
      notify(done)
      await onchange()
    } catch (e) {
      await load()
      error = errMsg(e)
    } finally {
      busy = ''
    }
  }

  function parseSafeguards(): Safeguard[] {
    return safeguards
      .split('\n')
      .map((line) => line.trim())
      .filter(Boolean)
      .map((line) => {
        const [endpoint, mode, ...rest] = line.split(':')
        if (rest.length || (mode !== undefined && mode !== 'rollback')) throw new Error(`Write "${line}" as endpoint or endpoint:rollback`)
        return { endpoint, rollback: mode === 'rollback' }
      })
  }

  function start(ev: SubmitEvent) {
    ev.preventDefault()
    void run('start', async () => startRelease(env, flag, template, parseSafeguards()), `Release of ${flag} started`)
  }

  function act(verb: ReleaseVerb) {
    void run(verb, () => releaseAction(env, flag, verb), `Release of ${flag} updated`)
  }

  function openRequest(id: number) {
    go('change-requests')
    ui.cr = String(id)
  }
</script>

<section class="release" aria-label="Release" aria-busy={loading}>
  <div class="panel-head">
    <b>Release</b>
    {#if plan}<span class="pill" class:warm={unfinished}>{plan.state.replace('_', ' ')}</span>{/if}
  </div>

  {#if error}<p class="error" role="alert">{error}</p>{/if}

  {#if loading && !plan}
    <Spinner />
  {:else}
    {#if plan}
      <p class="dim">
        Template <span class="mono">{plan.template}</span>, milestone {plan.current + 1} of {plan.milestones.length}.
        {#if due}Advances {left(due - now)}.{/if}
      </p>
      <ol>
        {#each plan.milestones as m, i}
          <li class:past={i < plan.current || plan.state === 'completed'} class:current={i === plan.current && plan.state !== 'completed'} aria-current={i === plan.current ? 'step' : undefined}>
            {i < plan.current || plan.state === 'completed' ? '✓ ' : ''}{m.name}
          </li>
        {/each}
      </ol>
      {#if plan.reason}<p class="dim">{plan.reason}</p>{/if}
      {#if plan.safeguards.length}
        <p class="dim">Safeguards: {plan.safeguards.map((s) => (s.rollback ? `${s.endpoint} (rolls back)` : `${s.endpoint} (pauses)`)).join(', ')}</p>
      {/if}
      {#if plan.pending_cr}
        <p><button class="link" type="button" onclick={() => plan?.pending_cr && openRequest(plan.pending_cr)}>Waiting for change request #{plan.pending_cr}</button></p>
      {/if}
    {/if}

    {#if unfinished && plan}
      <div class="actions">
        <button class="primary" type="button" disabled={plan.state !== 'active' || !!busy} onclick={() => act('advance')}>Advance</button>
        <button class="secondary" type="button" disabled={plan.state !== 'active' || !!busy} onclick={() => act('pause')}>Pause</button>
        <button class="secondary" type="button" disabled={plan.state !== 'paused' || !!busy} onclick={() => act('resume')}>Resume</button>
        <button class="secondary" type="button" disabled={plan.state === 'awaiting_approval' || !!busy} onclick={() => act('rollback')}>Roll back</button>
        <button class="sm" type="button" title="End the release and leave the flag as it is" disabled={plan.state === 'awaiting_approval' || !!busy} onclick={() => act('stop')}>Stop release</button>
      </div>
    {:else if templates.length}
      <form onsubmit={start}>
        <div class="fields">
          <label>Template
            <select bind:value={template}>
              {#each templates as t (t.key)}<option value={t.key}>{t.key}</option>{/each}
            </select>
          </label>
          <label>Safeguards, one per line
            <textarea class="mono" rows="2" placeholder="alertmanager:rollback" bind:value={safeguards}></textarea>
          </label>
        </div>
        <div><button class="primary" type="submit" disabled={!!busy} aria-busy={busy === 'start'}>{#if busy === 'start'}<Spinner />{/if}Start release</button></div>
      </form>
    {:else if !error}
      <p class="dim">No release templates yet. An admin can create one on the Release templates page.</p>
    {/if}
  {/if}
</section>

<style>
  .release, form { display: flex; flex-direction: column; gap: 12px; }
  .release { border-top: 1px solid var(--line); padding-top: 16px; }
  p { margin: 0; }
  ol { display: flex; flex-wrap: wrap; gap: 8px; margin: 0; padding: 0; list-style: none; }
  li { padding: 6px 14px; border-radius: 999px; background: var(--chip); color: var(--chip-text); font-size: 12.5px; }
  li.past { color: var(--on); }
  li.current { background: var(--accent); color: var(--on-accent); font-weight: 600; }
  .actions { display: flex; flex-wrap: wrap; gap: 8px; align-items: center; }
  textarea { padding: 10px 14px; border-radius: var(--r-field); border: 1px solid var(--input-line); background: var(--field); color: var(--strong); font-size: 13px; outline: none; resize: vertical; }
</style>
