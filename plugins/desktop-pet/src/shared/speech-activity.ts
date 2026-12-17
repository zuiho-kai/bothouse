const OPEN_LEVEL = 0.02;
const KEEP_OPEN_LEVEL = 0.012;
const RELEASE_MS = 120;

/** Track speech using the RMS of each audio window and hold through short gaps. */
export function createSpeechActivity(): (samples: Float32Array, now: number) => boolean {
  let speaking = false;
  let lastVoice = 0;

  return (samples, now) => {
    let power = 0;
    for (const sample of samples) power += sample * sample;
    const threshold = speaking ? KEEP_OPEN_LEVEL : OPEN_LEVEL;
    if (power >= samples.length * threshold ** 2) {
      lastVoice = now;
      speaking = true;
    } else if (now - lastVoice >= RELEASE_MS) {
      speaking = false;
    }
    return speaking;
  };
}

let context: AudioContext | undefined;

/** Observe the audio element already playing the reply. */
export function monitorSpeechAudio(audio: HTMLAudioElement, onSpeech: (speaking: boolean) => void): () => void {
  if (typeof AudioContext === 'undefined') return () => {};
  const output = (context ??= new AudioContext());
  let stopped = false;
  let disconnect: (() => void) | undefined;

  const start = (): void => {
    if (stopped || audio.paused || audio.ended || output.state !== 'running') return;
    const analyser = output.createAnalyser();
    analyser.fftSize = 1024;
    analyser.connect(output.destination);
    const source = output.createMediaElementSource(audio);
    source.connect(analyser);
    const samples = new Float32Array(analyser.fftSize);
    const isSpeaking = createSpeechActivity();
    let speaking = false;
    const sample = (now: number): void => {
      analyser.getFloatTimeDomainData(samples);
      const next = isSpeaking(samples, now);
      if (next !== speaking) {
        speaking = next;
        onSpeech(speaking);
      }
      frame = window.requestAnimationFrame(sample);
    };
    let frame = window.requestAnimationFrame(sample);
    disconnect = () => {
      window.cancelAnimationFrame(frame);
      source.disconnect();
      analyser.disconnect();
      if (speaking) onSpeech(false);
    };
  };

  if (output.state === 'running') start();
  else
    void output
      .resume()
      .then(start)
      .catch(() => {});
  return () => {
    stopped = true;
    disconnect?.();
  };
}
