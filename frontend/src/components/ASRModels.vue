<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref } from 'vue'
import { AudioLines, Check, Download, LoaderCircle, Trash2, TriangleAlert, X } from 'lucide-vue-next'
import { errorText, services, type ASRDownloadProgress, type ASRDownloadSource, type ASRModelInfo, type ASRModelStatus } from '../api'

const models = ref<ASRModelInfo[]>([])
const mirror = ref<ASRDownloadSource>('default')
const loading = ref(true)
const error = ref('')
const requesting = ref(new Set<string>())
const canceling = ref(new Set<string>())
const changing = ref('')
const removing = ref<ASRModelInfo>()
const deleteDialog = ref<HTMLDialogElement>()
const unsubscribe: (() => void)[] = []
const recentProgress = new Map<string, { revision: number; value: ASRDownloadProgress }>()
let active = true
let refreshID = 0
let revision = 0

const statusLabel: Record<ASRModelStatus, string> = {
  not_installed: '未安装', downloading: '下载中', extracting: '解压校验中', ready: '已下载', error: '安装失败',
}
const units = ['B', 'KB', 'MB', 'GB', 'TB']
const number = new Intl.NumberFormat('zh-CN', { maximumFractionDigits: 1 })

function size(bytes: number) {
  if (bytes < 1024) return `${Math.max(0, bytes)} B`
  const index = Math.min(units.length - 1, Math.floor(Math.log(bytes) / Math.log(1024)))
  return `${number.format(bytes / 1024 ** index)} ${units[index]}`
}

function percent(model: ASRModelInfo) {
  return Math.max(0, Math.min(100, model.progress?.percent ?? 0))
}

function installing(model: ASRModelInfo) {
  return model.status === 'downloading' || model.status === 'extracting'
}

function withProgress(model: ASRModelInfo, update: ASRDownloadProgress): ASRModelInfo {
  if (update.phase !== 'downloading' && update.phase !== 'extracting') return model
  return { ...model, status: update.phase, progress: update, errorMsg: '' }
}

async function refresh() {
  const id = ++refreshID
  const before = revision
  try {
    const snapshot = await services().ASRModelManager.ListASRModels()
    if (!active || id !== refreshID) return
    models.value = snapshot.map(model => {
      const event = recentProgress.get(model.id)
      return event && event.revision > before ? withProgress(model, event.value) : model
    })
    for (const model of models.value) if (!installing(model)) canceling.value.delete(model.id)
  } catch (cause) {
    if (active && id === refreshID) error.value = errorText(cause)
  } finally {
    if (active && id === refreshID) loading.value = false
  }
}

function receiveProgress(progress: ASRDownloadProgress) {
  if (progress.phase === 'ready' || progress.phase === 'error') {
    recentProgress.delete(progress.modelId)
    void refresh()
    return
  }
  recentProgress.set(progress.modelId, { revision: ++revision, value: progress })
  models.value = models.value.map(model => model.id === progress.modelId ? withProgress(model, progress) : model)
}

function receiveReady(model: ASRModelInfo) {
  recentProgress.delete(model.id)
  models.value = models.value.map(item => item.id === model.id ? model : model.isActive ? { ...item, isActive: false } : item)
  void refresh()
}

async function download(model: ASRModelInfo) {
  if (requesting.value.has(model.id) || installing(model)) return
  requesting.value.add(model.id)
  error.value = ''
  try { await services().ASRModelManager.DownloadAndEnableASRModel(model.id, mirror.value) }
  catch (cause) { if (active) error.value = errorText(cause) }
  finally {
    requesting.value.delete(model.id)
    if (active) await refresh()
  }
}

async function cancelDownload(model: ASRModelInfo) {
  if (!installing(model) || canceling.value.has(model.id)) return
  canceling.value.add(model.id)
  error.value = ''
  try { await services().ASRModelManager.CancelASRModelDownload(model.id) }
  catch (cause) {
    canceling.value.delete(model.id)
    if (active) error.value = errorText(cause)
  }
  finally { if (active) await refresh() }
}

async function changeModel(id: string, operation: () => Promise<void>) {
  if (changing.value) return
  changing.value = id
  error.value = ''
  try { await operation() }
  catch (cause) { if (active) error.value = errorText(cause) }
  finally {
    if (active) await refresh()
    changing.value = ''
  }
}

function askDelete(model: ASRModelInfo) {
  removing.value = model
  deleteDialog.value?.showModal()
}

function deleteModel() {
  const model = removing.value
  deleteDialog.value?.close()
  if (model) void changeModel(model.id, () => services().ASRModelManager.DeleteASRModel(model.id))
}

onMounted(() => {
  unsubscribe.push(
    window.runtime.EventsOn<ASRDownloadProgress>('asr:download_progress', receiveProgress),
    window.runtime.EventsOn<ASRModelInfo>('asr:model_ready', receiveReady),
    window.runtime.EventsOn('asr:models_changed', () => { void refresh() }),
  )
  void refresh()
})

onBeforeUnmount(() => {
  active = false
  unsubscribe.forEach(off => off())
})
</script>

