<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, shallowRef } from 'vue'
import { Archive, ArrowDownAZ, ArrowUpAZ, AudioLines, Check, ChevronRight, CircleCheck, Clock3, Film, Folder, FolderInput, FolderOpen, FolderPlus, LoaderCircle, Pencil, Play, RotateCcw, Trash2, Upload, X } from 'lucide-vue-next'
import { clock, errorText, formatBytes, services, type Material, type MaterialFolder, type MaterialListing, type MaterialTrash, type Session } from '../api'
import { allowsMaterialDrop, materialDragType, trashDaysRemaining, trashRetentionDays } from '../material_rules'
import { useVirtualRows } from '../virtual_rows'
import RuntimeErrorNotice from '../components/RuntimeErrorNotice.vue'

const emit = defineEmits<{ practice: [session: Session] }>()
const listing = shallowRef<MaterialListing>({ folder: null, folders: [], materials: [], trashCount: 0 })
const folderTree = shallowRef<MaterialFolder[]>([])
const trash = shallowRef<MaterialTrash>({ folders: [], materials: [] })
const inTrash = ref(false)
const pending = ref('')
const error = ref('')
const message = ref('')
const dragging = ref<Material>()
const dropTarget = ref<string | null>(null)
const dialog = ref<HTMLDialogElement>()
const dialogError = ref('')
const folderName = ref('')
const sortOrder = ref<'asc' | 'desc'>('asc')
const selectionMode = ref(false)
const selectedMaterialIDs = ref<Set<string>>(new Set())
const selectionAnchor = ref('')
const moveTargetFolderID = ref('')
let shiftSelection = false
const now = ref(Date.now())
let mounted = true
let cleanupRefreshQueued = false
let offTrashCleaned: (() => void) | undefined
let clockTimer: number | undefined

type DialogRequest = { kind: 'folder'; folder?: MaterialFolder } | { kind: 'move'; materialIDs: string[] } | {
  kind: 'confirm'
  title: string
  description: string
  label: string
  perform: () => Promise<void>
}
const request = ref<DialogRequest>()
const folderID = computed(() => listing.value.folder?.id ?? '')
const activeFolderIDs = computed(() => new Set(listing.value.folders.filter(folder => !folder.isDeleted).map(folder => folder.id)))
const folderByID = computed(() => new Map(folderTree.value.map(folder => [folder.id, folder])))
const folderPath = computed(() => {
  const path: MaterialFolder[] = []
  const visited = new Set<string>()
  let folder = listing.value.folder
  while (folder && !visited.has(folder.id)) {
    visited.add(folder.id)
    path.unshift(folder)
    folder = folderByID.value.get(folder.parentId) ?? null
  }
  return path
})
const currentFolderLabel = computed(() => folderPath.value.length
  ? folderPath.value.map(folder => folder.name).join(' / ')
  : '根目录（未分类）')
const moveFolderOptions = computed(() => {
  const depth = new Map<string, number>()
  for (const folder of folderTree.value) {
    depth.set(folder.id, (depth.get(folder.parentId) ?? -1) + 1)
  }
  return folderTree.value.map(folder => ({ folder, depth: depth.get(folder.id) ?? 0 }))
})
const allMaterialsSelected = computed(() => listing.value.materials.length > 0 && listing.value.materials.every(item => selectedMaterialIDs.value.has(item.id)))
const trashItems = computed(() => [
  ...trash.value.folders.map(item => ({ kind: 'folder' as const, item })),
  ...trash.value.materials.map(item => ({ kind: 'material' as const, item })),
].map(row => {
  const timestamp = Date.parse(row.item.deletedAt ?? '')
  return { ...row, deletedAt: Number.isFinite(timestamp) ? timestamp : null }
}).sort((a, b) => (b.deletedAt ?? -Infinity) - (a.deletedAt ?? -Infinity)))
const dates = new Intl.DateTimeFormat('zh-CN', { dateStyle: 'medium', timeStyle: 'short' })

