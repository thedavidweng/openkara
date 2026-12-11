class PCMCapture extends AudioWorkletProcessor {
  constructor() {
    super();
    this.pending = new Float32Array(128);
    this.filled = 0;
  }

  process(inputs) {
    const input = inputs[0] && inputs[0][0];
    if (!input || input.length === 0) return true;
    let offset = 0;
    while (offset < input.length) {
      const count = Math.min(input.length - offset, this.pending.length - this.filled);
      this.pending.set(input.subarray(offset, offset + count), this.filled);
      this.filled += count;
      offset += count;
      if (this.filled === this.pending.length) this.flush();
    }
    return true;
  }

  flush() {
    const bytes = new ArrayBuffer(this.pending.length * 2);
    const view = new DataView(bytes);
    let peak = 0;
    for (let index = 0; index < this.pending.length; index += 1) {
      const sample = this.pending[index];
      peak = Math.max(peak, Math.abs(sample));
      const clipped = Math.max(-1, Math.min(1, sample));
      view.setInt16(index * 2, Math.round(clipped * 32767), true);
    }
    this.port.postMessage({ pcm: bytes, peak }, [bytes]);
    this.filled = 0;
    this.pending.fill(0);
  }
}

registerProcessor("pcm-capture", PCMCapture);
