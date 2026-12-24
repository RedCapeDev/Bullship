<script lang="ts">
  let { values, width = 80, height = 20 }: { values: number[]; width?: number; height?: number } = $props()

  const total = $derived(values.reduce((sum, value) => sum + value, 0))
  const points = $derived.by(() => {
    const max = Math.max(0, ...values)
    if (values.length < 2 || max === 0) return `0,${height - 1} ${width},${height - 1}`
    return values
      .map((value, i) => `${((i / (values.length - 1)) * width).toFixed(1)},${(height - 1 - (value / max) * (height - 2)).toFixed(1)}`)
      .join(' ')
  })
</script>

<svg {width} {height} viewBox="0 0 {width} {height}" preserveAspectRatio="none" role="img" aria-label="{total} evaluations">
  <polyline {points} class:idle={total === 0} />
</svg>

<style>
  svg { display: block; max-width: 100%; overflow: visible; }
  polyline { fill: none; stroke: var(--sky); stroke-width: 1.5; stroke-linejoin: round; stroke-linecap: round; vector-effect: non-scaling-stroke; }
  .idle { stroke: var(--line-strong); }
</style>
