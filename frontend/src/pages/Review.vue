<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, shallowRef } from 'vue'
import { AudioLines, ChevronDown, ChevronRight, Download, FileText, LoaderCircle, Mic, Pause, Play, RotateCcw, Settings2, Sparkles, TriangleAlert } from 'lucide-vue-next'
import { clock, errorText, mergeSegment, services, startReviewProcessing, type AIFeedback, type ASRModelInfo, type LLMProfile, type PromptTemplate, type ReviewProgress, type Segment, type Session } from '../api'
import { asrLabel, reviewTrackBounds, reviewTrackKinds, reviewTrackLabel, reviewTrackText, reviewTrackTranscript, type ReviewTrackKind } from '../review_tracks'
import { useVirtualRows } from '../virtual_rows'

const props = defineProps<{ session: Session; suspended?: boolean }>()
const emit = defineEmits<{ profiles: []; asrSettings: []; studio: []; practice: [session: Session] }>()
const segments = shallowRef<Segment[]>([])
const segmentKeys = shallowRef<string[]>([])
const segmentIndex = new Map<string, number>()
const expanded = ref(new Set<string>())
const reviewList = ref<HTMLElement>()
const profiles = ref<LLMProfile[]>([])
const templates = ref<PromptTemplate[]>([])
const profileID = ref('')
const templateID = ref('')
const loading = ref(true)
const error = ref('')
const exportPath = ref('')
const exporting = ref(false)
const restarting = ref(false)
const busy = ref('')
const batch = ref<{ current: number; total: number }>()
const batchMessage = ref('')
const analysisErrors = ref<Record<string, string>>({})
const reviewProgress = ref<ReviewProgress>()
const reviewError = ref('')
const starting = ref(false)
const asrModels = ref<ASRModelInfo[]>([])
const sourcePlayer = ref<HTMLMediaElement>()
const targetPlayer = ref<HTMLAudioElement>()
const position = ref(0)
const track = ref<{ id: string; kind: ReviewTrackKind; index: number; start: number; end: number }>()
const playing = ref(false)
const buffering = ref(false)
let sourceURL = ''
let active = true
let mediaRequest: AbortController | undefined
let frame = 0
const unsubscribe: (() => void)[] = []
let progressEvent = 0
let progressQuery = 0
let modelsQuery = 0

const stage = computed(() => reviewProgress.value?.stage ?? 'idle')
const processing = computed(() => starting.value || stage.value === 'merging_audio' || stage.value === 'transcribing')
const merged = computed(() => Boolean(reviewProgress.value?.mergedAudioPath))
const percent = computed(() => Math.round(Math.max(0, Math.min(100, reviewProgress.value?.percent ?? 0))))
const activeModel = computed(() => asrModels.value.find(model => model.status === 'ready' && model.isActive))
const hasInstalledModel = computed(() => asrModels.value.some(model => model.status === 'ready'))
const needsModel = computed(() => stage.value === 'awaiting_model' && !activeModel.value)
const rerun = computed(() => stage.value === 'completed' || stage.value === 'error' || stage.value === 'canceled' || segments.value.some(segment => segment.asrStatus === 'done'))
const progressText = computed(() => {
  const model = reviewProgress.value?.modelName || '当前模型'
  switch (stage.value) {
    case 'merging_audio': return '正在生成原译交错融合音频…'
    case 'transcribing': return `正在使用 ${model} 统一识别文本…`
    case 'awaiting_model': return activeModel.value ? `已启用 ${activeModel.value.name}，可以开始识别。` : hasInstalledModel.value ? '请选择一个语音识别模型。' : '尚未安装语音识别模型。'
    case 'completed': return `${model} 已完成识别。`
    case 'canceled': return '识别已取消，可以重新开始。'
    case 'error': return '识别未完成。'
    default: return starting.value ? '正在准备复盘…' : merged.value ? '融合音频已就绪，可以开始识别。' : '从原译融合音频生成文稿。'
  }
})

function receiveProgress(progress: ReviewProgress) {
  if (progress.sessionId !== props.session.id) return
  progressEvent++
  reviewProgress.value = progress
}

