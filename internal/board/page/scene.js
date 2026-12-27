// The moving pictures. Every canvas counts in pixels of its own, each scale times larger on the page.
import { cartWidth, drawCart, images, mostCrates } from './sprites.js'

const scale = 4
const laneScale = 3

const skies = {
  dawn: { bands: ['#5b5f97', '#8d78a8', '#c98fa3', '#f0ac94', '#fbd3a0'], far: '#5a7f7a', near: '#3f7f5a', clouds: 0.4, ink: '#fff3d6', shadow: '#2a1b22' },
  day: { bands: ['#4d9de0', '#63aee8', '#7cc0ef', '#9ad2f4', '#bfe5f7'], far: '#6fae8a', near: '#4a9660', clouds: 0.85, ink: '#2a1b22', shadow: 'transparent' },
  dusk: { bands: ['#3f3f74', '#6a4c86', '#a3567f', '#d8705f', '#f4a259'], far: '#4f5f6e', near: '#33694f', clouds: 0.3, ink: '#fff3d6', shadow: '#2a1b22' },
  night: { bands: ['#14172e', '#1a1f3d', '#22294d', '#2c3560', '#384372'], far: '#263a55', near: '#24523f', clouds: 0.25, ink: '#fff3d6', shadow: '#2a1b22' },
}

function phaseOf(hour) {
  if (hour < 5 || hour >= 21) return 'night'
  if (hour < 8) return 'dawn'
  return hour < 17 ? 'day' : 'dusk'
}

// fit gives a canvas as many pixels as its place on the page takes, and clears it.
function fit(canvas, size, height) {
  const width = Math.ceil(canvas.clientWidth / size)
  const tall = height ?? Math.ceil(canvas.clientHeight / size)
  if (canvas.width !== width || canvas.height !== tall) {
    canvas.width = width
    canvas.height = tall
    if (height) canvas.style.height = `${tall * size}px`
  }
  const brush = canvas.getContext('2d')
  brush.clearRect(0, 0, width, tall)
  return brush
}

// scatter gives the same numbers from 0 to 1 every time, for things strewn about.
function scatter(seed) {
  const value = Math.sin(seed * 127.1) * 43758.5453
  return value - Math.floor(value)
}

// drawSky shows the hour, and the worker's house with the runs that wait in line before it.
export function drawSky(canvas, beat, busy, waiting) {
  const now = new Date()
  const phase = phaseOf(now.getHours())
  const sky = skies[phase]
  const brush = fit(canvas, scale)
  const { width, height } = canvas
  const ground = height - 8
  sky.bands.forEach((color, at) => {
    const top = Math.round((ground / sky.bands.length) * at)
    brush.fillStyle = color
    brush.fillRect(0, top, width, height)
    // Every other pixel of the edge reaches up into the band above.
    if (at) for (let x = 0; x < width; x += 2) brush.fillRect(x, top - 1, 1, 1)
  })
  if (phase === 'night') {
    brush.fillStyle = '#fff6dd'
    for (let star = 0; star < width / 6; star++) {
      if ((beat + star * 5) % 40 > 2) brush.fillRect(Math.floor(scatter(star) * width), Math.floor(scatter(star + 0.5) * ground * 0.7), 1, 1)
    }
  }
  const dark = phase === 'night'
  // The sun crosses the sky from 5 to 21, the moon through the rest, both between the title and the meters.
  const hour = now.getHours() + now.getMinutes() / 60
  const way = dark ? ((hour + 3) % 24) / 8 : (hour - 5) / 16
  brush.drawImage(dark ? images.moon : images.sun, Math.round((0.28 + way * 0.26) * width), Math.round(ground * 0.62 - Math.sin(way * Math.PI) * ground * 0.5))
  for (let cloud = 0; cloud < 3 + width / 160; cloud++) {
    const drift = (scatter(cloud + 9) * (width + 40) + (beat / 8) * (0.4 + scatter(cloud) * 0.5)) % (width + 40)
    brush.globalAlpha = sky.clouds
    brush.drawImage(images.puff, Math.round(drift) - 20, Math.round(scatter(cloud + 3) * ground * 0.45) + 2)
  }
  brush.globalAlpha = 1
  hills(brush, width, ground, sky.far, 15, 0.035, 2)
  hills(brush, width, ground, sky.near, 7, 0.06, 5)
  const shed = Math.round(width * 0.8) - 13
  brush.fillStyle = '#2f7a45'
  brush.fillRect(0, ground, width, height)
  brush.drawImage(images.shed, shed, ground - images.shed.height + 2)
  if (busy) smoke(brush, shed + 5, ground - 14, beat)
  line(brush, shed - 3, ground + 4, beat, waiting)
  canvas.parentElement.style.setProperty('--sky-ink', sky.ink)
  canvas.parentElement.style.setProperty('--sky-shadow', sky.shadow)
}

function hills(brush, width, ground, color, high, often, seed) {
  brush.fillStyle = color
  for (let x = 0; x < width; x++) {
    const top = Math.round(high * (0.75 + 0.35 * Math.sin(x * often + seed) + 0.25 * Math.sin(x * often * 2.3 + seed * 2)))
    brush.fillRect(x, ground - top, 1, top)
  }
}

// line puts the next one to start closest to the house. The carts stay out of it when they don't all fit.
function line(brush, end, y, beat, waiting) {
  const animalWidth = 17
  const carts = waiting.length * (animalWidth + cartWidth + 3) <= end
  let x = end
  waiting.forEach((run, at) => {
    x -= animalWidth
    if (x < 0) return
    const picture = run.tired ? run.animal.asleep : run.animal.rest
    // Now and then one of them stretches.
    const up = !run.tired && (beat + at * 13) % 40 < 2 ? 1 : 0
    brush.drawImage(picture, x, y - picture.height - up)
    if (run.tired) snore(brush, x, y, beat, at)
    if (!carts) return
    x -= cartWidth + 1
    drawCart(brush, x, y, cratesFor(run.cores), run.color, 0)
    x -= 2
  })
}

