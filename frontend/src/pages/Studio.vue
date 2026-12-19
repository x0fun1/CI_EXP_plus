<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { AudioLines, Check, ChevronRight, Flag, FolderOpen, LoaderCircle, Mic, Pause, Play, RotateCcw, Square, Trash2, Volume2, X } from 'lucide-vue-next'
import WaveSurfer from 'wavesurfer.js'
import Regions from 'wavesurfer.js/dist/plugins/regions.esm.js'
import { clock, errorText, mergeSegment, services, type Segment, type Session } from '../api'
import { boundedPracticeSeek, boundedRecordingEnd, nextCueAfter, normalizeCuePoints } from '../cues'
import { Microphone } from '../recorder'
import { ConsecutiveCapture } from '../consecutive'
import { SimultaneousCapture, tailMs } from '../simultaneous'
import { waveformPeaks } from '../waveform_peaks'
import RuntimeErrorNotice from '../components/RuntimeErrorNotice.vue'

const props = defineProps<{ session: Session; importing: boolean; importError: string }>()
const emit = defineEmits<{ locked: [value: boolean]; session: [value: Session]; review: []; browse: [] }>()
type Phase = 'loading' | 'ready' | 'preparing' | 'playing' | 'paused' | 'cue' | 'recording' | 'interpreting' | 'tail' | 'saving' | 'unsaved' | 'completed'
const phase = ref<Phase>('loading')
const simultaneous = computed(() => props.session.practiceMode === 'simultaneous')
const live = computed(() => phase.value === 'interpreting' || phase.value === 'tail')
const volume = ref(1)
const remaining = ref(0)
const mode = ref<'blind' | 'preset'>('blind')
const speed = ref(1)
const beep = ref(localStorage.getItem('beep') !== 'off')
const denoise = ref(localStorage.getItem('denoise') !== 'off')
const error = ref('')
const waveError = ref('')
const segments = ref<Segment[]>([])
const cues = ref<number[]>([])
const cueTool = ref(false)
const expandedCues = ref(true)
const cueSaving = ref(false)
const cueAnalysisLoading = ref(false)
const cueAnalysisActive = ref(false)
const cueMessage = ref('')
const confirmation = ref<'replace' | 'clear' | 'discard'>('replace')
const replaceCueDialog = ref<HTMLDialogElement>()
const ending = ref(false)
const compatible = ref(false)
const waveLoading = ref(true)
const loaded = ref(false)
const position = ref(0)
const scrubbing = ref(false)
const elapsed = ref(0)
const levels = ref<number[]>(Array(29).fill(0))
const player = ref<HTMLMediaElement>()
const waveform = ref<HTMLDivElement>()
const microphone = new Microphone()
const duration = computed(() => props.session.durationMs)
const latestEnd = computed(() => segments.value.at(-1)?.sourceEndMs ?? 0)
const locked = computed(() => live.value || ['preparing', 'cue', 'recording', 'saving', 'unsaved'].includes(phase.value) || ending.value)
const editable = computed(() => ['ready', 'paused'].includes(phase.value) && loaded.value && !ending.value && !props.importing)
const canSeek = computed(() => loaded.value && !ending.value && !props.importing && !cueSaving.value &&
  (!simultaneous.value || !segments.value.length) && (editable.value || phase.value === 'playing'))
const canEditCue = computed(() => !simultaneous.value && editable.value && mode.value === 'preset' && !cueSaving.value && !cueAnalysisActive.value)
const nextCue = computed(() => !simultaneous.value && mode.value === 'preset' ? nextCueAfter(cues.value, segmentStart.value) : undefined)
const segmentStart = ref(0)
const canChangeMode = computed(() => !locked.value && phase.value !== 'playing' && !cueSaving.value && !cueAnalysisActive.value)
defineExpose({ canChangeMode })

let tailStart = 0
let tailTimer: number | undefined
let finishAfterSave = false
let closeRequested = false
let removeCloseListener: (() => void) | undefined
const capture = new SimultaneousCapture(microphone, props.session.id, segment => {
  if (!active) return
  segments.value = mergeSegment(segments.value, segment)
  segmentStart.value = segment.sourceEndMs
  emit('session', { ...props.session, status: segment.sourceEndMs >= duration.value ? 'completed' : 'practicing', updatedAt: segment.createdAt })
})

let segmentEnd = 0
let began = 0
let lastMeter = 0
let sampleFrame = 0
let seekCommitFrame = 0
let wave: WaveSurfer | undefined
let regions: Regions | undefined
let peaks = new Float32Array([0, 0])
const markers = new Map<number, { region: ReturnType<Regions['addRegion']>; label: HTMLSpanElement }>()
let markerResize: ResizeObserver | undefined
let cueAnalysisDelay: ReturnType<typeof setTimeout> | undefined
let cueMessageTimeout: ReturnType<typeof setTimeout> | undefined
let cueAnalysisGeneration = 0
let cueFocusReturn: HTMLElement | null = null
let fallback = false
let take: ConsecutiveCapture | undefined
const savedMs = ref(0)
const recovering = ref(false)
let active = true
let themeObserver: MutationObserver | undefined
let sessionFinishing = false

const statusInfo: Record<Phase, { label: string; detail: string }> = {
  loading: { label: '正在加载素材', detail: '读取音视频信息' },
  ready: { label: '准备就绪', detail: '开始播放原文，按空格开始本段口译' },
  preparing: { label: '正在连接麦克风', detail: '首次使用时请允许麦克风访问' },
  playing: { label: '播放原文中', detail: '听完一段后按空格，或在预设打点处自动暂停' },
  paused: { label: '原文已暂停', detail: '可继续播放，或拖动进度调整下一段起点' },
  cue: { label: '准备录音', detail: '提示音结束后开始口译' },
  recording: { label: '译员录音中', detail: '完成口译后按回车保存' },
  interpreting: { label: '同传录音中', detail: '正在播放原文并录制译文' },
  tail: { label: '原文已结束', detail: '可继续录制最后一句译文' },
  saving: { label: '正在保存本段', detail: '正在写入独立录音切片' },
  unsaved: { label: '本段录音待保存', detail: '重试保存，或确认放弃本段录音' },
  completed: { label: '练习已完成', detail: '可以回听原文与译文并生成诊断报告' },
}

