export function normalizeCuePoints(points: readonly number[], duration: number): number[] {
  if (!Number.isSafeInteger(duration) || duration <= 1) return []
  const valid = points.filter(point => Number.isSafeInteger(point) && point > 0 && point < duration)
  return [...new Set(valid)].sort((a, b) => a - b)
}

export function nextCueAfter(points: readonly number[], start: number): number | undefined {
  return points.find(point => point > start)
}

export function boundedRecordingEnd(start: number, requestedEnd: number, duration: number, nextCue?: number): number | undefined {
  if (!Number.isSafeInteger(start) || start < 0 || !Number.isSafeInteger(requestedEnd) || !Number.isSafeInteger(duration)) return
  const end = Math.min(requestedEnd, duration, nextCue ?? duration)
  if (Number.isSafeInteger(end) && end > start) return end
}
