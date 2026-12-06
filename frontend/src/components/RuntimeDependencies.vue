<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { CheckCircle2, Download, HardDriveDownload, LoaderCircle, TriangleAlert, X } from 'lucide-vue-next'
import { errorText, formatBytes, services, type RuntimeDependencyInfo, type RuntimeDependencyProgress } from '../api'

const info = ref<RuntimeDependencyInfo>()
const busy = ref(false)
const canceling = ref(false)
const loading = ref(true)
const error = ref('')
let active = true
let query = 0
const unsubscribe: (() => void)[] = []

const isInstalling = computed(() => info.value?.status === 'downloading' || info.value?.status === 'extracting')
const percent = computed(() => Math.max(0, Math.min(100, info.value?.progress?.percent ?? 0)))
const statusLabel = computed(() => {
  switch (info.value?.status) {
    case 'ready': return '已就绪'
    case 'downloading': return '正在下载'
    case 'extracting': return '正在校验与安装'
    case 'error': return '检查失败'
    case 'unsupported': return '暂不支持自动下载'
    default: return '未安装'
  }
})

async function refresh() {
  const id = ++query
  try {
    const next = await services().RuntimeDependencyService.GetFFmpegInfo()
    if (active && id === query) info.value = next
  } catch (cause) {
    if (active && id === query) error.value = errorText(cause)
  } finally {
    if (active && id === query) loading.value = false
  }
}

function receiveProgress(progress: RuntimeDependencyProgress) {
  if (!info.value) return
  if (progress.phase === 'ready' || progress.phase === 'error' || progress.phase === 'canceled') {
    void refresh()
    return
  }
  info.value = { ...info.value, status: progress.phase, progress }
}

async function download() {
  if (busy.value || isInstalling.value) return
  busy.value = true
  canceling.value = false
  error.value = ''
  try { await services().RuntimeDependencyService.DownloadFFmpeg() }
  catch (cause) { if (active) error.value = errorText(cause) }
  finally {
    busy.value = false
    if (active) await refresh()
  }
}

async function cancel() {
  if (!isInstalling.value || canceling.value) return
  canceling.value = true
  try { await services().RuntimeDependencyService.CancelFFmpegDownload() }
  catch (cause) { if (active) error.value = errorText(cause) }
}

onMounted(() => {
  unsubscribe.push(window.runtime.EventsOn<RuntimeDependencyProgress>('ffmpeg:dependency_progress', receiveProgress))
  void refresh()
})

onBeforeUnmount(() => {
  active = false
  unsubscribe.forEach(off => off())
})
</script>

<template>
  <section class="grid gap-4" aria-labelledby="runtime-dependencies-title">
    <article class="surface grid gap-4 p-5 sm:p-6">
      <div class="flex flex-wrap items-start justify-between gap-4">
        <div class="flex min-w-0 items-start gap-3">
          <span class="accent flex h-10 w-10 shrink-0 items-center justify-center rounded-lg bg-indigo-500/10"><HardDriveDownload :size="20" /></span>
          <div class="min-w-0">
            <h2 id="runtime-dependencies-title" class="text-lg font-semibold">FFmpeg 运行依赖</h2>
            <p class="muted mt-1 text-sm leading-relaxed">用于音视频导入、播放兼容、复盘识别与音频导出。应用会优先使用本地托管版本，也支持使用系统 PATH 中已安装的版本。</p>
          </div>
        </div>
        <span class="pill shrink-0" :class="info?.status === 'ready' ? 'pill-green' : info?.status === 'error' || info?.status === 'unsupported' ? 'pill-amber' : isInstalling ? 'pill-indigo' : ''">
          <CheckCircle2 v-if="info?.status === 'ready'" :size="13" />{{ statusLabel }}
        </span>
      </div>

      <p class="quiet text-xs">当前平台：<span class="number">{{ info?.platform || '正在检测…' }}</span>。受支持的平台可从固定版本 v9.1 下载，安装前会验证 SHA-256 并检查 ffmpeg 与 ffprobe 是否可运行。</p>
      <p v-if="info?.status === 'ready'" class="notice-info" role="status"><CheckCircle2 :size="17" class="mt-0.5 shrink-0" />FFmpeg 与 FFprobe 已就绪，版本 {{ info.version }}（{{ info.source === 'managed' ? '应用本地版本' : info.source === 'mixed' ? '应用与系统混合来源' : '系统 PATH' }}）。</p>
      <p v-else-if="info?.status === 'unsupported'" class="notice-error" role="alert"><TriangleAlert :size="17" class="mt-0.5 shrink-0" />{{ info.errorMsg }}</p>
      <p v-else-if="info?.errorMsg && info.status === 'error'" class="notice-error" role="alert"><TriangleAlert :size="17" class="mt-0.5 shrink-0" />{{ info.errorMsg }}</p>
      <p v-if="error" class="notice-error" role="alert"><TriangleAlert :size="17" class="mt-0.5 shrink-0" />{{ error }}</p>

      <div v-if="info?.status === 'ready'" class="grid gap-1 text-xs quiet">
        <p class="min-w-0 break-all">ffmpeg：<span class="number">{{ info.ffmpegPath }}</span></p>
        <p class="min-w-0 break-all">ffprobe：<span class="number">{{ info.ffprobePath }}</span></p>
      </div>

      <div v-if="isInstalling || busy" class="grid gap-2">
        <div class="flex flex-wrap items-center justify-between gap-2 text-sm"><span>{{ info?.status === 'extracting' ? '正在校验并安装…' : '正在下载固定版本…' }}</span><span class="number">{{ Math.round(percent) }}%</span></div>
        <progress class="h-2 w-full accent-indigo-500" :value="percent" max="100" aria-label="FFmpeg 下载进度"></progress>
        <p v-if="info?.progress" class="quiet number text-xs">
          {{ formatBytes(info.progress.downloadedBytes) }} / {{ formatBytes(info.progress.totalBytes) }}<template v-if="info.progress.bytesPerSecond > 0"> · {{ formatBytes(info.progress.bytesPerSecond) }}/s</template>
        </p>
      </div>

      <div class="flex flex-wrap items-center gap-2 border-t border-[rgb(var(--border))] pt-4">
        <button v-if="isInstalling || busy" type="button" class="btn" :disabled="canceling" @click="cancel">
          <X :size="15" />{{ canceling ? '正在取消…' : '取消下载' }}
        </button>
        <button v-else type="button" class="btn-primary" :disabled="loading || !info?.canDownload" @click="download">
          <LoaderCircle v-if="loading || busy" :size="16" class="animate-spin" /><Download v-else :size="16" />
          {{ info?.status === 'ready' && info.source === 'managed' ? '重新安装托管版本' : info?.status === 'ready' ? '安装托管版本' : '下载并安装 FFmpeg' }}
        </button>
        <button v-if="!isInstalling && !busy" type="button" class="btn" :disabled="loading" @click="refresh">重新检测</button>
      </div>
    </article>
  </section>
</template>
