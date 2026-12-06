<script setup lang="ts">
import { nextTick, onBeforeUnmount, onMounted, ref } from 'vue'
import { AudioWaveform, ChartNoAxesCombined, ChevronRight, House, LibraryBig, LoaderCircle, Mic, Moon, Settings2, Sun, TriangleAlert } from 'lucide-vue-next'
import { cancelReviewBeforePractice, errorText, services, sessionLabel, type Session } from './api'
import Dashboard from './pages/Dashboard.vue'
import MaterialLibrary from './pages/MaterialLibrary.vue'
import Studio from './pages/Studio.vue'
import Review from './pages/Review.vue'
import Settings from './pages/Settings.vue'
import ImportZone from './components/ImportZone.vue'

type Page = 'dashboard' | 'materials' | 'studio' | 'review' | 'settings'
const navigation = [
  { page: 'dashboard', label: '工作台', icon: House },
  { page: 'materials', label: '素材库', icon: LibraryBig },
  { page: 'studio', label: '练习室', icon: Mic },
  { page: 'review', label: '复盘', icon: ChartNoAxesCombined },
  { page: 'settings', label: '设置', icon: Settings2 },
] as const
const page = ref<Page>('dashboard')
const session = ref<Session>()
const materialLibrary = ref<{ importFiles(paths: string[]): Promise<void> } | null>(null)
const studioLocked = ref(false)
const openingStudio = ref(false)
const navigationError = ref('')
const importing = ref(false)
const importError = ref('')
const dark = ref(localStorage.getItem('theme') !== 'light')
const settingsTab = ref<'runtime' | 'asr' | 'profiles' | 'prompts' | 'storage'>('asr')
document.documentElement.classList.toggle('dark', dark.value)

function navigate(target: Page) {
  if (studioLocked.value || importing.value || openingStudio.value || page.value === target) return
  navigationError.value = ''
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
  settingsTab.value = tab
  navigate('settings')
}

function openRuntimeSettings() {
  openSettings('runtime')
}

function theme() {
  document.documentElement.classList.toggle('dark', dark.value)
  localStorage.setItem('theme', dark.value ? 'dark' : 'light')
  if (dark.value) window.runtime?.WindowSetDarkTheme()
  else window.runtime?.WindowSetLightTheme()
}

async function importMedia(path?: string) {
  if (importing.value || studioLocked.value || openingStudio.value) return
  importing.value = true
  importError.value = ''
  try {
    const source = path ?? await services().SessionService.PickMedia()
    if (source) await openStudio(await services().SessionService.CreateSession(source))
  } catch (cause) { importError.value = errorText(cause) }
  finally { importing.value = false }
}

