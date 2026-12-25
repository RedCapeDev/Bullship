type Point = [number, number]
type Heading = { crest: Point; back: Point; speed: number }
type Area = { left: number; right: number; top: number; bottom: number }
type Drop = { along: number; path: number; size: number; delay: number }
type Wavelet = {
  x: number; y: number; length: number; age: number; heading: Heading; life: number
  leftRise: number; rightRise: number; phase: number; thickness: number; drops: Drop[]
}
type IsBusy = (x: number, y: number, lengthPx: number) => boolean
type Sea = { width: number; height: number; dryAreas: Area[]; wavelets: Wavelet[]; heading: Heading; isBusy: IsBusy }
type Dot = { x: number; y: number; radius: number }
type Puff = { start: number; billow: number; size: number; side: number; hasLine: boolean }
type PlacedPuff = Dot & { stretch: number; hasLine: boolean }
type Spray = { origin: number; life: number; phase: number; reach: number; hop: number; size: number }
type Fleck = { start: number; across: number; size: number }
type Arc = { start: number; weight: number; bulge: number; sweep: number; reach: number }
type Pen = CanvasRenderingContext2D

const isMoving = !matchMedia('(prefers-reduced-motion: reduce)').matches

const areaPerWaveletPx = 60000
const strokeSteps = 14
const troughAt = .58
const longestLifeSeconds = 2.7
const longestDropPathPx = 26
const shipHeading: Heading = {crest: [.87, -.5], back: [-.87, -.5], speed: 34}
const between = (low: number, high: number) => low + Math.random() * (high - low)
const smooth = (value: number) => {
  const t = Math.min(1, Math.max(0, value))
  return t * t * (3 - 2 * t)
}
const dryContent = 'form'
const dryMarginPx = 20
const waveletGapPx = 34
function findDryAreas(host: HTMLElement, canvas: HTMLCanvasElement): Area[] {
  const sea = canvas.getBoundingClientRect()
  return [...host.querySelectorAll(dryContent)].map(element => {
    const area = element.getBoundingClientRect()
    return {
      left: area.left - sea.left - dryMarginPx, right: area.right - sea.left + dryMarginPx,
      top: area.top - sea.top - dryMarginPx, bottom: area.bottom - sea.top + dryMarginPx,
    }
  })
}
function findOpenWater({width, height, dryAreas, wavelets, heading, isBusy}: Sea, length: number) {
  const [crestX, crestY] = heading.crest
  const [backX, backY] = heading.back
  const passed = Math.max(0, heading.speed) * longestLifeSeconds + longestDropPathPx
  const reach = length * crestX
  const left = passed * backX
  const top = length * crestY + passed * backY
  for (let attempt = 0; attempt < 12; attempt++) {
    const x = between(-length, width)
    const y = between(0, height)
    const isDry = dryAreas.some(area => x + reach > area.left && x + left < area.right && y > area.top && y + top < area.bottom)
    const isTaken = wavelets.some(other =>
      Math.abs(other.y - y) < waveletGapPx && x < other.x + other.length + waveletGapPx && other.x < x + reach + waveletGapPx)
    if (!isDry && !isTaken && !isBusy(x, y, length)) return {x, y}
  }
  return {x: -2 * reach, y: 0}
}
function newWavelet(sea: Sea, age = between(-1.6, 0)): Wavelet {
  const length = between(38, 78)
  return {
    ...findOpenWater(sea, length), length, age, heading: sea.heading,
    life: between(1.7, longestLifeSeconds), leftRise: between(.1, .16), rightRise: between(.13, .22),
    phase: between(0, 6.28), thickness: between(.75, 1.15),
    drops: Array.from({length: Math.round(between(3, 7))}, () => ({
      along: between(.05, .95), path: between(6, longestDropPathPx), size: between(.6, 1.5), delay: between(.2, 1.1),
    })),
  }
}
function findStrokes({age, life}: Wavelet): Point[] {
  const joined = smooth(age / .5)
  if (joined < 1) {
    return [[.17, .17], [.5, .16], [.83, .17]].map(([middle, reach]) => {
      const half = reach * (.25 + .75 * joined)
      return [middle - half, middle + half]
    })
  }
  const gone = smooth((age - life * .4) / (life * .6))
  return [[gone * troughAt, 1 - gone * (1 - troughAt)]]
}
function floatPoint({x, y, length, age, heading}: Wavelet, along: number, lift: number): Point {
  const [crestX, crestY] = heading.crest
  const [backX, backY] = heading.back
  const passed = age * heading.speed + lift
  return [x + along * length * crestX + passed * backX, y + along * length * crestY + passed * backY]
}
function traceWavelet(wavelet: Wavelet, along: number) {
  const rise = along < troughAt
    ? wavelet.leftRise * ((troughAt - along) / troughAt) ** 2
    : wavelet.rightRise * ((along - troughAt) / (1 - troughAt)) ** 2
  const ripple = .009 * Math.sin(along * 20 + wavelet.phase + wavelet.age * 4)
  return floatPoint(wavelet, along, (rise + ripple) * wavelet.length)
}
function drawDrops(context: Pen, wavelet: Wavelet) {
  for (const {along, path, size, delay} of wavelet.drops) {
    const share = (wavelet.age - delay) / (wavelet.life - delay)
    if (share <= 0 || share >= 1) continue
    const [x, y] = floatPoint(wavelet, along, path * Math.sqrt(share))
    const radius = size * Math.sin(Math.PI * share)
    context.moveTo(x + radius, y)
    context.arc(x, y, radius, 0, 6.29)
  }
}
function drawWavelet(context: Pen, wavelet: Wavelet) {
  if (wavelet.age <= 0) return
  for (const [from, to] of findStrokes(wavelet)) {
    if ((to - from) * wavelet.length < 1.5) continue
    const upper: Point[] = []
    const lower: Point[] = []
    for (let step = 0; step <= strokeSteps; step++) {
      const share = step / strokeSteps
      const [x, y] = traceWavelet(wavelet, from + (to - from) * share)
      const half = wavelet.thickness * Math.sin(Math.PI * share) ** .45
      upper.push([x, y - half])
      lower.unshift([x, y + half])
    }
    context.moveTo(...upper[0])
    for (const point of [...upper, ...lower]) context.lineTo(...point)
  }
}
function createCanvas(className: string) {
  const canvas = document.createElement('canvas')
  canvas.className = className
  canvas.setAttribute('aria-hidden', 'true')
  return canvas
}
function openPen(canvas: HTMLCanvasElement): Pen {
  const context = canvas.getContext('2d')
  if (!context) throw new Error('The browser has no 2D canvas, so the sea cannot be drawn')
  return context
}
function animateWhileVisible(canvas: HTMLCanvasElement, advance: (seconds: number) => void) {
  if (!isMoving) return () => {}
  let frame = 0
  let lastMs = 0
  function tick(nowMs: number) {
    frame = requestAnimationFrame(tick)
    const seconds = Math.min(.05, (nowMs - lastMs) / 1000)
    lastMs = nowMs
    advance(seconds)
  }
  const visibility = new IntersectionObserver(([entry]) => {
    cancelAnimationFrame(frame)
    if (entry.isIntersecting) frame = requestAnimationFrame(tick)
  })
  visibility.observe(canvas)
  return () => {
    visibility.disconnect()
    cancelAnimationFrame(frame)
  }
}
function startSea(host: HTMLElement, heading: Heading, isBusy: IsBusy) {
  const canvas = createCanvas('sea')
  host.prepend(canvas)
  const context = openPen(canvas)
  let sea: Sea = {width: 0, height: 0, dryAreas: [], wavelets: [], heading, isBusy}
  function draw() {
    context.clearRect(0, 0, sea.width, sea.height)
    context.beginPath()
    sea.wavelets.forEach(wavelet => {
      drawWavelet(context, wavelet)
      drawDrops(context, wavelet)
    })
    context.fill()
  }
  function fill() {
    const scale = Math.min(2, devicePixelRatio)
    sea = {width: canvas.clientWidth, height: canvas.clientHeight, dryAreas: findDryAreas(host, canvas), wavelets: [], heading, isBusy}
    canvas.width = sea.width * scale
    canvas.height = sea.height * scale
    context.scale(scale, scale)
    context.fillStyle = '#d6f6f2'
    const count = Math.min(70, Math.round(sea.width * sea.height / areaPerWaveletPx))
    while (sea.wavelets.length < count) sea.wavelets.push(newWavelet(sea, between(-.6, 1.6)))
    draw()
  }
  const size = new ResizeObserver(fill)
  size.observe(canvas)
  const stop = animateWhileVisible(canvas, seconds => {
    sea.wavelets.forEach((wavelet, index) => {
      wavelet.age += seconds
      if (wavelet.age > wavelet.life) sea.wavelets[index] = newWavelet(sea)
    })
    draw()
  })
  return () => {
    size.disconnect()
    stop()
    canvas.remove()
  }
}

