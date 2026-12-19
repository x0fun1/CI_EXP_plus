export type SessionStatus = 'draft' | 'practicing' | 'completed'
export type PracticeMode = 'consecutive' | 'simultaneous'
export type ListeningMode = 'stereo' | 'source' | 'target'
export const practiceLabel = { consecutive: '交传', simultaneous: '同传' } as const
export type ASRState = 'pending' | 'processing' | 'done' | 'failed'
export type Protocol = 'openai' | 'openai_responses' | 'anthropic' | 'gemini' | 'ollama'

export interface Session {
  id: string
  practiceMode: PracticeMode
  materialId: string
  title: string
  mediaPath: string
  mediaType: 'audio' | 'video'
  durationMs: number
  status: SessionStatus
  createdAt: string
  updatedAt: string
}

export interface SessionSummary extends Session { segmentCount: number; savedEndMs: number }
export interface RecordingDraft { id: string; start: number; end: number; parts: number; samples: number }

export interface Material {
  id: string
  name: string
  mediaPath: string
  mediaType: 'audio' | 'video'
  durationMs: number
  sizeBytes: number
  folderId: string
  isDeleted: boolean
  deletedAt: string | null
  createdAt: string
}

export interface MaterialFolder {
  id: string
  name: string
  parentId: string
  isDeleted: boolean
  deletedAt: string | null
  createdAt: string
  materialCount: number
  sizeBytes: number
}

export interface MaterialTrash {
  folders: MaterialFolder[]
  materials: Material[]
}

export interface MaterialListing extends MaterialTrash {
  activity?: Record<string, { count: number; last: string }>
  folder: MaterialFolder | null
  trashCount: number
}

export interface StorageInfo {
  dataDir: string
  libraryDir: string
  defaultLibraryDir: string
  isDefaultLibrary: boolean
  libraryBytes: number
  cleanupWarning?: string
}

export interface Segment {
  id: string
  sessionId: string
  seqIndex: number
  sourceStartMs: number
  sourceEndMs: number
  sourceText: string
  targetAudioPath: string
  targetDurationMs: number
  targetText: string
  asrStatus: ASRState
  aiFeedbackJson: string
  createdAt: string
}

export interface LLMProfile {
  id: string
  name: string
  protocol: Protocol
  baseUrl: string
  apiKey: string
  modelName: string
  maxContextTokens: number
  contextWindowSegments: number
  temperature: number
  maxOutputTokens: number
  isDefault: boolean
}

export interface PromptTemplate {
  id: string
  name: string
  systemPrompt: string
  userPromptTemplate: string
  isDefault: boolean
}

export type ASRModelStatus = 'not_installed' | 'downloading' | 'extracting' | 'ready' | 'error'
export type ASRDownloadSource = 'default' | 'mirror'

export interface ASRDownloadProgress {
  modelId: string
  phase: Exclude<ASRModelStatus, 'not_installed'>
  downloadedBytes: number
  totalBytes: number
  percent: number
  bytesPerSecond: number
  errorMsg: string
}

export interface ASRModelInfo {
  id: string
  name: string
  description: string
  status: ASRModelStatus
  isActive: boolean
  modelDir: string
  errorMsg: string
  progress: ASRDownloadProgress | null
}

export interface RuntimeDependencyProgress {
  phase: 'downloading' | 'extracting' | 'ready' | 'error' | 'canceled'
  downloadedBytes: number
  totalBytes: number
  percent: number
  bytesPerSecond: number
  errorMsg: string
}

export interface RuntimeDependencyInfo {
  status: 'ready' | 'missing' | 'downloading' | 'extracting' | 'error' | 'unsupported'
  version: string
  ffmpegPath: string
  ffprobePath: string
  source: 'managed' | 'PATH' | 'mixed' | ''
  platform: string
  supported: boolean
  canDownload: boolean
  errorMsg: string
  progress: RuntimeDependencyProgress | null
}

export type ReviewStage = 'idle' | 'merging_audio' | 'awaiting_model' | 'transcribing' | 'completed' | 'error' | 'canceled'

export interface ReviewProgress {
  sessionId: string
  stage: ReviewStage
  modelId: string
  modelName: string
  completedSegments: number
  totalSegments: number
  percent: number
  mergedAudioPath: string
  errorMsg: string
}

export interface FeedbackIssue {
  sourceSnippet: string
  targetSnippet: string
  explanation: string
}

