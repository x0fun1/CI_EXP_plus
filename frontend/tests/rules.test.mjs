import assert from 'node:assert/strict'
import test from 'node:test'
import fc from 'fast-check'
import { mergeSegment } from '../src/api.ts'
import { alignedRanges, attemptStats, chooseAttempts } from '../src/comparison.ts'
import { takeWindow } from '../src/recorder.ts'
import { boundedPracticeSeek, boundedRecordingEnd, nextCueAfter, normalizeCuePoints } from '../src/cues.ts'
import { allowsMaterialDrop, materialDragType, trashDaysRemaining, trashRetentionDays } from '../src/material_rules.ts'
import { reviewTrackBounds, reviewTrackKinds, reviewTrackMediaTime, reviewTrackPosition, reviewTrackText, reviewTrackTranscript } from '../src/review_tracks.ts'

function property(name, seed, input, check) {
  test(name, () => fc.assert(fc.property(input, check), {
    seed: Number(process.env.FC_SEED ?? seed),
    numRuns: Number(process.env.FC_RUNS ?? 500),
    path: process.env.FC_PATH,
  }))
}

const time = fc.integer({ min: -120_000, max: 240_000 })
const invalidTime = fc.constantFrom(NaN, Infinity, -Infinity, -1.25, 1.5, Number.MAX_SAFE_INTEGER + 1)
const cueList = fc.array(fc.oneof(time, invalidTime), { maxLength: 100 })

property('cue normalization is ordered, exact, and idempotent', 20261206, fc.record({
  points: cueList,
  duration: fc.oneof(fc.integer({ min: 1, max: 180_000 }), fc.constantFrom(-1, 0), invalidTime),
}), ({ points, duration }) => {
  const input = [...points, ...points.slice(0, 5), 0, duration]
  const snapshot = [...input]
  const actual = normalizeCuePoints(input, duration)
  for (const [i, point] of actual.entries()) {
    assert.ok(Number.isSafeInteger(point) && point > 0 && point < duration)
    if (i) assert.ok(actual[i - 1] < point)
    assert.ok(input.includes(point))
  }
  for (const point of input) {
    if (Number.isSafeInteger(duration) && Number.isSafeInteger(point) && point > 0 && point < duration) {
      assert.ok(actual.includes(point), `Lost valid cue ${point}`)
    }
  }
  assert.deepEqual(normalizeCuePoints([...input].reverse(), duration), actual)
  assert.deepEqual(normalizeCuePoints(actual, duration), actual)
  assert.deepEqual(input, snapshot)
})

property('recording stops at the first reachable boundary and never overlaps the start', 20261207, fc.record({
  points: cueList,
  duration: fc.integer({ min: 1, max: 180_000 }),
  start: fc.oneof(time, invalidTime),
  requested: fc.oneof(time, invalidTime),
  preset: fc.boolean(),
}), ({ points, duration, start, requested, preset }) => {
  const sorted = normalizeCuePoints(points, duration)
  const next = nextCueAfter(sorted, start)
  if (next === undefined) assert.ok(!sorted.some(point => point > start))
  else {
    assert.ok(sorted.includes(next) && next > start)
    assert.ok(!sorted.some(point => start < point && point < next))
  }

  const cue = preset ? next : undefined
  const end = boundedRecordingEnd(start, requested, duration, cue)
  if (!Number.isSafeInteger(start) || !Number.isSafeInteger(requested) || start < 0 || start >= duration || requested <= start) {
    assert.equal(end, undefined)
    return
  }
  const boundaries = cue === undefined ? [requested, duration] : [requested, duration, cue]
  assert.ok(Number.isSafeInteger(end) && end > start)
  assert.ok(boundaries.includes(end))
  assert.ok(boundaries.every(boundary => end <= boundary))
})

property('a preset practice with delayed events visits every cue and covers the full timeline', 20261211, fc.record({
  points: cueList,
  duration: fc.integer({ min: 1, max: 180_000 }),
  lateBy: fc.integer({ min: 1, max: 5000 }),
}), ({ points, duration, lateBy }) => {
  const normalized = normalizeCuePoints(points, duration)
  const ends = []
  let start = 0
  let total = 0
  while (start < duration && ends.length <= normalized.length) {
    const end = boundedRecordingEnd(start, duration + lateBy, duration, nextCueAfter(normalized, start))
    assert.ok(end > start && end <= duration)
    ends.push(end)
    total += end - start
    start = end
  }
  assert.deepEqual(ends, [...normalized, duration])
  assert.equal(total, duration)
  assert.equal(boundedRecordingEnd(start, duration + lateBy, duration), undefined)
})

