<script lang="ts">
  import { onMount } from 'svelte'
  import ArrowLeft from '@lucide/svelte/icons/arrow-left'
  import CircleCheck from '@lucide/svelte/icons/circle-check'
  import CircleDashed from '@lucide/svelte/icons/circle-dashed'
  import CircleEqual from '@lucide/svelte/icons/circle-equal'
  import CircleX from '@lucide/svelte/icons/circle-x'
  import Plus from '@lucide/svelte/icons/plus'
  import TriangleAlert from '@lucide/svelte/icons/triangle-alert'
  import {
    experiments,
    type Experiment,
    type ExperimentArm,
    type ExperimentMetric,
    type ExperimentMetricResult,
    type ExperimentResults,
    type ResultStatus,
    type Rule,
  } from '../api'
  import { db, errMsg, focus, go, notify, refresh, slug, ui } from '../store.svelte'
  import RowDelete from '../RowDelete.svelte'
  import Spinner from '../Spinner.svelte'

  const WEEK = 7 * 86_400_000
  const MAX_METRICS = 5

  type Form = {
    key: string
    name: string
    env: string
    flag: string
    rule: number
    control: number
    metrics: ExperimentMetric[]
  }

  let list = $state.raw<Experiment[]>([])
  let loading = $state(true)
  let error = $state('')

  let results = $state.raw<ExperimentResults | null>(null)
  let resultsError = $state('')
  let resultsLoading = $state(false)
  let requestID = 0

  let form = $state<Form | null>(null)
  let editing = $state(false)
  let formError = $state('')
  let saving = $state(false)

  let actionError = $state('')
  let busy = $state(false)
  let confirming = $state<'stop' | 'ship' | null>(null)
  let shipVariant = $state(0)
  let dialog: HTMLDialogElement | undefined = $state()
  let now = $state(Date.now())

  const current = $derived(list.find((e) => e.key === ui.experiment) ?? null)
  const primary = $derived(results?.metrics.find((m) => m.primary) ?? null)
  const short = $derived(
    !!current?.started_at &&
      (current.stopped_at ? Date.parse(current.stopped_at) : now) - Date.parse(current.started_at) < WEEK,
  )
  const badRatio = $derived(results?.status === 'bad_sample_ratio')

  const formFlags = $derived(form ? db.flags.filter((f) => eligible(f.environments[form!.env]?.rules).length) : [])
  const formRules = $derived(form ? eligible(db.flags.find((f) => f.key === form!.flag)?.environments[form!.env]?.rules) : [])
  const formRule = $derived(formRules.find((r) => r.index === form?.rule)?.rule ?? null)

  onMount(() => {
    void load()
    void refresh()
  })

  $effect(() => {
    if (confirming) dialog?.showModal()
    else dialog?.close()
  })

  $effect(() => {
    ui.experiment
    form = null
    confirming = null
    actionError = ''
  })

  let shown = ''
  $effect(() => {
    const e = current
    const id = e && e.state !== 'draft' ? `${e.key}/${e.state}` : ''
    if (id === shown) return
    shown = id
    results = null
    resultsError = ''
    actionError = ''
    shipVariant = e?.control ?? 0
    if (e && id) void loadResults(e.key)
  })

  async function load() {
    loading = true
    error = ''
    try {
      list = await experiments.list()
    } catch (e) {
      error = errMsg(e)
    } finally {
      loading = false
    }
  }

  async function loadResults(key: string) {
    const id = ++requestID
    resultsLoading = true
    resultsError = ''
    now = Date.now()
    try {
      const next = await experiments.results(key)
      if (id !== requestID) return
      results = next
      list = list.map((e) => (e.key === key ? next.experiment : e))
    } catch (e) {
      if (id === requestID) resultsError = errMsg(e)
    } finally {
      if (id === requestID) resultsLoading = false
    }
  }

  function eligible(rules: Rule[] | undefined) {
    return (rules ?? [])
      .map((rule, index) => ({ rule, index }))
      .filter(({ rule }) => {
        const variants = rule.variants ?? []
        return variants.length <= 10 && variants.filter((v) => v.weight > 0).length >= 2
      })
  }

  const letter = (i: number) => String.fromCharCode(65 + i)
  const json = (v: unknown) => JSON.stringify(v) ?? ''
  const share = (rule: Rule, i: number) => {
    const total = (rule.variants ?? []).reduce((sum, v) => sum + v.weight, 0)
    return total ? Math.round(((rule.variants?.[i].weight ?? 0) / total) * 1000) / 10 : 0
  }
  const ruleLabel = (rule: Rule, index: number) =>
    `Rule ${index + 1}: ${(rule.variants ?? []).map((v, i) => `${letter(i)} ${json(v.value)} ${share(rule, i)}%`).join(', ')}` +
    (rule.rollout && rule.rollout.percent < 100 ? ` (rollout ${rule.rollout.percent}%)` : '')

  const envName = (key: string) => db.envs.find((e) => e.key === key)?.name || key
  const date = (at?: string) => (at ? new Date(at).toLocaleDateString('en-US', { dateStyle: 'medium' }) : 'Not started')
  const dateTime = (at: string) => new Date(at).toLocaleString('en-US', { dateStyle: 'medium', timeStyle: 'short' })
  const stateLabel = { draft: 'Draft', running: 'Running', stopped: 'Stopped' }

  function number(n: number) {
    const size = Math.abs(n)
    if (size !== 0 && size < 0.01) return n.toLocaleString('en-US', { maximumSignificantDigits: 2 })
    return (Math.round(n * 100) / 100 || 0).toLocaleString('en-US', { maximumFractionDigits: size >= 100 ? 1 : 2 })
  }
  const scaled = (m: ExperimentMetric, n: number) => (m.kind === 'conversion' ? n * 100 : n)
  const unit = (m: ExperimentMetric) => (m.kind === 'conversion' ? ' percentage points' : '')
  const interval = (m: ExperimentMetric, arm: ExperimentArm) =>
    arm.comparison ? `${number(scaled(m, arm.comparison.low))} to ${number(scaled(m, arm.comparison.high))}` : ''
  const signed = (n: number) => (number(n).startsWith('-') || number(n) === '0' ? number(n) : `+${number(n)}`)
  const mean = (m: ExperimentMetric, arm: ExperimentArm) =>
    !arm.units ? '' : m.kind === 'conversion' ? `${number(arm.mean * 100)}%` : number(arm.mean)

  function sentence(m: ExperimentMetric, arm: ExperimentArm) {
    const c = arm.comparison
    const name = `Variant ${letter(arm.variant)}`
    if (!c)
      return `${name} has no comparison for ${m.key} yet. It needs at least 100 users in this variant and in the control, and values that differ between users.`
    const amount = `${number(Math.abs(scaled(m, c.diff)))}${unit(m)}`
    const range = `(interval ${interval(m, arm)})`
    if (!c.significant)
      return `${name} shows no clear difference in ${m.key}: the change is ${number(scaled(m, c.diff))}${unit(m)} ${range}.`
    return `${name} ${c.diff > 0 ? 'raises' : 'lowers'} ${m.key} by ${amount} ${range}.`
  }

  function statusLabel(status: ResultStatus, stopped: boolean) {
    if (status === 'better') return 'Better'
    if (status === 'worse') return 'Worse'
    if (status === 'bad_sample_ratio') return 'No verdict'
    if (status === 'collecting') return stopped ? 'Not enough data' : 'Collecting data'
    return stopped ? 'No clear difference' : 'No clear difference yet'
  }

  function domain(m: ExperimentMetricResult) {
    const values = m.arms.flatMap((a) => (a.comparison ? [scaled(m, a.comparison.low), scaled(m, a.comparison.high)] : []))
    let min = Math.min(0, ...values)
    let max = Math.max(0, ...values)
    const pad = (max - min || 1) * 0.08
    min -= pad
    max += pad
    const zero = -min / (max - min)
    return { min, max, showMin: zero > 0.2, showMax: zero < 0.8, at: (v: number) => `${((v - min) / (max - min)) * 100}%` }
  }

  const chartText = (m: ExperimentMetricResult) =>
    `Difference from control in ${m.key}${unit(m) ? ', in percentage points' : ''}. ` +
    m.arms
      .filter((a) => !a.control)
      .map((a) => sentence(m, a))
      .join(' ')

  function open(key: string) {
    ui.experiment = key
    form = null
  }

  function newForm() {
    editing = false
    formError = ''
    const env = db.envs.find((e) => db.flags.some((f) => eligible(f.environments[e.key]?.rules).length))?.key ?? db.envs[0]?.key ?? ''
    form = { key: '', name: '', env, flag: '', rule: -1, control: 0, metrics: [{ key: '', kind: 'conversion', direction: 'increase', primary: true }] }
    pickFlag(db.flags.find((f) => eligible(f.environments[env]?.rules).length)?.key ?? '')
  }

  function editForm(e: Experiment) {
    editing = true
    formError = ''
    form = { key: e.key, name: e.name, env: e.env, flag: e.flag, rule: e.rule, control: e.control, metrics: e.metrics.map((m) => ({ ...m })) }
  }

  function pickEnv(env: string) {
    if (!form) return
    form.env = env
    const keep = eligible(db.flags.find((f) => f.key === form!.flag)?.environments[env]?.rules).length
    pickFlag(keep ? form.flag : (db.flags.find((f) => eligible(f.environments[env]?.rules).length)?.key ?? ''))
  }

  function pickFlag(flag: string) {
    if (!form) return
    form.flag = flag
    pickRule(eligible(db.flags.find((f) => f.key === flag)?.environments[form.env]?.rules)[0]?.index ?? -1)
  }

  function pickRule(index: number) {
    if (!form) return
    form.rule = index
    const rule = db.flags.find((f) => f.key === form!.flag)?.environments[form.env]?.rules[index]
    form.control = Math.max(0, rule?.variants?.findIndex((v) => v.weight > 0) ?? 0)
  }

  function setPrimary(index: number) {
    form?.metrics.forEach((m, i) => (m.primary = i === index))
  }

  function removeMetric(index: number) {
    if (!form) return
    form.metrics.splice(index, 1)
    if (!form.metrics.some((m) => m.primary)) setPrimary(0)
  }

  async function save(ev: SubmitEvent) {
    ev.preventDefault()
    if (!form) return
    const key = form.key.replace(/-+$/, '')
    if (!key) return (formError = 'Key is required')
    if (!editing && list.some((e) => e.key === key)) return (formError = 'An experiment with this key already exists')
    if (!formRule) return (formError = 'Choose a flag and a rule with variants')
    if (!formRule.variants?.[form.control]?.weight) return (formError = 'The control variant needs a weight above 0')
    if (form.metrics.some((m) => !m.key)) return (formError = 'Every metric needs a name')
    if (new Set(form.metrics.map((m) => m.key)).size !== form.metrics.length) return (formError = 'Metric names must differ')
    formError = ''
    saving = true
    try {
      const saved = await experiments.put(key, {
        name: form.name.trim(),
        env: form.env,
        flag: form.flag,
        rule: form.rule,
        control: form.control,
        metrics: form.metrics,
      })
      notify(`${key} experiment saved`)
      await load()
      open(saved.key)
    } catch (e) {
      formError = errMsg(e)
    } finally {
      saving = false
    }
  }

  async function act(action: () => Promise<Experiment>, done: (e: Experiment) => string) {
    actionError = ''
    busy = true
    try {
      const next = await action()
      list = list.map((e) => (e.key === next.key ? next : e))
      notify(done(next))
      await refresh()
    } catch (e) {
      actionError = errMsg(e)
    } finally {
      busy = false
      confirming = null
    }
  }

  const start = (e: Experiment) => act(() => experiments.start(e.key), () => `${e.key} started`)

  function confirm() {
    const e = current
    if (!e) return
    if (confirming === 'stop') void act(() => experiments.stop(e.key), () => `${e.key} stopped`)
    else
      void act(
        () => experiments.ship(e.key, shipVariant),
        (next) => (next.ship_request ? `Change request #${next.ship_request} created` : `Variant ${letter(shipVariant)} shipped`),
      )
  }

  async function remove(key: string) {
    try {
      await experiments.del(key)
      notify(`${key} deleted`, 'off')
      if (ui.experiment === key) ui.experiment = ''
    } catch (e) {
      notify(errMsg(e), 'err')
    }
    await load()
  }

  function viewRequest(id: number) {
    go('change-requests')
    if (ui.page === 'change-requests') ui.cr = String(id)
  }
