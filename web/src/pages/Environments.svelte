<script lang="ts">
  import Plus from '@lucide/svelte/icons/plus'
  import { deleteEnv, putEnv, type Env } from '../api'
  import { db, pct, run, slug, focus } from '../store.svelte'
  import RowDelete from '../RowDelete.svelte'
  import Skeleton from '../Skeleton.svelte'
  import Spinner from '../Spinner.svelte'
  import { flip } from 'svelte/animate'
  import { DUR, fadeIn, fadeOut, ms, pop } from '../motion'

  let creating = $state(false)
  let form = $state({ name: '', key: '', production: false })
  let formError = $state('')
  let saving = $state(false)

  function toggleCreate() {
    creating = !creating
    form = { name: '', key: '', production: false }
    formError = ''
  }

  async function create(ev: SubmitEvent) {
    ev.preventDefault()
    const name = form.name.trim()
    const key = (form.key || slug(name)).replace(/-+$/, '')
    if (!name) return (formError = 'Name is required')
    // PUT is an upsert: without this check it would rename the existing environment.
    if (db.envs.some((e) => e.key === key)) return (formError = `"${key}" already exists`)
    saving = true
    creating = !(await run(() => putEnv({ key, name, production: form.production }), `Environment ${name} created`))
    saving = false
  }

  function mark(e: Env) {
    const production = !e.production
    void run(() => putEnv({ key: e.key, production }), `${e.name || e.key} ${production ? 'marked as production' : 'is no longer marked as production'}`)
  }

  function locked(e: Env) {
    if (e.production) return 'Remove the production mark first'
    if (db.envs.length === 1) return 'The last environment cannot be deleted'
    if (db.keys.some((k) => k.env === e.key)) return 'Revoke its API keys first'
    return ''
  }
</script>

<div class="page">
  <header class="head">
    <div>
      <h1>Environments</h1>
      <p>{db.envs.length} environments. Every flag has its own state in each</p>
    </div>
    <button class="primary new" type="button" onclick={toggleCreate}><Plus size={16} strokeWidth={2.2} />New environment</button>
  </header>

  {#if creating}
    <form class="panel" onsubmit={create} in:pop out:fadeOut>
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
        <label class="check"><input type="checkbox" bind:checked={form.production} /> Production, confirm changes on the Flags page</label>
      </div>
      <div class="panel-foot">
        <span class="error" role="alert">{formError}</span>
        <div>
          <button class="secondary" type="button" onclick={toggleCreate}>Cancel</button>
          <button class="primary" type="submit" disabled={saving} aria-busy={saving}>{#if saving}<Spinner />{/if}Create environment</button>
        </div>
      </div>
    </form>
  {/if}

  <div class="table" aria-busy={!db.loaded}>
    <div class="grid" style="--cols: minmax(0,2fr) 160px 120px 120px">
      <div class="tr th"><span>Environment</span><span>Flags on</span><span>Production</span><span></span></div>
      {#if !db.loaded}
        <Skeleton rows={3} cols={3} />
      {:else}
      {#each db.envs as e (e.key)}
        {@const on = db.flags.filter((f) => f.environments[e.key]?.enabled).length}
        <div class="tr" in:fadeIn out:fadeOut animate:flip={{ duration: ms(DUR.base) }}>
          <div class="cell"><b>{e.name || e.key}</b><small class="mono">{e.key}</small></div>
          <span class="bar"><span><i style="width: {pct(on, db.flags.length)}"></i></span>{on} of {db.flags.length}</span>
          <button class="switch" type="button" role="switch" aria-checked={e.production} aria-label="{e.name || e.key} is production" onclick={() => mark(e)}><i></i>{e.production ? 'Yes' : 'No'}</button>
          <RowDelete locked={locked(e)} onconfirm={() => run(() => deleteEnv(e.key), `Environment ${e.name || e.key} deleted`, 'off')} />
        </div>
      {/each}
      {/if}
    </div>
  </div>
</div>

<style>
  .check { flex-direction: row; align-items: center; align-self: end; min-height: 42px; }
  .check input { width: auto; height: auto; accent-color: var(--accent); }
</style>
