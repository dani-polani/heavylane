import { animalOf, images } from './sprites.js'
import { drawEdge, drawIdle, drawLane, drawSky } from './scene.js'

const $ = (id) => document.getElementById(id)
const second = 1e9

// The order keeps neighbours apart for color-blind eyes too. The page is dark, whatever the system says.
const projectColors = ['#3f97ea', '#e8742f', '#12ab8c', '#cf8f10', '#e2578f', '#3fae3c', '#9887ef', '#eb6263']
const otherColor = '#a8998c'

let live = null
let periods = null
let chosen = localStorage.getItem('period') ?? '7 days'
let showAll = false
const opened = new Set()

const place = (project) => live.projects.indexOf(project)
const colorOf = (project) => projectColors[place(project)] ?? otherColor

// element makes one with text or children in it. What the worker says is only ever text.
function element(tag, className, ...children) {
  const made = document.createElement(tag)
  if (className) made.className = className
  made.append(...children)
  return made
}

function picture(image, scale, className = '') {
  const canvas = element('canvas', className)
  canvas.width = image.width
  canvas.height = image.height
  canvas.style.width = `${image.width * scale}px`
  canvas.setAttribute('aria-hidden', 'true')
  canvas.getContext('2d').drawImage(image, 0, 0)
  return canvas
}

function time(seconds) {
  const whole = Math.max(0, Math.round(seconds))
  if (whole < 60) return `${whole}s`
  if (whole < 3600) return whole % 60 ? `${Math.floor(whole / 60)}m ${whole % 60}s` : `${whole / 60}m`
  const minutes = Math.round(whole / 60)
  return minutes % 60 && minutes < 6000 ? `${Math.floor(minutes / 60)}h ${minutes % 60}m` : `${Math.round(minutes / 60)}h`
}

function size(bytes) {
  const gigabytes = bytes / 2 ** 30
  return gigabytes < 1 ? `${Math.round(bytes / 2 ** 20)}M` : `${+gigabytes.toFixed(1)}G`
}

const count = (number, one, many = `${one}s`) => `${number} ${number === 1 ? one : many}`
const since = (moment) => (Date.now() - new Date(moment)) / 1000
const between = (from, to) => (new Date(to) - new Date(from)) / 1000
// A run called off before its start has the start of time for one.
const started = (run) => Boolean(run.started)

// clocks are the texts that change as time goes by.
let clocks = []
function clock(write) {
  const text = document.createTextNode(write())
  clocks.push([text, write])
  return text
}
function tick() {
  clocks = clocks.filter(([text]) => text.isConnected)
  for (const [text, write] of clocks) {
    const now = write()
    if (text.data !== now) text.data = now
  }
}

// once builds a part of the page again only when what it shows has changed.
const shown = new Map()
function once(id, data, build) {
  const key = JSON.stringify(data)
  if (shown.get(id) === key) return
  shown.set(id, key)
  build()
}

function projectName(name) {
  const dot = element('i', 'dot')
  dot.style.background = colorOf(name)
  return element('span', 'name', dot, name)
}

// The sky: what the worker has, and what is taken.

function showSummary() {
  const { running, waiting, problem, ready } = live
  const words = []
  if (running.length) words.push(`${count(running.length, 'check runs', 'checks run')}`)
  if (waiting.length) words.push(`${waiting.length} ${waiting.length === 1 ? 'waits' : 'wait'}`)
  let text = words.join(', ') || 'The queue is empty'
  if (waiting.length) text += `: ${[...new Set(waiting.map((run) => run.job.check))].join(', ')}`
  if (problem) text = 'No word from the worker'
  else if (!ready) text = 'Connecting to the worker'
  if ($('summary').textContent !== text) $('summary').textContent = text
  document.title = problem ? 'No worker · heavylane' : words.length ? `${words.join(', ')} · heavylane` : 'heavylane'
}