watch(locked, value => emit('locked', value), { flush: 'sync' })
const status = computed(() => {
  if (simultaneous.value) {
    switch (phase.value) {
      case 'ready': return { label: '准备开始同传', detail: '播放原文时同步录制译文。建议佩戴耳机，避免麦克风录入原声。' }
      case 'paused': return { label: '同传已暂停', detail: segments.value.length ? '译文已保存，可从当前位置继续。' : '准备好后可重新开始。' }
      case 'tail': return { label: '原文已结束', detail: `继续录制最后一句译文，${remaining.value} 秒后自动结束。` }
      case 'saving': return { label: '正在保存同传录音', detail: '正在对齐原文与译文' }
      case 'unsaved': return { label: '录音尚未保存', detail: '重试保存，或放弃尚未写入的录音。' }
    }
  }
  return statusInfo[phase.value]
})
watch(speed, value => { if (player.value) player.value.playbackRate = value })
watch(volume, value => { if (player.value) player.value.volume = value })
watch(simultaneous, value => {
  cueTool.value = false
  if (value) speed.value = 1
  else volume.value = 1
  drawMarkers()
})
watch(beep, value => localStorage.setItem('beep', value ? 'on' : 'off'))
watch(denoise, value => {
  localStorage.setItem('denoise', value ? 'on' : 'off')
  microphone.release()
})
watch([editable, canEditCue, cues, segments], () => drawMarkers())
watch(canSeek, value => wave?.setOptions({ interact: value, dragToSeek: value ? { debounceTime: 0 } : false }))
watch(mode, (value, previous) => {
  if (previous === 'preset' && value !== 'preset') void cancelCueAnalysis()
})

function drawMarkers() {
  if (!regions || !wave?.getDuration()) return
  const saved = new Set(segments.value.map(segment => segment.sourceEndMs))
  const points = simultaneous.value ? [] : normalizeCuePoints([...cues.value, ...saved], duration.value)
  const current = new Set(points)
  for (const [ms, marker] of markers) {
    if (!current.has(ms)) {
      marker.region.remove()
      markers.delete(ms)
    }
  }
  // WaveSurfer measures all earlier labels for each content region. Place
  // our labels in a few lanes by position instead; every tick stays draggable.
  const laneEnds = [0, 0, 0, 0, 0]
  const width = wave.getWidth()
  for (const [index, ms] of points.entries()) {
    const drag = canEditCue.value && ms > latestEnd.value && !saved.has(ms)
    let marker = markers.get(ms)
    if (!marker) {
      const label = document.createElement('span')
      label.style.cssText = 'position:absolute;left:0;white-space:nowrap;pointer-events:none;border-radius:5px;border:1px solid rgb(var(--separator));background:rgb(var(--bg-elevated));color:rgb(var(--accent-text));font-family:ui-monospace,monospace;font-size:var(--type-meta);line-height:1.35;font-variant-numeric:tabular-nums;padding:1px 5px'
      const region = regions.addRegion({ id: String(ms), start: ms / 1000, drag, resize: false, color: 'transparent' })
      if (region.element) {
        region.element.style.width = '12px'
        region.element.append(label)
      }
      marker = { region, label }
      markers.set(ms, marker)
    }
    if (marker.region.drag !== drag) marker.region.setOptions({ drag })
    if (marker.region.start !== ms / 1000) marker.region.setOptions({ start: ms / 1000, end: ms / 1000 })
    const text = String(index + 1)
    if (marker.label.textContent !== text) marker.label.textContent = text
    marker.label.hidden = false
    const labelSize = marker.label.getBoundingClientRect()
    const x = width * ms / duration.value
    const labelLeft = Math.min(0, width - x - labelSize.width - 2)
    marker.label.style.left = `${labelLeft}px`
    const lane = laneEnds.findIndex(end => x + labelLeft >= end)
    if (lane >= 0) laneEnds[lane] = x + labelLeft + labelSize.width + 5
    marker.label.hidden = lane < 0
    if (lane >= 0) marker.label.style.top = `${lane * Math.ceil(labelSize.height + 4)}px`
    if (!marker.region.element) continue
    marker.region.element.title = `${text} · ${clock(ms, true)}`
    marker.region.element.setAttribute('aria-label', `打点 ${text}，${clock(ms, true)}`)
    marker.region.element.style.borderLeft = `1px dashed rgb(var(${saved.has(ms) ? '--positive' : '--accent'}))`
  }
}

function waveformColors() {
  const styles = getComputedStyle(document.documentElement)
  const color = (token: string, alpha = 1) => `rgb(${styles.getPropertyValue(token).trim()} / ${alpha})`
  return { waveColor: color('--text-secondary', .7), progressColor: color('--accent', .88), cursorColor: color('--accent-text') }
}

function rebuildColors() {
  wave?.setOptions(waveformColors())
}

function setupWave() {
  if (wave || !waveform.value || !player.value) return
  regions = Regions.create()
  wave = WaveSurfer.create({
    container: waveform.value, media: player.value, peaks: [peaks], duration: duration.value / 1000,
    height: 120, barWidth: 2, barGap: 3, barRadius: 2, cursorWidth: 2,
    ...waveformColors(),
    interact: canSeek.value, dragToSeek: canSeek.value ? { debounceTime: 0 } : false, plugins: [regions],
  })
  rebuildColors()
  wave.on('ready', drawMarkers)
  markerResize = new ResizeObserver(drawMarkers)
  markerResize.observe(waveform.value)
  wave.on('click', fraction => {
    if (!canSeek.value) return
    const ms = Math.round(fraction * duration.value)
    if (cueTool.value && canEditCue.value) {
      seek(position.value)
      void addCue(ms)
    } else seek(ms)
  })
  wave.on('drag', fraction => {
    if (canSeek.value) seek(Math.round(fraction * duration.value))
  })
  wave.on('dragstart', () => { scrubbing.value = true })
  wave.on('dragend', finishSeek)
  regions.on('region-clicked', (_marker, event) => event.stopPropagation())
  regions.on('region-updated', marker => {
    const old = Number(marker.id)
    const moved = Math.max(latestEnd.value + 1, Math.min(duration.value - 1, Math.round(marker.start * 1000)))
    if (old !== moved && canEditCue.value) void saveCues([...cues.value.filter(ms => ms !== old), moved])
    else drawMarkers()
  })
  themeObserver = new MutationObserver(rebuildColors)
  themeObserver.observe(document.documentElement, { attributeFilter: ['class'] })
}

async function saveCues(points: number[]) {
  if (!canEditCue.value) return
  await cancelCueAnalysis()
  if (!canEditCue.value) return
  cueSaving.value = true
  try {
    const saved = await services().SegmentService.SetCuePoints(props.session.id, normalizeCuePoints(points, duration.value))
    cues.value = normalizeCuePoints(saved, duration.value)
  }
  catch (cause) { error.value = errorText(cause) }
  finally { cueSaving.value = false; drawMarkers() }
}

async function cancelCueAnalysis() {
  const wasActive = cueAnalysisActive.value
  cueAnalysisGeneration++
  if (cueAnalysisDelay !== undefined) clearTimeout(cueAnalysisDelay)
  cueAnalysisDelay = undefined
  cueAnalysisLoading.value = false
  cueAnalysisActive.value = false
  if (!wasActive) return
  try { await services().SegmentService.CancelAutoMarkCuePoints(props.session.id) }
  catch {}
}

function requestAutoMark() {
  if (!canEditCue.value) return
  if (cues.value.length === 0) {
    void autoMarkCues()
    return
  }
  askConfirmation('replace')
}

