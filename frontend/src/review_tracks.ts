import type { ASRState, Segment } from './api'

export const asrLabel: Record<ASRState, string> = {
  pending: '待识别', processing: '识别中', done: '已识别', failed: '识别失败',
}

export const reviewTrackKinds = ['source', 'target'] as const
export type ReviewTrackKind = typeof reviewTrackKinds[number]
export const reviewTrackLabel: Record<ReviewTrackKind, string> = { source: '原文', target: '译文' }

export function reviewTrackText(segment: Pick<Segment, 'sourceText' | 'targetText'>, kind: ReviewTrackKind): string {
  return kind === 'source' ? segment.sourceText : segment.targetText
}

export function reviewTrackTranscript(segment: Pick<Segment, 'sourceText' | 'targetText' | 'asrStatus'>, kind: ReviewTrackKind): string {
  return reviewTrackText(segment, kind) || (segment.asrStatus === 'done' ? '未识别到语音' : asrLabel[segment.asrStatus])
}

export function reviewTrackBounds(segment: Pick<Segment, 'sourceStartMs' | 'sourceEndMs' | 'targetDurationMs'>, kind: ReviewTrackKind): [number, number] {
  return kind === 'source' ? [segment.sourceStartMs, segment.sourceEndMs] : [0, segment.targetDurationMs]
}
