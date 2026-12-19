<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, shallowRef, watch } from 'vue'
import { ArrowLeft, ArrowLeftRight, ChevronLeft, ChevronRight, Columns2, LoaderCircle, Pause, Play, RotateCcw, Trash2 } from 'lucide-vue-next'
import { clock, errorText, mergeSegment, practiceLabel, services, sessionLabel, type PracticeMode, type Segment, type Session, type SessionSummary } from '../api'
import { alignedRanges, attemptStats, chooseAttempts, reportFor } from '../comparison'
import { reviewTrackKinds, reviewTrackLabel, reviewTrackTranscript } from '../review_tracks'
import { useReviewPlayer } from '../review_player'
import RuntimeErrorNotice from '../components/RuntimeErrorNotice.vue'

const props = defineProps<{ materialId: string; title: string; practiceMode: PracticeMode; focus?: string; opening: boolean }>()
const emit = defineEmits<{ back: []; practice: [session: Session]; review: [session: Session]; deleted: [id: string] }>()
const history = shallowRef<SessionSummary[]>([])
const pair = ref<[string, string]>(['', ''])
const tracks = shallowRef<[Segment[], Segment[]]>([[], []])
const loading = ref(true)
const reading = ref(false)
const busy = ref(false)
const error = ref('')
const current = ref(0)
const deleting = ref<SessionSummary>()
const dialog = ref<HTMLDialogElement>()
const { sourcePlayer, targetPlayer, position, track, playing, buffering, scrubbing, playTrack,
  playbackTime, seekTrack, finishScrubbing, stopPlayback } = useReviewPlayer(error)