function askConfirmation(action: typeof confirmation.value) {
  confirmation.value = action
  cueFocusReturn = document.activeElement instanceof HTMLElement ? document.activeElement : null
  replaceCueDialog.value?.showModal()
}

function confirmAction() {
  replaceCueDialog.value?.close('confirmed')
  if (confirmation.value === 'replace') void autoMarkCues()
  else if (confirmation.value === 'clear') {
    cueMessage.value = ''
    void saveCues([])
  } else void discardRecording()
}

function restoreCueFocus() {
  if (active && cueFocusReturn?.isConnected) cueFocusReturn.focus()
  cueFocusReturn = null
}

function showCueMessage(message: string) {
  if (cueMessageTimeout !== undefined) clearTimeout(cueMessageTimeout)
  cueMessage.value = message
  cueMessageTimeout = setTimeout(() => { cueMessage.value = '' }, 4200)
}

async function autoMarkCues() {
  if (!canEditCue.value || cueAnalysisActive.value) return
  const generation = ++cueAnalysisGeneration
  const sessionID = props.session.id
  if (!active || generation !== cueAnalysisGeneration || mode.value !== 'preset') return

  if (cueMessageTimeout !== undefined) clearTimeout(cueMessageTimeout)
  cueMessageTimeout = undefined
  cueMessage.value = ''
  cueAnalysisActive.value = true
  cueAnalysisDelay = setTimeout(() => {
    if (active && generation === cueAnalysisGeneration) cueAnalysisLoading.value = true
  }, 200)
  try {
    const points = await services().SegmentService.AutoGenerateCuePoints(sessionID)
    if (active && generation === cueAnalysisGeneration && props.session.id === sessionID) {
      cues.value = normalizeCuePoints(points, duration.value)
      showCueMessage(points.length
        ? `已自动添加 ${points.length} 个打点`
        : '未检测到超过 2.5 秒的空白停顿')
    }
  } catch (cause) {
    if (active && generation === cueAnalysisGeneration && mode.value === 'preset') error.value = errorText(cause)
  } finally {
    if (generation === cueAnalysisGeneration) {
      if (cueAnalysisDelay !== undefined) clearTimeout(cueAnalysisDelay)
      cueAnalysisDelay = undefined
      cueAnalysisLoading.value = false
      cueAnalysisActive.value = false
    }
  }
}

async function addCue(ms: number) {
  if (ms > latestEnd.value && ms < duration.value && !cues.value.includes(ms)) await saveCues([...cues.value, ms])
}

function seek(ms: number) {
  if (!canSeek.value || !player.value) return
  const next = boundedPracticeSeek(ms, latestEnd.value, duration.value, player.value.duration * 1000)
  if (next === undefined) return
  if (wave) wave.setTime(next / 1000)
  else player.value.currentTime = next / 1000
  position.value = next
  segmentStart.value = next
}

function finishSeek() {
  cancelAnimationFrame(seekCommitFrame)
  seekCommitFrame = requestAnimationFrame(() => {
    seekCommitFrame = 0
    if (canSeek.value) seek(position.value)
    scrubbing.value = false
    updateTime()
  })
}

function updateTime() {
  const audio = player.value
  if (audio && phase.value === 'interpreting') {
    position.value = sourcePosition()
    capture.checkpoint(position.value, duration.value, cause => {
      if (!live.value) return
      error.value = errorText(cause)
      void stopSimultaneous(false)
    })
    return
  }
  if (!audio || !loaded.value || phase.value !== 'playing') return
  if (scrubbing.value) return
  if (audio.currentTime * 1000 < latestEnd.value) {
    seek(latestEnd.value)
    return
  }
  position.value = Math.min(duration.value, Math.round(audio.currentTime * 1000))
  const boundary = nextCue.value
  if (boundary !== undefined && position.value >= boundary) void startRecording(boundary)
}

function loop(now: number) {
  if (phase.value === 'playing' || phase.value === 'interpreting') updateTime()
  if (phase.value === 'tail') remaining.value = Math.max(0, Math.ceil((tailStart + tailMs - now) / 1000))
  if (phase.value === 'recording' || live.value) {
    elapsed.value = now - began
    if (now - lastMeter > 48) {
      lastMeter = now
      levels.value = [...levels.value.slice(1), microphone.level()]
    }
  }
  if (active && (phase.value === 'playing' || phase.value === 'recording' || live.value)) sampleFrame = requestAnimationFrame(loop)
}

function startFrames() {
  cancelAnimationFrame(sampleFrame)
  cancelAnimationFrame(seekCommitFrame)
  sampleFrame = requestAnimationFrame(loop)
}

async function loadSource() {
  const audio = player.value!
  const url = await services().SessionService.SourceURL(props.session.id)
  if (!active) return
  fallback = url.includes('/media/preview/')
  audio.src = url
  try { peaks = await waveformPeaks(props.session.id) }
  catch (cause) { if (active) waveError.value = errorText(cause) }
  if (active) {
    setupWave()
    waveLoading.value = false
  }
}

function metadata() {
  const audio = player.value
  if (!audio || !Number.isFinite(audio.duration)) return
  audio.currentTime = Math.min(audio.duration, position.value / 1000)
  audio.playbackRate = speed.value
  audio.volume = volume.value
  loaded.value = true
  compatible.value = false
  if (phase.value === 'loading' && active) {
    phase.value = props.session.status === 'completed' ? 'completed' : simultaneous.value && segments.value.length ? 'paused' : 'ready'
  }
  drawMarkers()
}

async function mediaError() {
  if (!active || compatible.value || !player.value) return
  const audio = player.value
  if (live.value) await stopSimultaneous(false)
  if (!active) return
  loaded.value = false
  if (phase.value === 'playing') phase.value = 'paused'
  if (fallback) {
    error.value = '无法打开原声。请检查原始文件是否仍在原位置，或重新导入。'
    return
  }
  fallback = true
  compatible.value = true
  try {
    const url = await services().SessionService.CompatibleSource(props.session.id)
    if (!active) return
    compatible.value = false
    if (wave) await wave.load(url, [peaks], duration.value / 1000)
    else audio.src = url
  } catch (cause) { if (active) error.value = errorText(cause) }
  finally { if (active) compatible.value = false }
}

async function play() {
  const audio = player.value
  if (!audio || !editable.value || cueSaving.value) return
  phase.value = 'preparing'
  error.value = ''
  cueTool.value = false
  try {
    await microphone.prepare(denoise.value)
    if (!active) return
    if (simultaneous.value) {
      await services().SegmentService.SetCapturePending(true)
      if (!active) return
      audio.playbackRate = 1
      audio.currentTime = segmentStart.value / 1000
    }
    await audio.play()
    if (!active) { audio.pause(); return }
    if (simultaneous.value) {
      capture.start(segmentStart.value, () => {
        if (!live.value) return
        error.value = '麦克风已断开，已暂停原文。请重新连接后继续。'
        void stopSimultaneous(false)
      })
      elapsed.value = 0
      began = performance.now()
      phase.value = 'interpreting'
      if (closeRequested) { void stopSimultaneous(false); return }
    } else phase.value = 'playing'
    startFrames()
  } catch (cause) {
    audio.pause()
    microphone.release()
    if (simultaneous.value) await releaseCaptureGuard()
    if (active) { error.value = errorText(cause); phase.value = 'paused' }
  }
}

