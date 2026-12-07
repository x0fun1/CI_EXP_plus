<script setup lang="ts">
import { Monitor, Moon, Sun } from 'lucide-vue-next'

type Appearance = 'system' | 'light' | 'dark'

defineProps<{ appearance: Appearance; reduceTransparency: boolean }>()
const emit = defineEmits<{
  appearanceChange: [mode: Appearance]
  transparencyChange: [value: boolean]
}>()

const modes: { id: Appearance; label: string; description: string; icon: typeof Monitor }[] = [
  { id: 'system', label: '跟随系统', description: '随 Windows 或 macOS 的外观自动切换。', icon: Monitor },
  { id: 'light', label: '浅色', description: '始终使用浅色界面。', icon: Sun },
  { id: 'dark', label: '深色', description: '始终使用深色界面。', icon: Moon },
]
</script>

<template>
  <section class="surface appearance-panel" aria-labelledby="appearance-title">
    <div class="appearance-intro">
      <h2 id="appearance-title" class="type-section">界面外观</h2>
      <p class="muted type-caption">选择应用的明暗主题。系统选项会自动响应系统外观变化。</p>
    </div>

    <fieldset class="appearance-options">
      <legend class="appearance-legend">外观模式</legend>
      <button
        v-for="mode in modes"
        :key="mode.id"
        type="button"
        class="appearance-choice"
        :aria-pressed="appearance === mode.id"
        @click="emit('appearanceChange', mode.id)"
      >
        <span class="appearance-choice-icon"><component :is="mode.icon" :size="18" aria-hidden="true" /></span>
        <span class="appearance-choice-copy">
          <span class="appearance-choice-title">{{ mode.label }}</span>
          <span class="appearance-choice-description">{{ mode.description }}</span>
        </span>
        <span class="appearance-choice-indicator" aria-hidden="true"></span>
      </button>
    </fieldset>

    <label class="appearance-transparency">
      <span class="appearance-transparency-copy">
        <span class="appearance-choice-title">减少界面透明效果</span>
        <span class="appearance-choice-description">关闭侧栏和浮动操作栏的模糊效果。</span>
      </span>
      <input
        type="checkbox"
        :checked="reduceTransparency"
        aria-label="减少界面透明效果"
        @change="emit('transparencyChange', ($event.target as HTMLInputElement).checked)"
      >
    </label>
    <p class="appearance-note quiet type-caption">支持系统偏好的浏览器会自动减少透明度或增强对比度；其他平台可通过上方选项关闭透明效果。</p>
  </section>
</template>

<style scoped>
.appearance-panel { overflow: hidden; }
.appearance-intro { display: grid; gap: 5px; padding: 20px 20px 16px; }
.appearance-options { display: grid; gap: 8px; border: 0; padding: 0 12px 14px; }
.appearance-legend { padding: 0 8px 6px; color: rgb(var(--text-secondary)); font-size: var(--type-meta); font-weight: 600; }
.appearance-choice { display: flex; min-width: 0; min-height: 64px; align-items: center; gap: 12px; border: 1px solid rgb(var(--separator)); border-radius: 12px; padding: 10px 12px; text-align: left; transition: background-color 120ms ease, border-color 120ms ease; }
.appearance-choice:hover { background: rgb(var(--raised)); }
.appearance-choice[aria-pressed='true'] { border-color: rgb(var(--accent) / .6); background: rgb(var(--accent) / .06); }
.appearance-choice-icon { display: grid; width: 34px; height: 34px; flex: 0 0 34px; place-items: center; border-radius: 10px; background: rgb(var(--subtle)); color: rgb(var(--text-secondary)); }
.appearance-choice[aria-pressed='true'] .appearance-choice-icon { background: rgb(var(--accent) / .12); color: rgb(var(--accent-text)); }
.appearance-choice-copy, .appearance-transparency-copy { display: grid; min-width: 0; flex: 1; gap: 3px; }
.appearance-choice-title { color: rgb(var(--text-primary)); font-size: var(--type-body); font-weight: 600; }
.appearance-choice-description { color: rgb(var(--text-secondary)); font-size: var(--type-caption); line-height: 1.5; }
.appearance-choice-indicator { width: 16px; height: 16px; flex: 0 0 16px; border: 1.5px solid rgb(var(--text-tertiary)); border-radius: 50%; }
.appearance-choice[aria-pressed='true'] .appearance-choice-indicator { border: 5px solid rgb(var(--accent-solid)); }
.appearance-transparency { display: flex; min-height: 66px; align-items: center; gap: 20px; border-top: 1px solid rgb(var(--separator)); padding: 12px 20px; cursor: pointer; }
.appearance-note { margin: 0; border-top: 1px solid rgb(var(--separator)); padding: 12px 20px 15px; }
@media (prefers-reduced-motion: reduce) { .appearance-choice { transition: none; } }
</style>
