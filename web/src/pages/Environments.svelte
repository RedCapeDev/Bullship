<script lang="ts">
  import { deleteEnv, putEnv, type Env } from '../api'
  import { db, pct, PROD, run, slug, focus } from '../store.svelte'
  import RowDelete from '../RowDelete.svelte'

  let creating = $state(false)
  let form = $state({ name: '', key: '' })
  let formError = $state('')

  function toggleCreate() {
    creating = !creating
    form = { name: '', key: '' }
    formError = ''
  }

  async function create(ev: SubmitEvent) {
    ev.preventDefault()
    const name = form.name.trim()
    const key = (form.key || slug(name)).replace(/-+$/, '')
    if (!name) return (formError = 'Name is required')
    // PUT is an upsert: without this check it would rename the existing environment.
    if (db.envs.some((e) => e.key === key)) return (formError = `"${key}" already exists`)
    creating = false
    await run(() => putEnv(key, name), `Environment ${name} created`)
  }

  function locked(e: Env) {
    if (e.key === PROD) return 'Protected environments cannot be deleted'
    if (db.envs.length === 1) return 'The last environment cannot be deleted'
    if (db.keys.some((k) => k.env === e.key)) return 'Revoke its API keys first'
    return ''
  }
</script>

<div class="page">
  <header class="head">
    <div>
      <h1>Environments</h1>
      <p>{db.envs.length} environments · every flag has its own state in each</p>
    </div>
    <button class="primary new" type="button" onclick={toggleCreate}>New environment</button>
  </header>

  {#if creating}
    <form class="panel" onsubmit={create}>
      <div class="panel-head"><b>New environment</b><small>Every existing flag starts off here</small></div>
      <div class="fields">
        <label>Name <input placeholder="QA" {@attach focus} bind:value={form.name} /></label>
        <label
          >Key
          <input
            class="mono"
            placeholder={slug(form.name) || 'qa'}
            value={form.key}
            oninput={(e) => (e.currentTarget.value = form.key = slug(e.currentTarget.value))}
          /></label
        >
      </div>
      <div class="panel-foot">
        <span class="error" role="alert">{formError}</span>
        <div>
          <button class="secondary" type="button" onclick={toggleCreate}>Cancel</button>
          <button class="primary" type="submit">Create environment</button>
        </div>
      </div>
    </form>
  {/if}

  <div class="table">
    <div class="grid" style="--cols: minmax(0,2fr) 160px 120px 120px">
      <div class="tr th"><span>Environment</span><span>Flags on</span><span>Access</span><span></span></div>
      {#each db.envs as e (e.key)}
        {@const on = db.flags.filter((f) => f.environments[e.key]?.enabled).length}
        <div class="tr">
          <div class="cell"><b>{e.name || e.key}</b><small class="mono">{e.key}</small></div>
          <span class="bar"><span><i style="width: {pct(on, db.flags.length)}"></i></span>{on} of {db.flags.length}</span>
          <div>
            {#if e.key === PROD}<span class="pill warm">Protected</span>{:else}<span class="pill">Open</span>{/if}
          </div>
          <RowDelete locked={locked(e)} onconfirm={() => run(() => deleteEnv(e.key), `Environment ${e.name || e.key} deleted`, 'off')} />
        </div>
      {/each}
    </div>
  </div>
</div>