onMounted(() => {
  theme()
  window.addEventListener('ci-trainer:open-runtime-settings', openRuntimeSettings)
  window.runtime?.OnFileDrop((_x, _y, paths) => {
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
})
</script>

<template>
  <div class="grid h-dvh grid-cols-[64px_minmax(0,1fr)] overflow-hidden">
    <aside class="divider flex flex-col items-center border-r bg-[rgb(var(--surface))]">
      <div class="flex h-[65px] w-full shrink-0 items-center justify-center" title="交传练习室">
        <div class="flex h-9 w-9 items-center justify-center rounded-[11px] bg-indigo-600 text-white shadow-sm"><AudioWaveform :size="22" :stroke-width="1.9" /></div>
      </div>
      <nav aria-label="主导航" class="mt-3 grid gap-2">
        <button v-for="item in navigation" :key="item.page" type="button" class="nav-item" :aria-current="page === item.page ? 'page' : undefined"
          :disabled="(studioLocked || importing || openingStudio) && page !== item.page" :title="item.label" @click="navigate(item.page)">
          <component :is="item.icon" :size="19" :stroke-width="1.8" /><span>{{ item.label }}</span>
        </button>
      </nav>
    </aside>

    <div class="grid min-h-0 grid-rows-[65px_minmax(0,1fr)]">
      <header class="divider flex min-w-0 items-center justify-between gap-4 border-b bg-[rgb(var(--surface))] px-7 lg:px-10">
        <div class="flex min-w-0 items-center gap-2.5 text-sm">
          <span class="muted shrink-0">{{ navigation.find(item => item.page === page)?.label }}</span>
          <template v-if="session && (page === 'studio' || page === 'review')">
            <ChevronRight :size="14" class="quiet shrink-0" />
            <span class="truncate font-semibold" :title="session.title">{{ session.title }}</span>
            <span class="pill hidden sm:inline-flex" :class="session.status === 'completed' ? 'pill-green' : 'pill-indigo'">{{ sessionLabel[session.status] }}</span>
          </template>
        </div>
        <div class="flex shrink-0 items-center gap-2">
          <button v-if="page === 'studio' && session" type="button" class="btn-ghost" :disabled="studioLocked" @click="navigate('review')">
            <ChartNoAxesCombined :size="16" />进入复盘
          </button>
          <button type="button" class="icon-btn" :aria-label="dark ? '切换至浅色模式' : '切换至深色模式'" :title="dark ? '浅色模式' : '深色模式'" @click="dark = !dark; theme()">
            <Sun v-if="dark" :size="19" /><Moon v-else :size="19" />
          </button>
        </div>
      </header>

      <main :key="page" class="min-w-0 overflow-y-auto">
        <p v-if="openingStudio" class="notice-info mx-7 mt-5 lg:mx-10" role="status"><LoaderCircle :size="17" class="mt-0.5 shrink-0 animate-spin" />正在打开练习室…</p>
        <p v-else-if="navigationError" class="notice-error mx-7 mt-5 lg:mx-10" role="alert"><TriangleAlert :size="17" class="mt-0.5 shrink-0" />{{ navigationError }}</p>
        <Dashboard v-if="page === 'dashboard'" :importing="importing" :import-error="importError" @browse="importMedia()"
          @practice="openStudio($event)" @review="selectReview" @deleted="session?.id === $event && (session = undefined)" />
        <MaterialLibrary v-else-if="page === 'materials'" ref="materialLibrary" @practice="startMaterialPractice" />
        <Studio v-else-if="page === 'studio' && session" :key="session.id" :session="session" :importing="importing" :import-error="importError"
          @locked="studioLocked = $event" @session="session = $event" @review="navigate('review')" @browse="importMedia()" />
        <Review v-else-if="page === 'review' && session" :key="session.id" :session="session" :suspended="openingStudio"
          @profiles="openSettings('profiles')" @asr-settings="openSettings('asr')" @studio="navigate('studio')" @practice="page === 'review' && openStudio($event)" />
        <Settings v-else-if="page === 'settings'" :initial-tab="settingsTab" />
        <div v-else class="page-wrap">
          <h1 class="page-title mb-6">{{ page === 'studio' ? '交传练习室' : '双轨复盘' }}</h1>
          <ImportZone v-if="page === 'studio'" :busy="importing" @browse="importMedia()" />
          <div v-else class="surface flex flex-col items-start gap-4 p-7">
            <p class="muted">从工作台选择一场有录音的练习，即可逐段回听。</p>
            <button type="button" class="btn-primary" @click="navigate('dashboard')">返回工作台</button>
          </div>
          <p v-if="importError" class="notice-error mt-4" role="alert"><TriangleAlert :size="17" class="shrink-0" />{{ importError }}</p>
        </div>
      </main>
    </div>
  </div>
</template>

<style scoped>
.nav-item { display: flex; height: 52px; width: 48px; flex-direction: column; align-items: center; justify-content: center; gap: 5px; border-radius: 10px; color: rgb(var(--quiet)); font-size: 10px; font-weight: 600; }
.nav-item:not(:disabled):hover { color: rgb(var(--text)); background: rgb(var(--raised)); }
.nav-item[aria-current='page'] { color: rgb(var(--accent-text)); background: rgb(var(--accent) / .15); }
</style>
