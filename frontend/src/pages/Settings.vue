<script setup lang="ts">
import { nextTick, onMounted, ref, watch } from 'vue'
import { BookOpenText, CheckCircle2, Cpu, Eye, EyeOff, HardDrive, HardDriveDownload, LoaderCircle, Plus, Save, Server, Trash2, TriangleAlert } from 'lucide-vue-next'
import { errorText, protocolLabel, services, type LLMProfile, type PromptTemplate, type Protocol } from '../api'
import ASRModels from '../components/ASRModels.vue'
import RuntimeDependencies from '../components/RuntimeDependencies.vue'
import StorageSettings from '../components/StorageSettings.vue'

type Tab = 'runtime' | 'asr' | 'profiles' | 'prompts' | 'storage'
const props = defineProps<{ initialTab: Tab }>()
const tabs = [
  { id: 'runtime', title: '运行依赖', icon: HardDriveDownload },
  { id: 'asr', title: '本地语音识别', icon: Cpu },
  { id: 'profiles', title: '大语言模型', icon: Server },
  { id: 'prompts', title: '提示词模板', icon: BookOpenText },
  { id: 'storage', title: '存储与路径管理', icon: HardDrive },
] as const
const defaultURL: Record<Protocol, string> = {
  openai: 'https://api.openai.com/v1', openai_responses: 'https://api.openai.com/v1',
  anthropic: 'https://api.anthropic.com/v1',
  gemini: 'https://generativelanguage.googleapis.com/v1beta', ollama: 'http://localhost:11434',
}
const blankProfile = (): LLMProfile => ({
  id: '', name: '', protocol: 'openai', baseUrl: defaultURL.openai, apiKey: '', modelName: '',
  maxContextTokens: 8192, contextWindowSegments: 2, temperature: 0.2, maxOutputTokens: 2048, isDefault: false,
})
const blankTemplate = (): PromptTemplate => ({
  id: '', name: '', systemPrompt: '', userPromptTemplate: '参考语境：\n{{context_history}}\n\n原文：\n{{source_text}}\n\n译文：\n{{target_text}}', isDefault: false,
})
const tab = ref<Tab>(props.initialTab)
const profiles = ref<LLMProfile[]>([])
const templates = ref<PromptTemplate[]>([])
const profile = ref<LLMProfile>(blankProfile())
const template = ref<PromptTemplate>(blankTemplate())
const models = ref<string[]>([])
const busy = ref('')
const notice = ref('')
const error = ref('')
const showKey = ref(false)
const promptEditor = ref<HTMLTextAreaElement>()
const confirmDialog = ref<HTMLDialogElement>()
const variables = ['{{source_text}}', '{{target_text}}', '{{context_history}}']

watch(() => props.initialTab, value => { tab.value = value })

async function action(label: string, callback: () => Promise<void>) {
  if (busy.value) return
  busy.value = label
  error.value = ''
  notice.value = ''
  try { await callback() }
  catch (cause) { error.value = errorText(cause) }
  finally { busy.value = '' }
}

function changeTab(id: Tab) {
  if (busy.value) return
  tab.value = id
  error.value = ''
  notice.value = ''
}

function selectProfile(item?: LLMProfile) {
  void action('读取配置', async () => {
    profile.value = item ? { ...item } : blankProfile()
    showKey.value = false
    models.value = []
    if (item) profile.value = await services().ConfigService.GetLLMProfile(item.id)
    else profile.value.isDefault = !profiles.value.length
  })
}

function selectTemplate(item?: PromptTemplate) {
  template.value = item ? { ...item } : blankTemplate()
  if (!item) template.value.isDefault = !templates.value.length
  error.value = ''
  notice.value = ''
}

function setProtocol(event: Event) {
  const next = (event.target as HTMLSelectElement).value as Protocol
  if (!profile.value.baseUrl || defaultURL[profile.value.protocol] === profile.value.baseUrl) profile.value.baseUrl = defaultURL[next]
  profile.value.protocol = next
  models.value = []
}

function testProfile() {
  void action('测试连接', async () => {
    const result = await services().LLMService.TestConnection({ ...profile.value })
    notice.value = result ? `连接成功。模型回复「${result}」` : '连接成功。测试请求已收到响应，输出达到 Token 上限。'
  })
}