export interface AIFeedback {
  score: number
  omissions: FeedbackIssue[]
  mistranslations: FeedbackIssue[]
  deliverySuggestions: string[]
  referenceTranslation: string
}

interface Services {
  SessionService: {
    PickMedia(): Promise<string>
    CreateSessionInMode(path: string, mode: PracticeMode): Promise<Session>
    CreateSessionFromMaterialInMode(materialID: string, mode: PracticeMode): Promise<Session>
    RestartPracticeInMode(sessionID: string, mode: PracticeMode): Promise<Session>
    SetDraftPracticeMode(sessionID: string, mode: PracticeMode): Promise<Session>
    ListSessions(): Promise<SessionSummary[]>
    ListMaterialSessions(materialID: string): Promise<SessionSummary[]>
    DeleteSession(id: string): Promise<void>
    FinishSession(id: string): Promise<Session>
    Waveform(id: string): Promise<number[]>
    CancelWaveform(id: string): Promise<void>
    SourceURL(id: string): Promise<string>
    CompatibleSource(id: string): Promise<string>
  }
  MaterialService: {
    PickMediaFiles(): Promise<string[]>
    ImportMaterial(path: string, folderID: string): Promise<Material>
    CreateFolder(name: string): Promise<MaterialFolder>
    CreateFolderInFolder(name: string, parentFolderID: string): Promise<MaterialFolder>
    RenameFolder(id: string, newName: string): Promise<MaterialFolder>
    ListMaterialsAndFolders(folderID: string): Promise<MaterialListing>
    ListFolderTree(): Promise<MaterialFolder[]>
    MaterialSortOrder(): Promise<'asc' | 'desc'>
    SetMaterialSortOrder(direction: 'asc' | 'desc'): Promise<void>
    MoveMaterialToFolder(materialID: string, targetFolderID: string): Promise<void>
    MoveMaterials(materialIDs: string[], targetFolderID: string): Promise<void>
    SoftDeleteMaterial(id: string): Promise<void>
    SoftDeleteFolder(id: string): Promise<void>
    SoftDeleteAllMaterials(): Promise<void>
    ListTrash(): Promise<MaterialTrash>
    RestoreMaterial(id: string): Promise<void>
    RestoreFolder(id: string): Promise<void>
    PermanentDeleteMaterial(id: string): Promise<void>
    PermanentDeleteFolder(id: string): Promise<void>
    EmptyTrash(): Promise<void>
  }
  StorageService: {
    GetStorageInfo(): Promise<StorageInfo>
    OpenLibraryFolder(): Promise<void>
    OpenDataFolder(): Promise<void>
    PickLibraryFolder(): Promise<string>
    ChangeLibraryPath(newPath: string): Promise<StorageInfo>
    ResetLibraryPathToDefault(): Promise<StorageInfo>
  }
  SegmentService: {
    ListSegments(sessionID: string): Promise<Segment[]>
    GetCuePoints(sessionID: string): Promise<number[]>
    SetCuePoints(sessionID: string, times: number[]): Promise<number[]>
    AutoGenerateCuePoints(sessionID: string): Promise<number[]>
    AutoMarkCuePoints(sessionID: string): Promise<number[]>
    CancelAutoMarkCuePoints(sessionID: string): Promise<void>
    SaveRecording(sessionID: string, start: number, end: number, wav: string): Promise<Segment>
    SaveSimultaneousRecording(sessionID: string, start: number, end: number, wav: string): Promise<Segment>
    SetCapturePending(pending: boolean): Promise<void>
    GetRecordingDraft(sessionID: string): Promise<RecordingDraft | null>
    AppendRecordingPart(sessionID: string, id: string, start: number, end: number, part: number, wav: string): Promise<void>
    FinishRecordingParts(sessionID: string, id: string, parts: number): Promise<Segment>
    DiscardRecordingParts(sessionID: string, id: string): Promise<void>
    RecordingURL(id: string): Promise<string>
  }
  ASRModelManager: {
    ListASRModels(): Promise<ASRModelInfo[]>
    DownloadAndEnableASRModel(id: string, mirror: ASRDownloadSource): Promise<void>
    CancelASRModelDownload(id: string): Promise<void>
    SetActiveASRModel(id: string): Promise<void>
    DeleteASRModel(id: string): Promise<void>
  }
  RuntimeDependencyService: {
    GetFFmpegInfo(): Promise<RuntimeDependencyInfo>
    DownloadFFmpeg(): Promise<void>
    CancelFFmpegDownload(): Promise<void>
  }
  ReviewService: {
    SimultaneousURL(sessionID: string, kind: ListeningMode): Promise<string>
    ProcessSessionForReview(sessionID: string): Promise<void>
    GetReviewProgress(sessionID: string): Promise<ReviewProgress>
    CancelReviewProcessing(): Promise<void>
  }
  ConfigService: {
    ListLLMProfiles(): Promise<LLMProfile[]>
    GetLLMProfile(id: string): Promise<LLMProfile>
    SaveLLMProfile(profile: LLMProfile): Promise<LLMProfile>
    DeleteLLMProfile(id: string): Promise<void>
    ListPromptTemplates(): Promise<PromptTemplate[]>
    SavePromptTemplate(template: PromptTemplate): Promise<PromptTemplate>
    DeletePromptTemplate(id: string): Promise<void>
  }
  LLMService: {
    ListModels(profile: LLMProfile): Promise<string[]>
    TestConnection(profile: LLMProfile): Promise<string>
    AnalyzeSegment(segmentID: string, profileID: string, templateID: string): Promise<Segment>
  }
  ExportService: {
    ExportAudio(sessionID: string, format: 'mp3'): Promise<string>
    ExportMarkdown(sessionID: string): Promise<string>
    ExportMergedAudio(sessionID: string): Promise<string>
    ExportSimultaneousAudio(sessionID: string, layout: 'stereo' | 'split'): Promise<string>
  }
}

