import type { LiveActor, LiveEvent } from '../shared/live.ts';
import { WORK_STATUS_INDEX } from '../shared/work-status.ts';
import { pick, pickSlot } from '../shared/pickers.ts';
import { createOwnAnimation, type OwnAnimation } from './pet/animation/animation.ts';
import { createSpeechActivity } from './speech-activity.ts';

export function mountLiveStage(
  pets: string[],
  api: string,
  videoA: HTMLVideoElement,
  videoB: HTMLVideoElement,
  subtitle: HTMLElement,
  subtitleText: HTMLElement,
): void {
  document.title = 'Bothouse Live';
  document.body.classList.add('live-stage');
  if (pets.length === 1) {
    mountLiveActor(pets[0]!, api, videoA, videoB, subtitle, subtitleText);
    return;
  }
  document.body.classList.add('multi-live-stage');
  const character = videoA.parentElement!;
  for (const [index, id] of pets.entries()) {
    const panel = document.createElement('section');
    panel.className = 'live-actor';
    const name = document.createElement('span');
    name.className = 'live-actor-name';
    name.textContent = id;
    const avatar = index === 0 ? character : document.createElement('div');
    const front = index === 0 ? videoA : document.createElement('video');
    const back = index === 0 ? videoB : document.createElement('video');
    const caption = index === 0 ? subtitle : document.createElement('div');
    const words = index === 0 ? subtitleText : document.createElement('div');
    for (const video of [front, back]) {
      video.muted = true;
      video.playsInline = true;
    }
    avatar.setAttribute('aria-hidden', 'true');
    avatar.append(front, back);
    caption.classList.add('live-subtitle', 'message');
    caption.hidden = subtitle.hidden;
    caption.setAttribute('role', 'status');
    words.classList.add('live-subtitle-text');
    caption.append(words);
    panel.append(name, avatar, caption);
    document.body.append(panel);
    mountLiveActor(id, api, front, back, caption, words);
  }
}