const pageRoot = ref<HTMLElement>()
const gridRoot = ref<HTMLElement>()
const trashRoot = ref<HTMLTableSectionElement>()
const cardHeight = 132
const cardGap = 12
const countColumns = () => window.innerWidth >= 1280 ? 3 : window.innerWidth >= 640 ? 2 : 1
const columns = ref(countColumns())
const resizeGrid = () => { columns.value = countColumns() }
const cards = computed(() => [
  ...listing.value.folders.map(item => ({ kind: 'folder' as const, item })),
  ...listing.value.materials.map(item => ({ kind: 'material' as const, item })),
])
const gridKeys = computed(() => Array.from({ length: Math.ceil(cards.value.length / columns.value) }, (_, i) => String(i)))
const { rows: cardRows, total: gridHeight } = useVirtualRows(gridRoot, () => gridKeys.value, {
  size: cardHeight, gap: cardGap,
  pinned: () => {
    if (!dragging.value) return
    const index = cards.value.findIndex(card => card.kind === 'material' && card.item.id === dragging.value?.id)
    if (index >= 0) return String(Math.floor(index / columns.value))
  },
})
const visibleCards = computed(() => {
  const count = columns.value
  return cardRows.value.flatMap(row => cards.value.slice(row.index * count, (row.index + 1) * count).map((card, column) => ({
    card, row: row.key, index: row.index * count + column,
    style: {
      top: `${row.top}px`, height: `${row.size}px`,
      width: `calc(${100 / count}% - ${(count - 1) * cardGap / count}px)`,
      left: `calc(${column * 100 / count}% + ${column * cardGap / count}px)`,
    },
  })))
})
const trashKeys = computed(() => trashItems.value.map(row => `${row.kind}-${row.item.id}`))
const { rows: trashRows, total: trashHeight } = useVirtualRows(trashRoot, () => trashKeys.value, { size: 63 })
const visibleTrash = computed(() => {
  type Row = { kind: 'space'; key: string; height: number } | { kind: 'item'; key: string; index: number; value: typeof trashItems.value[number] }
  const result: Row[] = []
  let offset = 0
  for (const row of trashRows.value) {
    if (row.top > offset) result.push({ kind: 'space', key: `space-${offset}`, height: row.top - offset })
    result.push({ kind: 'item', key: row.key, index: row.index, value: trashItems.value[row.index] })
    offset = row.top + row.size
  }
  if (trashHeight.value > offset) result.push({ kind: 'space', key: `space-${offset}`, height: trashHeight.value - offset })
  return result
})

function daysRemaining(deletedAt: number | null) {
  const days = trashDaysRemaining(deletedAt, now.value)
  if (days === null) return '—'
  return days > 0 ? `${days} 天后清除` : '即将清除'
}

async function loadFolder(id = folderID.value) {
	const api = services().MaterialService
	const [nextListing, nextTree] = await Promise.all([api.ListMaterialsAndFolders(id), api.ListFolderTree()])
	listing.value = nextListing
	folderTree.value = nextTree ?? []
	selectedMaterialIDs.value = new Set()
	selectionAnchor.value = ''
  inTrash.value = false
}

async function loadTrash() {
  trash.value = await services().MaterialService.ListTrash()
  now.value = Date.now()
  inTrash.value = true
}

function finishPending() {
  pending.value = ''
  if (cleanupRefreshQueued) void refreshAfterCleanup()
}

async function refreshAfterCleanup() {
  if (!mounted || pending.value) return
  cleanupRefreshQueued = false
  pending.value = '正在更新回收站…'
  try {
    if (inTrash.value) await loadTrash()
    else {
      const { trashCount } = await services().MaterialService.ListMaterialsAndFolders(folderID.value)
      listing.value = { ...listing.value, trashCount }
    }
  } catch (cause) {
    if (!error.value) error.value = errorText(cause)
  } finally { finishPending() }
}

async function run(label: string, perform: () => Promise<void>, report = error) {
  if (pending.value) return
  pending.value = label
  error.value = ''
  message.value = ''
  report.value = ''
  try { await perform() }
  catch (cause) { (dialog.value?.open ? report : error).value = errorText(cause) }
  finally { finishPending() }
}

function openFolder(id: string) {
  clearDrag()
  return run('正在读取素材…', async () => {
    await loadFolder(id)
    pageRoot.value?.closest('main')?.scrollTo(0, 0)
  })
}

function openTrash() {
  clearDrag()
  return run('正在读取回收站…', async () => {
    await loadTrash()
    pageRoot.value?.closest('main')?.scrollTo(0, 0)
  })
}

async function importIntoFolder(paths: string[]) {
  const unique = [...new Set(paths)]
  if (!unique.length) return
  const id = folderID.value
  const failures: string[] = []
  for (const path of unique) {
    try { await services().MaterialService.ImportMaterial(path, id) }
    catch (cause) { failures.push(`${path.split(/[/\\]/).pop()}：${errorText(cause)}`) }
  }
  await loadFolder(id)
  const imported = unique.length - failures.length
  if (imported) message.value = `已导入 ${imported} 个素材。`
  if (failures.length) error.value = failures.join('\n')
}

