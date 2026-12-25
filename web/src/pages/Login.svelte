<script lang="ts">
  import { onMount } from 'svelte'
  import { authMethods, clearToken, listKeys, login, setToken } from '../api'
  import Spinner from '../Spinner.svelte'
  import LogIn from '@lucide/svelte/icons/log-in'

  let { onsuccess }: { onsuccess?: () => void } = $props()
  let token = $state('')
  let email = $state('')
  let password = $state('')
  let mode = $state<'password' | 'token'>('password')
  let error = $state('')
  let busy = $state(false)
  let oidc = $state(false)

  onMount(() => {
    authMethods().then((methods) => (oidc = methods.oidc), () => {})
  })

  async function submit(ev: SubmitEvent) {
    ev.preventDefault()
    error = ''
    busy = true
    if (mode === 'password') {
      try {
        await login(email.trim(), password)
        onsuccess?.()
      } catch (e) {
        error = e instanceof Error ? e.message : 'Invalid credentials'
      } finally {
        busy = false
      }
      return
    }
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
    <div class="intro">
      <h1>Sign in</h1>
        <p>Use a Bullship account or an admin token.</p>
    </div>
      <div class="tabs">
        <button type="button" aria-pressed={mode === 'password'} onclick={() => mode = 'password'}>Account</button>
        <button type="button" aria-pressed={mode === 'token'} onclick={() => mode = 'token'}>Admin token</button>
      </div>
      {#if mode === 'password'}
        <div class="fields">
          <label>Email<input type="email" bind:value={email} required autocomplete="username" /></label>
          <label>Password<input type="password" bind:value={password} required autocomplete="current-password" /></label>
        </div>
      {:else}
        <div class="fields">
          <label>Admin token
            <input class="mono" type="password" placeholder="bs_admin_..." bind:value={token} required autocomplete="current-password" />
          </label>
        </div>
      {/if}
    <div class="panel-foot">
      <span class="error" role="alert">{error}</span>
      <button class="primary" type="submit" disabled={busy} aria-busy={busy}>{#if busy}<Spinner />{/if}<LogIn size={16} />Sign in</button>
    </div>
    {#if oidc}
      <a class="secondary sso" href="/api/auth/oidc/start" onclick={() => sessionStorage.setItem('link', location.hash)}>Sign in with single sign-on</a>
    {/if}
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
    max-width: 420px;
    padding: 32px;
    gap: 22px;
    border-radius: 28px;
    border-color: var(--line);
    box-shadow: 0 30px 80px -30px var(--accent-glow);
  }
  .brand {
    padding: 0;
  }
  .intro h1 {
    margin: 0 0 6px;
    font-size: 26px;
    font-weight: 600;
    letter-spacing: -0.02em;
    color: var(--strong);
  }
  .intro p {
    margin: 0;
    font-size: 13.5px;
    color: var(--muted);
  }
  .panel-foot {
    flex-direction: column-reverse;
    align-items: stretch;
  }
  .panel-foot .primary,
  .sso {
    height: 46px;
  }
  .sso {
    text-decoration: none;
  }
</style>
