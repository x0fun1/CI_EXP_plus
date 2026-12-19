<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, shallowRef, watch } from 'vue'
import { Archive, Ellipsis, LayoutGrid, List, Search, ArrowDownAZ, ArrowUpAZ, AudioLines, Check, ChevronRight, CircleCheck, Clock3, Columns2, Film, Folder, FolderInput, FolderOpen, FolderPlus, LibraryBig, LoaderCircle, Pencil, Play, RotateCcw, Trash2, Upload, X } from 'lucide-vue-next'
import { clock, errorText, formatBytes, services, type Material, type MaterialFolder, type MaterialListing, type MaterialTrash, type PracticeMode, type Session } from '../api'
import { allowsMaterialDrop, materialDragType, trashDaysRemaining, trashRetentionDays } from '../material_rules'
import { useVirtualRows } from '../virtual_rows'
import RuntimeErrorNotice from '../components/RuntimeErrorNotice.vue'

const props = defineProps<{ practiceMode: PracticeMode; initialFolder?: string }>()
const emit = defineEmits<{ practice: [session: Session]; compare: [material: Material] }>()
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
const rootFolderButton = ref<HTMLButtonElement>()
const selectionButton = ref<HTMLButtonElement>()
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
let dialogReturnFocus: HTMLElement | null = null
let dialogFocusRestorePending = false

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
const query = ref('')
const search = ref<HTMLInputElement>()
const listView = ref(localStorage.getItem('library-view') === 'list')
const compactRows = ref(false)
const undoID = ref('')
const matches = (item: { name: string }) => item.name.toLocaleLowerCase().includes(query.value.toLocaleLowerCase().trim())
const materials = computed(() => listing.value.materials.filter(matches))
const folders = computed(() => listing.value.folders.filter(matches))
watch(query, () => {
  selectedMaterialIDs.value = new Set()
  selectionAnchor.value = ''
})
const allMaterialsSelected = computed(() => materials.value.length > 0 && materials.value.every(item => selectedMaterialIDs.value.has(item.id)))
const trashItems = computed(() => [
  ...trash.value.folders.map(item => ({ kind: 'folder' as const, item })),
  ...trash.value.materials.map(item => ({ kind: 'material' as const, item })),
].map(row => {
  const timestamp = Date.parse(row.item.deletedAt ?? '')
  return { ...row, deletedAt: Number.isFinite(timestamp) ? timestamp : null }
}).sort((a, b) => (b.deletedAt ?? -Infinity) - (a.deletedAt ?? -Infinity)))
const dates = new Intl.DateTimeFormat('zh-CN', { dateStyle: 'medium', timeStyle: 'short' })

