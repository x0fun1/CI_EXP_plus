import { services, type Segment } from './api'
import { Microphone, renderWAV, wavBase64, type Capture } from './recorder'

export const tailMs = 5000
const checkpointMs = 20_000

interface RecordingWindow {
  start: number
  end: number
  duration: number
  capture: Capture
  wav?: Blob
}

// The worklet keeps recording while the preceding window is converted and
// committed. Stop takes one last snapshot before waiting for any disk writes.
export class SimultaneousCapture {
  private pending: RecordingWindow[] = []
  private cursor = 0
  private writing?: Promise<void>
  private stopping?: { position: number; extraMs: number }

  constructor(private mic: Microphone, private sessionID: string, private saved: (segment: Segment) => void) {}

  start(position: number, disconnected: () => void) {
    this.cursor = position
    this.mic.start(disconnected)
  }

  checkpoint(position: number, duration: number, failed: (cause: unknown) => void) {
    if (this.writing || position - this.cursor < checkpointMs || duration - position < 2000) return
    const capture = this.mic.takeWindow(checkpointMs)
    if (!capture) return
    const start = this.cursor
    this.cursor += checkpointMs
    this.pending.push({ start, end: this.cursor, duration: checkpointMs, capture })
    void this.flush().catch(failed)
  }

  async stop(position: number, extraMs: number) {
    this.stopping = { position, extraMs }
    await this.finishBuffer()
    await this.flush()
  }

  async retry() {
    if (this.stopping) await this.finishBuffer()
    await this.flush()
  }

  private async finishBuffer() {
    const { position, extraMs } = this.stopping!
    const capture = await this.mic.stopCaptureBuffer()
    this.stopping = undefined
    this.mic.release()
    if (position > this.cursor) {
      this.pending.push({ start: this.cursor, end: position, duration: position - this.cursor + extraMs, capture })
    }
  }

  private async flush() {
    if (this.writing) await this.writing
    if (!this.pending.length) return
    this.writing = this.writePending().finally(() => { this.writing = undefined })
    await this.writing
  }

  private async writePending() {
    while (this.pending.length) {
      const part = this.pending[0]
      part.wav ??= await renderWAV(part.capture, part.duration)
      part.capture.chunks = []
      const segment = await services().SegmentService.SaveSimultaneousRecording(
        this.sessionID, part.start, part.end, await wavBase64(part.wav),
      )
      this.pending.shift()
      this.saved(segment)
    }
  }

  discard() {
    this.pending = []
    this.stopping = undefined
    this.mic.release()
  }
}
