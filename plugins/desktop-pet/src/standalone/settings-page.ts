/**
 * 本机设置页的三份静态资源：HTML、CSS 与脚本。
 *
 * 只在本机回环上由 ./server 提供；不包含构建步骤，也不依赖外部 CDN。
 * 必须始终成立：脚本从地址片段读一次令牌后立刻清掉片段；页面不内联脚本与样式，
 * 以便 CSP 保持 default-src 'none'。
 * @module dsh-pet/src/standalone/settings-page
 */
import { CORNER_SET } from '../host/config/constants.ts';
import { VOICES } from '../host/voice/voices.ts';
import { LOGO_URL } from '../shared/avatar.ts';
import { PET_DISPLAYS } from '../shared/config.ts';
import { ROUTE_SEGMENT } from '../shared/constants.ts';
import { DEFAULT_FONT, FONT_PRESETS } from '../shared/fonts.ts';
import { DEFAULT_PHYSICS } from '../shared/physics.ts';
import { DEFAULT_WEIGHTS } from '../shared/weights.ts';
import { resolveLocale, type Language } from '../locales/index.ts';
import { aiScript } from './settings-page/script/ai.ts';
import { avatarScript } from './settings-page/script/avatar.ts';
import { bootScript } from './settings-page/script/boot.ts';
import { coreScript } from './settings-page/script/core.ts';
import { globalsScript } from './settings-page/script/globals.ts';
import { modelPickerScript } from './settings-page/script/model-picker.ts';
import { overlayScript } from './settings-page/script/overlay.ts';
import { petCardScript } from './settings-page/script/pet-card.ts';
import { petsScript } from './settings-page/script/pets.ts';
import { widgetsScript } from './settings-page/script/widgets.ts';
import { renderSettingsPage } from './settings-page/chrome.ts';
import { settingsStyle } from './settings-page/style.ts';

export { settingsStyle };

/** Use the saved pet preference or the browser's preferred language in System mode. */
export function settingsPage(preference?: unknown, acceptLanguage = ''): string {
  return renderSettingsPage(resolveSettingsLanguage(preference, acceptLanguage));
}

export function resolveSettingsLanguage(preference?: unknown, acceptLanguage = ''): Language {
  return resolveLocale(preference, acceptLanguage);
}

/** 头像长边上限：与 client/settings/avatar-upload.ts 的 AVATAR_MAX_SIDE 对齐；页面脚本 import 不到，由测试钉住。 */
export const AVATAR_MAX_SIDE_PX = 512;

