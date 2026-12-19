<script setup lang="ts">
import { nextTick, onBeforeUnmount, onMounted, ref } from 'vue'
import { AudioLines, Download, LoaderCircle, Trash2, TriangleAlert, X } from 'lucide-vue-next'
import { errorText, services, type ASRDownloadProgress, type ASRDownloadSource, type ASRModelInfo, type ASRModelStatus } from '../api'
import DownloadStatus from './DownloadStatus.vue'

const models = ref<ASRModelInfo[]>([])
const mirror = ref<ASRDownloadSource>('default')
const loading = ref(true)
const error = ref('')
const requesting = ref(new Set<string>())
const canceling = ref(new Set<string>())
const changing = ref('')
const removing = ref<ASRModelInfo>()
const deleteDialog = ref<HTMLDialogElement>()
const modelSection = ref<HTMLElement>()
let deleteReturnFocus: HTMLButtonElement | undefined
const unsubscribe: (() => void)[] = []
const recentProgress = new Map<string, { revision: number; value: ASRDownloadProgress }>()
let active = true
let refreshID = 0
let revision = 0

const statusLabel: Record<ASRModelStatus, string> = {
  not_installed: '未安装', downloading: '下载中', extracting: '解压校验中', ready: '已就绪', error: '安装失败',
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

function askDelete(model: ASRModelInfo, event: Event) {
  removing.value = model
  deleteReturnFocus = event.currentTarget instanceof HTMLButtonElement ? event.currentTarget : undefined
  deleteDialog.value?.showModal()
}

async function restoreDeleteFocus() {
  await nextTick()
  if (changing.value) return
  const target = deleteReturnFocus?.isConnected && !deleteReturnFocus.disabled
    ? deleteReturnFocus
    : modelSection.value?.querySelector<HTMLButtonElement>('button:not(:disabled)')
  target?.focus()
  deleteReturnFocus = undefined
}

function deleteModel() {
  const model = removing.value
  deleteDialog.value?.close()
  if (model) void changeModel(model.id, () => services().ASRModelManager.DeleteASRModel(model.id)).finally(restoreDeleteFocus)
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
  <section ref="modelSection" class="grid gap-4" aria-labelledby="asr-models-title">
    <div class="surface flex flex-wrap items-center justify-between gap-4 p-5 sm:p-6">
      <div class="min-w-0 flex-1">
        <h2 id="asr-models-title" class="type-section">语音识别模型</h2>
        <p class="muted mt-1.5 text-sm leading-relaxed">下载后可离线识别原文与译文。识别在本机完成。</p>
      </div>
      <details class="min-w-36"><summary class="accent type-caption py-2">下载来源</summary>
      <label class="form-label min-w-[144px]" for="asr-mirror">下载源<select id="asr-mirror" v-model="mirror" class="field"><option value="default">默认源</option><option value="mirror">国内镜像</option></select></label>
      </details>
    </div>
    <p v-if="error" class="notice-error" role="alert"><TriangleAlert :size="17" class="mt-0.5 shrink-0" aria-hidden="true" />{{ error }}</p>
    <div v-if="loading" class="notice-info" role="status"><LoaderCircle :size="17" class="shrink-0 animate-spin" aria-hidden="true" />正在读取本地模型…</div>
    <div v-else class="grid gap-4">
      <DownloadStatus v-for="model in models" :key="model.id" :title="model.name" :description="model.description"
        :status="requesting.has(model.id) && !installing(model) ? '准备下载' : statusLabel[model.status]"
        :tone="model.status === 'ready' ? 'success' : model.status === 'error' ? 'danger' : installing(model) || requesting.has(model.id) ? 'accent' : 'neutral'"
        :active="installing(model) || requesting.has(model.id)" :progress="installing(model) ? model.progress : null" :error="model.errorMsg"
        :phase-label="model.status === 'extracting' ? '正在解压并校验模型…' : installing(model) ? '正在下载模型…' : '正在准备下载…'">
        <template #icon><AudioLines :size="20" /></template>
        <template #badges><span v-if="model.isActive && model.status === 'ready'" class="pill pill-indigo">当前使用中</span></template>
        <template v-if="model.status === 'ready' && model.modelDir" #details>
          <details><summary class="muted type-meta">模型位置</summary><p class="number mt-2 select-text [overflow-wrap:anywhere]">{{ model.modelDir }}</p></details>
        </template>
        <template #actions>
          <button v-if="installing(model) || requesting.has(model.id)" type="button" class="btn" :disabled="!installing(model) || canceling.has(model.id)" @click="cancelDownload(model)"><X :size="15" aria-hidden="true" />{{ canceling.has(model.id) ? '正在取消…' : '取消下载' }}</button>
          <template v-else-if="model.status === 'ready'">
            <button v-if="!model.isActive" type="button" class="btn-primary" :disabled="!!changing" @click="changeModel(model.id, () => services().ASRModelManager.SetActiveASRModel(model.id))"><LoaderCircle v-if="changing === model.id" :size="16" class="animate-spin" aria-hidden="true" />切换为此模型</button>
            <button type="button" class="btn-danger" :disabled="!!changing" @click="askDelete(model, $event)"><Trash2 :size="16" aria-hidden="true" />删除模型</button>
          </template>
          <button v-else type="button" class="btn-primary" @click="download(model)"><Download :size="16" aria-hidden="true" />{{ model.status === 'error' ? '重新下载并启用' : '下载并启用' }}</button>
        </template>
      </DownloadStatus>
    </div>
    <dialog ref="deleteDialog" class="dialog-panel m-auto w-[min(400px,calc(100vw-32px))] rounded-2xl border p-6" aria-labelledby="delete-asr-title" aria-describedby="delete-asr-note" @cancel.prevent="deleteDialog?.close()" @close="restoreDeleteFocus">
      <h2 id="delete-asr-title" class="type-section">删除本地模型？</h2>
      <p id="delete-asr-note" class="muted mt-3 break-words">删除「{{ removing?.name }}」会释放磁盘空间。再次使用时需要重新下载。</p>
      <div class="mt-6 flex justify-end gap-2">
        <button type="button" class="btn" autofocus @click="deleteDialog?.close()">取消</button>
        <button type="button" class="btn-danger" @click="deleteModel">删除模型</button>
      </div>
    </dialog>
  </section>
</template>
