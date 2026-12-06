import type { Material } from './api'

export const materialDragType = 'application/x-ci-trainer-material'
export const trashRetentionDays = 7
const dayMs = 24 * 60 * 60 * 1000

export function allowsMaterialDrop(
  dragged: Pick<Material, 'id' | 'folderId'> | undefined,
  targetFolderID: string,
  activeFolderIDs: ReadonlySet<string>,
  types: readonly string[],
  blocked: boolean,
  payload?: string,
): boolean {
  if (blocked || !dragged?.id || dragged.folderId === targetFolderID || !types.includes(materialDragType)) return false
  if (targetFolderID !== '' && !activeFolderIDs.has(targetFolderID)) return false
  return payload === undefined || payload === dragged.id
}

export function trashDaysRemaining(deletedAt: number | null, now: number): number | null {
  if (deletedAt === null || !Number.isFinite(deletedAt) || !Number.isFinite(now)) return null
  return Math.max(0, Math.ceil((deletedAt + trashRetentionDays * dayMs - now) / dayMs))
}