async function refreshProgress() {
  const id = ++progressQuery
  const lastEvent = progressEvent
  try {
    const progress = await services().ReviewService.GetReviewProgress(props.session.id)
    if (active && id === progressQuery && lastEvent === progressEvent) reviewProgress.value = progress
  } catch (cause) { if (active && id === progressQuery) reviewError.value = errorText(cause) }
}

async function refreshModelAvailability() {
  const id = ++modelsQuery
  try {
    const available = await services().ASRModelManager.ListASRModels()
    if (active && id === modelsQuery) asrModels.value = available
  } catch (cause) { if (active && id === modelsQuery) reviewError.value = errorText(cause) }
}

async function transcribe() {
  if (props.session.status !== 'completed' || !segments.value.length || props.suspended || processing.value || busy.value || batch.value) return
  starting.value = true
  reviewError.value = ''
  try { await startReviewProcessing(props.session.id) }
  catch (cause) { if (active) reviewError.value = errorText(cause) }
  finally {
    if (active) await refreshProgress()
    starting.value = false
  }
}

function canAnalyze(segment: Segment) {
  return segment.asrStatus === 'done' && Boolean(segment.sourceText.trim()) && Boolean(segment.targetText.trim())
}

const analyzable = computed(() => segments.value.filter(canAnalyze))
const reportCache = new WeakMap<Segment, AIFeedback | null>()
function reportFor(segment: Segment) {
  if (!segment.aiFeedbackJson) return null
  if (reportCache.has(segment)) return reportCache.get(segment)!
  let parsed: AIFeedback | null = null
  try {
    const report = JSON.parse(segment.aiFeedbackJson) as AIFeedback
    if (typeof report?.score === 'number' && Array.isArray(report.omissions) && Array.isArray(report.mistranslations) && Array.isArray(report.deliverySuggestions)) parsed = report
  } catch { /* A corrupt report can be generated again from the transcript. */ }
  reportCache.set(segment, parsed)
  return parsed
}

const { rows: reviewRows, total: reviewHeight } = useVirtualRows(reviewList, () => segmentKeys.value, { size: 250, gap: 16, measure: true })
const visibleSegments = computed(() => reviewRows.value.map(row => {
  const segment = segments.value[row.index]
  return { row, segment, report: reportFor(segment) }
}))

function toggleReport(id: string, event: Event) {
  if ((event.currentTarget as HTMLDetailsElement).open) expanded.value.add(id)
  else expanded.value.delete(id)
}

function setSegments(data: Segment[]) {
  segments.value = data
  segmentIndex.clear()
  segmentKeys.value = data.map((segment, index) => {
    segmentIndex.set(segment.id, index)
    return segment.id
  })
}

function upsert(segment: Segment) {
  if (segment.sessionId !== props.session.id) return
  const index = segmentIndex.get(segment.id)
  if (index === undefined || segments.value[index].seqIndex !== segment.seqIndex) {
    setSegments(mergeSegment(segments.value, segment))
    return
  }
  const next = segments.value.slice()
  next[index] = segment
  segments.value = next
}

function pauseTrack() {
  sourcePlayer.value?.pause()
  targetPlayer.value?.pause()
  playing.value = false
  cancelAnimationFrame(frame)
}

function playbackTime() {
  if (!track.value || !playing.value) return
  const element = track.value.kind === 'source' ? sourcePlayer.value : targetPlayer.value
  if (!element) return
  position.value = Math.min(track.value.end - track.value.start, Math.max(0, Math.round(element.currentTime * 1000) - track.value.start))
  if (element.ended || (track.value.kind === 'source' && element.currentTime * 1000 >= track.value.end)) {
    pauseTrack()
    if (track.value.kind === 'source') element.currentTime = Math.min(element.duration, track.value.end / 1000)
  }
}

function tick() {
  playbackTime()
  if (playing.value) frame = requestAnimationFrame(tick)
}

function togglePlayback() {
  if (!track.value) return
  const index = segmentIndex.get(track.value.id)
  if (index !== undefined) void playTrack(segments.value[index], track.value.kind)
}

