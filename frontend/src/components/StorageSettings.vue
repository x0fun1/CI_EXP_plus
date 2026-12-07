<script setup lang="ts">
import { nextTick, onMounted, ref } from 'vue'
import { CheckCircle2, FolderOpen, LoaderCircle, RotateCcw, TriangleAlert } from 'lucide-vue-next'
import { errorText, formatBytes, services, type StorageInfo } from '../api'

type Migration = { path: string; reset: boolean }
const info = ref<StorageInfo>()
const busy = ref('')
const notice = ref('')
const error = ref('')
const migration = ref<Migration>()
const migrating = ref(false)
const dialog = ref<HTMLDialogElement>()
const dialogTitle = ref<HTMLHeadingElement>()
const changeButton = ref<HTMLButtonElement>()
const resetButton = ref<HTMLButtonElement>()

async function run<T>(label: string, failure: string, perform: () => Promise<T>) {
  if (busy.value || migration.value) return
  busy.value = label
  error.value = ''
  notice.value = ''
  try { return await perform() }
  catch (cause) { error.value = `${failure}：${errorText(cause)}` }
  finally { busy.value = '' }
}

function loadStorage() {
  return run('正在读取存储信息…', '无法读取存储信息', async () => {
    info.value = await services().StorageService.GetStorageInfo()
  })
}

function openFolder(kind: 'data' | 'library') {
  const name = kind === 'data' ? '软件数据目录' : '素材库文件夹'
  return run(`正在打开${name}…`, `无法打开${name}`, () => {
    const storage = services().StorageService
    return kind === 'data' ? storage.OpenDataFolder() : storage.OpenLibraryFolder()
  })
}

async function showMigration(path: string, reset: boolean) {
  if (busy.value || migration.value) return
  error.value = ''
  notice.value = ''
  migration.value = { path, reset }
  await nextTick()
  dialog.value?.showModal()
  dialogTitle.value?.focus()
}

async function chooseLocation() {
  if (!info.value || busy.value || migration.value) return
  const path = await run('正在选择文件夹…', '无法选择素材库文件夹', () => services().StorageService.PickLibraryFolder())
  if (path && path !== info.value.libraryDir) return showMigration(path, false)
  if (path) notice.value = '素材库已保存在此位置。'
  await nextTick()
  changeButton.value?.focus()
}

function resetLocation() {
  if (info.value && !info.value.isDefaultLibrary) return showMigration(info.value.defaultLibraryDir, true)
}

async function closeMigration() {
  if (migrating.value || !migration.value) return
  const { reset } = migration.value
  dialog.value?.close()
  migration.value = undefined
  await nextTick()
  const returnTo = reset && !resetButton.value?.disabled ? resetButton.value : changeButton.value
  if (returnTo?.isConnected && !returnTo.disabled) returnTo.focus()
}

async function applyMigration() {
  const target = migration.value
  if (!target || migrating.value) return
  migrating.value = true
  await nextTick()
  dialogTitle.value?.focus()
  try {
    const storage = services().StorageService
    info.value = target.reset ? await storage.ResetLibraryPathToDefault() : await storage.ChangeLibraryPath(target.path)
    notice.value = target.reset ? '素材库已恢复到默认位置。' : '素材库已迁移至新位置。'
  } catch (cause) {
    error.value = `素材库迁移失败：${errorText(cause)}`
  } finally {
    migrating.value = false
    await closeMigration()
  }
}

onMounted(() => { void loadStorage() })
</script>