</script>

{#snippet verdict(status: ResultStatus, stopped: boolean)}
  <span class="pill status {status}">
    {#if status === 'better'}<CircleCheck size={13} />{:else if status === 'worse'}<CircleX size={13} />{:else if status === 'bad_sample_ratio'}<TriangleAlert size={13} />{:else if status === 'collecting'}<CircleDashed size={13} />{:else}<CircleEqual size={13} />{/if}
    {statusLabel(status, stopped)}
  </span>
{/snippet}

{#snippet warning(title: string, text: string, severe: boolean)}
  <div class="notice" class:err={severe}>
    <TriangleAlert size={18} />
    <div><b>{title}</b><small>{text}</small></div>
  </div>
{/snippet}

{#snippet sdkNote()}
  <p class="note">
    The Go SDK sends data by default. The other SDKs send it only with the option <code>experiments</code> and a server
    key. Users of SDKs older than this version, and of clients without the option, are missing from the results.
  </p>
{/snippet}

<div class="page">
  {#if form}
    <header class="head">
      <div>
        <h1>{editing ? `Edit ${form.key}` : 'New experiment'}</h1>
        <p>Saved as a draft. Nothing is measured until you start it</p>
      </div>
    </header>

    <form class="panel" onsubmit={save}>
      <div class="fields">
        <label
          >Key
          <input
            class="mono"
            placeholder="checkout-button"
            disabled={editing}
            {@attach focus}
            value={form.key}
            oninput={(e) => (e.currentTarget.value = form!.key = slug(e.currentTarget.value))}
          /></label
        >
        <label>Name<input placeholder="Checkout button text" maxlength="200" bind:value={form.name} /></label>
      </div>
      <div class="fields">
        <label
          >Environment
          <select value={form.env} onchange={(e) => pickEnv(e.currentTarget.value)}>
            {#each db.envs as e (e.key)}<option value={e.key}>{e.name || e.key}</option>{/each}
          </select></label
        >
        <label
          >Flag
          <select value={form.flag} disabled={!formFlags.length} onchange={(e) => pickFlag(e.currentTarget.value)}>
            {#if !formFlags.length}<option value={form.flag}>No flag to choose</option>{/if}
            {#each formFlags as f (f.key)}<option value={f.key}>{f.key}</option>{/each}
          </select></label
        >
        <label
          >Rule
          <select value={form.rule} disabled={!formRules.length} onchange={(e) => pickRule(Number(e.currentTarget.value))}>
            {#if !formRule}<option value={form.rule}>Choose a rule</option>{/if}
            {#each formRules as r (r.index)}<option value={r.index}>{ruleLabel(r.rule, r.index)}</option>{/each}
          </select></label
        >
        <label
          >Control variant
          <select bind:value={form.control} disabled={!formRule}>
            {#each formRule?.variants ?? [] as v, i}
              {#if v.weight > 0}<option value={i}>{letter(i)}: {json(v.value)}</option>{/if}
            {/each}
          </select></label
        >
      </div>
      {#if !formFlags.length && db.loaded}
        <p class="note">
          No flag in {envName(form.env)} has a rule with at least two variants. Add variants to a rule on the Flags page
          first.
        </p>
      {/if}

      <div class="panel-head"><b>Metrics</b><small>1 to {MAX_METRICS}. The primary metric decides the result</small></div>
      {#each form.metrics as m, i (i)}
        <fieldset class="fields metric">
          <legend class="sr">Metric {i + 1}</legend>
          <label
            >Metric name
            <input
              class="mono"
              placeholder="purchase"
              value={m.key}
              oninput={(e) => (e.currentTarget.value = m.key = slug(e.currentTarget.value))}
            /></label
          >
          <label
            >Kind
            <select bind:value={m.kind}>
              <option value="conversion">Conversion (share of users)</option>
              <option value="value">Value (average per user)</option>
            </select></label
          >
          <label
            >Better when it
            <select bind:value={m.direction}>
              <option value="increase">goes up</option>
              <option value="decrease">goes down</option>
            </select></label
          >
          <div class="metric-end">
            <label class="radio"><input type="radio" name="primary" checked={m.primary} onchange={() => setPrimary(i)} />Primary</label>
            <button class="secondary" type="button" disabled={form.metrics.length === 1} aria-label="Remove metric {i + 1}" onclick={() => removeMetric(i)}>Remove</button>
          </div>
        </fieldset>
      {/each}
      <div>
        <button
          class="secondary"
          type="button"
          disabled={form.metrics.length >= MAX_METRICS}
          onclick={() => form!.metrics.push({ key: '', kind: 'conversion', direction: 'increase', primary: false })}>Add metric</button
        >
      </div>
      {@render sdkNote()}
      <div class="panel-foot">
        <span class="error" role="alert">{formError}</span>
        <div>
          <button class="secondary" type="button" onclick={() => (form = null)}>Cancel</button>
          <button class="primary" type="submit" disabled={saving} aria-busy={saving}>{#if saving}<Spinner />{/if}Save draft</button>
        </div>
      </div>
    </form>
  {:else if current}
    {@const e = current}
    {@const stopped = e.state === 'stopped'}
    <header class="head">
      <div>
        <button class="sm back" type="button" onclick={() => open('')}><ArrowLeft size={14} />All experiments</button>
        <h1>{e.name}</h1>
        <p>
          <span class="mono">{e.key}</span> on <span class="mono">{e.flag}</span>, rule {e.rule + 1}, in {envName(e.env)}
        </p>
      </div>
      <div class="actions">
        {#if e.state === 'draft'}
          <button class="secondary" type="button" onclick={() => editForm(e)}>Edit</button>
          <button class="primary" type="button" disabled={busy} aria-busy={busy} onclick={() => start(e)}>{#if busy}<Spinner />{/if}Start</button>
        {:else}
          <button class="secondary" type="button" disabled={resultsLoading} aria-busy={resultsLoading} onclick={() => loadResults(e.key)}>{#if resultsLoading}<Spinner />{/if}Refresh</button>
          {#if e.state === 'running'}
            <button class="primary" type="button" disabled={busy} onclick={() => (confirming = 'stop')}>Stop</button>
          {/if}
        {/if}
        {#if e.state !== 'running'}
          {#key e.key}<RowDelete onconfirm={() => remove(e.key)} />{/key}
        {/if}
      </div>
    </header>

    {#if actionError}<p class="error" role="alert">{actionError}</p>{/if}

    <section class="panel" aria-label="Setup">
      <dl>
        <div><dt>State</dt><dd><span class="pill" class:warm={e.state === 'running'}>{stateLabel[e.state]}</span></dd></div>
        <div><dt>Started</dt><dd>{e.started_at ? dateTime(e.started_at) : 'Not started'}</dd></div>
        {#if e.stopped_at}<div><dt>Stopped</dt><dd>{dateTime(e.stopped_at)}</dd></div>{/if}
        <div>
          <dt>Variants</dt>
          <dd>
            {#each e.variants ?? [] as v, i}
              <span class="mono">{letter(i)}: {json(v.value)}{i === e.control ? ' (control)' : ''}</span>
            {:else}
              The rule has no variants now
            {/each}
          </dd>
        </div>
        <div>
          <dt>Metrics</dt>
          <dd>
            {#each e.metrics as m (m.key)}
              <span><span class="mono">{m.key}</span> ({m.kind}, better when it goes {m.direction === 'increase' ? 'up' : 'down'}{m.primary ? ', primary' : ''})</span>
            {/each}
          </dd>
        </div>
        {#if e.unit_attr}<div><dt>Users told apart by</dt><dd class="mono">{e.unit_attr}</dd></div>{/if}
      </dl>
      {#if e.state === 'draft'}
        <p class="note">Starting locks the rules of this flag in {envName(e.env)}. You can still raise the rollout percent or turn the flag off.</p>
      {/if}
      {#if !stopped}{@render sdkNote()}{/if}
    </section>

    {#if e.state !== 'draft'}
      {#if resultsError}
        <p class="error" role="alert">{resultsError} <button class="sm" type="button" onclick={() => loadResults(e.key)}>Try again</button></p>
      {/if}
      {#if !results && resultsLoading}
        <div class="empty"><Spinner size={18} /><span class="sr">Loading results</span></div>
      {/if}
      {#if results}
        {#if badRatio}
          {@render warning(
            'The split of users is wrong, so there is no verdict',
            'The number of users per variant does not match the weights of the rule. Something drops or adds users. Do not use these numbers. Find the cause and run a new experiment.',
            true,
          )}
        {/if}
        {#if results.mismatched > 0}
          {@render warning(
            `${results.mismatched.toLocaleString('en-US')} events did not match and were dropped`,
            'An SDK reported another variant than the server computes. Update old SDKs.',
            false,
          )}
        {/if}
        {#if short}
          {@render warning(
            'Less than 7 days of data',
            'People behave differently on different weekdays. Run at least 7 days before you decide.',
            false,
          )}
        {/if}

        {#if primary && !badRatio}
          <section class="panel" aria-labelledby="summary-heading">
            <div class="panel-head">
              <b id="summary-heading">{stopped ? 'Result' : 'Result so far'}</b>
              {@render verdict(results.status, stopped)}
            </div>
            {#each primary.arms.filter((a) => !a.control) as arm (arm.variant)}
              <p class="sentence">{sentence(primary, arm)}</p>
            {/each}
          </section>
        {/if}

        {#each results.metrics as m (m.key)}
          {@const d = domain(m)}
          <section class="panel" aria-label="Metric {m.key}">
            <div class="panel-head">
              <b class="mono">{m.key}</b>
              <small>{m.primary ? 'Primary metric' : 'Secondary metric'}, better when it goes {m.direction === 'increase' ? 'up' : 'down'}</small>
            </div>
            <div class="scroll">
              <table>
                <thead>
                  <tr>
                    <th scope="col">Variant</th>
                    <th scope="col" class="num">Users</th>
                    {#if m.kind === 'conversion'}<th scope="col" class="num">Converted</th>{:else}<th scope="col" class="num">Total</th>{/if}
                    <th scope="col" class="num">{m.kind === 'conversion' ? 'Rate' : 'Average per user'}</th>
                    {#if !badRatio}
                      <th scope="col" class="num">Difference{m.kind === 'conversion' ? ' (points)' : ''}</th>
                      <th scope="col" class="num">Interval</th>
                      <th scope="col" class="num">Relative</th>
                      <th scope="col">Status</th>
                    {/if}
                  </tr>
                </thead>
                <tbody>
                  {#each m.arms as arm (arm.variant)}
                    <tr>
                      <th scope="row"><b>{letter(arm.variant)}</b> <span class="mono">{json(arm.value)}</span></th>
                      <td class="num">{arm.units.toLocaleString('en-US')}</td>
                      <td class="num">{m.kind === 'conversion' ? arm.converted.toLocaleString('en-US') : number(arm.sum)}</td>
                      <td class="num">{mean(m, arm)}</td>
                      {#if !badRatio}
                        <td class="num">{arm.comparison ? signed(scaled(m, arm.comparison.diff)) : ''}</td>
                        <td class="num">{interval(m, arm)}</td>
                        <td class="num">{arm.comparison?.relative !== undefined ? `${signed(arm.comparison.relative * 100)}%` : ''}</td>
                        <td>{#if arm.control}Control{:else if arm.status}{@render verdict(arm.status, stopped)}{/if}</td>
                      {/if}
                    </tr>
                  {/each}
                </tbody>
              </table>
            </div>
            {#if !badRatio && m.arms.some((a) => a.comparison)}
              <figure>
                <figcaption>Difference from control{m.kind === 'conversion' ? ', percentage points' : ''}. The line is the interval, the dot the estimate</figcaption>
                <div class="chart" role="img" aria-label={chartText(m)}>
                  {#each m.arms.filter((a) => !a.control) as arm (arm.variant)}
                    <span class="arm">{letter(arm.variant)}</span>
                    <svg width="100%" height="34" aria-hidden="true">
                      <line class="zero" x1={d.at(0)} x2={d.at(0)} y1="0" y2="34" />
                      {#if arm.comparison}
                        {@const c = arm.comparison}
                        <line class="range" x1={d.at(scaled(m, c.low))} x2={d.at(scaled(m, c.high))} y1="17" y2="17" />
                        <line class="range" x1={d.at(scaled(m, c.low))} x2={d.at(scaled(m, c.low))} y1="11" y2="23" />
                        <line class="range" x1={d.at(scaled(m, c.high))} x2={d.at(scaled(m, c.high))} y1="11" y2="23" />
                        <circle class="point" cx={d.at(scaled(m, c.diff))} cy="17" r="5" />
                      {/if}
                    </svg>
                  {/each}
                  <span></span>
                  <svg width="100%" height="18" aria-hidden="true">
                    {#if d.showMin}<text x="0" y="13">{number(d.min)}</text>{/if}
                    <text x={d.at(0)} y="13" text-anchor="middle">0</text>
                    {#if d.showMax}<text x="100%" y="13" text-anchor="end">{number(d.max)}</text>{/if}
                  </svg>
                </div>
              </figure>
            {/if}
          </section>
        {/each}

        {#if stopped}
          <section class="panel" aria-labelledby="ship-heading">
            <div class="panel-head"><b id="ship-heading">Ship a variant</b><small>The rule then serves one value to everyone it matches</small></div>
            {#if e.shipped !== undefined}
              <p class="sentence">Variant {letter(e.shipped)} was shipped.</p>
            {:else if e.ship_request !== undefined}
              <div class="notice">
                <CircleDashed size={18} />
                <div>
                  <b>Change request #{e.ship_request} waits for approval</b>
                  <small>{envName(e.env)} is protected. Variant {letter(e.shipping ?? 0)} ships when the request is applied.</small>
                </div>
                <button class="secondary" type="button" onclick={() => viewRequest(e.ship_request!)}>View request</button>
              </div>
            {:else}
              <div class="ship">
                <label
                  >Variant to ship
                  <select bind:value={shipVariant}>
                    {#each e.variants ?? [] as v, i}<option value={i}>{letter(i)}: {json(v.value)}{i === e.control ? ' (control)' : ''}</option>{/each}
                  </select></label
                >
                <button class="primary" type="button" disabled={busy} onclick={() => (confirming = 'ship')}>Ship</button>
              </div>
            {/if}
          </section>
        {/if}
      {/if}
    {/if}
  {:else}
    <header class="head">
      <div>
        <h1>Experiments</h1>
        <p>A/B tests on a flag rule with variants</p>
      </div>
      <button class="primary new" type="button" onclick={newForm} disabled={!db.loaded}><Plus size={16} />New experiment</button>
    </header>

    {#if error}<p class="error" role="alert">{error} <button class="sm" type="button" onclick={load}>Try again</button></p>{/if}
    {#if ui.experiment && !loading && !error}<p class="error" role="alert">Experiment {ui.experiment} does not exist.</p>{/if}

    <div class="table" aria-busy={loading}>
      <div class="grid" style="--cols: minmax(0,2fr) minmax(0,1.3fr) minmax(0,1fr) 110px 120px; --min: 720px">
        <div class="tr th"><span>Experiment</span><span>Flag</span><span>Environment</span><span>State</span><span>Started</span></div>
        {#each list as e (e.key)}
          <div class="tr">
            <div class="cell">
              <button class="link clip" type="button" onclick={() => open(e.key)}>{e.name}</button>
              <small class="mono">{e.key}</small>
            </div>
            <span class="mono clip">{e.flag}</span>
            <span class="clip">{envName(e.env)}</span>
            <div><span class="pill" class:warm={e.state === 'running'}>{stateLabel[e.state]}</span></div>
            <span class="dim">{date(e.started_at)}</span>
          </div>
        {:else}
          {#if loading}
            <div class="empty"><Spinner size={18} /><span class="sr">Loading</span></div>
          {:else if !error}
            <div class="empty"><b>No experiments yet</b>Add variants to a flag rule, then create an experiment to find out which one wins.</div>
          {/if}
        {/each}
      </div>
    </div>
  {/if}
</div>

<dialog bind:this={dialog} onclose={() => (confirming = null)} aria-labelledby="confirm-title">
  {#if current && confirming === 'stop'}
    <b id="confirm-title">Stop {current.key}?</b>
    <p>No more data is collected, and a stopped experiment cannot start again. The flag keeps serving its variants until you ship one or edit it.</p>
  {:else if current && confirming === 'ship'}
    <b id="confirm-title">Ship variant {letter(shipVariant)}?</b>
    <p>
      Rule {current.rule + 1} of {current.flag} in {envName(current.env)} will serve
      <span class="mono">{json(current.variants?.[shipVariant]?.value)}</span>. A protected environment creates a change
      request instead.
    </p>
  {/if}
  <div>
    <button class="secondary" type="button" onclick={() => (confirming = null)}>Cancel</button>
    <button class="primary" type="button" disabled={busy} aria-busy={busy} onclick={confirm}
      >{#if busy}<Spinner />{/if}{confirming === 'ship' ? 'Ship' : 'Stop experiment'}</button
    >
  </div>
</dialog>

<style>
  .back { margin: 0 0 8px -10px; }
  .actions { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; }
  .note { margin: 0; color: var(--muted); font-size: 12.5px; }
  .note code { font-family: var(--mono); color: var(--soft); }
  .sentence { margin: 0; color: var(--strong); font-size: 15px; }
  .metric { margin: 0; padding: 0; border: 0; min-width: 0; }
  .metric-end { display: flex; align-items: flex-end; justify-content: space-between; gap: 12px; }
  .fields label.radio { flex-direction: row; align-items: center; height: 42px; font-size: 13px; }
  .fields label.radio input { width: 16px; height: 16px; padding: 0; accent-color: var(--accent); }
  .fields input:disabled { opacity: .5; }
  dl { margin: 0; display: grid; grid-template-columns: repeat(auto-fit, minmax(200px, 1fr)); gap: 16px; }
  dt { margin-bottom: 4px; color: var(--faint); font-size: 10.5px; font-weight: 600; letter-spacing: .06em; text-transform: uppercase; }
  dd { margin: 0; display: flex; flex-direction: column; align-items: flex-start; gap: 3px; color: var(--soft); font-size: 13px; overflow-wrap: anywhere; }
  .status { white-space: nowrap; }
  .status.better { color: var(--on); }
  .status.worse, .status.bad_sample_ratio { color: var(--danger); }
  .scroll { overflow-x: auto; }
  table { width: 100%; border-collapse: collapse; text-align: left; font-size: 12.5px; }
  th { padding: 10px 9px; color: var(--faint); font-size: 10.5px; font-weight: 600; letter-spacing: .06em; text-transform: uppercase; white-space: nowrap; }
  tbody th { color: var(--soft); font-size: 12.5px; letter-spacing: 0; text-transform: none; }
  tbody th, td { border-top: 1px solid var(--line-soft); }
  td { padding: 10px 9px; color: var(--soft); white-space: nowrap; }
  .num { text-align: right; font-variant-numeric: tabular-nums; }
  figure { margin: 0; }
  figcaption { margin-bottom: 8px; color: var(--muted); font-size: 12px; }
  .chart { display: grid; grid-template-columns: 24px minmax(0, 1fr); column-gap: 8px; padding-right: 8px; }
  .chart svg { overflow: visible; }
  .arm { align-self: center; color: var(--soft); font-size: 12.5px; font-weight: 600; }
  .zero { stroke: var(--muted); stroke-width: 1; stroke-dasharray: 4 3; }
  .range { stroke: var(--accent); stroke-width: 2; }
  .point { fill: var(--accent); stroke: var(--surface); stroke-width: 2; }
  text { fill: var(--muted); font-size: 11px; font-variant-numeric: tabular-nums; }
  .ship { display: flex; align-items: flex-end; flex-wrap: wrap; gap: 12px; }
  .ship label { display: flex; flex-direction: column; gap: 7px; color: var(--label); font-size: 12px; min-width: 200px; max-width: 100%; }
</style>
