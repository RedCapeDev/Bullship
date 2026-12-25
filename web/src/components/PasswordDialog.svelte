<script lang="ts">
  import { onMount } from 'svelte'
  import { changePassword } from '../api'
  import { errMsg, notify } from '../store.svelte'
  import Spinner from '../Spinner.svelte'

  let { onchanged, onclose }: { onchanged: () => void; onclose: () => void } = $props()

  let dialog: HTMLDialogElement
  let current = $state('')
  let next = $state('')
  let error = $state('')
  let saving = $state(false)

  onMount(() => dialog.showModal())

  async function save(event: SubmitEvent) {
    event.preventDefault()
    saving = true
    error = ''
    try {
      await changePassword(current, next)
      onchanged()
      notify('Password changed')
      dialog?.close()
    } catch (e) {
      error = errMsg(e)
    } finally {
      saving = false
    }
  }
</script>

<dialog bind:this={dialog} aria-labelledby="password-title" oncancel={(event) => saving && event.preventDefault()} {onclose}>
  <h2 id="password-title">Change password</h2>
  <p>You stay signed in here. All your other sessions end.</p>
  <form onsubmit={save}>
    <label>Current password<input type="password" bind:value={current} required autocomplete="current-password" /></label>
    <label>New password<input type="password" bind:value={next} required minlength="8" maxlength="72" autocomplete="new-password" /></label>
    <span class="error" role="alert">{error}</span>
    <div>
      <button class="secondary" type="button" disabled={saving} onclick={() => dialog.close()}>Cancel</button>
      <button class="primary" type="submit" disabled={saving} aria-busy={saving}>{#if saving}<Spinner />{/if}Change password</button>
    </div>
  </form>
</dialog>

<style>
  h2 { margin: 0 0 8px; color: var(--strong); font-size: 17px; }
  form, label { display: flex; flex-direction: column; }
  form { gap: 16px; }
  label { gap: 7px; color: var(--label); font-size: 12px; }
  input {
    height: 42px; padding: 0 12px; border: 1px solid var(--input-line); border-radius: var(--r-field);
    background: var(--field); color: var(--text); font: inherit; outline: none;
  }
  input:focus-visible { border-color: var(--accent); }
  .error { color: var(--danger); font-size: 13px; }
</style>
