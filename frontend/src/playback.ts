export function waitForMedia(element: HTMLMediaElement, url: string, signal: AbortSignal): Promise<void> {
  if (signal.aborted) return Promise.reject(signal.reason)
  if (element.src === url && element.readyState >= 1 && !element.error) return Promise.resolve()
  return new Promise((resolve, reject) => {
    const timeout = window.setTimeout(() => settle(new Error('读取音频超时，请重试。')), 15000)
    const loaded = () => settle()
    const badFile = () => settle(new Error('无法播放音频，请检查文件是否可读取。'))
    const abort = () => settle(signal.reason)
    function settle(cause?: unknown) {
      window.clearTimeout(timeout)
      element.removeEventListener('loadedmetadata', loaded)
      element.removeEventListener('error', badFile)
      signal.removeEventListener('abort', abort)
      if (cause) reject(cause)
      else resolve()
    }
    element.addEventListener('loadedmetadata', loaded)
    element.addEventListener('error', badFile)
    signal.addEventListener('abort', abort, { once: true })
    element.src = url
    element.load()
  })
}