<template>
  <section aria-labelledby="storage-title" class="grid min-w-0 gap-4">
    <header class="surface p-5 sm:p-6">
      <h2 id="storage-title" class="type-section">存储与路径</h2>
      <p class="muted mt-1.5 leading-relaxed">查看软件数据和素材库位置，或迁移素材库到其他磁盘。</p>
    </header>
    <p v-if="error" class="notice-error" role="alert">
      <TriangleAlert :size="17" class="mt-0.5 shrink-0" aria-hidden="true" /><span class="min-w-0 [overflow-wrap:anywhere]">{{ error }}</span>
    </p>
    <p v-if="busy || notice" class="notice-info" role="status">
      <LoaderCircle v-if="busy" :size="17" class="mt-0.5 shrink-0 animate-spin" aria-hidden="true" />
      <CheckCircle2 v-else :size="17" class="mt-0.5 shrink-0" aria-hidden="true" />{{ busy || notice }}
    </p>
    <p v-if="info?.cleanupWarning" class="notice border-[rgb(var(--warning)/.25)] bg-[rgb(var(--warning)/.08)] text-[rgb(var(--warning))]" role="status">
      <TriangleAlert :size="17" class="mt-0.5 shrink-0" aria-hidden="true" /><span class="min-w-0 [overflow-wrap:anywhere]">{{ info.cleanupWarning }}</span>
    </p>

    <div v-if="info" class="grid gap-4">
      <section aria-labelledby="data-directory-title" class="surface min-w-0 p-4 sm:p-5">
        <div class="flex flex-wrap items-center justify-between gap-3">
          <div class="min-w-0"><h3 id="data-directory-title" class="font-semibold">软件数据目录</h3><p class="muted mt-1 text-sm">包含数据库、练习记录与语音模型。</p></div>
          <button type="button" class="btn" :disabled="!!busy" title="在文件管理器中打开软件数据目录" @click="openFolder('data')"><FolderOpen :size="16" aria-hidden="true" />打开目录</button>
        </div>
        <p class="path-display mt-3"><code>{{ info.dataDir }}</code></p>
      </section>

      <section aria-labelledby="library-directory-title" class="surface min-w-0 p-4 sm:p-5">
        <div class="flex flex-wrap items-start justify-between gap-3">
          <div class="min-w-0"><div class="flex flex-wrap items-center gap-2"><h3 id="library-directory-title" class="font-semibold">素材库保存位置</h3><span class="pill" :class="info.isDefaultLibrary ? '' : 'pill-indigo'">{{ info.isDefaultLibrary ? '默认位置' : '自定义位置' }}</span></div><p class="muted mt-1 text-sm">已占用 <span class="number">{{ formatBytes(info.libraryBytes, true) }}</span></p></div>
        </div>
        <p class="path-display mt-3"><code>{{ info.libraryDir }}</code></p>
        <div class="mt-4 flex flex-wrap gap-2">
          <button ref="changeButton" type="button" class="btn-primary" :disabled="!!busy" @click="chooseLocation">更改位置</button>
          <button type="button" class="btn" :disabled="!!busy" title="在文件管理器中打开素材库文件夹" @click="openFolder('library')"><FolderOpen :size="16" aria-hidden="true" />打开文件夹</button>
          <button ref="resetButton" type="button" class="btn" :disabled="!!busy || info.isDefaultLibrary" @click="resetLocation"><RotateCcw :size="16" aria-hidden="true" />恢复默认</button>
        </div>
      </section>
    </div>
    <button v-else-if="error" type="button" class="btn w-fit" @click="loadStorage">重新读取存储信息</button>

    <dialog ref="dialog" aria-labelledby="storage-migration-title" aria-describedby="storage-migration-description"
      class="dialog-panel m-auto max-h-[calc(100dvh-32px)] w-[min(460px,calc(100vw-32px))] overflow-y-auto rounded-2xl border p-6" @cancel.prevent="closeMigration">
      <template v-if="migration">
        <h3 id="storage-migration-title" ref="dialogTitle" class="flex items-center gap-2.5 text-lg font-semibold" tabindex="-1">
          <LoaderCircle v-if="migrating" :size="20" class="accent shrink-0 animate-spin" aria-hidden="true" />
          {{ migrating ? '正在迁移素材库' : migration.reset ? '恢复默认素材库位置？' : '更改素材库位置？' }}
        </h3>
        <p id="storage-migration-description" class="muted mt-3 leading-relaxed">
          {{ migrating ? '正在将旧素材库中的所有文件迁移至新目录，请勿关闭软件…' : '当前素材库文件夹中的所有文件（含回收站素材）将迁移到：' }}
        </p>
        <p class="path-display mt-3"><code>{{ migration.path }}</code></p>
        <div v-if="!migrating" class="mt-6 flex flex-wrap justify-end gap-2">
          <button type="button" class="btn" @click="closeMigration">取消</button>
          <button type="button" class="btn-primary" @click="applyMigration">{{ migration.reset ? '迁移并恢复默认' : '迁移到新位置' }}</button>
        </div>
      </template>
    </dialog>
  </section>
</template>

<style scoped>
.path-display { @apply select-text rounded-lg px-3 py-2 text-sm leading-relaxed; background: rgb(var(--subtle)); overflow-wrap: anywhere; }
</style>
