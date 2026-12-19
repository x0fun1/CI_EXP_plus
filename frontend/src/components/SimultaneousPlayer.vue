<script setup lang="ts">
import { onBeforeUnmount, ref } from 'vue'
import { Headphones, LoaderCircle, Pause, Play } from 'lucide-vue-next'
import { clock, errorText, services, type ListeningMode } from '../api'
import { waitForMedia } from '../playback'

const props = defineProps<{ sessionId: string; duration: number }>()
const emit = defineEmits<{ play: [] }>()
const audio = ref<HTMLAudioElement>()
const kind = ref<ListeningMode>('stereo')
const labels = { stereo: '双声道', source: '仅原文', target: '仅译文' }
const position = ref(0)
const playing = ref(false)
const loading = ref(false)
const error = ref('')
let request: AbortController | undefined

function pause() {
  tick()
  request?.abort()
  audio.value?.pause()
  playing.value = false
  loading.value = false
}
defineExpose({ pause })
onBeforeUnmount(pause)

async function play() {
  const player = audio.value
  if (!player) return
  pause()
  emit('play')
  error.value = ''
  loading.value = true
  request = new AbortController()
  const { signal } = request
  try {
    const url = await services().ReviewService.SimultaneousURL(props.sessionId, kind.value)
    if (signal.aborted) return
    await waitForMedia(player, url, signal)
    if (signal.aborted) return
    if (position.value >= props.duration) position.value = 0
    player.currentTime = position.value / 1000
    await player.play()
    if (!signal.aborted) playing.value = true
  } catch (cause) {
    if (!signal.aborted) error.value = errorText(cause)
  } finally { if (!signal.aborted) loading.value = false }
}

function select(value: ListeningMode) {
  if (kind.value === value) return
  const resume = playing.value || loading.value
  pause()
  kind.value = value
  if (resume) void play()
}

function tick() {
  if (playing.value && audio.value) position.value = Math.min(props.duration, Math.round(audio.value.currentTime * 1000))
}

function seek(ms: number) {
  position.value = ms
  if (playing.value && audio.value) audio.value.currentTime = ms / 1000
}

function ended() {
  position.value = props.duration
  pause()
}
</script>

<template>
  <section class="surface mb-3 grid gap-2 px-4 py-3" aria-labelledby="sim-listen-title">
    <div class="flex flex-wrap items-center justify-between gap-3">
      <div class="flex flex-wrap items-center gap-2">
        <Headphones class="accent" :size="18" aria-hidden="true" />
        <h2 id="sim-listen-title" class="type-section">同步回听</h2>
        <span v-if="kind === 'stereo'" class="muted type-caption">左耳原文 · 右耳译文</span>
      </div>
      <div class="listen-switch" role="group" aria-label="回听声道">
        <button v-for="value in (['stereo', 'source', 'target'] as const)" :key="value" type="button"
          :aria-pressed="kind === value" @click="select(value)">{{ labels[value] }}</button>
      </div>
    </div>
    <div class="listen-controls">
      <button type="button" class="btn-primary h-10 w-10 rounded-full p-0" :aria-label="playing || loading ? '暂停同步回听' : '播放同步回听'"
        :title="playing || loading ? '暂停同步回听' : '播放同步回听'" @click="playing || loading ? pause() : play()">
        <LoaderCircle v-if="loading" class="animate-spin" :size="17" /><Pause v-else-if="playing" :size="17" /><Play v-else :size="17" />
      </button>
      <input type="range" min="0" :max="duration" :value="position" :disabled="loading" aria-label="同步回听进度"
        :aria-valuetext="clock(position, true)" @input="seek(Number(($event.target as HTMLInputElement).value))">
      <span class="muted number">{{ clock(position) }} / {{ clock(duration) }}</span>
    </div>
    <audio ref="audio" preload="metadata" @timeupdate="tick" @ended="ended" @pause="playing = false"
      @error="playing && (error = '同步回听中断，请重新播放。')"></audio>
    <p v-if="error" class="notice-error" role="alert">{{ error }}</p>
  </section>
</template>

<style scoped>
.listen-switch { display: inline-flex; gap: 2px; padding: 3px; border-radius: 10px; background: rgb(var(--bg-window)); border: 1px solid rgb(var(--separator)); }
.listen-switch button { padding: 5px 12px; min-height: 32px; border-radius: 7px; color: rgb(var(--text-secondary)); font-weight: 500; }
.listen-switch button[aria-pressed='true'] { background: rgb(var(--bg-elevated)); color: rgb(var(--accent-text)); box-shadow: 0 1px 3px rgb(var(--shadow) / .12); }
.listen-controls { display: grid; grid-template-columns: 40px minmax(0, 1fr) auto; align-items: center; gap: 14px; }
.listen-controls input { width: 100%; height: 26px; }
@media (max-width: 540px) { .listen-controls { grid-template-columns: 40px 1fr; } .listen-controls span { grid-column: 2; } }
</style>
