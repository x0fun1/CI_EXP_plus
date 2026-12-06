const rate = 16000

export class Microphone {
  private context?: AudioContext
  private stream?: MediaStream
  private node?: AudioWorkletNode
  private analyser?: AnalyserNode
  private meter?: Float32Array<ArrayBuffer>
  private chunks: Float32Array[] = []
  private stopCapture?: () => void
  private closed = false

  async prepare(noiseSuppression: boolean) {
    if (this.closed) throw new Error('麦克风已释放。')
    if (this.stream?.active && this.context) {
      await this.context.resume()
      return
    }
    if (!navigator.mediaDevices?.getUserMedia || !window.AudioWorkletNode) {
      throw new Error('当前 WebView 无法使用麦克风。请检查 WebView 版本和系统麦克风权限。')
    }
    const context = new AudioContext()
    this.context = context
    try {
      await context.resume()
      const stream = await navigator.mediaDevices.getUserMedia({
        audio: { channelCount: { ideal: 1 }, echoCancellation: true, noiseSuppression },
      })
      this.stream = stream
      if (this.closed) throw new Error('麦克风已释放。')
      await context.audioWorklet.addModule(new URL('pcm-capture.js', document.baseURI).href)
      const input = context.createMediaStreamSource(stream)
      const analyser = context.createAnalyser()
      analyser.fftSize = 256
      const node = new AudioWorkletNode(context, 'pcm-recorder', { channelCount: 1, channelCountMode: 'explicit' })
      node.port.onmessage = ({ data }) => {
        if (data === 'stopped') this.stopCapture?.()
        else if (data instanceof Float32Array) this.chunks.push(data)
      }
      input.connect(analyser)
      analyser.connect(node)
      node.connect(context.destination) // The processor outputs silence and never monitors the microphone.
      this.node = node
      this.analyser = analyser
      this.meter = new Float32Array(analyser.fftSize)
    } catch (cause) {
      this.release()
      if (cause instanceof DOMException && ['NotAllowedError', 'PermissionDeniedError'].includes(cause.name)) {
        throw new Error('麦克风权限未开启。请在系统隐私设置和桌面应用中允许访问麦克风。')
      }
      if (cause instanceof DOMException && cause.name === 'NotFoundError') throw new Error('找不到麦克风，请连接设备后重试。')
      throw cause
    }
  }

  async beep() {
    const context = this.context
    if (!context) return
    await context.resume()
    const oscillator = context.createOscillator()
    const volume = context.createGain()
    const now = context.currentTime
    oscillator.frequency.value = 880
    volume.gain.setValueAtTime(0.0001, now)
    volume.gain.exponentialRampToValueAtTime(0.16, now + 0.014)
    volume.gain.exponentialRampToValueAtTime(0.0001, now + 0.13)
    oscillator.connect(volume).connect(context.destination)
    oscillator.start(now)
    oscillator.stop(now + 0.15)
    await new Promise<void>(resolve => {
      const timeout = window.setTimeout(resolve, 300)
      oscillator.onended = () => { window.clearTimeout(timeout); resolve() }
    })
    oscillator.disconnect()
    volume.disconnect()
  }

  start() {
    if (!this.node || !this.stream?.active) throw new Error('麦克风已断开，请连接设备后重试。')
    this.chunks = []
    this.node.port.postMessage('start')
  }

  level() {
    if (!this.analyser || !this.meter) return 0
    this.analyser.getFloatTimeDomainData(this.meter)
    let sum = 0
    for (const sample of this.meter) sum += sample * sample
    return Math.min(1, Math.sqrt(sum / this.meter.length) * 5)
  }

  async stop(): Promise<Blob> {
    const node = this.node
    const context = this.context
    if (!node || !context) throw new Error('没有可保存的录音。')
    await new Promise<void>((resolve, reject) => {
      const timeout = window.setTimeout(() => {
        this.stopCapture = undefined
        reject(new Error('麦克风未响应，请重试停止录音。'))
      }, 3500)
      this.stopCapture = () => { window.clearTimeout(timeout); this.stopCapture = undefined; resolve() }
      node.port.postMessage('stop')
    })
    const count = this.chunks.reduce((total, chunk) => total + chunk.length, 0)
    if (!count) throw new Error('没有采集到音频，请重新开始本段录音。')
    const sampleRate = context.sampleRate
    let signal: Float32Array
    if (sampleRate === rate) {
      const merged = new Float32Array(count)
      let cursor = 0
      for (const chunk of this.chunks) { merged.set(chunk, cursor); cursor += chunk.length }
      signal = merged
    } else {
      const offline = new OfflineAudioContext(1, Math.max(1, Math.round(count * rate / sampleRate)), rate)
      const input = offline.createBuffer(1, count, sampleRate)
      let cursor = 0
      const data = input.getChannelData(0)
      for (const chunk of this.chunks) { data.set(chunk, cursor); cursor += chunk.length }
      const source = offline.createBufferSource()
      source.buffer = input
      source.connect(offline.destination)
      source.start()
      signal = (await offline.startRendering()).getChannelData(0)
    }
    this.chunks = []
    return pcmWAV(signal)
  }

  release() {
    this.stream?.getTracks().forEach(track => track.stop())
    this.node?.disconnect()
    this.node?.port.close()
    if (this.context && this.context.state !== 'closed') void this.context.close().catch(() => {})
    this.stream = undefined
    this.node = undefined
    this.context = undefined
  }

  destroy() {
    this.closed = true
    this.release()
    this.chunks = []
  }
}

function pcmWAV(signal: Float32Array) {
  const bytes = new ArrayBuffer(44 + signal.length * 2)
  const header = new DataView(bytes)
  function tag(offset: number, label: string) {
    for (let i = 0; i < label.length; i++) header.setUint8(offset + i, label.charCodeAt(i))
  }
  tag(0, 'RIFF'); header.setUint32(4, bytes.byteLength - 8, true); tag(8, 'WAVE'); tag(12, 'fmt ')
  header.setUint32(16, 16, true); header.setUint16(20, 1, true); header.setUint16(22, 1, true)
  header.setUint32(24, rate, true); header.setUint32(28, rate * 2, true)
  header.setUint16(32, 2, true); header.setUint16(34, 16, true)
  tag(36, 'data'); header.setUint32(40, signal.length * 2, true)
  for (let i = 0; i < signal.length; i++) {
    const value = Math.max(-1, Math.min(1, signal[i]))
    header.setInt16(44 + i * 2, Math.round(value * (value < 0 ? 32768 : 32767)), true)
  }
  return new Blob([bytes], { type: 'audio/wav' })
}

export function wavBase64(wav: Blob): Promise<string> {
  return new Promise((resolve, reject) => {
    const reader = new FileReader()
    reader.onerror = () => reject(new Error('无法读取录音数据。'))
    reader.onload = () => resolve(String(reader.result).split(',', 2)[1] ?? '')
    reader.readAsDataURL(wav)
  })
}
