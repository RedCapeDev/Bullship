<script lang="ts">
  import { onMount } from 'svelte'
  import Check from '@lucide/svelte/icons/check'
  import Copy from '@lucide/svelte/icons/copy'
  import Plus from '@lucide/svelte/icons/plus'
  import { webhooks, type Webhook, type WebhookInput } from '../api'
  import { db, errMsg, focus, notify } from '../store.svelte'
  import RowDelete from '../RowDelete.svelte'
  import Spinner from '../Spinner.svelte'

  type Form = Omit<WebhookInput, 'url'> & { key: string; url: string; host: string }

  let hooks = $state.raw<Webhook[]>([])
  let eventTypes = $state.raw<string[]>([])
  let loading = $state(true)
  let error = $state('')
  let form = $state<Form | null>(null)
  let formError = $state('')
  let saving = $state(false)
  let testing = $state('')
  let secret = $state<{ key: string; value: string } | null>(null)
  let copied = $state(false)

  const when = (at: string) => new Date(at).toLocaleString()
  const status = (h: Webhook) => {
    if (!h.enabled) return h.failing_since ? 'Disabled after failures' : 'Disabled'
    return h.failing_since ? 'Failing' : 'Enabled'
  }

  onMount(() => void load())

  async function load() {
    loading = true
    error = ''
    try {
      ;[hooks, eventTypes] = await Promise.all([webhooks.list(), webhooks.events()])
    } catch (e) {
      error = errMsg(e)
    } finally {
      loading = false
    }
  }

  function open(h?: Webhook) {
    formError = ''
    form = {
      key: h?.key ?? '',
      url: '',
      host: h?.host ?? '',
      format: h?.format ?? 'json',
      events: [...(h?.events ?? [])],
      projects: [...(h?.projects ?? [])],
      enabled: h?.enabled ?? true,
    }
  }

  async function save(ev: SubmitEvent) {
    ev.preventDefault()
    if (!form) return
    const { key: typed, host, url, ...rest } = form
    const key = typed.trim()
    if (!key) return (formError = 'Key is required')
    if (!host && hooks.some((h) => h.key === key)) return (formError = 'A webhook with this key already exists')
    if (!host && !url.trim()) return (formError = 'URL is required')
    formError = ''
    saving = true
    try {
      const res = await webhooks.put(key, { ...rest, url: url.trim() || undefined })
      if (res.secret) {
        secret = { key, value: res.secret }
        copied = false
      }
      notify(`${key} webhook saved`)
      form = null
      await load()
    } catch (e) {
      formError = errMsg(e)
    } finally {
      saving = false
    }
  }

  let rotating = $state('')
  let rotateError = $state('')
  let rotateBusy = $state(false)
  let rotateDialog: HTMLDialogElement | undefined = $state()

  $effect(() => {
    if (rotating) rotateDialog?.showModal()
    else rotateDialog?.close()
  })

  function askRotate(key: string) {
    rotateError = ''
    rotating = key
  }

  async function rotate() {
    const key = rotating
    rotateBusy = true
    rotateError = ''
    try {
      const res = await webhooks.rotate(key)
      secret = { key, value: res.secret }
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
      await navigator.clipboard.writeText(secret?.value ?? '')
      copied = true
    } catch {
      notify('Copy failed. Select the secret and copy it by hand.', 'err')
    }
  }

  async function test(key: string) {
    testing = key
    try {
      const res = await webhooks.test(key)
      notify(res.ok ? `${key}: test event delivered` : `${key}: ${res.error}`, res.ok ? 'on' : 'err')
    } catch (e) {
      notify(errMsg(e), 'err')
    } finally {
      testing = ''
    }
  }

  async function remove(key: string) {
    try {
      await webhooks.del(key)
      notify(`${key} deleted`, 'off')
      if (secret?.key === key) secret = null
    } catch (e) {
      notify(errMsg(e), 'err')
    }
    await load()
  }
</script>