const ranges = computed(() => alignedRanges(...tracks.value))
const selected = computed(() => ranges.value[current.value])
const stats = computed(() => tracks.value.map(attemptStats))
const recorded = computed(() => history.value.filter(item => item.segmentCount > 0))
const date = new Intl.DateTimeFormat('zh-CN', { year: 'numeric', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', second: '2-digit', hourCycle: 'h23' })
const labels = computed(() => new Map(history.value.map((row, i) =>
  [row.id, `#${history.value.length - i} · ${practiceLabel[row.practiceMode]} · ${date.format(new Date(row.createdAt))}`])))
const sides = computed(() => pair.value.map((id, index) => {
  const clip = selected.value?.clips[index]
  return { id, letter: index ? 'B' : 'A', stats: stats.value[index], session: history.value.find(s => s.id === id),
    clip, report: clip ? reportFor(clip) : null }
}))
const sameRange = computed(() => {
  const [a,b] = selected.value?.clips ?? []
  return !!a && !!b && a.sourceStartMs === b.sourceStartMs && a.sourceEndMs === b.sourceEndMs
})
const shared = computed(() => {
  const [a,b] = selected.value?.clips ?? []
  return sameRange.value && a?.sourceText.trim() && a.sourceText === b?.sourceText ? a : undefined
})
const changes = computed(() => {
  const [a,b] = sides.value
  if (!sameRange.value || !a.report || !b.report || a.session?.practiceMode !== b.session?.practiceMode) return []
  return [
    ['评分', b.report.score - a.report.score],
    ['漏译', b.report.omissions.length - a.report.omissions.length],
    ['错译', b.report.mistranslations.length - a.report.mistranslations.length],
  ].map(([label,n]) => label + ' ' + (Number(n) > 0 ? '+' : '') + n)
})
const sequence = ref('')
function stopSequence() {
  sequence.value = ''
  stopPlayback()
}
async function playSequence(second = false) {
  const clip = sides.value[second ? 1 : 0].clip
  if (!clip) return
  stopPlayback()
  sequence.value = clip.id
  await playTrack(clip, 'target')
  if (sequence.value === clip.id && !playing.value) sequence.value = ''
}
function finishedTarget() {
  playbackTime()
  if (!targetPlayer.value?.ended || sequence.value !== track.value?.id) return
  if (sequence.value === sides.value[0].clip?.id) void playSequence(true)
  else sequence.value = ''
}
const disabled = computed(() => busy.value || props.opening)
let active = true
let request = 0
const off: (() => void)[] = []

async function refresh(focus?: string) {
  const rows = await services().SessionService.ListMaterialSessions(props.materialId)
  if (!active) return
  history.value = rows
  if (!pair.value.every(id => rows.some(s => s.id === id))) pair.value = chooseAttempts(rows, focus)
}

async function loadPair() {
  const seq = ++request
  stopSequence()
  current.value = 0
  reading.value = true
  tracks.value = [[], []]
  try {
    const load = (id: string) => id ? services().SegmentService.ListSegments(id) : Promise.resolve([] as Segment[])
    const result = await Promise.all([load(pair.value[0]), load(pair.value[1])])
    if (seq !== request) return
    tracks.value = [tracks.value[0].reduce(mergeSegment, result[0]), tracks.value[1].reduce(mergeSegment, result[1])]
    const overlap = ranges.value.findIndex(r => r.clips[0] && r.clips[1])
    current.value = Math.max(0, overlap)
  } catch (cause) { if (seq === request) error.value = errorText(cause) }
  finally { if (seq === request) reading.value = false }
}

function receive(clip: Segment) {
  const index = pair.value.indexOf(clip.sessionId)
  if (index === -1) return
  const next: [Segment[], Segment[]] = [...tracks.value]
  next[index] = mergeSegment(next[index], clip)
  tracks.value = next
}

watch(pair, loadPair, { deep: true })
watch(current, stopSequence)
onMounted(async () => {
  off.push(window.runtime.EventsOn<Segment>('asr:updated', receive), window.runtime.EventsOn<Segment>('analysis:updated', receive))
  try { await refresh(props.focus) }
  catch (cause) { error.value = errorText(cause) }
  finally { loading.value = false }
})
onBeforeUnmount(() => { active = false; request++; off.forEach(dispose => dispose()) })

async function repeat() {
  if (disabled.value) return
  stopSequence()
  busy.value = true
  error.value = ''
  try {
    const api = services().SessionService
    const previous = history.value.find(s => s.status === 'completed')
    const next = previous ? await api.RestartPracticeInMode(previous.id, props.practiceMode)
      : await api.CreateSessionFromMaterialInMode(props.materialId, props.practiceMode)
    if (active) emit('practice', next)
  } catch (cause) { error.value = errorText(cause) }
  finally { busy.value = false }
}

function askDelete(row: SessionSummary) {
  stopSequence()
  deleting.value = row
  dialog.value?.showModal()
}

async function remove() {
  if (disabled.value || !deleting.value) return
  const id = deleting.value.id
  const peer = pair.value.find(value => value && value !== id)
  busy.value = true
  error.value = ''
  try {
    await services().SessionService.DeleteSession(id)
    emit('deleted', id)
    history.value = history.value.filter(s => s.id !== id)
    if (pair.value.includes(id)) pair.value = chooseAttempts(history.value, peer)
  } catch (cause) {
    error.value = errorText(cause)
    try {
      await refresh(peer)
      if (!history.value.some(s => s.id === id)) emit('deleted', id)
    } catch (readError) { error.value += ' · ' + errorText(readError) }
  } finally { busy.value = false; dialog.value?.close() }
}
</script>

<template>
  <div class="page-wrap comparison-page">
    <header class="page-toolbar">
      <div class="flex min-w-0 items-center gap-3">
        <button type="button" class="icon-btn" aria-label="返回上一页" title="返回上一页" :disabled="disabled" @click="emit('back')"><ArrowLeft :size="19" /></button>
        <div class="min-w-0"><h1 class="page-title">多次练习对比</h1>
          <p class="muted type-meta mt-1">{{ recorded.length }} 次有录音的练习</p>
        </div>
      </div>
      <button type="button" class="btn-primary" :disabled="disabled || loading" @click="repeat"><RotateCcw :size="15" />{{ history.length ? '再练一次' : '开始练习' }} · {{ practiceLabel[practiceMode] }}</button>
    </header>
    <RuntimeErrorNotice v-if="error" :message="error" class="mb-4" />
    <audio ref="sourcePlayer" preload="none" @timeupdate="playbackTime" @ended="playbackTime"></audio>
    <audio ref="targetPlayer" preload="none" @timeupdate="playbackTime" @ended="finishedTarget" @error="sequence = ''"></audio>
    <div v-if="loading" class="muted py-12 text-center" role="status">正在读取练习记录…</div>
    <template v-else>
      <div v-if="!recorded.length" class="surface grid justify-items-center gap-3 px-4 py-10 text-center">
        <Columns2 :size="26" class="accent" /><h2 class="type-section">还没有可回听的录音</h2>
        <p class="muted">用这份素材练习两次，就能并排回听译文、对照文稿和评分。</p>
      </div>
      <template v-else>
        <div class="mb-4 flex flex-wrap items-center gap-2">
          <label for="compare-range" class="type-meta mr-1">原文区间</label>
          <button type="button" class="icon-btn" :disabled="!current" aria-label="上一区间" @click="current--"><ChevronLeft :size="17" /></button>
          <select id="compare-range" v-model="current" class="field number w-auto max-w-full text-sm" :disabled="!ranges.length">
            <option v-for="(range, i) in ranges" :key="range.start" :value="i">{{ i + 1 }} · {{ clock(range.start, true) }} – {{ clock(range.end, true) }}</option>
          </select>
          <button type="button" class="icon-btn" :disabled="current + 1 >= ranges.length" aria-label="下一区间" @click="current++"><ChevronRight :size="17" /></button>
          <button v-if="pair[1]" class="btn ml-auto" type="button" :disabled="reading || !sides.every(s => s.clip?.targetAudioPath)" @click="sequence ? stopSequence() : playSequence()">
            <Pause v-if="sequence" :size="15"/><Play v-else :size="15"/>{{ sequence ? '停止连听' : '连听 A → B' }}
          </button>
          <button type="button" class="btn-ghost" v-if="pair[1]" :disabled="reading" @click="pair = [pair[1], pair[0]]"><ArrowLeftRight :size="15" />交换两侧</button>
        </div>
        <div v-if="shared" class="surface mb-3 p-2">
          <button type="button" class="clip" aria-label="回听共同原文" :data-selected="track?.kind === 'source'" @click="sequence = ''; playTrack(shared, 'source')">
            <span class="accent type-meta flex items-center gap-2">
              <Pause v-if="track?.kind === 'source' && playing" :size="15"/><Play v-else :size="15"/>共同原文
            </span>
            <span class="mt-1 block whitespace-pre-wrap">{{ shared.sourceText }}</span>
          </button>
          <input v-if="track?.kind === 'source'" class="w-full" aria-label="共同原文回听进度" type="range" min="0" :max="track.end - track.start" :value="position" @input="seekTrack(Number(($event.target as HTMLInputElement).value))">
        </div>
        <div v-if="changes.length" class="mb-3 flex flex-wrap items-center gap-2 type-meta muted">
          同一区间 · B 相比 A <span v-for="change in changes" :key="change" class="pill">{{ change }}</span>
        </div>
        <div class="grid gap-4 md:grid-cols-2">
          <section v-for="(side, index) in sides" :key="side.letter" :aria-label="'练习 ' + side.letter" class="surface flex min-w-0 flex-col overflow-hidden">
            <template v-if="side.session">
              <div class="divider border-b p-4">
                <div class="flex items-center gap-2">
                  <label class="letter" :for="'attempt-' + index">{{ side.letter }}</label>
                  <select :id="'attempt-' + index" v-model="pair[index]" :aria-label="'选择练习 ' + side.letter" class="field min-w-0 flex-1 text-sm">
                    <option v-for="row in recorded" :key="row.id" :value="row.id" :disabled="row.id === pair[1-index]">{{ labels.get(row.id) }}</option>
                  </select>
                </div>
                <div class="muted type-caption mt-3 flex flex-wrap items-center gap-x-3 gap-y-1">
                  <span>{{ side.session.segmentCount }} 段</span>
                  <template v-if="!reading"><span>译文 {{ clock(side.stats.duration, true) }}</span>
                    <span v-if="side.stats.scored">AI 均分 <strong class="accent">{{ side.stats.average }}</strong>（已评 {{ side.stats.scored }}/{{ side.session.segmentCount }} 段）</span>
                    <span v-else>暂无 AI 评分</span>
                  </template>
                </div>
              </div>
              <div v-if="reading" class="muted p-5" role="status">正在读取片段…</div>
              <div v-else-if="side.clip" class="flex flex-1 flex-col p-4">
                <div class="muted type-caption mb-3 flex flex-wrap justify-between gap-1">
                  <span>片段 {{ side.clip.seqIndex }}</span><span class="number">{{ clock(side.clip.sourceStartMs, true) }} – {{ clock(side.clip.sourceEndMs, true) }}</span>
                </div>
                <div v-for="kind in shared ? (['target'] as const) : reviewTrackKinds" :key="kind" class="mb-2">
                  <button type="button" class="clip" :data-selected="track?.id === side.clip.id && track.kind === kind"
                    :aria-label="'回听 ' + side.letter + ' ' + reviewTrackLabel[kind]" :disabled="kind === 'target' && !side.clip.targetAudioPath"
                    @click="sequence = ''; playTrack(side.clip, kind)">
                    <span class="accent type-meta flex items-center gap-2">
                      <LoaderCircle v-if="buffering && track?.id === side.clip.id && track.kind === kind" class="animate-spin" :size="14" />
                      <Pause v-else-if="playing && track?.id === side.clip.id && track.kind === kind" :size="14" /><Play v-else :size="14" />
                      {{ reviewTrackLabel[kind] }} <span v-if="kind === 'target'" class="number muted">{{ clock(side.clip.targetDurationMs, true) }}</span>
                    </span>
                    <span class="type-body mt-1 block whitespace-pre-wrap" :class="kind === 'source' ? 'muted' : ''">{{ reviewTrackTranscript(side.clip, kind) }}</span>
                  </button>
                  <div v-if="track?.id === side.clip.id && track.kind === kind" class="type-meta muted mt-2 flex items-center gap-2">
                    <input type="range" class="min-w-0 flex-1" :aria-label="side.letter + ' 回听进度'" min="0" :max="track.end - track.start" :value="position"
                      @pointerdown="scrubbing = true" @pointerup="finishScrubbing" @pointercancel="finishScrubbing" @input="seekTrack(Number(($event.target as HTMLInputElement).value))" @change="finishScrubbing" @blur="finishScrubbing">
                    <span class="number">{{ clock(position, true) }}</span>
                  </div>
                </div>
                <div v-if="side.report" class="mt-auto flex flex-wrap gap-2 pt-3">
                  <span class="pill pill-indigo">本段 AI {{ side.report.score }}/100</span><span class="pill">漏译 {{ side.report.omissions.length }}</span><span class="pill">错译 {{ side.report.mistranslations.length }}</span>
                </div>
              </div>
              <p v-else class="muted p-5">这次练习未覆盖所选区间。</p>
              <footer class="mt-auto flex flex-wrap items-center justify-between gap-2 px-4 pb-4">
                <button type="button" class="btn" :disabled="disabled" @click="emit('review', side.session)">查看复盘<ChevronRight :size="14" /></button>
              </footer>
            </template>
            <div v-else class="flex flex-1 flex-col items-center justify-center gap-3 px-6 py-10 text-center">
              <Columns2 class="accent" :size="24" /><h2 class="type-section">再练一次，听听变化</h2>
              <p class="muted type-caption">下一次录音会显示在这里，原来的练习仍会保留。</p>
            </div>
          </section>
        </div>
        <p v-if="pair[1]" class="type-caption muted mt-3">按原文时间对齐。两次打点不同时，回听、文稿与评分均对应各自完整片段。均分仅统计已评分的片段。</p>
      </template>
      <section v-if="history.length" class="mt-7">
        <h2 class="type-section mb-3">全部练习 <span class="pill">{{ history.length }}</span></h2>
        <ul class="surface divide-y divide-[rgb(var(--separator))]">
          <li v-for="row in history" :key="row.id" class="flex flex-wrap items-center gap-3 px-4 py-3">
            <span v-if="pair.includes(row.id)" class="pill pill-indigo">{{ row.id === pair[0] ? 'A' : 'B' }}</span>
            <span class="type-caption">{{ labels.get(row.id) }}</span><span class="pill">{{ sessionLabel[row.status] }} · {{ row.segmentCount }} 段</span>
            <div class="ml-auto flex items-center">
              <button v-if="row.status !== 'completed'" type="button" class="btn-ghost" :disabled="disabled" @click="emit('practice', row)">{{ row.status === 'draft' ? '开始练习' : '继续练习' }}</button>
              <button v-if="row.segmentCount" type="button" class="btn-ghost" :disabled="disabled" @click="emit('review', row)">进入复盘</button>
              <button type="button" class="icon-btn hover-danger" :aria-label="pair.includes(row.id) ? '删除练习 ' + (row.id === pair[0] ? 'A' : 'B') : '删除 ' + labels.get(row.id)" title="删除这次练习" :disabled="disabled" @click="askDelete(row)"><Trash2 :size="16" /></button>
            </div>
          </li>
        </ul>
      </section>
    </template>
    <dialog ref="dialog" class="dialog-panel w-[min(440px,calc(100vw-32px))] p-6" aria-labelledby="delete-title" aria-describedby="delete-copy" @cancel.prevent="!busy && dialog?.close()">
      <h2 id="delete-title" class="type-section">删除这次练习？</h2>
      <p v-if="deleting" class="mt-3 font-medium">{{ labels.get(deleting.id) }}</p>
      <p id="delete-copy" class="muted mt-2 leading-relaxed">本次录音、文稿和诊断报告将永久删除，无法恢复。原素材、预设打点和其他练习都会保留。</p>
      <div class="mt-6 flex justify-end gap-2">
        <button type="button" class="btn" autofocus :disabled="busy" @click="dialog?.close()">取消</button>
        <button type="button" class="btn-destructive" :disabled="busy" @click="remove">删除这次练习</button>
      </div>
    </dialog>
  </div>
</template>

<style scoped>
.letter { display: grid; width: 32px; height: 32px; place-items: center; border-radius: 10px; background: rgb(var(--accent) / .12); color: rgb(var(--accent-text)); font-weight: 700; }
section:nth-child(2) .letter { color: rgb(var(--positive)); background: rgb(var(--positive) / .10); }
.clip, .clip .type-body { font-size:var(--type-transcript); line-height:1.7; }
.clip { display: block; width: 100%; padding: 12px; border-radius: 12px; text-align: left; overflow-wrap: anywhere; background: rgb(var(--raised) / .65); border: 1px solid transparent; }
.clip:hover, .clip[data-selected="true"] { background: rgb(var(--accent) / .06); border-color: rgb(var(--accent) / .28); }
</style>
