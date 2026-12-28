import { getMenuText } from '../locales/menu/index.ts';
import { flattenConfigPets } from '../shared/config.ts';
import { ROUTE_SEGMENT } from '../shared/constants.ts';
import { pick, pickSlot } from '../shared/pickers.ts';
import { fetchState, readSay, readWorkStatus, type PollState } from '../shared/state.ts';
import type { Animations, Pet } from '../shared/types.ts';
import { memeImageUrl } from '../shared/whisper.ts';
import { workActivityText, WORK_STATUS_INDEX, type WorkStatusSnapshot } from '../shared/work-status.ts';
import { createOwnAnimation, type OwnAnimation } from './pet/animation/animation.ts';
import { mountLiveStage } from './live-stage.ts';
import { runStatePoll } from './pet/state-poll.ts';
import { BUBBLE_DURATION_MS, STATE_FALLBACK_MS, STATE_WAIT_MS } from './pet/timings.ts';

const params = new URLSearchParams(location.search);
const requestedPet = params.get('pet')?.trim();
const directory = new URL('.', location.href).pathname.slice(0, -1);
const api = directory.endsWith(ROUTE_SEGMENT) ? directory : directory + ROUTE_SEGMENT;

const videoA = document.querySelector<HTMLVideoElement>('#video-a')!;
const videoB = document.querySelector<HTMLVideoElement>('#video-b')!;
const bubble = document.querySelector<HTMLElement>('#bubble')!;
const bubbleImage = document.querySelector<HTMLImageElement>('#bubble-image')!;
const bubbleText = document.querySelector<HTMLElement>('#bubble-text')!;
const subtitle = document.querySelector<HTMLElement>('#subtitle')!;
const subtitleText = document.querySelector<HTMLElement>('#subtitle-text')!;
const style = document.documentElement.style;

function numberOption(key: string, fallback: number, min: number, max: number): number {
  const option = params.get(key)?.trim();
  if (!option || !/^\d+$/.test(option)) return fallback;
  return Math.min(max, Math.max(min, Number(option)));
}