/** 整页脚本：公共层 + 控件 + 头像 + 宠物/全局/AI 三个面板 + 模型选择 + 启动。 */
export const settingsScript = [
  '(function () {',
  coreScript(ROUTE_SEGMENT, {
    voices: VOICES.map((voice) => ({ id: voice.id, name: voice.name, tag: voice.tag })),
    fonts: FONT_PRESETS.map((preset) => preset.id),
    displays: PET_DISPLAYS,
    corners: [...CORNER_SET],
    physics: DEFAULT_PHYSICS,
    font: DEFAULT_FONT,
    weights: DEFAULT_WEIGHTS,
  }),
  widgetsScript(),
  overlayScript(),
  avatarScript({ logoUrl: LOGO_URL, maxSide: AVATAR_MAX_SIDE_PX }),
  petCardScript(),
  petsScript(),
  globalsScript(),
  modelPickerScript(),
  aiScript(),
  bootScript(),
  `
const liveControls = document.getElementById('live-controls');
if (liveControls) {
  const actor = document.getElementById('live-pet');
  const stagePets = document.getElementById('live-pets');
  const preview = document.getElementById('live-preview');
  const line = document.getElementById('live-line');
  const status = document.getElementById('live-status');
  const modelStatus = document.getElementById('live-model-status');
  const voiceStatus = document.getElementById('live-voice-status');
  const voiceRecheck = document.getElementById('live-voice-recheck');
  const english = document.documentElement.lang === 'en';
  const checkLiveVoice = async () => {
    if (!voiceStatus) return;
    voiceStatus.textContent = english ? 'Checking local speech engine…' : '正在检查本机语音引擎…';
    voiceStatus.dataset.error = 'false';
    voiceStatus.dataset.ok = 'false';
    try {
      const response = await fetch('/live/voice-status', {
        credentials: 'same-origin',
        headers: { 'X-DSH-Pet-Token': TOKEN },
        cache: 'no-store',
      });
      const data = await response.json();
      if (!response.ok || !data.available) {
        voiceStatus.dataset.error = 'true';
        voiceStatus.textContent = english
          ? 'Livestream speech is unavailable. Install eSpeak NG, restart the desktop pet, then click Recheck before starting rehearsal.'
          : '直播语音不可用。请安装 eSpeak NG，重启桌宠后点击“重新检查语音引擎”，再开始试播。';
        if (data.installUrl) {
          const link = document.createElement('a');
          link.href = data.installUrl;
          link.target = '_blank';
          link.rel = 'noopener noreferrer';
          link.textContent = english ? ' Download eSpeak NG' : ' 下载 eSpeak NG';
          voiceStatus.append(link);
        }
        return;
      }
      voiceStatus.dataset.ok = 'true';
      voiceStatus.textContent = english ? 'Livestream speech ready (' + data.engine + ').' : '直播语音已就绪（' + data.engine + '）。';
    } catch {
      voiceStatus.dataset.error = 'true';
      voiceStatus.textContent = english ? 'Could not check the local speech engine. Click Recheck.' : '无法检查本机语音引擎，请点击“重新检查语音引擎”。';
    }
  };
  voiceRecheck.onclick = checkLiveVoice;
  void checkLiveVoice();
  let revision = 0;
  const selectedPets = () => stagePets.value.split(',').map((id) => id.trim()).filter(Boolean);
  const liveHeaders = { 'X-DSH-Pet-Token': TOKEN, 'Content-Type': 'application/json' };
  const updatePreview = () => {
    const pets = selectedPets();
    preview.href = pets.length ? '/live?pets=' + encodeURIComponent(pets.join(',')) : '/live?pet=' + encodeURIComponent(actor.value.trim() || 'main');
  };
  let edited = false;
  actor.oninput = stagePets.oninput = () => {
    edited = true;
    updatePreview();
  };
  fetch('/live/selection', { headers: liveHeaders, cache: 'no-store' })
    .then(async (response) => {
      if (!response.ok) throw Error();
      const saved = await response.json();
      if (edited) return;
      actor.value = saved.pet;
      stagePets.value = saved.pets.join(', ');
      updatePreview();
    }).catch(() => { status.textContent = t('localRequestFailed'); });
  actor.onchange = stagePets.onchange = async () => {
    try {
      const response = await fetch('/live/selection', {
        method: 'PUT', headers: liveHeaders,
        body: JSON.stringify({ pet: actor.value.trim() || 'main', pets: selectedPets() }),
      });
      if (!response.ok) throw Error();
    } catch {
      status.textContent = english ? 'Could not save the pet IDs.' : '无法保存桌宠 ID。';
    }
  };
  const modelMessages = english ? {
    checking: 'Checking the saved local model…',
    ready: 'Local model connected.',
    unconfigured: 'No local model selected. Save a local endpoint and model in AI settings.',
    'not-local': 'The saved model is remote. Select a local model in AI settings.',
    unavailable: 'Local model did not respond. Check the server, model and API key, then press Start again.',
  } : {
    checking: '正在检查已保存的本地模型…',
    ready: '本地模型已连接。',
    unconfigured: '尚未选择本地模型。请在 AI 设置中保存本地地址和模型。',
    'not-local': '已保存的模型在远端。请在 AI 设置中选择本地模型。',
    unavailable: '本地模型未响应。请检查服务、模型和密钥，然后重新点击开始。',
  };
  liveControls.querySelectorAll('[data-cue]').forEach((button) => {
    button.onclick = async () => {
      const type = button.dataset.cue;
      const pets = selectedPets();
      const pet = (type === 'say' ? actor.value.trim() : pets[0] || actor.value.trim()) || 'main';
      const text = type === 'say' || type === 'transition' ? line.value.trim() : '';
      const current = ++revision;
      if (type === 'start') {
        modelStatus.dataset.error = 'false';
        modelStatus.textContent = modelMessages.checking;
        button.disabled = true;
      }
      status.textContent = '…';
      try {
        const result = await fetch('/live/cue', {
          method: 'POST', credentials: 'same-origin',
          headers: liveHeaders,
          body: JSON.stringify({ type, pet, text, ...(type === 'start' && pets.length ? { pets } : {}) }),
        });
        const data = await result.json();
        if (type === 'start') {
          modelStatus.dataset.error = String(Boolean(data.model && data.model !== 'ready'));
          modelStatus.textContent = modelMessages[data.model] || '';
        }
        if (current !== revision) return;
        if (data.error === 'no-output' || (data.ok && type === 'start' && !data.receivers)) {
          status.textContent = english ? 'Open the OBS source to hear the next line.' : '请先打开 OBS 画面，再点击说话。';
        } else if (!result.ok) status.textContent = data.error;
        else if (data.status === 'queued') status.textContent = english ? 'Reply queued' : '回复已排队';
        else status.textContent = button.textContent + (english ? ' · Outputs ' : ' · 已连接画面 ') + data.receivers;
      } catch {
        if (type === 'start') modelStatus.textContent = '';
        if (current === revision) status.textContent = t('localRequestFailed');
      } finally {
        button.disabled = false;
      }
    };
  });
}
`,
  'boot();',
  '})();',
].join('\n');