<template>
  <section class="grid gap-4" aria-labelledby="asr-models-title">
    <div class="surface flex flex-wrap items-center justify-between gap-4 px-4 py-3.5 sm:px-5">
      <h2 id="asr-models-title" class="text-lg font-semibold">本地语音识别</h2>
      <div class="form-label min-w-[140px] text-xs">
        <label for="asr-mirror">下载源</label>
        <select id="asr-mirror" v-model="mirror" class="field text-sm"><option value="default">默认源</option><option value="mirror">国内镜像</option></select>
      </div>
    </div>
    <p v-if="error" class="notice-error" role="alert"><TriangleAlert :size="17" class="mt-0.5 shrink-0" />{{ error }}</p>
    <div v-if="loading" class="notice-info" role="status"><LoaderCircle :size="17" class="shrink-0 animate-spin" />正在读取本地模型…</div>
    <div v-else class="grid gap-4 lg:grid-cols-2">
      <article v-for="model in models" :key="model.id" class="surface flex min-w-0 flex-col gap-4 p-4 sm:p-5">
        <div class="flex items-start gap-3">
          <span class="accent flex h-10 w-10 shrink-0 items-center justify-center rounded-lg bg-indigo-500/10"><AudioLines :size="20" /></span>
          <div class="min-w-0 space-y-2">
            <h3 class="break-words text-base font-semibold">{{ model.name }}</h3>
            <div class="flex flex-wrap gap-1.5">
              <span class="pill" :class="model.status === 'ready' ? 'pill-green' : model.status === 'error' ? 'pill-rose' : installing(model) ? 'pill-indigo' : ''"><Check v-if="model.status === 'ready'" :size="13" />{{ statusLabel[model.status] }}</span>
              <span v-if="model.isActive && model.status === 'ready'" class="pill pill-indigo">当前使用中</span>
            </div>
          </div>
        </div>
        <p class="muted text-sm leading-relaxed">{{ model.description }}</p>
        <p v-if="model.errorMsg" class="notice-error text-xs" role="alert"><TriangleAlert :size="15" class="mt-0.5 shrink-0" />{{ model.errorMsg }}</p>
        <div v-if="installing(model) || requesting.has(model.id)" class="mt-auto space-y-3">
          <div class="flex flex-wrap items-center justify-between gap-2 text-sm">
            <span class="font-medium">{{ model.status === 'extracting' ? '正在解压并校验…' : '正在下载…' }}</span>
            <span class="number">{{ Math.round(percent(model)) }}%</span>
          </div>
          <div class="h-2 overflow-hidden rounded-full bg-[rgb(var(--subtle))]" role="progressbar" :aria-label="`${model.name} 安装进度`" aria-valuemin="0" aria-valuemax="100" :aria-valuenow="Math.round(percent(model))">
            <div class="h-full rounded-full bg-indigo-500 transition-[width] duration-200 motion-reduce:transition-none" :style="{ width: `${percent(model)}%` }"></div>
          </div>
          <p v-if="model.status !== 'extracting' && model.progress" class="quiet number text-xs">
            {{ size(model.progress.downloadedBytes) }}<template v-if="model.progress.totalBytes"> / {{ size(model.progress.totalBytes) }}</template><template v-if="model.progress.bytesPerSecond > 0"> · {{ size(model.progress.bytesPerSecond) }}/s</template>
          </p>
          <button type="button" class="btn" :disabled="!installing(model) || canceling.has(model.id)" @click="cancelDownload(model)"><X :size="15" />{{ canceling.has(model.id) ? '正在取消…' : '取消下载' }}</button>
        </div>
        <div v-else class="mt-auto flex flex-wrap items-center gap-2">
          <template v-if="model.status === 'ready'">
            <button v-if="!model.isActive" type="button" class="btn-primary" :disabled="!!changing" @click="changeModel(model.id, () => services().ASRModelManager.SetActiveASRModel(model.id))">
              <LoaderCircle v-if="changing === model.id" :size="15" class="animate-spin" />切换为此模型
            </button>
            <button type="button" class="btn-danger" :disabled="!!changing" @click="askDelete(model)"><Trash2 :size="15" />删除模型</button>
          </template>
          <button v-else type="button" class="btn-primary" @click="download(model)"><Download :size="16" />一键下载并启用</button>
        </div>
      </article>
    </div>
    <dialog ref="deleteDialog" class="surface m-auto w-[min(400px,calc(100vw-32px))] p-6 text-[rgb(var(--text))] backdrop:bg-black/60" aria-labelledby="delete-asr-title" aria-describedby="delete-asr-note">
      <h2 id="delete-asr-title" class="text-lg font-semibold">删除本地模型？</h2>
      <p id="delete-asr-note" class="muted mt-3 break-words">删除「{{ removing?.name }}」会释放磁盘空间。再次使用时需要重新下载。</p>
      <div class="mt-6 flex justify-end gap-2">
        <button type="button" class="btn" autofocus @click="deleteDialog?.close()">取消</button>
        <button type="button" class="btn-danger" @click="deleteModel">删除模型</button>
      </div>
    </dialog>
  </section>
</template>
