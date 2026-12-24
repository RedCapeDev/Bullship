<script lang="ts">
  import { onMount } from 'svelte'
  import Plus from '@lucide/svelte/icons/plus'
  import { releaseTemplates, type ReleaseMilestone, type ReleaseTemplate } from '../api'
  import { errMsg, focus, notify } from '../store.svelte'
  import RowDelete from '../RowDelete.svelte'
  import Spinner from '../Spinner.svelte'

  type Row = { percent: number; after: string }

  let templates = $state<ReleaseTemplate[]>([])
  let loading = $state(true)
  let error = $state('')
  let creating = $state(false)
  let saving = $state(false)
  let formError = $state('')
  let form = $state({ key: '', name: '', description: '', rows: [] as Row[] })

  onMount(() => void load())

  async function load() {
    loading = true
    error = ''
    try {
      templates = await releaseTemplates.list()
    } catch (e) {
      error = errMsg(e)
    } finally {
      loading = false
    }
  }

  function toggleCreate() {
    creating = !creating
    formError = ''
    form = { key: '', name: '', description: '', rows: [{ percent: 1, after: '1h' }, { percent: 10, after: '24h' }, { percent: 100, after: '' }] }
  }

  const label = (m: ReleaseMilestone) => {
    const [rule, ...rest] = m.rules
    if (rest.length || rule.conditions.length || rule.segments?.length || rule.variants) return m.name
    return `${rule.rollout?.percent ?? 100}%`
  }

  async function save(ev: SubmitEvent) {
    ev.preventDefault()
    const key = form.key.trim()
    if (!key) return (formError = 'Key is required')
    if (templates.some((t) => t.key === key)) return (formError = 'A template with this key already exists')
    if (!form.rows.length) return (formError = 'Add at least one milestone')
    formError = ''
    saving = true
    try {
      await releaseTemplates.put({
        key,
        name: form.name.trim(),
        description: form.description.trim(),
        milestones: form.rows.map((r) => ({
          name: `${r.percent}%`,
          rules: [{ conditions: [], value: true, ...(Number(r.percent) === 100 ? {} : { rollout: { percent: Number(r.percent) } }) }],
          advance_after: r.after.trim(),
        })),
      })
      notify(`${key} template saved`)
      creating = false
      await load()
    } catch (e) {
      formError = errMsg(e)
    } finally {
      saving = false
    }
  }

  async function remove(key: string) {
    try {
      await releaseTemplates.del(key)
      notify(`${key} deleted`, 'off')
    } catch (e) {
      notify(errMsg(e), 'err')
    }
    await load()
  }
</script>

<div class="page">
  <header class="head">
    <div>
      <h1>Release templates</h1>
      <p>Milestones that a flag walks through. Start a release from a flag's detail panel</p>
    </div>
    <button class="primary new" type="button" onclick={toggleCreate}><Plus size={16} />New template</button>
  </header>

  {#if error}<p class="error" role="alert">{error} <button class="sm" type="button" onclick={load}>Try again</button></p>{/if}

  {#if creating}
    <form class="panel" onsubmit={save}>
      <div class="panel-head"><b>New template</b><small>Each milestone serves true to a share of users</small></div>
      <div class="fields">
        <label>Key<input class="mono" placeholder="gradual" {@attach focus} bind:value={form.key} /></label>
        <label>Name<input placeholder="Gradual rollout" bind:value={form.name} /></label>
        <label>Description<input placeholder="When to use it" bind:value={form.description} /></label>
      </div>
      {#each form.rows as row, i}
        <div class="fields">
          <label>Milestone {i + 1} percent<input type="number" min="0" max="100" step="any" required bind:value={row.percent} /></label>
          <label>Advance after<input placeholder="Empty means manual, or 30m, 24h" bind:value={row.after} /></label>
          <button class="secondary end" type="button" onclick={() => (form.rows = form.rows.filter((_, n) => n !== i))}>Remove</button>
        </div>
      {/each}
      <div><button class="secondary" type="button" onclick={() => form.rows.push({ percent: 100, after: '' })}>Add milestone</button></div>
      <div class="panel-foot">
        <span class="error" role="alert">{formError}</span>
        <div>
          <button class="secondary" type="button" onclick={toggleCreate}>Cancel</button>
          <button class="primary" type="submit" disabled={saving} aria-busy={saving}>{#if saving}<Spinner />{/if}Save template</button>
        </div>
      </div>
    </form>
  {/if}

  <div class="table" aria-busy={loading}>
    <div class="grid" style="--cols: minmax(0,1.3fr) minmax(0,2fr) 120px; --min: 620px">
      <div class="tr th"><span>Template</span><span>Milestones</span><span></span></div>
      {#each templates as t (t.key)}
        <div class="tr">
          <div class="cell"><b class="mono">{t.key}</b><small>{t.description || t.name}</small></div>
          <span class="mono">{t.milestones.map(label).join(' → ')}</span>
          <RowDelete onconfirm={() => remove(t.key)} />
        </div>
      {:else}
        {#if loading}
          <div class="empty"><Spinner size={18} /><span class="sr">Loading</span></div>
        {:else if !error}
          <div class="empty"><b>No templates yet</b>Create one to start gradual releases.</div>
        {/if}
      {/each}
    </div>
  </div>
</div>

<style>
  .end { align-self: end; }
</style>
