import { services } from './api'

// Keep only recent downsampled results (about 16 KiB per normal session).
// Failed requests are evicted so returning to the Studio can retry.
const recent = new Map<string, Promise<Float32Array<ArrayBuffer>>>()

export function waveformPeaks(sessionID: string) {
  const cached = recent.get(sessionID)
  if (cached) {
    recent.delete(sessionID)
    recent.set(sessionID, cached)
    return cached
  }
  const request = services().SessionService.Waveform(sessionID).then(data => new Float32Array(data))
  recent.set(sessionID, request)
  if (recent.size > 8) recent.delete(recent.keys().next().value!)
  void request.catch(() => { if (recent.get(sessionID) === request) recent.delete(sessionID) })
  return request
}