function mountLiveActor(
  pet: string,
  api: string,
  videoA: HTMLVideoElement,
  videoB: HTMLVideoElement,
  subtitle: HTMLElement,
  subtitleText: HTMLElement,
): void {
  const character = videoA.parentElement!;
  character.classList.add('live-character');
  const panel = character.closest<HTMLElement>('.live-actor');
  if (panel) panel.hidden = true;
  const unlock = document.createElement('button');
  unlock.className = 'live-unlock';
  unlock.textContent = '点击播放声音';
  unlock.hidden = true;
  document.body.append(unlock);
  const stream = new EventSource(`/live/events?pet=${encodeURIComponent(pet)}&playback=1`);
  let player: OwnAnimation | undefined;
  let actor: LiveActor | undefined;
  let clip = '';
  let speech: HTMLAudioElement | undefined;
  let speechAck: string | undefined;
  let poseSeq = 0;
  let thinking = false;
  let audioContext: AudioContext | undefined;
  let stopSampling: (() => void) | undefined;
  let transition: number | undefined;

  function caption(text: string): void {
    subtitleText.textContent = text;
    subtitle.classList.toggle('visible', Boolean(text));
  }

  function animate(mode: 'idle' | 'talk' | 'turn' | 'think'): void {
    if (!actor || !player) return;
    const animations = actor.animations;
    const slot =
      mode === 'think'
        ? animations.events?.workStatus?.[WORK_STATUS_INDEX.thinking]
        : mode === 'talk'
          ? pick(animations.events?.whisper ?? [])
          : undefined;
    const pool = mode === 'turn' && animations.turn?.length ? animations.turn : animations.idle;
    const next = (slot && pickSlot(slot, clip)) || pick(pool, clip);
    if (!next || next === clip) return;
    clip = next;
    player.switchTo(clip, false, null);
  }

  // A pose update never acknowledges or releases the live playback slot.
  function speechPose(speaking: boolean): void {
    character.classList.toggle('speaking', speaking);
    animate(speaking ? 'talk' : 'idle');
    void fetch('/live/played', {
      method: 'POST',
      headers: { 'content-type': 'application/json' },
      body: JSON.stringify({ ack: speechAck, speaking, seq: ++poseSeq }),
    }).catch(() => {});
  }

  function monitorSpeech(): void {
    const audio = speech;
    const context = audioContext;
    if (
      stopSampling ||
      !audio ||
      audio.paused ||
      audio.readyState < audio.HAVE_FUTURE_DATA ||
      context?.state !== 'running'
    ) {
      return;
    }

    // The analyser passes the original TTS through to the stage's audio output.
    const analyser = context.createAnalyser();
    analyser.fftSize = 1024;
    const source = context.createMediaElementSource(audio);
    source.connect(analyser).connect(context.destination);
    const samples = new Float32Array(analyser.fftSize);
    const isSpeaking = createSpeechActivity();
    let talking = character.classList.contains('speaking');

    const sample = (now: number): void => {
      analyser.getFloatTimeDomainData(samples);
      const next = isSpeaking(samples, now);
      if (next !== talking) {
        talking = next;
        speechPose(talking);
      }
      frame = window.requestAnimationFrame(sample);
    };
    let frame = window.requestAnimationFrame(sample);
    stopSampling = () => {
      window.cancelAnimationFrame(frame);
      source.disconnect();
      analyser.disconnect();
    };
  }

  function interrupt(played = false): void {
    window.clearTimeout(transition);
    unlock.hidden = true;
    unlock.onclick = null;
    if (speech) {
      const previous = speech;
      speech = undefined;
      previous.pause();
      stopSampling?.();
      stopSampling = undefined;
      previous.removeAttribute('src');
      previous.load();
      previous.remove();
    }
    character.getAnimations().forEach((animation) => animation.cancel());
    character.classList.remove('speaking');
    caption('');
    if (speechAck) {
      const ack = speechAck;
      speechAck = undefined;
      void fetch('/live/played', {
        method: 'POST',
        headers: { 'content-type': 'application/json' },
        body: JSON.stringify({ ack, played }),
      }).catch(() => {});
    }
  }

  function stop(): void {
    thinking = false;
    interrupt();
    if (panel) panel.hidden = true;
    character.hidden = true;
    player?.dispose();
    player = undefined;
    actor = undefined;
    clip = '';
    for (const video of [videoA, videoB]) {
      video.pause();
      video.classList.remove('is-front');
      video.removeAttribute('src');
      video.load();
    }
  }

  function start(selected: LiveActor): void {
    stop();
    actor = selected;
    if (panel) panel.hidden = false;
    character.hidden = false;
    player = createOwnAnimation({
      videoA: () => videoA,
      videoB: () => videoB,
      cfg: () => selected,
      currentAnim: () => clip,
      workStatus: () => null,
      facing: () => 'left',
      assetBase: api,
      report: () => {},
      clearCuePlayback: () => {},
      onFrontReady: () => {},
      onEnded: () => {},
      isDragging: () => false,
      finishReaction: () => false,
      initiallyFrozen: false,
    });
    animate('idle');
  }

  function say(cue: Extract<LiveEvent, { type: 'say' }>): void {
    poseSeq = 0;
    const audio = new Audio(cue.audio);
    if (!audioContext && typeof AudioContext !== 'undefined') {
      audioContext = new AudioContext();
      audioContext.onstatechange = monitorSpeech;
    }
    speech = audio;
    speechAck = cue.ack;
    audio.hidden = true;
    document.body.append(audio);
    const words = Array.from(cue.text);
    const pages = Math.ceil(words.length / 32);
    const pageSize = Math.ceil(words.length / pages);
    const update = () => {
      if (speech !== audio || !Number.isFinite(audio.duration) || !audio.duration) return;
      const page = Math.min(pages - 1, Math.floor((audio.currentTime / audio.duration) * pages));
      caption(words.slice(page * pageSize, (page + 1) * pageSize).join(''));
    };
    const finish = (played: boolean) => {
      if (speech !== audio) return;
      interrupt(played);
      animate(thinking ? 'think' : 'idle');
    };
    audio.onplaying = () => {
      if (speech !== audio) return;
      unlock.hidden = true;
      monitorSpeech();
      if (!stopSampling) speechPose(true);
      update();
    };
    audio.ontimeupdate = update;
    audio.onended = () => finish(true);
    audio.onerror = () => finish(false);
    const play = () => {
      if (audioContext?.state === 'suspended') {
        void audioContext.resume().catch(() => {
          // The media element can still play when Web Audio is unavailable.
        });
      }
      void audio.play().catch((error: unknown) => {
        if (speech !== audio) return;
        if (error instanceof DOMException && error.name === 'NotAllowedError') unlock.hidden = false;
        else finish(false);
      });
    };
    unlock.onclick = play;
    play();
  }

  stream.onmessage = (message) => {
    const cue = JSON.parse(message.data) as LiveEvent;
    if (cue.type === 'stop') return stop();
    if (cue.type === 'start') return start(cue.actor);
    if (cue.type === 'reply-status') return;
    if (!actor) return;
    if (cue.type === 'thinking') {
      thinking = cue.active;
      if (!speech) animate(thinking ? 'think' : 'idle');
      return;
    }
    interrupt();
    if (cue.type === 'say') return say(cue);
    thinking = false;
    if (cue.type === 'transition') {
      animate('turn');
      character.animate(
        [
          { opacity: 0, transform: 'translateY(6%) scale(.94)' },
          { opacity: 1, transform: 'none' },
        ],
        { duration: 420, easing: 'ease-out' },
      );
      caption(cue.text);
      transition = window.setTimeout(() => {
        caption('');
        animate(thinking ? 'think' : 'idle');
      }, 2200);
    } else animate('idle');
  };
  stream.onerror = stop;
  window.addEventListener('pagehide', () => {
    stream.close();
    stop();
    void audioContext?.close();
  });
}
