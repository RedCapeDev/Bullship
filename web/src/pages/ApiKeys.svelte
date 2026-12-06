<script lang="ts">
  import Check from '@lucide/svelte/icons/check'
  import Copy from '@lucide/svelte/icons/copy'
  import Plus from '@lucide/svelte/icons/plus'
  import { createKey, revokeKey, type KeyType } from '../api'
  import { db, errMsg, notify, PROD, refresh, run, focus } from '../store.svelte'
  import RowDelete from '../RowDelete.svelte'
  import Skeleton from '../Skeleton.svelte'
  import Spinner from '../Spinner.svelte'
  import { flip } from 'svelte/animate'
  import { DUR, fadeIn, fadeOut, ms, pop } from '../motion'

  let creating = $state(false)
  let form = $state({ name: '', type: 'server' as KeyType, env: PROD, projects: '*' })
  let formError = $state('')
  let saving = $state(false)
  let secret = $state<{ name: string; token: string } | null>(null)
  let copied = $state(false)

  const envName = (key: string) => db.envs.find((e) => e.key === key)?.name || key

  function toggleCreate() {
    creating = !creating
    const env = db.envs.some((e) => e.key === PROD) ? PROD : (db.envs[0]?.key ?? '')
    form = { name: '', type: 'server', env, projects: '*' }
    formError = ''
  }

  async function create(ev: SubmitEvent) {
    ev.preventDefault()
    const name = form.name.trim()
    if (!name) return (formError = 'Name is required')
    const projects = form.projects
      .split(',')
      .map((p) => p.trim())
      .filter(Boolean)
    saving = true
    try {
      const res = await createKey({
        name,
        type: form.type,
        env: form.type === 'admin' ? undefined : form.env,
        projects: projects.length ? projects : ['*'],
      })
      secret = { name, token: res.token }
      copied = false
      creating = false
    } catch (e) {
      notify(errMsg(e), 'err')
    }
    await refresh()
    saving = false
  }

  async function copy() {
    try {
      await navigator.clipboard.writeText(secret?.token ?? '')
      copied = true
    } catch {
      notify('Copy failed. Select the key and copy it by hand.', 'err')
    }
  }

  function date(d: string) {
    return new Date(d).toLocaleDateString(undefined, { month: 'short', day: 'numeric' })
  }

  function ago(d: string | null) {
    if (!d) return 'Never'
    const m = Math.round((Date.now() - new Date(d).getTime()) / 60000)
    if (m < 1) return 'Just now'
    if (m < 60) return `${m}m ago`
    if (m < 1440) return `${Math.round(m / 60)}h ago`
    if (m < 2880) return 'Yesterday'
    return date(d)
  }
</script>

<div class="page">
  <header class="head">
    <div>
      <h1>API keys</h1>
      <p>{db.keys.length} active keys. SDKs use these to read flags</p>
    </div>
    <button class="primary new" type="button" onclick={toggleCreate}><Plus size={16} strokeWidth={2.2} />New API key</button>
  </header>

  {#if secret}
    <div class="secret" in:pop out:fadeOut>
      <p><b>Key for {secret.name} created</b><small>Copy it now. It won't be shown again.</small></p>
      <div>
        <code>{secret.token}</code>
        <button class="primary" type="button" onclick={copy}>{#if copied}<Check size={15} />{:else}<Copy size={15} />{/if}{copied ? 'Copied' : 'Copy'}</button>
        <button class="secondary" type="button" onclick={() => (secret = null)}>Done</button>
      </div>
    </div>
  {/if}

  {#if creating}
    <form class="panel" onsubmit={create} in:pop out:fadeOut>
      <div class="panel-head"><b>New API key</b><small>Server and client keys read flags for one environment</small></div>
      <div class="fields">
        <label>Name <input placeholder="checkout-service" {@attach focus} bind:value={form.name} /></label>
        <label
          >Type
          <select bind:value={form.type}>
            <option value="server">Server</option>
            <option value="client">Client</option>
            <option value="admin">Admin</option>
          </select></label
        >
        <label
          >Environment
          <select bind:value={form.env} disabled={form.type === 'admin'}>
            {#each db.envs as e (e.key)}<option value={e.key}>{e.name || e.key}</option>{/each}
          </select></label
        >
        <label>Projects <input class="mono" placeholder="* or web, checkout" bind:value={form.projects} /></label>
      </div>
      <div class="panel-foot">
        <span class="error" role="alert">{formError}</span>
        <div>
          <button class="secondary" type="button" onclick={toggleCreate}>Cancel</button>
          <button class="primary" type="submit" disabled={saving} aria-busy={saving}>{#if saving}<Spinner />{/if}Create key</button>
        </div>
      </div>
    </form>
  {/if}

  <div class="table" aria-busy={!db.loaded}>
    <div class="grid" style="--cols: minmax(0,1.6fr) minmax(0,1.4fr) 130px 110px 120px; --min: 720px">
      <div class="tr th"><span>Name</span><span>Key</span><span>Environment</span><span>Last used</span><span></span></div>
      {#if !db.loaded}
        <Skeleton rows={3} cols={4} />
      {:else}
      {#each db.keys as k (k.id)}
        <div class="tr" in:fadeIn out:fadeOut animate:flip={{ duration: ms(DUR.base) }}>
          <div class="cell">
            <b>{k.name}</b><small>{k.type}, {k.static ? 'Static, from BULLSHIP_KEYS' : `Created ${date(k.created_at)}`}</small>
          </div>
          <span class="mono clip masked">{k.prefix}••••••••</span>
          <div><span class="pill">{k.type === 'admin' ? 'All' : envName(k.env)}</span></div>
          <span class="dim">{ago(k.last_used_at)}</span>
          <RowDelete
            label="Revoke"
            locked={k.static ? 'From BULLSHIP_KEYS. Remove it there and restart the server to revoke it.' : ''}
            onconfirm={() => run(() => revokeKey(k.id), `${k.name} revoked`, 'off')}
          />
        </div>
      {:else}
        <div class="empty"><b>No API keys yet</b>Create one to connect an SDK.</div>
      {/each}
      {/if}
    </div>
  </div>
</div>