const wakeView = {left: -620, top: 150, width: 1400, height: 889}
const waterline: Point[] = [[668, 910], [618, 927], [560, 931], [500, 920], [440, 895], [320, 828], [200, 757], [84, 684]]
const longestWake = 720
const wakeAngle = .52
const wakeWidth = 170
const wakeSpread = .09
const foamSpeed = 74
const arcSpacing = 98
const wakeMargin = 70
const hullLength = waterline.slice(1).reduce((sum, [x, y], index) =>
  sum + Math.hypot(x - waterline[index][0], y - waterline[index][1]), 0)
function onWater(back: number, across: number): Point {
  return [84 - .87 * back + .87 * across, 684 - .5 * back - .5 * across]
}
function alongHull(distance: number): Point {
  let rest = distance
  for (let index = 1; index < waterline.length; index++) {
    const [fromX, fromY] = waterline[index - 1]
    const [toX, toY] = waterline[index]
    const span = Math.hypot(toX - fromX, toY - fromY)
    if (rest < span) return [fromX + (toX - fromX) * rest / span, fromY + (toY - fromY) * rest / span]
    rest -= span
  }
  return onWater(rest, -wakeSpread * rest)
}
function newPuffs(length: number, spacing: number): Puff[] {
  return Array.from({length: Math.round(length / spacing)}, (_, index) => {
    const start = index * spacing
    const billow = .3 * (1 + Math.sin(start * .055)) + .2 * (1 + Math.sin(start * .024 + 2))
    return {start, billow, size: .4 + billow * between(.7, 1.1), side: between(-.6, .6), hasLine: index % 7 === 0}
  })
}
function fadeWake(back: number, wakeLength: number) {
  return Math.max(0, 1 - back / wakeLength)
}
function placeWakePuff({billow, size, side, hasLine}: Puff, back: number, across: number, wakeLength: number): PlacedPuff {
  const fade = fadeWake(back, wakeLength)
  const [x, y] = onWater(back, across)
  const whole = smooth((billow + fade * 1.5 - .55) / .3)
  const radius = size * (3 + 25 * fade ** 1.4) * whole
  return {x, y: y + side * radius, radius, stretch: 1 + 2.4 * (1 - fade) ** 1.5, hasLine: hasLine && radius > 17}
}
function placeNearPuff(puff: Puff, seconds: number, wakeLength: number): PlacedPuff {
  const distance = (puff.start + seconds * foamSpeed) % (hullLength + wakeLength)
  const back = distance - hullLength
  if (back > 0) return placeWakePuff(puff, back, -wakeSpread * back, wakeLength)
  const [x, y] = alongHull(distance)
  const radius = puff.size * (13 + 15 * smooth(distance / 260)) * smooth(distance / 30)
  const outward = radius * (.3 + .5 * puff.side)
  return {x: x - .5 * outward, y: y + .87 * outward, radius, stretch: 1, hasLine: puff.hasLine && radius > 17}
}
function placeFarPuff(puff: Puff, seconds: number, wakeLength: number) {
  const back = (puff.start + seconds * foamSpeed) % wakeLength
  return placeWakePuff(puff, back, wakeWidth + wakeSpread * back, wakeLength)
}
function newSpray(count: number): Spray[] {
  return Array.from({length: count}, () => ({
    origin: Math.random() ** 1.4, life: between(.9, 1.7), phase: Math.random(),
    reach: between(24, 120), hop: between(8, 60), size: between(1.8, 5.8),
  }))
}
function newFlecks(count: number): Fleck[] {
  return Array.from({length: count}, () => ({start: Math.random(), across: Math.random(), size: between(1.4, 4.4)}))
}
function drawDots(context: Pen, dots: Dot[]) {
  context.beginPath()
  for (const {x, y, radius} of dots) {
    if (radius < .3) continue
    context.moveTo(x + radius, y)
    context.arc(x, y, radius, 0, 6.29)
  }
  context.fill()
}
function placeSpray({origin, life, phase, reach, hop, size}: Spray, seconds: number, wakeLength: number): Dot {
  const cycles = seconds / life + phase
  const share = cycles % 1
  const shifted = (origin + Math.floor(cycles) * .381) % 1
  const from = shifted * (hullLength + wakeLength * .5)
  const [x, y] = alongHull(from + share * life * foamSpeed)
  const outward = reach * Math.sqrt(share)
  return {
    x: x - .87 * outward, y: y + .5 * outward - hop * 4 * share * (1 - share),
    radius: size * Math.sin(Math.PI * share) ** .6,
  }
}
function placeFleck({start, across, size}: Fleck, seconds: number, wakeLength: number): Dot {
  const back = (start * wakeLength + seconds * foamSpeed) % wakeLength
  const [x, y] = onWater(back, across * (wakeWidth + 2 * wakeSpread * back) - wakeSpread * back)
  return {x, y, radius: size * smooth(back / 40) * smooth((wakeLength - back) / 200)}
}
function drawPuffs(context: Pen, puffs: PlacedPuff[]) {
  context.beginPath()
  for (const {x, y, radius, stretch} of puffs) {
    if (radius < .6) continue
    const angle = stretch > 1 ? wakeAngle : 0
    context.moveTo(x + Math.cos(angle) * radius * stretch, y + Math.sin(angle) * radius * stretch)
    context.ellipse(x, y, radius * stretch, radius * .88 / Math.sqrt(stretch), angle, 0, 6.29)
  }
  context.fill()
  context.beginPath()
  for (const {x, y, radius, hasLine} of puffs) {
    if (!hasLine) continue
    context.moveTo(x + Math.cos(.1) * radius * .72, y + Math.sin(.1) * radius * .62)
    context.ellipse(x, y, radius * .72, radius * .62, 0, .1, 2)
  }
  context.stroke()
}
function newArcs(wakeLength: number): Arc[] {
  const count = Math.round(wakeLength / arcSpacing)
  return Array.from({length: count}, (_, index) => ({
    start: (index + between(-.18, .18)) * wakeLength / count,
    weight: between(.75, 1.2), bulge: between(38, 60), sweep: between(80, 125), reach: between(.82, 1),
  }))
}
function drawArc(context: Pen, {start, weight, bulge, sweep, reach}: Arc, seconds: number, wakeLength: number) {
  const back = (start + wakeLength + seconds * foamSpeed) % wakeLength
  const strength = weight * fadeWake(back + 30, wakeLength) ** .8 * smooth(back / 60)
  if (strength < .03) return
  const width = (wakeWidth + 2 * wakeSpread * back) * reach
  const front: Point[] = []
  const rear: Point[] = []
  for (let step = 0; step <= 20; step++) {
    const share = step / 20
    const across = -wakeSpread * back + width * share
    const bend = bulge * Math.sin(Math.PI * share ** .7) - sweep * share ** 2.2
    const half = 17 * strength * Math.sin(Math.PI * share ** .6) ** .8 * (1 - .75 * share)
    front.push(onWater(back + bend - half, across))
    rear.unshift(onWater(back + bend + half, across))
  }
  context.moveTo(...front[0])
  for (const point of [...front, ...rear]) context.lineTo(...point)
}
function isOnShipPath(vessel: HTMLElement, host: HTMLElement, x: number, y: number, lengthPx: number) {
  const ship = vessel.getBoundingClientRect()
  const water = host.getBoundingClientRect()
  const unitPx = ship.width / 1000
  const right = ((x + water.left - ship.left) / unitPx - 84) / .87
  const down = ((y + water.top - ship.top) / unitPx - 684) / .5
  const back = -(right + down) / 2
  const across = (right - down) / 2
  const passed = (shipHeading.speed * longestLifeSeconds + longestDropPathPx) / unitPx
  const isAlong = back + passed > -hullLength && back < longestWake + wakeMargin
  const spread = wakeSpread * Math.max(0, back + passed)
  return isAlong && across + lengthPx / unitPx > -spread - wakeMargin && across < wakeWidth + spread + wakeMargin
}
function startWake(hull: HTMLElement) {
  const behind = createCanvas('foam-trail')
  const inFront = createCanvas('foam-trail')
  hull.before(behind)
  hull.after(inFront)
  const back = openPen(behind)
  const front = openPen(inFront)
  const contexts = [back, front]
  const length = longestWake
  const arcs = newArcs(length)
  const nearPuffs = newPuffs(hullLength + length, 9)
  const farPuffs = newPuffs(length, 9)
  const flecks = newFlecks(Math.round(length / 9))
  const spray = newSpray(190)
  let seconds = 0
  function draw() {
    contexts.forEach(context => context.clearRect(wakeView.left, wakeView.top, wakeView.width, wakeView.height))
    back.beginPath()
    arcs.forEach(arc => drawArc(back, arc, seconds, length))
    back.fill()
    drawPuffs(back, farPuffs.map(puff => placeFarPuff(puff, seconds, length)))
    drawDots(back, flecks.map(fleck => placeFleck(fleck, seconds, length)))
    drawPuffs(front, nearPuffs.map(puff => placeNearPuff(puff, seconds, length)))
    drawDots(front, spray.map(drop => placeSpray(drop, seconds, length)))
  }
  const size = new ResizeObserver(() => {
    const scale = behind.clientWidth * Math.min(2, devicePixelRatio) / wakeView.width
    contexts.forEach(context => {
      context.canvas.width = wakeView.width * scale
      context.canvas.height = wakeView.height * scale
      context.scale(scale, scale)
      context.translate(-wakeView.left, -wakeView.top)
      context.fillStyle = 'white'
      context.strokeStyle = '#9fc4e2'
      context.lineWidth = 2
      context.lineCap = 'round'
    })
    draw()
  })
  size.observe(behind)
  const stop = animateWhileVisible(behind, elapsed => {
    seconds += elapsed
    draw()
  })
  return () => {
    size.disconnect()
    stop()
    behind.remove()
    inFront.remove()
  }
}

export function sail(host: HTMLElement) {
  const vessel = host.querySelector<HTMLElement>('.vessel')
  const hull = host.querySelector<HTMLElement>('.hull')
  if (!vessel || !hull) throw new Error('The sea needs a .vessel with a .hull inside its host')
  const stopWake = startWake(hull)
  const stopSea = startSea(host, shipHeading, (x, y, lengthPx) => isOnShipPath(vessel, host, x, y, lengthPx))
  return () => {
    stopWake()
    stopSea()
  }
}
