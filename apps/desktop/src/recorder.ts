/** What every speech model takes: 16 kHz, one channel, 16 bits. */
export const RATE = 16_000;

/**
 * The Hub closes a socket that sends over 16MB. A recording travels as base64 in
 * an instruction that is sealed and becomes base64 again, 57KB for each second.
 */
export const MAX_SECONDS = 240;

export type Recording = {
  /** Ends the recording and returns it as a WAV file. */
  finish: () => Uint8Array<ArrayBuffer>;
  cancel: () => void;
};

/** Runs beside the page, so that a busy page loses no sound. */
const WORKLET = `registerProcessor("recorder", class extends AudioWorkletProcessor {
  samples = new Float32Array(800);
  length = 0;
  process([[channel]]) {
    for (const sample of channel ?? []) {
      this.samples[this.length++] = sample;
      if (this.length < this.samples.length) continue;
      this.port.postMessage(this.samples);
      this.length = 0;
    }
    return true;
  }
});`;

export function toWav(chunks: Float32Array[]): Uint8Array<ArrayBuffer> {
  const samples = chunks.reduce((sum, chunk) => sum + chunk.length, 0);
  const wav = new DataView(new ArrayBuffer(44 + 2 * samples));
  const text = (at: number, value: string) => [...value].forEach((char, i) => wav.setUint8(at + i, char.charCodeAt(0)));
  text(0, "RIFF");
  wav.setUint32(4, 36 + 2 * samples, true);
  text(8, "WAVEfmt ");
  wav.setUint32(16, 16, true);
  wav.setUint16(20, 1, true);
  wav.setUint16(22, 1, true);
  wav.setUint32(24, RATE, true);
  wav.setUint32(28, 2 * RATE, true);
  wav.setUint16(32, 2, true);
  wav.setUint16(34, 16, true);
  text(36, "data");
  wav.setUint32(40, 2 * samples, true);
  let at = 44;
  for (const chunk of chunks) {
    for (const sample of chunk) {
      wav.setInt16(at, Math.round(Math.max(-1, Math.min(1, sample)) * 32767), true);
      at += 2;
    }
  }
  return new Uint8Array(wav.buffer);
}

function reason(cause: unknown): Error {
  const name = cause instanceof DOMException ? cause.name : "";
  if (name === "NotAllowedError") return new Error("マイクを使えません。OS の設定で、アプリにマイクの使用を許可してください");
  if (name === "NotFoundError") return new Error("マイクが見つかりません");
  if (name === "NotReadableError") return new Error("マイクを開けません。ほかのアプリが使っていないか確かめてください");
  return cause instanceof Error ? cause : new Error(String(cause));
}

/**
 * `onSound` gets the seconds recorded so far and how loud the last part was, from
 * 0 to 1. `onEnd` is called when the recording cannot go on: it is as long as it
 * may be, or the microphone is gone.
 */
export async function record(onSound: (seconds: number, level: number) => void, onEnd: () => void): Promise<Recording> {
  let stream: MediaStream;
  try {
    stream = await navigator.mediaDevices.getUserMedia({ audio: { channelCount: 1, noiseSuppression: true, autoGainControl: true } });
  } catch (cause) {
    throw reason(cause);
  }
  const context = new AudioContext({ sampleRate: RATE });
  const chunks: Float32Array[] = [];
  let open = true;
  const close = () => {
    open = false;
    for (const track of stream.getTracks()) track.stop();
    void context.close();
  };
  try {
    const url = URL.createObjectURL(new Blob([WORKLET], { type: "text/javascript" }));
    await context.audioWorklet.addModule(url).finally(() => URL.revokeObjectURL(url));
    const node = new AudioWorkletNode(context, "recorder", { numberOfOutputs: 0 });
    node.port.onmessage = ({ data }: MessageEvent<Float32Array>) => {
      if (!open) return;
      chunks.push(data);
      const seconds = (chunks.length * data.length) / RATE;
      const power = Math.sqrt(data.reduce((sum, sample) => sum + sample * sample, 0) / data.length);
      // Speech lies between about -50 and -10 dB.
      onSound(seconds, Math.max(0, Math.min(1, (20 * Math.log10(power + 1e-6) + 50) / 40)));
      if (seconds >= MAX_SECONDS) onEnd();
    };
    context.createMediaStreamSource(stream).connect(node);
    stream.getAudioTracks()[0].onended = () => open && onEnd();
    await context.resume();
  } catch (cause) {
    close();
    throw reason(cause);
  }
  return {
    finish: () => {
      close();
      return toWav(chunks);
    },
    cancel: close,
  };
}