function listModels() {
  void action('读取模型', async () => {
    models.value = await services().LLMService.ListModels({ ...profile.value })
    notice.value = models.value.length ? `已读取 ${models.value.length} 个模型，可在模型名称下方选择。` : '接口未列出可选模型。可以直接输入模型名称。'
  })
}

function saveProfile() {
  void action('保存配置', async () => {
    profile.value = await services().ConfigService.SaveLLMProfile({ ...profile.value })
    profiles.value = await services().ConfigService.ListLLMProfiles()
    notice.value = '模型配置已保存。'
  })
}

function saveTemplate() {
  void action('保存模板', async () => {
    template.value = await services().ConfigService.SavePromptTemplate({ ...template.value })
    templates.value = await services().ConfigService.ListPromptTemplates()
    notice.value = '提示词模板已保存。'
  })
}

function deleteCurrent() {
  confirmDialog.value?.close()
  void action('删除配置', async () => {
    const config = services().ConfigService
    if (tab.value === 'profiles' && profile.value.id) {
      await config.DeleteLLMProfile(profile.value.id)
      profiles.value = await config.ListLLMProfiles()
      profile.value = profiles.value[0] ? await config.GetLLMProfile(profiles.value[0].id) : blankProfile()
      if (!profiles.value.length) profile.value.isDefault = true
      showKey.value = false
      models.value = []
    } else if (tab.value === 'prompts' && template.value.id) {
      await config.DeletePromptTemplate(template.value.id)
      templates.value = await config.ListPromptTemplates()
      selectTemplate(templates.value[0])
    }
    notice.value = '已删除。'
  })
}

async function putVariable(variable: string) {
  const input = promptEditor.value
  if (!input) return
  const start = input.selectionStart
  const end = input.selectionEnd
  const previous = template.value.userPromptTemplate
  template.value.userPromptTemplate = previous.slice(0, start) + variable + previous.slice(end)
  await nextTick()
  input.focus()
  input.setSelectionRange(start + variable.length, start + variable.length)
}

onMounted(() => {
  void action('加载设置', async () => {
    const config = services().ConfigService
    const [models, prompts] = await Promise.all([config.ListLLMProfiles(), config.ListPromptTemplates()])
    profiles.value = models
    templates.value = prompts
    selectTemplate(prompts[0])
    profile.value = models[0] ? { ...models[0] } : blankProfile()
    if (models[0]) profile.value = await config.GetLLMProfile(models[0].id)
    else profile.value.isDefault = true
  })
})
</script>

