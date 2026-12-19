<script setup lang="ts">
import { computed, watch, onBeforeUnmount, onMounted, ref, shallowRef } from 'vue'
import { AudioLines, Columns2, ChevronDown, ChevronRight, Download, FileText, LoaderCircle, Mic, Pause, Play, RotateCcw, Settings2, Sparkles, TriangleAlert } from 'lucide-vue-next'
import { clock, errorText, mergeSegment, practiceLabel, services, startReviewProcessing, type ASRModelInfo, type LLMProfile, type PracticeMode, type PromptTemplate, type ReviewProgress, type Segment, type Session } from '../api'
import RuntimeErrorNotice from '../components/RuntimeErrorNotice.vue'
import { asrLabel, reviewTrackKinds, reviewTrackLabel, reviewTrackText, reviewTrackTranscript } from '../review_tracks'
import { reportFor } from '../comparison'
import { useReviewPlayer } from '../review_player'
import { useVirtualRows } from '../virtual_rows'
import SimultaneousPlayer from '../components/SimultaneousPlayer.vue'

const props = defineProps<{ session: Session; practiceMode: PracticeMode; suspended?: boolean }>()
const simultaneous = computed(() => props.session.practiceMode === 'simultaneous')
const syncPlayer = ref<InstanceType<typeof SimultaneousPlayer>>()
const emit = defineEmits<{ compare: [session: Session]; profiles: []; asrSettings: []; studio: []; practice: [session: Session] }>()
const segments = shallowRef<Segment[]>([])
const reviewDuration = computed(() => segments.value.reduce((ms, item) => ms + item.targetDurationMs, 0))
const segmentKeys = shallowRef<string[]>([])
const segmentIndex = new Map<string, number>()
const expanded = ref(new Set<string>())
const reviewList = ref<HTMLElement>()
const exportMenu = ref<HTMLDetailsElement>()
const profiles = ref<LLMProfile[]>([])
const templates = ref<PromptTemplate[]>([])
const showAI = ref(false)
const showRecognition = ref(false)
const selectedForAI = ref<Segment>()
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
const { sourcePlayer, targetPlayer, position, track, playing, buffering, scrubbing, playTrack,
  playbackTime, seekTrack, finishScrubbing, stopPlayback: playFullSession } = useReviewPlayer(error, () => syncPlayer.value?.pause())
let active = true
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
    case 'merging_audio': return simultaneous.value ? '正在对齐原文与译文…' : '正在生成原译交错融合音频…'
    case 'transcribing': return `正在使用 ${model} 分别识别原文和译文…`
    case 'awaiting_model': return activeModel.value ? `已启用 ${activeModel.value.name}，可以开始识别。` : hasInstalledModel.value ? '请选择一个语音识别模型。' : '尚未安装语音识别模型。'
    case 'completed': return `${model} 已完成识别。`
    case 'canceled': return '识别已取消，可以重新开始。'
    case 'error': return '识别未完成。'
    default: return starting.value ? '正在准备复盘…' : merged.value ? '音频已就绪，可以开始识别。' : '从原文和译文生成文稿。'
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

const { rows: reviewRows, total: reviewHeight } = useVirtualRows(reviewList, () => segmentKeys.value, { size: 250, gap: 16, measure: true, pinned: () => track.value?.id })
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

const awayFromPlayer = ref(false)
watch(() => track.value?.id, (id, _, cleanup) => {
  awayFromPlayer.value = false
  if (!id) return
  const player = reviewList.value?.querySelector('.review-player')
  if (!player) return
  const observer = new IntersectionObserver(([entry]) => { awayFromPlayer.value = !entry.isIntersecting })
  observer.observe(player)
  cleanup(() => observer.disconnect())
}, { flush: 'post' })