declare global {
  interface Window {
    go: { service: Services }
    runtime: {
      EventsOn<T>(event: string, callback: (data: T) => void): () => void
      OnFileDrop(callback: (x: number, y: number, paths: string[]) => void, useDropTarget: boolean): void
      OnFileDropOff(): void
      WindowSetDarkTheme(): void
      WindowSetLightTheme(): void
      Quit(): void
    }
  }
}

export function services(): Services {
  if (!window.go?.service) throw new Error('请从 Wails 桌面应用打开口译练习室。')
  return window.go.service
}

const reviewStarts = new Set<Promise<void>>()

export async function startReviewProcessing(sessionID: string) {
  const request = services().ReviewService.ProcessSessionForReview(sessionID)
  reviewStarts.add(request)
  try { await request }
  finally { reviewStarts.delete(request) }
}

export async function cancelReviewBeforePractice() {
  await Promise.allSettled(reviewStarts)
  await services().ReviewService.CancelReviewProcessing()
}

export const sessionLabel: Record<SessionStatus, string> = {
  draft: '待开始', practicing: '练习中', completed: '已完成',
}

export const protocolLabel: Record<Protocol, string> = {
  openai: 'OpenAI 兼容', openai_responses: 'OpenAI Responses',
  anthropic: 'Anthropic', gemini: 'Google Gemini', ollama: 'Ollama',
}

export function errorText(error: unknown) {
  return error instanceof Error ? error.message : String(error)
}

export function isMissingFFmpeg(error: string | undefined) {
  return !!error && error.includes('[FFMPEG_MISSING]')
}

export function displayError(error: string) {
  return error.replace('[FFMPEG_MISSING] ', '')
}

export function openRuntimeDependencySettings() {
  window.dispatchEvent(new CustomEvent('ci-trainer:open-runtime-settings'))
}

const byteUnits = ['B', 'KB', 'MB', 'GB', 'TB']
const byteFormat = new Intl.NumberFormat('zh-CN', { maximumFractionDigits: 1 })

export function formatBytes(bytes: number, groupSmall = false): string {
  if (bytes < 1024) return `${groupSmall ? byteFormat.format(bytes) : Math.max(0, bytes)} B`
  const unit = Math.min(byteUnits.length - 1, Math.floor(Math.log(bytes) / Math.log(1024)))
  return `${byteFormat.format(bytes / 1024 ** unit)} ${byteUnits[unit]}`
}

export function clock(ms: number, fractions = false) {
  const seconds = Math.floor(Math.max(0, ms) / 1000)
  const part = (value: number) => String(value).padStart(2, '0')
  const hours = seconds >= 3600 ? `${part(Math.floor(seconds / 3600))}:` : ''
  const centis = fractions ? `.${part(Math.floor(Math.max(0, ms) % 1000 / 10))}` : ''
  return `${hours}${part(Math.floor(seconds / 60) % 60)}:${part(seconds % 60)}${centis}`
}

export function mergeSegment(segments: Segment[], current: Segment) {
  return [...segments.filter(segment => segment.id !== current.id), current].sort((a, b) => a.seqIndex - b.seqIndex)
}
