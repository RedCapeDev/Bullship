<script lang="ts">
  import { onMount } from 'svelte'
  import { sail } from '../sea'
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

<div class="login" {@attach sail}>
  <div class="vessel" aria-hidden="true">
    <i class="glitter"></i><i class="glitter"></i>
    <svg class="shade" viewBox="0 0 1000 1018"><path d="M84 700C200 790 330 870 440 930 520 968 620 962 700 925L640 860 120 640Z" /></svg>
    <div class="hull"><div class="deck"><img src="/ship.webp" width="1000" height="1018" alt="" /><i class="flag"></i></div></div>
  </div>
  <form class="panel" onsubmit={submit}>
    <div class="brand">
      <div class="mark"><img src="/icon.svg" alt="" /></div>
      <div><b>Bullship</b><small>Flags &amp; deployment</small></div>
    </div>
    <div class="intro">
      <h1>Sign in</h1>
      <p>Use a Bullship account or an admin token.</p>
    </div>
      <div class="tabs" role="group" aria-label="Sign-in method">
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
    position: relative;
    isolation: isolate;
    overflow: hidden;
    min-height: 100vh;
    display: flex;
    align-items: center;
    justify-content: center;
    gap: clamp(40px, 8vw, 130px);
    padding: 20px 16px;
    background: radial-gradient(44% 46% at 68% 44%, var(--shoal), transparent), linear-gradient(var(--sky-top), var(--sea) 52%, var(--shallow));
  }
  .vessel {
    position: relative;
    z-index: -1;
    order: 1;
    flex: none;
    width: min(470px, 40vw, 62vh);
  }
  .hull {
    clip-path: polygon(-12% -8%, 112% -8%, 112% 108%, 66.2% 108%, 66.2% 90.2%, 59% 91.9%, 51% 91.4%, 44% 88.2%, 33% 82.3%, 20% 74.9%, 8.4% 67.2%, -12% 53%);
  }
  .deck {
    position: relative;
    animation: bob 3.2s ease-in-out infinite alternate;
  }
  .hull img {
    display: block;
    width: 100%;
    height: auto;
  }
  .flag {
    position: absolute;
    left: -3.4%;
    top: 4.5%;
    width: 19%;
    aspect-ratio: 160 / 110;
    clip-path: inset(0 0 0 3%);
  }
  .flag::before {
    content: '';
    display: block;
    width: 2400%;
    height: 100%;
    background: url(/flag.webp) 0 0 / 100% 100% no-repeat;
    animation: flutter 1.5s steps(24) infinite;
  }
  .login :global(.sea) {
    position: absolute;
    z-index: -2;
    inset: 0;
    width: 100%;
    height: 100%;
    pointer-events: none;
  }
  @keyframes bob{from{transform:translateY(-6px)}to{transform:translateY(5px)}}
  .shade{position:absolute;inset:0;width:100%;height:100%;overflow:visible;fill:#123f7a;fill-opacity:.42}
  :global(.foam-trail){position:absolute;left:-62%;top:14.735%;width:140%;height:87.328%;pointer-events:none}
  .glitter{position:absolute;inset:34% -22% -30% -8%;background:url("data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 600 600'%3E%3Cg fill='%23e9fffb'%3E%3Ccircle cx='273' cy='363' r='1.0'/%3E%3Ccircle cx='416' cy='368' r='1.6'/%3E%3Ccircle cx='100' cy='163' r='1.3'/%3E%3Ccircle cx='408' cy='331' r='1.0'/%3E%3Ccircle cx='307' cy='457' r='1.0'/%3E%3Ccircle cx='325' cy='243' r='1.3'/%3E%3Ccircle cx='205' cy='179' r='1.0'/%3E%3Ccircle cx='206' cy='241' r='1.3'/%3E%3Ccircle cx='498' cy='371' r='1.6'/%3E%3Ccircle cx='185' cy='375' r='1.6'/%3E%3Ccircle cx='152' cy='230' r='1.0'/%3E%3Ccircle cx='169' cy='212' r='1.6'/%3E%3Ccircle cx='435' cy='413' r='1.0'/%3E%3Ccircle cx='209' cy='200' r='2.4'/%3E%3Ccircle cx='320' cy='162' r='2.4'/%3E%3Ccircle cx='248' cy='372' r='1.3'/%3E%3Ccircle cx='275' cy='211' r='1.6'/%3E%3Ccircle cx='88' cy='259' r='2.4'/%3E%3Ccircle cx='380' cy='387' r='1.6'/%3E%3Ccircle cx='370' cy='418' r='1.0'/%3E%3Ccircle cx='341' cy='288' r='1.6'/%3E%3Ccircle cx='247' cy='397' r='2.4'/%3E%3Ccircle cx='198' cy='233' r='1.0'/%3E%3Ccircle cx='411' cy='251' r='1.0'/%3E%3Ccircle cx='451' cy='372' r='2.4'/%3E%3Ccircle cx='277' cy='420' r='1.6'/%3E%3Ccircle cx='415' cy='319' r='1.3'/%3E%3Ccircle cx='206' cy='206' r='1.3'/%3E%3Ccircle cx='306' cy='234' r='1.3'/%3E%3Ccircle cx='112' cy='466' r='2.4'/%3E%3Ccircle cx='400' cy='366' r='1.6'/%3E%3Ccircle cx='444' cy='145' r='1.6'/%3E%3Ccircle cx='257' cy='188' r='1.3'/%3E%3Ccircle cx='338' cy='363' r='1.3'/%3E%3Ccircle cx='291' cy='283' r='1.3'/%3E%3Ccircle cx='299' cy='311' r='2.4'/%3E%3Ccircle cx='159' cy='263' r='1.6'/%3E%3Ccircle cx='453' cy='244' r='1.0'/%3E%3Ccircle cx='95' cy='368' r='2.4'/%3E%3Ccircle cx='215' cy='374' r='2.4'/%3E%3Ccircle cx='274' cy='266' r='1.0'/%3E%3Ccircle cx='412' cy='287' r='1.0'/%3E%3Ccircle cx='281' cy='334' r='1.0'/%3E%3Ccircle cx='181' cy='236' r='1.6'/%3E%3Ccircle cx='269' cy='268' r='1.3'/%3E%3Ccircle cx='255' cy='253' r='1.6'/%3E%3Ccircle cx='437' cy='253' r='2.4'/%3E%3Ccircle cx='446' cy='469' r='2.4'/%3E%3Ccircle cx='209' cy='313' r='1.3'/%3E%3Ccircle cx='377' cy='368' r='1.6'/%3E%3Ccircle cx='140' cy='325' r='1.0'/%3E%3Ccircle cx='196' cy='446' r='1.0'/%3E%3Ccircle cx='304' cy='194' r='1.0'/%3E%3Ccircle cx='272' cy='208' r='1.6'/%3E%3Ccircle cx='382' cy='236' r='1.3'/%3E%3Ccircle cx='121' cy='255' r='1.6'/%3E%3Ccircle cx='205' cy='169' r='1.3'/%3E%3Ccircle cx='366' cy='83' r='1.3'/%3E%3Ccircle cx='337' cy='438' r='1.0'/%3E%3Ccircle cx='485' cy='285' r='2.4'/%3E%3Ccircle cx='290' cy='491' r='1.6'/%3E%3Ccircle cx='66' cy='395' r='1.6'/%3E%3Ccircle cx='396' cy='266' r='1.3'/%3E%3Ccircle cx='394' cy='384' r='1.6'/%3E%3Ccircle cx='341' cy='467' r='1.0'/%3E%3Ccircle cx='148' cy='323' r='1.0'/%3E%3Ccircle cx='326' cy='245' r='2.4'/%3E%3Ccircle cx='335' cy='96' r='2.4'/%3E%3Ccircle cx='385' cy='214' r='1.6'/%3E%3Ccircle cx='517' cy='456' r='2.4'/%3E%3Ccircle cx='131' cy='347' r='1.0'/%3E%3Ccircle cx='289' cy='224' r='1.3'/%3E%3Ccircle cx='438' cy='328' r='2.4'/%3E%3Ccircle cx='320' cy='234' r='2.4'/%3E%3Ccircle cx='246' cy='203' r='1.3'/%3E%3Ccircle cx='486' cy='330' r='1.0'/%3E%3Ccircle cx='58' cy='251' r='2.4'/%3E%3Ccircle cx='368' cy='293' r='1.3'/%3E%3Ccircle cx='371' cy='315' r='1.3'/%3E%3Ccircle cx='308' cy='189' r='2.4'/%3E%3Ccircle cx='318' cy='261' r='1.6'/%3E%3Ccircle cx='423' cy='189' r='2.4'/%3E%3Ccircle cx='400' cy='73' r='1.3'/%3E%3Ccircle cx='174' cy='269' r='1.0'/%3E%3Ccircle cx='426' cy='144' r='1.0'/%3E%3Ccircle cx='309' cy='229' r='1.3'/%3E%3Ccircle cx='133' cy='333' r='1.0'/%3E%3Ccircle cx='241' cy='434' r='2.4'/%3E%3Ccircle cx='310' cy='242' r='1.0'/%3E%3Ccircle cx='300' cy='400' r='1.0'/%3E%3Ccircle cx='165' cy='292' r='1.0'/%3E%3Ccircle cx='164' cy='360' r='1.3'/%3E%3C/g%3E%3C/svg%3E") center/100% 100% no-repeat}
  .glitter+.glitter{background-image:url("data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 600 600'%3E%3Cg fill='%23e9fffb'%3E%3Ccircle cx='259' cy='171' r='2.4'/%3E%3Ccircle cx='220' cy='295' r='1.6'/%3E%3Ccircle cx='496' cy='176' r='1.3'/%3E%3Ccircle cx='330' cy='242' r='1.0'/%3E%3Ccircle cx='228' cy='368' r='1.3'/%3E%3Ccircle cx='234' cy='337' r='1.6'/%3E%3Ccircle cx='347' cy='39' r='1.3'/%3E%3Ccircle cx='440' cy='233' r='1.6'/%3E%3Ccircle cx='435' cy='502' r='2.4'/%3E%3Ccircle cx='202' cy='386' r='1.3'/%3E%3Ccircle cx='358' cy='412' r='2.4'/%3E%3Ccircle cx='263' cy='369' r='1.6'/%3E%3Ccircle cx='383' cy='365' r='1.6'/%3E%3Ccircle cx='193' cy='255' r='1.0'/%3E%3Ccircle cx='205' cy='400' r='1.6'/%3E%3Ccircle cx='261' cy='296' r='1.3'/%3E%3Ccircle cx='348' cy='289' r='1.6'/%3E%3Ccircle cx='268' cy='569' r='1.3'/%3E%3Ccircle cx='292' cy='365' r='2.4'/%3E%3Ccircle cx='392' cy='147' r='1.6'/%3E%3Ccircle cx='191' cy='386' r='2.4'/%3E%3Ccircle cx='286' cy='248' r='1.0'/%3E%3Ccircle cx='320' cy='224' r='1.0'/%3E%3Ccircle cx='297' cy='322' r='1.0'/%3E%3Ccircle cx='313' cy='250' r='1.3'/%3E%3Ccircle cx='491' cy='401' r='2.4'/%3E%3Ccircle cx='97' cy='437' r='1.3'/%3E%3Ccircle cx='459' cy='352' r='1.0'/%3E%3Ccircle cx='380' cy='281' r='1.3'/%3E%3Ccircle cx='327' cy='403' r='1.6'/%3E%3Ccircle cx='230' cy='283' r='2.4'/%3E%3Ccircle cx='234' cy='299' r='1.6'/%3E%3Ccircle cx='319' cy='305' r='1.3'/%3E%3Ccircle cx='221' cy='291' r='2.4'/%3E%3Ccircle cx='452' cy='443' r='2.4'/%3E%3Ccircle cx='226' cy='169' r='2.4'/%3E%3Ccircle cx='388' cy='280' r='1.3'/%3E%3Ccircle cx='395' cy='287' r='1.3'/%3E%3Ccircle cx='219' cy='365' r='1.0'/%3E%3Ccircle cx='309' cy='281' r='1.6'/%3E%3Ccircle cx='267' cy='317' r='2.4'/%3E%3Ccircle cx='407' cy='164' r='1.6'/%3E%3Ccircle cx='168' cy='188' r='1.0'/%3E%3Ccircle cx='240' cy='318' r='2.4'/%3E%3Ccircle cx='399' cy='302' r='1.6'/%3E%3Ccircle cx='430' cy='273' r='1.3'/%3E%3Ccircle cx='512' cy='355' r='1.3'/%3E%3Ccircle cx='296' cy='304' r='2.4'/%3E%3Ccircle cx='373' cy='350' r='1.3'/%3E%3Ccircle cx='302' cy='516' r='1.0'/%3E%3Ccircle cx='295' cy='353' r='2.4'/%3E%3Ccircle cx='210' cy='235' r='1.6'/%3E%3Ccircle cx='274' cy='385' r='1.3'/%3E%3Ccircle cx='208' cy='134' r='2.4'/%3E%3Ccircle cx='315' cy='101' r='2.4'/%3E%3Ccircle cx='399' cy='461' r='1.3'/%3E%3Ccircle cx='491' cy='364' r='2.4'/%3E%3Ccircle cx='280' cy='72' r='1.3'/%3E%3Ccircle cx='448' cy='187' r='1.0'/%3E%3Ccircle cx='364' cy='153' r='1.3'/%3E%3Ccircle cx='326' cy='318' r='1.6'/%3E%3Ccircle cx='398' cy='269' r='2.4'/%3E%3Ccircle cx='162' cy='236' r='1.3'/%3E%3Ccircle cx='291' cy='300' r='1.0'/%3E%3Ccircle cx='298' cy='152' r='1.0'/%3E%3Ccircle cx='279' cy='261' r='2.4'/%3E%3Ccircle cx='299' cy='349' r='1.6'/%3E%3Ccircle cx='316' cy='509' r='1.3'/%3E%3Ccircle cx='196' cy='304' r='2.4'/%3E%3Ccircle cx='373' cy='245' r='1.0'/%3E%3Ccircle cx='188' cy='179' r='1.0'/%3E%3Ccircle cx='223' cy='234' r='1.6'/%3E%3Ccircle cx='259' cy='253' r='2.4'/%3E%3Ccircle cx='377' cy='336' r='1.0'/%3E%3Ccircle cx='244' cy='124' r='1.6'/%3E%3Ccircle cx='277' cy='200' r='2.4'/%3E%3Ccircle cx='248' cy='313' r='1.3'/%3E%3Ccircle cx='283' cy='349' r='2.4'/%3E%3Ccircle cx='415' cy='315' r='2.4'/%3E%3Ccircle cx='403' cy='295' r='1.3'/%3E%3Ccircle cx='340' cy='324' r='1.6'/%3E%3Ccircle cx='353' cy='280' r='1.6'/%3E%3Ccircle cx='424' cy='172' r='1.3'/%3E%3Ccircle cx='85' cy='303' r='2.4'/%3E%3Ccircle cx='308' cy='301' r='2.4'/%3E%3Ccircle cx='255' cy='184' r='1.3'/%3E%3Ccircle cx='211' cy='361' r='1.0'/%3E%3Ccircle cx='303' cy='293' r='1.6'/%3E%3Ccircle cx='328' cy='246' r='1.3'/%3E%3Ccircle cx='247' cy='38' r='1.6'/%3E%3Ccircle cx='299' cy='345' r='2.4'/%3E%3C/g%3E%3C/svg%3E");opacity:.35}
  .glitter { animation: glint 1.1s steps(3) infinite alternate; }
  .glitter + .glitter { animation-delay: -1.1s; }
  @keyframes glint{from{opacity:1}to{opacity:.15}}
  @keyframes flutter { to { transform: translateX(-100%); } }
  .login form {
    width: 100%;
    max-width: 420px;
    padding: 32px;
    gap: 22px;
    border-radius: var(--r-card);
    border-color: var(--edge);
    box-shadow: var(--shadow-lg);
  }
  .brand {
    padding: 0;
  }
  .tabs {
    display: grid;
    grid-template-columns: 1fr 1fr;
  }
  .fields {
    grid-template-columns: 1fr;
    align-content: start;
    min-height: 146px;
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
    font-size: var(--text-md);
    color: var(--muted);
  }
  .panel-foot {
    flex-direction: column-reverse;
    align-items: stretch;
    padding: 0;
    border: 0;
  }
  .panel-foot .primary,
  .sso {
    height: 44px;
  }
  .sso {
    text-decoration: none;
  }
  @media (max-width: 860px) {
    .login {
      flex-direction: column;
      gap: 20px;
    }
    .vessel {
      order: 0;
      width: min(230px, 24vh);
    }
  }
</style>
