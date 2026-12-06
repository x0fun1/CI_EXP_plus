<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { AudioLines, Check, ChevronRight, Flag, FolderOpen, LoaderCircle, Mic, Pause, Play, RotateCcw, Square, Volume2, X } from 'lucide-vue-next'
import WaveSurfer from 'wavesurfer.js'
import Regions from 'wavesurfer.js/dist/plugins/regions.esm.js'
import { clock, errorText, mergeSegment, services, type Segment, type Session } from '../api'
import { boundedRecordingEnd, nextCueAfter, normalizeCuePoints } from '../cues'
import { Microphone, wavBase64 } from '../recorder'
import { waveformPeaks } from '../waveform_peaks'
import RuntimeErrorNotice from '../components/RuntimeErrorNotice.vue'

const props = defineProps<{ session: Session; importing: boolean; importError: string }>()
const emit = defineEmits<{ locked: [value: boolean]; session: [value: Session]; review: []; browse: [] }>()
type Phase = 'loading' | 'ready' | 'preparing' | 'playing' | 'paused' | 'cue' | 'recording' | 'saving' | 'unsaved' | 'completed'
const phase = ref<Phase>('loading')
const mode = ref<'blind' | 'preset'>('blind')
const speed = ref(1)
const beep = ref(localStorage.getItem('beep') !== 'off')
const denoise = ref(localStorage.getItem('denoise') !== 'off')
const error = ref('')
const waveError = ref('')
const segments = ref<Segment[]>([])
const cues = ref<number[]>([])
const cueTool = ref(false)
const cueSaving = ref(false)
const ending = ref(false)
const compatible = ref(false)
const waveLoading = ref(true)
const loaded = ref(false)
const position = ref(0)
const elapsed = ref(0)
const levels = ref<number[]>(Array(29).fill(0))
const player = ref<HTMLMediaElement>()
const waveform = ref<HTMLDivElement>()
const microphone = new Microphone()
const duration = computed(() => props.session.durationMs)
const latestEnd = computed(() => segments.value.at(-1)?.sourceEndMs ?? 0)
const locked = computed(() => ['preparing', 'cue', 'recording', 'saving', 'unsaved'].includes(phase.value) || ending.value)
const editable = computed(() => ['ready', 'paused'].includes(phase.value) && loaded.value && !ending.value && !props.importing)
const canEditCue = computed(() => editable.value && mode.value === 'preset' && !cueSaving.value)
const nextCue = computed(() => mode.value === 'preset' ? nextCueAfter(cues.value, segmentStart.value) : undefined)
const segmentStart = ref(0)

let segmentEnd = 0
let began = 0
let lastMeter = 0
let sampleFrame = 0
let wave: WaveSurfer | undefined
let regions: Regions | undefined
let peaks = new Float32Array([0, 0])
const markers = new Map<number, { region: ReturnType<Regions['addRegion']>; label: HTMLSpanElement }>()
let markerResize: ResizeObserver | undefined
let fallback = false
let wav: Blob | undefined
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
  saving: { label: '正在保存本段', detail: '正在写入独立录音切片' },
  unsaved: { label: '本段录音待保存', detail: '重试保存，或确认放弃本段录音' },
  completed: { label: '练习已完成', detail: '可以回听原文与译文并生成诊断报告' },
}

watch(locked, value => emit('locked', value), { flush: 'sync' })
watch(speed, value => { if (player.value) player.value.playbackRate = value })
watch(beep, value => localStorage.setItem('beep', value ? 'on' : 'off'))
watch(denoise, value => {
  localStorage.setItem('denoise', value ? 'on' : 'off')
  microphone.release()
})
watch([editable, canEditCue, cues, segments], () => drawMarkers())
watch(editable, value => wave?.setOptions({ interact: value }))

