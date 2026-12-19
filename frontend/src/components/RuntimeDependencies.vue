<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { Download, HardDriveDownload, LoaderCircle, X } from 'lucide-vue-next'
import { errorText, services, type RuntimeDependencyInfo, type RuntimeDependencyProgress } from '../api'
import DownloadStatus from './DownloadStatus.vue'

const info = ref<RuntimeDependencyInfo>()
const busy = ref(false)
const canceling = ref(false)
const loading = ref(true)
const error = ref('')
let active = true
let query = 0
const unsubscribe: (() => void)[] = []

const isInstalling = computed(() => info.value?.status === 'downloading' || info.value?.status === 'extracting')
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
const tone = computed(() => {
  switch (info.value?.status) {
    case 'ready': return 'success' as const
    case 'error': return 'danger' as const
    case 'unsupported': return 'warning' as const
    case 'downloading': case 'extracting': return 'accent' as const
    default: return 'neutral' as const
  }
})
const errorTextValue = computed(() => error.value || (info.value?.status === 'error' || info.value?.status === 'unsupported' ? info.value.errorMsg : ''))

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
  <section class="grid gap-4" aria-label="运行依赖">
    <DownloadStatus
      title="FFmpeg 运行依赖"
      description="用于导入音视频、录制 MP3、复盘和导出。优先使用应用托管版本。"
      :status="loading ? '正在检测' : statusLabel"
      :tone="tone"
      :active="isInstalling || busy"
      :phase-label="info?.status === 'extracting' ? '正在校验并安装 FFmpeg…' : '正在下载固定版本…'"
      :progress="info?.progress"
      :error="errorTextValue">
      <template #icon><HardDriveDownload :size="20" /></template>
      <template #details>
        <div class="grid gap-2">
          <p class="quiet type-caption">当前平台：<span class="number">{{ info?.platform || '正在检测…' }}</span>。支持平台使用固定版本 v9.1；安装前校验 SHA-256，并确认两个工具均可运行。</p>
          <p v-if="info?.status === 'ready'" class="quiet text-sm" role="status">版本 {{ info.version }} · {{ info.source === 'managed' ? '应用本地托管' : info.source === 'mixed' ? '应用与系统混合来源' : '系统 PATH' }}</p>
          <details v-if="info?.status === 'ready'"><summary class="muted type-meta">查看工具位置</summary>
            <p class="type-caption min-w-0 break-all"><span class="quiet">ffmpeg</span><br><span class="number">{{ info.ffmpegPath }}</span></p>
            <p class="type-caption min-w-0 break-all"><span class="quiet">ffprobe</span><br><span class="number">{{ info.ffprobePath }}</span></p>
          </details>
        </div>
      </template>
      <template #actions>
        <button v-if="isInstalling || busy" type="button" class="btn" :disabled="canceling" @click="cancel">
          <X :size="15" aria-hidden="true" />{{ canceling ? '正在取消…' : '取消下载' }}
        </button>
        <button v-else type="button" :class="info?.status === 'ready' ? 'btn' : 'btn-primary'" :disabled="loading || !info?.canDownload" @click="download">
          <LoaderCircle v-if="loading || busy" :size="16" class="animate-spin" aria-hidden="true" /><Download v-else :size="16" aria-hidden="true" />
          {{ info?.status === 'ready' && info.source === 'managed' ? '重新安装托管版本' : info?.status === 'ready' ? '安装托管版本' : '下载并安装 FFmpeg' }}
        </button>
        <button v-if="!isInstalling && !busy" type="button" class="btn" :disabled="loading" @click="refresh"><LoaderCircle v-if="loading" :size="16" class="animate-spin" aria-hidden="true" />重新检测</button>
      </template>
    </DownloadStatus>
  </section>
</template>