property('practice seeking stays in the unfinished source and recalculates the next cue after a rewind', 20261212,
  fc.integer({ min: 3, max: 180_000 }).chain(duration => fc.record({
    duration: fc.constant(duration),
    latestEnd: fc.integer({ min: 0, max: duration - 2 }),
    requested: fc.integer({ min: -1000, max: duration + 1000 }),
    mediaLength: fc.integer({ min: 1, max: duration + 1000 }),
    cueOffset: fc.integer({ min: 0, max: duration }),
  })), ({ duration, latestEnd, requested, mediaLength, cueOffset }) => {
    const result = boundedPracticeSeek(requested, latestEnd, duration, mediaLength)
    const maximum = Math.min(duration - 1, mediaLength - 1)
    if (maximum < latestEnd) assert.equal(result, undefined)
    else assert.ok(Number.isInteger(result) && result >= latestEnd && result <= maximum)

    const cue = latestEnd + 1 + cueOffset % (duration - latestEnd - 1)
    const rewind = boundedPracticeSeek(cue - 1, latestEnd, duration, duration)
    assert.equal(rewind, cue - 1)
    const next = nextCueAfter([cue], rewind)
    assert.equal(next, cue)
    assert.equal(boundedRecordingEnd(rewind, duration, duration, next), cue)
  })
property('an internal drop permits only moving the same item to root or an active folder', 20261208, fc.record({
  ids: fc.uniqueArray(fc.uuid(), { minLength: 4, maxLength: 4 }),
  fromRoot: fc.boolean(),
  externalTypes: fc.subarray(['Files', 'text/plain', 'text/uri-list']),
}), ({ ids: [item, origin, folder, unknown], fromRoot, externalTypes }) => {
  const dragged = { id: item, folderId: fromRoot ? '' : origin }
  const available = new Set([folder, origin])
  const types = [...externalTypes, materialDragType]
  assert.equal(allowsMaterialDrop(dragged, folder, available, types, false), true)
  assert.equal(allowsMaterialDrop(dragged, folder, available, types, false, item), true)
  assert.equal(allowsMaterialDrop(dragged, '', available, types, false, item), !fromRoot)

  assert.equal(allowsMaterialDrop(dragged, folder, available, types, true, item), false)
  assert.equal(allowsMaterialDrop(dragged, folder, available, externalTypes, false, item), false)
  assert.equal(allowsMaterialDrop(dragged, unknown, available, types, false, item), false)
  assert.equal(allowsMaterialDrop(dragged, dragged.folderId, available, types, false, item), false)
  assert.equal(allowsMaterialDrop(dragged, folder, available, types, false, unknown), false)
  assert.equal(allowsMaterialDrop(dragged, folder, available, types, false, ''), false)
  assert.equal(allowsMaterialDrop(undefined, folder, available, types, false, item), false)
})

const day = 24 * 60 * 60 * 1000
const sevenDays = 7 * day
const timestamp = fc.integer({ min: Date.UTC(2000, 0, 1), max: Date.UTC(2040, 0, 1) })
property('trash countdown never hides time left before the seven-day deadline', 20261209, fc.record({
  deletedAt: timestamp,
  age: fc.integer({ min: 0, max: sevenDays * 2 }),
  advance: fc.integer({ min: 0, max: sevenDays }),
}), ({ deletedAt, age, advance }) => {
  assert.equal(trashRetentionDays, 7)
  const now = deletedAt + age
  const days = trashDaysRemaining(deletedAt, now)
  assert.ok(Number.isInteger(days) && days >= 0 && days <= 7)
  if (age >= sevenDays) assert.equal(days, 0)
  else {
    const left = sevenDays - age
    assert.ok((days - 1) * day < left && left <= days * day)
  }
  assert.ok(trashDaysRemaining(deletedAt, now + advance) <= days)
  assert.equal(trashDaysRemaining(deletedAt, deletedAt + sevenDays - 1), 1)
  assert.equal(trashDaysRemaining(deletedAt, deletedAt + sevenDays), 0)
  assert.equal(trashDaysRemaining(null, now), null)
  assert.equal(trashDaysRemaining(NaN, now), null)
})

const transcript = fc.oneof(fc.constant(''), fc.constant('源 & * [链接]\r\n译 𠮷\n#'), fc.string({ maxLength: 80 }))
const version = fc.record({
  sourceText: transcript,
  targetText: transcript,
  asrStatus: fc.constantFrom('pending', 'processing', 'done', 'failed'),
  width: fc.integer({ min: 0, max: 3000 }),
  targetDurationMs: fc.integer({ min: 0, max: 3000 }),
})
property('review rows stay in sequence with source before target after repeated updates', 20261210, fc.array(fc.record({
  original: version,
  edited: fc.option(version, { nil: undefined }),
}), { maxLength: 45 }), rows => {
  const sourceThenTarget = ['source', 'target']
  assert.deepEqual(reviewTrackKinds, sourceThenTarget)
  const placeholders = { pending: '待识别', processing: '识别中', done: '未识别到语音', failed: '识别失败' }
  const build = ({ width, ...version }, i) => ({
    ...version, id: `segment-${i}`, seqIndex: i + 1,
    sourceStartMs: i * 4000, sourceEndMs: i * 4000 + width,
  })
  const events = rows.map(({ original }, i) => build(original, i)).reverse()
  rows.forEach(({ edited }, i) => { if (edited) events.push(build(edited, i)) })
  const actual = events.reduce(mergeSegment, [])
  assert.equal(actual.length, rows.length)
  for (const [i, row] of actual.entries()) {
    const expected = rows[i].edited ?? rows[i].original
    assert.equal(row.id, `segment-${i}`)
    assert.equal(row.seqIndex, i + 1)
    assert.deepEqual(reviewTrackKinds.map(kind => reviewTrackText(row, kind)), [expected.sourceText, expected.targetText])
    assert.deepEqual(reviewTrackKinds.map(kind => reviewTrackTranscript(row, kind)),
      [expected.sourceText || placeholders[expected.asrStatus], expected.targetText || placeholders[expected.asrStatus]])
    assert.deepEqual(reviewTrackKinds.map(kind => reviewTrackBounds(row, kind)),
      [[i * 4000, i * 4000 + expected.width], [0, expected.targetDurationMs]])
  }
})

