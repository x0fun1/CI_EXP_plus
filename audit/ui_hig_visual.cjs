// Run after ui_hig_regression.cjs in the same clean Playwright CLI session.
// Exercises the production bundle with synthetic Wails services; never touches user data.
async (page) => {
  const output = 'output/playwright/hig-upgrade'
  const origin = 'http://127.0.0.1:5192'
  const results = [], failures = [], consoleErrors = []
  page.on('pageerror', error => consoleErrors.push(error.message))
  page.on('console', message => { if (message.type() === 'error') consoleErrors.push(message.text()) })
  const button = name => page.getByRole('button', { name, exact: true })
  const assert = (value, message) => { if (!value) throw new Error(message) }
  async function measure(name) {
    const layout = await page.evaluate(() => {
      const main = document.querySelector('main')
      const rect = main.getBoundingClientRect()
      const pill = document.querySelector('.library-selection')?.getBoundingClientRect()
      return { width: main.clientWidth, scroll: main.scrollWidth, pill: pill && { left: pill.left, right: pill.right }, contentLeft: rect.left, contentRight: rect.right }
    })
    assert(layout.scroll <= layout.width + 1, `${name}: content overflows ${JSON.stringify(layout)}`)
    if (layout.pill) assert(layout.pill.left >= layout.contentLeft && layout.pill.right <= layout.contentRight, `${name}: floating selection leaves content bounds`)
    const unnamed = await page.locator('button').evaluateAll(items => items.filter(el => el.getClientRects().length && !(el.getAttribute('aria-label') || el.textContent.trim() || el.title)).length)
    assert(unnamed === 0, `${name}: ${unnamed} unnamed buttons`)
    results.push({ name, ...layout })
  }
  async function screenshot(name) {
    await measure(name)
    await page.screenshot({ path: `${output}/${name}.png`, animations: 'disabled' })
  }
  async function check(name, work) {
    try { await work() } catch (error) {
      failures.push({ name, message: error.message })
      if (await page.getByRole('dialog').count()) await page.keyboard.press('Escape')
    }
  }
  async function modal(name) {
    const dialog = page.getByRole('dialog')
    await dialog.waitFor({ state: 'visible' })
    const before = await dialog.evaluate(el => ({ title: el.querySelector('h2,h3')?.textContent.trim(), focused: el.contains(document.activeElement) }))
    assert(before.focused && before.title, `${name}: dialog has no initial focus or title`)
    for (let step = 0; step < 10; step++) {
      await page.keyboard.press('Tab')
      // Native Chromium dialogs include browser chrome in their Tab cycle.
      // While chrome owns focus activeElement is body; inert app controls must not receive it.
      assert(await dialog.evaluate(el => el.contains(document.activeElement) || document.activeElement === document.body), `${name}: Tab reached an inert app control`)
    }
    await screenshot(name)
    await page.keyboard.press('Escape')
    await dialog.waitFor({ state: 'hidden' })
  }
  for (const theme of ['light', 'dark']) {
    await page.setViewportSize({ width: 1280, height: 900 })
    await page.goto(origin)
    await page.getByRole('heading', { name: '练习工作台' }).waitFor()
    if (theme === 'dark') await button('切换至深色外观').click()
    await page.evaluate(() => {
      const api = window.go.service
      const profile = { id: 'ui-profile', name: '练习诊断服务', protocol: 'openai_responses', baseUrl: 'https://api.example.com/v1', apiKey: '', modelName: 'practice-model', maxContextTokens: 8192, maxOutputTokens: 2048, contextWindowSegments: 2, temperature: .2, isDefault: true }
      const template = { id: 'ui-template', name: 'CATTI 二口标准', systemPrompt: '请给出基于原文与译文的口译诊断。', userPromptTemplate: '原文：{{source_text}}\n译文：{{target_text}}\n语境：{{context_history}}', isDefault: true }
      api.ConfigService.ListLLMProfiles = async () => [profile]
      api.ConfigService.GetLLMProfile = async () => profile
      api.ConfigService.ListPromptTemplates = async () => [template]
      api.StorageService.PickLibraryFolder = async () => 'D:/Practice Library'
    })
    await check(`${theme}-dashboard`, () => screenshot(`${theme}-dashboard`))
    await button('删除 示例交传练习').click()
    await check(`${theme}-history-delete`, () => modal(`${theme}-history-delete`))

    await button('素材库').click()
    await page.getByRole('heading', { name: '素材库' }).waitFor()
    await check(`${theme}-library`, () => screenshot(`${theme}-library`))
    await button('新建文件夹').click()
    await check(`${theme}-folder-new`, () => modal(`${theme}-folder-new`))
    await button('重命名 CATTI 二口真题').click()
    await check(`${theme}-folder-rename`, () => modal(`${theme}-folder-rename`))
    await button('移动素材 年度经济论坛.mp3 到文件夹').click()
    await check(`${theme}-move`, () => modal(`${theme}-move`))
    await button('清空素材库').click()
    await check(`${theme}-library-empty`, () => modal(`${theme}-library-empty`))
    await button('多选素材').click()
    await page.getByRole('checkbox', { name: '选择素材 年度经济论坛.mp3' }).check()
    await check(`${theme}-selection`, () => screenshot(`${theme}-selection`))
    await page.setViewportSize({ width: 420, height: 820 })
    await check(`${theme}-selection-narrow`, () => screenshot(`${theme}-selection-narrow`))
    await page.getByRole('button', { name: '取消选择' }).click()
    assert(await button('多选素材').evaluate(el => el === document.activeElement), 'Selection cancel did not return focus')
    await page.setViewportSize({ width: 1280, height: 900 })
    await page.getByRole('button', { name: '打开回收站，1 项' }).click()
    await check(`${theme}-trash`, () => screenshot(`${theme}-trash`))
    await button('清空回收站').click()
    await check(`${theme}-trash-empty`, () => modal(`${theme}-trash-empty`))

    await button('工作台').click()
    await button('进入复盘').click()
    await page.getByRole('heading', { name: '双轨复盘' }).waitFor()
    await page.locator('.report summary').first().click()
    await page.locator('.review-track').first().click()
    await page.locator('.review-player').waitFor()
    await button('暂停回听').waitFor()
    await check(`${theme}-review`, () => screenshot(`${theme}-review`))
    await page.locator('.review-play-button').click()
    await page.locator('.export-menu > summary').click()
    await page.keyboard.press('Escape')
    assert(!(await page.locator('.export-menu').evaluate(el => el.open)), 'Export menu did not close with Escape')

    await page.getByRole('button', { name: '重新练习当前素材' }).click()
    await page.getByRole('heading', { name: '交传练习室' }).waitFor()
    await page.locator('input[type=range]').waitFor()
    await check(`${theme}-studio`, () => screenshot(`${theme}-studio`))

    await button('设置').click()
    for (const tab of ['语音识别模型', '运行依赖', '存储与路径', '大语言模型', '提示词模板', '外观']) {
      await button(tab).click()
      await page.locator('main').evaluate(el => { el.scrollTop = 0 })
      const slug = ({ '语音识别模型': 'asr', '运行依赖': 'runtime', '存储与路径': 'storage', '大语言模型': 'profiles', '提示词模板': 'prompts', '外观': 'appearance' })[tab]
      await check(`${theme}-settings-${slug}`, () => screenshot(`${theme}-settings-${slug}`))
      if (tab === '语音识别模型') {
        await page.getByRole('article', { name: /SenseVoice/ }).getByRole('button', { name: '删除模型', exact: true }).click()
        await check(`${theme}-asr-delete`, () => modal(`${theme}-asr-delete`))
      } else if (tab === '存储与路径') {
        await button('更改位置').click()
        await check(`${theme}-storage-migration`, () => modal(`${theme}-storage-migration`))
      } else if (tab === '大语言模型' || tab === '提示词模板') {
        await button('删除').click()
        await check(`${theme}-delete-${slug}`, () => modal(`${theme}-delete-${slug}`))
      }
      for (const width of [1024, 680, 420]) {
        await page.setViewportSize({ width, height: 900 })
        await check(`${theme}-${slug}-${width}`, () => measure(`${theme}-${slug}-${width}`))
      }
      await page.setViewportSize({ width: 1280, height: 900 })
    }
  }
  await page.emulateMedia({ reducedMotion: 'reduce', colorScheme: 'dark' })
  await page.locator('.appearance-choice').filter({ hasText: '跟随系统' }).click()
  await page.waitForFunction(() => document.documentElement.classList.contains('dark'))
  assert(await page.locator('html').evaluate(el => el.classList.contains('dark')), 'System dark mode was not applied')
  await page.emulateMedia({ colorScheme: 'light' })
  await page.waitForFunction(() => !document.documentElement.classList.contains('dark'))
  assert(!(await page.locator('html').evaluate(el => el.classList.contains('dark'))), 'Live system light change was not applied')
  await page.keyboard.press('Tab')
  const focus = await page.evaluate(() => ({ width: getComputedStyle(document.activeElement).outlineWidth, style: getComputedStyle(document.activeElement).outlineStyle }))
  assert(focus.style !== 'none' && parseFloat(focus.width) >= 2, 'Keyboard focus ring is missing')
  if (consoleErrors.length) failures.push({ name: 'browser-console', message: consoleErrors.join('; ') })
  const audit = { passed: failures.length === 0, screenshots: output, checks: results.length, failures }
  if (!audit.passed) throw new Error(JSON.stringify(audit))
  return audit
}