function drawMarkers() {
  if (!regions || !wave?.getDuration()) return
  const saved = new Set(segments.value.map(segment => segment.sourceEndMs))
  const points = normalizeCuePoints([...cues.value, ...saved], duration.value)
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
      label.style.cssText = 'position:absolute;left:0;white-space:nowrap;pointer-events:none;border-radius:4px;background:#4338ca;color:white;font:10px/16px monospace;padding:0 4px'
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
    const x = width * ms / duration.value
    const lane = laneEnds.findIndex(end => x >= end)
    if (lane >= 0) laneEnds[lane] = x + text.length * 7 + 10
    if (marker.label.textContent !== text) marker.label.textContent = text
    marker.label.hidden = lane < 0
    if (lane >= 0) marker.label.style.top = `${lane * 18}px`
    if (!marker.region.element) continue
    marker.region.element.title = `${text} · ${clock(ms, true)}`
    marker.region.element.style.borderLeft = `2px dashed ${saved.has(ms) ? '#10b981' : '#818cf8'}`
  }
}

function rebuildColors() {
  wave?.setOptions({ waveColor: document.documentElement.classList.contains('dark') ? '#516184' : '#a7afd1' })
}

function setupWave() {
  if (wave || !waveform.value || !player.value) return
  regions = Regions.create()
  wave = WaveSurfer.create({
    container: waveform.value, media: player.value, peaks: [peaks], duration: duration.value / 1000,
    height: 111, barWidth: 2, barGap: 2, barRadius: 2, cursorWidth: 2,
    cursorColor: '#a5b4fc', waveColor: '#516184', progressColor: '#6366f1',
    interact: editable.value, plugins: [regions],
  })
  rebuildColors()
  wave.on('ready', drawMarkers)
  markerResize = new ResizeObserver(drawMarkers)
  markerResize.observe(waveform.value)
  wave.on('click', fraction => {
    if (!editable.value) return
    const ms = Math.round(fraction * duration.value)
    if (cueTool.value && canEditCue.value) {
      seek(position.value)
      void addCue(ms)
    } else seek(ms)
  })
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
  cueSaving.value = true
  try {
    const saved = await services().SegmentService.SetCuePoints(props.session.id, normalizeCuePoints(points, duration.value))
    cues.value = normalizeCuePoints(saved, duration.value)
  }
  catch (cause) { error.value = errorText(cause) }
  finally { cueSaving.value = false; drawMarkers() }
}

async function addCue(ms: number) {
  if (ms > latestEnd.value && ms < duration.value && !cues.value.includes(ms)) await saveCues([...cues.value, ms])
}

function seek(ms: number) {
  if (!editable.value || !player.value) return
  const limit = Math.max(latestEnd.value, Math.min(duration.value - 1, Math.floor(player.value.duration * 1000) - 1))
  const next = Math.min(limit, Math.max(latestEnd.value, ms))
  player.value.currentTime = next / 1000
  position.value = next
  segmentStart.value = next
}

function updateTime() {
  const audio = player.value
  if (!audio || !loaded.value || phase.value !== 'playing') return
  position.value = Math.min(duration.value, Math.round(audio.currentTime * 1000))
  const boundary = nextCue.value
  if (boundary !== undefined && position.value >= boundary) void startRecording(boundary)
}

function loop(now: number) {
  if (phase.value === 'playing') updateTime()
  if (phase.value === 'recording') {
    elapsed.value = now - began
    if (now - lastMeter > 48) {
      lastMeter = now
      levels.value = [...levels.value.slice(1), microphone.level()]
    }
  }
  if (active && (phase.value === 'playing' || phase.value === 'recording')) sampleFrame = requestAnimationFrame(loop)
}

function startFrames() {
  cancelAnimationFrame(sampleFrame)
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
  loaded.value = true
  compatible.value = false
  if (phase.value === 'loading' && active) phase.value = props.session.status === 'completed' ? 'completed' : 'ready'
  drawMarkers()
}

async function mediaError() {
  if (!active || compatible.value || !player.value) return
  const audio = player.value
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
    await audio.play()
    if (!active) { audio.pause(); return }
    phase.value = 'playing'
    startFrames()
  } catch (cause) { if (active) { error.value = errorText(cause); phase.value = 'paused' } }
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
    microphone.start()
    elapsed.value = 0
    levels.value = Array(29).fill(0)
    began = performance.now()
    lastMeter = began
    phase.value = 'recording'
    startFrames()
  } catch (cause) {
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
  void startRecording(duration.value)
}

