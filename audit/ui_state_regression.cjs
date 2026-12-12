// Playwright CLI `run-code --filename`. Uses the same production preview as
// ui_benchmark.cjs, but no device, actual recordings or Wails workspace.
async (page) => {
  const origin = 'http://127.0.0.1:5192'
  page.setDefaultTimeout(8000)
  await page.setViewportSize({ width: 1280, height: 880 })
  await page.context().addInitScript(origin => {
    if (location.origin !== origin) return
    const mode = new URL(location.href).searchParams.get('ui-audit')
    if (!mode) return
    localStorage.setItem('beep', 'off')
    const createdAt = '2026-01-01T00:00:00Z'
    const durationMs = 12000
    const session = (id, title, status, segmentCount) => ({
      id, title, status, segmentCount, durationMs, mediaType: 'audio', mediaPath: 'synthetic.wav', materialId: 'synthetic',
      createdAt, updatedAt: createdAt,
    })
    const old = session('old', '台架原练习', mode === 'review' ? 'completed' : 'draft', mode === 'review' ? 3 : 0)
    const next = session('new', '台架新练习', 'draft', 0)
    const state = window.uiAuditState = { sourceRequests: 0, conversions: 0, microphoneRequests: 0, startingImport: false, saved: [] }
    const part = (id, index, start, end) => ({
      id, sessionId: old.id, seqIndex: index, sourceStartMs: start, sourceEndMs: end, sourceText: `合成原文 ${index}`,
      targetAudioPath: 'synthetic.wav', targetDurationMs: 1000, targetText: `合成译文 ${index}`, asrStatus: 'done',
      aiFeedbackJson: '', createdAt,
    })
    function silentWav() {
      const rate = 8000
      const bytes = new ArrayBuffer(44 + durationMs * rate / 500)
      const header = new DataView(bytes)
      for (const [index, tag] of [[0, 'RIFF'], [8, 'WAVE'], [12, 'fmt '], [36, 'data']]) {
        for (let i = 0; i < tag.length; i++) header.setUint8(index + i, tag.charCodeAt(i))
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
      return URL.createObjectURL(new Blob([bytes], { type: 'audio/wav' }))
    }
    const playable = silentWav()
    const unsupported = 'data:audio/wav;base64,bm90LWEtd2F2'
    Object.defineProperty(navigator.mediaDevices, 'getUserMedia', {
      configurable: true,
      value: async () => {
        state.microphoneRequests++
        const context = new AudioContext()
        const destination = context.createMediaStreamDestination()
        const signal = context.createConstantSource()
        signal.offset.value = 0
        signal.connect(destination)
        signal.start()
        await context.resume()
        return destination.stream
      },
    })
    window.go = { service: {
      SessionService: {
        ListSessions: async () => [old],
        CancelWaveform: async () => {},
        PickMedia: async () => 'synthetic-new.wav',
        CreateSessionInMode: async () => {
          state.startingImport = true
          return new Promise(resolve => { state.finishImport = () => resolve(next) })
        },
        SourceURL: async () => {
          if (mode !== 'review') return playable
          if (++state.sourceRequests === 1) return new Promise(resolve => { state.finishFirstSource = () => resolve(unsupported) })
          return unsupported
        },
        CompatibleSource: async () => { state.conversions++; return playable },
        Waveform: async () => Array.from({ length: 4000 }, (_, index) => Math.sin(index)),
      },
      SegmentService: {
        SetCapturePending: async () => {}, GetRecordingDraft: async () => null,
        ListSegments: async () => mode === 'review' ? [part('a', 1, 0, 4000), part('b', 2, 4000, 8000), part('c', 3, 8000, 12000)] : [],
        GetCuePoints: async () => mode === 'preset' ? [1000, 3000] : [],
        SaveRecording: async (sessionID, start, end, wav) => {
          state.saved.push({ sessionID, start, end, bytes: atob(wav).length, paused: document.querySelector('audio').paused })
          return part('recorded', 1, start, end)
        },
      },
      ConfigService: { ListLLMProfiles: async () => [], ListPromptTemplates: async () => [] },
      ASRModelManager: { ListASRModels: async () => [] },
      ReviewService: {
        CancelReviewProcessing: async () => {},
        GetReviewProgress: async () => ({ sessionId: old.id, stage: 'completed', percent: 100, completedSegments: 3, totalSegments: 3 }),
      },
    } }
    window.runtime = {
      EventsOn: () => () => {}, OnFileDrop() {}, OnFileDropOff() {}, WindowSetDarkTheme() {}, WindowSetLightTheme() {},
    }
  }, origin)

  const results = []
  const button = name => page.getByRole('button', { name, exact: true })
  const phase = label => page.getByRole('heading', { name: label, exact: true })
  const state = () => page.evaluate(() => window.uiAuditState)
  const assert = (ok, message) => { if (!ok) throw new Error(message) }
  const refreshed = () => page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))))
  async function check(name, test) {
    try { results.push({ name, pass: true, evidence: await test() }) }
    catch (error) { results.push({ name, pass: false, evidence: error.message }) }
  }
  async function startStudio(mode) {
    await page.goto(`${origin}/?ui-audit=${mode}`)
    await page.getByRole('region', { name: '历史练习' }).getByRole('button', { name: '开始练习', exact: true }).click()
    await phase('准备就绪').waitFor()
  }

  await check('stale Review source cannot replace the compatible source', async () => {
    await page.goto(`${origin}/?ui-audit=review`)
    await button('进入复盘').click()
    await button('回听片段 1 原文').click()
    await page.waitForFunction(() => window.uiAuditState.sourceRequests === 1)
    await button('回听片段 2 原文').click()
    await button('暂停回听').waitFor()
    assert((await state()).conversions === 1, 'Second track did not use the expected preview conversion')
    await page.evaluate(() => { window.uiAuditState.finishFirstSource() })
    await refreshed()
    await button('回听片段 3 原文').click()
    await button('暂停回听').waitFor()
    const { sourceRequests, conversions } = await state()
    assert(conversions === 1, `Late response reinstalled the rejected raw URL; preview conversions=${conversions}`)
    return { sourceRequests, conversions }
  })

  await check('in-flight import cannot start the old practice', async () => {
    await startStudio('import')
    await button('选择新素材').click()
    await page.waitForFunction(() => window.uiAuditState.startingImport)
    if (await button('开始练习').isEnabled()) {
      await button('开始练习').click()
      await phase('播放原文中').waitFor()
      await page.evaluate(() => {
        document.querySelector('audio').currentTime = 0.5
        window.dispatchEvent(new KeyboardEvent('keydown', { code: 'Space', key: ' ', bubbles: true, cancelable: true }))
      })
      await phase('译员录音中').waitFor()
      await page.evaluate(() => { window.uiAuditState.finishImport() })
      await refreshed()
      throw new Error(`Original practice entered recording before import resolved; microphone requests=${(await state()).microphoneRequests}, new title visible=${await page.getByText('台架新练习', { exact: true }).first().isVisible()}`)
    }
    await page.evaluate(() => { window.uiAuditState.finishImport() })
    await page.getByText('台架新练习', { exact: true }).first().waitFor()
    await phase('准备就绪').waitFor()
    const { microphoneRequests } = await state()
    assert(microphoneRequests === 0, 'Old practice opened a microphone while importing')
    return { microphoneRequests, newPracticeOpened: true }
  })

  await check('Space cannot cross the next preset cue before the animation frame', async () => {
    await startStudio('preset')
    await button('开始练习').click()
    await phase('播放原文中').waitFor()
    // Both operations run in one browser task: currentTime has advanced, but
    // RAF/timeupdate has not yet noticed the 1000 ms stopping point.
    await page.evaluate(() => {
      document.querySelector('audio').currentTime = 1.4
      window.dispatchEvent(new KeyboardEvent('keydown', { code: 'Space', key: ' ', bubbles: true, cancelable: true }))
    })
    await phase('译员录音中').waitFor()
    assert(await page.evaluate(() => document.querySelector('audio').paused), 'Source was playing during capture')
    await page.waitForTimeout(150) // Let the real AudioWorklet receive several silent PCM frames.
    await page.keyboard.press('Enter')
    await page.waitForFunction(() => window.uiAuditState.saved.length === 1)
    const slice = (await state()).saved[0]
    assert(slice.paused && slice.bytes > 44, 'The slice was not recorded with the original paused')
    assert(slice.start === 0 && slice.end === 1000, `Expected slice [0,1000]; saved [${slice.start},${slice.end}] instead`)
    return slice
  })

  return { passed: results.every(item => item.pass), results }
}
