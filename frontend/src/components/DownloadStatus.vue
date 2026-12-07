<script setup lang="ts">
import { computed, useId } from 'vue'
import { CheckCircle2, LoaderCircle, TriangleAlert } from 'lucide-vue-next'
import { formatBytes } from '../api'

type Progress = { percent: number; downloadedBytes: number; totalBytes: number; bytesPerSecond: number }
const props = withDefaults(defineProps<{
  title: string
  description: string
  status: string
  tone?: 'neutral' | 'accent' | 'success' | 'warning' | 'danger'
  active?: boolean
  phaseLabel?: string
  progress?: Progress | null
  error?: string
}>(), { tone: 'neutral', active: false, phaseLabel: '正在准备下载…', progress: null, error: '' })

const headingId = useId()
const percent = computed(() => Math.max(0, Math.min(100, Number.isFinite(props.progress?.percent) ? props.progress!.percent : 0)))
const determinate = computed(() => !!props.progress && props.progress.totalBytes > 0)
const valueText = computed(() => determinate.value ? `${props.phaseLabel} ${Math.round(percent.value)}%` : props.phaseLabel)
</script>

<template>
  <article class="surface dependency-card" :aria-labelledby="headingId" :aria-busy="active">
    <header class="flex flex-wrap items-start justify-between gap-3">
      <div class="flex min-w-0 flex-1 items-start gap-3">
        <span v-if="$slots.icon" class="dependency-icon" aria-hidden="true"><slot name="icon" /></span>
        <div class="min-w-0">
          <h3 :id="headingId" class="type-section break-words">{{ title }}</h3>
          <p class="muted mt-1.5 text-sm leading-relaxed">{{ description }}</p>
        </div>
      </div>
      <div class="flex flex-wrap items-center gap-1.5">
        <span class="pill dependency-status" :class="`dependency-status--${tone}`">
          <LoaderCircle v-if="active" :size="13" class="animate-spin" aria-hidden="true" />
          <CheckCircle2 v-else-if="tone === 'success'" :size="13" aria-hidden="true" />
          <TriangleAlert v-else-if="tone === 'danger' || tone === 'warning'" :size="13" aria-hidden="true" />
          {{ status }}
        </span>
        <slot name="badges" />
      </div>
    </header>

    <div v-if="$slots.details" class="dependency-details"><slot name="details" /></div>
    <p v-if="error" class="notice-error" role="alert"><TriangleAlert :size="16" class="mt-0.5 shrink-0" aria-hidden="true" /><span class="min-w-0 [overflow-wrap:anywhere]">{{ error }}</span></p>

    <div v-if="active" class="space-y-2.5">
      <div class="flex flex-wrap items-center justify-between gap-2 text-sm">
        <span class="font-medium" role="status">{{ phaseLabel }}</span>
        <span v-if="determinate" class="number quiet">{{ Math.round(percent) }}%</span>
      </div>
      <div class="progress-track" :class="{ 'dependency-progress-pending': !determinate }" role="progressbar" :aria-label="`${title}安装进度`" :aria-valuemin="0" :aria-valuemax="100" :aria-valuenow="determinate ? Math.round(percent) : undefined" :aria-valuetext="valueText">
        <div class="progress-fill" :style="{ width: determinate ? `${percent}%` : '32%' }"></div>
      </div>
      <p v-if="progress" class="quiet number type-caption flex flex-wrap items-center gap-x-3 gap-y-1">
        <span>{{ formatBytes(progress.downloadedBytes) }}<template v-if="progress.totalBytes > 0"> / {{ formatBytes(progress.totalBytes) }}</template></span>
        <span v-if="progress.bytesPerSecond > 0">{{ formatBytes(progress.bytesPerSecond) }}/s</span>
      </p>
    </div>

    <footer v-if="$slots.actions" class="divider flex flex-wrap items-center gap-2 border-t pt-4" :aria-label="`${title}操作`"><slot name="actions" /></footer>
  </article>
</template>

<style scoped>
.dependency-card { display: grid; min-width: 0; gap: 18px; padding: 20px; }
.dependency-icon { display: flex; width: 36px; height: 36px; flex-shrink: 0; align-items: center; justify-content: center; border-radius: 10px; color: rgb(var(--accent-text)); background: rgb(var(--accent) / .1); }
.dependency-details { min-width: 0; color: rgb(var(--muted)); font-size: var(--type-body); line-height: 1.65; }
.dependency-status--accent { background: rgb(var(--accent) / .11); color: rgb(var(--accent-text)); }
.dependency-status--success { background: rgb(var(--positive) / .1); color: rgb(var(--positive)); }
.dependency-status--warning { background: rgb(var(--warning) / .1); color: rgb(var(--warning)); }
.dependency-status--danger { background: rgb(var(--danger) / .1); color: rgb(var(--danger)); }
.dependency-progress-pending .progress-fill { animation: pending-download 1.6s ease-in-out infinite alternate; }
@keyframes pending-download { from { transform: translateX(0); } to { transform: translateX(212%); } }
@media (min-width: 640px) { .dependency-card { padding: 24px; } }
@media (prefers-reduced-motion: reduce) { .dependency-progress-pending .progress-fill { animation: none; } }
</style>
