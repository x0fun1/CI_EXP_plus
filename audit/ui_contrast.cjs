// Check the actual semantic palette, including state tints and hover surfaces.
// Usage: node audit/ui_contrast.cjs
const assert = require('node:assert/strict')
const { readFileSync } = require('node:fs')
const { join } = require('node:path')

const css = readFileSync(join(__dirname, '../frontend/src/style.css'), 'utf8')
const block = selector => css.match(new RegExp(`${selector}\\s*\\{([\\s\\S]*?)\\n  \\}`))[1]
const tokens = text => Object.fromEntries([...text.matchAll(/--([\w-]+):\s*(\d+ \d+ \d+)\s*;/g)].map(([, key, value]) => [key, value.split(' ').map(Number)]))
const base = tokens(block(':root'))
const surfaces = ['bg-window', 'bg-sidebar', 'bg-surface', 'bg-elevated', 'subtle', 'raised']
const textRoles = ['text-primary', 'text-secondary', 'text-tertiary', 'accent-text', 'positive', 'warning', 'danger']

function luminance(color) {
  return color.map(value => {
    const scaled = value / 255
    return scaled <= .04045 ? scaled / 12.92 : ((scaled + .055) / 1.055) ** 2.4
  }).reduce((sum, value, index) => sum + value * [.2126, .7152, .0722][index], 0)
}
function ratio(a, b) {
  const [low, high] = [luminance(a), luminance(b)].sort((x, y) => x - y)
  return (high + .05) / (low + .05)
}
const blend = (foreground, background, opacity) => foreground.map((value, index) => opacity * value + (1 - opacity) * background[index])
const round = value => Number(value.toFixed(2))
const results = []

for (const theme of ['light', 'dark']) {
  const palette = theme === 'dark' ? { ...base, ...tokens(block(':root\\.dark')) } : base
  const text = [], badges = []
  for (const role of textRoles) for (const surface of surfaces) {
    const contrast = ratio(palette[role], palette[surface])
    assert(contrast >= 4.5, `${theme}: ${role} on ${surface} = ${contrast.toFixed(2)}:1`)
    text.push(contrast)
  }
  // 12% is at least as strong as the small semantic badges used by the UI.
  for (const role of ['accent-text', 'positive', 'warning', 'danger']) {
    const tint = role === 'accent-text' ? 'accent' : role
    const contrast = ratio(palette[role], blend(palette[tint], palette['bg-surface'], .12))
    assert(contrast >= 4.5, `${theme}: ${role} on its tinted badge = ${contrast.toFixed(2)}:1`)
    badges.push(contrast)
  }
  const action = Math.min(...['accent-solid', 'danger-solid'].map(role => ratio(palette['on-accent'], palette[role])))
  assert(action >= 4.5, `${theme}: solid action text = ${action.toFixed(2)}:1`)
  const waveform = ratio(blend(palette['text-secondary'], palette['bg-window'], .7), palette['bg-window'])
  assert(waveform >= 3, `${theme}: source waveform = ${waveform.toFixed(2)}:1`)
  results.push({ theme, textMin: round(Math.min(...text)), badgeMin: round(Math.min(...badges)), actionMin: round(action), waveform: round(waveform) })
}
console.log(JSON.stringify({ passed: true, results }, null, 2))
