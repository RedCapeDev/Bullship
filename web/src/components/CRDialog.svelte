<script lang="ts">
  import { onMount } from 'svelte'
  import { crAction, createCR, type State } from '../api'
  import { errMsg, ui } from '../store.svelte'
  import Spinner from '../Spinner.svelte'

  let {
    project,
    env,
    flag,
    payload,
    onclose,
  }: {
    project: string
    env: string
    flag: string
    payload: State
    onclose: () => void
  } = $props()

  let dialog: HTMLDialogElement
  let title = $state('')
  let error = $state('')
  let saving = $state(false)
  let createdID = $state<number | null>(null)

  onMount(() => {
    title = `Update ${flag}`
    dialog.showModal()
  })

  async function create(event: SubmitEvent) {
    event.preventDefault()
    if (!title.trim()) {
      error = 'A title is required'
      return
    }
    saving = true
    error = ''
    try {
      const cr = await createCR({
        project,
        env,
        title: title.trim(),
        changes: [{ op: 'set_state', flag, payload, expected_version: payload.version ?? 0 }],
      })
      createdID = cr.id
      await crAction(cr.id, 'submit')
    } catch (e) {
      error = errMsg(e)
    } finally {
      saving = false
    }
  }

  function viewRequest() {
    if (createdID === null) return
    ui.page = 'change-requests'
    ui.project = 'all'
    ui.cr = String(createdID)
    onclose()
  }
</script>

<dialog bind:this={dialog} aria-labelledby="cr-dialog-title" onclose={onclose}>
  {#if createdID === null}
    <h2 id="cr-dialog-title">Create change request</h2>
    <p>{env} requires approval before <span class="mono">{flag}</span> can change.</p>
    <form onsubmit={create}>
      <label>Title
        <input bind:value={title} required maxlength="200" />
      </label>
      <div class="summary"><span>Project</span><b>{project}</b><span>Environment</span><b>{env}</b></div>
      {#if error}<p class="error" role="alert">{error}</p>{/if}
      <div class="actions">
        <button class="secondary" type="button" onclick={onclose} disabled={saving}>Cancel</button>
        <button class="primary" type="submit" disabled={saving} aria-busy={saving}>{#if saving}<Spinner />{/if}Create request</button>
      </div>
    </form>
  {:else}
    <h2 id="cr-dialog-title">Change request #{createdID}</h2>
    <p>{error ? 'The request was created, but could not be submitted.' : 'The request is in review and awaiting approval.'}</p>
    {#if error}<p class="error" role="alert">{error}</p>{/if}
    <div class="actions">
      <button class="secondary" type="button" onclick={onclose}>Close</button>
      <button class="primary" type="button" onclick={viewRequest}>View request</button>
    </div>
  {/if}
</dialog>

<style>
  dialog h2 { margin: 0 0 8px; color: var(--strong); font-size: 17px; }
  dialog p { margin: 0 0 18px; color: var(--label); font-size: 13px; }
  form { display: flex; flex-direction: column; gap: 16px; }
  form > label { display: flex; flex-direction: column; gap: 7px; color: var(--label); font-size: 12px; }
  input {
    height: 42px; padding: 0 12px; border: 1px solid var(--input-line); border-radius: var(--r-field);
    background: var(--field); color: var(--text); font: inherit; outline: none;
  }
  input:focus-visible { border-color: var(--accent); }
  .summary { display: grid; grid-template-columns: auto 1fr; gap: 8px 14px; color: var(--muted); font-size: 12px; }
  .summary b { color: var(--soft); font-weight: 500; }
  .actions { display: flex; justify-content: flex-end; gap: 8px; }
  .error { color: var(--danger); }
</style>
