<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref } from 'vue'
import { AudioWaveform, PanelLeft, ChartNoAxesCombined, ChevronRight, House, LibraryBig, LoaderCircle, Mic, Moon, Settings2, Sun, TriangleAlert } from 'lucide-vue-next'
import { cancelReviewBeforePractice, errorText, practiceLabel, services, type PracticeMode, type Session } from './api'
import Dashboard from './pages/Dashboard.vue'
import MaterialLibrary from './pages/MaterialLibrary.vue'
import Studio from './pages/Studio.vue'
import Review from './pages/Review.vue'
import PracticeComparison from './pages/PracticeComparison.vue'
import Settings from './pages/Settings.vue'
import ImportZone from './components/ImportZone.vue'

type Page = 'dashboard' | 'materials' | 'studio' | 'review' | 'settings' | 'comparison'
type Appearance = 'system' | 'light' | 'dark'
type SettingsTab = 'storage' | 'asr' | 'runtime' | 'profiles' | 'prompts' | 'appearance'
const navigation = [
  { page: 'dashboard', label: '工作台', icon: House },
  { page: 'materials', label: '素材库', icon: LibraryBig },
  { page: 'studio', label: '练习室', icon: Mic },
  { page: 'review', label: '复盘', icon: ChartNoAxesCombined },
] as const
const appearancePreference = localStorage.getItem('theme')
const initialAppearance: Appearance = appearancePreference === 'dark' || appearancePreference === 'light' ? appearancePreference : 'system'
const systemDark = window.matchMedia?.('(prefers-color-scheme: dark)').matches ?? false
const appearance = ref<Appearance>(initialAppearance)
const dark = ref(initialAppearance === 'system' ? systemDark : initialAppearance === 'dark')
const transparencyPreference = localStorage.getItem('reduce-transparency')
const transparencyQuerySupported = window.matchMedia?.('(prefers-reduced-transparency: no-preference)').matches || window.matchMedia?.('(prefers-reduced-transparency: reduce)').matches
const reduceTransparency = ref(transparencyPreference === 'true' || (transparencyPreference !== 'false' && !transparencyQuerySupported))
const sidebar = ref(localStorage.getItem('sidebar') ?? 'auto')
function toggleSidebar() {
  const compact = sidebar.value === 'compact' || (sidebar.value === 'auto' && window.innerWidth < 1100)
  sidebar.value = compact ? 'wide' : 'compact'
  localStorage.setItem('sidebar', sidebar.value)
}
const page = ref<Page>('dashboard')
const comparison = ref<{ materialId: string; title: string; focus?: string; from: Page }>()
const libraryFolder = ref('')
const session = ref<Session>()
const practiceMode = ref<PracticeMode>(localStorage.getItem('practice-mode') === 'simultaneous' ? 'simultaneous' : 'consecutive')
const switchingMode = ref(false)
const studio = ref<InstanceType<typeof Studio>>()
const currentDraft = computed(() => page.value === 'studio' && session.value?.status === 'draft')
const modeDisabled = computed(() => studioLocked.value || importing.value || openingStudio.value || switchingMode.value ||
  (currentDraft.value && !studio.value?.canChangeMode))
const materialLibrary = ref<{ importFiles(paths: string[]): Promise<void> } | null>(null)
const studioLocked = ref(false)
const openingStudio = ref(false)
const navigationError = ref('')
const importing = ref(false)
const importError = ref('')
const previousSettingsTab = localStorage.getItem('settings-tab')
const settingsTabs: SettingsTab[] = ['storage', 'asr', 'runtime', 'profiles', 'prompts', 'appearance']
const settingsTab = ref<SettingsTab>(settingsTabs.includes(previousSettingsTab as SettingsTab) ? previousSettingsTab as SettingsTab : 'asr')
let removeSystemAppearanceListener: (() => void) | undefined
document.documentElement.classList.toggle('dark', dark.value)
document.documentElement.dataset.transparency = reduceTransparency.value ? 'reduce' : 'normal'
const currentPageLabel = computed(() => page.value === 'settings' ? '设置' : page.value === 'comparison' ? '练习对比' : navigation.find(item => item.page === page.value)?.label ?? '')

