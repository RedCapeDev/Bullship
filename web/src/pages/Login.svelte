<script lang="ts">
  import { clearToken, listKeys, setToken } from '../api'

  interface Props {
    onsuccess?: () => void
  }

  let { onsuccess }: Props = $props()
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

<div class="login-wrapper">
  <form class="login-box" onsubmit={submit}>
    <div class="brand"><img src="/logo-full.svg" alt="Bullship" /></div>
    <h2>Sign in</h2>
    <label>
      Admin token
      <input
        type="password"
        placeholder="bs_admin_..."
        aria-label="Admin token"
        bind:value={token}
        required
        autocomplete="current-password"
      />
    </label>
    {#if error}
      <p role="alert" class="error">{error}</p>
    {/if}
    <button type="submit" disabled={busy}>Sign in</button>
  </form>
</div>

<style>
  .login-wrapper {
    display: flex;
    min-height: 100vh;
    align-items: center;
    justify-content: center;
    padding: 1rem;
  }
  .login-box {
    display: flex;
    flex-direction: column;
    gap: 1rem;
    width: 100%;
    max-width: 380px;
    padding: 2rem;
    border: 1px solid var(--border, #333);
    border-radius: 8px;
    background: var(--bg-card, #1e1e1e);
  }
  .login-box h2 {
    margin: 0;
    font-size: 1.25rem;
  }
  .login-box label {
    display: flex;
    flex-direction: column;
    gap: 0.35rem;
    font-size: 0.875rem;
  }
  .login-box input {
    padding: 0.5rem 0.75rem;
  }
  .login-box button {
    padding: 0.5rem 1rem;
  }
  .error {
    color: var(--danger, #f87171);
    margin: 0;
    font-size: 0.875rem;
  }
</style>
