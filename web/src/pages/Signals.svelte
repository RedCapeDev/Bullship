<script lang="ts">
  import { onMount } from 'svelte'
  import Check from '@lucide/svelte/icons/check'
  import Copy from '@lucide/svelte/icons/copy'
  import Plus from '@lucide/svelte/icons/plus'
  import {
    actionSets,
    listServiceAccounts,
    signalEndpoints,
    type Action,
    type ActionRun,
    type ActionSet,
    type ActionSetCheck,
    type Condition,
    type ServiceAccount,
    type SignalEndpoint,
    type SignalRecord,
  } from '../api'
  import { db, errMsg, focus, go, notify } from '../store.svelte'
  import { keepsTextValue, olderSdkNote, versionAndRegexOperators } from '../operators'
  import RowDelete from '../RowDelete.svelte'
  import Spinner from '../Spinner.svelte'

  type FilterRow = { attr: string; op: string; value: string }
  type SetForm = Omit<ActionSet, 'filters' | 'last_fired_at' | 'problems'> & { filters: FilterRow[] }

  let endpoints = $state<SignalEndpoint[]>([])
  let sets = $state<ActionSet[]>([])
  let accounts = $state<ServiceAccount[]>([])
  let loading = $state(true)
  let error = $state('')

  let creating = $state(false)
  let endpointForm = $state({ key: '', name: '' })
  let endpointError = $state('')
  let secret = $state<{ key: string; token: string } | null>(null)
  let copied = $state(false)

  let form = $state<SetForm | null>(null)
  let editing = $state(false)
  let formError = $state('')
  let saving = $state(false)

  let payloadsOf = $state('')
  let payloads = $state<SignalRecord[] | null>(null)
  let runsOf = $state('')
  let runs = $state<ActionRun[] | null>(null)
  let checkingKey = $state('')
  let checking = $derived(sets.find((s) => s.key === checkingKey))
  let checkPayload = $state('')
  let checkResult = $state<ActionSetCheck | null>(null)
  let checkError = $state('')
  let checkBusy = $state(false)

  const url = (key: string) => `${location.origin}/api/signals/${key}`
  const target = (a: Action) => `${a.project}/${a.env}/${a.flag}`
  const when = (at: string) => new Date(at).toLocaleString()

  onMount(() => void load())

  async function load() {
    loading = true
    error = ''
    try {
      ;[endpoints, sets, accounts] = await Promise.all([signalEndpoints.list(), actionSets.list(), listServiceAccounts()])
      checkResult = null
    } catch (e) {
      error = errMsg(e)
    } finally {
      loading = false
    }
  }

  async function createEndpoint(ev: SubmitEvent) {
    ev.preventDefault()
    const key = endpointForm.key.trim()
    if (!key) return (endpointError = 'Key is required')
    if (endpoints.some((e) => e.key === key)) return (endpointError = 'An endpoint with this key already exists')
    endpointError = ''
    try {
      const res = await signalEndpoints.put(key, endpointForm.name.trim())
      if (res.token) secret = { key: res.key, token: res.token }
      copied = false
      creating = false
      endpointForm = { key: '', name: '' }
      await load()
    } catch (e) {
      endpointError = errMsg(e)
    }
  }

  let rotating = $state('')
  let rotateError = $state('')
  let rotateBusy = $state(false)
  let rotateDialog: HTMLDialogElement | undefined = $state()
  let keepOldSeconds = $state(0)

  $effect(() => {
    if (rotating) rotateDialog?.showModal()
    else rotateDialog?.close()
  })

  function askRotate(key: string) {
    rotateError = ''
    keepOldSeconds = 0
    rotating = key
  }

  async function rotate() {
    const key = rotating
    rotateBusy = true
    rotateError = ''
    try {
      const res = await signalEndpoints.rotate(key, keepOldSeconds)
      secret = { key, token: res.token }
      copied = false
      if (rotating === key) rotating = ''
      await load()
    } catch (e) {
      if (rotating === key) rotateError = errMsg(e)
      else notify(`${key}: ${errMsg(e)}`, 'err')
    } finally {
      rotateBusy = false
    }
  }

  async function copy() {
    try {
      await navigator.clipboard.writeText(secret?.token ?? '')
      copied = true
    } catch {
      notify('Copy failed. Select the token and copy it by hand.', 'err')
    }
  }

  async function remove(action: () => Promise<void>, done: string) {
    try {
      await action()
      notify(done, 'off')
    } catch (e) {
      notify(errMsg(e), 'err')
    }
    await load()
  }

  async function showPayloads(key: string) {
    payloadsOf = key
    payloads = null
    try {
      const next = await signalEndpoints.signals(key)
      if (payloadsOf === key) payloads = next
    } catch (e) {
      notify(errMsg(e), 'err')
      payloadsOf = ''
    }
  }

  async function showRuns(key: string) {
    runsOf = key
    runs = null
    try {
      const next = await actionSets.runs(key)
      if (runsOf === key) runs = next
    } catch (e) {
      notify(errMsg(e), 'err')
      runsOf = ''
    }
  }

  async function openCheck(set: ActionSet) {
    checkingKey = set.key
    checkResult = null
    checkError = ''
    checkPayload = ''
    checkBusy = true
    try {
      const [latest] = await signalEndpoints.signals(set.endpoint)
      if (checkingKey === set.key) checkPayload = JSON.stringify(latest?.payload ?? { status: 'firing' }, null, 2)
    } catch (e) {
      if (checkingKey === set.key) checkError = errMsg(e)
    } finally {
      if (checkingKey === set.key) checkBusy = false
    }
  }

  async function runCheck(ev: SubmitEvent) {
    ev.preventDefault()
    const key = checkingKey
    checkResult = null
    checkError = ''
    let payload: unknown
    try {
      payload = JSON.parse(checkPayload)
    } catch {
      payload = null
    }
    if (typeof payload !== 'object' || payload === null || Array.isArray(payload)) {
      checkError = 'The payload must be a JSON object'
      return
    }
    checkBusy = true
    try {
      const result = await actionSets.check(key, payload)
      if (checkingKey === key) checkResult = result
    } catch (e) {
      if (checkingKey === key) checkError = errMsg(e)
    } finally {
      if (checkingKey === key) checkBusy = false
    }
  }

  function parse(text: string): unknown {
    try {
      return JSON.parse(text)
    } catch {
      return text
    }
  }

  function show(value: unknown): string {
    return typeof value === 'string' && parse(value) === value ? value : JSON.stringify(value)
  }

  function toText({ op, value }: Condition): string {
    if (keepsTextValue(op)) return String(value)
    if (op === 'in' && Array.isArray(value)) {
      const simple = value.every((v) => typeof v !== 'object' && !show(v).includes(','))
      return simple ? value.map(show).join(', ') : JSON.stringify(value)
    }
    return show(value)
  }

  function toValue({ op, value }: FilterRow): unknown {
    if (keepsTextValue(op)) return value
    if (op !== 'in') return parse(value)
    const whole = parse(value)
    if (Array.isArray(whole)) return whole
    return value
      .split(',')
      .map((v) => v.trim())
      .filter(Boolean)
      .map(parse)
  }

  function newAction(): Action {
    const project = db.projects[0]?.key ?? 'default'
    return { type: 'disable_flag', project, env: db.envs[0]?.key ?? '', flag: db.flags.find((f) => f.project === project)?.key ?? '' }
  }

  function newSet() {
    editing = false
    formError = ''
    form = {
      key: '',
      name: '',
      endpoint: endpoints[0]?.key ?? '',
      filters: [{ attr: 'status', op: 'eq', value: 'firing' }],
      actions: [newAction()],
      service_account_id: accounts[0]?.id ?? 0,
      cooldown_seconds: 60,
      enabled: true,
    }
  }

  function editSet(set: ActionSet) {
    editing = true
    formError = ''
    form = {
      key: set.key,
      name: set.name,
      endpoint: set.endpoint,
      filters: set.filters.map((f) => ({ attr: f.attr, op: f.op, value: toText(f) })),
      actions: set.actions.map((a) => ({ ...a })),
      service_account_id: set.service_account_id,
      cooldown_seconds: set.cooldown_seconds,
      enabled: set.enabled,
    }
  }

  async function saveSet(ev: SubmitEvent) {
    ev.preventDefault()
    if (!form) return
    const key = form.key.trim()
    if (!key) return (formError = 'Key is required')
    if (!editing && sets.some((s) => s.key === key)) return (formError = 'An action set with this key already exists')
    if (form.filters.some((f) => !f.attr.trim())) return (formError = 'Every filter needs an attribute')
    formError = ''
    saving = true
    try {
      await actionSets.put({
        ...form,
        key,
        cooldown_seconds: Number(form.cooldown_seconds) || 0,
        filters: form.filters.map((f) => ({ attr: f.attr.trim(), op: f.op, value: toValue(f) })),
      })
      notify(`${key} action set saved`)
      form = null
      await load()
    } catch (e) {
      formError = errMsg(e)
    } finally {
      saving = false
    }
  }