function compare(materialId: string, title: string, focus?: string, folder = '') {
  if (!materialId || openingStudio.value || importing.value) return
  comparison.value = { materialId, title, focus, from: page.value }
  libraryFolder.value = folder
  navigate('comparison')
}

function compareSession(current: Session) {
  compare(current.materialId, current.title, current.id)
}

function clearDeleted(id: string) {
  if (session.value?.id === id) session.value = undefined
  if (comparison.value?.from === 'review' && !session.value) comparison.value.from = 'dashboard'
}

async function chooseMode(mode: PracticeMode) {
  if (modeDisabled.value || mode === practiceMode.value) return
  navigationError.value = ''
  switchingMode.value = true
  try {
    if (currentDraft.value && session.value) {
      session.value = await services().SessionService.SetDraftPracticeMode(session.value.id, mode)
    }
    practiceMode.value = mode
    localStorage.setItem('practice-mode', mode)
  } catch (cause) { navigationError.value = errorText(cause) }
  finally { switchingMode.value = false }
}

function navigate(target: Page) {
  if (studioLocked.value || importing.value || openingStudio.value || switchingMode.value || page.value === target) return
  navigationError.value = ''
  if (target === 'materials' && page.value !== 'comparison') libraryFolder.value = ''
  if (target === 'studio') void openStudio(session.value)
  else page.value = target
}

async function openStudio(current?: Session) {
  if (studioLocked.value || openingStudio.value) return
  openingStudio.value = true
  navigationError.value = ''
  try {
    // Suspend automatic review starts before canceling the backend job.
    await nextTick()
    await cancelReviewBeforePractice()
    if (current?.status === 'draft' && (current.practiceMode ?? 'consecutive') !== practiceMode.value) {
      current = await services().SessionService.SetDraftPracticeMode(current.id, practiceMode.value)
    }
    session.value = current
    page.value = 'studio'
  } catch (cause) { navigationError.value = errorText(cause) }
  finally { openingStudio.value = false }
}

function selectReview(current: Session) {
  if (openingStudio.value) return
  navigationError.value = ''
  session.value = current
  page.value = 'review'
}

function startMaterialPractice(current: Session) {
  if (page.value === 'materials') void openStudio(current)
}

function openSettings(tab: typeof settingsTab.value) {
  rememberSettingsTab(tab)
  navigate('settings')
}

function rememberSettingsTab(tab: SettingsTab) {
  settingsTab.value = tab
  localStorage.setItem('settings-tab', tab)
}

function openRuntimeSettings() {
  openSettings('runtime')
}

function applyAppearance() {
  dark.value = appearance.value === 'system' ? (window.matchMedia?.('(prefers-color-scheme: dark)').matches ?? false) : appearance.value === 'dark'
  document.documentElement.classList.toggle('dark', dark.value)
  if (dark.value) window.runtime?.WindowSetDarkTheme()
  else window.runtime?.WindowSetLightTheme()
}

function setAppearance(value: Appearance) {
  appearance.value = value
  localStorage.setItem('theme', value)
  applyAppearance()
}

function toggleAppearance() {
  setAppearance(dark.value ? 'light' : 'dark')
}

function setReduceTransparency(value: boolean) {
  reduceTransparency.value = value
  localStorage.setItem('reduce-transparency', String(value))
  document.documentElement.dataset.transparency = value ? 'reduce' : 'normal'
}

async function importMedia(path?: string) {
  if (importing.value || studioLocked.value || openingStudio.value || switchingMode.value) return
  importing.value = true
  importError.value = ''
  try {
    const source = path ?? await services().SessionService.PickMedia()
    if (source) await openStudio(await services().SessionService.CreateSessionInMode(source, practiceMode.value))
  } catch (cause) { importError.value = errorText(cause) }
  finally { importing.value = false }
}

