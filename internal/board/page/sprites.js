// Pictures drawn as text: a letter is a color, a dot is nothing.

const ink = '#2a1b22'

// The animals look to the right. The last two rows are the legs, one pair of rows for each step.
const animals = [
  {
    name: 'cat',
    colors: { a: '#f0a04b', b: '#c9742c', c: '#ffe3b8', p: '#f27d8a' },
    body: `
      ...........k...k
      k.........kak.ka
      ak........kaaaaa
      ak........kaeaea
      ak........kaacpc
      kak.kkkkkkkaaccc
      .kakaabaabaaaaak
      ..kaaabaabaaaak.
      ..kaaaaaaaaaak..
      ..kaaaccccaaak..`,
    steps: [`
      ..kak.kk.kakak..
      ..kk......kk.k..`, `
      ...kakk..kakk...
      ...kk....kk.....`],
  },
  {
    name: 'duck',
    colors: { a: '#fff4d6', b: '#d9c49a', c: '#ffffff', p: '#f5a623' },
    body: `
      .........kkkk...
      ........kaaaak..
      ........kaeaakk.
      ........kaaappp.
      .k......kaaakk..
      kakkkkkkkaaak...
      kaaaaaaaaaaak...
      .kaabbbbaaaak...
      ..kaaabbbaak....
      ...kkaaaakk.....`,
    steps: [`
      .....p..p.......
      .....pp.pp......`, `
      ....p...p.......
      ...pp....pp.....`],
  },
  {
    name: 'snail',
    colors: { a: '#b98ad6', b: '#8258a8', c: '#f3d9b1', p: '#d9a877' },
    body: `
      ............k.k.
      ............k.k.
      ....kkkkk...e.e.
      ...kaaaaak..ckc.
      ..kaabbbaakkccck
      ..kabaaabakcccck
      ..kabababakcccck
      ..kabaabbakccck.
      ..kaabaaakccck..
      .kkkkaaakcccck..`,
    steps: [`
      kccccccccccck...
      .kpppppppppk....`, `
      .kccccccccccck..
      ..kpppppppppk...`],
  },
  {
    name: 'rabbit',
    colors: { a: '#c8ccd8', b: '#969db3', c: '#ffffff', p: '#f2a1ae' },
    body: `
      ........kk.kk...
      .......kapkapk..
      .......kapkapk..
      .......kapkapk..
      .......kaaaaaak.
      .......kaaeaaak.
      ...kkkkkaaaaacp.
      .kkaaaaaaaaaak..
      kcckabaaaaaak...
      kcckaabbaaak....`,
    steps: [`
      .kkaaak..kaak...
      ...kkkk..kkkk...`, `
      ..kaaak.kaak....
      ..kkkk...kkkk...`],
  },
  {
    name: 'turtle',
    colors: { a: '#4e9f5b', b: '#2f6f45', c: '#c6dd7a', p: '#96b456' },
    body: `
      ................
      ................
      ....kkkkkk......
      ...kaabaabk.....
      ..kabbaabbakkkk.
      ..kaabaabaakccck
      .kabaabbaabkcecc
      .kaabaabaaakcccc
      .kbbbbbbbbbkcckk
      kckkkkkkkkkcck..`,
    steps: [`
      .kcpk...kcpk....
      .kkk....kkk.....`, `
      ..kcpk.kcpk.....
      ..kkk...kkk.....`],
  },
  {
    name: 'frog',
    colors: { a: '#7ac74f', b: '#4c9440', c: '#dff2a6', p: '#f27d8a' },
    body: `
      ................
      ................
      ........kk..kk..
      .......kcekkcek.
      .......kaaaaaaak
      ..kkkkkaaaaaaaak
      .kaabaaakkkkkkkk
      kaabaaaaaccccck.
      kabaaaaaacccck..
      kaaabbaaacccck..`,
    steps: [`
      kaabkkbakkkaak..
      kkkkk.kkk.kkkk..`, `
      .kaabkkbakkaak..
      .kkkkk.kk.kkkk..`],
  },
  {
    name: 'hedgehog',
    colors: { a: '#8a6248', b: '#5d4032', c: '#f1d3a6', p: '#d99c6c' },
    body: `
      ................
      ....k.k.k.k.....
      ..kbkbkbkbkbk...
      .kbabababababk..
      kbababababaakkk.
      .kababababacccck
      kbababababacecck
      .kabababaccccckk
      kbabababaccccck.
      .kbababacccckk..`,
    steps: [`
      ..kpkkkkkpkk....
      ..kk.....kk.....`, `
      ...kpkkkpkkk....
      ....kk..kk......`],
  },
  {
    name: 'crab',
    colors: { a: '#e85d5d', b: '#b03a48', c: '#ffb59b', p: '#ffd9c7' },
    body: `
      .kk..........kk.
      kaak........kaak
      kak..k....k..kak
      kaak.e....e.kaak
      .kaakk....kkaak.
      ..kakakkkkakak..
      ...kaaaaaaaak...
      ..kaacaaaacaak..
      ..kaaaccccaaak..
      ..kbaaaaaaaabk..`,
    steps: [`
      .kbkbkkkkkkbkbk.
      .k..k......k..k.`, `
      ..kbkbkkkkbkbk..
      ..k..k....k..k..`],
  },
]

