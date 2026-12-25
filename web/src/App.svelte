<script lang="ts">
  import { onMount, tick } from 'svelte'
  import { fly } from 'svelte/transition'
  import { quintOut } from 'svelte/easing'
  import { clearToken, getToken, logout, me, onUnauthorized } from './api'
  import type { Component } from 'svelte'
  import { db, go, link, openLink, refresh, toast, ui, type Page } from './store.svelte'
  import LayoutDashboard from '@lucide/svelte/icons/layout-dashboard'
  import Flag from '@lucide/svelte/icons/flag'
  import FlaskConical from '@lucide/svelte/icons/flask-conical'
  import FolderKanban from '@lucide/svelte/icons/folder-kanban'
  import Layers from '@lucide/svelte/icons/layers'
  import Workflow from '@lucide/svelte/icons/workflow'
  import CirclePlay from '@lucide/svelte/icons/circle-play'
  import Rocket from '@lucide/svelte/icons/rocket'
  import ScrollText from '@lucide/svelte/icons/scroll-text'
  import GitPullRequest from '@lucide/svelte/icons/git-pull-request'
  import ChartLine from '@lucide/svelte/icons/chart-line'
  import Webhook from '@lucide/svelte/icons/webhook'
  import Send from '@lucide/svelte/icons/send'
  import Milestone from '@lucide/svelte/icons/milestone'
  import KeyRound from '@lucide/svelte/icons/key-round'
  import Bot from '@lucide/svelte/icons/bot'
  import UserRound from '@lucide/svelte/icons/user-round'
  import UsersRound from '@lucide/svelte/icons/users-round'
  import LogOut from '@lucide/svelte/icons/log-out'
  import CircleCheck from '@lucide/svelte/icons/circle-check'
  import CircleMinus from '@lucide/svelte/icons/circle-minus'
  import CircleX from '@lucide/svelte/icons/circle-x'
  import RefreshCw from '@lucide/svelte/icons/refresh-cw'
  import Flags from './pages/Flags.svelte'
  import Experiments from './pages/Experiments.svelte'
  import Segments from './pages/Segments.svelte'
  import Playground from './pages/Playground.svelte'
  import Environments from './pages/Environments.svelte'
  import Projects from './pages/Projects.svelte'
  import ApiKeys from './pages/ApiKeys.svelte'
  import ServiceAccounts from './pages/ServiceAccounts.svelte'
  import Users from './pages/Users.svelte'
  import Roles from './pages/Roles.svelte'
  import Login from './pages/Login.svelte'
  import Pipelines from './pages/Pipelines.svelte'
  import Runs from './pages/Runs.svelte'
  import Releases from './pages/Releases.svelte'
  import Audit from './pages/Audit.svelte'
  import ChangeRequests from './pages/ChangeRequests.svelte'
  import Insights from './pages/Insights.svelte'
  import Signals from './pages/Signals.svelte'
  import Webhooks from './pages/Webhooks.svelte'
  import ReleaseTemplates from './pages/ReleaseTemplates.svelte'
  import PasswordDialog from './components/PasswordDialog.svelte'
  import Progress from './Progress.svelte'
  import Spinner from './Spinner.svelte'
  import { DUR, ms, rise } from './motion'
  import { readTheme, saveTheme } from './theme'

  let authed = $state(false)
  let account = $state('')
  let theme = $state(readTheme())
  let changingPassword = $state(false)
  let nav: HTMLElement | undefined = $state()
  let ind = $state<{ x: number; y: number; w: number; h: number } | null>(null)
  let indReady = $state(false)

  const menu: { title: string; items: { id: Page; label: string; icon: Component; count?: () => number }[] }[] = [
    { title: 'Overview', items: [{ id: 'monitoring', label: 'Dashboard', icon: LayoutDashboard }] },
    {
      title: 'Feature flags',
      items: [
        { id: 'flags', label: 'Flags', icon: Flag, count: () => db.flags.length },
        { id: 'experiments', label: 'Experiments', icon: FlaskConical },
        { id: 'segments', label: 'Segments', icon: Layers, count: () => db.segments.length },
        { id: 'playground', label: 'Playground', icon: CirclePlay },
        { id: 'projects', label: 'Projects', icon: FolderKanban, count: () => db.projects.length },
        { id: 'environments', label: 'Environments', icon: Layers, count: () => db.envs.length },
        { id: 'change-requests', label: 'Change requests', icon: GitPullRequest },
        { id: 'insights', label: 'Insights', icon: ChartLine },
        { id: 'release-templates', label: 'Release templates', icon: Milestone },
      ],
    },
    {
      title: 'Pipelines',
      items: [
        { id: 'pipelines', label: 'Pipelines', icon: Workflow },
        { id: 'runs', label: 'Runs', icon: CirclePlay },
        { id: 'releases', label: 'Releases', icon: Rocket },
        { id: 'audit', label: 'Audit', icon: ScrollText },
      ],
    },
    {
      title: 'Admin',
      items: [
        { id: 'apikeys', label: 'API keys', icon: KeyRound, count: () => db.keys.length },
        { id: 'users', label: 'Users', icon: UserRound },
        { id: 'service-accounts', label: 'Service accounts', icon: Bot },
        { id: 'roles', label: 'Roles & groups', icon: UsersRound },
        { id: 'signals', label: 'Signals', icon: Webhook },
        { id: 'webhooks', label: 'Webhooks', icon: Send },
      ],
    },
  ]

  openLink(location.hash || (sessionStorage.getItem('link') ?? ''))
  sessionStorage.removeItem('link')

  $effect(() => {
    document.documentElement.dataset.theme = theme
  })

  function toggleTheme() {
    theme = theme === 'dark' ? 'light' : 'dark'
    saveTheme(theme)
  }

  $effect(() => {
    if (location.hash !== link()) history.pushState(null, '', link())
  })

  onMount(() => {
    if (getToken()) authed = true
    else me().then(() => authed = true).catch(() => authed = false)
    return onUnauthorized(() => {
      authed = false
      changingPassword = false
    })
  })

  $effect(() => {
    if (!authed) return
    refresh()
    me().then((p) => (account = p.name || 'Account'), () => (account = ''))
  })

  function place() {
    const b = nav?.querySelector<HTMLElement>('button[aria-current="page"]')
    ind = b ? { x: b.offsetLeft, y: b.offsetTop, w: b.offsetWidth, h: b.offsetHeight } : null
  }

  $effect(() => {
    ui.page
    if (!nav) return
    tick().then(() => {
      place()
      requestAnimationFrame(() => (indReady = true))
    })
  })

  function signOut() {
    clearToken()
    logout().catch(() => {})
    authed = false
  }