property('review scrubbing clamps to a track and maps relative time only inside the original source interval', 20261213, fc.record({
  start: fc.integer({ min: 0, max: 360_000 }),
  length: fc.integer({ min: 1, max: 180_000 }),
  requested: fc.integer({ min: -180_000, max: 360_000 }),
}), ({ start, length, requested }) => {
  const position = reviewTrackPosition(requested, 0, length)
  assert.ok(position >= 0 && position <= length)
  assert.equal(reviewTrackMediaTime(position, start, start + length), (start + position) / 1000)
  assert.ok(reviewTrackMediaTime(requested, start, start + length) >= start / 1000)
  assert.ok(reviewTrackMediaTime(requested, start, start + length) <= (start + length) / 1000)
})

property('review media time stays finite and non-negative on degenerate or non-finite bounds', 20261214, fc.record({
  requested: fc.oneof(fc.double(), fc.constant(NaN), fc.constant(Infinity), fc.constant(-Infinity)),
  start: fc.oneof(fc.double({ min: -1e6, max: 1e6 }), fc.constant(NaN), fc.constant(Infinity), fc.constant(-Infinity)),
  end: fc.oneof(fc.double({ min: -1e6, max: 1e6 }), fc.constant(NaN), fc.constant(Infinity), fc.constant(-Infinity)),
}), ({ requested, start, end }) => {
  const mediaTime = reviewTrackMediaTime(requested, start, end)
  assert.ok(Number.isFinite(mediaTime) && mediaTime >= 0)
})

const intervals = fc.array(fc.tuple(fc.nat(30), fc.integer({ min: 1, max: 70 })), { maxLength: 55 }).map(pairs => {
  let clock = 0
  return pairs.map(([gap, length]) => ({ sourceStartMs: clock += gap, sourceEndMs: clock += length }))
})

property('comparison aligns by the source clock, including disjoint ranges and changed cues', 20261215,
  fc.tuple(intervals, intervals), ([a, b]) => {
    const ranges = alignedRanges(a, b)
    let end = 0
    for (const range of ranges) {
      assert.ok(range.start >= end && range.end > range.start)
      end = range.end
      assert.ok(range.clips.some(Boolean))
      for (const [side, list] of [a, b].entries()) {
        assert.equal(range.clips[side], list.find(s => s.sourceStartMs < range.end && s.sourceEndMs > range.start))
      }
    }
    for (const [side, list] of [a, b].entries()) {
      for (const item of list) {
        assert.equal(ranges.filter(r => r.clips[side] === item).reduce((n, r) => n + r.end - r.start, 0), item.sourceEndMs - item.sourceStartMs)
      }
    }
  })

test('attempts prefer the focused mode and exclude drafts and missing scores', () => {
  const rows = ['draft', 'simultaneous', 'consecutive', 'simultaneous'].map((practiceMode, i) => ({ id: String(i), practiceMode, segmentCount: i }))
  assert.deepEqual(chooseAttempts(rows), ['3', '1'])
  assert.deepEqual(chooseAttempts(rows, '2'), ['2', '1'])
  assert.deepEqual(chooseAttempts(rows.slice(0, 2)), ['1', ''])
  assert.deepEqual(chooseAttempts([]), ['', ''])
  const data = [0, 90, -1, 101, null].map(score => ({
    targetDurationMs: 420, aiFeedbackJson: JSON.stringify({ score, omissions: [], mistranslations: [], deliverySuggestions: [] }),
  }))
  data.push({ targetDurationMs: 19, aiFeedbackJson: '{' })
  assert.deepEqual(attemptStats(data), { duration: 2119, average: 45, scored: 2 })
  assert.equal(attemptStats(data.slice(2)).average, null)
})

property('cutting variable microphone blocks into checkpoints preserves every sample exactly once', 20261216,
  fc.tuple(fc.array(fc.integer({ min: 1, max: 80 }), { maxLength: 32 }), fc.integer({ min: 1, max: 140 })), ([sizes, length]) => {
    let sample = 0
    const capture = { sampleRate: 1000, chunks: sizes.map(n => Float32Array.from({ length: n }, () => sample++)) }
    const joined = []
    let window
    while ((window = takeWindow(capture, length))) {
      assert.equal(window.chunks.reduce((n, block) => n + block.length, 0), length)
      for (const part of window.chunks) joined.push(...part)
    }
    for (const part of capture.chunks) joined.push(...part)
    assert.equal(joined.length, sample)
    assert.ok(joined.every((value, i) => value === i))
  })
