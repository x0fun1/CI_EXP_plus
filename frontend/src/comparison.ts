import type { AIFeedback, Segment, SessionSummary } from './api'

const reportCache = new WeakMap<Segment, AIFeedback | null>()
export function reportFor(segment: Segment) {
  if (!segment.aiFeedbackJson) return null
  if (reportCache.has(segment)) return reportCache.get(segment)!
  let parsed: AIFeedback | null = null
  try {
    const report = JSON.parse(segment.aiFeedbackJson) as AIFeedback
    if (Number.isFinite(report?.score) && report.score >= 0 && report.score <= 100 && Array.isArray(report.omissions) && Array.isArray(report.mistranslations) && Array.isArray(report.deliverySuggestions)) parsed = report
  } catch { /* A corrupt report can be generated again from the transcript. */ }
  reportCache.set(segment, parsed)
  return parsed
}

export function attemptStats(segments: Segment[]) {
  let duration = 0, scored = 0, total = 0
  for (const segment of segments) {
    duration += segment.targetDurationMs
    const report = reportFor(segment)
    if (report) { total += report.score; scored++ }
  }
  return { duration, scored, average: scored ? Math.round(total * 10 / scored) / 10 : null }
}

// The query orders by creation time, newest first. Prefer a matching mode,
// but still allow comparing across modes and revisiting incomplete attempts.
export function chooseAttempts(history: SessionSummary[], focus?: string): [string, string] {
  const recorded = history.filter(s => s.segmentCount > 0)
  const current = recorded.find(s => s.id === focus) ?? recorded[0]
  if (!current) return ['', '']
  const rest = recorded.filter(s => s.id !== current.id)
  const peer = rest.find(s => s.practiceMode === current.practiceMode) ?? rest[0]
  if (!peer) return [current.id, '']
  return recorded.indexOf(current) < recorded.indexOf(peer) ? [peer.id, current.id] : [current.id, peer.id]
}

export interface AlignedRange {
  start: number
  end: number
  clips: [Segment | undefined, Segment | undefined]
}

// Each recording has ordered, non-overlapping half-open intervals. Sweep their
// boundaries together. Different cue positions can split one clip across many
// ranges, so scores and totals always use the original segment arrays.
export function alignedRanges(left: Segment[], right: Segment[]): AlignedRange[] {
  const out: AlignedRange[] = []
  let i = 0, j = 0
  let start = Math.min(left[0]?.sourceStartMs ?? Infinity, right[0]?.sourceStartMs ?? Infinity)
  while (i < left.length || j < right.length) {
    const a = left[i], b = right[j]
    const activeA = a?.sourceStartMs <= start
    const activeB = b?.sourceStartMs <= start
    const end = Math.min(activeA ? a.sourceEndMs : a?.sourceStartMs ?? Infinity,
      activeB ? b.sourceEndMs : b?.sourceStartMs ?? Infinity)
    if (end > start && (activeA || activeB)) {
      out.push({ start, end, clips: [activeA ? a : undefined, activeB ? b : undefined] })
    }
    if (a?.sourceEndMs <= end) i++
    if (b?.sourceEndMs <= end) j++
    start = end
  }
  return out
}