function importFiles(paths: string[]) {
  if (inTrash.value || dialog.value?.open || !paths.length) return
  return run('正在导入素材…', () => importIntoFolder(paths))
}

function pickFiles() {
  return run('正在导入素材…', async () => importIntoFolder((await services().MaterialService.PickMediaFiles()) ?? []))
}

function openLibraryLocation() {
  return run('正在打开素材库位置…', () => services().StorageService.OpenLibraryFolder())
}

defineExpose({ importFiles })

function practice(material: Material) {
  return run('正在打开练习室…', async () => {
    const session = await services().SessionService.CreateSessionFromMaterial(material.id)
    if (mounted) emit('practice', session)
  })
}

function beginDrag(event: DragEvent, material: Material) {
  if (pending.value || !event.dataTransfer) { event.preventDefault(); return }
  event.dataTransfer.setData(materialDragType, material.id)
  event.dataTransfer.effectAllowed = 'move'
  dragging.value = material
}

function clearDrag() {
  dragging.value = undefined
  dropTarget.value = null
}

function canDrop(event: DragEvent, id: string, payload?: string) {
  return allowsMaterialDrop(dragging.value, id, activeFolderIDs.value, Array.from(event.dataTransfer?.types ?? []),
    Boolean(pending.value || inTrash.value || dialog.value?.open), payload)
}

function dragOver(event: DragEvent, id: string) {
  if (!canDrop(event, id)) return
  event.preventDefault()
  event.stopPropagation()
  if (event.dataTransfer) event.dataTransfer.dropEffect = 'move'
  dropTarget.value = id
}

function dragLeave(event: DragEvent, id: string) {
  const container = event.currentTarget
  if (container instanceof Node && event.relatedTarget instanceof Node && container.contains(event.relatedTarget)) return
  if (dropTarget.value === id) dropTarget.value = null
}

function dropMaterial(event: DragEvent, id: string) {
  if (!canDrop(event, id)) return
  event.preventDefault()
  event.stopPropagation()
  const materialID = event.dataTransfer?.getData(materialDragType) ?? ''
  const isCurrent = canDrop(event, id, materialID)
  clearDrag()
  if (!isCurrent) return
  const destination = id ? listing.value.folders.find(folder => folder.id === id)?.name : '全部素材'
  return run('正在移动素材…', async () => {
    await services().MaterialService.MoveMaterialToFolder(materialID, id)
    await loadFolder()
    message.value = destination ? `已移动到「${destination}」。` : '素材已移动。'
  })
}

function setSelectionMode(enabled: boolean) {
  selectionMode.value = enabled
  selectedMaterialIDs.value = new Set()
  selectionAnchor.value = ''
}

function updateMaterialSelection(materialID: string, event: Event) {
  const input = event.currentTarget as HTMLInputElement
  const next = new Set(selectedMaterialIDs.value)
  if (input.checked && shiftSelection && selectionAnchor.value) {
    const first = listing.value.materials.findIndex(item => item.id === selectionAnchor.value)
    const last = listing.value.materials.findIndex(item => item.id === materialID)
    if (first >= 0 && last >= 0) {
      for (let index = Math.min(first, last); index <= Math.max(first, last); index++) next.add(listing.value.materials[index].id)
    } else next.add(materialID)
  } else if (input.checked) next.add(materialID)
  else next.delete(materialID)
  selectedMaterialIDs.value = next
  selectionAnchor.value = materialID
  shiftSelection = false
}

function recordSelectionModifiers(event: MouseEvent) {
  shiftSelection = event.shiftKey
}

function selectCurrentDirectory() {
	if (allMaterialsSelected.value) {
		selectedMaterialIDs.value = new Set()
		selectionAnchor.value = ''
		return
	}
	selectedMaterialIDs.value = new Set(listing.value.materials.map(item => item.id))
	selectionAnchor.value = listing.value.materials[0]?.id ?? ''
}

function moveToFolder(materialIDs: string[]) {
  if (materialIDs.length === 0) return
  moveTargetFolderID.value = ''
  return showDialog({ kind: 'move', materialIDs })
}

function toggleSortOrder() {
  const direction = sortOrder.value === 'asc' ? 'desc' : 'asc'
  return run('正在保存排序…', async () => {
    await services().MaterialService.SetMaterialSortOrder(direction)
    sortOrder.value = direction
    await loadFolder()
  })
}

