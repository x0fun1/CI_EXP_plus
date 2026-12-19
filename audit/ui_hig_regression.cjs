// Run with Playwright CLI: run-code --filename audit/ui_hig_regression.cjs
// Synthetic Wails services and local-only UI; no media, microphone or network access.
async (page) => {
  const origin = 'http://127.0.0.1:5192'
  page.setDefaultTimeout(8000)
  const createdAt = '2026-12-01T08:00:00Z'
  const session = {
    id: 'hig-session', materialId: 'hig-audio', title: '示例交传练习', mediaPath: 'synthetic.wav', mediaType: 'audio',
    durationMs: 12000, status: 'completed', segmentCount: 2, createdAt, updatedAt: createdAt,
  }
  const folder = { id: 'folder-a', name: 'CATTI 二口真题', parentId: '', isDeleted: false, deletedAt: null, createdAt, materialCount: 1, sizeBytes: 4096 }
  const material = { id: 'hig-audio', name: '年度经济论坛.mp3', mediaPath: 'synthetic.wav', mediaType: 'audio', durationMs: 12000, sizeBytes: 2048, folderId: '', isDeleted: false, deletedAt: null, createdAt }
  const trashMaterial = { ...material, id: 'trash-audio', name: '已删除演讲.mp3', isDeleted: true, deletedAt: new Date(Date.now() - 2 * 86400000).toISOString() }
  const sourceText = '各位来宾，今天我们将讨论如何在快速变化的国际环境中加强合作。'
  const segment = (id, seqIndex, start, end) => ({
    id, sessionId: session.id, seqIndex, sourceStartMs: start, sourceEndMs: end, sourceText,
    targetAudioPath: 'synthetic.wav', targetDurationMs: 1200, targetText: '各位来宾，今天我们讨论如何加强合作。',
    asrStatus: 'done', aiFeedbackJson: JSON.stringify({ score: 84, omissions: [{ sourceSnippet: '快速变化的国际环境', targetSnippet: '', explanation: '遗漏了重要语境。' }], mistranslations: [], deliverySuggestions: ['句尾可以稍作停顿。'], referenceTranslation: 'Distinguished guests, today we will discuss how to deepen cooperation amid a rapidly changing international environment.' }), createdAt,
  })
  const tree = [folder]
  const segments = [segment('seg-1', 1, 0, 6000), segment('seg-2', 2, 6000, 12000)]
  await page.setViewportSize({ width: 1280, height: 880 })
  await page.context().addInitScript(({ origin, session, folder, material, trashMaterial, tree, segments }) => {
    if (location.origin !== origin) return
    localStorage.setItem('theme', 'light')
    localStorage.setItem('beep', 'off')
    localStorage.setItem('settings-tab', 'asr')
    const state = window.uiHigState = { deleted: [], moved: [], sort: 'asc', activeMode: 'light' }
    const subscriptions = new Map()
    state.emit = (event, data) => { for (const callback of subscriptions.get(event) ?? []) callback(data) }
    function silentWav(milliseconds) {
      const rate = 8000
      const bytes = new ArrayBuffer(44 + milliseconds * rate / 500)
      const view = new DataView(bytes)
      for (const [offset, tag] of [[0, 'RIFF'], [8, 'WAVE'], [12, 'fmt '], [36, 'data']]) for (let i = 0; i < tag.length; i++) view.setUint8(offset + i, tag.charCodeAt(i))
      view.setUint32(4, bytes.byteLength - 8, true); view.setUint32(16, 16, true)
      view.setUint16(20, 1, true); view.setUint16(22, 1, true)
      view.setUint32(24, rate, true); view.setUint32(28, rate * 2, true)
      view.setUint16(32, 2, true); view.setUint16(34, 16, true)
      view.setUint32(40, bytes.byteLength - 44, true)
      return URL.createObjectURL(new Blob([bytes], { type: 'audio/wav' }))
    }
    const source = silentWav(12000), target = silentWav(1200)
    window.go = { service: {
      SessionService: {
        CancelWaveform: async () => {},
        ListSessions: async () => location.search.includes('ui-hig-empty=1') ? [] : [session],
        DeleteSession: async () => {},
        CreateSessionFromMaterialInMode: async (_id, practiceMode) => ({ ...session, practiceMode, id: 'fresh-session', status: 'draft', segmentCount: 0 }),
        RestartPracticeInMode: async (_id, practiceMode) => ({ ...session, practiceMode, id: 'fresh-session', status: 'draft', segmentCount: 0 }),
        ListMaterialsAndFolders: async () => ({ folder: null, folders: tree, materials: [material], trashCount: 1 }),
        PickMedia: async () => '',
        CreateSessionInMode: async (_path, practiceMode) => ({ ...session, practiceMode }),
        Waveform: async () => Array.from({ length: 500 }, (_, index) => Math.sin(index / 4) * .6),
        SourceURL: async () => source, CompatibleSource: async () => source,
      },
      MaterialService: {
        PickMediaFiles: async () => [], ImportMaterial: async () => material,
        CreateFolder: async name => ({ ...folder, id: 'folder-new', name }),
        CreateFolderInFolder: async name => ({ ...folder, id: 'folder-new', name }),
        RenameFolder: async (id, name) => ({ ...folder, id, name }),
        ListMaterialsAndFolders: async id => id ? ({ folder, folders: [], materials: [], trashCount: 1 }) : ({ folder: null, folders: tree, materials: [material], trashCount: 1 }),
        ListFolderTree: async () => tree,
        MaterialSortOrder: async () => state.sort,
        SetMaterialSortOrder: async value => { state.sort = value },
        MoveMaterialToFolder: async (id, target) => { state.moved.push([id, target]) },
        MoveMaterials: async (ids, target) => { state.moved.push([ids, target]) },
        SoftDeleteMaterial: async id => { state.deleted.push(id) },
        SoftDeleteFolder: async id => { state.deleted.push(id) },
        SoftDeleteAllMaterials: async () => {},
        ListTrash: async () => ({ folders: [], materials: [trashMaterial] }),
        RestoreMaterial: async () => {}, RestoreFolder: async () => {},
        PermanentDeleteMaterial: async () => {}, PermanentDeleteFolder: async () => {}, EmptyTrash: async () => {},
      },
      StorageService: {
        GetStorageInfo: async () => ({ dataDir: 'C:/Users/test/AppData/CITrainer', libraryDir: 'C:/Users/test/AppData/CITrainer/materials', defaultLibraryDir: 'C:/Users/test/AppData/CITrainer/materials', isDefaultLibrary: true, libraryBytes: 4096 }),
        OpenLibraryFolder: async () => {}, OpenDataFolder: async () => {}, PickLibraryFolder: async () => '', ChangeLibraryPath: async () => ({}), ResetLibraryPathToDefault: async () => ({}),
      },
      SegmentService: {
        SetCapturePending: async () => {}, GetRecordingDraft: async () => null,
        ListSegments: async id => id === 'fresh-session' ? [] : segments, GetCuePoints: async () => [4000, 8000], SetCuePoints: async (_id, points) => points,
        SaveRecording: async () => segments[0], RecordingURL: async () => target,
      },
      ASRModelManager: { ListASRModels: async () => [{ id: 'sensevoice', name: 'SenseVoice-Small', description: '离线语音识别', status: 'ready', isActive: true, modelDir: 'models/sensevoice', errorMsg: '', progress: null }], DownloadAndEnableASRModel: async () => {}, CancelASRModelDownload: async () => {}, SetActiveASRModel: async () => {}, DeleteASRModel: async () => {} },
      RuntimeDependencyService: { GetFFmpegInfo: async () => ({ status: 'ready', version: '7.1', ffmpegPath: 'ffmpeg', ffprobePath: 'ffprobe', source: 'managed', platform: 'windows/amd64', supported: true, canDownload: true, errorMsg: '', progress: null }), DownloadFFmpeg: async () => {}, CancelFFmpegDownload: async () => {} },
      ConfigService: { ListLLMProfiles: async () => [], GetLLMProfile: async () => ({}), SaveLLMProfile: async item => item, DeleteLLMProfile: async () => {}, ListPromptTemplates: async () => [], SavePromptTemplate: async item => item, DeletePromptTemplate: async () => {} },
      LLMService: { ListModels: async () => [], TestConnection: async () => 'ok', AnalyzeSegment: async () => segments[0] },
      ReviewService: { ProcessSessionForReview: async () => {}, GetReviewProgress: async () => ({ sessionId: session.id, stage: 'completed', modelId: 'sensevoice', modelName: 'SenseVoice-Small', completedSegments: 2, totalSegments: 2, percent: 100, mergedAudioPath: 'merged.mp3', errorMsg: '' }), CancelReviewProcessing: async () => {} },
      ExportService: { ExportAudio: async () => '', ExportMarkdown: async () => '', ExportMergedAudio: async () => '' },
    } }
    window.runtime = {
      EventsOn: (event, callback) => {
        const list = subscriptions.get(event) ?? new Set()
        list.add(callback); subscriptions.set(event, list)
        return () => list.delete(callback)
      }, OnFileDrop() {}, OnFileDropOff() {}, WindowSetDarkTheme() {}, WindowSetLightTheme() {},
      EventsEmit() {},
    }
  }, { origin, session, folder, material, trashMaterial, tree, segments })

  const results = []
  const assert = (condition, message) => { if (!condition) throw new Error(message) }
  const button = name => page.getByRole('button', { name, exact: true })
  const gotoApp = async (url = origin) => { await page.goto(url); await page.getByRole('heading', { name: '练习工作台' }).waitFor() }
  const noOverflow = async label => {
    const sizes = await page.evaluate(() => ({ client: document.documentElement.clientWidth, scroll: document.documentElement.scrollWidth }))
    assert(sizes.scroll <= sizes.client + 1, `${label} has horizontal page overflow: ${JSON.stringify(sizes)}`)
    return sizes
  }
  const check = async (name, run) => {
    try { results.push({ name, pass: true, evidence: await run() }) }
    catch (error) { results.push({ name, pass: false, evidence: { message: error.message, url: page.url() } }) }
  }

  await check('Dashboard empty/library entry and responsive widths', async () => {
    await gotoApp(`${origin}/?ui-hig-empty=1`)
    assert(await button('导入首个素材').isVisible(), 'Dashboard empty state does not provide the first import action')
    const measurements = []
    for (const [width, height] of [[1280, 880], [1024, 768], [680, 720], [420, 820]]) {
      await page.setViewportSize({ width, height })
      measurements.push({ width, ...(await noOverflow(`Dashboard at ${width}px`)) })
    }
    return measurements
  })

  await check('Appearance controls follow system/light/dark and reduced transparency', async () => {
    await page.setViewportSize({ width: 1280, height: 880 })
    await gotoApp()
    await button('设置').click()
    await button('外观').click()
    await page.locator('.appearance-choice').filter({ hasText: '深色' }).click()
    assert(await page.locator('html').evaluate(el => el.classList.contains('dark')), 'Dark option did not switch app tokens')
    await page.locator('.appearance-choice').filter({ hasText: '浅色' }).click()
    assert(!(await page.locator('html').evaluate(el => el.classList.contains('dark'))), 'Light option did not switch app tokens')
    const reduce = page.getByRole('checkbox', { name: '减少界面透明效果' })
    await reduce.check()
    assert(await page.locator('html').getAttribute('data-transparency') === 'reduce', 'Transparency control did not enable opaque functional layers')
    await reduce.uncheck()
    await page.locator('.appearance-choice').filter({ hasText: '跟随系统' }).click()
    return await page.locator('html').evaluate(el => ({ appearance: el.className, transparency: el.getAttribute('data-transparency'), sidebar: getComputedStyle(document.querySelector('.functional-sidebar')).backdropFilter }))
  })

  await check('Material sorting, folder movement dialog and focus return', async () => {
    await gotoApp()
    await button('素材库').click()
    await page.getByRole('heading', { name: '素材库' }).waitFor()
    await page.getByRole('button', { name: '按名称升序排列，切换为降序' }).click()
    await button('新建文件夹').click()
    const dialog = page.getByRole('dialog')
    await dialog.waitFor({ state: 'visible' })
    const focusInDialog = await page.evaluate(() => document.activeElement?.tagName)
    await page.keyboard.press('Escape')
    await dialog.waitFor({ state: 'hidden' })
    const focusReturned = await button('新建文件夹').evaluate(el => el === document.activeElement)
    await button('移动素材 年度经济论坛.mp3 到文件夹').click()
    await dialog.waitFor({ state: 'visible' })
    assert(await dialog.getByRole('button', { name: '移动', exact: true }).isVisible(), 'Move dialog has no explicit move action')
    await page.keyboard.press('Escape')
    await dialog.waitFor({ state: 'hidden' })
    return { focusInDialog, focusReturned, moveCanBeCancelled: true }
  })

  await check('Library filtering, view preference, context menu and clear confirmation', async () => {
    await page.setViewportSize({ width: 860, height: 660 })
    await gotoApp()
    await button('素材库').click()
    await button('列表视图').click()
    await page.reload()
    await button('素材库').click()
    assert(await button('列表视图').getAttribute('aria-pressed') === 'true', 'List preference lost')
    await page.keyboard.press('Control+f')
    const search = page.getByRole('searchbox', { name: '搜索当前目录' })
    assert(await search.evaluate(el => el === document.activeElement), 'Find did not focus library search')
    await search.fill('无匹配项')
    await button('清除搜索').waitFor()
    await search.fill('经济')
    const file = page.getByRole('heading', { name: material.name })
    await file.click({ button: 'right' })
    await button('练习记录与对比').waitFor()
    await page.keyboard.press('Escape')
    await button('网格视图').click()
    await button('素材库更多操作').click()
    await button('清空素材库').click()
    await page.getByRole('dialog', { name: '将素材库内容移入回收站？' }).waitFor()
    await page.keyboard.press('Escape')
    assert(await file.isVisible(), 'Esc did not preserve the filtered file')
    return noOverflow('Library at 860px')
  })

  await check('Material multi-select floating controls and destructive confirmation', async () => {
    await gotoApp()
    await button('素材库').click()
    await button('多选素材').click()
    await page.getByRole('checkbox', { name: '选择素材 年度经济论坛.mp3' }).check()
    const pill = page.getByRole('group', { name: '已选素材操作' })
    assert(await pill.isVisible(), 'Selecting a material did not show the floating actions')
    assert(await pill.getByRole('button', { name: '移入回收站', exact: true }).isVisible(), 'Batch delete action is missing')
    await pill.getByRole('button', { name: '移入回收站', exact: true }).click()
    const dialog = page.getByRole('dialog')
    await dialog.waitFor({ state: 'visible' })
    const destructive = dialog.getByRole('button', { name: '移入回收站', exact: true })
    assert(await destructive.evaluate(el => el.classList.contains('btn-destructive')), 'Destructive action is not styled as destructive')
    const selectedCount = await pill.getByRole('status').innerText()
    await page.keyboard.press('Escape')
    await dialog.waitFor({ state: 'hidden' })
    assert((await page.evaluate(() => window.uiHigState.deleted)).length === 0, 'Canceling confirmation deleted a material')
    await pill.getByRole('button', { name: '移入回收站', exact: true }).click()
    await dialog.waitFor({ state: 'visible' })
    await page.keyboard.press('Enter')
    await dialog.waitFor({ state: 'hidden' })
    assert((await page.evaluate(() => window.uiHigState.deleted)).length === 0, 'Initial Enter invoked the destructive action instead of the focused cancel button')
    await pill.getByRole('button', { name: '移入回收站', exact: true }).click()
    await destructive.click()
    await dialog.waitFor({ state: 'hidden' })
    const deleted = await page.evaluate(() => window.uiHigState.deleted)
    assert(deleted.length === 1 && deleted[0] === 'hig-audio', `Explicit confirmation must delete exactly the selected item once: ${JSON.stringify(deleted)}`)
    return { selectedCount, cancelAndInitialEnterAreSafe: true, explicitDeleteCalls: deleted.length }
  })

  await check('Trash retention and permanent-delete confirmation', async () => {
    await gotoApp()
    await button('素材库').click()
    await page.getByRole('button', { name: '打开回收站，1 项' }).click()
    assert(await page.getByText('回收站中的文件最多保留', { exact: false }).isVisible(), 'Retention policy is missing')
    assert(await page.getByText(/5 天后清除/).isVisible(), 'Trash row does not show the correct days remaining')
    await button('彻底删除 已删除演讲.mp3').click()
    const dialog = page.getByRole('dialog')
    await dialog.waitFor({ state: 'visible' })
    assert(await dialog.getByRole('button', { name: '彻底删除', exact: true }).isVisible(), 'Permanent deletion dialog lacks its explicit action')
    await page.keyboard.press('Escape')
    await dialog.waitFor({ state: 'hidden' })
    return { retentionVisible: true, recoverableDialog: true }
  })

  await check('Settings download components, review and keyboard icon naming', async () => {
    await gotoApp()
    await button('设置').click()
    await button('语音识别模型').click()
    await page.getByRole('article', { name: /SenseVoice-Small/ }).waitFor()
    await button('运行依赖').click()
    await page.getByRole('article', { name: /FFmpeg 运行依赖/ }).waitFor()
    await button('工作台').click()
    await button('进入复盘').click()
    await page.getByRole('heading', { name: '双轨复盘' }).waitFor()
    await button('识别详情').waitFor()
    assert(!await button('重新识别全部片段').isVisible(), 'Completed pipeline did not collapse')
    await button('识别详情').click()
    await button('重新识别全部片段').waitFor()
    await button('收起详情').click()
    await button('AI 诊断').click()
    await button('配置诊断模型').waitFor()
    await page.waitForFunction(() => document.activeElement?.textContent.includes('配置诊断模型'))
    await button('AI 诊断').click()
    const formats = page.getByLabel('选择音频导出格式')
    await formats.click()
    for (const name of ['原译融合 MP3', '导出 MP3', '复盘文档 Markdown']) await button(name).waitFor()
    await page.keyboard.press('Escape')
    assert(await formats.evaluate(el => document.activeElement === el && !el.parentElement.open), 'Export escape lost focus')
    await page.setViewportSize({ width: 420, height: 820 })
    const review = await noOverflow('Review at 420px')
    const unnamed = await page.locator('button').evaluateAll(items => items.filter(el => el.getClientRects().length && !(el.getAttribute('aria-label') || el.textContent.trim() || el.title)).map(el => el.outerHTML.slice(0, 160)))
    assert(unnamed.length === 0, `Found unlabeled buttons: ${unnamed.join('; ')}`)
    return { review, unnamedButtons: unnamed.length }
  })

  await page.setViewportSize({ width: 1280, height: 880 })
  await gotoApp()
  const audit = { passed: results.every(item => item.pass), results }
  if (!audit.passed) throw new Error(JSON.stringify(audit))
  return audit
}