async function releaseCaptureGuard() {
  await services().SegmentService.SetCapturePending(false)
  if (closeRequested) window.runtime.Quit()
}

function sourcePosition() {
  const ms = Math.round((player.value?.currentTime ?? 0) * 1000)
  return Number.isFinite(ms) && ms >= position.value ? Math.min(ms, duration.value) : position.value
}

function interrupted() {
  if (phase.value !== 'interpreting' || player.value?.ended || !active) return
  error.value = '原文播放中断，同传已同步暂停。准备好后可继续。'
  void stopSimultaneous(false)
}

// Freeze the playback boundary before any asynchronous conversion or IPC.
// Only a natural end allows recording beyond the source, for the last phrase.
async function stopSimultaneous(finishNow: boolean) {
  if (!live.value) return
  const tail = phase.value === 'tail'
  window.clearTimeout(tailTimer)
  phase.value = 'saving'
  player.value?.pause()
  const end = tail ? duration.value : sourcePosition()
  const extraMs = tail ? Math.max(0, Math.min(tailMs, Math.round(performance.now() - tailStart))) : 0
  position.value = end
  finishAfterSave = finishNow || end === duration.value
  try {
    await capture.stop(end, extraMs)
    await afterSimultaneousSave()
  } catch (cause) {
    if (active) { error.value = errorText(cause); closeRequested = false; phase.value = 'unsaved' }
  }
}

async function afterSimultaneousSave() {
  if (!active) return
  position.value = segmentStart.value
  if (player.value && !player.value.error) player.value.currentTime = position.value / 1000
  if (!finishAfterSave || !segments.value.length) {
    await releaseCaptureGuard()
    phase.value = segments.value.length ? 'paused' : 'ready'
    return
  }
  const completed = await services().SessionService.FinishSession(props.session.id)
  await releaseCaptureGuard()
  if (!active) return
  emit('session', completed)
  phase.value = 'completed'
  emit('review')
}

async function retrySimultaneous() {
  if (phase.value !== 'unsaved') return
  phase.value = 'saving'
  error.value = ''
  try {
    await capture.retry()
    await afterSimultaneousSave()
  } catch (cause) {
    if (active) { error.value = errorText(cause); closeRequested = false; phase.value = 'unsaved' }
  }
}

function pause() {
  player.value?.pause()
  phase.value = 'paused'
}

async function startRecording(requestedEnd: number) {
  const audio = player.value
  if (!audio || phase.value !== 'playing') return
  // Space and the media end event can arrive before the next timeupdate/RAF.
  const end = boundedRecordingEnd(segmentStart.value, requestedEnd, duration.value, nextCue.value)
  if (end === undefined) return
  phase.value = 'cue'
  audio.pause()
  audio.currentTime = Math.min(audio.duration, end / 1000)
  segmentEnd = end
  position.value = end
  try {
    if (beep.value) await microphone.beep()
    if (!active) return
    await services().SegmentService.SetCapturePending(true)
    savedMs.value = 0
    take = new ConsecutiveCapture(microphone, props.session.id, segmentStart.value, segmentEnd)
    take.record(ms => { savedMs.value = ms }, interruptRecording)
    elapsed.value = 0
    levels.value = Array(29).fill(0)
    began = performance.now()
    lastMeter = began
    phase.value = 'recording'
    startFrames()
    if (closeRequested) void saveRecording()
  } catch (cause) {
    await releaseCaptureGuard()
    microphone.release()
    error.value = errorText(cause)
    audio.currentTime = segmentStart.value / 1000
    position.value = segmentStart.value
    phase.value = 'paused'
  }
}

function manualCut() {
  if (player.value) void startRecording(Math.round(player.value.currentTime * 1000))
}

function endOfSource() {
  if (simultaneous.value) {
    if (phase.value !== 'interpreting') return
    position.value = duration.value
    phase.value = 'tail'
    tailStart = performance.now()
    remaining.value = tailMs / 1000
    tailTimer = window.setTimeout(() => { void stopSimultaneous(true) }, tailMs)
    return
  }
  void startRecording(duration.value)
}

async function interruptRecording(cause: unknown) {
  if (phase.value !== 'recording' || !take) return
  phase.value = 'saving'
  try { await take.stop() }
  catch (stopError) { cause = stopError }
  closeRequested = false
  error.value = errorText(cause)
  phase.value = 'unsaved'
}

async function saveRecording() {
  if (!take || (phase.value !== 'recording' && phase.value !== 'unsaved')) return
  phase.value = 'saving'
  error.value = ''
  try {
    const segment = await take.finish()
    await releaseCaptureGuard()
    take = undefined
    if (!active) return
    if (!segments.value.some(item => item.id === segment.id)) segments.value = mergeSegment(segments.value, segment)
    segmentStart.value = segment.sourceEndMs
    position.value = segment.sourceEndMs
    if (player.value && loaded.value) player.value.currentTime = position.value / 1000
    const completed = segment.sourceEndMs >= duration.value
    emit('session', { ...props.session, updatedAt: segment.createdAt, status: completed ? 'completed' : 'practicing' })
    phase.value = completed ? 'completed' : 'paused'
    if (completed) {
      microphone.release()
      emit('review')
    } else if (!recovering.value && !closeRequested) await play()
    recovering.value = false
  } catch (cause) { if (active) { closeRequested = false; error.value = errorText(cause); phase.value = 'unsaved' } }
}

async function discardRecording() {
  if (simultaneous.value) {
    try {
      // If the reply was lost, a retry may already have committed on disk.
      const history = await services().SegmentService.ListSegments(props.session.id)
      capture.discard()
      await releaseCaptureGuard()
      segments.value = history
      segmentStart.value = latestEnd.value
      position.value = latestEnd.value
      if (player.value) player.value.currentTime = position.value / 1000
      error.value = ''
      phase.value = history.length ? (latestEnd.value >= duration.value ? 'completed' : 'paused') : 'ready'
      emit('session', { ...props.session, status: phase.value === 'completed' ? 'completed' : history.length ? 'practicing' : 'draft' })
    } catch (cause) { error.value = errorText(cause) }
    return
  }
  if (!take || phase.value !== 'unsaved') return
  phase.value = 'saving'
  try {
    await take.discard()
    const history = await services().SegmentService.ListSegments(props.session.id)
    await releaseCaptureGuard()
    take = undefined
    recovering.value = false
    segments.value = history
    phase.value = latestEnd.value >= duration.value ? 'completed' : 'paused'
    emit('session', { ...props.session, status: phase.value === 'completed' ? 'completed' : history.length ? 'practicing' : 'draft' })
    seek(Math.max(segmentStart.value, latestEnd.value))
    error.value = ''
  } catch (cause) { error.value = errorText(cause); phase.value = 'unsaved' }
}