function showMeters() {
  const { host, running } = live
  $('meters').hidden = !host.cpus
  const cores = running.reduce((sum, run) => sum + run.cores, 0)
  const meter = (name, all, unit, of, write) => {
    const blocks = element('div', 'blocks')
    let taken = 0
    for (const run of running) {
      for (let end = Math.min(taken + of(run), all); taken < end; taken += unit) {
        const block = element('i')
        block.style.background = colorOf(run.job.project)
        blocks.append(block)
      }
    }
    for (let left = taken; left < all; left += unit) blocks.append(element('i', 'free'))
    const sum = running.reduce((total, run) => total + of(run), 0)
    return element('div', '', element('dt', '', element('span', '', name), element('span', '', write(sum))), element('dd', '', blocks))
  }
  const unit = 2 ** 30 * Math.max(1, Math.ceil(host.memory / 2 ** 30 / 32))
  $('meters').replaceChildren(
    meter('Cores', host.cpus, Math.max(1, Math.ceil(host.cpus / 32)), (run) => run.job.cpus,
      (sum) => (sum ? `${sum} of ${host.cpus} taken, ${cores.toFixed(1)} busy` : `${host.cpus} free`)),
    meter('Memory', host.memory, unit, (run) => run.job.memory,
      (sum) => (sum ? `${size(sum)} of ${size(host.memory)} taken` : `${size(host.memory)} free`)),
  )
}

// The grass: a lane for each run.

function commandLine(run) {
  const line = element('code', 'command', run.job.argv.join(' '))
  line.title = line.textContent
  return line
}

const lanes = new Map()
// lingering is how many seconds a finished run stays on its lane.
const lingering = 8

function expected(run) {
  if (!run.usual) return 'first of its kind'
  return run.exact ? `usually ${time(run.usual)}` : `others like it ${time(run.usual)}`
}

function showLanes() {
  const ended = live.finished.filter((run) => lanes.has(run.id) && since(run.finished) < lingering)
  const present = [...live.running, ...ended].sort((a, b) => a.id - b.id)
  for (const [id, lane] of lanes) {
    if (!present.some((run) => run.id === id)) {
      lane.node.remove()
      lanes.delete(id)
    }
  }
  for (const run of present) {
    if (!lanes.has(run.id)) {
      const numbers = element('span', 'numbers')
      const words = element('div', 'words wide', element('h3', '', run.job.check), projectName(run.job.project),
        element('span', 'branch', run.job.label), numbers, commandLine(run))
      const canvas = element('canvas')
      canvas.setAttribute('aria-hidden', 'true')
      const node = element('article', 'lane', words, canvas)
      lanes.set(run.id, { node, canvas, numbers })
      $('lanes').append(node)
    }
    const lane = lanes.get(run.id)
    lane.run = run
    const done = run.state === 'finished'
    const parts = done
      ? [result(run), started(run) ? `after ${time(between(run.started, run.finished))}` : 'before its start']
      : [`${time(since(run.started))}, ${expected(run)}`, `${run.cores.toFixed(1)} of ${count(run.job.cpus, 'core')}`, `${size(run.peakMemory ?? 0)} of ${size(run.job.memory)}`]
    parts.unshift(`run ${run.id}`)
    lane.numbers.replaceChildren(...parts.map((part) => element('span', '', part)))
  }
  const idle = !present.length
  if (idle !== Boolean($('idle'))) {
    $('idle')?.remove()
    if (idle) {
      const canvas = element('canvas')
      canvas.setAttribute('aria-hidden', 'true')
      const node = element('div', 'lane', canvas)
      node.id = 'idle'
      $('lanes').append(node)
    }
  }
}