const pictures = {
  flag: `
    kwwwkkk.
    kwwwkkkw
    kkkkwwwk
    kkkkwwwk
    kwwwkkkw
    kwwwkkk.
    k.......
    k.......
    k.......
    k.......
    k.......
    k.......
    k.......`,
  cloud: `
    .....kkkkk.....
    ...kkgggggkk...
    .kkggggggggGkk.
    kggggggggggGGGk
    kGGGGGGGGGGGGGk
    .kkkkkkkkkkkkk.`,
  drop: `
    d
    d`,
  z: `
    wwww
    ..w.
    .w..
    wwww`,
  fireA: `
    ....r....
    ...rr.r..
    ..rroorr.
    .rroyoor.
    .royyyor.
    .rryyyrr.
    nnnnnnnnn
    .nn.n.nn.`,
  fireB: `
    ...r.....
    ..rr.r...
    .rroorr..
    .rooyorr.
    .royyyor.
    .rryyyrr.
    nnnnnnnnn
    .nn.n.nn.`,
  sun: `
    ...yyyyyy...
    ..yyyyyyyy..
    .yyyyyyyyyy.
    yyyyyyyyyyyy
    yyyyyyyyyyyy
    yyyyyyyyyyyy
    yyyyyyyyyyyy
    yyyyyyyyyyyo
    yyyyyyyyyyyo
    .yyyyyyyyoo.
    ..yyyyyooo..
    ...oooooo...`,
  moon: `
    ...wwwww....
    ..wwwwwwww..
    .wwwWwwwwww.
    wwwwwwwwwwww
    wwwwwwwWWwww
    wWwwwwwWWwww
    wwwwwwwwwwww
    wwwwwwwwwwwW
    wwwWWwwwwwwW
    .wwWWwwwwWW.
    ..wwwwwWWW..
    ...WWWWWW...`,
  puff: `
    ......wwwww........
    ....wwwwwwwwwww....
    ..wwwwwwwwwwwwwww..
    wwwwwwwwwwwwwwwwwww
    .WWWWWWWWWWWWWWWWW.`,
  shed: `
    ..........kkkk............
    .........kRRRRk...........
    .......kkRRRRRRkk.........
    .....kkRRRRRRRRRRkk.......
    ...kkRRRRRRRRRRRRRRkk.....
    .kkRRRRRRRRRRRRRRRRRRkk...
    kRRRRRRRRRRRRRRRRRRRRRRk..
    kkkkkkkkkkkkkkkkkkkkkkkk..
    .kbbbbbbbbbbbbbbbbbbbbk...
    .kbbkkkkbbbbbbbbkkkkbbk...
    .kbbkLLkbbkkkkbbkLLkbbk...
    .kbbkLLkbknnnnkbkLLkbbk...
    .kbbkkkkbknnnnkbkkkkbbk...
    .kbbbbbbbknnynkbbbbbbbk...
    .kBBBBBBBknnnnkBBBBBBBk...`,
  passed: `
    ........g
    .......gg
    g.....gg.
    gg...gg..
    .gg.gg...
    ..ggg....
    ...g.....`,
  failed: `
    rr...rr
    .rr.rr.
    ..rrr..
    ..rrr..
    .rr.rr.
    rr...rr`,
  stopped: `
    .sssss.
    ss...ss
    s.sss.s
    s.sss.s
    s.sss.s
    ss...ss
    .sssss.`,
}