const pageRoot = ref<HTMLElement>()
const toolbarRoot = ref<HTMLElement>()
const gridRoot = ref<HTMLElement>()
const trashRoot = ref<HTMLTableSectionElement>()
watch(toolbarRoot, (element, _previous, cleanup) => {
  const scroller = element?.closest('main')
  if (!element || !(scroller instanceof HTMLElement)) return
  const property = 'scroll-padding-top'
  const previousValue = scroller.style.getPropertyValue(property)
  const previousPriority = scroller.style.getPropertyPriority(property)
  const breadcrumbs = element.querySelector<HTMLElement>('.library-breadcrumbs')
  let appliedValue = ''
  let focusFrame = 0
  const updateScrollPadding = () => {
    element.style.setProperty('--library-toolbar-max-height', `${Math.max(64, Math.floor(scroller.clientHeight * .4))}px`)
    const internalInset = breadcrumbs && getComputedStyle(element).flexDirection === 'column' ? Math.ceil(breadcrumbs.getBoundingClientRect().height) + 12 : 0
    element.style.scrollPaddingTop = `${internalInset}px`
    appliedValue = `${Math.ceil(element.getBoundingClientRect().height) + 12}px`
    scroller.style.setProperty(property, appliedValue)
  }
  const keepFocusVisible = (event: FocusEvent) => {
    const target = event.target
    if (!(target instanceof HTMLElement) || target === scroller || target.closest('dialog, .library-selection')) return
    cancelAnimationFrame(focusFrame)
    focusFrame = requestAnimationFrame(() => {
      if (!target.isConnected || document.activeElement !== target) return
      const targetRect = target.getBoundingClientRect()
      if (element.contains(target)) {
        if (breadcrumbs?.contains(target)) return
        const barRect = element.getBoundingClientRect()
        const breadcrumbRect = breadcrumbs?.getBoundingClientRect()
        const overlapsPath = breadcrumbRect && targetRect.left < breadcrumbRect.right && targetRect.right > breadcrumbRect.left
        const visibleTop = overlapsPath ? breadcrumbRect.bottom + 8 : barRect.top + 4
        if (targetRect.top < visibleTop) element.scrollTop -= visibleTop - targetRect.top
        else if (targetRect.bottom > barRect.bottom - 4) element.scrollTop += targetRect.bottom - barRect.bottom + 4
        return
      }
      const coveredTop = Math.max(scroller.getBoundingClientRect().top, element.getBoundingClientRect().bottom) + 12
      if (targetRect.top < coveredTop) scroller.scrollTop -= coveredTop - targetRect.top
    })
  }
  const observer = new ResizeObserver(updateScrollPadding)
  observer.observe(element)
  observer.observe(scroller)
  if (breadcrumbs) observer.observe(breadcrumbs)
  updateScrollPadding()
  scroller.addEventListener('focusin', keepFocusVisible)
  cleanup(() => {
    observer.disconnect()
    cancelAnimationFrame(focusFrame)
    scroller.removeEventListener('focusin', keepFocusVisible)
    if (scroller.style.getPropertyValue(property) !== appliedValue) return
    if (previousValue) scroller.style.setProperty(property, previousValue, previousPriority)
    else scroller.style.removeProperty(property)
  })
}, { flush: 'post' })
const cardHeight = ref(168)
const cardGap = 12
const columns = ref(1)
const resizeGrid = () => {
  const width = gridRoot.value?.clientWidth ?? 0
  const scale = (parseFloat(getComputedStyle(document.documentElement).fontSize) || 16) / 16
  compactRows.value = listView.value && width >= 610 * scale
  cardHeight.value = Math.ceil((compactRows.value ? 88 : width < 320 * scale ? 220 : 176) * scale)
  if (compactRows.value) { columns.value = 1; return }
  columns.value = Math.max(1, Math.min(3, Math.floor((width + cardGap) / (320 * scale + cardGap))))
}
watch(listView, value => {
  localStorage.setItem('library-view', value ? 'list' : 'grid')
  resizeGrid()
})
watch(gridRoot, (element, _previous, cleanup) => {
  if (!element) return
  const observer = new ResizeObserver(resizeGrid)
  observer.observe(element)
  if (pageRoot.value) observer.observe(pageRoot.value)
  resizeGrid()
  cleanup(() => observer.disconnect())
}, { flush: 'post' })
const cards = computed(() => [
  ...folders.value.map(item => ({ kind: 'folder' as const, item })),
  ...materials.value.map(item => ({ kind: 'material' as const, item })),
])
type Card = typeof cards.value[number]
const actions = ref<HTMLDialogElement>()
const contextCard = shallowRef<Card>()
function showActions(event: MouseEvent, card?: Card) {
  if (pending.value || !actions.value) return
  contextCard.value = card
  const menu = actions.value
  const rect = (event.currentTarget as HTMLElement).getBoundingClientRect()
  const x = card && event.clientX ? event.clientX : rect.right - 192
  const y = card && event.clientY ? event.clientY : rect.bottom
  void nextTick(() => {
    if (!mounted) return
    menu.showModal()
    menu.style.left = Math.max(8, Math.min(x, innerWidth - menu.offsetWidth - 8)) + 'px'
    menu.style.top = Math.max(8, Math.min(y, innerHeight - menu.offsetHeight - 8)) + 'px'
  })
}
function closeActions(event: MouseEvent) {
  if ((event.target as Element).closest('button') || event.target === actions.value) actions.value?.close()
}
function findInFolder(event: KeyboardEvent) {
  if (!inTrash.value && !dialog.value?.open && !actions.value?.open &&
      (event.ctrlKey || event.metaKey) && event.key.toLowerCase() === 'f') {
    event.preventDefault()
    search.value?.focus()
    search.value?.select()
  }
}
function activityLabel(id: string) {
  const record = listing.value.activity?.[id]
  if (!record) return '尚未练习'
  const date = Date.parse(record.last)
  return record.count + ' 次练习' + (Number.isFinite(date) ? ' · 最近 ' + dates.format(date) : '')
}
const gridKeys = computed(() => Array.from({ length: Math.ceil(cards.value.length / columns.value) }, (_, i) => String(i)))
const { rows: cardRows, total: gridHeight } = useVirtualRows(gridRoot, () => gridKeys.value, {
  get size() { return cardHeight.value }, gap: cardGap,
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
  if (dialogFocusRestorePending) void nextTick().then(restoreDialogFocus)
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
  undoID.value = ''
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
    query.value = ''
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
    const session = await services().SessionService.CreateSessionFromMaterialInMode(material.id, props.practiceMode)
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
  const returnFocus = !enabled && document.activeElement instanceof HTMLElement && !!document.activeElement.closest('.library-selection')
  selectionMode.value = enabled
  selectedMaterialIDs.value = new Set()
  selectionAnchor.value = ''
  if (returnFocus) void nextTick(() => selectionButton.value?.focus({ preventScroll: true }))
}

function updateMaterialSelection(materialID: string, event: Event) {
  const input = event.currentTarget as HTMLInputElement
  const next = new Set(selectedMaterialIDs.value)
  if (input.checked && shiftSelection && selectionAnchor.value) {
    const first = materials.value.findIndex(item => item.id === selectionAnchor.value)
    const last = materials.value.findIndex(item => item.id === materialID)
    if (first >= 0 && last >= 0) {
      for (let index = Math.min(first, last); index <= Math.max(first, last); index++) next.add(materials.value[index].id)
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
	selectedMaterialIDs.value = new Set(materials.value.map(item => item.id))
	selectionAnchor.value = materials.value[0]?.id ?? ''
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
  dialogReturnFocus = document.activeElement instanceof HTMLElement ? document.activeElement : null
  dialogFocusRestorePending = false
  request.value = next
  dialogError.value = ''
  await nextTick()
  if (mounted) dialog.value?.showModal()
}

function closeDialog() {
  if (!pending.value) dialog.value?.close()
}

function restoreDialogFocus() {
  if (!mounted || pending.value || !dialogFocusRestorePending) return
  dialogFocusRestorePending = false
  const previous = dialogReturnFocus
  dialogReturnFocus = null
  if (previous?.isConnected && !previous.matches(':disabled')) previous.focus({ preventScroll: true })
  else rootFolderButton.value?.focus({ preventScroll: true })
}

function dialogClosed() {
  dialogFocusRestorePending = true
  request.value = undefined
  dialogError.value = ''
  void nextTick().then(restoreDialogFocus)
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
      try {
        await loadFolder()
        message.value = `已移动 ${count} 个素材至「${destination ?? '目标文件夹'}」。`
      } catch (cause) {
        error.value = `素材已移动，但无法刷新当前目录：${errorText(cause)}。请重新打开当前目录。`
      }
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
      if (kind === 'material') undoID.value = item.id
      message.value = '已移入回收站。'
    },
  })
}

