<script setup lang="ts">
import { computed } from 'vue'
import { Settings2, TriangleAlert } from 'lucide-vue-next'
import { displayError, isMissingFFmpeg, openRuntimeDependencySettings } from '../api'

const props = withDefaults(defineProps<{ message?: string; onlyFFmpeg?: boolean }>(), { onlyFFmpeg: false })
const missing = computed(() => isMissingFFmpeg(props.message))
const visible = computed(() => !!props.message && (!props.onlyFFmpeg || missing.value))
</script>

<template>
  <div v-if="visible" class="notice-error flex flex-wrap items-center gap-2" role="alert">
    <TriangleAlert :size="17" class="shrink-0" />
    <span class="min-w-0 flex-1 whitespace-pre-line break-words">{{ displayError(props.message ?? '') }}</span>
    <button v-if="missing" type="button" class="btn shrink-0" @click="openRuntimeDependencySettings()">
      <Settings2 :size="15" />打开 FFmpeg 依赖设置
    </button>
  </div>
</template>
