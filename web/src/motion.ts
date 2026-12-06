import { quintOut } from 'svelte/easing'
import { fade, fly, scale } from 'svelte/transition'

export const still = typeof matchMedia === 'function' && matchMedia('(prefers-reduced-motion: reduce)').matches
export const DUR = { fast: 120, base: 180, slow: 280, enter: 480 }
export const ms = (d: number) => (still ? 0 : d)

export const rise = (node: Element, { y = 6, delay = 0 } = {}) =>
  fly(node, { y, delay, duration: ms(DUR.base), easing: quintOut })
export const pop = (node: Element) => scale(node, { start: 0.98, duration: ms(DUR.base), easing: quintOut })
export const fadeIn = (node: Element) => fade(node, { duration: ms(DUR.base), easing: quintOut })
export const fadeOut = (node: Element) => fade(node, { duration: ms(DUR.fast) })