function undoTrash() {
  const id = undoID.value
  if (id) void run('正在恢复…', async () => {
    await services().MaterialService.RestoreMaterial(id)
    await loadFolder()
    message.value = '素材已恢复。'
  })
}

function moveSelectionToTrash() {
  const selected = listing.value.materials.filter(item => selectedMaterialIDs.value.has(item.id))
  if (!selected.length) return
  return showDialog({
    kind: 'confirm', title: `将 ${selected.length} 个素材移入回收站？`, label: '移入回收站',
    description: '这些素材会保留 7 天，期间可以从回收站恢复。',
    perform: async () => {
      const failures: string[] = []
      const failedIDs = new Set<string>()
      let completed = 0
      for (const material of selected) {
        try {
          await services().MaterialService.SoftDeleteMaterial(material.id)
          completed++
        } catch (cause) {
          failedIDs.add(material.id)
          failures.push(`「${material.name}」：${errorText(cause)}`)
        }
      }
      dialog.value?.close()
      try { await loadFolder() }
      catch (cause) { failures.push(`刷新素材库失败：${errorText(cause)}。请重新打开当前目录。`) }
      selectedMaterialIDs.value = failedIDs
      selectionAnchor.value = ''
      if (completed) message.value = `已将 ${completed} 个素材移入回收站。`
      if (failures.length) error.value = failures.join('\n')
    },
  })
}

function clearLibrary() {
  return showDialog({
    kind: 'confirm', title: '将素材库内容移入回收站？', label: '移入回收站',
    description: '所有素材和文件夹会移入回收站，7 天内可以恢复。',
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
    kind: 'confirm', title: '清空回收站？', label: '彻底删除全部', description: permanentWarning,
    perform: async () => {
      await services().MaterialService.EmptyTrash()
      await loadTrash()
      dialog.value?.close()
      message.value = '回收站已清空。'
    },
  })
}

onMounted(() => {
  window.addEventListener('keydown', findInFolder)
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
    await loadFolder(props.initialFolder ?? '')
  })
})
onBeforeUnmount(() => {
  window.removeEventListener('keydown', findInFolder)
  window.removeEventListener('resize', resizeGrid)
  mounted = false
  offTrashCleaned?.()
  window.clearInterval(clockTimer)
})
</script>

