// Playwright CLI `run-code --filename` fixture. See ui_baseline.md for invocation.
async (page) => {
  const origin = 'http://127.0.0.1:5192/'
  const data = { materials: 3000, folders: 80, trash: 1500, review: 1000, cues: 480, peaks: 4000, updates: 32 }
  const iterations = 5
  await page.setViewportSize({ width: 1280, height: 880 })

  // Fresh state on every navigation. No native application, real paths, or credentials.
  await page.context().addInitScript(({ origin, data }) => {
    if (location.href !== origin) return
    const createdAt = '2026-01-01T00:00:00Z'
    const pad = i => String(i + 1).padStart(5, '0')
    const seq = (n, make) => Array.from({ length: n }, (_, i) => make(i))
    const media = (i, deleted = false) => ({
      id: `${deleted ? 'trash' : 'material'}-${pad(i)}`,
      name: `${deleted ? '回收样本' : '基准素材'} ${pad(i)}.wav`,
      mediaPath: `synthetic-${pad(i)}.wav`, mediaType: i % 3 === 0 ? 'video' : 'audio',
      durationMs: 20_000 + (i % 500) * 100, sizeBytes: 128_000 + (i % 500) * 1024,
      folderId: '', isDeleted: deleted, deletedAt: deleted ? new Date(Date.now() - i * 1000).toISOString() : null, createdAt,
    })
    const root = {
      folder: null, trashCount: data.trash, materials: seq(data.materials, i => media(i)),
      folders: seq(data.folders, i => ({
        id: `folder-${pad(i)}`, name: `基准文件夹 ${pad(i)}`, isDeleted: false, deletedAt: null,
        createdAt, materialCount: 0, sizeBytes: 0,
      })),
    }
    const trash = { materials: seq(data.trash, i => media(i, true)), folders: [] }
    const session = (id, title, segmentCount, status, durationMs) => ({
      id, title, durationMs, status, segmentCount, mediaType: 'audio', mediaPath: 'synthetic.wav',
      materialId: 'material-00001', createdAt, updatedAt: createdAt,
    })
    const review = session('benchmark-review', '基准复盘', data.review, 'completed', data.review * 3000)
    const studio = session('benchmark-studio', '基准练习', 80, 'practicing', (data.cues + 1) * 4000)
    const segment = (sid, i, step) => {
      const note = `第 ${i + 1} 段由合成数据构造；用于测量界面文本、换行和原译对齐行为。`
      const src = `${note}\n`.repeat(1 + i % 3).trim()
      const target = i % 17 === 0 ? '' : 'Synthetic interpretation for measuring rendering cost. '.repeat(1 + i % 4).trim()
      const feedback = i % 4 === 0 ? JSON.stringify({
        score: 78, omissions: [{ sourceSnippet: '审计样本', targetSnippet: '', explanation: '保留上下文。' }],
        mistranslations: [], deliverySuggestions: ['保持节奏。', '语句之间留出停顿。'], referenceTranslation: 'Synthetic reference translation.',
      }) : ''
      return {
        id: `${sid}-${pad(i)}`, sessionId: sid, seqIndex: i + 1, sourceStartMs: i * step, sourceEndMs: (i + 1) * step,
        targetAudioPath: `synthetic-${pad(i)}.wav`, targetDurationMs: 2200, sourceText: src, targetText: target,
        asrStatus: 'done', aiFeedbackJson: feedback, createdAt,
      }
    }
    const reviewSegments = seq(data.review, i => segment(review.id, i, 3000))
    const studioSegments = seq(studio.segmentCount, i => segment(studio.id, i, 4000))
    const events = new Map()
    let audioURL
    function silentAudio() {
      if (audioURL) return audioURL
      const sampleRate = 8000
      const samples = studio.durationMs * sampleRate / 1000
      const bytes = new ArrayBuffer(44 + samples * 2)
      const wav = new DataView(bytes)
      for (const [offset, text] of [[0, 'RIFF'], [8, 'WAVE'], [12, 'fmt '], [36, 'data']]) {
        for (let i = 0; i < text.length; i++) wav.setUint8(offset + i, text.charCodeAt(i))
      }
      wav.setUint32(4, bytes.byteLength - 8, true)
      wav.setUint32(16, 16, true)
      wav.setUint16(20, 1, true)
      wav.setUint16(22, 1, true)
      wav.setUint32(24, sampleRate, true)
      wav.setUint32(28, sampleRate * 2, true)
      wav.setUint16(32, 2, true)
      wav.setUint16(34, 16, true)
      wav.setUint32(40, samples * 2, true)
      audioURL = URL.createObjectURL(new Blob([bytes], { type: 'audio/wav' }))
      return audioURL
    }
    const model = {
      id: 'profile', name: '合成模型', protocol: 'ollama', baseUrl: 'http://127.0.0.1.invalid', apiKey: '', modelName: 'fixture',
      maxContextTokens: 8192, contextWindowSegments: 2, temperature: 0.2, maxOutputTokens: 2048, isDefault: true,
    }
    const prompt = { id: 'template', name: '合成模板', systemPrompt: '', userPromptTemplate: '', isDefault: true }
    window.go = { service: {
      MaterialService: { ListMaterialsAndFolders: async () => root, ListTrash: async () => trash },
      SessionService: {
        ListSessions: async () => [review, studio], SourceURL: async () => silentAudio(),
        Waveform: async () => seq(data.peaks, i => Math.sin(i * 0.06) * Math.cos(i * 0.71)),
      },
      SegmentService: {
        ListSegments: async id => id === review.id ? reviewSegments : studioSegments,
        GetCuePoints: async () => seq(data.cues, i => (i + 1) * 4000),
      },
      ConfigService: { ListLLMProfiles: async () => [model], ListPromptTemplates: async () => [prompt] },
      ASRModelManager: { ListASRModels: async () => [] },
      ReviewService: {
        CancelReviewProcessing: async () => {},
        GetReviewProgress: async () => ({
          sessionId: review.id, stage: 'completed', modelId: 'synthetic', modelName: '合成识别器', completedSegments: data.review,
          totalSegments: data.review, percent: 100, mergedAudioPath: 'synthetic.wav', errorMsg: '',
        }),
      },
    } }
    window.runtime = {
      EventsOn(name, listener) {
        const listeners = events.get(name) ?? new Set()
        listeners.add(listener)
        events.set(name, listeners)
        return () => listeners.delete(listener)
      },
      OnFileDrop() {}, OnFileDropOff() {}, WindowSetDarkTheme() {}, WindowSetLightTheme() {},
    }
    window.auditEmitReviewUpdate = sequence => {
      // Rotate through the feed and update a visible row last. Distinct tasks
      // are injected by the runner so Vue must apply each individual update.
      const index = sequence === data.updates - 1 ? 0 : (sequence * 41 + 23) % reviewSegments.length
      const updated = { ...reviewSegments[index], sourceText: `审计更新 ${sequence + 1}` }
      for (const listener of events.get('asr:updated') ?? []) listener(updated)
    }
  }, { origin, data })

  const cdp = await page.context().newCDPSession(page)
  await cdp.send('Performance.enable')
  await cdp.send('HeapProfiler.enable')
  const metrics = async () => Object.fromEntries((await cdp.send('Performance.getMetrics')).metrics.map(({ name, value }) => [name, value]))
  const nav = name => page.getByRole('navigation', { name: '主导航' }).getByRole('button', { name, exact: true })
  const reviewButton = page.getByRole('listitem').filter({ has: page.getByRole('heading', { name: '基准复盘', exact: true }) })
    .getByRole('button', { name: '进入复盘', exact: true })
  const dashboard = async () => {
    await page.goto(origin)
    await reviewButton.waitFor()
    await page.evaluate(() => document.fonts.ready)
  }

  // Count mounted elements (not fixture rows) after timing. The selector for
  // readiness checks visible content, not whether the full list was rendered.
  async function measure(name, click, ready, mountedSelector, { collect, updateCount = 0 }) {
    // Resolve roles before timing: Playwright's search through a huge existing
    // accessibility tree is unrelated to a user clicking a toolbar button.
    const button = click ? await click.elementHandle() : undefined
    const before = await metrics()
    await page.evaluate(({ name, ready, updateCount }) => {
      const frame = () => new Promise(resolve => requestAnimationFrame(resolve))
      function check() {
        const element = document.querySelector(ready.marker)
        if (!element || (ready.text && !element.textContent.includes(ready.text)) || !element.getClientRects().length) return false
        if (!ready.wave) return element
        const wave = document.querySelector('[aria-label="原声波形"]')
        return !wave?.textContent.includes('正在生成波形') &&
          wave?.querySelector('.waveform > div')?.shadowRoot?.querySelector('[part~="marker"]')
      }
      async function sample() {
        const start = `ci:bench:${name}:start`
        const end = `ci:bench:${name}:end`
        performance.mark(start)
        const startTime = performance.now()
        if (updateCount) {
          const { port1, port2 } = new MessageChannel()
          // Preserve one Vue flush per notification while avoiding arbitrary
          // fixed delays. Across actual Wails IPC, notifications are tasks too.
          for (let i = 0; i < updateCount; i++) {
            await new Promise(resolve => {
              port1.onmessage = resolve
              port2.postMessage(null)
            })
            window.auditEmitReviewUpdate(i)
          }
          port1.close()
          port2.close()
        }
        let previous = null
        let stableFrames = 0
        while (stableFrames < 3) {
          if (performance.now() - startTime > 10_000) throw new Error(`No visible data for ${name}`)
          const marker = check()
          stableFrames = marker ? (marker === previous ? stableFrames + 1 : 1) : 0
          previous = marker
          if (stableFrames === 3) break
          await frame()
        }
        performance.mark(end)
        return performance.measure(`ci:bench:${name}`, start, end).duration
      }
      if (updateCount) window.auditMeasurement = sample()
      else window.auditMeasurement = new Promise((resolve, reject) => {
        document.addEventListener('click', () => sample().then(resolve, reject), { capture: true, once: true })
      })
    }, { name, ready, updateCount })
    let wallMs
    try {
      if (button) await button.click()
      wallMs = await page.evaluate(() => window.auditMeasurement)
    } finally { await button?.dispose() }
    const after = await metrics()
    const dom = await page.evaluate(mountedSelector => {
      const main = document.querySelector('main')
      const wave = main.querySelector('.waveform > div')?.shadowRoot
      return {
        pageElements: main.querySelectorAll('*').length,
        mountedItems: main.querySelectorAll(mountedSelector).length,
        waveShadowElements: wave ? wave.querySelectorAll('*').length : 0,
        waveMarkers: wave ? wave.querySelectorAll('[part~="marker"]').length : 0,
        scrollHeight: main.scrollHeight,
      }
    }, mountedSelector)
    // Garbage collect outside the latency window. On Edge, renderer totals
    // otherwise include detached DOMs from previous routes and iterations.
    if (collect) await cdp.send('HeapProfiler.collectGarbage')
    const retained = await metrics()
    return {
      wallMs, ...dom,
      taskMs: (after.TaskDuration - before.TaskDuration) * 1000,
      layoutMs: (after.LayoutDuration - before.LayoutDuration) * 1000,
      styleMs: (after.RecalcStyleDuration - before.RecalcStyleDuration) * 1000,
      retainedHeapBytes: retained.JSHeapUsedSize,
      cdpNodes: retained.Nodes,
      cdpListeners: retained.JSEventListeners,
    }
  }

  async function suite(collect = true) {
    await dashboard()
    const material = await measure('material', nav('素材库'),
      { marker: 'main button[aria-label="打开文件夹 基准文件夹 00001"]' }, 'li', { collect })
    const trash = await measure('trash', page.getByRole('button', { name: /^回收站\s*1500$/ }),
      { marker: 'main tbody th', text: '回收样本 00001' }, 'tbody tr', { collect })
    await nav('工作台').click()
    const firstSource = 'main button[aria-label="回听片段 1 原文"]'
    const review = await measure('review', reviewButton, { marker: firstSource }, 'article', { collect })
    const reviewUpdates = await measure('reviewUpdates', null,
      { marker: firstSource, text: `审计更新 ${data.updates}` }, 'article', { collect, updateCount: data.updates })
    await nav('工作台').click()
    const studio = await measure('studio', page.getByRole('button', { name: '继续练习' }),
      { marker: 'main button[aria-label="定位打点 1"]', wave: true }, 'button[aria-label^="定位打点 "]', { collect })
    return { material, trash, review, reviewUpdates, studio }
  }

  // Warm the code and browser caches once. The separate trace run is excluded
  // from latency medians because recording adds browser overhead.
  await suite()
  const samples = []
  for (let i = 0; i < iterations; i++) samples.push(await suite())

  const ended = new Promise(resolve => cdp.once('Tracing.tracingComplete', resolve))
  await cdp.send('Tracing.start', {
    categories: 'devtools.timeline,blink.user_timing,v8,disabled-by-default-devtools.timeline',
    transferMode: 'ReturnAsStream',
  })
  try { await suite(false) }
  finally { await cdp.send('Tracing.end') }
  const { stream } = await ended
  const parts = []
  while (true) {
    const part = await cdp.send('IO.read', { handle: stream, size: 262_144 })
    parts.push([part.data, part.base64Encoded])
    if (part.eof) break
  }
  await cdp.send('IO.close', { handle: stream })
  const downloadPromise = page.waitForEvent('download')
  await page.evaluate(parts => {
    const file = new Blob(parts.map(([part, encoded]) => encoded ? Uint8Array.from(atob(part), x => x.charCodeAt(0)) : part), { type: 'application/json' })
    const anchor = document.createElement('a')
    anchor.href = URL.createObjectURL(file)
    anchor.download = 'ui-benchmark.trace.json'
    anchor.click()
  }, parts)
  const download = await downloadPromise
  await download.saveAs('ui-benchmark.trace.json')
  await cdp.detach()

  const median = values => [...values].sort((a, b) => a - b)[Math.floor(values.length / 2)]
  const medians = Object.fromEntries(Object.keys(samples[0]).map(name => [name, Object.fromEntries(
    Object.keys(samples[0][name]).map(key => [key, Math.round(median(samples.map(run => run[name][key])) * 100) / 100]),
  )]))
  return { data, iterations, viewport: page.viewportSize(), browser: page.context().browser().version(), medians, samples, trace: 'ui-benchmark.trace.json' }
}
