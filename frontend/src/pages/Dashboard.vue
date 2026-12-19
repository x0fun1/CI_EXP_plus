<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { Archive, AudioLines, LibraryBig, ArrowUpRight, ChevronRight, Clock3, Columns2, Film, FolderOpen, Layers3, LoaderCircle, Play, Search, Trash2 } from 'lucide-vue-next'
import { clock, errorText, practiceLabel, services, sessionLabel, type PracticeMode, type SessionSummary } from '../api'
import ImportZone from '../components/ImportZone.vue'
import RuntimeErrorNotice from '../components/RuntimeErrorNotice.vue'

const props = defineProps<{ reviewOnly: boolean; importing: boolean; importError: string; practiceMode: PracticeMode }>()
const emit = defineEmits<{ library: []; browse: []; practice: [session: SessionSummary]; review: [session: SessionSummary]; compare: [session: SessionSummary]; deleted: [id: string] }>()
const sessions = ref<SessionSummary[]>([])
const loading = ref(true)
const error = ref('')
const query = ref('')
const filter = ref('all')
const deleting = ref<SessionSummary>()
const pending = ref(false)
const dialog = ref<HTMLDialogElement>()
const attempts = computed(() => {
  const counts = new Map<string, number>()
  for (const { materialId, segmentCount } of sessions.value) {
    if (materialId && segmentCount) counts.set(materialId, (counts.get(materialId) ?? 0) + 1)
  }
  return counts
})
const records = computed(() => props.reviewOnly ? sessions.value.filter(s => s.segmentCount) : sessions.value)
const recent = computed(() => records.value.find(s => s.status === 'practicing') ?? records.value.find(s => s.status === 'completed'))
const materials = computed(() => {
  const seen = new Set<string>()
  return sessions.value.filter(row => {
    if (!row.materialId || seen.has(row.materialId)) return false
    seen.add(row.materialId)
    return true
  }).slice(0, 3)
})
const shown = computed(() => records.value.filter(session => {
  const matches = filter.value === 'all' || (filter.value === 'completed' ? session.status === 'completed' : session.status !== 'completed')
  return matches && session.title.toLowerCase().includes(query.value.trim().toLowerCase())
}))
const date = new Intl.DateTimeFormat('zh-CN', { year: 'numeric', month: '2-digit', day: '2-digit' })

async function refresh() {
  loading.value = true
  error.value = ''
  try { sessions.value = await services().SessionService.ListSessions() }
  catch (cause) { error.value = errorText(cause) }
  finally { loading.value = false }
}

function askDelete(session: SessionSummary) {
  deleting.value = session
  dialog.value?.showModal()
}

async function remove() {
  if (!deleting.value || pending.value) return
  const id = deleting.value.id
  pending.value = true
  let message = ''
  try { await services().SessionService.DeleteSession(id) }
  catch (cause) { message = errorText(cause) }
  finally { pending.value = false; dialog.value?.close() }
  await refresh()
  if (!sessions.value.some(session => session.id === id)) emit('deleted', id)
  if (message) error.value = message
}

onMounted(refresh)
</script>

