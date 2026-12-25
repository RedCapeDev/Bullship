<script lang="ts">
  import Plus from '@lucide/svelte/icons/plus'
  import { deleteSegment, listSegments, putSegment, segmentUsage, type Segment, type SegmentUse, type StoredSegment } from '../api'
  import ConditionFields from '../components/ConditionFields.svelte'
  import JsonDiff from '../components/JsonDiff.svelte'
  import { olderSdkNote } from '../operators'
  import { db, errMsg, hasStatus, notify, refresh, run } from '../store.svelte'
  import RowDelete from '../RowDelete.svelte'
  import Spinner from '../Spinner.svelte'

  const emptyForm = (): Segment => ({ key: '', name: '', description: '', project: '', conditions: [{ attr: '', op: 'eq', value: '' }] })

  let opened = $state.raw<StoredSegment | null>(null)
  let form = $state<Segment | null>(null)
  let formError = $state('')
  let stale = $state(false)
  let saving = $state(false)
  let review = $state.raw<{ before: StoredSegment; after: Segment; uses: SegmentUse[] } | null>(null)
  let saveButton: HTMLButtonElement | undefined = $state()
  let reviewDialog: HTMLDialogElement | undefined = $state()

  const affected = $derived.by(() => {
    if (!review) return []
    const places = new Map(review.uses.map((use) => [`${use.env}/${use.flag}`, use]))
    return [...places.values()].map(({ flag, env }) => {
      const found = db.envs.find((e) => e.key === env)
      return { flag, env: found?.name || env, production: !!found?.production }
    })
  })

  $effect(() => {
    if (review) reviewDialog?.showModal()
    else reviewDialog?.close()
  })

  function show(next: Segment | null, segment: StoredSegment | null = null) {
    form = next
    opened = segment
    formError = ''
    stale = false
  }

  function edit(segment: StoredSegment) {
    const { revision: _, ...fields } = $state.snapshot(segment) as StoredSegment
    show(fields, segment)
  }

  async function save(ev: SubmitEvent) {
    ev.preventDefault()
    if (!form || saving) return
    formError = ''
    stale = false
    const after = $state.snapshot(form) as Segment
    const before = opened
    if (!before && db.segments.some((s) => s.key === after.key)) return (formError = `"${after.key}" already exists`)
    if (after.conditions.some((c) => !c.attr)) return (formError = 'Every condition needs an attribute')
    if (!before || JSON.stringify(before.conditions) === JSON.stringify(after.conditions)) return write(after, before)
    saving = true
    try {
      review = { before, after, uses: await segmentUsage(before.key) }
    } catch (e) {
      formError = errMsg(e)
    } finally {
      saving = false
    }
  }

  function closeReview() {
    review = null
    saveButton?.focus()
  }

  async function write(segment: Segment, before: StoredSegment | null) {
    review = null
    saving = true
    try {
      await putSegment(segment, before?.revision)
      notify(`${segment.key} segment saved`)
      show(null)
      await refresh()
    } catch (e) {
      if (hasStatus(e, 412)) stale = true
      else formError = errMsg(e)
    } finally {
      saving = false
    }
  }

  async function loadCurrent() {
    const key = opened?.key
    saving = true
    try {
      db.segments = await listSegments()
      const current = db.segments.find((s) => s.key === key)
      if (current) return edit(current)
      show(null)
      notify(`${key} no longer exists`, 'err')
    } catch (e) {
      formError = errMsg(e)
    } finally {
      saving = false
    }
  }

  async function remove(segment: StoredSegment) {
    const deleted = await run(() => deleteSegment(segment.key), `${segment.key} deleted`, 'off')
    if (deleted && opened?.key === segment.key) show(null)
  }
</script>

