<script lang="ts">
  import { onMount } from 'svelte'
  import { fade } from 'svelte/transition'
  import { onPending } from './api'
  import { DUR, ms } from './motion'

  let shown = $state(false)
  let timer: ReturnType<typeof setTimeout> | undefined

  onMount(() => {
    const off = onPending((n) => {
      if (n > 0) {
        timer ??= setTimeout(() => (shown = true), 300)
        return
      }
      clearTimeout(timer)
      timer = undefined
      shown = false
    })
    return () => {
      off()
      clearTimeout(timer)
    }
  })
</script>

{#if shown}
  <div class="progress" role="progressbar" aria-label="Loading" out:fade={{ duration: ms(DUR.base) }}><i></i></div>
{/if}