<template>
  <div class="page-wrap dropzone">
    <header class="page-toolbar">
      <h1 class="page-title">{{ reviewOnly ? '练习复盘' : '练习工作台' }}</h1>
      <div v-if="!reviewOnly" class="toolbar-actions">
        <button type="button" class="btn" @click="emit('library')"><LibraryBig :size="16"/>从素材库开始</button>
        <button v-if="sessions.length" type="button" class="btn-primary" :disabled="importing" @click="emit('browse')"><FolderOpen :size="16"/>导入素材</button>
      </div>
    </header>
    <ImportZone v-if="!reviewOnly && !sessions.length && !loading" :busy="importing" :practice-mode="practiceMode" @browse="emit('browse')" />
    <section v-if="!reviewOnly && recent" class="surface flex flex-wrap items-center gap-4 p-5" aria-label="最近练习">
      <div class="min-w-0 flex-1 basis-56">
        <p class="accent type-meta">{{ recent.status === 'practicing' ? '上次未完成' : '最近完成' }} · {{ practiceLabel[recent.practiceMode] }}</p>
        <h2 class="type-section mt-1.5 truncate" :title="recent.title">{{ recent.title }}</h2>
        <div class="muted type-caption mt-2 flex flex-wrap items-center gap-3">
          <span v-if="recent.savedEndMs" class="number">{{ clock(recent.savedEndMs) }} / {{ clock(recent.durationMs) }}</span>
          <span>{{ recent.segmentCount }} 段</span>
          <span v-if="recent.savedEndMs && recent.durationMs" class="progress-track w-36"><span class="progress-fill block" :style="{width: Math.min(100, recent.savedEndMs * 100 / recent.durationMs) + '%'}"></span></span>
        </div>
      </div>
      <button v-if="recent.status === 'practicing'" type="button" class="btn-primary min-h-11" aria-label="继续上次练习" @click="emit('practice', recent)"><Play :size="16"/>继续上次练习</button>
      <button v-else type="button" class="btn" @click="emit('review', recent)">查看最近复盘<ArrowUpRight :size="16"/></button>
    </section>
    <div v-if="!reviewOnly && materials.length > 1" class="mt-4 flex items-center gap-2 overflow-x-auto pb-1">
      <span class="type-meta muted shrink-0">最近素材</span>
      <button v-for="item in materials" :key="item.materialId" class="btn-ghost min-w-0 max-w-[28%] shrink" type="button" :title="'查看练习记录 · ' + item.title" @click="emit('compare', item)">
        <AudioLines :size="14" class="accent"/><span class="truncate">{{ item.title }}</span>
      </button>
    </div>
    <RuntimeErrorNotice v-if="importError" :message="importError" class="mt-4" />

    <section class="mt-6" aria-labelledby="history-title">
      <div class="mb-4 flex flex-wrap items-center justify-between gap-3">
        <div class="flex items-center gap-2.5">
          <h2 id="history-title" class="text-lg font-semibold tracking-tight">历史练习</h2>
          <span class="pill number">{{ records.length }}</span>
        </div>
        <div v-if="records.length" class="flex flex-wrap items-center gap-2.5">
          <label class="relative">
            <Search :size="15" class="quiet pointer-events-none absolute left-3 top-3" />
            <input v-model="query" class="field h-10 w-44 pl-9" type="search" aria-label="搜索练习" placeholder="搜索练习">
          </label>
          <select v-model="filter" class="field h-10 w-auto py-1.5" aria-label="按状态筛选">
            <option value="all">全部状态</option>
            <option value="active">待开始 / 练习中</option>
            <option value="completed">已完成</option>
          </select>
        </div>
      </div>
      <RuntimeErrorNotice v-if="error" :message="error" class="mb-4" />
      <div v-if="loading" class="surface quiet flex min-h-32 items-center justify-center gap-2.5">
        <LoaderCircle :size="18" class="animate-spin" />正在读取历史练习
      </div>
      <div v-else-if="!shown.length" class="surface flex min-h-48 flex-col items-center justify-center gap-2.5 px-5 py-7 text-center">
        <Archive :size="23" class="quiet" :stroke-width="1.55" />
        <p class="font-medium">{{ records.length ? '没有符合条件的练习' : reviewOnly ? '还没有可回听的录音' : '暂无练习记录' }}</p>
        <p v-if="!records.length" class="quiet text-xs">完成录音后，即可在这里继续练习或回听。</p>
        <button v-if="reviewOnly && !records.length" type="button" class="btn" @click="emit('library')">从素材库开始</button>
        <button v-else-if="!sessions.length" type="button" class="btn-primary mt-1" :disabled="importing" @click="emit('browse')"><FolderOpen :size="16" aria-hidden="true" />{{ importing ? '正在导入…' : '导入首个素材' }}</button>
      </div>
      <ul v-else class="surface divide-y divide-[rgb(var(--separator))]">
        <li v-for="session in shown" :key="session.id" class="flex flex-wrap items-center gap-x-4 gap-y-3 px-4 py-3 lg:flex-nowrap">
          <span class="accent flex h-11 w-11 shrink-0 items-center justify-center rounded-xl bg-[rgb(var(--accent)/.1)]">
            <Film v-if="session.mediaType === 'video'" :size="21" />
            <AudioLines v-else :size="21" />
          </span>
          <div class="min-w-0 flex-1 basis-60">
            <div class="flex items-center gap-2.5">
              <h3 class="truncate font-semibold" :title="session.title">{{ session.title }}</h3>
              <span class="pill" :class="session.status === 'completed' ? 'pill-green' : session.status === 'practicing' ? 'pill-indigo' : ''">{{ sessionLabel[session.status] }}</span>
            </div>
            <div class="quiet mt-1.5 flex flex-wrap items-center gap-x-4 gap-y-0.5 text-xs">
              <span class="font-medium">{{ practiceLabel[session.status === 'draft' ? practiceMode : session.practiceMode] }}</span>
              <span class="number inline-flex items-center gap-1.5"><Clock3 :size="13" />{{ clock(session.durationMs) }}</span>
              <span class="inline-flex items-center gap-1.5"><Layers3 :size="13" />{{ session.segmentCount }} 段</span>
              <time :datetime="session.updatedAt">{{ date.format(new Date(session.updatedAt)) }}</time>
            </div>
          </div>
          <div class="ml-auto flex flex-wrap items-center gap-1.5">
            <button v-if="(attempts.get(session.materialId) ?? 0) > 1" type="button" class="btn-ghost" @click="emit('compare', session)">
              <Columns2 :size="15" />对比 {{ attempts.get(session.materialId) }} 次练习
            </button>
            <button v-if="session.status !== 'completed'" type="button" class="btn" @click="emit('practice', session)">
              <Play :size="14" />{{ session.status === 'draft' ? '开始练习' : '继续练习' }}
            </button>
            <button type="button" class="btn-ghost" :disabled="!session.segmentCount" @click="emit('review', session)">
              进入复盘<ChevronRight :size="14" />
            </button>
            <button type="button" class="icon-btn hover-danger" :aria-label="`删除 ${session.title}`" title="删除练习" @click="askDelete(session)"><Trash2 :size="17" /></button>
          </div>
        </li>
      </ul>
    </section>
    <dialog ref="dialog" aria-labelledby="session-delete-title" aria-describedby="session-delete-description" class="dialog-panel w-[min(420px,calc(100vw-32px))] p-6" @cancel.prevent="!pending && dialog?.close()">
      <h2 id="session-delete-title" class="type-section">删除练习？</h2>
      <p id="session-delete-description" class="muted mt-3 break-words leading-relaxed">「{{ deleting?.title }}」的录音、文稿和诊断报告会永久删除，原始素材会保留。</p>
      <div class="mt-6 flex justify-end gap-2">
        <button type="button" class="btn" autofocus :disabled="pending" @click="dialog?.close()">取消</button>
        <button type="button" class="btn-destructive" :disabled="pending" @click="remove">{{ pending ? '删除中…' : '删除练习' }}</button>
      </div>
    </dialog>
  </div>
</template>
