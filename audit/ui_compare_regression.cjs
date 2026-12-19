// Playwright CLI run-code fixture. Uses synthetic histories and a real Edge audio element.
async (page) => {
  const origin = 'http://127.0.0.1:5192'
  page.setDefaultTimeout(5000)
  await page.setViewportSize({width: 1180,height: 820})
  await page.context().addInitScript(() => {
    if (location.search !== '?compare') return
    localStorage.setItem('practice-mode','consecutive')
    localStorage.setItem('theme','light')
    const title='城市交通与可持续发展'
    const source='More people are choosing public transport for their daily commute.'
    const make=(id, mode='consecutive') => ({ id: String(id), materialId:'source', title, mediaType:'audio',
      durationMs:8000, status:'completed', practiceMode:mode, segmentCount:2,
      createdAt:'2026-12-0'+id+'T02:05:10Z', updatedAt:'2026-12-0'+id+'T02:05:10Z' })
    let rows=[make(3),make(2,'simultaneous'),make(1)]
    const clip=(sessionId, seqIndex, sourceStartMs, sourceEndMs, targetText, score) => ({
      id:sessionId+'-'+seqIndex,sessionId,seqIndex,sourceStartMs,sourceEndMs,
      targetDurationMs:3200,sourceText:seqIndex===1?source:'This makes our cities greener.',targetText,
      targetAudioPath:'synthetic.mp3',asrStatus:'done',aiFeedbackJson:score===undefined?'':JSON.stringify({
        score,omissions:score<80?[{explanation:'daily'}]:[],mistranslations:[],deliverySuggestions:[],referenceTranslation:''
      })})
    const segments={
      1:[clip('1',1,0,4000,'更多人选择公共交通。',72),clip('1',2,4000,8000,'这可以让城市变得更环保。',82)],
      2:[clip('2',1,1000,5500,'通勤时，更多人会乘公共交通工具。'),clip('2',2,5500,8000,'城市也会更加环保。')],
      3:[clip('3',1,0,3000,'越来越多的人选择乘坐公共交通工具上下班。',91),clip('3',2,3000,8000,'这让我们的城市更环保。',93)],
    }
    const wav = new ArrayBuffer(44+8000*16), v = new DataView(wav)
    for (const [i,s] of [[0,'RIFF'],[8,'WAVEfmt '],[36,'data']]) for(let j=0;j<s.length;j++) v.setUint8(i+j,s.charCodeAt(j))
    for(const [i,x] of [[4,wav.byteLength-8],[16,16],[24,8000],[28,16000],[40,wav.byteLength-44]]) v.setUint32(i,x,true)
    for(const [i,x] of [[20,1],[22,1],[32,2],[34,16]]) v.setUint16(i,x,true)
    const url = URL.createObjectURL(new Blob([wav],{type:'audio/wav'}))
    const data = window.compareState = { removed:[], played:[] }
    window.go={service:{
      SessionService:{
        ListSessions:async()=>rows, ListMaterialSessions:async id=>rows.filter(s=>s.materialId===id),
        SourceURL:async()=>url, Waveform:async()=>[0,1,0,0],CancelWaveform:async()=>{},
        DeleteSession:async id=>{data.removed.push(id);rows=rows.filter(s=>s.id!==id)},
        RestartPracticeInMode:async (id,practiceMode)=>({...make(4,practiceMode),segmentCount:0,status:'draft'}),
      },
      MaterialService:{ListMaterialsAndFolders:async()=>({folders:[],materials:[{id:'source',name:title,durationMs:8000,sizeBytes:1024,mediaType:'audio'}],trashCount:0}),MaterialSortOrder:async()=>'asc',ListFolderTree:async()=>[]},
      SegmentService:{ListSegments:async id=>segments[id]||[],RecordingURL:async id=>{data.played.push(id);return url+'#'+id},GetCuePoints:async()=>[]},
      ReviewService:{CancelReviewProcessing:async()=>{},GetReviewProgress:async()=>({stage:'completed'})},
      ConfigService:{ListLLMProfiles:async()=>[],ListPromptTemplates:async()=>[]}, ASRModelManager:{ListASRModels:async()=>[]}
    }}
    window.runtime={EventsOn:()=>()=>{},OnFileDrop(){},OnFileDropOff(){},WindowSetLightTheme(){},WindowSetDarkTheme(){}}
  })
  const button=name=>page.getByRole('button',{name,exact:true})
  const assert=(value,message)=>{if(!value)throw new Error(message)}
  const side=name=>page.getByRole('region',{name:'练习 '+name,exact:true})
  await page.goto(origin+'/?compare')
  await button('对比 3 次练习').first().click()
  await button('回听 B 译文').waitFor()
  assert((await side('A').innerText()).includes('77')&&(await side('B').innerText()).includes('92'),'Incorrect average')
  await page.screenshot({path:'output/playwright/attempts-light.png'})
  await button('回听 A 译文').click()
  await page.waitForFunction(()=>document.querySelectorAll('audio')[1].currentTime>.1)
  await button('回听 B 译文').click()
  await page.waitForFunction(()=>window.compareState.played.length===2)
  assert((await page.evaluate(()=>window.compareState.played.join()))==='1-1,3-1','Wrong target playback')
  await button('连听 A → B').click()
  await page.waitForFunction(()=>window.compareState.played.length===3 && !document.querySelectorAll('audio')[1].paused)
  await page.evaluate(()=>{ const player=document.querySelectorAll('audio')[1]; player.currentTime=player.duration-.15 })
  await page.waitForFunction(()=>window.compareState.played.length===4 && !document.querySelectorAll('audio')[1].paused)
  assert((await page.evaluate(()=>window.compareState.played.slice(2).join()))==='1-1,3-1','Incorrect listening sequence')
  await button('停止连听').click()
  assert(await page.evaluate(()=>document.querySelectorAll('audio')[1].paused),'Sequence failed to stop')
  await button('回听 B 译文').click()
  await button('下一区间').click()
  assert((await side('A').innerText()).includes('片段 1')&&(await side('B').innerText()).includes('片段 2'),'Matched by index instead of time')
  assert(await page.evaluate(()=>Array.from(document.querySelectorAll('audio')).every(el=>el.paused)),'Playback continued')
  await page.getByLabel('选择练习 A').selectOption('2')
  await side('A').getByText('暂无 AI 评分').waitFor()
  await button('切换至深色外观').click()
  await page.setViewportSize({width:860,height:660})
  await page.evaluate(async()=>{await Promise.all(document.getAnimations().filter(a=>a.effect.getTiming().iterations===1).map(a=>a.finished.catch(()=>{})))})
  await page.screenshot({path:'output/playwright/attempts-dark.png'})
  await button('交换两侧').click()
  await side('B').getByText('暂无 AI 评分').waitFor()
  await button('删除练习 B').click()
  await page.keyboard.press('Escape')
  assert(!(await page.evaluate(()=>window.compareState.removed.length)),'Escape deleted an attempt')
  await button('删除练习 B').click()
  await button('删除这次练习').click()
  await page.waitForFunction(()=>window.compareState.removed.length===1)
  await button('删除练习 A').click()
  await button('删除这次练习').click()
  await page.getByText('再练一次，听听变化').waitFor()
  assert((await page.evaluate(()=>window.compareState.removed.join()))==='2,1','Wrong attempt removed')
  await page.setViewportSize({width:420,height:850})
  assert(await page.evaluate(()=>document.querySelector('main').scrollWidth <= document.querySelector('main').clientWidth),'Narrow layout overflow')
  await button('返回上一页').click()
  await button('进入复盘').click()
  await button('多次练习对比').click()
  await button('回听 A 原文').waitFor()
  await button('素材库').click()
  await button('对比 城市交通与可持续发展 的历次练习').click()
  await button('同传').click()
  await button('再练一次 · 同传').click()
  await button('开始同传').waitFor()
  return {passed:true,results:[{pass:true,checks:['entry points','scores','aligned playback','swap','narrow','delete','re-practice']}]}
}