function showWaiting() {
  $('queue').hidden = !live.waiting.length
  const left = (all, of) => Math.max(0, live.running.reduce((rest, run) => rest - of(run), all))
  $('left').textContent = `${count(left(live.host.cpus, (run) => run.job.cpus), 'core')} and ${size(left(live.host.memory, (run) => run.job.memory))} free`
  $('waiting').replaceChildren(...live.waiting.map((run) => {
    const words = element('div', '', element('h3', '', run.job.check), projectName(run.job.project), element('span', 'branch', run.job.label))
    if (run.job.priority !== 'normal') words.append(element('span', 'tag', `${run.job.priority} priority`))
    const numbers = element('div', '', element('span', '', `run ${run.id}`),
      element('span', '', `wants ${count(run.job.cpus, 'core')}, ${size(run.job.memory)}`),
      element('span', '', clock(() => `waiting ${time(since(run.queued))}`)))
    words.append(commandLine(run))
    return element('li', '', picture(animalOf(place(run.job.project)).rest, 3, 'animal'), words, numbers)
  }))
}

// The ground: what is over.

const kinds = { passed: 'passed', cancelled: 'stopped' }
const few = 8

function result(run) {
  return element('span', 'result', picture(images[kinds[run.outcome] ?? 'failed'], 2), run.outcome)
}

function cell(content, className) {
  return element('td', className, content)
}

function showFinished() {
  const rows = live.finished.slice(0, showAll ? undefined : few).flatMap((run) => {
    const button = element('button', '', String(run.id))
    button.type = 'button'
    button.setAttribute('aria-expanded', opened.has(run.id))
    const row = element('tr', 'run', cell(button), cell(result(run)),
      cell(element('span', 'name', projectName(run.job.project), run.job.check)), cell(run.job.label, 'free'),
      cell(started(run) ? time(between(run.started, run.finished)) : '-'),
      cell(time(between(run.queued, started(run) ? run.started : run.finished))),
      cell(run.peakMemory ? size(run.peakMemory) : '-'), cell(clock(() => `${time(since(run.finished))} ago`)))
    row.addEventListener('click', () => {
      if (!opened.delete(run.id)) opened.add(run.id)
      showFinished()
      $('finished').querySelector(`[data-run="${run.id}"] button`).focus({ preventScroll: true })
    })
    row.dataset.run = run.id
    return opened.has(run.id) ? [row, detail(run)] : [row]
  })
  $('finished').tBodies[0].replaceChildren(...rows)
  $('more').hidden = live.finished.length <= few
  $('more').textContent = showAll ? 'Show fewer' : `Show the last ${live.finished.length}`
}

function detail(run) {
  const lines = [element('code', '', run.job.argv.join(' '))]
  if (run.problem) lines.push(run.problem)
  const limits = `Limits: ${count(run.job.cpus, 'core')}, ${size(run.job.memory)}, ${time(run.job.timeout / second)}.`
  lines.push(run.cpuTime ? `${limits} Processor time: ${time(run.cpuTime / second)}.` : limits)
  if (since(run.finished) < live.host.keep / second) lines.push(element('span', '', 'Output: ', element('code', '', `heavylane log ${run.id}`)))
  const wide = element('td', '', ...lines.map((line) => element('div', '', line)))
  wide.colSpan = 8
  return element('tr', 'detail', wide)
}

const share = (part, whole) => (whole ? `${Math.round((part / whole) * 100)}%` : '-')
const passedShare = (tally) => share(tally.runs - tally.failed - tally.cancelled, tally.runs - tally.cancelled)

function showStatistics() {
  if (!periods.some((period) => period.name === chosen)) chosen = periods[0].name
  const period = periods.find((one) => one.name === chosen)
  $('periods').replaceChildren(...periods.map(({ name }) => {
    const button = element('button', '', name)
    button.type = 'button'
    button.setAttribute('aria-pressed', name === chosen)
    button.addEventListener('click', () => {
      chosen = name
      localStorage.setItem('period', name)
      showStatistics()
      $('periods').querySelector('[aria-pressed=true]').focus()
    })
    return button
  }))

  const { all } = period
  const totals = [
    ['Checks', all.runs], ['Passed', passedShare(all)], ['Time in checks', time(all.ran)], ['Processor time', time(all.worked)],
    ['Time in the queue', time(all.waited)], ['Longest wait', time(all.longestWait)],
  ]
  $('totals').replaceChildren(...totals.map(([name, value]) => element('div', '', element('dt', '', name), element('dd', '', String(value)))))
  showChart(period)
  $('projects').replaceChildren(...period.projects.map(projectPanel))
}