<template>
  <div class="page-wrap">
    <header class="mb-6"><h1 class="page-title">设置</h1><p class="muted mt-2">管理本地语音识别、诊断模型、提示词与存储位置。</p></header>
    <div class="grid items-start gap-5 md:grid-cols-[184px_minmax(0,1fr)]">
      <nav aria-label="设置菜单" class="surface grid gap-1 p-2">
        <button v-for="item in tabs" :key="item.id" type="button" class="settings-tab" :aria-current="item.id === tab ? 'page' : undefined" :disabled="!!busy" @click="changeTab(item.id)"><component :is="item.icon" :size="17" />{{ item.title }}</button>
      </nav>
      <div class="min-w-0 space-y-4">
        <p v-if="error && (tab === 'profiles' || tab === 'prompts')" class="notice-error" role="alert"><TriangleAlert :size="17" class="mt-0.5 shrink-0" />{{ error }}</p>
        <div v-if="busy && (tab === 'profiles' || tab === 'prompts')" class="notice-info" aria-live="polite"><LoaderCircle :size="17" class="mt-0.5 shrink-0 animate-spin" />{{ busy }}…</div>
        <ASRModels v-if="tab === 'asr'" />
        <RuntimeDependencies v-else-if="tab === 'runtime'" />
        <StorageSettings v-else-if="tab === 'storage'" />

        <template v-else-if="tab === 'profiles'">
          <p v-if="notice" class="notice-info" role="status"><CheckCircle2 :size="17" class="mt-0.5 shrink-0" />{{ notice }}</p>
          <section class="surface grid min-w-0 overflow-hidden lg:grid-cols-[180px_minmax(0,1fr)]">
            <div class="divider border-b p-3.5 lg:border-b-0 lg:border-r">
              <button type="button" class="btn w-full justify-start" :disabled="!!busy" @click="selectProfile()"><Plus :size="15" />新增配置</button>
              <div class="mt-2 grid gap-1">
                <button v-for="item in profiles" :key="item.id" type="button" class="settings-tab min-w-0 text-left" :aria-current="profile.id === item.id ? 'true' : undefined" :disabled="!!busy" @click="selectProfile(item)"><span class="truncate" :title="item.name">{{ item.name }}</span><span v-if="item.isDefault" class="pill pill-indigo px-1.5 py-0">默认</span></button>
              </div>
              <p v-if="!profiles.length" class="quiet mt-3 px-1 text-xs">尚无已保存的配置</p>
            </div>
            <form class="min-w-0 p-5 sm:p-6" @submit.prevent="saveProfile">
              <h2 class="mb-5 text-lg font-semibold">{{ profile.id ? '编辑模型配置' : '新增模型配置' }}</h2>
              <fieldset class="grid grid-cols-1 gap-x-4 gap-y-4 sm:grid-cols-2" :disabled="!!busy">
                <label class="form-label">配置名称<input v-model="profile.name" class="field" placeholder="例如 DeepSeek 官方" required></label>
                <label class="form-label">接口协议<select class="field" :value="profile.protocol" @change="setProtocol"><option v-for="(label, id) in protocolLabel" :key="id" :value="id">{{ label }}</option></select></label>
                <label class="form-label sm:col-span-2">Base URL<input v-model="profile.baseUrl" class="field number" type="url" placeholder="https://api.example.com/v1" required></label>
                <label class="form-label sm:col-span-2">API Key
                  <span class="flex gap-2"><input v-model="profile.apiKey" class="field number" :type="showKey ? 'text' : 'password'" spellcheck="false" autocomplete="new-password" placeholder="本机加密保存"><button type="button" class="btn px-2.5" :aria-label="showKey ? '隐藏 API Key' : '显示 API Key'" @click="showKey = !showKey"><EyeOff v-if="showKey" :size="17" /><Eye v-else :size="17" /></button></span>
                </label>
                <div class="grid gap-2 sm:col-span-2">
                  <label for="model-name" class="font-medium">模型名称</label>
                  <div class="flex gap-2"><input id="model-name" v-model="profile.modelName" class="field number" :placeholder="profile.protocol === 'openai_responses' ? '例如 gpt-4.1-mini' : '例如 deepseek-chat'" required><button type="button" class="btn" @click="listModels">拉取模型</button></div>
                  <select v-if="models.length" class="field" aria-label="选择已拉取的模型" :value="models.includes(profile.modelName) ? profile.modelName : ''" @change="profile.modelName = ($event.target as HTMLSelectElement).value"><option value="" disabled>选择模型</option><option v-for="name in models" :key="name" :value="name">{{ name }}</option></select>
                </div>
                <label class="form-label">最大上下文 Token<input v-model.number="profile.maxContextTokens" class="field number" type="number" min="2" step="1" required></label>
                <label class="form-label">最大输出 Token<input v-model.number="profile.maxOutputTokens" class="field number" type="number" min="1" step="1" required></label>
                <label class="form-label">滑动窗口段数 K<input v-model.number="profile.contextWindowSegments" class="field number" type="number" min="0" step="1" required></label>
                <label class="form-label">Temperature<input v-model.number="profile.temperature" class="field number" type="number" min="0" max="2" step="any" required></label>
                <p class="quiet text-xs leading-relaxed sm:col-span-2">上下文预算预留输出 Token，剩余空间优先保留本段和最近的前序原文。</p>
                <label class="flex items-center gap-2 sm:col-span-2"><input v-model="profile.isDefault" type="checkbox">设为默认配置</label>
                <div class="divider flex flex-wrap items-center gap-2 border-t pt-4 sm:col-span-2">
                  <button type="submit" class="btn-primary" :disabled="!!busy"><Save :size="16" />保存配置</button>
                  <button type="button" class="btn" :disabled="!!busy || !profile.modelName" @click="testProfile">测试连接</button>
                  <button v-if="profile.id" type="button" class="btn-ghost ml-auto hover:text-rose-500" @click="confirmDialog?.showModal()"><Trash2 :size="15" />删除</button>
                </div>
              </fieldset>
            </form>
          </section>
        </template>

        <template v-else>
          <p v-if="notice" class="notice-info" role="status"><CheckCircle2 :size="17" class="mt-0.5 shrink-0" />{{ notice }}</p>
          <section class="surface grid min-w-0 overflow-hidden lg:grid-cols-[180px_minmax(0,1fr)]">
            <div class="divider border-b p-3.5 lg:border-b-0 lg:border-r">
              <button type="button" class="btn w-full justify-start" :disabled="!!busy" @click="selectTemplate()"><Plus :size="15" />新增模板</button>
              <div class="mt-2 grid gap-1">
                <button v-for="item in templates" :key="item.id" type="button" class="settings-tab min-w-0 text-left" :aria-current="template.id === item.id ? 'true' : undefined" :disabled="!!busy" @click="selectTemplate(item)"><span class="truncate" :title="item.name">{{ item.name }}</span><span v-if="item.isDefault" class="pill pill-indigo px-1.5 py-0">默认</span></button>
              </div>
            </div>
            <form class="min-w-0 p-5 sm:p-6" @submit.prevent="saveTemplate">
              <h2 class="mb-5 text-lg font-semibold">{{ template.id ? '编辑提示词模板' : '新增提示词模板' }}</h2>
              <fieldset class="grid gap-4" :disabled="!!busy">
                <label class="form-label">模板名称<input v-model="template.name" class="field" placeholder="输入模板名称" required></label>
                <label class="form-label">System Prompt<textarea v-model="template.systemPrompt" class="field min-h-24 leading-relaxed" rows="4" spellcheck="false" required></textarea></label>
                <label class="form-label">User Prompt<textarea ref="promptEditor" v-model="template.userPromptTemplate" class="field min-h-32 leading-relaxed" rows="7" spellcheck="false" required></textarea></label>
                <div class="flex flex-wrap gap-2"><button v-for="variable in variables" :key="variable" type="button" class="pill pill-indigo number hover:underline" @click="putVariable(variable)">{{ variable }}</button></div>
                <label class="flex items-center gap-2"><input v-model="template.isDefault" type="checkbox">设为默认模板</label>
                <div class="divider flex justify-between gap-2 border-t pt-4">
                  <button type="submit" class="btn-primary" :disabled="!!busy"><Save :size="16" />保存模板</button>
                  <button v-if="template.id" type="button" class="btn-ghost hover:text-rose-500" @click="confirmDialog?.showModal()"><Trash2 :size="15" />删除</button>
                </div>
              </fieldset>
            </form>
          </section>
        </template>
      </div>
    </div>
    <dialog ref="confirmDialog" class="surface m-auto w-[min(400px,calc(100vw-32px))] p-6 text-[rgb(var(--text))] backdrop:bg-black/60">
      <h2 class="text-lg font-semibold">删除{{ tab === 'profiles' ? '模型配置' : '提示词模板' }}？</h2>
      <p class="muted mt-3 break-words">将删除「{{ tab === 'profiles' ? profile.name : template.name }}」。</p>
      <div class="mt-6 flex justify-end gap-2"><button type="button" class="btn" autofocus @click="confirmDialog?.close()">取消</button><button type="button" class="btn-danger" @click="deleteCurrent">删除</button></div>
    </dialog>
  </div>
</template>

<style scoped>
.settings-tab { display: flex; align-items: center; gap: 8px; border-radius: 8px; padding: 10px 9px; color: rgb(var(--muted)); font-size: 13px; }
.settings-tab:not(:disabled):hover { background: rgb(var(--raised)); }
.settings-tab[aria-current] { color: rgb(var(--accent-text)); background: rgb(var(--accent) / .13); font-weight: 600; }
fieldset:disabled :is(input,select,textarea) { opacity: .65; }
</style>