function togglePlayback() {
  if (!track.value) return
  const index = segmentIndex.get(track.value.id)
  if (index !== undefined) void playTrack(segments.value[index], track.value.kind)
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

function configureAnalysis(segment?: Segment) {
  selectedForAI.value = segment
  showAI.value = true
  requestAnimationFrame(() => {
    if (active && showAI.value) document.querySelector<HTMLElement>('#analysis :is(select, button.btn-primary):enabled')?.focus()
  })
}

async function analyze(segment?: Segment) {
  if (!profileID.value || !templateID.value || busy.value || batch.value || processing.value || props.suspended) return
  const profile = profileID.value
  const template = templateID.value
  localStorage.setItem('review-profile', profile)
  localStorage.setItem('review-template', template)
  batchMessage.value = ''
  if (segment) {
    const success = await evaluate(segment, profile, template)
    batchMessage.value = success ? '已完成片段 ' + segment.seqIndex + ' 的诊断。' : analysisErrors.value[segment.id]
    return
  }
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

async function exportReport(kind: 'mp3' | 'md' | 'merged' | 'stereo' | 'split') {
  if (exporting.value) return
  exporting.value = true
  error.value = ''
  exportPath.value = ''
  try {
    const api = services().ExportService
    if (kind === 'merged') exportPath.value = await api.ExportMergedAudio(props.session.id)
    else if (kind === 'md') exportPath.value = await api.ExportMarkdown(props.session.id)
    else if (kind === 'stereo' || kind === 'split') exportPath.value = await api.ExportSimultaneousAudio(props.session.id, kind)
    else exportPath.value = await api.ExportAudio(props.session.id, kind)
  } catch (cause) { error.value = errorText(cause) }
  finally { exporting.value = false }
}

function closeExportMenu(restoreFocus = false) {
  const menu = exportMenu.value
  if (!menu?.open) return
  menu.open = false
  if (restoreFocus) menu.querySelector<HTMLElement>('summary')?.focus()
}

function exportMenuOutside(event: PointerEvent) {
  if (event.target instanceof Node && !exportMenu.value?.contains(event.target)) closeExportMenu()
}

function exportMenuFocusOut(event: FocusEvent) {
  if (event.relatedTarget instanceof Node && exportMenu.value?.contains(event.relatedTarget)) return
  queueMicrotask(() => {
    if (active && !exportMenu.value?.contains(document.activeElement)) closeExportMenu()
  })
}

function toggleExportMenu(event: MouseEvent) {
  if (!segments.value.length || exporting.value) event.preventDefault()
}

function exportAudio(kind: 'md' | 'merged' | 'mp3' | 'stereo' | 'split') {
  closeExportMenu(true)
  void exportReport(kind)
}

async function restartPractice() {
  if (restarting.value) return
  restarting.value = true
  error.value = ''
  try {
    const nextSession = await services().SessionService.RestartPracticeInMode(props.session.id, props.practiceMode)
    if (active) emit('practice', nextSession)
  } catch (cause) {
    if (active) error.value = errorText(cause)
  } finally { restarting.value = false }
}

onMounted(async () => {
  document.addEventListener('pointerdown', exportMenuOutside)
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
    profileID.value = (configs.find(item => item.id === localStorage.getItem('review-profile')) ?? configs.find(item => item.isDefault) ?? configs[0])?.id ?? ''
    templateID.value = (promptList.find(item => item.id === localStorage.getItem('review-template')) ?? promptList.find(item => item.isDefault) ?? promptList[0])?.id ?? ''
  } catch (cause) { error.value = errorText(cause) }
  finally { loading.value = false }
  await initialProgress
  if (active && completed && reviewProgress.value?.stage === 'idle') void transcribe()
})

onBeforeUnmount(() => {
  active = false
  document.removeEventListener('pointerdown', exportMenuOutside)
  unsubscribe.forEach(off => off())
})
</script>

<template>
  <div class="page-wrap review-page">
    <header class="page-toolbar">
      <div class="flex items-center gap-3"><h1 class="type-title">{{ simultaneous ? '同传复盘' : '双轨复盘' }}</h1><span class="pill">{{ segments.length }} 个片段</span></div>
      <div class="review-actions">
        <button v-if="session.materialId" type="button" class="btn" :disabled="restarting || suspended || !!batch || !!busy" @click="emit('compare', session)"><Columns2 :size="16" />多次练习对比</button>
        <button v-if="session.status === 'completed'" type="button" class="btn" aria-label="重新练习当前素材" :title="`以${practiceLabel[practiceMode]}模式重新练习`" :disabled="restarting || suspended" :aria-busy="restarting" @click="restartPractice">
          <LoaderCircle v-if="restarting" :size="16" class="animate-spin" /><RotateCcw v-else :size="16" />重新练习{{ session.practiceMode && session.practiceMode !== practiceMode ? ' · ' + practiceLabel[practiceMode] : '' }}
        </button>
        <button type="button" class="btn" aria-controls="analysis" :aria-expanded="showAI" @click="showAI ? showAI = false : configureAnalysis()">
          <Sparkles :size="16"/> {{ batch ? '诊断中 ' + batch.current + '/' + batch.total : 'AI 诊断' }}
        </button>
        <details ref="exportMenu" class="export-menu relative" @keydown.esc.prevent.stop="closeExportMenu(true)" @focusout="exportMenuFocusOut">
          <summary class="btn list-none" aria-label="选择音频导出格式" title="选择音频导出格式" :aria-disabled="!segments.length || exporting" @click="toggleExportMenu"><Download :size="16" />导出<ChevronDown :size="14" /></summary>
          <div class="export-options surface absolute right-0 top-[calc(100%+6px)] z-20 grid min-w-36 gap-1 p-1.5 shadow-lg">
            <template v-if="simultaneous">
              <button class="track-export btn-ghost" type="button" :disabled="!merged || exporting" @click="exportAudio('stereo')">
                双声道 MP3<small>一个文件，左原文、右译文</small>
              </button>
              <button class="track-export btn-ghost" type="button" :disabled="!merged || exporting" @click="exportAudio('split')">
                原文与译文分轨<small>两个同步的单声道 MP3 文件</small>
              </button>
              <button class="btn-ghost justify-start" type="button" :disabled="exporting" @click="exportAudio('mp3')">仅译文 MP3</button>
            </template>
            <template v-else>
              <button class="btn-ghost justify-start" type="button" :disabled="!segments.length || exporting" @click="exportAudio('mp3')">导出 MP3</button>
              <button v-if="merged" type="button" class="btn-ghost justify-start" :disabled="exporting" @click="exportAudio('merged')">原译融合 MP3</button>
            </template>
            <button type="button" class="btn-ghost justify-start" :disabled="!segments.length || exporting" @click="exportAudio('md')"><FileText :size="16" />复盘文档 Markdown</button>
          </div>
        </details>
      </div>
    </header>

    <RuntimeErrorNotice v-if="error" :message="error" class="mb-4" />
    <p v-if="exporting" class="notice-info mb-4" role="status"><LoaderCircle :size="17" class="shrink-0 animate-spin" />正在导出…</p>
    <p v-if="exportPath" class="notice-info mb-4" role="status"><Download :size="17" class="shrink-0" />已导出到 {{ exportPath }}</p>

    <SimultaneousPlayer v-if="simultaneous && merged && reviewDuration" ref="syncPlayer" :session-id="session.id" :duration="reviewDuration" @play="playFullSession" />

    <section v-if="session.status === 'completed' && segments.length" class="pipeline-card" aria-label="识别状态">
      <div class="pipeline-heading">
        <span role="status" class="muted type-caption">{{ stage === 'completed' ? '已识别 ' + segments.length + '/' + segments.length + ' 段 · ' + (reviewProgress?.modelName || '本地模型') : progressText }}</span>
        <button v-if="processing || stage === 'completed'" type="button" class="btn-ghost" :aria-expanded="showRecognition" @click="showRecognition = !showRecognition">{{ showRecognition ? '收起详情' : '识别详情' }}<ChevronDown :size="14"/></button>
      </div>
      <div v-if="showRecognition || needsModel || (!processing && stage !== 'completed')" class="grid gap-3">
      <div class="pipeline-heading">
        <div><p class="type-meta">复盘准备</p><h2 id="review-asr-title" class="type-section mt-1">{{ simultaneous ? '原文与译文分轨识别' : '融合音频与统一识别' }}</h2></div>
        <button v-if="needsModel" type="button" class="btn-primary" :aria-label="hasInstalledModel ? '选择语音识别模型' : '前往下载语音识别模型'" :title="hasInstalledModel ? '选择语音识别模型' : '前往下载语音识别模型'" :disabled="suspended" @click="emit('asrSettings')"><Settings2 :size="16" />{{ hasInstalledModel ? '选择模型' : '前往一键下载' }}</button>
        <button v-else type="button" class="btn" :aria-label="processing ? '语音识别处理中' : rerun ? '重新识别全部片段' : '开始识别全部片段'" :title="processing ? '语音识别处理中' : rerun ? '重新识别全部片段' : '开始识别全部片段'" :disabled="processing || suspended || !!busy || !!batch" @click="transcribe">
          <LoaderCircle v-if="processing" :size="16" class="animate-spin" /><RotateCcw v-else-if="rerun" :size="16" /><Play v-else :size="16" />{{ processing ? '处理中…' : rerun ? '重新识别' : '开始识别' }}
        </button>
      </div>
      <div class="pipeline-steps" aria-label="复盘准备阶段">
        <div class="pipeline-step" :data-state="merged ? 'complete' : stage === 'merging_audio' ? 'active' : 'pending'">
          <span class="pipeline-index number">01</span><span><strong>{{ simultaneous ? '同步音频' : '融合音频' }}</strong><small>原文与译文对齐</small></span>
        </div>
        <span class="pipeline-connector" aria-hidden="true"></span>
        <div class="pipeline-step" :data-state="stage === 'completed' ? 'complete' : stage === 'transcribing' ? 'active' : 'pending'">
          <span class="pipeline-index number">02</span><span><strong>语音识别</strong><small>{{ reviewProgress?.modelName || activeModel?.name || '本地 ASR 模型' }}</small></span>
        </div>
      </div>
      </div>
      <div v-if="processing" class="pipeline-status" role="status" aria-live="polite">
        <div class="pipeline-status-copy"><span class="pipeline-count number">{{ stage === 'merging_audio' ? `${percent}%` : `${reviewProgress?.completedSegments ?? 0}/${reviewProgress?.totalSegments ?? segments.length} 段` }}</span></div>
        <div class="progress-track" :class="{ 'progress-indeterminate': stage === 'merging_audio' && percent === 0 }" role="progressbar" aria-label="复盘识别进度" aria-valuemin="0" aria-valuemax="100" :aria-valuenow="stage === 'merging_audio' && percent === 0 ? undefined : percent" :aria-valuetext="stage === 'merging_audio' && percent === 0 ? '正在准备复盘音频' : `${percent}%`">
          <span class="progress-fill" :style="{ width: `${stage === 'merging_audio' && percent === 0 ? 30 : percent}%` }"></span>
        </div>
      </div>
      <RuntimeErrorNotice v-if="reviewError || reviewProgress?.errorMsg" :message="reviewError || reviewProgress?.errorMsg" />
    </section>
    <p v-else-if="segments.length" class="notice-info mb-5" role="status"><AudioLines :size="17" class="mt-0.5 shrink-0" />结束练习后可{{ simultaneous ? '同步回听、导出双轨音频' : '生成原译融合音频' }}并识别文稿。</p>

    <section v-show="showAI" id="analysis" class="ai-toolbar" aria-label="AI 诊断工具栏">
      <div class="ai-toolbar-heading"><div><p class="type-meta">诊断范围</p><h2 class="type-section mt-1">{{ selectedForAI ? "片段 " + selectedForAI.seqIndex : "AI 全文诊断" }}</h2></div><button v-if="selectedForAI" type="button" class="btn-ghost" :disabled="!!busy" @click="configureAnalysis()">切换到全文</button></div>
      <div class="flex flex-wrap items-end gap-3">
        <label class="form-label min-w-[152px] flex-1 type-meta">大语言模型<select id="analysis-profile" v-model="profileID" class="field type-caption" :disabled="!!busy || !!batch || !profiles.length"><option value="" disabled>未配置模型</option><option v-for="item in profiles" :key="item.id" :value="item.id">{{ item.name }}</option></select></label>
        <label class="form-label min-w-[152px] flex-1 type-meta">提示词模板<select v-model="templateID" class="field type-caption" :disabled="!!busy || !!batch || !templates.length"><option value="" disabled>未配置模板</option><option v-for="item in templates" :key="item.id" :value="item.id">{{ item.name }}</option></select></label>
        <button v-if="profiles.length && templates.length" type="button" class="btn-primary min-h-[41px]" title="使用所选模型和提示词开始诊断" :disabled="!profileID || !templateID || !analyzable.length || !!busy || !!batch || processing || suspended" @click="analyze(selectedForAI)"><LoaderCircle v-if="batch" :size="17" class="animate-spin" /><Sparkles v-else :size="17" />{{ batch ? `诊断中 ${batch.current}/${batch.total}` : selectedForAI ? '开始本段诊断' : '开始全文诊断' }}</button>
        <button v-else type="button" class="btn-primary min-h-[41px]" title="配置 AI 诊断模型" @click="emit('profiles')"><Settings2 :size="16" />配置诊断模型</button>
      </div>
      <p class="ai-connection-note type-caption muted">{{ selectedForAI ? '本段' : '各段' }}原文、译文及上下文将发送至 {{ profiles.find(p => p.id === profileID)?.name || '所选模型' }}。远程服务会接收这些文字，录音保留在本机。</p>
      <p v-if="batchMessage" class="muted type-caption" role="status">{{ batchMessage }}</p>
      <p v-else-if="!loading && segments.length && !analyzable.length" class="quiet type-caption">原文与译文均有识别文本后，即可开始 AI 诊断。</p>
    </section>

    <div :class="session.mediaType === 'video' && track?.kind === 'source' ? 'video-playback' : 'media-playback-hidden'">
      <video v-if="session.mediaType === 'video'" ref="sourcePlayer" class="review-video" preload="none" playsinline aria-label="正在回放原文视频" @timeupdate="playbackTime" @ended="playbackTime"></video>
      <audio v-else ref="sourcePlayer" preload="none" @timeupdate="playbackTime" @ended="playbackTime"></audio>
      <audio ref="targetPlayer" preload="none" @timeupdate="playbackTime" @ended="playbackTime"></audio>
    </div>

    <button v-if="awayFromPlayer && track" class="floating-pill return-to-track" type="button" @click="reviewList?.querySelector('.review-player')?.scrollIntoView({ block:'center' })">
      <AudioLines :size="16"/>片段 {{ track.index }} · {{ reviewTrackLabel[track.kind] }} {{ clock(position) }} · 返回播放条
    </button>
    <div v-if="loading" class="surface quiet flex min-h-32 items-center justify-center gap-2"><LoaderCircle :size="18" class="animate-spin" />正在读取复盘片段</div>
    <div v-else-if="!segments.length" class="surface flex flex-col items-start gap-4 p-7"><p class="muted">本场练习还没有录音片段。</p><button class="btn-primary" type="button" aria-label="返回练习室" title="返回练习室" @click="emit('studio')"><Mic :size="16" />返回练习室</button></div>
    <div v-else ref="reviewList" class="relative [overflow-anchor:none]" role="list" aria-label="复盘片段" :style="{ height: `${reviewHeight}px` }">
      <article v-for="{ row, segment, report } in visibleSegments" :key="row.key" class="review-card surface absolute inset-x-0 min-w-0 overflow-hidden"
        role="listitem" :style="{ top: `${row.top}px` }" :data-virtual-row="row.key" :data-playing="track?.id === segment.id" :aria-posinset="row.index + 1" :aria-setsize="segments.length">
        <div v-if="track?.id === segment.id" class="review-player" aria-label="当前片段回听控制">
          <button type="button" class="review-play-button" :aria-label="playing ? '暂停回听' : '继续回听'" :title="playing ? '暂停回听' : '继续回听'" :disabled="buffering" @click="togglePlayback">
            <LoaderCircle v-if="buffering" :size="18" class="animate-spin" /><Pause v-else-if="playing" :size="18" /><Play v-else :size="18" />
          </button>
          <span class="review-play-source">{{ reviewTrackLabel[track.kind] }}<small>片段 {{ String(track.index).padStart(2, '0') }}</small></span>
          <input type="range" class="review-range" :aria-valuetext="clock(position,true)" :value="position" min="0" :max="Math.max(1, track.end - track.start)" :aria-label="`${reviewTrackLabel[track.kind]}回听进度`" @pointerdown="scrubbing = true" @pointerup="finishScrubbing" @pointercancel="finishScrubbing" @input="seekTrack(Number(($event.target as HTMLInputElement).value))" @change="finishScrubbing" @blur="finishScrubbing">
          <span class="review-clock number" aria-live="off">{{ clock(position, true) }} <span aria-hidden="true">/</span> {{ clock(track.end - track.start, true) }}</span>
        </div>
        <header class="review-card-heading">
          <div class="flex flex-wrap items-center gap-2.5"><h2 class="type-section">片段 <span class="number">{{ String(segment.seqIndex).padStart(2, '0') }}</span></h2><span class="pill" :class="segment.asrStatus === 'done' ? 'pill-green' : segment.asrStatus === 'failed' ? 'pill-rose' : 'pill-indigo'">{{ asrLabel[segment.asrStatus] }}</span></div>
          <button v-if="canAnalyze(segment) && profileID && templateID" type="button" class="btn-ghost" :title="report ? '重新运行本段 AI 诊断' : '运行本段 AI 诊断'" :disabled="!!busy || !!batch || processing || suspended" @click="configureAnalysis(segment)">
            <LoaderCircle v-if="busy === segment.id" :size="15" class="animate-spin" /><RotateCcw v-else-if="report" :size="15" /><Sparkles v-else :size="15" />{{ busy === segment.id ? '诊断中…' : report ? '重新诊断' : '诊断本段' }}
          </button>
        </header>
        <button v-for="kind in reviewTrackKinds" :key="kind" type="button" class="review-track"
          :aria-label="`回听片段 ${segment.seqIndex} ${reviewTrackLabel[kind]}`" :title="`回听片段 ${segment.seqIndex} ${reviewTrackLabel[kind]}`" :disabled="kind === 'target' && !segment.targetAudioPath"
          :data-current="track?.id === segment.id && track.kind === kind" @click="playTrack(segment, kind)">
          <span class="review-track-label">
            <span class="track-icon"><Pause v-if="playing && track?.id === segment.id && track.kind === kind" :size="15" /><Play v-else :size="15" /></span>
            <span class="review-track-name"><span>{{ reviewTrackLabel[kind] }}</span><small class="number">{{ kind === 'source' ? `${clock(segment.sourceStartMs, true)} – ${clock(segment.sourceEndMs, true)}` : clock(segment.targetDurationMs, true) }}</small></span>
          </span>
          <span class="review-copy" :class="reviewTrackText(segment, kind) ? '' : 'quiet'">{{ reviewTrackTranscript(segment, kind) }}</span>
        </button>
        <p v-if="analysisErrors[segment.id]" class="notice-error mx-4 my-3 sm:mx-5" role="alert"><TriangleAlert :size="16" class="mt-0.5 shrink-0" />{{ analysisErrors[segment.id] }}</p>
        <details v-if="report" class="report" :open="expanded.has(segment.id)" @toggle="toggleReport(segment.id, $event)">
          <summary class="report-summary">
            <Sparkles :size="16" class="accent" /><span class="font-semibold">AI 诊断</span><span class="report-origin">模型建议</span><span class="feedback-badge feedback-badge--accent number">{{ report.score }}/100</span><span class="feedback-badge feedback-badge--warning">漏译 {{ report.omissions.length }}</span><span class="feedback-badge feedback-badge--danger">错译 {{ report.mistranslations.length }}</span><span class="feedback-badge feedback-badge--positive">表达 {{ report.deliverySuggestions.length }}</span><ChevronDown :size="16" class="chevron quiet ml-auto" />
          </summary>
          <div v-if="expanded.has(segment.id)" class="report-content">
            <p class="report-attribution"><Sparkles :size="14" />由 AI 根据本段原文、译文及上下文生成，可能存在偏差，仅供练习参考。</p>
            <template v-for="group in [{ title: '漏译', items: report.omissions, tone: 'warning' }, { title: '错译与偏差', items: report.mistranslations, tone: 'danger' }]" :key="group.title">
              <section v-if="group.items.length" class="feedback-group" :data-tone="group.tone">
                <h3 class="feedback-heading">{{ group.title }}</h3>
                <ul class="feedback-list"><li v-for="(issue, index) in group.items" :key="index" class="feedback-item" :data-tone="group.tone"><p v-if="issue.sourceSnippet" class="feedback-snippet">原文 · {{ issue.sourceSnippet }}</p><p v-if="issue.targetSnippet" class="feedback-snippet">译文 · {{ issue.targetSnippet }}</p><p class="feedback-copy">{{ issue.explanation }}</p></li></ul>
              </section>
            </template>
            <section v-if="report.deliverySuggestions.length" class="feedback-group" data-tone="positive"><h3 class="feedback-heading">表达与流畅度</h3><ul class="feedback-list"><li v-for="(item, index) in report.deliverySuggestions" :key="index" class="feedback-item" data-tone="positive">{{ item }}</li></ul></section>
            <section class="feedback-group" data-tone="accent"><h3 class="feedback-heading">参考译文</h3><p class="reference-copy">{{ report.referenceTranslation }}</p></section>
          </div>
        </details>
      </article>
    </div>
  </div>
</template>

<style scoped>
.return-to-track { position:fixed; z-index:8; bottom:18px; right:var(--page-gutter); display:flex; align-items:center; gap:8px; color:rgb(var(--accent-text)); padding:12px 16px; max-width:calc(100vw - var(--sidebar-width) - 40px); }
.review-page { --type-body: var(--type-transcript); max-width: 1040px; }
.review-actions { display: flex; flex-wrap: wrap; align-items: center; justify-content: flex-end; gap: 8px; }
.review-actions .btn, .review-actions summary { max-width: 100%; }
.export-options { width:min(254px,calc(100vw - var(--sidebar-width) - 48px)); max-height:55vh; overflow:auto; }
.track-export { flex-direction: column; align-items: flex-start; gap: 2px; white-space: nowrap; color: rgb(var(--text-primary)); }
.track-export small { font-size: var(--type-meta); font-weight: 400; color: rgb(var(--text-secondary)); }
.pipeline-card, .ai-toolbar { display: grid; gap: 10px; margin-bottom: 12px; padding: 8px 16px; border: 1px solid rgb(var(--separator)); border-radius: 16px; background: rgb(var(--bg-surface)); }
.pipeline-heading, .ai-toolbar-heading { display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: 12px; }
.pipeline-steps { display: grid; grid-template-columns: minmax(0, 1fr) minmax(24px, .16fr) minmax(0, 1fr); align-items: center; gap: 12px; }
.pipeline-step { display: flex; min-width: 0; align-items: center; gap: 11px; color: rgb(var(--text-tertiary)); }
.pipeline-step strong, .pipeline-step small { display: block; }
.pipeline-step strong { color: rgb(var(--text-secondary)); font-size: var(--type-meta); font-weight: 600; }
.pipeline-step > span:last-child { min-width: 0; }
.pipeline-step small { margin-top: 2px; color: rgb(var(--text-tertiary)); font-size: var(--type-meta); line-height: 1.4; overflow-wrap: anywhere; }
.pipeline-index { display: grid; width: 34px; height: 34px; flex: 0 0 auto; place-items: center; border: 1px solid rgb(var(--separator)); border-radius: 10px; background: rgb(var(--bg-window)); color: rgb(var(--text-tertiary)); font-size: var(--type-meta); }
.pipeline-step[data-state='active'] .pipeline-index { border-color: rgb(var(--accent) / .3); background: rgb(var(--accent) / .1); color: rgb(var(--accent-text)); }
.pipeline-step[data-state='active'] strong { color: rgb(var(--accent-text)); }
.pipeline-step[data-state='complete'] .pipeline-index { border-color: rgb(var(--positive) / .28); background: rgb(var(--positive) / .09); color: rgb(var(--positive)); }
.pipeline-step[data-state='complete'] strong { color: rgb(var(--positive)); }
.pipeline-connector { height: 1px; background: rgb(var(--separator)); }
.pipeline-status { display: grid; gap: 8px; }
.pipeline-status-copy { display: flex; flex-wrap: wrap; align-items: baseline; justify-content: space-between; gap: 8px; color: rgb(var(--text-secondary)); font-size: var(--type-meta); }
.pipeline-count { color: rgb(var(--text-tertiary)); font-size: var(--type-meta); }
.pipeline-status .progress-track { height: 6px; }
.pipeline-status .progress-fill { display: block; }
.progress-indeterminate .progress-fill { animation: review-progress 1.1s ease-in-out infinite alternate; }
.ai-toolbar { gap: 14px; padding:16px; }
.ai-toolbar-heading { align-items: baseline; }
.ai-connection-note { max-width: 76ch; }
.review-card { border-radius: 16px; border-color: rgb(var(--separator)); box-shadow: 0 1px 2px rgb(var(--text-primary) / .025); transition: border-color .16s, box-shadow .16s; }
.review-card[data-playing='true'] { border-color: rgb(var(--accent) / .55); box-shadow: 0 0 0 2px rgb(var(--accent) / .08), 0 8px 24px rgb(var(--text-primary) / .045); }
.review-card-heading { display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: 8px; padding: 12px 20px; border-bottom: 1px solid rgb(var(--separator) / .72); }
.review-card-heading .pill { font-size: var(--type-meta); }
.review-player { display: grid; grid-template-columns: 36px minmax(80px, 110px) minmax(80px, 1fr) auto; align-items: center; gap: 12px; padding: 10px 18px; border-bottom: 1px solid rgb(var(--separator) / .7); background: rgb(var(--accent) / .045); }
.review-play-button { display: grid; width: 34px; height: 34px; place-items: center; border: 1px solid rgb(var(--accent) / .22); border-radius: 10px; background: rgb(var(--bg-surface)); color: rgb(var(--accent-text)); transition: background-color .15s, border-color .15s; }
.review-play-button:not(:disabled):hover { border-color: rgb(var(--accent) / .42); background: rgb(var(--accent) / .08); }
.review-play-source { min-width: 0; color: rgb(var(--text-primary)); font-size: var(--type-meta); font-weight: 600; }
.review-play-source small { display: block; margin-top: 1px; color: rgb(var(--text-tertiary)); font-size: var(--type-meta); font-weight: 500; }
.review-range { width: 100%; height: 20px; accent-color: rgb(var(--accent)); }
.review-clock { color: rgb(var(--text-secondary)); font-size: var(--type-meta); white-space: nowrap; }
.review-track { display: grid; width: 100%; grid-template-columns: 220px minmax(0, 1fr); align-items: start; gap: 16px; padding: 14px 20px; border: 0; border-left: 3px solid transparent; background: transparent; color: rgb(var(--text-primary)); text-align: left; transition: background-color .15s, border-color .15s; }
.review-track:not(:disabled):hover { background: rgb(var(--bg-window)); }
.review-track[data-current='true'] { border-left-color: rgb(var(--accent)); background: rgb(var(--accent) / .075); }
.review-track:disabled { cursor: not-allowed; opacity: .55; }
.review-track-label { display: flex; min-width: 0; align-items: center; gap: 10px; }
.track-icon { display: grid; width: 32px; height: 32px; flex: 0 0 auto; place-items: center; border: 1px solid rgb(var(--separator) / .7); border-radius: 10px; background: rgb(var(--bg-window)); color: rgb(var(--text-secondary)); }
.review-track[data-current='true'] .track-icon { border-color: rgb(var(--accent) / .22); background: rgb(var(--accent) / .1); color: rgb(var(--accent-text)); }
.review-track-name { min-width: 0; color: rgb(var(--text-primary)); font-size: var(--type-meta); font-weight: 600; }
.review-track-name small { display: block; margin-top: 2px; color: rgb(var(--text-tertiary)); font-size: var(--type-meta); font-weight: 400; line-height: 1.5; overflow-wrap: anywhere; }
.review-copy { max-width: 72ch; min-width: 0; color: rgb(var(--text-primary)); font-size: var(--type-body); line-height: 1.75; white-space: pre-wrap; overflow-wrap: anywhere; }
.report { border-top: 1px solid rgb(var(--separator) / .72); }
.report-summary { display: flex; min-height: 48px; flex-wrap: wrap; align-items: center; gap: 7px; padding: 10px 18px; cursor: pointer; list-style: none; }
.report-summary::-webkit-details-marker { display: none; }
.report-summary:focus-visible { outline-offset: -3px; }
.report-origin { margin-right: 2px; color: rgb(var(--text-tertiary)); font-size: var(--type-meta); font-weight: 500; }
.feedback-badge { display: inline-flex; align-items: center; border: 1px solid transparent; border-radius: 7px; padding: 2px 7px; font-size: var(--type-meta); line-height: 1.5; white-space: nowrap; }
.feedback-badge--accent { border-color: rgb(var(--accent) / .14); background: rgb(var(--accent) / .07); color: rgb(var(--accent-text)); }
.feedback-badge--warning { border-color: rgb(var(--warning) / .15); background: rgb(var(--warning) / .07); color: rgb(var(--warning)); }
.feedback-badge--danger { border-color: rgb(var(--danger) / .14); background: rgb(var(--danger) / .065); color: rgb(var(--danger)); }
.feedback-badge--positive { border-color: rgb(var(--positive) / .14); background: rgb(var(--positive) / .07); color: rgb(var(--positive)); }
.chevron { transition: transform .15s; }
.report[open] .chevron { transform: rotate(180deg); }
.report-content { display: grid; gap: 14px; padding: 0 20px 18px; }
.report-attribution { display: flex; align-items: flex-start; gap: 7px; color: rgb(var(--text-tertiary)); font-size: var(--type-meta); line-height: 1.55; }
.report-attribution svg { margin-top: 3px; }
.feedback-group { position: relative; display: grid; gap: 8px; padding: 11px 14px; border: 1px solid rgb(var(--separator) / .72); border-radius: 10px; background: rgb(var(--bg-window) / .45); }
.feedback-group::before { position: absolute; inset: 8px auto 8px 0; width: 2px; border-radius: 2px; background: rgb(var(--accent)); content: ''; }
.feedback-group[data-tone='warning']::before, .feedback-item[data-tone='warning']::before { background: rgb(var(--warning)); }
.feedback-group[data-tone='danger']::before, .feedback-item[data-tone='danger']::before { background: rgb(var(--danger)); }
.feedback-group[data-tone='positive']::before, .feedback-item[data-tone='positive']::before { background: rgb(var(--positive)); }
.feedback-heading { color: rgb(var(--text-secondary)); font-size: var(--type-meta); font-weight: 600; }
.feedback-list { display: grid; gap: 7px; padding: 0; list-style: none; }
.feedback-item { position: relative; display: grid; gap: 4px; padding: 8px 10px 8px 12px; border-radius: 7px; background: rgb(var(--bg-surface)); color: rgb(var(--text-secondary)); font-size: var(--type-body); line-height: 1.65; overflow-wrap: anywhere; }
.feedback-item::before { position: absolute; inset: 7px auto 7px 0; width: 2px; border-radius: 2px; background: rgb(var(--accent) / .55); content: ''; }
.feedback-snippet { color: rgb(var(--text-tertiary)); font-size: var(--type-meta); }
.feedback-copy { color: rgb(var(--text-primary)); }
.reference-copy { max-width: 72ch; color: rgb(var(--text-primary)); font-size: var(--type-body); line-height: 1.75; white-space: pre-wrap; overflow-wrap: anywhere; }
.export-menu summary::-webkit-details-marker { display: none; }
.media-playback-hidden { position: fixed; width: 1px; height: 1px; overflow: hidden; clip-path: inset(50%); white-space: nowrap; }
.video-playback { margin-bottom: 18px; overflow: hidden; border: 1px solid rgb(var(--separator)); border-radius: 14px; background: rgb(var(--bg-window)); }
.review-video { display: block; width: 100%; max-height: 360px; background: rgb(var(--bg-window)); object-fit: contain; }
@keyframes review-progress { from { transform: translateX(-100%); } to { transform: translateX(300%); } }
@media (max-width: 700px) {
  .review-actions { justify-content: flex-start; }
  .pipeline-card, .ai-toolbar { padding: 16px; }
  .review-player { grid-template-columns: 36px minmax(0, 1fr) auto; }
  .review-range { grid-column: 2 / -1; grid-row: 2; }
  .review-track { grid-template-columns: 1fr; gap: 8px; padding: 12px 15px; }
  .review-track-label { padding-left: 1px; }
  .review-copy { padding-left: 43px; }
  .report-summary { padding-inline: 14px; }
  .report-content { padding-inline: 14px; }
}
@media (max-width: 420px) {
  .pipeline-steps { grid-template-columns: minmax(0, 1fr) 18px minmax(0, 1fr); gap: 7px; }
  .pipeline-step { gap: 7px; }
  .pipeline-index { width: 29px; height: 29px; border-radius: 8px; }
  .review-player { gap: 9px; padding-inline: 14px; }
  .review-clock { font-size: var(--type-meta); }
}
@media (prefers-reduced-motion: reduce) {
  .review-card, .review-play-button, .chevron { transition: none; }
  .progress-indeterminate .progress-fill { animation: none; width: 34% !important; }
}
</style>
