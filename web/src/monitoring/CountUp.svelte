<script lang="ts">
  import { untrack } from 'svelte'
  import { Tween } from 'svelte/motion'
  import { cubicOut } from 'svelte/easing'
  import { maybe } from './format'
  import { DUR, ms } from '../motion'

  let { value, format }: { value: number | null | undefined; format: (v: number) => string } = $props()

  const ok = (v: number | null | undefined): v is number => v != null && Number.isFinite(v)
  const tween = new Tween(0, { easing: cubicOut })
  let counted = false

  $effect(() => {
    const v = value
    if (!ok(v)) return
    untrack(() => {
      tween.set(v, { duration: counted ? 0 : ms(DUR.enter) })
      counted = true
    })
  })
</script>

{maybe(ok(value) ? tween.current : value, format)}