async function showDialog(next: DialogRequest) {
  if (pending.value || dialog.value?.open) return
  request.value = next
  dialogError.value = ''
  await nextTick()
  if (mounted) dialog.value?.showModal()
}

function closeDialog() {
  if (!pending.value) dialog.value?.close()
}

function editFolder(folder?: MaterialFolder) {
  folderName.value = folder?.name ?? ''
  return showDialog({ kind: 'folder', folder })
}

async function confirmDialog() {
  const current = request.value
  if (!current) return
  if (current.kind === 'folder') {
    const name = folderName.value.trim()
    if (!name) { dialogError.value = '请输入文件夹名称。'; return }
    await run('正在保存文件夹…', async () => {
      const api = services().MaterialService
      if (current.folder) await api.RenameFolder(current.folder.id, name)
      else await api.CreateFolderInFolder(name, folderID.value)
      dialog.value?.close()
      await loadFolder(folderID.value)
      message.value = current.folder ? '文件夹名称已更新。' : '文件夹已创建。'
    }, dialogError)
  } else if (current.kind === 'move') {
    await run('正在移动素材…', async () => {
      const count = current.materialIDs.length
      const destination = moveTargetFolderID.value ? folderByID.value.get(moveTargetFolderID.value)?.name : '根目录（未分类）'
      await services().MaterialService.MoveMaterials(current.materialIDs, moveTargetFolderID.value)
      dialog.value?.close()
      selectionMode.value = false
      await loadFolder()
      message.value = `已移动 ${count} 个素材至「${destination ?? '目标文件夹'}」。`
    }, dialogError)
  } else {
    await run('正在处理…', current.perform, dialogError)
  }
}

function moveToTrash(kind: 'folder' | 'material', item: Material | MaterialFolder) {
  return showDialog({
    kind: 'confirm', title: '移入回收站？', label: '移入回收站',
    description: kind === 'folder' ? `「${item.name}」及其中的素材将移入回收站。` : `「${item.name}」将移入回收站。`,
    perform: async () => {
      const api = services().MaterialService
      if (kind === 'folder') await api.SoftDeleteFolder(item.id)
      else await api.SoftDeleteMaterial(item.id)
      await loadFolder()
      dialog.value?.close()
      message.value = '已移入回收站。'
    },
  })
}

function clearLibrary() {
  return showDialog({
    kind: 'confirm', title: '清空素材库？', label: '全部移入回收站',
    description: '确定要将所有素材和文件夹移入回收站吗？你可以在回收站恢复它们。',
    perform: async () => {
      await services().MaterialService.SoftDeleteAllMaterials()
      await loadFolder('')
      dialog.value?.close()
      message.value = '所有素材和文件夹已移入回收站。'
    },
  })
}

function restore(kind: 'folder' | 'material', id: string) {
  return run('正在恢复…', async () => {
    const api = services().MaterialService
    if (kind === 'folder') await api.RestoreFolder(id)
    else await api.RestoreMaterial(id)
    await loadTrash()
    message.value = '已恢复到素材库。'
  })
}

const permanentWarning = '彻底删除后将清理软件托管的本地音视频文件，且无法恢复。使用这些素材的历史练习可能无法回听原声。'

function permanentlyDelete(kind: 'folder' | 'material', item: Material | MaterialFolder) {
  const target = kind === 'folder' ? `「${item.name}」及其中的素材` : `「${item.name}」`
  return showDialog({
    kind: 'confirm', title: '彻底删除？', label: '彻底删除', description: `${target}将被彻底删除。${permanentWarning}`,
    perform: async () => {
      const api = services().MaterialService
      if (kind === 'folder') await api.PermanentDeleteFolder(item.id)
      else await api.PermanentDeleteMaterial(item.id)
      await loadTrash()
      dialog.value?.close()
      message.value = '已彻底删除。'
    },
  })
}

function emptyTrash() {
  return showDialog({
    kind: 'confirm', title: '清空回收站？', label: '清空回收站', description: permanentWarning,
    perform: async () => {
      await services().MaterialService.EmptyTrash()
      await loadTrash()
      dialog.value?.close()
      message.value = '回收站已清空。'
    },
  })
}

