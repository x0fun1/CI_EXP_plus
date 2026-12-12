<script setup lang="ts">
import { ArrowUpFromLine, FolderOpen, LoaderCircle } from 'lucide-vue-next'
import { practiceLabel, type PracticeMode } from '../api'

defineProps<{ busy: boolean; practiceMode: PracticeMode }>()
defineEmits<{ browse: [] }>()
</script>

<template>
  <div class="dropzone import-zone flex min-h-[234px] flex-col items-center justify-center gap-4 rounded-2xl border border-dashed px-5 py-8 text-center">
    <div class="import-icon flex h-12 w-12 items-center justify-center rounded-xl accent">
      <LoaderCircle v-if="busy" :size="23" class="animate-spin" />
      <ArrowUpFromLine v-else :size="23" :stroke-width="1.8" />
    </div>
    <div>
      <h2 class="text-lg font-semibold tracking-tight">{{ busy ? '正在导入素材' : '新建' + practiceLabel[practiceMode] + '练习' }}</h2>
      <p v-if="!busy" class="muted mt-1.5">将音频或视频拖到这里，或从电脑中选择。{{ practiceMode === 'simultaneous' ? '开始后边听边录。' : '' }}</p>
    </div>
    <button type="button" class="btn-primary" :disabled="busy" @click="$emit('browse')">
      <FolderOpen :size="16" />选择文件
    </button>
    <p class="quiet text-xs">支持 MP3、WAV、M4A、FLAC、MP4、MOV、MKV、AVI、WebM 等常用格式</p>
  </div>
</template>

<style scoped>
.import-zone {
  border-color: rgb(var(--separator));
  background: rgb(var(--bg-surface));
}
.import-icon { background: rgb(var(--accent) / .08); border: 1px solid rgb(var(--accent) / .16); }
</style>