</script>

<div class="page">
  <header class="head">
    <div>
      <h1>Signals</h1>
      <p>Let alerts and other systems switch flags on or off</p>
    </div>
    <button class="secondary" type="button" onclick={load} disabled={loading} aria-busy={loading}>
      {#if loading}<Spinner />{/if}Refresh
    </button>
  </header>

  {#if error}<p class="error" role="alert">{error}</p>{/if}

  {#if secret}
    <div class="secret">
      <p><b>New token for {secret.key}</b><small>Copy it now. It won't be shown again. Send it as a bearer token to {url(secret.key)}</small></p>
      <div>
        <code>{secret.token}</code>
        <button class="primary" type="button" onclick={copy}>{#if copied}<Check size={15} />{:else}<Copy size={15} />{/if}{copied ? 'Copied' : 'Copy'}</button>
        <button class="secondary" type="button" onclick={() => (secret = null)}>Done</button>
      </div>
    </div>
  {/if}

  <div class="panel-head">
    <h2 class="title">Endpoints</h2>
    <button class="primary new" type="button" onclick={() => { creating = !creating; endpointError = '' }}><Plus size={16} />New endpoint</button>
  </div>

  {#if creating}
    <form class="panel" onsubmit={createEndpoint}>
      <div class="fields">
        <label>Key<input class="mono" placeholder="alertmanager" {@attach focus} bind:value={endpointForm.key} /></label>
        <label>Name<input placeholder="Alertmanager" bind:value={endpointForm.name} /></label>
      </div>
      <div class="panel-foot">
        <span class="error" role="alert">{endpointError}</span>
        <div>
          <button class="secondary" type="button" onclick={() => (creating = false)}>Cancel</button>
          <button class="primary" type="submit">Create endpoint</button>
        </div>
      </div>
    </form>
  {/if}

  <div class="table" aria-busy={loading}>
    <div class="grid" style="--cols: minmax(0,1.4fr) minmax(0,1.6fr) 170px 330px; --min: 840px">
      <div class="tr th"><span>Endpoint</span><span>URL</span><span>Created</span><span></span></div>
      {#each endpoints as e (e.key)}
        <div class="tr">
          <div class="cell"><b class="mono">{e.key}</b><small>{e.name}</small>{#if e.old_token_until}<small>Old token works until {when(e.old_token_until)}</small>{/if}</div>
          <span class="mono clip">{url(e.key)}</span>
          <span class="dim">{when(e.created_at)}</span>
          <div class="row-end">
            <button class="sm" type="button" onclick={() => showPayloads(e.key)}>Recent payloads</button>
            <button class="sm" type="button" aria-label="Rotate token of {e.key}" disabled={!!secret} title={secret ? 'Copy the new token above first, then choose Done' : undefined} onclick={() => askRotate(e.key)}>Rotate</button>
            <RowDelete onconfirm={() => remove(() => signalEndpoints.del(e.key), `${e.key} deleted`)} />
          </div>
        </div>
      {:else}
        {#if !loading}<div class="empty"><b>No endpoints yet</b>Create one to receive signals.</div>{/if}
      {/each}
    </div>
  </div>

  {#if payloadsOf}
    <section class="panel">
      <div class="panel-head">
        <b>Payloads of {payloadsOf}</b>
        <div>
          <button class="sm" type="button" onclick={() => showPayloads(payloadsOf)}>Reload</button>
          <button class="sm" type="button" onclick={() => (payloadsOf = '')}>Close</button>
        </div>
      </div>
      {#if !payloads}
        <Spinner />
      {:else}
        {#each payloads as p (p.id)}
          <details>
            <summary><span class="mono">#{p.id}</span> {when(p.received_at)}</summary>
            <pre class="mono">{JSON.stringify(p.payload, null, 2)}</pre>
          </details>
        {:else}
          <p class="dim">Nothing received yet.</p>
        {/each}
      {/if}
    </section>
  {/if}

  <div class="panel-head">
    <h2 class="title">Action sets</h2>
    <button class="primary new" type="button" onclick={newSet} disabled={!endpoints.length}><Plus size={16} />New action set</button>
  </div>

  {#if form}
    <form class="panel" onsubmit={saveSet}>
      <div class="panel-head">
        <b>{editing ? `Edit ${form.key}` : 'New action set'}</b>
        <small>Actions run in order and skip change requests</small>
      </div>
      <div class="fields">
        <label>Key<input class="mono" placeholder="kill-checkout" disabled={editing} bind:value={form.key} /></label>
        <label>Name<input placeholder="Kill checkout" bind:value={form.name} /></label>
        <label>Endpoint
          <select bind:value={form.endpoint}>
            {#each endpoints as e (e.key)}<option value={e.key}>{e.key}</option>{/each}
          </select>
        </label>
        <label>Service account
          <select bind:value={form.service_account_id}>
            {#each accounts as s (s.id)}<option value={s.id}>{s.name} ({s.root_role})</option>{/each}
          </select>
        </label>
        <label>Cooldown in seconds<input type="number" min="0" bind:value={form.cooldown_seconds} /></label>
        <label class="check"><input type="checkbox" bind:checked={form.enabled} />Enabled</label>
      </div>
      {#if !accounts.length}
        <p class="dim">No service accounts yet. <button class="link" type="button" onclick={() => go('service-accounts')}>Create a service account</button></p>
      {/if}

      <div class="panel-head"><b>Filters</b><small>All must match. A value is read as JSON when it parses, otherwise as text. Version and regex operators always take text. {olderSdkNote}</small></div>
      {#each form.filters as f, i}
        <div class="fields">
          <label>Attribute<input class="mono" placeholder="commonLabels.severity" bind:value={f.attr} /></label>
          <label>Operator
            <select bind:value={f.op}>
              <option value="eq">eq</option><option value="neq">neq</option><option value="in">in</option>
              <option value="contains">contains</option><option value="gt">gt</option><option value="lt">lt</option>
              {#each versionAndRegexOperators as o (o.op)}<option value={o.op}>{o.label}</option>{/each}
            </select>
          </label>
          <label>Value<input placeholder={f.op === 'in' ? 'critical, warning' : 'critical'} bind:value={f.value} /></label>
          <button class="secondary end" type="button" onclick={() => form && (form.filters = form.filters.filter((_, n) => n !== i))}>Remove</button>
        </div>
      {/each}
      <div><button class="secondary" type="button" onclick={() => form?.filters.push({ attr: '', op: 'eq', value: '' })}>Add filter</button></div>

      <div class="panel-head"><b>Actions</b></div>
      {#each form.actions as a, i}
        <div class="fields">
          <label>Type
            <select bind:value={a.type}>
              <option value="disable_flag">Disable flag</option><option value="enable_flag">Enable flag</option>
            </select>
          </label>
          <label>Project
            <select bind:value={a.project} onchange={() => (a.flag = db.flags.find((f) => f.project === a.project)?.key ?? '')}>
              {#each db.projects as p (p.key)}<option value={p.key}>{p.name || p.key}</option>{/each}
            </select>
          </label>
          <label>Environment
            <select bind:value={a.env}>
              {#each db.envs as e (e.key)}<option value={e.key}>{e.name || e.key}</option>{/each}
            </select>
          </label>
          <label>Flag
            <select bind:value={a.flag}>
              {#each db.flags.filter((f) => f.project === a.project) as f (f.key)}<option value={f.key}>{f.key}</option>{/each}
            </select>
          </label>
          <button class="secondary end" type="button" onclick={() => form && (form.actions = form.actions.filter((_, n) => n !== i))}>Remove</button>
        </div>
      {/each}
      <div><button class="secondary" type="button" onclick={() => form?.actions.push(newAction())}>Add action</button></div>

      <div class="panel-foot">
        <span class="error" role="alert">{formError}</span>
        <div>
          <button class="secondary" type="button" onclick={() => (form = null)}>Cancel</button>
          <button class="primary" type="submit" disabled={saving} aria-busy={saving}>{#if saving}<Spinner />{/if}Save</button>
        </div>
      </div>
    </form>
  {/if}

  <div class="table" aria-busy={loading}>
    <div class="grid" style="--cols: minmax(0,1.5fr) minmax(0,1fr) 90px 90px 170px 290px; --min: 970px">
      <div class="tr th"><span>Action set</span><span>Endpoint</span><span>State</span><span>Cooldown</span><span>Last fired</span><span></span></div>
      {#each sets as s (s.key)}
        <div class="tr">
          <div class="cell">
            <b class="mono">{s.key}</b><small>{s.name}</small>
            {#each s.problems as p}<small class="problem">{target(p.action)}: {p.error}</small>{/each}
          </div>
          <span class="mono clip">{s.endpoint}</span>
          <div><span class="pill" class:failed={s.enabled && s.problems.length > 0}>{!s.enabled ? 'Disabled' : s.problems.length ? 'Broken' : 'Enabled'}</span></div>
          <span class="dim">{s.cooldown_seconds}s</span>
          <span class="dim">{s.last_fired_at ? when(s.last_fired_at) : 'Never'}</span>
          <div class="row-end">
            <button class="sm" type="button" aria-label="Check {s.key}" onclick={() => openCheck(s)}>Check</button>
            <button class="sm" type="button" onclick={() => showRuns(s.key)}>Runs</button>
            <button class="sm" type="button" onclick={() => editSet(s)}>Edit</button>
            <RowDelete onconfirm={() => remove(() => actionSets.del(s.key), `${s.key} deleted`)} />
          </div>
        </div>
      {:else}
        {#if !loading}<div class="empty"><b>No action sets yet</b>Create an endpoint first, then add an action set.</div>{/if}
      {/each}
    </div>
  </div>

  {#if checking}
    <form class="panel" aria-label="Check {checking.key}" onsubmit={runCheck}>
      <div class="panel-head"><b>Check {checking.key}</b><small>Nothing runs and no flag changes</small></div>
      <label class="payload">Payload<textarea class="mono" rows="8" required readonly={checkBusy} bind:value={checkPayload} oninput={() => (checkResult = null)}></textarea></label>
      {#if checkResult}
        {@const { matches, filters, problems } = checkResult}
        <div role="status">
          <p><b>{matches ? 'This payload matches.' : 'This payload does not match, so the set would not run.'}</b></p>
          <ul>
            {#each filters as f}<li class:problem={!f.matches}><span class="mono">{f.attr} {f.op} {JSON.stringify(f.value)}</span>: {f.matches ? 'matches' : 'does not match'}</li>{/each}
            {#each problems as p}<li class="problem"><span class="mono">{target(p.action)}</span>: {p.error}</li>{/each}
          </ul>
          {#if !problems.length}<p>The service account may write every flag in the actions.</p>{/if}
          {#if !checking.enabled}<p>The set is disabled and does not run.</p>{/if}
        </div>
      {/if}
      <div class="panel-foot">
        <span class="error" role="alert">{checkError}</span>
        <div>
          <button class="secondary" type="button" onclick={() => (checkingKey = '')}>Close</button>
          <button class="primary" type="submit" disabled={checkBusy} aria-busy={checkBusy}>{#if checkBusy}<Spinner />{/if}Check payload</button>
        </div>
      </div>
    </form>
  {/if}

  {#if runsOf}
    <section class="panel">
      <div class="panel-head">
        <b>Runs of {runsOf}</b>
        <div>
          <button class="sm" type="button" onclick={() => showRuns(runsOf)}>Reload</button>
          <button class="sm" type="button" onclick={() => (runsOf = '')}>Close</button>
        </div>
      </div>
      {#if !runs}
        <Spinner />
      {:else if runs.length}
        <div class="scroll">
          <table>
            <thead><tr><th scope="col">Time</th><th scope="col">Status</th><th scope="col">Signal</th><th scope="col">Actions</th></tr></thead>
            <tbody>
              {#each runs as run (run.id)}
                <tr>
                  <td>{when(run.at)}</td>
                  <td><span class="pill" class:failed={run.status === 'failed'}>{run.status}</span></td>
                  <td class="mono">#{run.signal_id}</td>
                  <td>
                    {#each run.results as r}
                      <div>
                        {r.action.type === 'enable_flag' ? 'Enable' : 'Disable'} <span class="mono">{r.action.project}/{r.action.env}/{r.action.flag}</span>:
                        {#if r.error}<span class="error">{r.error}</span>{:else}{r.changed ? 'changed' : 'no change'}{/if}
                      </div>
                    {/each}
                  </td>
                </tr>
              {/each}
            </tbody>
          </table>
        </div>
      {:else}
        <p class="dim">This set has not fired yet.</p>
      {/if}
    </section>
  {/if}
</div>

<dialog bind:this={rotateDialog} aria-labelledby="rotate-title" oncancel={(e) => rotateBusy && e.preventDefault()} onclose={() => (rotating = '')}>
  {#if rotating}
    <b id="rotate-title">Rotate the token of {rotating}?</b>
    <p>You get a new token. Put it in every system that sends signals to this endpoint.</p>
    {#if endpoints.find((e) => e.key === rotating)?.old_token_until}
      <p>The last rotation kept an older token. That one stops now in any case. "Old token" below is the one from the last rotation.</p>
    {/if}
    <label class="overlap">Old token
      <select bind:value={keepOldSeconds}>
        <option value={0}>Stop it now</option>
        <option value={86400}>Keep it for 24 hours</option>
      </select>
    </label>
    <p class="error" role="alert">{rotateError}</p>
    <div>
      <button class="secondary" type="button" disabled={rotateBusy} onclick={() => (rotating = '')}>Cancel</button>
      <button class="primary" type="button" disabled={rotateBusy} aria-busy={rotateBusy} onclick={rotate}>{#if rotateBusy}<Spinner />{/if}Rotate token</button>
    </div>
  {/if}
</dialog>

<style>
  .problem, .cell .problem { color: var(--danger-text-soft); overflow-wrap: anywhere; white-space: normal; }
  .payload textarea { padding: 12px; border: 1px solid var(--input-line); border-radius: var(--r-field); background: var(--field); color: var(--text); font-size: 12px; resize: vertical; }
  .payload { display: grid; gap: 6px; color: var(--label); font-size: 12px; }
  .overlap { display: grid; gap: 6px; margin-bottom: 16px; }
  .fields .check { flex-direction: row; align-items: center; align-self: end; height: 42px; }
  .fields .check input { height: auto; }
  .end { align-self: end; }
  .scroll { overflow-x: auto; }
  summary { cursor: pointer; font-size: 12.5px; color: var(--soft); }
  pre { max-height: 320px; overflow: auto; font-size: 12px; color: var(--soft); }
  table { width: 100%; border-collapse: collapse; text-align: left; font-size: 12.5px; }
  th { padding: 10px 9px; color: var(--faint); font-size: 10.5px; font-weight: 600; letter-spacing: .06em; text-transform: uppercase; }
  td { padding: 10px 9px; color: var(--soft); border-top: 1px solid var(--line-soft); vertical-align: top; overflow-wrap: anywhere; }
  .pill.failed { background: var(--danger-wash-strong); color: var(--danger-text-soft); }
</style>