function waitForMedia(element: HTMLMediaElement, url: string, signal: AbortSignal): Promise<void> {
  if (signal.aborted) return Promise.reject(signal.reason)
  if (element.src === url && element.readyState >= 1 && !element.error) return Promise.resolve()
  return new Promise((resolve, reject) => {
    const timeout = window.setTimeout(() => settle(new Error('读取音频超时，请重试。')), 15000)
    const loaded = () => settle()
    const badFile = () => settle(new Error('无法播放音频，请检查文件是否可读取。'))
    const abort = () => settle(signal.reason)
    function settle(cause?: unknown) {
      window.clearTimeout(timeout)
      element.removeEventListener('loadedmetadata', loaded)
      element.removeEventListener('error', badFile)
      signal.removeEventListener('abort', abort)
      if (cause) reject(cause)
      else resolve()
    }
    element.addEventListener('loadedmetadata', loaded)
    element.addEventListener('error', badFile)
    signal.addEventListener('abort', abort, { once: true })
    element.src = url
    element.load()
  })
}

async function playTrack(segment: Segment, kind: ReviewTrackKind) {
  const previous = track.value
  if (previous?.id === segment.id && previous.kind === kind && playing.value) { pauseTrack(); return }
  mediaRequest?.abort()
  pauseTrack()
  error.value = ''
  const request = new AbortController()
  mediaRequest = request
  const isCurrent = () => active && mediaRequest === request && !request.signal.aborted
  const element = kind === 'source' ? sourcePlayer.value : targetPlayer.value
  if (!element) return
  const [start, end] = reviewTrackBounds(segment, kind)
  const previousPosition = previous?.id === segment.id && previous.kind === kind && position.value < end - start ? position.value : 0
  track.value = { id: segment.id, kind, index: segment.seqIndex, start, end }
  position.value = previousPosition
  buffering.value = true
  try {
    const { SessionService, SegmentService } = services()
    let url = kind === 'source' ? sourceURL || await SessionService.SourceURL(props.session.id) : await SegmentService.RecordingURL(segment.id)
    if (!isCurrent()) return
    try { await waitForMedia(element, url, request.signal) }
    catch (cause) {
      if (!isCurrent() || kind !== 'source' || url.includes('/media/preview/')) throw cause
      url = await SessionService.CompatibleSource(props.session.id)
      if (!isCurrent()) return
      await waitForMedia(element, url, request.signal)
    }
    if (!isCurrent()) return
    // Only the selected track can publish a successfully loaded source URL.
    if (kind === 'source') sourceURL = url
    if (start / 1000 >= element.duration) throw new Error('该片段的起始时间超出当前素材时长。')
    element.currentTime = Math.min(element.duration, (start + previousPosition) / 1000)
    await element.play()
    if (!isCurrent()) return
    playing.value = true
    tick()
  } catch (cause) {
    if (isCurrent()) error.value = errorText(cause)
  } finally { if (mediaRequest === request) buffering.value = false }
}

async function evaluate(segment: Segment, profile: string, template: string) {
  busy.value = segment.id
  delete analysisErrors.value[segment.id]
  try {
    const current = await services().LLMService.AnalyzeSegment(segment.id, profile, template)
    if (active) upsert(current)
    return true
  } catch (cause) {
    if (active) analysisErrors.value[segment.id] = errorText(cause)
    return false
  } finally { busy.value = '' }
}

async function analyze(segment?: Segment) {
  if (!profileID.value || !templateID.value || busy.value || batch.value || processing.value || props.suspended) return
  const profile = profileID.value
  const template = templateID.value
  batchMessage.value = ''
  if (segment) { await evaluate(segment, profile, template); return }
  const work = [...analyzable.value]
  const skipped = segments.value.length - work.length
  batch.value = { current: 0, total: work.length }
  let success = 0
  try {
    for (const [index, item] of work.entries()) {
      if (!active) return
      batch.value.current = index + 1
      if (await evaluate(item, profile, template)) success++
    }
    batchMessage.value = `已诊断 ${success} 段${work.length > success ? `，${work.length - success} 段失败` : ''}${skipped ? `，${skipped} 段等待完整文稿` : ''}。`
  } finally { batch.value = undefined }
}

async function exportReport(kind: 'mp3' | 'wav' | 'md' | 'merged') {
  if (exporting.value) return
  exporting.value = true
  error.value = ''
  exportPath.value = ''
  try {
    const api = services().ExportService
    if (kind === 'merged') exportPath.value = await api.ExportMergedAudio(props.session.id)
    else if (kind === 'md') exportPath.value = await api.ExportMarkdown(props.session.id)
    else exportPath.value = await api.ExportAudio(props.session.id, kind)
  } catch (cause) { error.value = errorText(cause) }
  finally { exporting.value = false }
}