onMounted(() => {
  applyAppearance()
  const handleSystemAppearance = () => { if (appearance.value === 'system') applyAppearance() }
  const media = window.matchMedia?.('(prefers-color-scheme: dark)')
  if (media?.addEventListener) {
    media.addEventListener('change', handleSystemAppearance)
    removeSystemAppearanceListener = () => media.removeEventListener('change', handleSystemAppearance)
  } else if (media?.addListener) {
    media.addListener(handleSystemAppearance)
    removeSystemAppearanceListener = () => media.removeListener(handleSystemAppearance)
  }
  window.addEventListener('ci-trainer:open-runtime-settings', openRuntimeSettings)
  window.runtime?.OnFileDrop((_x, _y, paths) => {
    if (document.querySelector('dialog[open]')) return
    if (page.value === 'materials') {
      void materialLibrary.value?.importFiles(paths)
      return
    }
    if (paths.length === 1) void importMedia(paths[0])
    else if (paths.length > 1) importError.value = '每次导入一个音频或视频文件。'
  }, true)
})
onBeforeUnmount(() => {
  window.runtime?.OnFileDropOff()
  window.removeEventListener('ci-trainer:open-runtime-settings', openRuntimeSettings)
  removeSystemAppearanceListener?.()
})
</script>

<template>
  <div class="app-frame grid h-dvh overflow-hidden" :data-sidebar="sidebar">
    <aside class="app-sidebar functional-sidebar divider flex min-h-0 flex-col border-r">
      <div class="app-brand flex gap-2 h-[var(--toolbar-height)] w-full shrink-0 items-center justify-center" title="口译练习室">
        <div class="flex h-9 w-9 items-center justify-center rounded-[11px] bg-[rgb(var(--accent-solid))] text-white shadow-sm"><AudioWaveform :size="22" :stroke-width="1.9" /></div><strong class="nav-label text-base">口译练习室</strong>
      </div>
      <nav aria-label="主导航" class="app-primary-navigation grid gap-1.5">
        <button v-for="item in navigation" :key="item.page" type="button" class="nav-item" :aria-current="(page === 'comparison' ? 'review' : page) === item.page ? 'page' : undefined"
          :disabled="(studioLocked || importing || openingStudio) && page !== item.page" :aria-label="item.label" :title="item.label" @click="navigate(item.page)">
          <component :is="item.icon" :size="19" :stroke-width="1.8" aria-hidden="true" /><span class="nav-label">{{ item.label }}</span>
        </button>
      </nav>
      <div class="app-sidebar-bottom mt-auto grid gap-1.5">
        <button type="button" class="nav-item" :aria-current="page === 'settings' ? 'page' : undefined" :disabled="(studioLocked || importing || openingStudio) && page !== 'settings'" aria-label="设置" title="设置" @click="navigate('settings')">
          <Settings2 :size="19" :stroke-width="1.8" aria-hidden="true" /><span class="nav-label">设置</span>
        </button>
        <button type="button" class="nav-item appearance-shortcut" :aria-label="dark ? '切换至浅色外观' : '切换至深色外观'" :title="appearance === 'system' ? `跟随系统 · ${dark ? '深色' : '浅色'}，点击切换` : dark ? '浅色外观' : '深色外观'" @click="toggleAppearance">
          <Sun v-if="dark" :size="18" aria-hidden="true" /><Moon v-else :size="18" aria-hidden="true" /><span class="nav-label">{{ dark ? '浅色模式' : '深色模式' }}</span>
        </button>
      </div>
    </aside>

    <div class="app-content grid min-h-0 min-w-0 grid-rows-[var(--toolbar-height)_minmax(0,1fr)]">
      <header class="functional-toolbar divider flex min-w-0 items-center justify-between gap-4 border-b px-[var(--page-gutter)]">
        <div class="toolbar-heading flex min-w-0 items-center gap-2.5 text-sm">
          <button type="button" aria-label="切换侧栏宽度" title="切换侧栏宽度" class="icon-btn sidebar-resize" @click="toggleSidebar"><PanelLeft :size="18"/></button>
          <span class="muted shrink-0 hidden sm:inline">{{ currentPageLabel }}</span>
          <template v-if="page === 'comparison'">
            <ChevronRight :size="14" class="quiet shrink-0 hidden sm:inline" />
            <span class="truncate font-semibold">{{ comparison?.title }}</span>
          </template>
          <template v-if="session && (page === 'studio' || page === 'review')">
            <ChevronRight :size="14" class="quiet shrink-0 hidden sm:inline" />
            <span class="truncate font-semibold" :title="session.title">{{ session.title }}</span>
            <span class="pill hidden sm:inline-flex" :class="session.status === 'completed' ? 'pill-green' : 'pill-indigo'">本次 · {{ practiceLabel[session.practiceMode] }}</span>
          </template>
        </div>
        <div v-if="page !== 'settings'" class="toolbar-actions shrink-0">
          <button v-if="page === 'studio' && session" type="button" class="btn-ghost" aria-label="进入复盘" title="进入复盘" :disabled="studioLocked" @click="navigate('review')">
            <ChartNoAxesCombined :size="16" aria-hidden="true" /><span>进入复盘</span>
          </button>
          <span class="muted hidden sm:inline">{{ page === 'comparison' || (session && (page === 'review' || (page === 'studio' && !currentDraft))) ? '下次练习' : '练习模式' }}</span>
          <div class="practice-switch" role="group" aria-label="练习模式">
            <button v-for="choice in (['consecutive', 'simultaneous'] as const)" :key="choice" type="button"
              :aria-pressed="practiceMode === choice" :disabled="modeDisabled"
              :title="choice === 'simultaneous' ? '同声传译 · 边听边录' : '交替传译 · 分段听译'" @click="chooseMode(choice)">
              {{ practiceLabel[choice] }}
            </button>
          </div>
        </div>
      </header>

      <main :key="page" class="min-w-0 overflow-y-auto">
        <p v-if="openingStudio" class="notice-info mx-7 mt-5 lg:mx-10" role="status"><LoaderCircle :size="17" class="mt-0.5 shrink-0 animate-spin" />正在打开练习室…</p>
        <p v-else-if="navigationError" class="notice-error mx-7 mt-5 lg:mx-10" role="alert"><TriangleAlert :size="17" class="mt-0.5 shrink-0" />{{ navigationError }}</p>
        <Dashboard v-if="page === 'dashboard' || (page === 'review' && !session)" :review-only="page === 'review'" :practice-mode="practiceMode" :importing="importing" :import-error="importError" @browse="importMedia()"
          @library="navigate('materials')" @practice="openStudio($event)" @review="selectReview" @compare="compareSession" @deleted="clearDeleted" />
        <MaterialLibrary v-else-if="page === 'materials'" ref="materialLibrary" :initial-folder="libraryFolder" :practice-mode="practiceMode" @practice="startMaterialPractice"
          @compare="compare($event.id, $event.name, undefined, $event.folderId)" />
        <PracticeComparison v-else-if="page === 'comparison' && comparison" :material-id="comparison.materialId" :title="comparison.title"
          :focus="comparison.focus" :practice-mode="practiceMode" :opening="openingStudio" @back="navigate(comparison.from)"
          @practice="page === 'comparison' && openStudio($event)" @review="selectReview" @deleted="clearDeleted" />
        <Studio v-else-if="page === 'studio' && session" ref="studio" :key="session.id" :session="session" :importing="importing || switchingMode" :import-error="importError"
          @locked="studioLocked = $event" @session="session = $event" @review="navigate('review')" @browse="importMedia()" />
        <Review v-else-if="page === 'review' && session" :key="session.id" :session="session" :practice-mode="practiceMode" :suspended="openingStudio"
          @profiles="openSettings('profiles')" @asr-settings="openSettings('asr')" @studio="navigate('studio')" @compare="compareSession" @practice="page === 'review' && openStudio($event)" />
        <Settings v-else-if="page === 'settings'" :initial-tab="settingsTab" :appearance="appearance" :reduce-transparency="reduceTransparency" @appearance-change="setAppearance" @transparency-change="setReduceTransparency" @tab-change="rememberSettingsTab" />
        <div v-else class="page-wrap">
          <header class="page-toolbar"><h1 class="page-title">{{ practiceLabel[practiceMode] }}练习室</h1>
            <button type="button" class="btn-primary" @click="navigate('materials')"><LibraryBig :size="16"/>从素材库开始</button>
          </header>
          <ImportZone :practice-mode="practiceMode" :busy="importing" @browse="importMedia()" />
          <p v-if="importError" class="notice-error mt-4" role="alert"><TriangleAlert :size="17" class="shrink-0" />{{ importError }}</p>
        </div>
      </main>
    </div>
  </div>