<div class="page">
  <header class="head">
    <div>
      <h1>Webhooks</h1>
      <p>Send changes from the audit log to other systems</p>
    </div>
    <div class="actions">
      <button class="secondary" type="button" onclick={load} disabled={loading} aria-busy={loading}>
        {#if loading}<Spinner />{/if}Refresh
      </button>
      <button class="primary new" type="button" onclick={() => open()}><Plus size={16} />New webhook</button>
    </div>
  </header>

  {#if error}<p class="error" role="alert">{error}</p>{/if}

  {#if secret}
    <div class="secret">
      <p><b>Signing secret for {secret.key}</b><small>Copy it now. It won't be shown again.</small></p>
      <div>
        <code>{secret.value}</code>
        <button class="primary" type="button" onclick={copy}>{#if copied}<Check size={15} />{:else}<Copy size={15} />{/if}{copied ? 'Copied' : 'Copy'}</button>
        <button class="secondary" type="button" onclick={() => (secret = null)}>Done</button>
      </div>
    </div>
  {/if}

  {#if form}
    <form class="panel" onsubmit={save}>
      <div class="panel-head">
        <b>{form.host ? `Edit ${form.key}` : 'New webhook'}</b>
        <small>The URL is stored as a secret and only its host is shown</small>
      </div>
      <div class="fields">
        <label>Key<input class="mono" placeholder="team-slack" disabled={!!form.host} {@attach focus} bind:value={form.key} /></label>
        <label>URL<input class="mono" autocomplete="off" placeholder={form.host ? `Keep the stored URL (${form.host})` : 'https://hooks.example.com/…'} bind:value={form.url} /></label>
        <label>Format
          <select bind:value={form.format}>
            <option value="json">json</option><option value="slack">slack</option>
          </select>
        </label>
        <label class="check"><input type="checkbox" bind:checked={form.enabled} />Enabled</label>
      </div>
      <fieldset>
        <legend>Projects <small>{form.projects.length ? `${form.projects.length} selected` : 'all'}</small></legend>
        <div class="choices">
          {#each db.projects as p (p.key)}
            <label><input type="checkbox" value={p.key} bind:group={form.projects} />{p.name || p.key}</label>
          {/each}
        </div>
        <small class="dim">With a project chosen, events that belong to no project are not sent.</small>
      </fieldset>
      <fieldset>
        <legend>Event types <small>{form.events.length ? `${form.events.length} selected` : 'all'}</small></legend>
        <div class="choices mono">
          {#each eventTypes as t (t)}
            <label><input type="checkbox" value={t} bind:group={form.events} />{t}</label>
          {/each}
        </div>
      </fieldset>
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
    <div class="grid" style="--cols: minmax(0,1.3fr) 130px 160px minmax(0,1.4fr) 290px; --min: 950px">
      <div class="tr th"><span>Webhook</span><span>State</span><span>Last delivery</span><span>Last error</span><span></span></div>
      {#each hooks as h (h.key)}
        <div class="tr">
          <div class="cell"><b class="mono">{h.key}</b><small class="clip">{h.host} · {h.format}</small></div>
          <div><span class="pill" class:failed={status(h) !== 'Enabled' && !!h.failing_since}>{status(h)}</span></div>
          <span class="dim">{h.last_delivery_at ? when(h.last_delivery_at) : 'Never'}</span>
          <div class="cell">
            <span>{h.last_error || 'None'}</span>
            {#if h.enabled && h.next_attempt_at}<small>Next attempt {when(h.next_attempt_at)}</small>{/if}
            {#if h.skipped}<small>{h.skipped} events skipped</small>{/if}
          </div>
          <div class="row-end">
            <button class="sm" type="button" disabled={testing === h.key} aria-busy={testing === h.key} onclick={() => test(h.key)}
              >{#if testing === h.key}<Spinner size={12} />{/if}Test</button
            >
            <button class="sm" type="button" onclick={() => open(h)}>Edit</button>
            <button class="sm" type="button" aria-label="Rotate secret of {h.key}" disabled={!!secret} title={secret ? 'Copy the new secret above first, then choose Done' : undefined} onclick={() => askRotate(h.key)}>Rotate</button>
            <RowDelete onconfirm={() => remove(h.key)} />
          </div>
        </div>
      {:else}
        {#if !loading}<div class="empty"><b>No webhooks yet</b>Create one to send changes to another system.</div>{/if}
      {/each}
    </div>
  </div>
</div>

<dialog bind:this={rotateDialog} aria-labelledby="rotate-title" oncancel={(e) => rotateBusy && e.preventDefault()} onclose={() => (rotating = '')}>
  {#if rotating}
    <b id="rotate-title">Rotate the signing secret of {rotating}?</b>
    <p>The old secret stops working at once. A receiver that checks signatures refuses deliveries until it has the new secret. Bullship tries them again.</p>
    <p class="error" role="alert">{rotateError}</p>
    <div>
      <button class="secondary" type="button" disabled={rotateBusy} onclick={() => (rotating = '')}>Cancel</button>
      <button class="primary" type="button" disabled={rotateBusy} aria-busy={rotateBusy} onclick={rotate}>{#if rotateBusy}<Spinner />{/if}Rotate secret</button>
    </div>
  {/if}
</dialog>

<style>
  .actions { display: flex; gap: 8px; }
  .fields .check { flex-direction: row; align-items: center; align-self: end; height: 42px; }
  .fields .check input { height: auto; }
  fieldset { border: 0; padding: 0; margin: 0; min-width: 0; }
  legend { font-size: 12.5px; font-weight: 600; margin-bottom: 8px; }
  legend small { font-weight: 400; color: var(--faint); }
  .choices { display: grid; grid-template-columns: repeat(auto-fill, minmax(210px, 1fr)); gap: 6px 12px; max-height: 190px; overflow: auto; font-size: 12.5px; color: var(--soft); }
  .choices label { display: flex; flex-direction: row; align-items: center; gap: 7px; }
  .choices input { width: auto; height: auto; }
  .tr .cell span { overflow-wrap: anywhere; }
  .pill.failed { background: var(--danger-wash-strong); color: var(--danger-text-soft); }
</style>