onMounted(() => {
  window.addEventListener('resize', resizeGrid)
  offTrashCleaned = window.runtime?.EventsOn?.('materials:trash-cleaned', () => {
    cleanupRefreshQueued = true
    void refreshAfterCleanup()
  })
  clockTimer = window.setInterval(() => {
    if (inTrash.value) now.value = Date.now()
  }, 60_000)
  void run('正在读取素材…', async () => {
    sortOrder.value = await services().MaterialService.MaterialSortOrder()
    await loadFolder('')
  })
})
onBeforeUnmount(() => {
  window.removeEventListener('resize', resizeGrid)
  mounted = false
  offTrashCleaned?.()
  window.clearInterval(clockTimer)
})
</script>

<template>
  <div ref="pageRoot" class="page-wrap">
    <header class="mb-5 flex flex-wrap items-center justify-between gap-3">
      <h1 class="page-title">{{ inTrash ? '回收站' : '素材库' }}</h1>
      <button v-if="inTrash" type="button" class="btn-danger" :disabled="!!pending || !trashItems.length" @click="emptyTrash">
        <Trash2 :size="16" />清空回收站
      </button>
      <button v-else type="button" class="btn" :disabled="!!pending" @click="openTrash">
        <Trash2 :size="16" />回收站<span class="pill number px-2 py-0.5">{{ listing.trashCount }}</span>
      </button>
    </header>

    <div class="divider sticky top-0 z-10 mb-5 flex flex-wrap items-center justify-between gap-x-4 gap-y-3 border-b bg-[rgb(var(--bg))] pb-4">
      <nav aria-label="素材库路径" class="flex min-w-0 items-center gap-1.5 text-sm">
        <button type="button" class="btn-ghost drop-destination min-w-fit px-2.5" :class="{ 'drop-active': dropTarget === '' }"
          :disabled="!!pending" :aria-current="!inTrash && !listing.folder ? 'page' : undefined" @click="openFolder('')"
          @dragenter="dragOver($event, '')" @dragover="dragOver($event, '')" @dragleave="dragLeave($event, '')" @drop="dropMaterial($event, '')">全部素材</button>
        <template v-for="(folder, index) in folderPath" :key="folder.id">
          <ChevronRight :size="14" class="quiet shrink-0" />
          <button type="button" class="btn-ghost min-w-0 truncate px-1" :aria-current="index === folderPath.length - 1 ? 'page' : undefined" :title="folder.name" @click="openFolder(folder.id)">{{ folder.name }}</button>
        </template>
        <template v-if="inTrash">
          <ChevronRight :size="14" class="quiet shrink-0" />
          <span class="truncate px-1 font-semibold" aria-current="page">回收站</span>
        </template>
      </nav>
      <div v-if="!inTrash" class="flex flex-wrap items-center gap-2">
        <button type="button" class="btn" :disabled="!!pending" :aria-pressed="selectionMode" @click="setSelectionMode(!selectionMode)">
          {{ selectionMode ? '退出多选' : '多选素材' }}
        </button>
        <button type="button" class="btn" :disabled="!!pending" :title="sortOrder === 'asc' ? '当前按名称升序排列，点击切换为降序' : '当前按名称降序排列，点击切换为升序'" @click="toggleSortOrder">
          <ArrowDownAZ v-if="sortOrder === 'asc'" :size="16" />
          <ArrowUpAZ v-else :size="16" />
          {{ sortOrder === 'asc' ? '名称 A→Z' : '名称 Z→A' }}
        </button>
        <button v-if="selectionMode" type="button" class="btn" :disabled="!!pending || !listing.materials.length" @click="selectCurrentDirectory">
          {{ allMaterialsSelected ? '取消全选当前目录' : '全选当前目录' }}
        </button>
        <button type="button" class="btn-primary dropzone" :disabled="!!pending" title="导入素材或拖入本地音视频" @click="pickFiles">
          <Upload :size="16" />导入素材
        </button>
        <button type="button" class="btn" :disabled="!!pending" @click="editFolder()"><FolderPlus :size="16" />新建文件夹</button>
        <button type="button" class="btn" :disabled="!!pending" @click="openLibraryLocation"><FolderOpen :size="16" aria-hidden="true" />打开素材库位置</button>
        <button type="button" class="btn-danger" :disabled="!!pending || (!listing.folder && !listing.folders.length && !listing.materials.length)" @click="clearLibrary">
          <Trash2 :size="16" />清空素材库
        </button>
      </div>
    </div>

    <div v-if="selectionMode && selectedMaterialIDs.size" class="surface sticky bottom-4 z-20 mb-4 flex flex-wrap items-center gap-3 p-3 shadow-lg">
      <span class="font-medium">已选 {{ selectedMaterialIDs.size }} 个素材</span>
      <button type="button" class="btn-primary" :disabled="!!pending" @click="moveToFolder([...selectedMaterialIDs])"><FolderInput :size="16" />移动到文件夹</button>
      <button type="button" class="btn-ghost ml-auto" :disabled="!!pending" aria-label="清除已选素材" @click="selectedMaterialIDs = new Set(); selectionAnchor = ''"><X :size="16" />清除选择</button>
    </div>

    <p v-if="inTrash" class="notice-info mb-4"><Clock3 :size="17" class="mt-0.5 shrink-0" />回收站中的文件最多保留 {{ trashRetentionDays }} 天，到期后将自动彻底删除。</p>
    <RuntimeErrorNotice v-if="error" :message="error" class="mb-4" />
    <p v-if="pending || message" class="mb-4 flex min-h-6 items-center gap-2 text-sm" role="status">
      <LoaderCircle v-if="pending" :size="16" class="accent animate-spin" />
      <CircleCheck v-else :size="16" class="text-[rgb(var(--positive))]" />
      {{ pending || message }}
    </p>

    <template v-if="inTrash">
      <div v-if="!trashItems.length" class="surface flex min-h-40 flex-col items-center justify-center gap-3 px-5 py-6 text-center">
        <Trash2 :size="24" class="quiet" :stroke-width="1.55" />
        <p class="font-medium">回收站为空</p>
      </div>
      <div v-else class="surface overflow-x-auto">
        <table class="w-full min-w-[740px] table-fixed text-left [overflow-anchor:none]" aria-label="回收站项目" :aria-rowcount="trashItems.length + 1">
          <thead class="divider border-b bg-[rgb(var(--subtle))]">
            <tr>
              <th scope="col" class="px-4 py-3 font-medium">名称</th>
              <th scope="col" class="w-20 px-2 py-3 font-medium">类型</th>
              <th scope="col" class="w-36 px-2 py-3 font-medium">删除时间</th>
              <th scope="col" class="w-24 px-2 py-3 font-medium">自动清除</th>
              <th scope="col" class="w-24 px-2 py-3 font-medium">占用大小</th>
              <th scope="col" class="w-48 px-4 py-3 text-right font-medium">操作</th>
            </tr>
          </thead>
          <tbody ref="trashRoot">
            <template v-for="row in visibleTrash" :key="row.key">
              <tr v-if="row.kind === 'space'" aria-hidden="true"><td colspan="6" :style="{ height: `${row.height}px` }"></td></tr>
              <tr v-else class="divider border-b" :data-virtual-row="row.key" :aria-rowindex="row.index + 2">
                <th scope="row" class="px-4 py-3 font-medium">
                  <span class="flex min-w-0 items-center gap-2.5"><Folder v-if="row.value.kind === 'folder'" :size="17" class="accent shrink-0" /><Film v-else-if="row.value.item.mediaType === 'video'" :size="17" class="quiet shrink-0" /><AudioLines v-else :size="17" class="quiet shrink-0" /><span class="truncate" :title="row.value.item.name">{{ row.value.item.name }}</span></span>
                </th>
                <td class="muted px-2 py-3 text-xs">{{ row.value.kind === 'folder' ? '文件夹' : row.value.item.mediaType === 'video' ? '视频' : '音频' }}</td>
                <td class="muted px-2 py-3 text-xs"><time v-if="row.value.deletedAt !== null" :datetime="row.value.item.deletedAt ?? undefined">{{ dates.format(row.value.deletedAt) }}</time><span v-else>—</span></td>
                <td class="muted whitespace-nowrap px-2 py-3 text-xs">{{ daysRemaining(row.value.deletedAt) }}</td>
                <td class="muted number whitespace-nowrap px-2 py-3 text-xs">{{ formatBytes(row.value.item.sizeBytes) }}</td>
                <td class="whitespace-nowrap px-4 py-3">
                  <div class="flex justify-end gap-1">
                    <button type="button" class="btn-ghost px-2.5" :disabled="!!pending" :aria-label="`恢复 ${row.value.item.name}`" @click="restore(row.value.kind, row.value.item.id)"><RotateCcw :size="14" />恢复</button>
                    <button type="button" class="btn-danger px-2.5" :disabled="!!pending" :aria-label="`彻底删除 ${row.value.item.name}`" @click="permanentlyDelete(row.value.kind, row.value.item)">彻底删除</button>
                  </div>
                </td>
              </tr>
            </template>
          </tbody>
        </table>
      </div>
    </template>

    <template v-else>
      <div v-if="!listing.folders.length && !listing.materials.length && !pending" class="surface dropzone empty-drop flex min-h-48 flex-col items-center justify-center gap-2.5 px-5 py-6 text-center">
        <Archive v-if="!listing.folder" :size="25" class="quiet" :stroke-width="1.55" />
        <Folder v-else :size="25" class="quiet" :stroke-width="1.55" />
        <p class="font-medium">{{ listing.folder ? '文件夹为空' : '暂无素材' }}</p>
        <p class="quiet text-xs">将本地音视频拖到这里，或选择「导入素材」。</p>
      </div>
      <ul v-else ref="gridRoot" class="relative [overflow-anchor:none]" aria-label="素材和文件夹" :style="{ height: `${gridHeight}px` }">
        <template v-for="{ card, row, index, style } in visibleCards" :key="`${card.kind}-${card.item.id}`">
          <li v-if="card.kind === 'folder'" class="surface drop-destination absolute flex min-w-0 flex-col p-3"
            :style="style" :data-virtual-row="row" :aria-setsize="cards.length" :aria-posinset="index + 1"
            :class="{ 'drop-active': dropTarget === card.item.id }" @dragenter="dragOver($event, card.item.id)" @dragover="dragOver($event, card.item.id)"
            @dragleave="dragLeave($event, card.item.id)" @drop="dropMaterial($event, card.item.id)">
            <button type="button" class="folder-open flex w-full min-w-0 items-center gap-3 rounded-xl px-2 py-2 text-left" :disabled="!!pending"
              :aria-label="`打开文件夹 ${card.item.name}`" @click="openFolder(card.item.id)">
              <span class="accent flex h-11 w-11 shrink-0 items-center justify-center rounded-xl bg-indigo-500/10"><Folder :size="22" /></span>
              <span class="min-w-0 flex-1">
                <span class="block truncate font-semibold" :title="card.item.name">{{ card.item.name }}</span>
                <span class="quiet mt-1 block text-xs">{{ card.item.materialCount }} 个素材<span class="px-1.5">·</span><span class="number">{{ formatBytes(card.item.sizeBytes) }}</span></span>
              </span>
              <ChevronRight :size="16" class="quiet shrink-0" />
            </button>
            <div class="mt-2 flex items-center justify-end gap-1">
              <button type="button" class="icon-btn" :disabled="!!pending" :aria-label="`重命名 ${card.item.name}`" title="重命名文件夹" @click="editFolder(card.item)"><Pencil :size="16" /></button>
              <button type="button" class="icon-btn hover:text-rose-500" :disabled="!!pending" :aria-label="`将文件夹 ${card.item.name} 移入回收站`" title="将文件夹移入回收站" @click="moveToTrash('folder', card.item)"><Trash2 :size="16" /></button>
            </div>
          </li>
          <li v-else class="surface absolute flex min-w-0 flex-col p-3"
            :style="style" :data-virtual-row="row" :aria-setsize="cards.length" :aria-posinset="index + 1"
            :class="{ 'cursor-grab': !pending, 'opacity-50': dragging?.id === card.item.id }"
            :draggable="!pending" @dragstart="beginDrag($event, card.item)" @dragend="clearDrag">
            <div class="flex min-w-0 items-center gap-3 px-2 py-2">
              <input v-if="selectionMode" type="checkbox" class="h-4 w-4 shrink-0 accent-indigo-600" :checked="selectedMaterialIDs.has(card.item.id)"
                :aria-label="`选择素材 ${card.item.name}`" @click.stop="recordSelectionModifiers($event)" @change.stop="updateMaterialSelection(card.item.id, $event)" />
              <span class="muted flex h-11 w-11 shrink-0 items-center justify-center rounded-xl bg-[rgb(var(--subtle))]"><Film v-if="card.item.mediaType === 'video'" :size="21" /><AudioLines v-else :size="21" /></span>
              <div class="min-w-0 flex-1">
                <h2 class="truncate font-semibold" :title="card.item.name">{{ card.item.name }}</h2>
                <p class="quiet mt-1 flex flex-wrap items-center gap-x-2 text-xs"><span>{{ card.item.mediaType === 'video' ? '视频' : '音频' }}</span><span class="number">{{ clock(card.item.durationMs) }}</span><span class="number">{{ formatBytes(card.item.sizeBytes) }}</span></p>
              </div>
            </div>
            <div class="mt-2 flex items-center justify-between gap-2">
              <button type="button" class="btn" :disabled="!!pending" @click="practice(card.item)"><Play :size="15" />开始练习</button>
              <div class="flex items-center gap-1">
                <button type="button" class="icon-btn" :disabled="!!pending" :aria-label="`移动素材 ${card.item.name} 到文件夹`" title="移动到文件夹" @click="moveToFolder([card.item.id])"><FolderInput :size="16" /></button>
                <button type="button" class="icon-btn hover:text-rose-500" :disabled="!!pending" :aria-label="`将素材 ${card.item.name} 移入回收站`" title="将素材移入回收站" @click="moveToTrash('material', card.item)"><Trash2 :size="16" /></button>
              </div>
            </div>
          </li>
        </template>
      </ul>
    </template>

    <dialog ref="dialog" aria-labelledby="material-dialog-title" :aria-describedby="request?.kind === 'confirm' ? 'material-dialog-description' : undefined"
      class="surface m-auto w-[min(460px,calc(100vw-32px))] p-6 text-[rgb(var(--text))] backdrop:bg-black/60" @cancel.prevent="closeDialog">
      <form v-if="request" @submit.prevent="confirmDialog">
        <h2 id="material-dialog-title" class="text-lg font-semibold">{{ request.kind === 'confirm' || request.kind === 'move' ? request.kind === 'confirm' ? request.title : '移动素材到文件夹' : request.folder ? '重命名文件夹' : '新建文件夹' }}</h2>
        <label v-if="request.kind === 'folder'" class="form-label mt-4">
          文件夹名称<input v-model="folderName" class="field" type="text" autocomplete="off" autofocus :disabled="!!pending" required />
        </label>
        <div v-else-if="request.kind === 'move'" class="mt-4">
          <p class="muted mb-1 text-sm">当前位置：{{ currentFolderLabel }}</p>
          <p class="muted mb-3 text-sm">选择目标目录。文件只会调整素材库归属。</p>
          <div role="tree" aria-label="目标文件夹" class="surface max-h-64 overflow-y-auto p-2">
            <button type="button" role="treeitem" aria-level="1" class="flex w-full items-center gap-2 rounded-lg px-3 py-2 text-left text-sm"
              :aria-selected="moveTargetFolderID === ''" :class="moveTargetFolderID === '' ? 'bg-indigo-500/10 accent' : 'hover:bg-[rgb(var(--raised))]'" @click="moveTargetFolderID = ''">
              <Folder :size="16" />根目录（未分类）<Check v-if="moveTargetFolderID === ''" :size="15" class="ml-auto" />
            </button>
            <button v-for="{ folder, depth } in moveFolderOptions" :key="folder.id" type="button" role="treeitem" :aria-level="depth + 1"
              class="flex w-full items-center gap-2 rounded-lg py-2 pr-3 text-left text-sm" :style="{ paddingLeft: `${12 + depth * 18}px` }"
              :aria-selected="moveTargetFolderID === folder.id" :class="moveTargetFolderID === folder.id ? 'bg-indigo-500/10 accent' : 'hover:bg-[rgb(var(--raised))]'" @click="moveTargetFolderID = folder.id">
              <Folder :size="16" />{{ folder.name }}<Check v-if="moveTargetFolderID === folder.id" :size="15" class="ml-auto" />
            </button>
          </div>
        </div>
        <p v-else id="material-dialog-description" class="muted mt-3 break-words leading-relaxed">{{ request.description }}</p>
        <RuntimeErrorNotice v-if="dialogError" :message="dialogError" class="mt-4" />
        <div class="mt-6 flex justify-end gap-2">
          <button type="button" class="btn" :autofocus="request.kind === 'confirm'" :disabled="!!pending" @click="closeDialog">取消</button>
          <button type="submit" :class="request.kind === 'confirm' ? 'btn-danger' : 'btn-primary'" :disabled="!!pending">
            {{ pending ? '处理中…' : request.kind === 'confirm' ? request.label : request.kind === 'move' ? '移动' : '保存' }}
          </button>
        </div>
      </form>
    </dialog>
  </div>
</template>

<style scoped>
.folder-open:not(:disabled):hover { background: rgb(var(--raised)); }
.drop-destination { transition: border-color 150ms, box-shadow 150ms; }
.drop-active {
  border-color: rgb(var(--accent));
  box-shadow: inset 0 0 0 1px rgb(var(--accent)), 0 0 0 3px rgb(var(--accent) / .16);
  background: rgb(var(--accent) / .09);
}
.empty-drop.wails-drop-target-active { background: rgb(var(--accent) / .09); }
</style>
