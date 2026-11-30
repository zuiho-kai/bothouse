/**
 * 「桌宠配置」面板的全局部分：开关、语音、外观、物理、移动端、对话模型与落盘位置。
 *
 * 全部读写 state.globals（main 条目的全局字段），由 ./pets 的保存一并提交。
 * 卡片按 builder 数组返回，渲染时机由 ./pets 决定——这里不自己找容器。
 * @module dsh-pet/src/standalone/settings-page/script/globals
 */

/** 生成全局卡片片段。 */
export function globalsScript(): string {
  return `
function globalCards() {
  return [globalFlagsCard, voiceCard, fontCard, physicsCard, motionCard, modelCard, advancedCard];
}

function setGlobal(key, value) {
  state.globals[key] = value;
}

function globalFlagsCard() {
  const g = state.globals;
  return card(t('globalFlags'), t('globalFlagsHint'), [
    toggleRow('g-notify', t('notifications'), t('notificationsHint'), g.notificationsEnabled, (value) => setGlobal('notificationsEnabled', value)),
    toggleRow('g-click', t('clickSound'), t('clickSoundHint'), g.clickSoundEnabled, (value) => setGlobal('clickSoundEnabled', value)),
    toggleRow('g-whisper-image', t('whisperImages'), t('whisperImagesHint'), g.whisperImageEnabled, (value) => setGlobal('whisperImageEnabled', value)),
    toggleRow('g-chat-image', t('chatImages'), t('chatImagesHint'), g.chatImageEnabled, (value) => setGlobal('chatImageEnabled', value)),
    toggleRow('g-chat-anim', t('chatAnimations'), t('chatAnimationsHint'), g.chatAnimationEnabled, (value) => setGlobal('chatAnimationEnabled', value)),
    toggleRow('g-confine', t('confineToScreen'), t('confineHint'), g.confineToScreen, (value) => setGlobal('confineToScreen', value)),
    toggleRow('g-tray', t('trayEnabled'), t('trayEnabledHint'), g.trayEnabled, (value) => setGlobal('trayEnabled', value)),
  ]);
}

function voiceCard() {
  const g = state.globals;
  return card(t('voice'), t('voiceSettingsHint'), [
    toggleRow('g-voice', t('manualVoice'), t('manualVoiceHint'), g.voiceEnabled, (value) => setGlobal('voiceEnabled', value)),
    selectField('g-voice-name', t('voiceName'), g.voiceName, VOICES.map((voice) => ({ value: voice.id, label: voice.name + ' · ' + voice.tag })), (value) => setGlobal('voiceName', value)),
    numberField('g-voice-volume', t('voiceVolume'), g.voiceVolume, (value) => setGlobal('voiceVolume', clampNumber(value, 0, 1, 1)), { min: 0, max: 1, step: 0.05 }),
    toggleRow('g-voice-whisper', t('voicePeriodic'), t('voicePeriodicHint'), g.voiceWhisperEnabled, (value) => setGlobal('voiceWhisperEnabled', value)),
    toggleRow('g-voice-todo', t('voiceTodos'), t('voiceTodosHint'), g.voiceTodoEnabled, (value) => setGlobal('voiceTodoEnabled', value)),
    toggleRow('g-voice-notify', t('voiceNotifications'), t('voiceNotificationsHint'), g.voiceNotifyEnabled, (value) => setGlobal('voiceNotifyEnabled', value)),
  ]);
}

function fontCard() {
  const g = state.globals;
  return card(t('appearanceAndFonts'), t('appearanceHint'), [
    selectField('g-font-family', t('font'), g.font.family, FONT_IDS.map((id) => ({ value: id, label: id })), (value) => { g.font = Object.assign({}, g.font, { family: value }); }),
    numberField('g-font-size', t('fontSize'), g.font.size, (value) => { g.font = Object.assign({}, g.font, { size: clampNumber(value, 4, 200, 21) }); }, { min: 4, max: 200, step: 1, hint: t('fontSizeHint') }),
    toggleRow('g-font-follow', t('fontFollowsPet'), t('fontFollowHint'), g.font.followPet, (value) => { g.font = Object.assign({}, g.font, { followPet: value }); }),
  ]);
}

function physicsCard() {
  const g = state.globals;
  return card(t('physics'), t('physicsHint'), [
    make('div', { class: 'grid2' }, [
      numberField('g-gravity', t('gravity'), g.physics.gravity, (value) => { g.physics = Object.assign({}, g.physics, { gravity: clampNumber(value, 0, 10000, 1400) }); }, { min: 0, max: 10000, step: 10 }),
      numberField('g-restitution', t('wallBounce'), g.physics.restitution, (value) => { g.physics = Object.assign({}, g.physics, { restitution: clampNumber(value, 0, 1, 0.78) }); }, { min: 0, max: 1, step: 0.01 }),
    ]),
    make('div', { class: 'grid2' }, [
      numberField('g-friction', t('groundFriction'), g.physics.groundFriction, (value) => { g.physics = Object.assign({}, g.physics, { groundFriction: clampNumber(value, 0, 30, 2.5) }); }, { min: 0, max: 30, step: 0.1 }),
      numberField('g-power', t('throwPower'), g.physics.throwPower, (value) => { g.physics = Object.assign({}, g.physics, { throwPower: clampNumber(value, 0.1, 5, 1) }); }, { min: 0.1, max: 5, step: 0.1 }),
    ]),
    toggleRow('g-ceiling', t('ceilingBounce'), t('ceilingBounceHint'), g.physics.ceilingBounce !== false, (value) => { g.physics = Object.assign({}, g.physics, { ceilingBounce: value }); }),
    toggleRow('g-collide', t('petCollision'), t('petCollisionHint'), g.physics.petCollision !== false, (value) => { g.physics = Object.assign({}, g.physics, { petCollision: value }); }),
  ]);
}

function motionCard() {
  const g = state.globals;
  const weights = g.animationWeights;
  const actionId = 'g-motion-action';
  const actionValue = () => String(Math.max(0, 100 - weights.idle - weights.turn - weights.move));
  const syncAction = () => {
    const node = byId(actionId);
    if (node) node.value = actionValue();
  };
  const weightField = (key, label) =>
    numberField('g-motion-' + key, label, weights[key], (value) => {
      const others = weights.idle + weights.turn + weights.move - weights[key];
      const max = Math.max(0, 100 - others);
      weights[key] = Math.round(Math.min(Math.max(value, 0), max));
      syncAction();
    }, { min: 0, max: 100, step: 1 });
  return card(t('motionWeights'), t('motionWeightsHint'), [
    make('div', { class: 'grid2' }, [
      weightField('idle', t('idlePercent')),
      weightField('turn', t('turnPercent')),
      weightField('move', t('movePercent')),
      numberField(actionId, t('randomActionPercent'), actionValue(), () => {}, { min: 0, max: 100, step: 1, readOnly: true }),
    ]),
  ]);
}

function modelCard() {
  const g = state.globals;
  return card(t('chatContext'), t('chatContextHint'), [
    make('div', { class: 'grid2' }, [
      numberField('g-memory', t('chatMemoryRounds'), g.chatMemoryRounds, (value) => setGlobal('chatMemoryRounds', Math.round(clampNumber(value, 0, 100, 0))), { min: 0, max: 100, step: 1, hint: t('noChatHistory') }),
      numberField('g-image-limit', t('chatImageLimit'), g.chatImageLimit, (value) => setGlobal('chatImageLimit', Math.round(clampNumber(value, 0, 50, 0))), { min: 0, max: 50, step: 1, hint: t('unlimitedPictures') }),
    ]),
  ]);
}

function pathRows() {
  const meta = state.meta || {};
  const rows = [];
  const pairs = [[t('userConfig'), meta.user], [t('builtInDefaults'), meta.default], [t('animationConfig'), meta.animations], [t('pictures'), meta.memes], [t('todoData'), meta.todos], [t('logs'), meta.logs]];
  for (const pair of pairs) {
    if (!pair[1]) continue;
    rows.push(make('div', { class: 'pathRow' }, [
      make('span', { class: 'pathKey', text: pair[0] }),
      make('span', { class: 'pathValue', text: String(pair[1]), title: String(pair[1]) }),
    ]));
  }
  if (Array.isArray(meta.storage)) {
    for (const item of meta.storage) {
      if (!item || !item.path) continue;
      rows.push(make('div', { class: 'pathRow' }, [
        make('span', { class: 'pathKey', text: item.exists === false ? t('pathMissing') : t('pathExists') }),
        make('span', { class: 'pathValue', text: String(item.path), title: String(item.path) }),
      ]));
    }
  }
  return rows.length ? rows : [make('p', { class: 'empty', text: t('noStorageInfo') })];
}

function advancedCard() {
  return card(t('advanced'), t('advancedHint'), [
    make('div', {}, pathRows()),
    make('div', { class: 'testRow' }, [button(t('restoreDefaults'), syncFromDefault)]),
  ]);
}

async function syncFromDefault() {
  const confirmed = await confirmDialog({
    title: t('restoreDefaults'),
    text: t('restoreDefaultsWarning'),
    confirmLabel: t('overwrite'),
    danger: true,
  });
  if (!confirmed) return;
  const status = byId('pet-status');
  setStatus(status, t('restoringDefaults'));
  try {
    const merged = await callApi('POST', '/config');
    initDrafts(merged);
    markDirty(false);
    renderPetsPanel();
    setStatus(status, t('defaultsRestored'), 'ok');
  } catch (error) {
    setStatus(status, error && error.message ? error.message : String(error), 'error');
  }
}
`;
}