async function saveRecording() {
  if (phase.value !== 'recording' && phase.value !== 'unsaved') return
  phase.value = 'saving'
  error.value = ''
  try {
    wav ??= await microphone.stop()
    const segment = await services().SegmentService.SaveRecording(props.session.id, segmentStart.value, segmentEnd, await wavBase64(wav))
    wav = undefined
    if (!active) return
    if (!segments.value.some(item => item.id === segment.id)) segments.value = mergeSegment(segments.value, segment)
    segmentStart.value = segment.sourceEndMs
    const completed = segment.sourceEndMs >= duration.value
    emit('session', { ...props.session, updatedAt: segment.createdAt, status: completed ? 'completed' : 'practicing' })
    phase.value = completed ? 'completed' : 'paused'
    if (completed) {
      microphone.release()
      emit('review')
    } else await play()
  } catch (cause) { if (active) { error.value = errorText(cause); phase.value = 'unsaved' } }
}

async function discardRecording() {
  wav = undefined
  microphone.release()
  phase.value = 'paused'
  seek(segmentStart.value)
  error.value = ''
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
  if (event.isComposing || event.repeat || event.ctrlKey || event.metaKey || event.altKey || event.defaultPrevented ||
    (event.target instanceof HTMLElement && event.target.closest('input,select,textarea,dialog,[contenteditable]'))) return
  if (event.code === 'Space' && phase.value === 'playing') { event.preventDefault(); manualCut() }
  if (event.key === 'Enter' && phase.value === 'recording') { event.preventDefault(); void saveRecording() }
}

onMounted(async () => {
  window.addEventListener('keydown', shortcut)
  try {
    const { SegmentService } = services()
    const [history, points] = await Promise.all([SegmentService.ListSegments(props.session.id), SegmentService.GetCuePoints(props.session.id)])
    if (!active) return
    segments.value = history
    cues.value = normalizeCuePoints(points, duration.value)
    mode.value = cues.value.length ? 'preset' : 'blind'
    segmentStart.value = latestEnd.value
    position.value = latestEnd.value
    if (props.session.status === 'completed') phase.value = 'completed'
    await loadSource()
  } catch (cause) { if (active) error.value = errorText(cause) }
})