function projectPanel(project) {
  const figures = [
    [project.runs, project.runs === 1 ? 'check' : 'checks'], [time(project.ran), 'in checks'],
    [time(project.waited), 'in the queue'],
  ]
  const head = ['Check', 'Runs', 'Passed', 'Usually', 'In all', 'Waited', 'Memory']
  const table = element('table', '',
    element('thead', '', element('tr', '', ...head.map((name, at) => element('th', at ? 'number' : '', name)))),
    element('tbody', '', ...project.checks.map((check) => element('tr', '', cell(check.name),
      ...[check.runs, passedShare(check), check.usual ? time(check.usual) : '-', time(check.ran), time(check.waited), check.peak ? size(check.peak) : '-']
        .map((value) => cell(String(value), 'number'))))))
  const panel = element('section', 'project',
    element('header', '', picture(animalOf(place(project.name)).steps[0], 4, 'animal'), element('h3', '', project.name)),
    element('div', 'big', ...figures.map(([value, name]) => element('div', '', String(value), element('small', '', name)))),
    element('div', 'scroll', table))
  panel.style.setProperty('--color', colorOf(project.name))
  return panel
}

// The chart: how long checks ran in each hour, day or month, one color for a project.

const captions = { hour: 'Time in checks by hour', day: 'Time in checks by day', month: 'Time in checks by month' }
const steps = [60, 300, 600, 900, 1800, 3600, 7200, 10800, 21600, 43200, 86400, 172800, 432000, 864000]
const chartHeight = 200

function bucketName(bucket, unit) {
  const start = new Date(bucket.start)
  if (unit === 'hour') return `${start.getHours()}:00`
  return start.toLocaleDateString('en', unit === 'day' ? { day: 'numeric', month: 'short' } : { month: 'short', year: 'numeric' })
}

function showChart({ buckets, unit, projects }) {
  $('caption').textContent = captions[unit]
  const names = live.projects.filter((name) => projects.some((project) => project.name === name))
  const colored = names.filter((name) => colorOf(name) !== otherColor)
  const others = names.length - colored.length
  $('legend').replaceChildren(...colored.map((name) => element('li', '', projectName(name))))
  if (others) $('legend').append(element('li', '', projectName(count(others, 'other project'))))

  const total = (bucket) => Object.values(bucket.ran).reduce((sum, ran) => sum + ran, 0)
  const highest = Math.max(60, ...buckets.map(total))
  const step = steps.find((one) => highest / one <= 4) ?? highest / 4
  const top = Math.ceil(highest / step) * step
  const plot = element('div', 'plot')
  for (let level = step; level <= top; level += step) {
    const line = element('div', 'line', element('span', '', time(level)))
    line.style.bottom = `${(level / top) * chartHeight}px`
    plot.append(line)
  }
  for (const bucket of buckets) {
    const label = `${bucketName(bucket, unit)}: ${count(bucket.runs, 'check')}, ${time(total(bucket))}`
    const column = element('button', 'column')
    column.type = 'button'
    column.setAttribute('aria-label', label)
    const rows = []
    for (const name of names) {
      const ran = bucket.ran[name]
      if (!ran) continue
      const block = element('i')
      block.style.background = colorOf(name)
      // Whole pixels of the page's grid, so that the smallest is still seen.
      block.style.height = `${Math.max(4, Math.round(((ran / top) * chartHeight) / 4) * 4 - 2)}px`
      column.append(block)
      rows.push([name, ran])
    }
    const show = () => showTip(column, label, rows)
    column.addEventListener('pointerenter', show)
    column.addEventListener('focus', show)
    column.addEventListener('pointerleave', hideTip)
    column.addEventListener('blur', hideTip)
    plot.append(column)
  }
  const every = Math.ceil(buckets.length / (window.innerWidth < 700 ? 5 : 12))
  const days = element('div', 'days', ...buckets.map((bucket, at) => element('span', '', at % every ? '' : bucketName(bucket, unit))))
  hideTip()
  $('chart').replaceChildren(plot, days)
}