async function restartPractice() {
  if (restarting.value) return
  restarting.value = true
  error.value = ''
  try {
    const nextSession = await services().SessionService.RestartPractice(props.session.id)
    if (active) emit('practice', nextSession)
  } catch (cause) {
    if (active) error.value = errorText(cause)
  } finally { restarting.value = false }
}

onMounted(async () => {
  unsubscribe.push(
    window.runtime.EventsOn<Segment>('asr:updated', upsert),
    window.runtime.EventsOn<Segment>('analysis:updated', upsert),
  )
  const completed = props.session.status === 'completed'
  if (completed) {
    unsubscribe.push(
      window.runtime.EventsOn<ReviewProgress>('review:progress', receiveProgress),
      window.runtime.EventsOn('asr:models_changed', () => { void refreshModelAvailability() }),
      window.runtime.EventsOn('asr:model_ready', () => { void refreshModelAvailability() }),
    )
    void refreshModelAvailability()
  }
  const initialProgress = completed ? refreshProgress() : undefined
  try {
    const { ConfigService, SegmentService } = services()
    const [data, configs, promptList] = await Promise.all([SegmentService.ListSegments(props.session.id), ConfigService.ListLLMProfiles(), ConfigService.ListPromptTemplates()])
    if (!active) return
    setSegments(segments.value.reduce(mergeSegment, data))
    profiles.value = configs
    templates.value = promptList
    profileID.value = (configs.find(item => item.isDefault) ?? configs[0])?.id ?? ''
    templateID.value = (promptList.find(item => item.isDefault) ?? promptList[0])?.id ?? ''
  } catch (cause) { error.value = errorText(cause) }
  finally { loading.value = false }
  await initialProgress
  if (active && completed && reviewProgress.value?.stage === 'idle') void transcribe()
})

onBeforeUnmount(() => {
  active = false
  unsubscribe.forEach(off => off())
  mediaRequest?.abort()
  pauseTrack()
})
</script>