async function finish() {
  if (!segments.value.length || locked.value || props.importing || sessionFinishing) return
  sessionFinishing = true
  ending.value = true
  player.value?.pause()
  phase.value = 'paused'
  try {
    const result = await services().SessionService.FinishSession(props.session.id)
    microphone.release()
    emit('session', result)
    phase.value = 'completed'
    ending.value = false
    emit('review')
  } catch (cause) { error.value = errorText(cause) }
  finally { sessionFinishing = false; ending.value = false }
}

function shortcut(event: KeyboardEvent) {
  if (replaceCueDialog.value?.open || event.isComposing || event.repeat || event.ctrlKey || event.metaKey || event.altKey || event.defaultPrevented ||
    (event.target instanceof HTMLElement && event.target.closest('button,a,summary,input,select,textarea,dialog,[contenteditable]'))) return
  if (simultaneous.value) {
    if (event.code === 'Space' && (phase.value === 'interpreting' || editable.value)) {
      event.preventDefault()
      if (live.value) void stopSimultaneous(false)
      else void play()
    }
    if (event.key === 'Enter' && (live.value || (phase.value === 'paused' && segments.value.length))) {
      event.preventDefault()
      if (live.value) void stopSimultaneous(true)
      else void finish()
    }
    return
  }
  if (event.code === 'Space' && phase.value === 'playing') { event.preventDefault(); manualCut() }
  if (event.key === 'Enter' && phase.value === 'recording') { event.preventDefault(); void saveRecording() }
}

onMounted(async () => {
  window.addEventListener('keydown', shortcut)
  removeCloseListener = window.runtime.EventsOn('practice:close', () => {
    if (!active) return
    closeRequested = true
    if (live.value) void stopSimultaneous(false)
    else if (phase.value === 'recording') void saveRecording()
    else if (phase.value === 'unsaved') error.value = '录音尚未保存。重试保存或放弃未保存的录音后将退出。'
    else if (!locked.value) window.runtime.Quit()
  })
  try {
    const { SegmentService } = services()
    const [history, points, draft] = await Promise.all([
      SegmentService.ListSegments(props.session.id), SegmentService.GetCuePoints(props.session.id),
      !simultaneous.value && props.session.status === 'practicing' ? SegmentService.GetRecordingDraft(props.session.id) : null,
    ])
    if (!active) return
    segments.value = history
    cues.value = normalizeCuePoints(points, duration.value)
    mode.value = cues.value.length ? 'preset' : 'blind'
    segmentStart.value = latestEnd.value
    position.value = latestEnd.value
    if (props.session.status === 'completed') phase.value = 'completed'
    if (draft) {
      take = ConsecutiveCapture.recover(microphone, props.session.id, draft)
      segmentStart.value = draft.start
      segmentEnd = position.value = draft.end
      recovering.value = true
      savedMs.value = draft.samples / 48
      phase.value = 'unsaved'
    }
    await loadSource()
  } catch (cause) { if (active) error.value = errorText(cause) }
})

onBeforeUnmount(() => {
  active = false
  removeCloseListener?.()
  window.clearTimeout(tailTimer)
  void cancelCueAnalysis()
  if (cueMessageTimeout !== undefined) clearTimeout(cueMessageTimeout)
  void services().SessionService.CancelWaveform(props.session.id).catch(() => {})
  cancelAnimationFrame(sampleFrame)
  cancelAnimationFrame(seekCommitFrame)
  themeObserver?.disconnect()
  markerResize?.disconnect()
  window.removeEventListener('keydown', shortcut)
  player.value?.pause()
  wave?.destroy()
  microphone.destroy()
  emit('locked', false)
})
</script>