<template>
  <div ref="pageRoot" class="page-wrap library-page" :class="{ 'has-selection': !inTrash && selectedMaterialIDs.size > 0 }">
    <header class="page-toolbar mb-1">
      <h1 class="page-title">{{ inTrash ? '回收站' : '素材库' }}</h1>
      <div v-if="!inTrash" class="toolbar-actions">
        <label class="relative min-w-0">
          <Search :size="15" class="quiet absolute left-3 top-3" />
          <input ref="search" v-model="query" class="field h-10 w-52 max-w-full pl-9" type="search" aria-label="搜索当前目录" placeholder="搜索当前目录" aria-keyshortcuts="Control+f Meta+f">
        </label>
        <div class="flex rounded-lg border divider bg-surface" role="group" aria-label="素材视图">
          <button type="button" class="icon-btn" title="网格视图" aria-label="网格视图" :aria-pressed="!listView" @click="listView = false"><LayoutGrid :size="16"/></button>
          <button type="button" class="icon-btn" title="列表视图" aria-label="列表视图" :aria-pressed="listView" @click="listView = true"><List :size="17"/></button>
        </div>
        <button type="button" class="icon-btn" title="更多操作" aria-label="素材库更多操作" :disabled="!!pending" @click="showActions($event)"><Ellipsis :size="19"/></button>
      </div>
    </header>

    <div ref="toolbarRoot" class="library-toolbar mb-4">
      <nav aria-label="素材库路径" class="library-breadcrumbs">
        <button ref="rootFolderButton" type="button" class="btn-ghost drop-destination min-w-fit px-2.5" :class="{ 'drop-active': dropTarget === '' }"
          :disabled="!!pending" :aria-current="!inTrash && !listing.folder ? 'page' : undefined" @click="openFolder('')"
          title="返回全部素材；也可将素材拖到这里移至根目录" @dragenter="dragOver($event, '')" @dragover="dragOver($event, '')" @dragleave="dragLeave($event, '')" @drop="dropMaterial($event, '')"><LibraryBig :size="16" aria-hidden="true" />全部素材</button>
        <template v-for="(folder, index) in inTrash ? [] : folderPath" :key="folder.id">
          <ChevronRight :size="14" class="quiet shrink-0" aria-hidden="true" />
          <button type="button" class="btn-ghost min-w-0 truncate px-1" :disabled="!!pending" :aria-current="index === folderPath.length - 1 ? 'page' : undefined" :title="folder.name" @click="openFolder(folder.id)">{{ folder.name }}</button>
        </template>
        <template v-if="inTrash">
          <ChevronRight :size="14" class="quiet shrink-0" aria-hidden="true" />
          <span class="truncate px-1 font-semibold" aria-current="page">回收站</span>
        </template>
      </nav>
      <div v-if="!inTrash" class="library-actions" role="group" aria-label="素材库操作">

        <button type="button" class="btn" :disabled="!!pending" @click="editFolder()"><FolderPlus :size="16" />新建文件夹</button>
        <button type="button" class="btn-primary dropzone" :disabled="!!pending" title="导入素材或拖入本地音视频" @click="pickFiles">
          <Upload :size="16" />导入素材
        </button>
        <button type="button" class="btn" :disabled="!!pending" :aria-label="`打开回收站，${listing.trashCount} 项`" @click="openTrash">
          <Trash2 :size="16" aria-hidden="true" />回收站<span class="library-count number">{{ listing.trashCount }}</span>
        </button>
      </div>
      <button v-else type="button" class="btn-destructive" :disabled="!!pending || !trashItems.length" @click="emptyTrash">
        <Trash2 :size="16" />清空回收站
      </button>
    </div>

    <div v-if="!inTrash" class="library-context mb-5">
      <p class="muted type-caption"><span class="number">{{ folders.length }}</span> 个文件夹<span aria-hidden="true" class="px-2">·</span><span class="number">{{ materials.length }}</span> 个素材</p>
      <div class="flex flex-wrap items-center gap-1.5">
                <button type="button" class="btn-ghost" :disabled="!!pending" :aria-label="sortOrder === 'asc' ? '按名称升序排列，切换为降序' : '按名称降序排列，切换为升序'" :title="sortOrder === 'asc' ? '当前按名称升序排列，点击切换为降序' : '当前按名称降序排列，点击切换为升序'" @click="toggleSortOrder">
          <ArrowDownAZ v-if="sortOrder === 'asc'" :size="16" />
          <ArrowUpAZ v-else :size="16" />
          {{ sortOrder === 'asc' ? '名称 A→Z' : '名称 Z→A' }}
        </button>
        <button ref="selectionButton" type="button" class="btn-ghost" :disabled="!!pending" :aria-pressed="selectionMode" @click="setSelectionMode(!selectionMode)"><Check :size="15" />{{ selectionMode ? '退出多选' : '多选素材' }}</button>
        <button v-if="selectionMode" type="button" class="btn-ghost" :disabled="!!pending || !materials.length" @click="selectCurrentDirectory">{{ allMaterialsSelected ? '取消全选' : query ? '全选搜索结果' : '全选当前目录' }}</button>
      </div>
    </div>

    <Transition name="selection-pill">
      <div v-if="!inTrash && selectedMaterialIDs.size" class="floating-pill library-selection" role="group" aria-label="已选素材操作">
        <span class="library-selected-count" role="status">已选 <span class="number">{{ selectedMaterialIDs.size }}</span> 项</span>
        <span class="library-selection-divider" aria-hidden="true"></span>
        <button type="button" class="btn-ghost" :disabled="!!pending" @click="moveToFolder([...selectedMaterialIDs])"><FolderInput :size="16" />移动到文件夹</button>
        <button type="button" class="btn-ghost library-danger" :disabled="!!pending" @click="moveSelectionToTrash"><Trash2 :size="16" />移入回收站</button>
        <button type="button" class="icon-btn" :disabled="!!pending" aria-label="取消选择" title="取消选择" @click="setSelectionMode(false)"><X :size="17" /></button>
      </div>
    </Transition>

    <p v-if="inTrash" class="muted mb-5 flex items-center gap-2 type-caption"><Clock3 :size="16" class="shrink-0" aria-hidden="true" />回收站中的文件最多保留 <span class="number">{{ trashRetentionDays }}</span> 天，到期后将自动彻底删除。</p>
    <RuntimeErrorNotice v-if="error" :message="error" class="mb-4" />
    <p v-if="pending || message" class="mb-4 flex min-h-6 items-center gap-2 text-sm" role="status">
      <LoaderCircle v-if="pending" :size="16" class="accent animate-spin" />
      <CircleCheck v-else :size="16" class="text-[rgb(var(--positive))]" />
      {{ pending || message }}
      <button v-if="undoID && !pending" class="btn-ghost accent" type="button" @click="undoTrash">撤销</button>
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
                <td class="muted number whitespace-nowrap px-2 py-3 text-xs">{{ daysRemaining(row.value.deletedAt) }}</td>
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
      <div v-if="!cards.length && query" class="surface p-8 text-center">
        <p class="muted mb-3">当前目录没有匹配的文件夹或素材。</p>
        <button class="btn" type="button" @click="query = ''">清除搜索</button>
      </div>
      <div v-else-if="!listing.folders.length && !listing.materials.length && !pending" class="surface dropzone empty-drop flex min-h-48 flex-col items-center justify-center gap-2.5 px-5 py-6 text-center">
        <Archive v-if="!listing.folder" :size="25" class="quiet" :stroke-width="1.55" />
        <Folder v-else :size="25" class="quiet" :stroke-width="1.55" />
        <p class="font-medium">{{ listing.folder ? '文件夹为空' : '暂无素材' }}</p>
        <p class="quiet text-xs">将本地音视频拖到这里，或选择「导入素材」。</p>
      </div>
      <ul v-else ref="gridRoot" :class="{ 'list-view': compactRows }" class="relative [overflow-anchor:none]" aria-label="素材和文件夹" :style="{ height: `${gridHeight}px` }">
        <template v-for="{ card, row, index, style } in visibleCards" :key="`${card.kind}-${card.item.id}`">
          <li v-if="card.kind === 'folder'" class="surface folder-card drop-destination absolute flex min-w-0 flex-col"
            @contextmenu.prevent="showActions($event, card)" :style="style" :data-virtual-row="row" :aria-setsize="cards.length" :aria-posinset="index + 1"
            :class="{ 'drop-active': dropTarget === card.item.id }" @dragenter="dragOver($event, card.item.id)" @dragover="dragOver($event, card.item.id)"
            @dragleave="dragLeave($event, card.item.id)" @drop="dropMaterial($event, card.item.id)">
            <button type="button" class="folder-open flex w-full min-w-0 items-center gap-3 rounded-xl px-2 py-2 text-left" :disabled="!!pending"
              :aria-label="`打开文件夹 ${card.item.name}`" @click="openFolder(card.item.id)">
              <span class="folder-kind"><Folder :size="21" aria-hidden="true" /></span>
              <span class="min-w-0 flex-1">
                <span class="block truncate font-semibold" :title="card.item.name">{{ card.item.name }}</span>
                <span class="folder-label mt-1 block type-meta">文件夹 <span class="quiet px-1">·</span>{{ card.item.materialCount }} 个素材<span class="px-1">·</span><span class="number">{{ formatBytes(card.item.sizeBytes) }}</span></span>
              </span>
              <ChevronRight :size="16" class="quiet shrink-0" />
            </button>
            <div class="mt-2 flex items-center justify-end gap-1">
              <button type="button" class="icon-btn" :disabled="!!pending" :aria-label="`重命名 ${card.item.name}`" title="重命名文件夹" @click="editFolder(card.item)"><Pencil :size="16" /></button>
              <button type="button" class="icon-btn hover-danger" :disabled="!!pending" :aria-label="`将文件夹 ${card.item.name} 移入回收站`" title="将文件夹移入回收站" @click="moveToTrash('folder', card.item)"><Trash2 :size="16" /></button>
            </div>
          </li>
          <li v-else class="surface material-card absolute flex min-w-0 flex-col"
            @contextmenu.prevent="showActions($event, card)" :style="style" :data-virtual-row="row" :aria-setsize="cards.length" :aria-posinset="index + 1"
            :class="{ 'cursor-grab': !pending, 'opacity-50': dragging?.id === card.item.id }"
            :draggable="!pending" @dragstart="beginDrag($event, card.item)" @dragend="clearDrag">
            <div class="flex min-w-0 items-center gap-3 px-2 py-2">
              <input v-if="selectionMode" type="checkbox" class="h-4 w-4 shrink-0" :checked="selectedMaterialIDs.has(card.item.id)"
                :aria-label="`选择素材 ${card.item.name}`" @click.stop="recordSelectionModifiers($event)" @change.stop="updateMaterialSelection(card.item.id, $event)" />
              <span class="material-kind"><Film v-if="card.item.mediaType === 'video'" :size="21" aria-hidden="true" /><AudioLines v-else :size="21" aria-hidden="true" /></span>
              <div class="min-w-0 flex-1">
                <h2 class="truncate font-semibold" :title="card.item.name">{{ card.item.name }}</h2>
                <p class="quiet mt-1 flex items-center gap-x-2 type-meta truncate"><span>{{ card.item.mediaType === 'video' ? '视频素材' : '音频素材' }}</span><span aria-hidden="true">·</span><span class="number">{{ clock(card.item.durationMs) }}</span><span class="number">{{ formatBytes(card.item.sizeBytes) }}</span></p>
                <p class="muted type-meta mt-0.5 truncate" :title="activityLabel(card.item.id)">{{ activityLabel(card.item.id) }}</p>
              </div>
            </div>
            <div class="mt-2 flex flex-wrap items-center justify-between gap-2">
              <button type="button" class="btn" :disabled="!!pending" @click="practice(card.item)"><Play :size="15" />开始练习</button>
              <div class="flex items-center gap-1">
                <button type="button" class="icon-btn" :disabled="!!pending" :aria-label="`对比 ${card.item.name} 的历次练习`" title="多次练习对比" @click="emit('compare', card.item)"><Columns2 :size="16" /></button>
                <button type="button" class="icon-btn" :disabled="!!pending" :aria-label="`移动素材 ${card.item.name} 到文件夹`" title="移动到文件夹" @click="moveToFolder([card.item.id])"><FolderInput :size="16" /></button>
                <button type="button" class="icon-btn hover-danger" :disabled="!!pending" :aria-label="`将素材 ${card.item.name} 移入回收站`" title="将素材移入回收站" @click="moveToTrash('material', card.item)"><Trash2 :size="16" /></button>
              </div>
            </div>
          </li>
        </template>
      </ul>
    </template>

    <dialog ref="actions" aria-label="更多操作" class="action-menu dialog-panel" @click.capture="closeActions">
      <div class="grid gap-1">
        <template v-if="!contextCard">
          <button class="btn-ghost" type="button" @click="openLibraryLocation"><FolderOpen :size="16" />打开素材库位置</button>
          <button class="btn-ghost library-danger" type="button" @click="clearLibrary"><Trash2 :size="16"/>清空素材库</button>
        </template>
        <template v-else-if="contextCard.kind === 'material'">
          <button class="btn-ghost" type="button" @click="practice(contextCard.item)">开始练习</button>
          <button class="btn-ghost" type="button" @click="emit('compare', contextCard.item)">练习记录与对比</button>
          <button class="btn-ghost" type="button" @click="moveToFolder([contextCard.item.id])">移动到文件夹</button>
        </template>
        <template v-else>
          <button class="btn-ghost" type="button" @click="openFolder(contextCard.item.id)">打开文件夹</button>
          <button class="btn-ghost" type="button" @click="editFolder(contextCard.item)">重命名文件夹</button>
        </template>
        <button v-if="contextCard" type="button" class="btn-ghost library-danger" @click="moveToTrash(contextCard.kind, contextCard.item)">移入回收站</button>
      </div>
    </dialog>
    <dialog ref="dialog" aria-labelledby="material-dialog-title" :aria-describedby="request?.kind === 'confirm' ? 'material-dialog-description' : undefined"
      class="dialog-panel surface m-auto w-[min(460px,calc(100vw-32px))] p-6" @cancel.prevent="closeDialog" @close="dialogClosed">
      <form v-if="request" @submit.prevent="confirmDialog">
        <h2 id="material-dialog-title" class="text-lg font-semibold">{{ request.kind === 'confirm' || request.kind === 'move' ? request.kind === 'confirm' ? request.title : '移动素材到文件夹' : request.folder ? '重命名文件夹' : '新建文件夹' }}</h2>
        <label v-if="request.kind === 'folder'" class="form-label mt-4">
          文件夹名称<input v-model="folderName" class="field" type="text" autocomplete="off" autofocus :disabled="!!pending" required />
        </label>
        <div v-else-if="request.kind === 'move'" class="mt-4">
          <p class="muted mb-1 text-sm">当前位置：{{ currentFolderLabel }}</p>
          <p class="muted mb-3 text-sm">选择目标目录。文件只会调整素材库归属。</p>
          <div aria-label="目标文件夹" class="surface max-h-64 overflow-y-auto p-2">
            <button type="button" class="folder-choice flex w-full items-center gap-2 rounded-lg px-3 py-2 text-left text-sm"
              :disabled="!!pending" :aria-pressed="moveTargetFolderID === ''" :class="moveTargetFolderID === '' ? 'folder-choice-selected' : ''" @click="moveTargetFolderID = ''">
              <Folder :size="16" />根目录（未分类）<Check v-if="moveTargetFolderID === ''" :size="15" class="ml-auto" />
            </button>
            <button v-for="{ folder, depth } in moveFolderOptions" :key="folder.id" type="button"
              class="folder-choice flex w-full items-center gap-2 rounded-lg py-2 pr-3 text-left text-sm" :style="{ paddingLeft: `${12 + depth * 18}px` }"
              :disabled="!!pending" :aria-pressed="moveTargetFolderID === folder.id" :class="moveTargetFolderID === folder.id ? 'folder-choice-selected' : ''" @click="moveTargetFolderID = folder.id">
              <Folder :size="16" />{{ folder.name }}<Check v-if="moveTargetFolderID === folder.id" :size="15" class="ml-auto" />
            </button>
          </div>
        </div>
        <p v-else id="material-dialog-description" class="muted mt-3 break-words leading-relaxed">{{ request.description }}</p>
        <RuntimeErrorNotice v-if="dialogError" :message="dialogError" class="mt-4" />
        <p v-if="pending" class="muted mt-3" role="status">{{ pending }}</p>
        <div class="divider mt-6 flex justify-end gap-2 border-t pt-4">
          <button type="button" class="btn" :autofocus="request.kind === 'confirm'" :disabled="!!pending" @click="closeDialog">取消</button>
          <button :type="request.kind === 'confirm' ? 'button' : 'submit'" :class="request.kind === 'confirm' ? 'btn-destructive' : 'btn-primary'" :disabled="!!pending" @click="request.kind === 'confirm' && confirmDialog()">
            {{ pending ? '处理中…' : request.kind === 'confirm' ? request.label : request.kind === 'move' ? '移动' : '保存' }}
          </button>
        </div>
      </form>
    </dialog>
  </div>