<template>
  <div class="page-wrap">
    <header class="mb-6 flex flex-wrap items-end justify-between gap-4">
      <div><h1 class="page-title">双轨复盘</h1><p class="muted mt-2">{{ session.title }} <span aria-hidden="true">·</span> {{ segments.length }} 个片段</p></div>
      <div class="flex flex-wrap gap-2">
        <button v-if="session.status === 'completed'" type="button" class="btn" :disabled="restarting || suspended" :aria-busy="restarting" @click="restartPractice">
          <LoaderCircle v-if="restarting" :size="16" class="animate-spin" /><RotateCcw v-else :size="16" />重新练习
        </button>
        <details class="export-menu relative">
          <summary class="btn list-none" :aria-disabled="!segments.length || exporting"><Download :size="16" />导出音频<ChevronDown :size="14" /></summary>
          <div class="surface absolute right-0 top-[calc(100%+6px)] z-20 grid min-w-36 gap-1 p-1.5 shadow-lg">
            <button class="btn-ghost justify-start" type="button" :disabled="!segments.length || exporting" @click="exportReport('mp3'); ($event.currentTarget as HTMLElement).closest('details')?.removeAttribute('open')">导出 MP3</button>
            <button class="btn-ghost justify-start" type="button" :disabled="!segments.length || exporting" @click="exportReport('wav'); ($event.currentTarget as HTMLElement).closest('details')?.removeAttribute('open')">导出 WAV</button>
          </div>
        </details>
        <button v-if="merged" type="button" class="btn" :disabled="exporting" @click="exportReport('merged')"><Download :size="16" />导出原译融合音频</button>
        <button type="button" class="btn" :disabled="!segments.length || exporting" @click="exportReport('md')"><FileText :size="16" />导出 Markdown</button>
      </div>
    </header>

    <div v-if="error" class="notice-error mb-4" role="alert"><TriangleAlert :size="17" class="mt-0.5 shrink-0" />{{ error }}</div>
    <p v-if="exporting" class="notice-info mb-4" role="status"><LoaderCircle :size="17" class="shrink-0 animate-spin" />正在导出…</p>
    <p v-if="exportPath" class="notice-info mb-4" role="status"><Download :size="17" class="shrink-0" />已导出到 {{ exportPath }}</p>

    <section v-if="session.status === 'completed' && segments.length" class="surface mb-5 grid gap-4 p-4 sm:p-5" aria-labelledby="review-asr-title">
      <div class="flex flex-wrap items-start justify-between gap-3">
        <div class="flex flex-col gap-2.5">
          <h2 id="review-asr-title" class="flex items-center gap-2 font-semibold"><AudioLines :size="18" class="accent" />统一语音识别</h2>
          <div class="flex flex-wrap items-center gap-1.5">
            <span class="pill" :class="merged ? 'pill-green' : stage === 'merging_audio' ? 'pill-indigo' : ''">融合音频</span>
            <ChevronRight :size="14" class="quiet" />
            <span class="pill" :class="stage === 'completed' ? 'pill-green' : stage === 'transcribing' ? 'pill-indigo' : ''">语音识别</span>
          </div>
        </div>
        <button v-if="needsModel" type="button" class="btn-primary" :disabled="suspended" @click="emit('asrSettings')"><Settings2 :size="16" />{{ hasInstalledModel ? '选择模型' : '前往一键下载' }}</button>
        <button v-else type="button" class="btn" :disabled="processing || suspended || !!busy || !!batch" @click="transcribe">
          <LoaderCircle v-if="processing" :size="16" class="animate-spin" /><RotateCcw v-else-if="rerun" :size="16" /><Play v-else :size="16" />{{ processing ? '处理中…' : rerun ? '重新识别' : '开始识别' }}
        </button>
      </div>
      <div class="grid gap-2 text-sm" role="status">
        <div class="flex flex-wrap items-center justify-between gap-2">
          <span class="muted">{{ progressText }}</span>
          <span v-if="stage === 'merging_audio' || stage === 'transcribing' || stage === 'completed'" class="number quiet text-xs">{{ percent }}%<template v-if="stage !== 'merging_audio' && reviewProgress?.totalSegments"> · {{ reviewProgress.completedSegments }}/{{ reviewProgress.totalSegments }} 段</template></span>
        </div>
        <progress v-if="processing || stage === 'completed'" class="h-2 w-full accent-indigo-500" :value="stage === 'idle' || (stage === 'merging_audio' && percent === 0) ? undefined : percent" max="100" aria-label="复盘识别进度"></progress>
      </div>
      <p v-if="reviewError || reviewProgress?.errorMsg" class="notice-error" role="alert"><TriangleAlert :size="17" class="mt-0.5 shrink-0" />{{ reviewError || reviewProgress?.errorMsg }}</p>
    </section>
    <p v-else-if="segments.length" class="notice-info mb-5" role="status"><AudioLines :size="17" class="mt-0.5 shrink-0" />结束练习后可生成原译融合音频并识别文稿。</p>

    <section class="surface mb-5 grid gap-4 p-4 sm:p-5" aria-label="AI 诊断工具栏">
      <div class="flex flex-wrap items-end gap-3">
        <label class="form-label min-w-[152px] flex-1 text-xs">大语言模型<select v-model="profileID" class="field text-sm" :disabled="!!busy || !!batch || !profiles.length"><option value="" disabled>未配置模型</option><option v-for="item in profiles" :key="item.id" :value="item.id">{{ item.name }}</option></select></label>
        <label class="form-label min-w-[152px] flex-1 text-xs">提示词模板<select v-model="templateID" class="field text-sm" :disabled="!!busy || !!batch || !templates.length"><option value="" disabled>未配置模板</option><option v-for="item in templates" :key="item.id" :value="item.id">{{ item.name }}</option></select></label>
        <button v-if="profiles.length && templates.length" type="button" class="btn-primary min-h-[41px]" :disabled="!profileID || !templateID || !analyzable.length || !!busy || !!batch || processing || suspended" @click="analyze()"><LoaderCircle v-if="batch" :size="17" class="animate-spin" /><Sparkles v-else :size="17" />{{ batch ? `诊断中 ${batch.current}/${batch.total}` : 'AI 全文诊断' }}</button>
        <button v-else type="button" class="btn-primary min-h-[41px]" @click="emit('profiles')"><Settings2 :size="16" />配置诊断模型</button>
      </div>
      <p v-if="batchMessage" class="muted text-xs" role="status">{{ batchMessage }}</p>
      <p v-else-if="!loading && segments.length && !analyzable.length" class="quiet text-xs">原文与译文均有识别文本后，即可开始 AI 诊断。</p>
    </section>

    <section v-show="track" class="surface mb-5 overflow-hidden" aria-label="正在回听">
      <div class="flex flex-wrap items-center gap-3 px-4 py-3">
        <button type="button" class="icon-btn" :aria-label="playing ? '暂停回听' : '继续回听'" :disabled="buffering" @click="togglePlayback">
          <LoaderCircle v-if="buffering" :size="19" class="animate-spin" /><Pause v-else-if="playing" :size="19" /><Play v-else :size="19" />
        </button>
        <span class="font-medium">片段 {{ track?.index }} · {{ track?.kind === 'source' ? '原文' : '译文' }}</span>
        <progress class="h-1.5 min-w-[80px] flex-1 accent-indigo-500" :value="position" :max="track ? track.end - track.start : 1" aria-label="回听进度"></progress>
        <span class="number quiet text-xs">{{ clock(position, true) }} / {{ clock(track ? track.end - track.start : 0, true) }}</span>
      </div>
      <video v-if="session.mediaType === 'video'" v-show="track?.kind === 'source'" ref="sourcePlayer" class="max-h-72 w-full bg-black" preload="none" playsinline @timeupdate="playbackTime" @ended="playbackTime"></video>
      <audio v-else ref="sourcePlayer" preload="none" @timeupdate="playbackTime" @ended="playbackTime"></audio>
      <audio ref="targetPlayer" preload="none" @timeupdate="playbackTime" @ended="playbackTime"></audio>
    </section>

    <div v-if="loading" class="surface quiet flex min-h-32 items-center justify-center gap-2"><LoaderCircle :size="18" class="animate-spin" />正在读取复盘片段</div>
    <div v-else-if="!segments.length" class="surface flex flex-col items-start gap-4 p-7"><p class="muted">本场练习还没有录音片段。</p><button class="btn-primary" type="button" @click="emit('studio')"><Mic :size="16" />返回练习室</button></div>
    <div v-else ref="reviewList" class="relative [overflow-anchor:none]" role="list" aria-label="复盘片段" :style="{ height: `${reviewHeight}px` }">
      <article v-for="{ row, segment, report } in visibleSegments" :key="row.key" class="surface absolute inset-x-0 min-w-0 overflow-hidden"
        role="listitem" :style="{ top: `${row.top}px` }" :data-virtual-row="row.key" :aria-posinset="row.index + 1" :aria-setsize="segments.length">
        <header class="divider flex flex-wrap items-center justify-between gap-2 border-b px-4 py-3.5 sm:px-5">
          <div class="flex items-center gap-2.5"><h2 class="font-semibold">片段 <span class="number">{{ String(segment.seqIndex).padStart(2, '0') }}</span></h2><span class="pill" :class="segment.asrStatus === 'done' ? 'pill-green' : segment.asrStatus === 'failed' ? 'pill-rose' : 'pill-indigo'">{{ asrLabel[segment.asrStatus] }}</span></div>
          <button v-if="canAnalyze(segment) && profileID && templateID" type="button" class="btn-ghost" :disabled="!!busy || !!batch || processing || suspended" @click="analyze(segment)">
            <LoaderCircle v-if="busy === segment.id" :size="15" class="animate-spin" /><RotateCcw v-else-if="report" :size="15" /><Sparkles v-else :size="15" />{{ busy === segment.id ? '诊断中…' : report ? '重新诊断' : '诊断本段' }}
          </button>
        </header>
        <button v-for="kind in reviewTrackKinds" :key="kind" type="button" class="track" :class="kind === 'source' ? 'divider border-b' : ''"
          :aria-label="`回听片段 ${segment.seqIndex} ${reviewTrackLabel[kind]}`" :disabled="kind === 'target' && !segment.targetAudioPath"
          :data-current="track?.id === segment.id && track.kind === kind" @click="playTrack(segment, kind)">
          <span class="flex items-center gap-2.5">
            <span class="track-icon"><Pause v-if="playing && track?.id === segment.id && track.kind === kind" :size="15" /><Play v-else :size="15" /></span>
            <span>
              <span class="flex items-center gap-1.5 font-semibold"><AudioLines v-if="kind === 'source'" :size="13" /><Mic v-else :size="13" />{{ reviewTrackLabel[kind] }}</span>
              <span class="number quiet mt-1 block text-[11px]">{{ kind === 'source' ? `${clock(segment.sourceStartMs, true)} – ${clock(segment.sourceEndMs, true)}` : clock(segment.targetDurationMs, true) }}</span>
            </span>
          </span>
          <span class="min-w-0 whitespace-pre-wrap break-words leading-relaxed" :class="reviewTrackText(segment, kind) ? '' : 'quiet'">{{ reviewTrackTranscript(segment, kind) }}</span>
        </button>
        <p v-if="analysisErrors[segment.id]" class="notice-error mx-4 my-3 sm:mx-5" role="alert"><TriangleAlert :size="16" class="mt-0.5 shrink-0" />{{ analysisErrors[segment.id] }}</p>
        <details v-if="report" class="report divider border-t bg-[rgb(var(--subtle))]" :open="expanded.has(segment.id)" @toggle="toggleReport(segment.id, $event)">
          <summary class="flex cursor-pointer list-none flex-wrap items-center gap-2 px-4 py-3 sm:px-5">
            <Sparkles :size="16" class="accent" /><span class="mr-1 font-semibold">AI 诊断</span><span class="pill pill-indigo number">{{ report.score }}/100</span><span class="pill pill-amber">漏译 {{ report.omissions.length }}</span><span class="pill pill-rose">错译 {{ report.mistranslations.length }}</span><span class="pill pill-green">表达 {{ report.deliverySuggestions.length }}</span><ChevronDown :size="16" class="chevron quiet ml-auto" />
          </summary>
          <div v-if="expanded.has(segment.id)" class="grid gap-4 px-4 pb-5 sm:px-5">
            <template v-for="group in [{ title: '漏译', items: report.omissions, tone: 'pill-amber' }, { title: '错译与偏差', items: report.mistranslations, tone: 'pill-rose' }]" :key="group.title">
              <section v-if="group.items.length" class="rounded-xl bg-[rgb(var(--surface))] p-4">
                <h3 class="pill mb-2.5" :class="group.tone">{{ group.title }}</h3>
                <ul class="grid gap-2.5"><li v-for="(issue, index) in group.items" :key="index" class="divider break-words border-b pb-2.5 leading-relaxed last:border-none last:pb-0"><p v-if="issue.sourceSnippet" class="muted text-xs">原文 · {{ issue.sourceSnippet }}</p><p v-if="issue.targetSnippet" class="muted text-xs">译文 · {{ issue.targetSnippet }}</p><p class="mt-1 whitespace-pre-wrap">{{ issue.explanation }}</p></li></ul>
              </section>
            </template>
            <section v-if="report.deliverySuggestions.length" class="rounded-xl bg-[rgb(var(--surface))] p-4"><h3 class="pill pill-green mb-2.5">表达与流畅度</h3><ul class="list-disc space-y-1.5 break-words pl-5 leading-relaxed"><li v-for="(item, index) in report.deliverySuggestions" :key="index">{{ item }}</li></ul></section>
            <section class="rounded-xl bg-[rgb(var(--surface))] p-4"><h3 class="pill pill-green mb-2.5">参考译文</h3><p class="whitespace-pre-wrap break-words leading-relaxed">{{ report.referenceTranslation }}</p></section>
          </div>
        </details>
      </article>
    </div>
  </div>
</template>

<style scoped>
.track { display: grid; width: 100%; grid-template-columns: 162px minmax(0, 1fr); align-items: start; gap: 14px; padding: 14px 20px; text-align: left; transition: background-color .15s; }
.track:not(:disabled):hover, .track[data-current='true'] { background: rgb(var(--accent) / .08); }
.track-icon { display: inline-grid; place-items: center; width: 30px; height: 30px; flex-shrink: 0; border-radius: 7px; color: rgb(var(--accent-text)); background: rgb(var(--accent) / .12); }
.report[open] .chevron { transform: rotate(180deg); }
.export-menu summary::-webkit-details-marker, .report summary::-webkit-details-marker { display: none; }
@media (max-width: 700px) { .track { grid-template-columns: 1fr; gap: 8px; } }
</style>