const colors = {
  k: ink, e: ink, w: '#fff6dd', W: '#d8cdb6', g: '#b9c3d6', G: '#8f9ab3', d: '#7cc4ff', r: '#e8503a', o: '#ff9a3c', y: '#ffd95a',
  n: '#7a4b32', R: '#c4574a', b: '#e2b98a', B: '#c59868', L: '#ffe07a', s: '#cdb091',
}
const outcomes = { passed: { g: '#7fdc6a' }, failed: { r: '#ff8166' }, stopped: {} }

function parse(text) {
  return text.trim().split('\n').map((row) => row.trim())
}

function paint(rows, palette) {
  const canvas = document.createElement('canvas')
  canvas.width = Math.max(...rows.map((row) => row.length))
  canvas.height = rows.length
  const brush = canvas.getContext('2d')
  rows.forEach((row, y) => {
    for (let x = 0; x < row.length; x++) {
      if (row[x] === '.') continue
      brush.fillStyle = palette[row[x]]
      brush.fillRect(x, y, 1, 1)
    }
  })
  return canvas
}

export const images = Object.fromEntries(
  Object.entries(pictures).map(([name, text]) => [name, paint(parse(text), { ...colors, ...outcomes[name] })]),
)

const drawn = animals.map((animal) => {
  const palette = { ...colors, ...animal.colors }
  const body = parse(animal.body)
  return {
    steps: animal.steps.map((legs) => paint([...body, ...parse(legs)], palette)),
    // Resting, it sits on its belly.
    rest: paint(body, palette),
    asleep: paint(body.map((row) => row.replaceAll('e', 'b')), palette),
  }
})

export const animalOf = (place) => drawn[place % drawn.length]

const shade = (hex, by) => {
  const parts = [1, 3, 5].map((at) => parseInt(hex.slice(at, at + 2), 16))
  return `rgb(${parts.map((part) => Math.round(by < 0 ? part * (1 + by) : part + (255 - part) * by)).join()})`
}

const cratePicture = parse(`
  kkkkkkk
  kLLLLLk
  kLcccDk
  kLcLcDk
  kLcccDk
  kDDDDDk
  kkkkkkk`)
const cartPicture = parse(`
  nnnnnnnnnnnnnnnnnnnnnnn
  kNNNNNNNNNNNNNNNNNNNNNk`)
const wheelPictures = [`
  .kkk.
  kwnnk
  knynk
  knnwk
  .kkk.`, `
  .kkk.
  knnwk
  knynk
  kwnnk
  .kkk.`].map(parse)

const wood = { ...colors, N: '#5d3826' }
const cart = paint(cartPicture, wood)
const wheels = wheelPictures.map((rows) => paint(rows, wood))
const crates = new Map()

export function crate(color) {
  if (!crates.has(color)) {
    crates.set(color, paint(cratePicture, { k: ink, c: color, L: shade(color, 0.35), D: shade(color, -0.3) }))
  }
  return crates.get(color)
}

// The crates lie in a pile, at most three beside each other: [column in half crates, row from below].
const pile = [[1, 0], [3, 0], [5, 0], [2, 1], [4, 1], [3, 2]]
const piles = { 1: [[3, 0]], 2: [[2, 0], [4, 0]] }

export const mostCrates = pile.length
export const cartWidth = cart.width

// drawCart puts a cart with its left end at x and its wheels on the ground at y.
export function drawCart(brush, x, y, count, color, step) {
  brush.drawImage(cart, x, y - 6)
  brush.drawImage(wheels[step], x + 3, y - 4)
  brush.drawImage(wheels[step], x + 15, y - 4)
  for (const [half, row] of piles[count] ?? pile.slice(0, count)) {
    brush.drawImage(crate(color), x + Math.round((half - 1) * 3.5) + 1, y - 6 - 7 - row * 6)
  }
}