<div class="page">
  <header class="head">
    <div><h1>Segments</h1><p>{db.segments.length} reusable targeting groups</p></div>
    <button class="primary new" type="button" disabled={saving} onclick={() => show(form && !opened ? null : emptyForm())}><Plus size={16} />New segment</button>
  </header>

  {#if form}
    {@const conditions = form.conditions}
    <form class="panel" aria-label={opened ? `Edit ${opened.key}` : 'New segment'} onsubmit={save}>
      <fieldset disabled={saving}>
      <div class="panel-head"><b>{opened ? `Edit ${opened.key}` : 'New segment'}</b><small>Conditions are combined with AND</small></div>
      <div class="fields">
        <label>Key<input class="mono" bind:value={form.key} placeholder="beta-users" readonly={!!opened} /></label>
        <label>Name<input bind:value={form.name} placeholder="Beta users" /></label>
        <label>Description<input bind:value={form.description} /></label>
        <label>Project
          <select bind:value={form.project}>
            <option value="">Global</option>
            {#each db.projects as p (p.key)}<option value={p.key}>{p.name || p.key}</option>{/each}
          </select>
        </label>
      </div>
      <div class="panel-head"><b>Conditions</b><small>{olderSdkNote}</small></div>
      {#each conditions as condition, i (condition)}
        <ConditionFields bind:condition={conditions[i]} onremove={() => conditions.splice(i, 1)} />
      {/each}
      <button class="secondary" type="button" onclick={() => conditions.push({ attr: '', op: 'eq', value: '' })}>Add condition</button>
      </fieldset>
      {#if stale && opened}
        <div class="stale" role="alert">
          <p class="error">{opened.key} changed after you opened it. Nothing was saved. Load the current segment, then make your change again.</p>
          <button class="secondary" type="button" disabled={saving} onclick={loadCurrent}>Load current segment</button>
        </div>
      {/if}
      <div class="panel-foot">
        <span class="error" role="alert">{formError}</span>
        <div>
          <button class="secondary" type="button" disabled={saving} onclick={() => show(null)}>Cancel</button>
          <button class="primary" type="submit" bind:this={saveButton} disabled={saving} aria-busy={saving}>{#if saving}<Spinner />{/if}Save</button>
        </div>
      </div>
    </form>
  {/if}

  {#if db.segments.length}
    <fieldset disabled={saving}><div class="table"><div class="grid" style="--cols: minmax(0,1.4fr) 1fr 1fr 80px 120px; --min: 800px">
      <div class="tr th"><span>Segment</span><span>Project</span><span>Conditions</span><span></span><span></span></div>
      {#each db.segments as segment (segment.key)}
        <div class="tr">
          <div class="cell"><b class="mono">{segment.key}</b><small>{segment.name || segment.description || 'No description'}</small></div>
          <div><span class="pill">{segment.project || 'Global'}</span></div>
          <div><span class="mono">{segment.conditions.length}</span></div>
          <button class="secondary" type="button" aria-label="Edit {segment.key}" onclick={() => edit(segment)}>Edit</button>
          <RowDelete onconfirm={() => remove(segment)} />
        </div>
      {/each}
    </div></div></fieldset>
  {:else}
    <div class="empty"><b>No segments yet</b>Create one to reuse targeting rules across flags.</div>
  {/if}
</div>

<dialog class="review" bind:this={reviewDialog} aria-labelledby="segment-review-title" onclose={closeReview}>
  {#if review}
    {@const { before, after } = review}
    <b id="segment-review-title">Save {before.key}?</b>
    {#if affected.length}
      <p>This changes all of these flags at once:</p>
    {:else}
      <p>No flag that you can see uses this segment.</p>
    {/if}
    <section>
      {#if affected.length}
        <ul>
          {#each affected as place (`${place.env}/${place.flag}`)}
            <li><span class="mono">{place.flag}</span> in {place.env}{#if place.production}{" "}<span class="pill">Production</span>{/if}</li>
          {/each}
        </ul>
      {/if}
      <JsonDiff before={before.conditions} after={after.conditions} />
    </section>
    {#if !before.project}<p class="hidden-use">Flags in projects you cannot see may also use it.</p>{/if}
    <footer>
      <button class="secondary" type="button" onclick={() => (review = null)}>Cancel</button>
      <button class="primary" type="button" onclick={() => write(after, before)}>Save segment</button>
    </footer>
  {/if}
</dialog>

<style>
  fieldset { display: contents; }
  .stale { display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: 12px; }
  .stale p { margin: 0; }
  ul { margin: 0 0 16px; padding-left: 18px; font-size: var(--text-md); line-height: 1.7; color: var(--soft); }
  li { overflow-wrap: anywhere; }
  .hidden-use { margin: 14px 0 0; }
</style>
