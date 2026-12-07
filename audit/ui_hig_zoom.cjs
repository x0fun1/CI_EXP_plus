// Run after ui_hig_regression.cjs in a session with its synthetic services.
// Uses real keyboard input against the current production preview; no user data.
async (page) => {
  const origin = 'http://127.0.0.1:5192'
  const output = 'output/playwright/hig-upgrade'
  const scenarios = [], failures = []
  const settle = () => page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))))
  const button = name => page.getByRole('button', { name, exact: true })
  const assert = (condition, message) => { if (!condition) throw new Error(message) }

  async function focusMeasurement(direction, step) {
    return page.evaluate(({ direction, step }) => {
      const focused = document.activeElement
      const toolbar = document.querySelector('.library-toolbar')
      const crumbs = document.querySelector('.library-breadcrumbs')
      const main = document.querySelector('main')
      const rect = element => {
        const r = element.getBoundingClientRect()
        return { left: r.left, right: r.right, top: r.top, bottom: r.bottom, width: r.width, height: r.height }
      }
      const target = rect(focused), bar = rect(toolbar), breadcrumb = rect(crumbs)
      const inToolbar = toolbar.contains(focused)
      const inCrumbs = crumbs.contains(focused)
      const overlapsBreadcrumb = inToolbar && !inCrumbs && target.left < breadcrumb.right - 1 && target.right > breadcrumb.left + 1
        && target.top < breadcrumb.bottom - 1 && target.bottom > breadcrumb.top + 1
      const clipped = inToolbar && (target.top < bar.top + toolbar.clientTop - 1
        || target.bottom > bar.top + toolbar.clientTop + toolbar.clientHeight + 1)
      return { direction, step, name: focused.getAttribute('aria-label') || focused.textContent.trim(), inToolbar, inCrumbs,
        target, toolbar: bar, breadcrumb, toolbarScrollTop: toolbar.scrollTop, toolbarScrollHeight: toolbar.scrollHeight,
        toolbarClientHeight: toolbar.clientHeight, mainScrollTop: main.scrollTop, overlapsBreadcrumb, clipped }
    }, { direction, step })
  }

  try {
    for (const width of [420, 680]) {
      for (const fontSize of [24, 32]) {
        const name = `zoom-library-${width}-${fontSize}`
        const result = { name, width, fontSize, keyboard: [], screenshots: [] }
        scenarios.push(result)
        try {
          await page.setViewportSize({ width, height: 820 })
          await page.goto(origin)
          await page.getByRole('heading', { name: '练习工作台' }).waitFor()
          await page.evaluate(fontSize => { document.documentElement.style.fontSize = `${fontSize}px` }, fontSize)
          await button('素材库').click()
          await page.getByRole('heading', { name: '素材库', exact: true }).waitFor()
          await button('多选素材').click()
          // At 200% root text size, the toolbar can push the second virtual
          // row beyond overscan. Scroll the real viewport before locating it.
          await page.locator('main').evaluate(element => { element.scrollTop = element.scrollHeight })
          await settle()
          await page.getByRole('checkbox', { name: '选择素材 年度经济论坛.mp3', exact: true }).check()
          await settle()

          result.layout = await page.evaluate(() => {
            const main = document.querySelector('main')
            const pageRoot = document.querySelector('.library-page')
            const pill = document.querySelector('.library-selection')
            const toolbar = document.querySelector('.library-toolbar')
            const rect = element => {
              const r = element.getBoundingClientRect()
              return { left: r.left, right: r.right, top: r.top, bottom: r.bottom, width: r.width, height: r.height }
            }
            const mainRect = rect(main)
            const pageStyle = getComputedStyle(pageRoot)
            return {
              viewport: innerWidth, documentWidth: document.documentElement.scrollWidth,
              mainClientWidth: main.clientWidth, mainScrollWidth: main.scrollWidth,
              contentLeft: mainRect.left + parseFloat(pageStyle.paddingLeft),
              contentRight: mainRect.right - parseFloat(pageStyle.paddingRight),
              pill: rect(pill), toolbar: rect(toolbar), mainClientHeight: main.clientHeight,
              toolbarScrollHeight: toolbar.scrollHeight, toolbarClientHeight: toolbar.clientHeight,
              pillChildren: [...pill.children].filter(element => element.getClientRects().length).map(element => ({ name: element.getAttribute('aria-label') || element.textContent.trim(), ...rect(element) })),
              cards: [...document.querySelectorAll('.library-page ul > li')].map(element => {
                const box = rect(element)
                return { name: element.querySelector('h2,[title]')?.textContent.trim(), ...box,
                  clientHeight: element.clientHeight, scrollHeight: element.scrollHeight,
                  contentBottom: Math.max(...[...element.children].map(child => child.getBoundingClientRect().bottom)) }
              }),
            }
          })
          const layout = result.layout
          assert(layout.documentWidth <= width + 1 && layout.mainScrollWidth <= layout.mainClientWidth + 1,
            `Horizontal overflow: ${JSON.stringify(layout)}`)
          assert(layout.pill.left >= layout.contentLeft - 1 && layout.pill.right <= layout.contentRight + 1,
            `Floating pill leaves content bounds: ${JSON.stringify(layout)}`)
          assert(layout.pillChildren.every(child => child.left >= layout.pill.left - 1 && child.right <= layout.pill.right + 1),
            `Floating pill child overflows: ${JSON.stringify(layout.pillChildren)}`)
          assert(layout.cards.length > 0 && layout.cards.every(card => card.contentBottom <= card.bottom + 1 && card.scrollHeight <= card.clientHeight + 1),
            `Card content exceeds virtual height: ${JSON.stringify(layout.cards)}`)
          assert(layout.toolbar.height <= Math.max(64, Math.floor(layout.mainClientHeight * .4)) + 1,
            `Toolbar exceeds its height limit: ${JSON.stringify(layout)}`)

          const toolbar = page.locator('.library-toolbar')
          await toolbar.evaluate(element => { element.scrollTop = 0 })
          await button('全部素材').focus()
          await settle()
          const count = await toolbar.locator('button').count()
          result.keyboard.push(await focusMeasurement('Tab', 0))
          for (let step = 1; step < count; step++) {
            await page.keyboard.press('Tab')
            await settle()
            result.keyboard.push(await focusMeasurement('Tab', step))
          }
          const forwardScreenshot = `${output}/${name}-tab.png`
          await page.screenshot({ path: forwardScreenshot, animations: 'disabled' })
          result.screenshots.push(forwardScreenshot)
          for (let step = 1; step < count; step++) {
            await page.keyboard.press('Shift+Tab')
            await settle()
            const measurement = await focusMeasurement('Shift+Tab', step)
            result.keyboard.push(measurement)
            if ((measurement.overlapsBreadcrumb || measurement.clipped) && !result.obscuredScreenshot) {
              result.obscuredScreenshot = `${output}/${name}-obscured.png`
              await page.screenshot({ path: result.obscuredScreenshot, animations: 'disabled' })
              result.screenshots.push(result.obscuredScreenshot)
            }
          }
          const reverseScreenshot = `${output}/${name}-shift-tab.png`
          await page.screenshot({ path: reverseScreenshot, animations: 'disabled' })
          result.screenshots.push(reverseScreenshot)
          const bad = result.keyboard.filter(item => !item.inToolbar || item.overlapsBreadcrumb || item.clipped)
          result.pass = bad.length === 0
          if (bad.length) failures.push({ name, kind: 'toolbar-keyboard', evidence: bad })
        } catch (error) {
          result.pass = false
          result.error = error.message
          failures.push({ name, kind: 'layout-or-flow', message: error.message })
          const screenshot = `${output}/${name}-failure.png`
          await page.screenshot({ path: screenshot, animations: 'disabled' })
          result.screenshots.push(screenshot)
        }
      }
    }
  } finally {
    await page.evaluate(() => { document.documentElement.style.removeProperty('font-size') })
    await page.setViewportSize({ width: 1280, height: 900 })
  }
  return { passed: failures.length === 0, checks: scenarios.length, failures, scenarios }
}
