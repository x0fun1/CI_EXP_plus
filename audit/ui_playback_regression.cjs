// Playwright CLI `run-code --filename audit/ui_playback_regression.cjs`.
// Serve the production Vite preview on 127.0.0.1:5192. Wails calls use a
// synthetic workspace; playback, pointer input, AudioWorklet and capture use
// the real browser. The fixture never opens a physical microphone or files.
async (page) => {
  const origin = 'http://127.0.0.1:5192'
  page.setDefaultTimeout(8000)
  await page.setViewportSize({ width: 1280, height: 900 })
  await page.context().addInitScript(origin => {
    if (location.origin !== origin) return
    const mode = new URL(location.href).searchParams.get('ui-playback')
    if (!mode) return
    localStorage.setItem('beep', 'off')
    const createdAt = '2026-01-01T00:00:00Z'
    const sim = mode.startsWith('sim-')
    const durationMs = mode === 'sim-tail' ? 2000 : sim ? 31000 : 16000
    if (!sim) localStorage.setItem('practice-mode', 'consecutive')
    const old = {
      id: 'playback-session', title: sim ? '年度经济论坛 · 开幕致辞' : '播放交互合成素材', status: mode === 'review' ? 'completed' : 'draft',
      practiceMode: 'consecutive',
      segmentCount: mode === 'review' ? 2 : mode === 'continuation' ? 1 : 0,
      durationMs, mediaType: 'audio', mediaPath: 'synthetic.wav', materialId: 'synthetic', createdAt, updatedAt: createdAt,
    }
    const state = window.uiPlaybackState = {
      microphoneRequests: 0, sourceRequests: 0, saved: [], savedCues: [], inputSamples: [], autoCueCalls: 0, autoCueCancels: 0,
    }
    const recorded = []
    if (sim) Object.assign(state, { exports: [], channels: [], activeInputs: 0, writeAttempts: 0 })
    const part = (id, index, start, end, targetDurationMs = 2100) => ({
      id, sessionId: old.id, seqIndex: index, sourceStartMs: start, sourceEndMs: end,
      sourceText: `合成原文 ${index}`, targetText: `合成译文 ${index}`,
      targetAudioPath: 'synthetic.wav', targetDurationMs, asrStatus: 'done', aiFeedbackJson: '', createdAt,
    })
    const reviewParts = [part('segment-a', 1, 0, 5000), part('segment-b', 2, 5000, 11000, 2600)]
    function silentWav(lengthMs) {
      const rate = 8000
      const bytes = new ArrayBuffer(44 + Math.round(lengthMs * rate / 500))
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
    const source = silentWav(durationMs)
    const target = new Map(reviewParts.map(segment => [segment.id, silentWav(segment.targetDurationMs)]))
    Object.defineProperty(navigator.mediaDevices, 'getUserMedia', {
      configurable: true,
      value: async () => {
        state.microphoneRequests++
        const context = new AudioContext()
        const destination = context.createMediaStreamDestination()
        const signal = context.createOscillator()
        signal.frequency.value = sim ? 600 : 0
        signal.connect(destination)
        signal.start()
        await context.resume()
        if (sim) {
          state.activeInputs++
          const mic = destination.stream.getAudioTracks()[0]
          const stop = mic.stop.bind(mic)
          mic.stop = () => { state.activeInputs--; stop(); void context.close() }
        }
        return destination.stream
      },
    })
    window.go = { service: {
      SessionService: {
        ListSessions: async () => [old],
        CancelWaveform: async () => {},
        SetDraftPracticeMode: async (_id, practiceMode) => { old.practiceMode = practiceMode; return { ...old } },
        CreateSessionFromMaterialInMode: async (_id, practiceMode) => { old.practiceMode = practiceMode; return { ...old } },
        RestartPracticeInMode: async (_id, practiceMode) => ({ ...old, id: 'new', practiceMode, status: 'draft' }),
        FinishSession: async () => { old.status = 'completed'; return { ...old } },
        SourceURL: async () => { state.sourceRequests++; return source },
        CompatibleSource: async () => source,
        Waveform: async () => Array.from({ length: 4000 }, (_, index) => Math.sin(index / 7) * .8),
      },
      MaterialService: {
        ListMaterialsAndFolders: async () => ({ folders: [], materials: [{ id: old.materialId, name: old.title, durationMs, mediaType: 'audio', sizeBytes: 5000, createdAt }], trashCount: 0 }),
        ListFolderTree: async () => [], MaterialSortOrder: async () => 'asc',
      },
      SegmentService: {
        ListSegments: async id => id === 'new' ? [] : mode === 'review' ? reviewParts : mode === 'continuation' ? [part('completed-a', 1, 0, 5000)] : recorded,
        GetCuePoints: async () => sim ? [250, 800] : mode === 'preset' || mode === 'cue-edit' ? [4000, 9000] : [],
        SaveSimultaneousRecording: async (_id, start, end, wav) => {
          state.writeAttempts++
          if (mode === 'sim-retry' && state.writeAttempts === 1) throw new Error('合成写入故障')
          const bytes = Uint8Array.from(atob(wav), value => value.charCodeAt(0))
          const view = new DataView(bytes.buffer)
          let peak = 0
          for (let i = 44; i < bytes.length; i += 2) peak = Math.max(peak, Math.abs(view.getInt16(i, true)))
          const ms = view.getUint32(40, true) / 96
          state.saved.push({ start, end, ms, peak, channels: view.getUint16(22, true), rate: view.getUint32(24, true), paused: document.querySelector('audio').paused })
          const item = part('recorded-' + start, recorded.length + 1, start, end, ms)
          recorded.push(item)
          target.set(item.id, silentWav(ms))
          old.status = end === durationMs ? 'completed' : 'practicing'
          old.segmentCount = recorded.length
          return item
        },
        SetCuePoints: async (_id, points) => { state.savedCues = [...points]; return points },
        SetCapturePending: async value => { state.guard = value },
        GetRecordingDraft: async () => null,
        AutoGenerateCuePoints: async () => {
          state.autoCueCalls++
          await new Promise(resolve => setTimeout(resolve, 260))
          return [6000, 12000]
        },
        CancelAutoMarkCuePoints: async () => { state.autoCueCancels++ },
        RecordingURL: async id => target.get(id),
        SaveRecording: async (sessionID, start, end, wav) => {
          state.saved.push({ sessionID, start, end, bytes: atob(wav).length, paused: document.querySelector('audio').paused })
          return part('captured', 1, start, end)
        },
      },
      ConfigService: { ListLLMProfiles: async () => [], ListPromptTemplates: async () => [] },
      ASRModelManager: { ListASRModels: async () => [] },
      ExportService: {
        ExportSimultaneousAudio: async (_id, layout) => { state.exports.push(layout); return 'test/' + layout },
      },
      ReviewService: {
        SimultaneousURL: async (_id, kind) => { state.channels.push(kind); return silentWav(recorded.reduce((n, s) => n + s.targetDurationMs, 0)) },
        CancelReviewProcessing: async () => {},
        GetReviewProgress: async () => ({ sessionId: old.id, mergedAudioPath: sim ? 'ready.wav' : '', stage: 'completed', percent: 100, completedSegments: 2, totalSegments: 2 }),
      },
    } }
    window.runtime = {
      EventsOn: () => () => {}, OnFileDrop() {}, OnFileDropOff() {}, WindowSetDarkTheme() {}, WindowSetLightTheme() {},
    }
  }, origin)

  const results = []
  const button = name => page.getByRole('button', { name, exact: true })
  const phase = label => page.getByRole('heading', { name: label, exact: true })
  const state = () => page.evaluate(() => window.uiPlaybackState)
  const assert = (ok, message) => { if (!ok) throw new Error(message) }
  const refreshed = () => page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))))
  const audioState = index => page.locator('audio').nth(index).evaluate(element => ({
    currentTime: element.currentTime, paused: element.paused, ended: element.ended,
  }))
  async function check(name, run) {
    try { results.push({ name, pass: true, evidence: await run() }) }
    catch (error) {
      const debug = await page.evaluate(() => ({
        phase: document.querySelector('[aria-label="练习控制"] h2')?.textContent,
        audio: [...document.querySelectorAll('audio')].map(element => ({ currentTime: element.currentTime, paused: element.paused, readyState: element.readyState })),
        position: document.querySelector('input[aria-label="原声进度"]')?.value,
        cues: [...document.querySelectorAll('[aria-label^="定位打点"]')].map(element => element.textContent),
        playback: window.uiPlaybackState,
      }))
      results.push({ name, pass: false, evidence: { message: error.message, debug } })
    }
  }
  async function startReview() {
    await page.goto(`${origin}/?ui-playback=review`)
    await button('进入复盘').click()
    await button('回听片段 1 原文').waitFor()
  }
  async function startStudio(mode) {
    await page.goto(`${origin}/?ui-playback=${mode}`)
    await page.getByRole('region', { name: '历史练习' }).getByRole('button', { name: '开始练习', exact: true }).click()
    await phase('准备就绪').waitFor()
    await page.locator('.waveform [part="wrapper"]').waitFor()
  }
  async function watchSlider(slider, kind) {
    await slider.evaluate((element, kind) => {
      element.addEventListener('input', () => {
        const value = Number(element.value)
        queueMicrotask(() => {
          const media = document.querySelectorAll('audio')[kind === 'target' ? 1 : 0]
          window.uiPlaybackState.inputSamples.push({
            kind, requested: value, uiValue: Number(element.value), mediaTime: media.currentTime,
            label: element.parentElement.innerText,
          })
        })
      })
    }, kind)
  }
  async function dragRange(slider, from, to) {
    await slider.scrollIntoViewIfNeeded()
    const box = await slider.boundingBox()
    assert(box && box.width > 40, 'Range control has no usable hit area')
    const x = fraction => box.x + 8 + (box.width - 16) * fraction
    const y = box.y + box.height / 2
    await page.mouse.move(x(from), y)
    await page.mouse.down()
    await page.mouse.move(x(to), y, { steps: 8 })
    await page.mouse.up()
    await refreshed()
  }
  async function dragWave(from, to) {
    const wave = page.locator('.waveform [part="wrapper"]')
    await wave.scrollIntoViewIfNeeded()
    const box = await wave.boundingBox()
    assert(box && box.width > 40, 'Waveform has no usable hit area')
    const y = box.y + box.height * .7
    await page.mouse.move(box.x + box.width * from, y)
    await page.mouse.down()
    await page.mouse.move(box.x + box.width * to, y, { steps: 10 })
    await page.mouse.up()
    await refreshed()
    return box
  }
  function parsedClock(text) {
    const match = text.match(/(?:\d{2}:)?\d{2}:\d{2}\.\d{2}/)
    if (!match) return NaN
    return match[0].split(':').reduce((seconds, value) => seconds * 60 + Number(value), 0)
  }
  function verifySamples(samples, offset, checkClock) {
    assert(samples.length >= 2, `Expected native pointer input events; got ${samples.length}`)
    for (const sample of samples) {
      assert(Math.abs(sample.uiValue - sample.requested) <= 2, `Slider rebounded during input: ${JSON.stringify(sample)}`)
      assert(Math.abs(sample.mediaTime - offset - sample.requested / 1000) < .12, `Media seek is outside the selected track: ${JSON.stringify(sample)}`)
      if (checkClock) assert(Math.abs(parsedClock(sample.label) - sample.requested / 1000) < .05, `Displayed time did not update with input: ${JSON.stringify(sample)}`)
    }
  }

  await check('Preset cues load without analysis; manual points require replacement confirmation', async () => {
    await startStudio('preset')
    assert((await state()).autoCueCalls === 0, 'Opening preset mode silently started auto analysis')
    const auto = button('自动打点')
    await auto.click()
    await page.getByRole('dialog', { name: '替换预设打点？' }).getByText('当前已有 2 个打点，重新自动打点将替换现有打点。').waitFor()
    await button('取消').click()
    assert((await state()).autoCueCalls === 0, 'Canceling replacement started generation')
    assert(await page.locator('[aria-label^="删除打点"]').count() === 2, 'Canceling replacement changed existing cues')
    await auto.click()
    await button('替换打点').click()
    await page.getByText('已自动添加 2 个打点', { exact: true }).waitFor()
    assert((await state()).autoCueCalls === 1, 'Confirmed action did not run exactly once')
    assert(await page.locator('[aria-label^="删除打点"]').count() === 2, 'Generated cue list did not replace the old entries')
    assert(await button('定位打点 1').textContent().then(text => text.includes('00:06.00')), 'The first generated cue was not rendered')
    await button('清空所有预设打点').click()
    await button('取消').click()
    assert(await page.locator('[aria-label^="删除打点"]').count() === 2, 'Clear cancellation lost cue points')
    await button('清空所有预设打点').click()
    await button('清空 2 个打点').click()
    assert(await page.locator('[aria-label^="删除打点"]').count() === 0, 'Clear all did not remove the generated points')
    await button('自动打点').click()
    await page.getByText('已自动添加 2 个打点', { exact: true }).waitFor()
    assert((await state()).autoCueCalls === 2, 'Regeneration after clearing did not run exactly once')
    return { state: await state(), generated: await page.locator('[aria-label^="定位打点"]').allTextContents() }
  })

  await check('An empty preset can be generated directly after entering the mode', async () => {
    await startStudio('preset-empty')
    assert(await button('实时盲听').getAttribute('aria-pressed') === 'true', 'Empty preset should begin in blind mode')
    await button('预设打点').click()
    assert((await state()).autoCueCalls === 0, 'Entering an empty preset silently started auto analysis')
    await button('自动打点').click()
    await page.getByText('已自动添加 2 个打点', { exact: true }).waitFor()
    assert((await state()).autoCueCalls === 1, 'Explicit empty-preset action did not run')
    return { state: await state(), generated: await page.locator('[aria-label^="定位打点"]').allTextContents() }
  })

  await check('Review renders one control bar in the selected source or target segment', async () => {
    await startReview()
    const observed = []
    for (const [index, id, kind, label] of [
      [1, 'segment-a', 'source', '原文'], [2, 'segment-b', 'source', '原文'],
      [1, 'segment-a', 'target', '译文'], [2, 'segment-b', 'target', '译文'],
    ]) {
      await button(`回听片段 ${index} ${label}`).click()
      await button('暂停回听').waitFor()
      const bars = page.locator('[aria-label="当前片段回听控制"]')
      assert(await bars.count() === 1, `Switching to ${index}/${kind} left multiple global or inline bars`)
      assert(await page.locator(`[data-virtual-row="${id}"]`).locator('[aria-label="当前片段回听控制"]').count() === 1, `Bar did not follow segment ${index}/${kind}`)
      assert(await page.getByRole('slider', { name: `${label}回听进度`, exact: true }).isVisible(), 'The current track has no visible seek slider')
      observed.push({ index, kind, inlineBars: await bars.count() })
    }
    return observed
  })

  await check('Review pointer scrubbing immediately updates its clock and maps source and target time', async () => {
    await startReview()
    await button('回听片段 2 原文').click()
    await button('暂停回听').waitFor()
    const source = page.getByRole('slider', { name: '原文回听进度', exact: true })
    await watchSlider(source, 'source')
    await dragRange(source, .25, .66)
    const sourceSamples = (await state()).inputSamples.filter(sample => sample.kind === 'source')
    verifySamples(sourceSamples, 5, true)
    await button('回听片段 1 译文').click()
    await button('暂停回听').waitFor()
    const target = page.getByRole('slider', { name: '译文回听进度', exact: true })
    await watchSlider(target, 'target')
    await dragRange(target, .2, .62)
    const targetSamples = (await state()).inputSamples.filter(sample => sample.kind === 'target')
    verifySamples(targetSamples, 0, true)
    return { sourceSamples: sourceSamples.length, targetSamples: targetSamples.length, lastSource: sourceSamples.at(-1), lastTarget: targetSamples.at(-1) }
  })

  await check('Review can replay a source segment after seeking to its end', async () => {
    await startReview()
    await button('回听片段 2 原文').click()
    await button('暂停回听').waitFor()
    const source = page.getByRole('slider', { name: '原文回听进度', exact: true })
    await source.focus()
    await page.keyboard.press('End')
    await button('继续回听').waitFor()
    const ended = await audioState(0)
    assert(Math.abs(ended.currentTime - 11) < .05 && ended.paused, `Source did not stop at the exact segment boundary: ${JSON.stringify(ended)}`)
    await button('继续回听').click()
    await button('暂停回听').waitFor()
    const replay = await audioState(0)
    assert(!replay.paused && replay.currentTime >= 5 && replay.currentTime < 5.6, `Replay stayed at the segment end: ${JSON.stringify(replay)}`)
    return { ended, replay }
  })

  await check('Studio supports native range and waveform drag while the source is playing', async () => {
    await startStudio('blind')
    await button('开始练习').click()
    await phase('播放原文中').waitFor()
    const range = page.getByRole('slider', { name: '原声进度', exact: true })
    assert(await range.isEnabled(), 'Source range remains disabled during playback')
    await watchSlider(range, 'studio')
    await dragRange(range, .25, .52)
    verifySamples((await state()).inputSamples.filter(sample => sample.kind === 'studio'), 0, false)
    const ranged = await audioState(0)
    await dragWave(.56, .32)
    const waved = await audioState(0)
    assert(!waved.paused && Math.abs(waved.currentTime - 5.12) < .45, `Waveform drag did not seek during playback: ${JSON.stringify(waved)}`)
    assert(await phase('播放原文中').isVisible(), 'Seeking unexpectedly left source playback')
    return { ranged, waved, microphoneRequests: (await state()).microphoneRequests }
  })

  await check('Studio rewinds before a preset cue, pauses at that cue, and locks seeking while recording', async () => {
    await startStudio('preset')
    await button('开始练习').click()
    await phase('播放原文中').waitFor()
    const range = page.getByRole('slider', { name: '原声进度', exact: true })
    await watchSlider(range, 'studio')
    await dragRange(range, .3, .4) // Skip the first cue, still below the second.
    await dragRange(range, .35, .18) // Rewind before the first cue.
    const samples = (await state()).inputSamples
    const rewoundStart = samples.at(-1).requested
    assert(rewoundStart > 1000 && rewoundStart < 4000, `Test did not rewind before the first cue: ${rewoundStart}`)
    await phase('译员录音中').waitFor()
    const stopped = await audioState(0)
    assert(stopped.paused && Math.abs(stopped.currentTime - 4) < .015, `Preset rewind missed its exact cue: ${JSON.stringify(stopped)}`)
    assert(await range.isDisabled(), 'Source range is enabled while recording')
    await dragWave(.25, .65)
    const afterDrag = await audioState(0)
    assert(afterDrag.paused && Math.abs(afterDrag.currentTime - 4) < .015, `Waveform changed source position during recording: ${JSON.stringify(afterDrag)}`)
    if (await button('切换至浅色外观').count()) await button('切换至浅色外观').click()
    await page.screenshot({ path: 'output/playwright/hig-upgrade/light-studio-recording.png', animations: 'disabled' })
    await button('切换至深色外观').click()
    await page.screenshot({ path: 'output/playwright/hig-upgrade/dark-studio-recording.png', animations: 'disabled' })
    return { rewoundStart, stopped, lockedAfterWaveDrag: afterDrag }
  })

  await check('Studio waveform drag cannot seek before an already saved source interval', async () => {
    await startStudio('continuation')
    await button('开始练习').click()
    await phase('播放原文中').waitFor()
    await dragWave(.4, .08)
    await refreshed()
    const current = await audioState(0)
    const uiTimeMs = Number(await page.getByRole('slider', { name: '原声进度', exact: true }).inputValue())
    assert(current.currentTime >= 5 && uiTimeMs >= 5000, `WaveSurfer bypassed the saved boundary: ${JSON.stringify({ current, uiTimeMs })}`)
    assert(Math.abs(current.currentTime * 1000 - uiTimeMs) < 150, 'Displayed position and source media diverged after bounded waveform seek')
    return { current, uiTimeMs }
  })

  await check('Adding a cue on the waveform preserves the selected source start', async () => {
    await startStudio('cue-edit')
    const range = page.getByRole('slider', { name: '原声进度', exact: true })
    const before = await audioState(0)
    await button('在波形上打点').click()
    const wave = page.locator('.waveform [part="wrapper"]')
    const box = await wave.boundingBox()
    assert(box, 'Waveform is missing')
    await page.mouse.click(box.x + box.width * .42, box.y + box.height * .7)
    await page.waitForFunction(() => document.querySelectorAll('[aria-label^="删除打点"]').length === 3)
    const after = await audioState(0)
    assert(Math.abs(after.currentTime - before.currentTime) < .01 && Number(await range.inputValue()) === 0, `Adding a cue also moved the source start: ${JSON.stringify({ before, after })}`)
    return { before, after, cueCount: await page.locator('[aria-label^="删除打点"]').count() }
  })

  const shot = name => page.screenshot({ path: 'output/playwright/simultaneous/' + name + '.png', animations: 'disabled' })
  const live = () => phase('同传录音中').waitFor()
  async function simStudio(scenario) {
    await page.goto(origin + '/?ui-playback=' + scenario)
    await button('同传').click()
    await page.getByRole('region', { name: '历史练习' }).getByRole('button', { name: '开始练习', exact: true }).click()
    await phase('准备开始同传').waitFor()
  }
  function validCapture(clip) {
    assert(clip.rate === 48000 && clip.channels === 1 && clip.peak > 2000, 'Mic signal missing or malformed: ' + JSON.stringify(clip))
    assert(clip.start < clip.end && clip.ms >= clip.end - clip.start, 'Recording is shorter than its timeline')
  }
  await check('Global mode survives reload, follows library starts and protects live capture', async () => {
    await page.goto(origin + '/?ui-playback=sim-library')
    await button('同传').click()
    await page.reload()
    await phase('练习工作台').waitFor()
    assert(await button('同传').getAttribute('aria-pressed') === 'true', 'Global mode lost after reload')
    await button('素材库').click()
    await button('开始练习').click()
    await phase('准备开始同传').waitFor()
    await button('交传').click()
    await button('定位打点 1').waitFor()
    await button('同传').click()
    await phase('准备开始同传').waitFor()
    assert(!await button('预设打点').count() && !await button('定位打点 1').count(), 'Consecutive cues leaked into simultaneous mode')
    await shot('ready')
    await page.setViewportSize({ width: 860, height: 660 })
    if (await button('切换至深色外观').count()) await button('切换至深色外观').click()
    await button('开始同传').click()
    await live()
    await page.waitForFunction(() => document.querySelector('.studio-page audio').currentTime > 1.1)
    assert(await button('交传').isDisabled() && await button('工作台').isDisabled(), 'Mode or navigation enabled while recording')
    assert(await page.getByRole('slider', { name: '原声进度' }).isDisabled(), 'Seeking could invalidate the recording timeline')
    assert((await state()).activeInputs === 1 && !(await audioState(0)).paused, 'Playback and capture did not overlap')
    const stopBox = await button('结束并复盘').boundingBox()
    assert(stopBox && stopBox.y + stopBox.height <= 660, 'Live controls are below the smallest desktop viewport')
    await shot('recording')
    await page.keyboard.press('Space')
    await phase('同传已暂停').waitFor()
    const first = (await state()).saved[0]
    validCapture(first)
    assert(first.ms === first.end - first.start && first.end > 800 && (await state()).activeInputs === 0, 'Pause did not stop at the actual media clock')
    await page.keyboard.press('Space')
    await live()
    await page.waitForFunction(end => document.querySelector('.studio-page audio').currentTime > end / 1000 + .9, first.end)
    await page.keyboard.press('Enter')
    await phase('同传复盘').waitFor()
    await shot('review-compact')
    await page.setViewportSize({ width: 1280, height: 900 })
    await button('切换至浅色外观').click()
    const clips = (await state()).saved
    assert((await state()).guard === false, 'Window close guard remained active after saving')
    assert(clips.length === 2 && clips[1].start === first.end && clips[1].ms === clips[1].end - first.end, 'Pause/resume changed alignment')
    validCapture(clips[1])
    await button('播放同步回听').click()
    await button('暂停同步回听').waitFor()
    const slider = page.getByRole('slider', { name: '同步回听进度' })
    await dragRange(slider, .12, .34)
    const time = await audioState(0)
    await button('仅译文').click()
    await page.waitForFunction(() => !document.querySelector('audio').paused && window.uiPlaybackState.channels.at(-1) === 'target')
    const next = await audioState(0)
    assert(Math.abs(next.currentTime - time.currentTime) < .4, 'Changing channels restarted playback')
    await button('仅原文').click()
    await page.waitForFunction(() => !document.querySelector('audio').paused && window.uiPlaybackState.channels.at(-1) === 'source')
    await button('回听片段 1 译文').click()
    await button('暂停回听').waitFor()
    assert((await audioState(0)).paused, 'Full mix overlapped segment playback')
    await button('双声道').click()
    await button('播放同步回听').click()
    await page.waitForFunction(() => !document.querySelector('audio').paused)
    assert((await audioState(2)).paused, 'A segment overlapped full playback')
    await button('暂停同步回听').click()
    await shot('review')
    for (const name of [/双声道 MP3/, /原文与译文分轨/]) {
      await page.locator('.export-menu summary').click()
      if (name.source.includes('双声道')) await shot('exports')
      await page.getByRole('button', { name }).click()
    }
    assert((await state()).exports.join() === 'stereo,split', 'Incorrect export binding or layout')
    await button('交传').click()
    await button('重新练习当前素材').click()
    await phase('交传练习室').waitFor()
    await button('定位打点 1').waitFor()
    return await state()
  })

  await check('A failed simultaneous write can be retried and the microphone stops', async () => {
    await simStudio('sim-retry')
    await button('开始同传').click()
    await live()
    await page.waitForFunction(() => document.querySelector('audio').currentTime > .4)
    await button('暂停同传').click()
    await button('重试保存').waitFor()
    assert((await state()).activeInputs === 0 && (await audioState(0)).paused, 'Save failure left mic or audio running')
    await button('重试保存').click()
    await phase('同传已暂停').waitFor()
    const result = await state()
    assert(result.saved.length === 1 && result.writeAttempts === 2, 'Retry did not save exactly one recording')
    validCapture(result.saved[0])
    await button('结束并复盘').click()
    await phase('同传复盘').waitFor()
    return result
  })

  await check('Natural end preserves the interpreting tail and releases the microphone', async () => {
    await simStudio('sim-tail')
    await button('开始同传').click()
    await phase('原文已结束').waitFor()
    assert((await audioState(0)).paused && (await state()).activeInputs === 1, 'Lost the interpreting tail')
    await phase('同传复盘').waitFor()
    const result = await state()
    validCapture(result.saved[0])
    assert(result.activeInputs === 0 && result.saved.length === 1 && result.saved[0].ms >= 6850 && result.saved[0].end === 2000, 'Tail lost its original boundary')
    return result
  })
  await page.evaluate(() => localStorage.removeItem('practice-mode'))

  return { passed: results.every(item => item.pass), results }
}