function showTip(target, title, rows) {
  const tip = $('tip')
  tip.replaceChildren(title, ...rows.map(([name, ran]) => {
    const key = element('i')
    key.style.background = colorOf(name)
    return element('div', '', key, element('b', '', time(ran)), name)
  }))
  tip.hidden = false
  const box = target.getBoundingClientRect()
  const left = Math.min(Math.max(8, box.left + box.width / 2 - tip.offsetWidth / 2), document.documentElement.clientWidth - tip.offsetWidth - 8)
  tip.style.left = `${left}px`
  tip.style.top = `${Math.max(8, box.top - tip.offsetHeight + 40)}px`
}
function hideTip() {
  $('tip').hidden = true
}

// What the worker says, as it says it.

function show() {
  if (!live || !periods) return
  $('problem').hidden = !live.problem
  once('problem', live.problem, () => $('problem').replaceChildren(element('span', '', `${live.problem}. Below is what the worker said last.`)))
  showSummary()
  once('meters', [live.host, live.projects, live.running.map((run) => [run.id, run.cores])], showMeters)
  showLanes()
  once('waiting', [live.projects, live.host, live.waiting, live.running.map((run) => run.id)], showWaiting)
  once('finished', [live.projects, live.host, live.finished.map((run) => run.id)], showFinished)
  $('soil').hidden = !live.finished.length
  once('statistics', [live.projects, periods], showStatistics)
}

$('more').addEventListener('click', () => {
  showAll = !showAll
  showFinished()
})

const events = new EventSource('events')
events.addEventListener('live', (event) => {
  live = JSON.parse(event.data)
  show()
})
events.addEventListener('stats', (event) => {
  periods = JSON.parse(event.data)
  show()
})
events.addEventListener('error', () => {
  if (!live) return
  live.problem = 'The board has stopped, start it again with heavylane board'
  show()
})
setInterval(() => {
  if (live && periods) showLanes()
  tick()
}, 1000)

// The pictures move eight times a second, and not at all for those who asked for no motion.
const still = window.matchMedia('(prefers-reduced-motion: reduce)')
const frame = 1000 / 8
// tiring is how many seconds in the line put an animal to sleep.
const tiring = 300
let last = -frame
function draw(now) {
  requestAnimationFrame(draw)
  if (now - last < frame) return
  last = now
  const beat = still.matches ? 0 : Math.floor(now / frame)
  drawSky($('sky'), beat, Boolean(live?.running.length), (live?.waiting ?? []).map((run) => ({
    animal: animalOf(place(run.job.project)), color: colorOf(run.job.project), cores: run.job.cpus, tired: since(run.queued) > tiring,
  })))
  drawEdge($('edge'))
  if (!live) return
  for (const lane of lanes.values()) {
    const { run } = lane
    drawLane(lane.canvas, beat + run.id * 3, {
      animal: animalOf(place(run.job.project)), color: colorOf(run.job.project), cores: run.job.cpus, outcome: run.outcome,
      done: run.usual ? since(run.started) / run.usual : since(run.started) / (run.job.timeout / second), late: run.usual && since(run.started) > run.usual * 1.2,
    })
  }
  const canvas = $('idle')?.querySelector('canvas')
  if (canvas) drawIdle(canvas, beat, live.projects.map((_, at) => animalOf(at)))
}
requestAnimationFrame(draw)

const icon = document.createElement('canvas')
icon.width = icon.height = 16
icon.getContext('2d').drawImage(animalOf(0).steps[0], 0, 2)
$('icon').href = icon.toDataURL()
