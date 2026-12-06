<script lang="ts">
  import Plus from '@lucide/svelte/icons/plus'
  import Search from '@lucide/svelte/icons/search'
  import { deleteProject, putProject } from '../api'
  import { db, pct, PROD, run, slug, ui, focus } from '../store.svelte'
  import RowDelete from '../RowDelete.svelte'
  import Skeleton from '../Skeleton.svelte'
  import Spinner from '../Spinner.svelte'
  import { flip } from 'svelte/animate'
  import { DUR, fadeIn, fadeOut, ms, pop } from '../motion'

  let q = $state('')
  let creating = $state(false)
  let form = $state({ key: '', description: '' })
  let formError = $state('')
  let saving = $state(false)

  const ql = $derived(q.trim().toLowerCase())
  const visible = $derived(
    db.projects.filter((p) => !ql || p.key.includes(ql) || (p.description || p.name).toLowerCase().includes(ql)),
  )

  function toggleCreate() {
    creating = !creating
    form = { key: '', description: '' }
    formError = ''
  }

  async function create(ev: SubmitEvent) {
    ev.preventDefault()
    const key = form.key.replace(/-+$/, '')
    if (!key) return (formError = 'Key is required')
    if (db.projects.some((p) => p.key === key)) return (formError = `"${key}" already exists`)
    saving = true
    await run(() => putProject({ key, name: key, description: form.description }), `Project ${key} created`)
    saving = false
    creating = false
  }

  function open(key: string) {
    ui.project = key
    ui.page = 'flags'
  }
</script>

<div class="page">
  <header class="head">
    <div>
      <h1>Projects</h1>
      <p>{db.projects.length} projects</p>
    </div>
    <button class="primary new" type="button" onclick={toggleCreate}><Plus size={16} strokeWidth={2.2} />New project</button>
  </header>

  {#if creating}
    <form class="panel" onsubmit={create} in:pop out:fadeOut>
      <div class="panel-head"><b>New project</b><small>Projects group flags by app or team</small></div>
      <div class="fields">
        <label
          >Key
          <input
            class="mono"
            placeholder="mobile-app"
            {@attach focus}
            value={form.key}
            oninput={(e) => (e.currentTarget.value = form.key = slug(e.currentTarget.value))}
          /></label
        >
        <label>Description <input placeholder="Who owns it, what it covers" bind:value={form.description} /></label>
      </div>
      <div class="panel-foot">
        <span class="error" role="alert">{formError}</span>
        <div>
          <button class="secondary" type="button" onclick={toggleCreate}>Cancel</button>
          <button class="primary" type="submit" disabled={saving} aria-busy={saving}>{#if saving}<Spinner />{/if}Create project</button>
        </div>
      </div>
    </form>
  {/if}

  <div class="toolbar">
    <div class="search"><Search size={16} /><input placeholder="Search projects" aria-label="Search projects" bind:value={q} /></div>
  </div>

  <div class="table" aria-busy={!db.loaded}>
    <div class="grid" style="--cols: minmax(0,2.4fr) 110px 150px 120px">
      <div class="tr th"><span>Project</span><span>Flags</span><span>On in production</span><span></span></div>
      {#if !db.loaded}
        <Skeleton rows={4} cols={3} />
      {:else}
      {#each visible as p (p.key)}
        {@const flags = db.flags.filter((f) => f.project === p.key)}
        {@const on = flags.filter((f) => f.environments[PROD]?.enabled).length}
        <div class="tr" in:fadeIn out:fadeOut animate:flip={{ duration: ms(DUR.base) }}>
          <div class="cell"><b class="mono">{p.key}</b><small>{p.description || p.name || 'No description'}</small></div>
          <button class="link" type="button" onclick={() => open(p.key)}
            >{flags.length} {flags.length === 1 ? 'flag' : 'flags'}</button
          >
          <span class="bar"><span><i style="width: {pct(on, flags.length)}"></i></span>{on} of {flags.length}</span>
          <RowDelete
            locked={p.key === 'default'
              ? 'The default project cannot be deleted'
              : flags.length
                ? 'Move or delete its flags first'
                : ''}
            onconfirm={() => run(() => deleteProject(p.key), `Project ${p.key} deleted`, 'off')}
          />
        </div>
      {:else}
        <div class="empty"><b>No projects match</b>Try another search.</div>
      {/each}
      {/if}
    </div>
  </div>
</div>
