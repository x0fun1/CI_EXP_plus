class PCMRecorder extends AudioWorkletProcessor {
  recording = false
  buffer = new Float32Array(4096)
  offset = 0

  constructor() {
    super()
    this.port.onmessage = ({ data }) => {
      if (data === 'start') {
        this.offset = 0
        this.recording = true
      } else if (data === 'stop') {
        this.recording = false
        this.flush()
        this.port.postMessage('stopped')
      }
    }
  }

  flush() {
    if (!this.offset) return
    const samples = this.offset === this.buffer.length ? this.buffer : this.buffer.slice(0, this.offset)
    this.port.postMessage(samples, [samples.buffer])
    this.buffer = new Float32Array(4096)
    this.offset = 0
  }

  process(inputs) {
    const channel = inputs[0]?.[0]
    if (this.recording && channel) {
      let start = 0
      while (start < channel.length) {
        const size = Math.min(channel.length - start, this.buffer.length - this.offset)
        this.buffer.set(channel.subarray(start, start + size), this.offset)
        this.offset += size
        start += size
        if (this.offset === this.buffer.length) this.flush()
      }
    }
    return true
  }
}

registerProcessor('pcm-recorder', PCMRecorder)
