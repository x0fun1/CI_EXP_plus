const rate = 48000
export const checkpointMs = 20_000

export interface Capture {
  chunks: Float32Array[]
  sampleRate: number
}

export class Microphone {
  private context?: AudioContext
  private stream?: MediaStream
  private node?: AudioWorkletNode
  private analyser?: AnalyserNode
  private meter?: Float32Array<ArrayBuffer>
  private chunks: Float32Array[] = []
  private stopCapture?: () => void
  private onSamples?: () => void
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
        else if (data instanceof Float32Array) {
          this.chunks.push(data)
          this.onSamples?.()
        }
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

  start(disconnected?: () => void, onSamples?: () => void) {
    if (!this.node || !this.stream?.active) throw new Error('麦克风已断开，请连接设备后重试。')
    for (const input of this.stream.getAudioTracks()) input.onended = disconnected ?? null
    this.onSamples = onSamples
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

  // Drain only complete, exact windows. A partially consumed worklet block is
  // retained for the next window so a checkpoint never drops or repeats audio.
  takeWindow(durationMs: number): Capture | undefined {
    if (!this.context) return
    return takeWindow({ chunks: this.chunks, sampleRate: this.context.sampleRate }, durationMs)
  }

  async stopCaptureBuffer(): Promise<Capture> {
    this.onSamples = undefined
    const node = this.node
    const context = this.context
    if (!node || !context) throw new Error('没有可保存的录音。')
    await new Promise<void>((resolve, reject) => {
      const timeout = window.setTimeout(() => {
        this.stopCapture = undefined
        this.stopInputs()
        reject(new Error('麦克风未响应，请重试停止录音。'))
      }, 3500)
      this.stopCapture = () => { window.clearTimeout(timeout); this.stopCapture = undefined; resolve() }
      node.port.postMessage('stop')
    })
    const chunks = this.chunks
    this.chunks = []
    return { chunks, sampleRate: context.sampleRate }
  }

  private stopInputs() {
    this.stream?.getTracks().forEach(track => {
      track.onended = null
      if (track.readyState !== 'ended') track.stop()
    })
  }

  release() {
    this.onSamples = undefined
    this.stopInputs()
    this.chunks = []
    this.node?.disconnect()
    this.node?.port.close()
    if (this.context && this.context.state !== 'closed') void this.context.close().catch(() => {})
    this.stream = undefined
    this.node = undefined
    this.context = undefined
    this.analyser = undefined
    this.meter = undefined
  }

  destroy() {
    this.closed = true
    this.release()
    this.chunks = []
  }
}

export function takeWindow(capture: Capture, durationMs: number): Capture | undefined {
  const { chunks, sampleRate } = capture
  let remaining = Math.round(durationMs * sampleRate / 1000)
  for (const [index, block] of chunks.entries()) {
    if (remaining > block.length) {
      remaining -= block.length
      continue
    }
    const taken = chunks.splice(0, index + 1)
    if (remaining < block.length) {
      taken[index] = block.subarray(0, remaining)
      chunks.unshift(block.subarray(remaining))
    }
    return { chunks: taken, sampleRate }
  }
}

// Render at native speed. The final window ends at the source clock boundary,
// trimming or padding the last few samples without changing the speaker's pitch.
export async function renderWAV({ chunks, sampleRate }: Capture, durationMs?: number) {
  const count = chunks.reduce((total, chunk) => total + chunk.length, 0)
  if (!count) throw new Error('没有采集到音频，请检查麦克风后重试。')
  const length = durationMs === undefined ? Math.max(1, Math.round(count * rate / sampleRate)) : durationMs * (rate / 1000)
  if (sampleRate === rate && count === length) {
    const merged = new Float32Array(count)
    copyChunks(chunks, merged)
    return pcmWAV(merged)
  }
  const offline = new OfflineAudioContext(1, length, rate)
  const input = offline.createBuffer(1, count, sampleRate)
  copyChunks(chunks, input.getChannelData(0))
  const source = offline.createBufferSource()
  source.buffer = input
  source.connect(offline.destination)
  source.start()
  return pcmWAV((await offline.startRendering()).getChannelData(0))
}

function copyChunks(chunks: Float32Array[], output: Float32Array) {
  let cursor = 0
  for (const chunk of chunks) { output.set(chunk, cursor); cursor += chunk.length }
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