</template>

<style scoped>
.practice-switch { display: inline-flex; gap: 2px; padding: 3px; border: 1px solid rgb(var(--separator)); background: rgb(var(--raised)); border-radius: 11px; }
.practice-switch button { min-height: 32px; min-width: 62px; padding: 4px 12px; border-radius: 8px; color: rgb(var(--text-secondary)); font-weight: 500; transition: background-color .14s, color .14s; }
.practice-switch button[aria-pressed="true"] { background: rgb(var(--bg-elevated)); color: rgb(var(--accent-text)); font-weight: 600; box-shadow: 0 1px 4px rgb(var(--shadow) / .14); }
.practice-switch button:not(:disabled):hover { color: rgb(var(--accent-text)); }
.practice-switch button:disabled[aria-pressed="true"] { opacity: 1; }
@media (max-width: 639px) { .practice-switch button { min-width: 46px; padding-inline: 6px; } .toolbar-actions .btn-ghost { padding-inline: 5px; } }
.nav-item { display: flex; min-height: 42px; width: 100%; align-items: center; justify-content: flex-start; gap: 11px; border-radius: 12px; padding: 11px 13px; color: rgb(var(--text-secondary)); font-size: var(--type-meta); font-weight: 500; text-align: left; }
.nav-item:not(:disabled):not([aria-current='page']):hover { color: rgb(var(--text)); background: rgb(var(--raised)); }
.nav-item[aria-current='page'] { color: rgb(var(--accent-text)); background: rgb(var(--accent) / .12); }
.app-frame { grid-template-columns: var(--sidebar-width) minmax(0, 1fr); }
.functional-toolbar { container: topbar / inline-size; }
@container topbar (max-width: 44rem) {
  .toolbar-heading:has(.truncate) > :is(.muted, svg) { display:none; }
  .toolbar-actions .btn-ghost span { display:none; }
}
@container topbar (max-width: 26rem) {
  .toolbar-heading .truncate { display:none; }
  .toolbar-heading:has(.pill) { gap:4px; }
}
@container topbar (max-width: 20rem) {
  .toolbar-heading .pill, .toolbar-heading > .muted { display:none; }
}
.app-sidebar { padding: 0 10px 12px; }
.app-primary-navigation { min-height: 0; overflow-y: auto; padding-top: 10px; }
.app-sidebar-bottom { width: 100%; border-top: 1px solid rgb(var(--separator) / .8); padding-top: 10px; }
.nav-label { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.appearance-shortcut { color: rgb(var(--text-secondary)); }
.app-frame[data-sidebar="compact"] { --sidebar-width: 72px; }
.app-frame[data-sidebar="wide"] { --sidebar-width: 184px; }
@media (min-width: 760px) {
  .app-frame[data-sidebar="compact"] .nav-label { display: none; }
  .app-frame[data-sidebar="compact"] .nav-item { justify-content: center; padding-inline: 0; }
}
@media (max-width: 759px) {
  .app-frame[data-sidebar] { --sidebar-width: 64px; }
  .sidebar-resize { display:none; }
}
@media (max-width: 1099px) {

  .app-sidebar { align-items: center; padding-inline: 9px; }
  .app-brand { justify-content: center; }
  .app-primary-navigation, .app-sidebar-bottom { width: 100%; }
  .nav-item { height: 46px; min-height: 46px; justify-content: center; padding: 0; }
  .nav-label { position: absolute; width: 1px; height: 1px; clip: rect(0, 0, 0, 0); overflow: hidden; white-space: nowrap; }
}
@media (min-width:760px) and (max-width:1099px) {
  [data-sidebar="wide"] .nav-item { justify-content:start; padding: 10px; }
  [data-sidebar="wide"] .nav-label { position:static; width:auto; height:auto; clip:auto; }
}
</style>
