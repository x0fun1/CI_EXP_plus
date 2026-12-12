import { onBeforeUnmount, ref, type Ref } from 'vue'
import { errorText, services, type Segment } from './api'
import { waitForMedia } from './playback'
import { reviewTrackBounds, reviewTrackMediaTime, reviewTrackPosition, type ReviewTrackKind } from './review_tracks'

export function useReviewPlayer(error: Ref<string>, beforePlay?: () => void) {
  const sourcePlayer = ref<HTMLMediaElement>()
  const targetPlayer = ref<HTMLAudioElement>()
  const position = ref(0)
  const track = ref<{ id: string; kind: ReviewTrackKind; index: number; start: number; end: number }>()
  const playing = ref(false)
  const buffering = ref(false)
  const scrubbing = ref(false)
  let sourceURL: { id: string; url: string } | undefined
  let mediaRequest: AbortController | undefined
  let frame = 0

  function pauseTrack() {
    sourcePlayer.value?.pause()
    targetPlayer.value?.pause()
    playing.value = false
    cancelAnimationFrame(frame)
  }

  function stopPlayback() {
    mediaRequest?.abort()
    pauseTrack()
    track.value = undefined
    scrubbing.value = false
    position.value = 0
    buffering.value = false
  }

  function playbackTime() {
    if (!track.value || !playing.value || scrubbing.value) return
    const element = track.value.kind === 'source' ? sourcePlayer.value : targetPlayer.value
    if (!element) return
    position.value = reviewTrackPosition(Math.round(element.currentTime * 1000) - track.value.start, 0, track.value.end - track.value.start)
    if (element.ended || (track.value.kind === 'source' && element.currentTime * 1000 >= track.value.end)) {
      pauseTrack()
      if (track.value.kind === 'source') element.currentTime = Math.min(element.duration, track.value.end / 1000)
    }
  }

  function seekTrack(positionMs: number) {
    const current = track.value
    if (!current) return
    position.value = reviewTrackPosition(positionMs, 0, current.end - current.start)
    const element = current.kind === 'source' ? sourcePlayer.value : targetPlayer.value
    if (!element || element.readyState < 1 || buffering.value) return
    element.currentTime = Math.min(element.duration, reviewTrackMediaTime(position.value, current.start, current.end))
    playbackTime()
  }

  function finishScrubbing() {
    scrubbing.value = false
    playbackTime()
  }

  function tick() {
    playbackTime()
    if (playing.value) frame = requestAnimationFrame(tick)
  }

  async function playTrack(segment: Segment, kind: ReviewTrackKind) {
    beforePlay?.()
    const previous = track.value
    if (previous?.id === segment.id && previous.kind === kind && playing.value) { pauseTrack(); return }
    mediaRequest?.abort()
    pauseTrack()
    scrubbing.value = false
    error.value = ''
    const request = new AbortController()
    mediaRequest = request
    const isCurrent = () => mediaRequest === request && !request.signal.aborted
    const element = kind === 'source' ? sourcePlayer.value : targetPlayer.value
    if (!element) return
    const [start, end] = reviewTrackBounds(segment, kind)
    const previousPosition = previous?.id === segment.id && previous.kind === kind && position.value < end - start ? reviewTrackPosition(position.value, 0, end - start) : 0
    track.value = { id: segment.id, kind, index: segment.seqIndex, start, end }
    position.value = previousPosition
    buffering.value = true
    try {
      const { SessionService, SegmentService } = services()
      let url = kind === 'source' ? (sourceURL?.id === segment.sessionId ? sourceURL.url : await SessionService.SourceURL(segment.sessionId)) : await SegmentService.RecordingURL(segment.id)
      if (!isCurrent()) return
      try { await waitForMedia(element, url, request.signal) }
      catch (cause) {
        if (!isCurrent() || kind !== 'source' || url.includes('/media/preview/')) throw cause
        url = await SessionService.CompatibleSource(segment.sessionId)
        if (!isCurrent()) return
        await waitForMedia(element, url, request.signal)
      }
      if (!isCurrent()) return
      // Only the selected track can publish a successfully loaded source URL.
      if (kind === 'source') sourceURL = { id: segment.sessionId, url }
      if (start / 1000 >= element.duration) throw new Error('该片段的起始时间超出当前素材时长。')
      element.currentTime = Math.min(element.duration, reviewTrackMediaTime(position.value, start, end))
      await element.play()
      if (!isCurrent()) return
      playing.value = true
      tick()
    } catch (cause) {
      if (isCurrent()) error.value = errorText(cause)
    } finally { if (mediaRequest === request) buffering.value = false }
  }

  onBeforeUnmount(stopPlayback)
  return { sourcePlayer, targetPlayer, position, track, playing, buffering, scrubbing,
    playTrack, playbackTime, seekTrack, finishScrubbing, stopPlayback }
}