onBeforeUnmount(() => {
  active = false
  cancelAnimationFrame(sampleFrame)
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
  <div class="page-wrap">
    <header class="mb-6 flex flex-wrap items-end justify-between gap-4">
      <div>
        <h1 class="page-title">交传练习室</h1>
        <div class="muted mt-2 flex items-center gap-2.5"><span class="max-w-[45vw] truncate" :title="session.title">{{ session.title }}</span><span aria-hidden="true">·</span><span class="number">{{ clock(duration) }}</span></div>
      </div>
      <button v-if="phase !== 'completed' && segments.length" type="button" class="btn" :disabled="locked || importing" @click="finish"><Flag :size="15" />结束练习并进入复盘</button>
    </header>

    <RuntimeErrorNotice v-if="error || importError" :message="error || importError" class="mb-4" />
    <RuntimeErrorNotice :message="waveError" only-ffmpeg class="mb-4" />
    <div class="grid min-w-0 gap-5">
        <section class="surface min-w-0 overflow-hidden" aria-label="原声和波形">
          <div class="divider flex flex-wrap items-center justify-between gap-3 border-b px-5 py-3.5">
            <div class="flex items-center gap-2.5 font-semibold"><AudioLines :size="19" class="accent" />原声时间轴</div>
            <div class="flex flex-wrap items-center gap-2">
              <div class="flex rounded-lg bg-[rgb(var(--subtle))] p-0.5" aria-label="分段模式">
                <button v-for="item in (['blind', 'preset'] as const)" :key="item" type="button" class="mode-btn" :aria-pressed="mode === item" :disabled="!editable || cueSaving" @click="mode = item; cueTool = false">{{ item === 'blind' ? '实时盲听' : '预设打点' }}</button>
              </div>
              <label class="flex items-center gap-2"><span class="sr-only">播放倍速</span><select v-model.number="speed" class="field number w-[84px] px-2 py-1.5 pr-1" aria-label="播放倍速" :disabled="locked"><option v-for="rate in [0.75, 1, 1.25, 1.5]" :key="rate" :value="rate">{{ rate.toFixed(2) }}×</option></select></label>
            </div>
          </div>
          <div class="grid min-w-0 gap-4 px-5 py-5" :class="session.mediaType === 'video' ? 'lg:grid-cols-[minmax(160px,1fr)_minmax(0,2fr)]' : ''">
            <video v-if="session.mediaType === 'video'" ref="player" class="aspect-video max-h-52 w-full self-center rounded-lg bg-black object-contain" playsinline preload="metadata" @loadedmetadata="metadata" @timeupdate="updateTime" @ended="endOfSource" @error="mediaError"></video>
            <audio v-else ref="player" preload="metadata" @loadedmetadata="metadata" @timeupdate="updateTime" @ended="endOfSource" @error="mediaError"></audio>
            <div class="min-w-0">
              <div class="relative overflow-hidden rounded-xl bg-[rgb(var(--bg))] px-2 pb-1 pt-2" :class="cueTool ? 'cursor-crosshair' : ''" aria-label="原声波形">
                <div ref="waveform" class="waveform min-h-[111px]"></div>
                <p v-if="compatible || waveLoading || waveError" class="pointer-events-none absolute inset-x-3 top-3 flex items-center justify-center gap-2 rounded px-2 py-1 text-center text-xs quiet" :title="waveError">
                  <LoaderCircle v-if="compatible || waveLoading" :size="14" class="animate-spin" />{{ compatible ? '正在转换为可播放格式…' : waveLoading ? '正在生成波形…' : '波形不可用，仍可使用进度条' }}
                </p>
              </div>
              <input type="range" class="mt-3 w-full" aria-label="原声进度" :min="latestEnd" :max="duration" :value="position" :disabled="!editable || latestEnd >= duration" @input="seek(Number(($event.target as HTMLInputElement).value))">
              <div class="number quiet mt-1.5 flex justify-between text-xs"><span>{{ clock(position, true) }}</span><span>{{ clock(duration, true) }}</span></div>
            </div>
          </div>
          <div v-if="mode === 'preset'" class="divider flex flex-wrap items-center gap-2.5 border-t px-5 py-3">
            <button type="button" class="btn" :class="cueTool ? 'pill-indigo' : ''" :aria-pressed="cueTool" :disabled="!canEditCue" @click="cueTool = !cueTool"><Flag :size="14" />{{ cueTool ? '结束打点' : '在波形上打点' }}</button>
            <button type="button" class="btn-ghost" :disabled="!canEditCue || position <= latestEnd || position >= duration" @click="addCue(position)">在当前位置打点</button>
            <div v-for="(ms, index) in cues" :key="ms" class="pill gap-1.5" :class="ms > latestEnd ? 'pill-indigo' : ''">
              <button type="button" class="number" :disabled="!editable || ms <= latestEnd" :aria-label="`定位打点 ${index + 1}`" @click="seek(ms)">{{ index + 1 }} · {{ clock(ms, true) }}</button>
              <button type="button" class="rounded p-0.5 hover:bg-indigo-500/20" :aria-label="`删除打点 ${index + 1}`" :disabled="!canEditCue || ms <= latestEnd" @click="saveCues(cues.filter(point => point !== ms))"><X :size="12" /></button>
            </div>
            <p v-if="cueTool" class="quiet w-full text-xs">点击波形添加，拖动虚线调整位置。</p>
          </div>
        </section>

        <section class="surface flex min-h-[260px] flex-col items-center justify-center gap-4 px-5 py-6 text-center" aria-label="练习控制">
          <div class="flex items-center gap-3" aria-live="polite">
            <span v-if="phase === 'recording'" class="record-indicator h-3 w-3 rounded-full bg-rose-500"></span>
            <span v-else-if="phase === 'playing'" class="play-indicator h-3 w-3 rounded-full bg-indigo-500"></span>
            <LoaderCircle v-else-if="locked && phase !== 'unsaved'" :size="19" class="accent animate-spin" />
            <Check v-else-if="phase === 'completed'" :size="22" class="text-emerald-500" />
            <h2 class="text-2xl font-semibold tracking-tight">{{ statusInfo[phase].label }}</h2>
          </div>
          <div v-if="phase === 'recording'" class="flex items-center gap-4" aria-label="麦克风实时音量">
            <div class="flex h-9 items-center gap-[3px]" aria-hidden="true"><span v-for="(level, n) in levels" :key="n" class="w-[3px] rounded-full bg-rose-500 transition-[height]" :style="{ height: `${3 + 30 * level}px`, opacity: 0.45 + n / levels.length * 0.55 }"></span></div>
            <span class="number min-w-[75px] text-lg text-rose-500">{{ clock(elapsed, true) }}</span>
          </div>
          <p v-else class="muted text-sm">{{ statusInfo[phase].detail }}</p>

          <div class="flex flex-wrap justify-center gap-2.5">
            <button v-if="phase === 'playing'" type="button" class="btn-primary min-h-11" @click="manualCut"><Mic :size="17" />暂停并开始口译<kbd class="key ml-1">Space</kbd></button>
            <button v-if="phase === 'playing'" type="button" class="btn min-h-11" @click="pause"><Pause :size="16" />暂停播放</button>
            <button v-if="phase === 'recording'" type="button" class="btn min-h-11 border-rose-500 bg-rose-600 text-white hover:!bg-rose-500" @click="saveRecording"><Square :size="15" />{{ segmentEnd >= duration ? '保存录音并进入复盘' : '结束本段并播放下一段' }}<kbd class="key ml-1">Enter</kbd></button>
            <button v-if="phase === 'ready' || phase === 'paused'" type="button" class="btn-primary min-h-11" :disabled="!editable || cueSaving" @click="play"><Play :size="17" />{{ phase === 'ready' ? '开始练习' : '继续播放' }}</button>
            <template v-if="phase === 'unsaved'"><button type="button" class="btn-primary" @click="saveRecording"><RotateCcw :size="15" />重试保存</button><button type="button" class="btn-danger" @click="discardRecording">放弃本段</button></template>
            <button v-if="phase === 'completed'" type="button" class="btn-primary min-h-11" @click="emit('review')">进入复盘<ChevronRight :size="16" /></button>
          </div>

          <div v-if="phase !== 'completed'" class="muted flex flex-wrap items-center justify-center gap-5 text-xs">
            <label class="flex cursor-pointer items-center gap-1.5"><input v-model="beep" type="checkbox" :disabled="locked"><Volume2 :size="14" />提示音</label>
            <label class="flex cursor-pointer items-center gap-1.5"><input v-model="denoise" type="checkbox" :disabled="!editable">麦克风降噪</label>
          </div>
        </section>
        <div v-if="!locked && phase !== 'playing'" class="dropzone divider flex flex-wrap items-center justify-between gap-2 rounded-xl border border-dashed px-4 py-3">
          <p class="quiet text-xs">也可以拖入新的音视频素材，开启另一场练习。</p>
          <button class="btn-ghost" type="button" :disabled="importing" @click="emit('browse')"><FolderOpen :size="15" />{{ importing ? '导入中…' : '选择新素材' }}</button>
        </div>
    </div>
  </div>
</template>

<style scoped>
.mode-btn { border-radius: 6px; color: rgb(var(--muted)); padding: 6px 10px; font-size: 12px; font-weight: 600; }
.mode-btn[aria-pressed='true'] { color: rgb(var(--accent-text)); background: rgb(var(--accent) / .14); }
</style>
