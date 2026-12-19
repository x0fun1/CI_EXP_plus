// Playwright CLI fixture for virtual routes and the Studio peak cache.
async (page) => {
  const origin = 'http://127.0.0.1:5192'
  const pageErrors = []
  page.on('pageerror', error => pageErrors.push(error.message))
  await page.setViewportSize({ width: 1280, height: 880 })
  page.setDefaultTimeout(8000)
  await page.context().addInitScript(origin => {
    if (location.href !== `${origin}/?scroll-audit`) return
    localStorage.setItem('practice-mode', 'consecutive')
    const createdAt = '2026-01-01T00:00:00Z'
    const size = n => Array.from({ length: n }, (_, i) => i + 1)
    const item = (id, name, folderId = '') => ({ id, name, folderId, mediaType: 'audio', durationMs: 12000, sizeBytes: 256,
      isDeleted: false, deletedAt: null, createdAt })
    const folder = { id: 'group', name: '台架分组', parentId: '', isDeleted: false, deletedAt: null, materialCount: 420, sizeBytes: 0, createdAt }
    const movable = item('move', '往返测试')
    const material = [movable, ...size(420).map(i => item(`root-${i}`, `根素材 ${i}`)),
      ...size(420).map(i => item(`child-${i}`, `组内素材 ${i}`, folder.id))]
    let trash = size(470).map(i => ({ ...item(`trash-${i}`, `回收素材 ${i}`), isDeleted: true, deletedAt: new Date(Date.now() - 1000 * i).toISOString() }))
    const session = (id, title, status, durationMs, segmentCount) => ({ id, title, status, durationMs, segmentCount, mediaType: 'audio', createdAt, updatedAt: createdAt })
    const review = session('review', '滚动复盘', 'completed', 480000, 240)
    const studio = session('studio', '波形缓存练习', 'draft', 12000, 0)
    const text = '这是可重复的合成文本。用于验证滚动位置、展示顺序和当用户折叠或展开诊断时的高度。 '
    const feedback = JSON.stringify({ score: 78, omissions: [], mistranslations: [], deliverySuggestions: [], referenceTranslation: text.repeat(32) })
    const segments = size(240).map(i => ({ id: `segment-${i}`, sessionId: review.id, seqIndex: i, sourceStartMs: (i - 1) * 2000,
      sourceEndMs: i * 2000, targetDurationMs: 2500, targetAudioPath: `sample-${i}.wav`, sourceText: text.repeat(i % 7 + 1),
      targetText: `译文 ${i}`, asrStatus: 'done', aiFeedbackJson: i % 3 === 0 ? feedback : '', createdAt }))
    const audio = new Map()
    function wav(durationMs) {
      if (audio.has(durationMs)) return audio.get(durationMs)
      const rate = 8000
      const bytes = new ArrayBuffer(44 + durationMs * rate / 500)
      const header = new DataView(bytes)
      for (const [offset, word] of [[0, 'RIFF'], [8, 'WAVE'], [12, 'fmt '], [36, 'data']]) {
        for (let i = 0; i < word.length; i++) header.setUint8(offset + i, word.charCodeAt(i))
      }
      header.setUint32(4, bytes.byteLength - 8, true)
      header.setUint32(16, 16, true)
      header.setUint16(20, 1, true)
      header.setUint16(22, 1, true)
      header.setUint32(24, rate, true)
      header.setUint32(28, rate * 2, true)
      header.setUint16(32, 2, true)
      header.setUint16(34, 16, true)
      header.setUint32(40, bytes.byteLength - 44, true)
      const url = URL.createObjectURL(new Blob([bytes], { type: 'audio/wav' }))
      audio.set(durationMs, url)
      return url
    }
    const state = window.auditVirtualState = { moves: [], restored: [], recordings: [], peakCalls: 0 }
    window.go = { service: {
      MaterialService: {
        MaterialSortOrder: async () => 'asc',
        ListFolderTree: async () => [folder],
        ListMaterialsAndFolders: async folderId => ({ folder: folderId ? folder : null, folders: folderId ? [] : [folder],
          materials: material.filter(card => card.folderId === folderId), trashCount: trash.length }),
        MoveMaterialToFolder: async (id, destination) => {
          material.find(item => item.id === id).folderId = destination
          state.moves.push([id, destination])
        },
        ListTrash: async () => ({ folders: [], materials: trash }),
        RestoreMaterial: async id => { state.restored.push(id); trash = trash.filter(item => item.id !== id) },
      },
      SessionService: {
        ListSessions: async () => [review, studio],
        SourceURL: async id => wav(id === review.id ? review.durationMs : studio.durationMs),
        Waveform: async () => { state.peakCalls++; return size(4000).map(i => Math.sin(i * 0.02)) },
      },
      SegmentService: {
        ListSegments: async id => id === review.id ? segments : [],
        GetCuePoints: async () => [1000, 3000, 6000],
        RecordingURL: async id => { state.recordings.push(id); return wav(2500) },
      },
      ConfigService: { ListLLMProfiles: async () => [], ListPromptTemplates: async () => [] },
      ASRModelManager: { ListASRModels: async () => [] },
      ReviewService: {
        CancelReviewProcessing: async () => {},
        GetReviewProgress: async () => ({ sessionId: review.id, stage: 'completed', percent: 100, completedSegments: 240, totalSegments: 240 }),
      },
    } }
    window.runtime = { EventsOn: () => () => {}, OnFileDrop() {}, OnFileDropOff() {}, WindowSetDarkTheme() {}, WindowSetLightTheme() {} }
  }, origin)
  const button = name => page.getByRole('button', { name, exact: true })
  const card = name => page.getByRole('listitem').filter({ has: page.getByRole('heading', { name, exact: true }) })
  const scroll = end => page.evaluate(end => {
    const main = document.querySelector('main')
    main.scrollTop = end ? main.scrollHeight : 0
  }, end)
  const assert = (ok, message) => { if (!ok) throw new Error(message) }
  const state = () => page.evaluate(() => window.auditVirtualState)
  const settle = () => page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))))
  const waitFor = async (description, predicate) => {
    try { await page.waitForFunction(predicate) }
    catch (error) { throw new Error(`${description}: ${error.message}`) }
  }

  await page.goto(`${origin}/?scroll-audit`)
  await button('素材库').click()
  await card('往返测试').dragTo(button('打开文件夹 台架分组'))
  await waitFor('Move into folder', () => window.auditVirtualState.moves.some(([id, folder]) => id === 'move' && folder === 'group'))
  await button('打开文件夹 台架分组').click()
  await card('组内素材 1').waitFor()
  await scroll(true)
  // The first item in the fixture is the one moved into the folder; the final
  // item represents a move to root from a distant virtual row.
  const farCard = card('组内素材 420')
  await farCard.waitFor()
  assert(await page.locator('main ul li').count() < 50, 'The material grid mounted too many cards')
  // The sticky breadcrumb is already visible. Locator.dragTo scrolls its
  // target after mouse-down, which moves the source under the pointer before
  // Chromium's native dragstart. Use the real pointer path without that
  // automation-only scroll; the exact source identity is still asserted below.
  await farCard.scrollIntoViewIfNeeded()
  await settle()
  const sourceBox = await farCard.boundingBox()
  const rootBox = await button('全部素材').boundingBox()
  const viewport = page.viewportSize()
  assert(sourceBox && rootBox && rootBox.y >= 0 && rootBox.y + rootBox.height <= viewport.height, 'The persistent root drop target must stay visible')
  await page.mouse.move(sourceBox.x + sourceBox.width / 2, sourceBox.y + sourceBox.height / 2)
  await page.mouse.down()
  await page.mouse.move(rootBox.x + rootBox.width / 2, rootBox.y + rootBox.height / 2, { steps: 8 })
  await page.mouse.up()
  await waitFor('Move distant virtual card back to root', () => window.auditVirtualState.moves.some(([id, folder]) => id === 'child-420' && folder === ''))
  await button('全部素材').click()
  await button('打开回收站，470 项').click()
  await page.getByRole('rowheader', { name: '回收素材 1', exact: true }).waitFor()
  await scroll(true)
  await button('恢复 回收素材 470').click()
  await waitFor('Restore distant trash row', () => window.auditVirtualState.restored.includes('trash-470'))
  assert(await page.locator('tbody tr[data-virtual-row]').count() < 50, 'The trash table mounted too many rows')

  await button('工作台').click()
  await card('滚动复盘').getByRole('button', { name: '进入复盘', exact: true }).click()
  await button('回听片段 1 原文').waitFor()
  await scroll(true)
  const lastSource = button('回听片段 240 原文')
  await lastSource.waitFor()
  const reportRow = page.locator('article[data-virtual-row="segment-237"]')
  await reportRow.locator('summary').click()
  await reportRow.getByRole('heading', { name: '参考译文' }).waitFor()
  // A long expanded report can move its successor outside the overscan range.
  // Scroll to the boundary so both measured rows are mounted before comparing.
  await reportRow.evaluate(element => {
    const main = document.querySelector('main')
    main.scrollTop += Math.max(0, element.getBoundingClientRect().bottom - main.getBoundingClientRect().bottom + 120)
  })
  await waitFor('Expanded Review rows must not overlap', () => {
    const a = document.querySelector('article[data-virtual-row="segment-237"]')?.getBoundingClientRect()
    const b = document.querySelector('article[data-virtual-row="segment-238"]')?.getBoundingClientRect()
    return a && b && b.top >= a.bottom
  })
  await scroll(true)
  await lastSource.waitFor()
  await lastSource.click()
  await button('暂停回听').waitFor()
  await button('回听片段 240 译文').click()
  await waitFor('Play distant target recording', () => window.auditVirtualState.recordings.includes('segment-240'))
  await button('暂停回听').click()
  await scroll(false)
  await button('回听片段 1 原文').waitFor()
  await settle()
  assert(await reportRow.count() === 0, 'The old review article did not leave the DOM')
  await scroll(true)
  await reportRow.getByRole('heading', { name: '参考译文' }).waitFor()
  assert(await reportRow.locator('details').evaluate(details => details.open), 'The report lost its disclosure state')
  assert(await page.locator('main article').count() < 24, 'The Review mounted too many articles')
  await page.setViewportSize({ width: 940, height: 760 })
  await scroll(true)
  await lastSource.waitFor()
  await page.setViewportSize({ width: 1280, height: 880 })

  await button('工作台').click()
  const practice = () => page.getByRole('region', { name: '历史练习' }).getByRole('button', { name: '开始练习', exact: true }).click()
  async function markers() {
    await waitFor('Render the cached waveform markers', () => document.querySelector('.waveform > div')?.shadowRoot?.querySelector('[part="marker 1000"]'))
  }
  await practice()
  await markers()
  await page.evaluate(() => { window.auditFirstMarker = document.querySelector('.waveform > div').shadowRoot.querySelector('[part="marker 1000"]') })
  await button('实时盲听').click()
  await button('预设打点').click()
  await settle()
  assert(await page.evaluate(() => window.auditFirstMarker === document.querySelector('.waveform > div').shadowRoot.querySelector('[part="marker 1000"]')), 'Marker was recreated after a mode change')
  await button('工作台').click()
  await practice()
  await markers()
  const result = await state()
  assert(result.peakCalls === 1, `Expected to reuse the peak response but requested ${result.peakCalls}`)
  assert(pageErrors.length === 0, pageErrors.join('\n'))
  return result
}
