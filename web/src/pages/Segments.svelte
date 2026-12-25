<script lang="ts">
  import Plus from '@lucide/svelte/icons/plus'
  import { deleteSegment, putSegment, type Segment } from '../api'
  import { keepsTextValue, olderSdkNote, versionAndRegexOperators } from '../operators'
  import { db, errMsg, notify, refresh, run } from '../store.svelte'
  import RowDelete from '../RowDelete.svelte'

  let creating = $state(false)
  let form = $state<Segment>({ key: '', name: '', description: '', project: '', conditions: [{ attr: '', op: 'eq', value: '' }] })
  let formError = $state('')
  let saving = $state(false)

  function reset() {
    form = { key: '', name: '', description: '', project: '', conditions: [{ attr: '', op: 'eq', value: '' }] }
    formError = ''
  }

  async function save(ev: SubmitEvent) {
    ev.preventDefault()
    formError = ''
    if (db.segments.some((s) => s.key === form.key)) return (formError = `"${form.key}" already exists`)
    for (const c of form.conditions) {
      if (!c.attr) return (formError = 'Every condition needs an attribute')
      if (typeof c.value === 'string' && !keepsTextValue(c.op)) {
        try {
          c.value = JSON.parse(c.value)
        } catch {}
      }
    }
    saving = true
    try {
      await putSegment(form)
      notify(`${form.key} segment saved`)
      creating = false
      reset()
      await refresh()
    } catch (e) {
      formError = errMsg(e)
    } finally {
      saving = false
    }
  }
</script>

<div class="page">
  <header class="head">
    <div><h1>Segments</h1><p>{db.segments.length} reusable targeting groups</p></div>
    <button class="primary new" type="button" onclick={() => { creating = !creating; reset() }}><Plus size={16} />New segment</button>
  </header>

  {#if creating}
    <form class="panel" onsubmit={save}>
      <div class="panel-head"><b>New segment</b><small>Conditions are combined with AND</small></div>
      <div class="fields">
        <label>Key<input class="mono" bind:value={form.key} placeholder="beta-users" /></label>
        <label>Name<input bind:value={form.name} placeholder="Beta users" /></label>
        <label>Project
          <select bind:value={form.project}>
            <option value="">Global</option>
            {#each db.projects as p (p.key)}<option value={p.key}>{p.name || p.key}</option>{/each}
          </select>
        </label>
      </div>
      <div class="panel-head"><b>Conditions</b><small>{olderSdkNote}</small></div>
      {#each form.conditions as c, i}
        <div class="fields">
          <label>Attribute<input bind:value={c.attr} placeholder="plan" /></label>
          <label>Operator
            <select bind:value={c.op}>
              <option value="eq">equals</option><option value="neq">not equals</option>
              <option value="in">in</option><option value="contains">contains</option>
              <option value="gt">greater than</option><option value="lt">less than</option>
              {#each versionAndRegexOperators as o (o.op)}<option value={o.op}>{o.label}</option>{/each}
            </select>
          </label>
          <label>Value JSON<input bind:value={c.value as any} placeholder={'"pro"'} /></label>
          <button class="secondary" type="button" onclick={() => form.conditions = form.conditions.filter((_, n) => n !== i)}>Remove</button>
        </div>
      {/each}
      <button class="secondary" type="button" onclick={() => form.conditions = [...form.conditions, { attr: '', op: 'eq', value: '' }]}>Add condition</button>
      <div class="panel-foot"><span class="error" role="alert">{formError}</span><button class="primary" type="submit" disabled={saving}>Save</button></div>
    </form>
  {/if}

  {#if db.segments.length}
    <div class="table"><div class="grid" style="--cols: minmax(0,1.4fr) 1fr 1fr 120px; --min: 720px">
      <div class="tr th"><span>Segment</span><span>Project</span><span>Conditions</span><span></span></div>
      {#each db.segments as segment (segment.key)}
        <div class="tr">
          <div class="cell"><b class="mono">{segment.key}</b><small>{segment.name || segment.description || 'No description'}</small></div>
          <div><span class="pill">{segment.project || 'Global'}</span></div>
          <div><span class="mono">{segment.conditions.length}</span></div>
          <RowDelete onconfirm={() => run(() => deleteSegment(segment.key), `${segment.key} deleted`, 'off')} />
        </div>
      {/each}
    </div></div>
  {:else}
    <div class="empty"><b>No segments yet</b>Create one to reuse targeting rules across flags.</div>
  {/if}
</div>