</script>

{#snippet nightSwitch()}
  <button class="night" type="button" role="switch" aria-label="Night mode" aria-checked={theme === 'dark'} onclick={toggleTheme}></button>
{/snippet}

<svelte:window onresize={place} onhashchange={() => openLink(location.hash)} />

<Progress />

{#if changingPassword}
  <PasswordDialog onchanged={() => (authed = true)} onclose={() => (changingPassword = false)} />
{/if}

{#if !authed}
  <div class="login-switch">{@render nightSwitch()}</div>
  <Login onsuccess={() => (authed = true)} />
{:else}
  <div class="app">
    <aside>
      <div class="brand">
        <div class="mark"><img src="/icon.svg" alt="" /></div>
        <div><b>Bullship</b><small>Flags &amp; deployment</small></div>
        {@render nightSwitch()}
      </div>
      <nav aria-label="Main" bind:this={nav}>
        {#if ind}
          <span
            class="nav-ind"
            class:ready={indReady}
            style:transform="translate({ind.x}px, {ind.y}px)"
            style:width="{ind.w}px"
            style:height="{ind.h}px"
          ></span>
        {/if}
        {#each menu as section}
          <h2>{section.title}</h2>
          {#each section.items as item}
            <button aria-current={ui.page === item.id ? 'page' : undefined} onclick={() => go(item.id)}>
              <span><item.icon size={18} strokeWidth={1.8} />{item.label}</span><small>{item.count?.() ?? ''}</small>
            </button>
          {/each}
        {/each}
      </nav>
      <div class="user">
        <div class="avatar" aria-hidden="true">{account.slice(0, 2).toUpperCase()}</div>
        {#if getToken()}
          <span class="clip" title={account}>{account}</span>
        {:else}
          <button class="account" type="button" aria-label="Your account, {account}" title="Change your password" onclick={() => (changingPassword = true)}><span class="clip">{account}</span></button>
        {/if}
        <button type="button" onclick={signOut}><LogOut size={14} />Sign out</button>
      </div>
    </aside>

    <main>
      {#key ui.page}
      <div in:rise>
      {#if ui.page === 'flags'}
        <Flags />
      {:else if ui.page === 'experiments'}
        <Experiments />
      {:else if ui.page === 'segments'}
        <Segments />
      {:else if ui.page === 'playground'}
        <Playground />
      {:else if ui.page === 'projects'}
        <Projects />
      {:else if ui.page === 'environments'}
        <Environments />
      {:else if ui.page === 'pipelines'}
        <Pipelines />
      {:else if ui.page === 'runs'}
        <Runs />
      {:else if ui.page === 'releases'}
        <Releases />
      {:else if ui.page === 'audit'}
        <Audit />
      {:else if ui.page === 'change-requests'}
        <ChangeRequests />
      {:else if ui.page === 'insights'}
        <Insights />
      {:else if ui.page === 'signals'}
        <Signals />
      {:else if ui.page === 'webhooks'}
        <Webhooks />
      {:else if ui.page === 'release-templates'}
        <ReleaseTemplates />
      {:else if ui.page === 'monitoring'}
        {#await import('./pages/Monitoring.svelte')}
          <div class="page" aria-busy="true"><span class="lazy"><Spinner size={18} /><span class="sr">Loading</span></span></div>
        {:then { default: Monitoring }}
          <Monitoring />
        {:catch}
          <div class="page">
            <div class="empty" role="alert">
              <b>Could not load the monitoring page</b>
              The network may be down or Bullship was updated. Reload to try again.
              <button class="secondary" type="button" onclick={() => location.reload()}><RefreshCw size={15} />Reload</button>
            </div>
          </div>
        {/await}
      {:else if ui.page === 'apikeys'}
        <ApiKeys />
      {:else if ui.page === 'users'}
        <Users />
      {:else if ui.page === 'service-accounts'}
        <ServiceAccounts />
      {:else if ui.page === 'roles'}
        <Roles />
      {/if}
      </div>
      {/key}
    </main>
  </div>

  {#if toast.msg}
    <div class="toast {toast.tone}" role="status" in:fly={{ y: 8, duration: ms(DUR.base), easing: quintOut }} out:fly={{ y: 4, duration: ms(DUR.fast) }}>
      {#if toast.tone === 'err'}<CircleX size={18} />{:else if toast.tone === 'off'}<CircleMinus size={18} />{:else}<CircleCheck size={18} />{/if}
      {toast.msg}
    </div>
  {/if}
{/if}

<style>
  .lazy {
    display: flex;
    justify-content: center;
    padding: 48px 0;
    color: var(--faint);
  }
</style>
