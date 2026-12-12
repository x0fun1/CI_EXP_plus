import { services, type RecordingDraft, type Segment } from './api'
import { checkpointMs, Microphone, renderWAV, takeWindow, wavBase64, type Capture } from './recorder'

// One logical translation can span many bounded IPC calls. Only remove a
// window after Go acknowledges it. Retrying uses the same take and part IDs.
export class ConsecutiveCapture {
  private pending?: Capture
  private writing?: Promise<void>
  private remainder?: Capture
  private parts = 0
  private stopping = false
  private result?: Segment

  constructor(
    private mic: Microphone, private sessionID: string, private start: number, private end: number,
    private id: string = crypto.randomUUID(),
  ) {}

  static recover(mic: Microphone, sessionID: string, draft: RecordingDraft) {
    const take = new ConsecutiveCapture(mic, sessionID, draft.start, draft.end, draft.id)
    take.parts = draft.parts
    take.remainder = { chunks: [], sampleRate: 48000 }
    return take
  }

  record(saved: (ms: number) => void, interrupted: (error: unknown) => void) {
    this.mic.start(() => interrupted(new Error('麦克风已断开，已停止录音。')), () => {
      if (this.writing || this.stopping || this.pending) return
      this.pending = this.mic.takeWindow(checkpointMs)
      if (!this.pending) return
      this.writing = this.append().then(() => saved(this.parts * checkpointMs))
        .catch(cause => { if (!this.stopping) interrupted(cause) })
        .finally(() => { this.writing = undefined })
    })
  }

  private async append() {
    const wav = await renderWAV(this.pending!)
    await services().SegmentService.AppendRecordingPart(
      this.sessionID, this.id, this.start, this.end, this.parts + 1, await wavBase64(wav),
    )
    this.parts++
    this.pending = undefined
  }

  async stop() {
    this.stopping = true
    this.remainder ??= await this.mic.stopCaptureBuffer()
    await this.writing
  }

  async finish(): Promise<Segment> {
    if (this.result) return this.result
    await this.stop()
    const remainder = this.remainder!
    if (this.pending) await this.append()
    // Flush any backlog in bounded windows, including time spent minimized.
    while ((this.pending = takeWindow(remainder, checkpointMs))) await this.append()
    const { SegmentService } = services()
    if (!this.parts) {
      // Fast path for the common short answer.
      this.result = await SegmentService.SaveRecording(
        this.sessionID, this.start, this.end, await wavBase64(await renderWAV(remainder)),
      )
    } else {
      if (remainder.chunks.length) {
        this.pending = remainder
        this.remainder = { chunks: [], sampleRate: this.pending.sampleRate }
        await this.append()
      }
      this.result = await SegmentService.FinishRecordingParts(this.sessionID, this.id, this.parts)
    }
    return this.result
  }

  async discard() {
    await this.writing
    await services().SegmentService.DiscardRecordingParts(this.sessionID, this.id)
    this.mic.release()
  }
}
