<script lang="ts">
  import { clearToken, listKeys, setToken } from '../api'
  import Spinner from '../Spinner.svelte'

  let { onsuccess }: { onsuccess?: () => void } = $props()
  let token = $state('')
  let error = $state('')
  let busy = $state(false)

  async function submit(ev: SubmitEvent) {
    ev.preventDefault()
    error = ''
    busy = true
    setToken(token.trim())
    try {
      await listKeys()
      onsuccess?.()
    } catch {
      clearToken()
      error = 'Invalid token'
    } finally {
      busy = false
    }
  }
</script>

<div class="login">
  <form class="panel" onsubmit={submit}>
    <div class="brand">
      <div class="mark"><img src="/bullship-mark.png" alt="" /></div>
      <div><b>Bullship</b><small>Flags &amp; deployment</small></div>
    </div>
    <div class="fields">
      <label
        >Admin token
        <input
          class="mono"
          type="password"
          placeholder="bs_admin_..."
          bind:value={token}
          required
          autocomplete="current-password"
        /></label
      >
    </div>
    <div class="panel-foot">
      <span class="error" role="alert">{error}</span>
      <button class="primary" type="submit" disabled={busy} aria-busy={busy}>{#if busy}<Spinner />{/if}Sign in</button>
    </div>
  </form>
</div>

<style>
  .login {
    min-height: 100vh;
    display: flex;
    align-items: center;
    justify-content: center;
    padding: 16px;
  }
  .login form {
    width: 100%;
    max-width: 380px;
    padding: 22px;
  }
  .brand {
    padding: 0 0 4px;
  }
</style>
