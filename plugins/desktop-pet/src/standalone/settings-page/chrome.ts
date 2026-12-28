/**
 * 设置页 HTML 外壳：左侧固定分区导航 + 右侧内容区，配置页把桌宠与 AI 两块合并在一处。
 *
 * 页面只在本机回环上由 ./server 提供；CSP 是 `style-src 'self'`，所以这里不许出现内联样式，
 * 也不许内联脚本。桌宠配置面板的内容依赖 GET /config，初始只有一句占位文案。
 * 图标走设置页自己的公开资源路径（/standalone-ai/icon.png），内容读自包内 assets/logo.png，
 * 不复制第二份图；不能用插件路由 /logo——浏览器取 favicon 不带 Origin 也不带令牌，会被判成文件来源而 403。
 * 导航项以 `data-tab` 声明，脚本按约定找 `panel-<tab>`，新增分区只需照此加一对按钮与面板。
 * @module dsh-pet/src/standalone/settings-page/chrome
 */

import type { Language } from '../../locales/index.ts';
import { settingsDicts } from '../../locales/settings/index.ts';

/** 设置页 HTML。 */
export function renderSettingsPage(language: Language): string {
  const copy = settingsDicts[language];
  const live =
    language === 'en'
      ? [
          'Local rehearsal',
          'Pet ID',
          'Open OBS source',
          'Public line or scene title',
          'Start',
          'Speak',
          'Interrupt',
          'Transition',
          'Stop',
          'Recheck speech engine',
        ]
      : ['本地试播', '桌宠 ID', '打开 OBS 画面', '公开台词或转场标题', '开播', '说话', '打断', '转场', '停播', '重新检查语音引擎'];
  const entities: Record<string, string> = { '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;' };
  const t = (key: keyof typeof copy) => copy[key].replace(/[&<>"]/g, (char) => entities[char]);
  return `<!doctype html>
<html lang="${language}"><head><meta charset="utf-8"><base href="/"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>${t('petSettings')}</title><link rel="icon" type="image/png" href="/standalone-ai/icon.png"><link rel="stylesheet" href="/standalone-ai/settings.css">
<script src="/standalone-ai/settings.js" defer></script><script src="/standalone-ai/chat-panel.js" defer></script></head><body>
<main class="shell">
<aside class="side">
<div class="brand"><img class="brandLogo" src="/standalone-ai/icon.png" alt=""><span>${t('desktopPet')}</span></div>
<nav class="nav" aria-label="${t('settingsSections')}"><div class="navList" role="tablist">
<button type="button" class="navCell" role="tab" id="tab-chat" data-tab="chat" data-title="${t('chat')}" aria-controls="panel-chat" aria-selected="true"><svg class="navGlyph" viewBox="0 0 16 16" aria-hidden="true"><path d="M3 3.4h10a1.1 1.1 0 0 1 1.1 1.1v5.6A1.1 1.1 0 0 1 13 11.2H8.2L5 13.6v-2.4H3a1.1 1.1 0 0 1-1.1-1.1V4.5A1.1 1.1 0 0 1 3 3.4Z" fill="none" stroke="currentColor" stroke-width="1.2" stroke-linejoin="round"/></svg><span class="navLabel">${t('chat')}</span></button>
<button type="button" class="navCell" role="tab" id="tab-config" data-tab="config" data-title="${t('configuration')}" aria-controls="panel-config" aria-selected="false"><svg class="navGlyph" viewBox="0 0 16 16" aria-hidden="true"><g fill="none" stroke="currentColor" stroke-width="1.2" stroke-linecap="round"><path d="M2.6 4.6h10.8M2.6 11.4h10.8"/><circle cx="6.2" cy="4.6" r="1.6" fill="currentColor" stroke="none"/><circle cx="9.8" cy="11.4" r="1.6" fill="currentColor" stroke="none"/></g></svg><span class="navLabel">${t('configuration')}</span></button>
</div></nav>
<div class="sideFoot">${t('standaloneMode')}</div>
</aside>
<div class="main">
<div class="topbar"><h1 class="pageTitle" id="page-title">${t('chat')}</h1><span class="dirty" id="dirty" hidden>${t('unsavedChanges')}</span></div>
<div class="options">
<section class="panel" id="panel-config" role="tabpanel" aria-labelledby="tab-config" hidden>
<div class="scroll">
<details class="card" id="live-controls" open>
<summary class="cardTitle">${live[0]}</summary>
<div class="field"><label for="live-pet">${live[1]}</label><input id="live-pet" value="main" maxlength="64" autocomplete="off"></div>
<div class="field"><label for="live-pets">${language === 'en' ? 'Stage pet IDs (comma-separated)' : '同台桌宠 ID（逗号分隔）'}</label><input id="live-pets" placeholder="main, other" autocomplete="off"></div>
<label><input type="checkbox" id="live-mirror"> ${language === 'en' ? 'Mirror live animations on desktop pets (no extra audio)' : '在桌宠上同步直播动作（不重复播放声音）'}</label>
<p class="cardHint"><a id="live-preview" href="/live?pet=main" target="_blank" rel="noopener noreferrer">${live[2]}</a></p>
<div class="field"><label for="live-line">${live[3]}</label><input id="live-line" maxlength="240" autocomplete="off" spellcheck="false"></div>
<div>${['start', 'say', 'interrupt', 'transition', 'stop']
    .map((type, index) => `<button type="button" class="btn" data-cue="${type}">${live[index + 4]}</button>`)
    .join(' ')}</div>
<p class="status" role="status" id="live-status"></p>
<p class="status" role="alert" id="live-voice-status"></p><button type="button" class="btn ghost" id="live-voice-recheck">${live[9]}</button>
</details>
<div id="pet-cards"><p class="empty">${t('loadingConfig')}</p></div>
<div class="footer"><p class="status" id="pet-status" role="status" aria-live="polite"></p><button class="btn primary" id="pet-save" type="button" disabled>${t('savePetSettings')}</button></div>
<form id="settings" aria-describedby="privacy">
<div class="card"><div class="cardHead"><h2 class="cardTitle">${t('modelConnection')}</h2></div>
<p class="cardHint">${t('modelConnectionHint')}</p>
<div class="field"><span class="fieldLabel" id="protocol-label">${t('protocol')}</span><div id="protocol-host"></div></div>
<div class="field"><label for="baseUrl">${t('baseUrl')}</label><input id="baseUrl" name="baseUrl" type="url" placeholder="https://example.com/v1" maxlength="2048" spellcheck="false" aria-describedby="endpoint-note"><p class="fieldHint" id="endpoint-note">${t('endpointHint')}</p></div>
<div class="field"><label for="model">${t('modelName')}</label><div class="combo" id="model-combo"><input id="model" name="model" type="text" maxlength="200" placeholder="${t('modelPlaceholder')}" spellcheck="false" aria-describedby="model-note"><button id="model-toggle" class="comboToggle" type="button" aria-label="${t('fetchModel')}" aria-haspopup="listbox" aria-expanded="false"></button></div><p class="fieldHint" id="model-note">${t('modelHint')}</p><p class="status" id="model-result" role="status" aria-live="polite"></p></div>
<div class="field"><label for="apiKey">${t('apiKey')} <span class="hintInline" id="key-state">${t('keyLoading')}</span></label><input id="apiKey" name="apiKey" type="password" autocomplete="new-password" maxlength="8192" placeholder="${t('keyPlaceholder')}" aria-describedby="key-note"><div class="keyActions" id="key-actions" hidden><button id="key-delete" class="btn ghost" type="button">${t('deleteSavedKey')}</button></div><p id="key-note" class="fieldHint">${t('keyHint')}</p></div>
<div class="field"><span class="fieldLabel" id="balance-provider-label">${t('balanceProvider')}</span><div id="balance-provider-host"></div><p class="fieldHint" id="balance-provider-note">${t('balanceProviderHint')}</p><div class="testRow"><button id="balance-btn" class="btn ghost" type="button" disabled>${t('checkBalance')}</button><span id="balance-result" class="status" role="status" aria-live="polite"></span></div></div>
<div class="testRow"><button id="test-btn" class="btn" type="button">${t('testConnection')}</button><span id="test-result" class="status" role="status" aria-live="polite"></span></div>
</div>
<p id="privacy" class="fineprint">${t('localPrivacy')}</p>
<div class="footer"><p class="status" id="status" role="status" aria-live="polite">${t('loadingSettings')}</p><button id="save" class="btn primary" type="submit" disabled>${t('saveAiSettings')}</button></div>
</form>
</div>
</section>
<section class="panel" id="panel-chat" role="tabpanel" aria-labelledby="tab-chat">
<div class="pet-chat-host" id="pet-chat-root"></div>
</section>
</div>
</div>
</main>
<noscript>${t('javascriptRequired')}</noscript>
</body></html>`;
}