<template>
  <div class="page-wrap studio-page" :class="{ 'sim-studio': simultaneous }">
    <header class="page-toolbar">
      <div class="flex flex-wrap items-center gap-3">
        <h1 class="type-title">{{ simultaneous ? '同传练习室' : '交传练习室' }}</h1>
        <span class="pill number">{{ clock(duration) }}</span>
        <span class="studio-segment-count type-meta">{{ simultaneous ? (segments.length ? '已保存至 ' + clock(latestEnd) : '边听边译') : '已完成 ' + segments.length + ' 段' }}</span>
      </div>
      <button v-if="!simultaneous && phase !== 'completed' && segments.length" type="button" class="btn" aria-label="结束练习并进入复盘" title="结束练习并进入复盘" :disabled="locked || importing" @click="finish"><Flag :size="15" />结束练习并进入复盘</button>
    </header>

    <RuntimeErrorNotice v-if="error || importError" :message="error || importError" class="mb-4" />
    <RuntimeErrorNotice :message="waveError" only-ffmpeg class="mb-4" />
    <div class="studio-console" :data-state="phase">
        <section class="console-control" aria-label="练习控制">
          <div class="transport-copy min-w-0">
          <div class="console-status" aria-live="polite">
            <span v-if="phase === 'recording' || live" class="status-dot recording-dot" aria-hidden="true"></span>
            <span v-else-if="phase === 'playing'" class="status-dot playing-dot" aria-hidden="true"></span>
            <LoaderCircle v-else-if="locked && phase !== 'unsaved'" :size="19" class="accent animate-spin" />
            <Check v-else-if="phase === 'completed'" :size="22" class="completed-icon" />
            <h2 class="console-status-title">{{ status.label }}</h2>
          </div>
          <div v-if="phase === 'recording' || live" class="recording-meter" aria-label="麦克风实时音量">
            <div class="meter-bars" aria-hidden="true"><span v-for="(level, n) in levels" :key="n" :style="{ height: `${4 + 30 * level}px`, opacity: 0.35 + n / levels.length * 0.65 }"></span></div>
            <span class="recording-time number">{{ clock(simultaneous ? position - (segments[0]?.sourceStartMs ?? segmentStart) + (phase === 'tail' ? tailMs - remaining * 1000 : 0) : elapsed, true) }}</span>
          </div>
          <p v-if="phase === 'recording'" class="muted type-caption">{{ savedMs ? '已保存至 ' + clock(savedMs) : '每 20 秒自动保存' }}</p>
          <p v-else-if="recovering && phase === 'unsaved'" class="muted type-caption">发现上次中断的录音，可恢复已保存的 {{ clock(savedMs, true) }}。</p>
          <p v-else class="muted type-caption">{{ status.detail }}</p>

          </div>
          <div v-if="simultaneous" class="console-actions">
            <button v-if="phase === 'ready' || phase === 'paused'" type="button" class="btn-primary min-h-11" :disabled="!editable"
              aria-keyshortcuts="Space" @click="play">
              <Mic :size="16" aria-hidden="true" />{{ segments.length ? '继续同传' : '开始同传' }}<kbd class="key" aria-hidden="true">Space</kbd>
            </button>
            <button v-if="phase === 'interpreting'" type="button" class="btn min-h-11" aria-keyshortcuts="Space" @click="stopSimultaneous(false)">
              <Pause :size="16" aria-hidden="true" />暂停同传<kbd class="key" aria-hidden="true">Space</kbd>
            </button>
            <button v-if="live || (phase === 'paused' && segments.length)" type="button" class="btn-primary min-h-11"
              aria-keyshortcuts="Enter" :disabled="importing" @click="live ? stopSimultaneous(true) : finish()">
              <Square :size="15" aria-hidden="true" />结束并复盘<kbd class="key" aria-hidden="true">Enter</kbd>
            </button>
            <template v-if="phase === 'unsaved'">
              <button type="button" class="btn-primary" @click="retrySimultaneous"><RotateCcw :size="15" />重试保存</button>
              <button type="button" class="btn-danger" @click="askConfirmation('discard')">放弃未保存的录音</button>
            </template>
            <button v-if="phase === 'completed'" type="button" class="btn-primary" @click="emit('review')">进入同传复盘<ChevronRight :size="16" /></button>
          </div>
          <div v-else class="console-actions">
            <button v-if="phase === 'playing'" type="button" class="btn-primary min-h-11" aria-label="暂停并开始口译" aria-keyshortcuts="Space" title="暂停原文并开始口译录音（Space）" @click="manualCut"><Mic :size="17" />暂停并开始口译<kbd class="key ml-1">Space</kbd></button>
            <button v-if="phase === 'playing'" type="button" class="btn min-h-11" title="暂停原文播放" @click="pause"><Pause :size="16" />暂停播放</button>
            <button v-if="phase === 'recording'" type="button" class="btn-primary min-h-11" :aria-label="segmentEnd >= duration ? '保存录音并进入复盘' : '结束本段并播放下一段'" aria-keyshortcuts="Enter" :title="segmentEnd >= duration ? '保存录音并进入复盘（Enter）' : '结束本段录音并播放下一段（Enter）'" @click="saveRecording"><Square :size="15" />{{ segmentEnd >= duration ? '保存录音并进入复盘' : '结束本段并播放下一段' }}<kbd class="key ml-1">Enter</kbd></button>
            <button v-if="phase === 'ready' || phase === 'paused'" type="button" class="btn-primary min-h-11" :title="phase === 'ready' ? '开始交传练习' : '继续播放原文'" :disabled="!editable || cueSaving" @click="play"><Play :size="17" />{{ phase === 'ready' ? '开始练习' : '继续播放' }}</button>
            <template v-if="phase === 'unsaved'"><button type="button" class="btn-primary" @click="saveRecording"><RotateCcw :size="15" />{{ recovering ? '恢复录音' : '重试保存' }}</button><button type="button" class="btn-danger" @click="askConfirmation('discard')">放弃本段</button></template>
            <button v-if="phase === 'completed'" type="button" class="btn-primary min-h-11" title="进入双轨复盘" @click="emit('review')">进入复盘<ChevronRight :size="16" /></button>
          </div>


        </section>
        <section class="timeline min-w-0" :class="{ 'has-cues': !simultaneous && mode === 'preset' && cues.length && expandedCues }" aria-label="原声和波形">
          <div class="console-toolbar">
            <div class="flex items-center gap-2.5"><AudioLines :size="18" class="accent" /><h2 class="type-section">原声时间轴</h2></div>
            <label v-if="simultaneous" class="muted flex items-center gap-2">
              <Volume2 :size="16" aria-hidden="true" />原文音量
              <input v-model.number="volume" class="w-28" type="range" min="0" max="1" step="0.01" aria-label="原文音量" :aria-valuetext="Math.round(volume * 100) + '%'">
            </label>
            <div v-else class="flex flex-wrap items-center gap-2">
              <div class="mode-switch" aria-label="分段模式">
                <button v-for="item in (['blind', 'preset'] as const)" :key="item" type="button" class="mode-btn" :aria-pressed="mode === item" :disabled="!editable || cueSaving || cueAnalysisActive || waveLoading" @click="mode = item; cueTool = false">{{ item === 'blind' ? '实时盲听' : '预设打点' }}</button>
              </div>
              <label class="flex items-center gap-2"><span class="sr-only">播放倍速</span><select v-model.number="speed" class="field number min-w-[5.5rem] px-2 py-1.5 pr-1" aria-label="播放倍速" :disabled="locked"><option v-for="rate in [0.75, 1, 1.25, 1.5]" :key="rate" :value="rate">{{ rate.toFixed(2) }}×</option></select></label>
            </div>
          </div>
          <div class="waveform-layout">
            <video v-if="session.mediaType === 'video'" ref="player" class="source-video" aria-label="原文视频" playsinline preload="metadata" @loadedmetadata="metadata" @timeupdate="updateTime" @waiting="interrupted" @pause="interrupted" @ended="endOfSource" @error="mediaError"></video>
            <audio v-else ref="player" preload="metadata" @loadedmetadata="metadata" @timeupdate="updateTime" @waiting="interrupted" @pause="interrupted" @ended="endOfSource" @error="mediaError"></audio>
            <div class="min-w-0">
              <div class="waveform-canvas" :class="cueTool ? 'cursor-crosshair' : ''" aria-label="原声波形" :aria-disabled="!canSeek">
                <div ref="waveform" class="waveform min-h-[120px]"></div>
                <p v-if="compatible || waveLoading || cueAnalysisLoading || waveError" class="waveform-notice" :title="waveError" role="status">
                  <LoaderCircle v-if="compatible || waveLoading || cueAnalysisLoading" :size="14" class="animate-spin" />{{ compatible ? '正在转换为可播放格式…' : waveLoading ? '正在生成波形…' : cueAnalysisLoading ? '正在分析静音并生成打点…' : '波形不可用，仍可使用进度条' }}
                </p>
              </div>
              <input type="range" class="source-range" aria-label="原声进度" :aria-valuetext="clock(position, true)" :min="simultaneous ? 0 : latestEnd" :max="duration" :value="position" :disabled="!canSeek || latestEnd >= duration" @pointerdown="scrubbing = true" @pointerup="finishSeek" @pointercancel="finishSeek" @input="seek(Number(($event.target as HTMLInputElement).value))" @change="finishSeek" @blur="finishSeek">
              <div class="timeline-labels"><span class="number">{{ clock(position, true) }}</span><span v-if="nextCue !== undefined" class="number hidden sm:inline">下一打点 {{ clock(nextCue, true) }}</span><span class="number">{{ clock(duration, true) }}</span></div>
            </div>
          </div>
          <div v-if="!simultaneous && mode === 'preset'" class="cue-tools">
            <button type="button" class="btn" :class="cueTool ? 'cue-tool-active' : ''" :title="cueTool ? '结束波形打点' : '启用波形打点'" :aria-pressed="cueTool" :disabled="!canEditCue" @click="cueTool = !cueTool"><Flag :size="14" />{{ cueTool ? '结束打点' : '在波形上打点' }}</button>
            <button type="button" class="btn-ghost" :disabled="!canEditCue || position <= latestEnd || position >= duration" @click="addCue(position)">在当前位置打点</button>
            <button type="button" class="btn-ghost" aria-label="自动打点" title="检测超过 2.5 秒的空白停顿并自动打点" :disabled="!canEditCue" @click="requestAutoMark"><LoaderCircle v-if="cueAnalysisActive" :size="14" class="animate-spin" aria-hidden="true" /><AudioLines v-else :size="14" aria-hidden="true" />{{ cueAnalysisActive ? '分析中...' : '自动打点' }}</button>
            <button type="button" class="btn-ghost" aria-label="清空所有预设打点" title="清空所有预设打点" :disabled="!canEditCue || (cues.length === 0 && !cueAnalysisActive)" @click="askConfirmation('clear')"><Trash2 :size="14" />清空全部打点</button>
            <button v-if="cues.length" type="button" class="btn-ghost cue-switch" :aria-expanded="expandedCues" aria-controls="cue-list" @click="expandedCues = !expandedCues">打点列表 · {{ cues.length }}<ChevronRight :class="{ 'rotate-90': expandedCues }" :size="15"/></button>
            <p v-if="!cues.length && !cueAnalysisActive" class="quiet w-full type-caption">尚无打点；可手动添加，或按需运行自动打点。</p>
            <p v-if="cueTool" class="quiet w-full type-caption">点击波形添加，拖动虚线调整位置。</p>
            <p v-if="cueMessage" class="cue-toast w-full type-caption" role="status" aria-live="polite">{{ cueMessage }}</p>
          </div>
          <aside v-if="!simultaneous && mode === 'preset' && cues.length" v-show="expandedCues" id="cue-list" aria-label="预设打点列表">
            <div v-for="(ms, index) in cues" :key="ms" class="cue-chip" :data-upcoming="ms === nextCue">
              <button type="button" class="number flex-1 px-1 py-1 text-left" :disabled="!editable || ms <= latestEnd" :aria-label="`定位打点 ${index + 1}`" :title="`定位打点 ${index + 1}`" @click="seek(ms)">{{ index + 1 }} · {{ clock(ms, true) }}</button>
              <button type="button" class="cue-remove" :aria-label="`删除打点 ${index + 1}`" :title="`删除打点 ${index + 1}`" :disabled="!canEditCue || ms <= latestEnd" @click="saveCues(cues.filter(point => point !== ms))"><X :size="12" /></button>
            </div>
          </aside>
        </section>
          <div v-if="phase !== 'completed'" class="console-options">
            <label v-if="!simultaneous" class="flex cursor-pointer items-center gap-1.5"><input v-model="beep" type="checkbox" :disabled="locked"><Volume2 :size="14" />提示音</label>
            <label class="flex cursor-pointer items-center gap-1.5"><input v-model="denoise" type="checkbox" :disabled="!editable">麦克风降噪</label>
          </div>
    </div>
        <div v-if="!locked && phase !== 'playing'" class="studio-import dropzone">
          <p class="quiet type-caption">也可以拖入新的音视频素材，开启另一场练习。</p>
          <button class="btn-ghost" type="button" title="选择新素材并开始另一场练习" :disabled="importing" @click="emit('browse')"><FolderOpen :size="15" />{{ importing ? '导入中…' : '选择新素材' }}</button>
        </div>
    <dialog ref="replaceCueDialog" class="dialog-panel w-[min(440px,calc(100vw-32px))] p-6" aria-labelledby="replace-cues-title" aria-describedby="replace-cues-note" @close="restoreCueFocus">
      <h2 id="replace-cues-title" class="type-section">{{ confirmation === 'replace' ? '替换预设打点？' : confirmation === 'clear' ? '清空预设打点？' : '放弃本段录音？' }}</h2>
      <p id="replace-cues-note" class="muted mt-2 type-body">
        <template v-if="confirmation === 'replace'">当前已有 {{ cues.length }} 个打点，重新自动打点将替换现有打点。</template>
        <template v-else-if="confirmation === 'clear'">将清空本次练习{{ session.materialId ? '和这份素材' : '' }}的 {{ cues.length }} 个预设打点。已录制的片段会保留。</template>
        <template v-else>将永久丢弃{{ recovering ? '上次中断的' : '尚未提交的' }}录音（约 {{ clock(recovering ? savedMs : simultaneous ? Math.max(0, position - Math.max(latestEnd, segmentStart)) : elapsed, true) }}）。已完成的片段会保留。</template>
      </p>
      <div class="mt-6 flex flex-wrap justify-end gap-2">
        <button type="button" class="btn" autofocus @click="replaceCueDialog?.close('cancel')">取消</button>
        <button type="button" :class="confirmation === 'replace' ? 'btn-primary' : 'btn-destructive'" @click="confirmAction">{{ confirmation === 'replace' ? '替换打点' : confirmation === 'clear' ? '清空 ' + cues.length + ' 个打点' : '放弃录音' }}</button>
      </div>
    </dialog>
  </div>