</template>

<style scoped>
.folder-open:not(:disabled):hover { background: rgb(var(--raised)); }
.library-page { position: relative; }
.library-toolbar {
  position: sticky;
  top: 0;
  z-index: 10;
  display: flex;
  max-height: var(--library-toolbar-max-height, 40dvh);
  overflow-y: auto;
  align-items: flex-start;
  justify-content: space-between;
  gap: 12px;
  border-bottom: 1px solid rgb(var(--separator));
  padding: 10px 0 12px;
  background: rgb(var(--bg-window));
}
.library-breadcrumbs { position: sticky; top: 0; z-index: 1; display: flex; min-width: 0; align-items: center; gap: 4px; background: rgb(var(--bg-window)); }
.library-actions { display: flex; min-width: 0; flex-wrap: wrap; align-items: center; justify-content: flex-end; gap: 6px; }
.library-actions .btn, .library-toolbar > :is(.btn-danger,.btn-destructive) { min-height: 34px; padding-inline: 10px; white-space: nowrap; }
.library-count {
  display: inline-grid;
  min-width: 21px;
  height: 21px;
  place-items: center;
  border-radius: 999px;
  padding: 0 6px;
  background: rgb(var(--bg-window));
  color: rgb(var(--text-secondary));
  font-size: max(var(--type-meta), 14px);
}
.library-context { display: flex; min-height: 38px; align-items: center; justify-content: space-between; gap: 12px; }
.library-context-divider, .library-selection-divider { width: 1px; height: 20px; background: rgb(var(--separator)); }
.library-danger { color: rgb(var(--danger)); }
.library-selection {
  position: fixed;
  z-index: 30;
  left: calc((100vw + var(--sidebar-width, 64px)) / 2);
  bottom: max(18px, env(safe-area-inset-bottom));
  display: flex;
  flex-wrap: wrap;
  width: max-content;
  max-width: calc(100vw - var(--sidebar-width) - 2 * var(--page-gutter));
  align-items: center;
  gap: 6px;
  transform: translateX(-50%);
  padding: 7px 9px 7px 16px;
}
.library-selected-count { flex-shrink: 0; padding-right: 7px; font-size: 14px; font-weight: 600; }
.library-page.has-selection { padding-bottom: 128px; }
.library-selection :deep(.btn-ghost) { min-height: 34px; padding-inline: 10px; white-space: nowrap; }
.library-selection :deep(.icon-btn) { flex: 0 0 34px; height: 34px; }
.selection-pill-enter-active, .selection-pill-leave-active { transition: opacity 140ms ease, transform 140ms ease; }
.selection-pill-enter-from, .selection-pill-leave-to { opacity: 0; transform: translate(-50%, 6px); }
.folder-card, .material-card { justify-content: space-between; padding: 12px; transition: border-color 150ms ease, background-color 150ms ease, box-shadow 150ms ease; }
.folder-card .icon-btn, .material-card .icon-btn { width: 36px; height: 36px; flex-basis: 36px; }
.folder-card { border-color: rgb(var(--separator)); }
.material-card { background: rgb(var(--bg-surface)); }
.folder-kind, .material-kind { display: grid; width: 42px; height: 42px; flex: 0 0 42px; place-items: center; border-radius: 12px; }
.folder-kind { background: rgb(var(--accent) / .12); color: rgb(var(--accent-text)); }
.material-kind { background: rgb(var(--bg-window)); color: rgb(var(--text-secondary)); }
.folder-label { color: rgb(var(--accent-text)); }
.folder-card:hover, .material-card:hover { border-color: rgb(var(--separator)); box-shadow: 0 5px 18px rgb(var(--shadow) / .055); }
.folder-choice { min-height: 40px; color: rgb(var(--text-primary)); }
.folder-choice:not(.folder-choice-selected):hover { background: rgb(var(--bg-window)); }
.folder-choice-selected { background: rgb(var(--accent) / .11); color: rgb(var(--accent-text)); }
.drop-destination { transition: border-color 150ms, box-shadow 150ms, background-color 150ms; }
.drop-active {
  border-color: rgb(var(--accent));
  box-shadow: inset 0 0 0 1px rgb(var(--accent)), 0 0 0 4px rgb(var(--accent) / .18);
  background: rgb(var(--accent) / .08);
}
.empty-drop.wails-drop-target-active { background: rgb(var(--accent) / .09); }
.library-page :deep(:is(button, input)) { outline-offset: 2px; }
.library-page :deep(button:focus-visible), .library-page :deep(input:focus-visible) {
  outline: 2px solid rgb(var(--accent));
  outline-offset: 2px;
}
.dialog-panel { color: rgb(var(--text-primary)); }
.library-page .type-caption, .library-page .type-meta { font-size: max(var(--type-meta), 14px); line-height: 1.45; }
.library-page :deep(.text-xs) { font-size: max(var(--type-meta), 14px); line-height: 1.45; }
@media (max-width: 1099px) {
  .library-toolbar { align-items: flex-start; flex-direction: column; }
  .library-breadcrumbs, .library-actions { flex-shrink: 0; }
  .library-actions { width: 100%; justify-content: flex-start; }
}
@media (max-width: 640px) {
  .library-context { align-items: flex-start; flex-direction: column; }
  .library-selection { gap: 2px; padding-inline: 8px; }
  .library-selection :deep(.btn-ghost) { gap: 5px; padding-inline: 7px; }
  .library-selection-divider { display: none; }
}
@media (max-width: 420px) {
  .library-selection { width: calc(100vw - var(--sidebar-width) - 2 * var(--page-gutter)); justify-content: space-between; }
  .library-selection :deep(.btn-ghost) { gap: 4px; padding-inline: 5px; }
}
@media (prefers-reduced-motion: reduce) {
  .drop-destination, .folder-card, .material-card, .selection-pill-enter-active, .selection-pill-leave-active { transition: none; }
}
.action-menu { position: fixed; inset: auto; margin: 0; padding: 6px; min-width: 192px; border-radius: 13px; }
.action-menu::backdrop { background: transparent; }
.action-menu button { justify-content: flex-start; }
.icon-btn[aria-pressed="true"] { color: rgb(var(--accent-text)); background: rgb(var(--accent) / .1); }
.library-context { flex-wrap:wrap; gap:4px; }
.list-view > li { flex-direction: row; gap: 8px; align-items: center; padding: 6px 12px; border-radius: 12px; }
.list-view > li > :first-child { flex:1; min-width:0; padding-block:0; }
.list-view > li > :last-child { margin:0; flex-wrap:nowrap; }
.library-page .type-meta { font-size:var(--type-meta); }
</style>