subtitle.hidden = params.get('subtitle') === '0';
document.body.classList.toggle('subtitles-off', subtitle.hidden);
style.setProperty('--subtitle-size', numberOption('subtitleSize', 28, 12, 72) + 'px');
style.setProperty('--subtitle-lines', String(numberOption('subtitleLines', 3, 1, 5)));
const color = params.get('subtitleColor')?.replace(/^#/, '') ?? '';
if (/^(?:[a-f\d]{3}|[a-f\d]{6})$/i.test(color)) style.setProperty('--subtitle-color', '#' + color);

type OverlayPet = Pet & { animations: Animations };

let pet: OverlayPet | undefined;
let player: OwnAnimation | undefined;
let clip = '';
let work: WorkStatusSnapshot | null = null;
let menuText = getMenuText(undefined, navigator.language);
let messageKind: 'speech' | 'work' | undefined;
let messageTimer: number | undefined;

function hideMessage(): void {
  window.clearTimeout(messageTimer);
  messageKind = undefined;
  bubble.classList.remove('visible');
  subtitle.classList.remove('visible');
}

function showMessage(kind: 'speech' | 'work', text: string, duration: number, image?: string): void {
  window.clearTimeout(messageTimer);
  messageKind = kind;
  bubbleText.textContent = text;
  bubbleImage.hidden = !image;
  if (image) bubbleImage.src = image;
  else bubbleImage.removeAttribute('src');
  bubble.classList.add('visible');
  if (!subtitle.hidden) {
    subtitleText.textContent = text;
    subtitle.classList.add('visible');
  }
  messageTimer = window.setTimeout(hideMessage, Math.min(duration, 2_147_483_647));
}

function play(name: string | undefined, once: boolean): void {
  if (!name) return;
  clip = name;
  player?.switchTo(name, once, null);
}

function playWorkOrIdle(includeTerminal = false): void {
  const animations = pet?.animations;
  if (!animations) return;
  const state = work?.state;
  const terminal = state === 'success' || state === 'error';
  const slot =
    state && (!terminal || includeTerminal) ? animations.events?.workStatus?.[WORK_STATUS_INDEX[state]] : undefined;
  if (slot !== undefined) {
    play(pickSlot(slot, clip), terminal || (Array.isArray(slot) && slot.length > 1));
    return;
  }
  play(pick(animations.idle, clip), animations.idle.length > 1);
}

function applyWork(next: WorkStatusSnapshot | null, force = false): void {
  const own = pet && next?.pets?.[pet.id];
  const target =
    pet?.workStatusEnabled && next
      ? own
        ? { ...own, task: own.task ?? workActivityText(own.activity, menuText) ?? null }
        : next
      : null;
  const state = target?.state ?? null;
  const changed = state !== (work?.state ?? null);
  const textChanged = target?.task !== work?.task;
  work = target;
  if (changed || force) playWorkOrIdle(true);
  if (!state) {
    if (messageKind === 'work') hideMessage();
    return;
  }
  if (messageKind === 'speech' || (!changed && !textChanged)) return;
  const lines = pet?.workStatusTexts?.[WORK_STATUS_INDEX[state]] ?? [];
  const text = target?.task ?? pick(lines);
  if (text) showMessage('work', text, BUBBLE_DURATION_MS);
}

let alive = true;
let appliedConfig: number | undefined;
let configLoaded = false;
let loading = false;

async function loadPet(revision: number | undefined): Promise<void> {
  if (loading || (configLoaded && appliedConfig === revision)) return;
  loading = true;
  try {
    const response = await fetch(api + '/config', { cache: 'no-store', signal: AbortSignal.timeout(5_000) });
    if (!response.ok) return;
    const merged = await response.json();
    if (!alive || !merged || merged.ok === false) return;
    menuText = getMenuText(merged.main?.locale, navigator.language);
    const pets = flattenConfigPets(merged, navigator.language);
    const selected = pets.find(({ id }) => id === (requestedPet || 'main')) ?? (requestedPet ? undefined : pets[0]);
    const previousId = pet?.id;
    pet = selected?.animations ? { ...selected, animations: selected.animations } : undefined;
    appliedConfig = revision;
    configLoaded = true;
    if (previousId !== pet?.id) hideMessage();
    if (!pet) {
      player?.dispose();
      player = undefined;
      videoA.classList.remove('is-front');
      videoB.classList.remove('is-front');
      videoA.pause();
      videoB.pause();
      work = null;
      return;
    }
    player ??= createOwnAnimation({
      videoA: () => videoA,
      videoB: () => videoB,
      cfg: () => pet!,
      currentAnim: () => clip,
      workStatus: () => work,
      facing: () => 'left',
      assetBase: api,
      report: () => {},
      clearCuePlayback: () => {},
      onFrontReady: () => {},
      onEnded: (cue) => {
        if (cue.kind === 'work-rotate') play(cue.anim, true);
        else if (cue.kind !== 'ignore') playWorkOrIdle();
      },
      isDragging: () => false,
      finishReaction: () => false,
      initiallyFrozen: false,
    });
    applyWork(snapshot?.sections.workStatus ? readWorkStatus(snapshot.sections.workStatus) : null, true);
  } catch {
    // The next successful poll retries transient config failures.
  } finally {
    loading = false;
  }
}

let snapshot: PollState | undefined;
if (location.pathname.endsWith('/live')) {
  const stagePets = [...new Set((params.get('pets') ?? '').split(',').map((id) => id.trim()).filter(Boolean))];
  mountLiveStage(stagePets.length ? stagePets : [requestedPet || 'main'], api, videoA, videoB, subtitle, subtitleText);
} else void runStatePoll({
  fetch: (wait) => fetchState(api + '/state', wait),
  isAlive: () => alive,
  waitMs: STATE_WAIT_MS,
  fallbackMs: STATE_FALLBACK_MS,
  onState: (next) => {
    const previous = snapshot;
    snapshot = next;
    const restarted = (next.counter ?? 0) < (previous?.counter ?? 0);
    if (restarted) {
      configLoaded = false;
      hideMessage();
    }
    void loadPet(next.sections.config?.counter);
    if (!pet) return;

    const say = next.pets[pet.id]?.say;
    if (previous && !restarted && say && previous.pets[pet.id]?.say?.counter !== say.counter) {
      const cue = readSay(say);
      if (cue?.kind === 'clear') {
        if (messageKind === 'speech') hideMessage();
      } else if (cue && !cue.chatReply) {
        if (cue.duration !== 0) {
          const image = cue.url ?? (cue.image ? memeImageUrl(cue.image, api, pet.assetRoot) : undefined);
          showMessage('speech', cue.text, cue.duration ?? BUBBLE_DURATION_MS, image);
        }
        if (cue.anim !== false) {
          const slot = pick(pet.animations.events?.whisper ?? [], clip);
          if (slot !== undefined) play(pickSlot(slot, clip), true);
        }
      }
    }
    const workLeaf = next.sections.workStatus;
    if (!previous || restarted || workLeaf?.counter !== previous.sections.workStatus?.counter) {
      applyWork(workLeaf ? readWorkStatus(workLeaf) : null);
    }
  },
});

document.addEventListener('contextmenu', (event) => event.preventDefault());
window.addEventListener('pagehide', (event) => {
  if (event.persisted) return;
  alive = false;
  player?.dispose();
  hideMessage();
});