</template>

<style scoped>
.studio-page { max-width: 1160px; }
.studio-segment-count { color: rgb(var(--text-tertiary)); }
.studio-console { min-width: 0; border: 1px solid rgb(var(--separator)); border-radius: 18px; background: rgb(var(--bg-surface)); box-shadow: 0 12px 40px rgb(var(--text-primary) / .035); }
.studio-console[data-state='playing'] { border-color: rgb(var(--accent) / .38); }
.studio-console:is([data-state='recording'], [data-state='interpreting'], [data-state='tail']) { border-color: rgb(var(--recording) / .38); }
.console-toolbar { display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: 12px; padding: 12px 20px; border-bottom: 1px solid rgb(var(--separator)); }
.mode-switch { display: flex; gap: 2px; padding: 3px; border-radius: 10px; background: rgb(var(--bg-window)); border: 1px solid rgb(var(--separator) / .7); }
.mode-btn { min-height: 32px; border: 1px solid transparent; border-radius: 7px; color: rgb(var(--text-secondary)); padding: 5px 10px; font-size: var(--type-meta); font-weight: 500; transition: background-color .15s, color .15s; }
.mode-btn:not(:disabled):hover { color: rgb(var(--text-primary)); background: rgb(var(--bg-elevated) / .7); }
.mode-btn[aria-pressed='true'] { color: rgb(var(--text-primary)); background: rgb(var(--bg-elevated)); border-color: rgb(var(--separator)); box-shadow: 0 1px 3px rgb(var(--text-primary) / .05); }
.mode-btn:disabled { opacity: .55; }
.waveform-layout { display: grid; min-width: 0; align-items: center; gap: 16px; padding: 20px; }
.source-video { aspect-ratio: 16 / 9; max-height: 240px; width: 100%; align-self: center; object-fit: contain; border-radius: 12px; background: rgb(var(--bg-window)); }
.waveform-canvas { position: relative; overflow: hidden; padding: 8px 8px 2px; border-radius: 14px; background: rgb(var(--bg-window)); }
.waveform-canvas[aria-disabled='true'] { cursor: not-allowed; }
.waveform-canvas :deep(canvas) { display: block; }
.waveform-notice { position: absolute; inset: 12px 12px auto; display: flex; justify-content: center; align-items: center; gap: 8px; padding: 6px 8px; border-radius: 8px; color: rgb(var(--text-secondary)); background: rgb(var(--bg-elevated) / .96); pointer-events: none; text-align: center; font-size: var(--type-meta); }
.source-range { width: 100%; margin-top: 16px; height: 22px; accent-color: rgb(var(--accent)); cursor: pointer; touch-action: pan-y; }
.source-range:focus-visible { outline-offset: 5px; }
.source-range:disabled { cursor: not-allowed; opacity: .45; }
.timeline-labels { display: flex; justify-content: space-between; gap: 12px; margin-top: 4px; color: rgb(var(--text-secondary)); font-size: var(--type-meta); }
.cue-tools { display: flex; flex-wrap: wrap; align-items: center; gap: 4px; padding: 0 16px 16px; }
.cue-tool-active { color: rgb(var(--accent-text)); background: rgb(var(--accent) / .08); border-color: rgb(var(--accent) / .3); }
.cue-chip { display: inline-flex; align-items: center; gap: 6px; padding: 4px 5px 4px 10px; border-radius: 8px; background: rgb(var(--bg-window)); color: rgb(var(--text-secondary)); font-size: var(--type-meta); }
.cue-chip[data-upcoming='true'] { color: rgb(var(--accent-text)); background: rgb(var(--accent) / .075); }
.cue-toast { margin: 0; color: rgb(var(--positive)); }
.cue-remove { display: grid; place-items: center; width: 26px; height: 26px; border-radius: 6px; }
.cue-remove:not(:disabled):hover { background: rgb(var(--accent) / .1); }
.console-control { position:sticky; top:0; z-index:4; display:flex; flex-wrap:wrap; align-items:center; gap:12px; justify-content:space-between; min-height:124px; padding:14px 20px; background:rgb(var(--bg-surface)); border-radius:18px 18px 0 0; border-bottom:1px solid rgb(var(--separator)); transition:box-shadow .16s; }
.transport-copy { flex:1 1 220px; display:grid; gap:5px; }
.console-control .type-caption { max-width:46ch; }
.studio-console[data-state='playing'] .console-control { box-shadow:inset 0 3px rgb(var(--accent)); }
.studio-console:is([data-state='recording'], [data-state='interpreting'], [data-state='tail']) .console-control { box-shadow:inset 0 3px rgb(var(--recording)); }
.console-status { display: flex; align-items: center; gap: 12px; min-height: 32px; }
.console-status-title { color: rgb(var(--text-primary)); font-size: var(--type-title); font-weight: 600; letter-spacing: -.025em; }
.status-dot { flex-shrink: 0; width: 9px; height: 9px; border-radius: 50%; }
.playing-dot { background: rgb(var(--accent)); box-shadow: 0 0 0 6px rgb(var(--accent) / .09); }
.recording-dot { background: rgb(var(--recording)); animation: recording-pulse 1.8s ease-out infinite; }
.completed-icon { color: rgb(var(--positive)); }
.recording-meter { display: flex; align-items: center; gap: 20px; height: 36px; }
.meter-bars { display: flex; height: 36px; align-items: center; gap: 3px; }
.meter-bars span { width: 3px; border-radius: 2px; background: rgb(var(--recording)); transition: height .08s linear; }
.recording-time { color:rgb(var(--recording)); font-size:1.125rem; font-weight:600; }
.meter-bars { max-width:42%; overflow:hidden; }
.console-actions { display: flex; flex-wrap: wrap; align-items: center; justify-content: center; gap: 10px; margin-top: 4px; }
.console-options { display:flex; flex-wrap:wrap; gap:16px; border-top:1px solid rgb(var(--separator)); padding:12px 20px; color:rgb(var(--text-secondary)); font-size:var(--type-meta); }
.console-actions .key { min-width: 36px; margin-left: 6px; font-size: var(--type-meta); line-height: 1.25; }
.console-actions .btn-primary .key { background: rgb(255 255 255 / .14); border-color: rgb(255 255 255 / .32); color: inherit; box-shadow: none; }
.studio-import { display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: 10px; margin-top: 20px; padding: 12px 2px; }
.console-actions { margin-top:0; justify-content:flex-start; }
.console-actions .btn-primary { border-radius:12px; }
.timeline { container-type:inline-size; }
#cue-list { display:flex; flex-wrap:wrap; align-content:start; gap:6px; max-height:9rem; padding:6px 16px 14px; overflow:auto; }
.cue-chip { flex:0 0 auto; }
.cue-switch[aria-expanded="true"] { color:rgb(var(--accent-text)); }
@media (min-width: 1100px) {
  .timeline.has-cues { display:grid; grid-template-columns:minmax(0,1fr) 176px; }
  .has-cues #cue-list { grid-column:2; grid-row:1/4; max-height:340px; gap:4px; border-left:1px solid rgb(var(--separator)); padding:12px; }
  .has-cues .cue-chip { width:100%; }
}
@container (min-width: 610px) {
  .waveform-layout:has(video) { grid-template-columns:minmax(180px, 1fr) minmax(0, 1.7fr); }
}
@media (max-height: 760px) {
  .studio-page { padding-top:12px; }
  .studio-page .page-toolbar { margin-bottom:10px; }
  .console-toolbar { padding-block:7px; }
  .waveform-layout { padding-block:10px; }
  .source-range { margin-top:6px; }
  .console-control { min-height:110px; padding-block:10px; }
  .source-video { max-height:166px; }
}
@media (max-height:520px), (max-width:740px) {
  .console-control { position:static; }
}
@keyframes recording-pulse { 0% { box-shadow: 0 0 0 1px rgb(var(--recording) / .2); } 80%, 100% { box-shadow: 0 0 0 9px rgb(var(--recording) / 0); } }
@media (max-width: 640px) { .studio-console { border-radius: 18px; } .console-toolbar { padding: 16px; } .waveform-layout { padding: 20px 16px 16px; } .cue-tools { padding-inline: 16px; } .console-control { padding: 16px; } .recording-meter { gap: 12px; } }
@media (prefers-reduced-motion: reduce) { .recording-dot { animation: none; box-shadow: 0 0 0 5px rgb(var(--recording) / .08); } .meter-bars span, .console-control, .mode-btn { transition: none; } }
</style>
