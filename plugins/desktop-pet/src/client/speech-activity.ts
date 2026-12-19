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