function snore(brush, x, y, beat, seed) {
  const breath = Math.floor(beat / 3 + seed * 4) % 12
  if (breath >= 8) return
  brush.globalAlpha = 1 - breath / 9
  brush.drawImage(images.z, x + 14 + (breath % 2), y - 14 - breath)
  brush.globalAlpha = 1
}

const cratesFor = (cores) => Math.min(mostCrates, Math.max(1, Math.ceil(cores / 2)))

function smoke(brush, x, y, beat) {
  brush.fillStyle = '#fff6dd'
  for (let puff = 0; puff < 4; puff++) {
    const age = (beat / 2 + puff * 5) % 20
    brush.globalAlpha = Math.max(0, 0.8 - age / 24)
    const wide = 1 + Math.floor(age / 6)
    brush.fillRect(Math.round(x + age / 3 + Math.sin(age / 2)), Math.round(y - age), wide, wide)
  }
  brush.globalAlpha = 1
}

const laneHeight = 33
const ground = 28

function road(brush, width) {
  brush.fillStyle = '#c99a66'
  brush.fillRect(0, ground - 3, width, 7)
  brush.fillStyle = '#a87a4e'
  brush.fillRect(0, ground + 4, width, 1)
  for (let stone = 0; stone < width / 9; stone++) {
    brush.fillRect(Math.floor(scatter(stone) * width), ground - 2 + Math.floor(scatter(stone + 0.3) * 5), 2, 1)
  }
  brush.fillStyle = '#58a85a'
  for (let tuft = 0; tuft < width / 14; tuft++) {
    const x = Math.floor(scatter(tuft + 40) * width)
    brush.fillRect(x, ground - 5, 1, 2)
    brush.fillRect(x + 2, ground - 5, 1, 2)
  }
}

// drawLane shows a run as an animal that pulls its crates to the flag. It gets there when such a run
// usually ends, and waits before the flag when this one takes longer.
export function drawLane(canvas, beat, run) {
  const brush = fit(canvas, laneScale, laneHeight)
  const { width } = canvas
  road(brush, width)
  const flag = width - 16
  brush.drawImage(images.flag, flag, ground - 15)
  const animal = run.animal.steps[0]
  const long = cartWidth + 2 + animal.width
  const over = Boolean(run.outcome)
  const nearly = 0.96
  const way = run.outcome === 'passed' ? 1 : Math.min(run.done, nearly)
  const x = Math.round(2 + way * (flag - long - 3))
  const step = over ? 0 : beat % 2
  drawCart(brush, x, ground + 1, cratesFor(run.cores), run.color, step)
  const head = x + cartWidth + 2
  brush.fillStyle = '#2a1b22'
  brush.fillRect(x + cartWidth - 1, ground - 4, 4, 1)
  const jump = run.outcome === 'passed' && beat % 4 < 2 ? 3 : 0
  brush.drawImage(run.animal.steps[step], head, ground - animal.height + 1 - jump)
  if (run.outcome === 'passed') confetti(brush, head, beat)
  else if (over) rain(brush, head, beat)
  else if (run.late) brush.drawImage(images.drop, head + 4 - (beat % 3), ground - 16 + (beat % 3))
}

const party = ['#ffd95a', '#ff8166', '#7fdc6a', '#7cc4ff', '#e2578f']
function confetti(brush, x, beat) {
  for (let piece = 0; piece < 16; piece++) {
    brush.fillStyle = party[piece % party.length]
    brush.fillRect(Math.round(x - 14 + scatter(piece) * 44), Math.floor((scatter(piece + 0.7) * ground + beat) % ground), 1, 1)
  }
}

function rain(brush, x, beat) {
  brush.drawImage(images.cloud, x, 1)
  for (let drop = 0; drop < 5; drop++) brush.drawImage(images.drop, x + 2 + drop * 3, 7 + ((beat + drop * 2) % 5))
}

// drawIdle shows the animals asleep around a fire.
export function drawIdle(canvas, beat, animals) {
  const brush = fit(canvas, laneScale, laneHeight + 4)
  const { width } = canvas
  const low = laneHeight
  const middle = Math.round(width / 2)
  brush.drawImage(beat % 4 < 2 ? images.fireA : images.fireB, middle - 4, low - 8)
  animals.slice(0, Math.min(8, Math.floor(width / 24))).forEach((animal, at) => {
    const side = at % 2 ? 1 : -1
    const x = middle - 8 + side * (18 + Math.floor(at / 2) * 23)
    brush.drawImage(animal.asleep, x, low - animal.asleep.height)
    snore(brush, x, low, beat, at)
  })
}

// drawEdge cuts the grass from the ground below, with a root, a bone and some stones in it.
export function drawEdge(canvas) {
  if (canvas.width === Math.ceil(canvas.clientWidth / scale)) return
  const brush = fit(canvas, scale)
  brush.fillStyle = '#33231d'
  brush.fillRect(0, 0, canvas.width, canvas.height)
  for (let x = 0; x < canvas.width; x++) {
    const long = 2 + Math.floor(scatter(Math.floor(x / 2)) * 4)
    brush.fillStyle = '#2f7a45'
    brush.fillRect(x, 0, 1, long)
    brush.fillStyle = '#1f5a34'
    brush.fillRect(x, long, 1, 1)
  }
  brush.fillStyle = '#6b4a3a'
  for (let stone = 0; stone < canvas.width / 12; stone++) brush.fillRect(Math.floor(scatter(stone + 70) * canvas.width), 7, 2, 1)
}
