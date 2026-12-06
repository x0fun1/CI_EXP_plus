const fs = require('node:fs')
const { execFileSync } = require('node:child_process')

const revision = process.argv[2]
const git = (...args) => execFileSync('git', args, { encoding: 'utf8' })
const paths = revision
  ? git('ls-tree', '-r', '--name-only', '-z', revision)
  : git('ls-files', '--cached', '--others', '--exclude-standard', '-z')
const counts = Object.fromEntries(['go', 'go-test', 'ts', 'vue'].map(kind => [kind, { files: 0, physical: 0, nonblank: 0 }]))
for (const path of new Set(paths.split('\0').filter(Boolean))) {
  const kind = path.endsWith('_test.go') ? 'go-test'
    : path.endsWith('.go') ? 'go'
    : path.startsWith('frontend/src/') && path.endsWith('.ts') ? 'ts'
    : path.startsWith('frontend/src/') && path.endsWith('.vue') ? 'vue' : null
  if (!kind || (!revision && !fs.existsSync(path))) continue
  const input = revision ? git('show', `${revision}:${path}`) : fs.readFileSync(path, 'utf8')
  const lines = input.trimEnd().split(/\r?\n/)
  counts[kind].files++
  counts[kind].physical += lines.length
  counts[kind].nonblank += lines.filter(line => line.trim()).length
}
console.log(JSON.stringify(counts, null, 2))
