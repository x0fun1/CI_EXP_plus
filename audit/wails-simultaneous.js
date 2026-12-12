// Injected only by audit/wails-smoke.ps1 -Simultaneous in a clean WebView2 profile.
// All Wails services and media streams are real. Replace just the microphone input.
async (api) => {
  const button = text => Array.from(document.querySelectorAll('button')).find(el =>
    el.getAttribute('aria-label') === text || el.innerText.trim().startsWith(text))
  const check = (ok, why) => { if (!ok) throw new Error(why) }
  const wait = async (predicate, why, timeout = 6000) => {
    const end = performance.now() + timeout
    while (!predicate()) {
      if (performance.now() >= end) throw new Error(why + ' | ' + document.body.innerText.slice(0, 450))
      await new Promise(resolve => setTimeout(resolve, 75))
    }
  }
  const phase = () => document.querySelector('.studio-console')?.dataset.state
  let inputs = 0
  Object.defineProperty(navigator.mediaDevices, 'getUserMedia', {
    configurable: true,
    value: async () => {
      const ctx = new AudioContext()
      await ctx.resume()
      const mic = ctx.createMediaStreamDestination()
      const oscillator = ctx.createOscillator()
      oscillator.frequency.value = 660
      oscillator.connect(mic)
      oscillator.start()
      const track = mic.stream.getAudioTracks()[0]
      const stop = track.stop.bind(track)
      inputs++
      track.stop = () => { inputs--; stop(); void ctx.close() }
      return mic.stream
    },
  })
  const session = await api.SessionService.CreateSessionInMode(SMOKE_VIDEO_PATH, 'simultaneous')
  check(session.practiceMode === 'simultaneous' && session.mediaType === 'video', 'Imported the wrong practice mode or media')
  await wait(() => button('同传'), 'No mode switch')
  button('同传').click()
  button('素材库').click()
  await wait(() => document.querySelector('.library-page'), 'Library did not open')
  button('工作台').click()
  await wait(() => document.querySelector('#history-title') && button('开始练习'), 'No new draft')
  button('开始练习').click()
  await wait(() => phase() === 'ready', 'Studio did not load')
  await wait(() => button('开始同传'), 'Unexpected studio mode')
  const player = document.querySelector('video')
  player.muted = true
  button('开始同传').click()
  await wait(() => phase() === 'interpreting', 'Capture did not start')
  await wait(() => player.currentTime > 20.7 || player.paused, 'Video stopped before checkpoint', 26000)
  const saved = await api.SegmentService.ListSegments(session.id)
  check(saved.length === 1 && saved[0].sourceEndMs === 20000 && inputs === 1 && !player.paused, 'Checkpoint interrupted capture or was not saved')
  button('暂停同传').click()
  await wait(() => phase() === 'paused', 'Could not pause both streams')
  await wait(() => button('继续同传'), 'Missing resume control')
  check(player.paused && inputs === 0, 'Paused session did not release microphone')
  const paused = player.currentTime
  button('继续同传').click()
  await wait(() => player.currentTime > paused + .65, 'Could not resume capture')
  button('结束并复盘').click()
  await wait(() => button('播放同步回听'), 'Review tracks did not become ready')
  const parts = await api.SegmentService.ListSegments(session.id)
  check(inputs === 0 && parts.length === 3, 'Unexpected recording count or live microphone')
  let start = 0
  for (const part of parts) {
    check(part.sourceStartMs === start && part.sourceEndMs - start === part.targetDurationMs, 'Gap or drift in saved recording')
    start = part.sourceEndMs
  }
  const status = await api.ReviewService.GetReviewProgress(session.id)
  check(status.stage === 'awaiting_model', 'Expected a playable review without installed ASR')
  const mix = document.querySelector('section[aria-labelledby="sim-listen-title"] audio')
  mix.muted = true
  button('播放同步回听').click()
  await wait(() => mix.currentTime > .25, 'Could not play the dual-channel stream')
  check(Math.abs(mix.duration * 1000 - start) < 2, 'Playback length differs from recorded media')
  button('仅译文').click()
  await wait(() => mix.src.includes('/sim-target/') && !mix.paused && mix.currentTime > .3, 'Could not switch to the interpretation')
  button('暂停同步回听').click()
  const result = { sessionId: session.id, checkpoints: parts.map(item => item.sourceEndMs), seconds: mix.duration, inputs, stage: status.stage }
  button('交传').click()
  button('多次练习对比').click()
  await wait(() => button('再练一次') && !button('再练一次').disabled, 'No repeat action')
  button('再练一次').click()
  await wait(() => phase() === 'ready' && button('开始练习'), 'No consecutive draft')
  const ci = (await api.SessionService.ListMaterialSessions(session.materialId))[0]
  check(ci.practiceMode === 'consecutive' && ci.id !== session.id, 'Repeat overwrote practice')
  const ciPlayer = document.querySelector('video')
  ciPlayer.muted = true
  button('开始练习').click()
  await wait(() => phase() === 'playing' && ciPlayer.currentTime > .5, 'Could not start consecutive')
  button('暂停并开始口译').click()
  await wait(() => phase() === 'recording', 'Could not start mic')
  await wait(() => document.body.innerText.includes('已保存至 00:20'), 'No live checkpoint', 26000)
  const draft = await api.SegmentService.GetRecordingDraft(ci.id)
  check(draft.parts === 1 && draft.samples === 960000 && inputs === 1, 'Incorrect draft samples')
  check(!(await api.SegmentService.ListSegments(ci.id)).length, 'Partial take became visible')
  await new Promise(resolve => setTimeout(resolve, 430))
  button('结束本段并播放下一段').click()
  await wait(() => phase() === 'playing', 'Did not resume after joining take')
  const completed = await api.SegmentService.ListSegments(ci.id)
  check(completed.length === 1 && completed[0].targetDurationMs > 20400 && completed[0].targetAudioPath.endsWith('.mp3'), 'Lost consecutive recording tail')
  result.ciMs = completed[0].targetDurationMs
  button('结束练习并进入复盘').click()
  await wait(() => button('多次练习对比'), 'No comparison after finishing')
  button('多次练习对比').click()
  await wait(() => button('回听 B 译文'), 'Missing second attempt')
  button('回听 B 译文').click()
  await wait(() => document.querySelectorAll('.comparison-page audio')[1].currentTime > .15, 'Cannot play real MP3')
  button('删除练习 B').click()
  await wait(() => document.querySelector('dialog[open]'), 'Missing confirmation')
  button('删除这次练习').click()
  await wait(() => !button('删除练习 B'), 'Deleted attempt still visible')
  const left = await api.SessionService.ListMaterialSessions(session.materialId)
  check(left.length === 1 && left[0].id === session.id, 'Wrong session was removed')
  button('查看复盘').click()
  await wait(() => button('重新练习当前素材'), 'Missing restart')
  button('同传').click()
  await wait(() => !button('重新练习当前素材').disabled, 'Restart disabled')
  button('重新练习当前素材').click()
  await wait(() => phase() === 'ready' && button('开始同传'), 'Could not restart the same material')
  const second = (await api.SessionService.ListSessions()).find(row => row.id !== session.id)
  check(second.practiceMode === 'simultaneous', 'Restart lost the global preference')
  const resumed = document.querySelector('video')
  resumed.muted = true
  button('开始同传').click()
  await wait(() => phase() === 'interpreting' && resumed.currentTime >= .6, 'Second capture failed')
  // Wails requests a normal quit during recording. The shell reopens SQLite.
  return { ...result, closeId: second.id }
}
