/**
 * 单只宠物的卡片：选择器、增删与这只宠物的字段编辑（含头像行与人设）。
 *
 * 只改 state.pets 里的草稿，不直接写盘——保存与草稿装配见 ./pets。
 * @module dsh-pet/src/standalone/settings-page/script/pet-card
 */

/** 生成宠物卡片片段。 */
export function petCardScript(): string {
  return `
function petBar() {
  const list = currentPets();
  const options = list.map((pet, index) => ({ value: String(index), label: (pet.name || pet.id) + '（' + pet.id + '）' }));
  const picker = createSelect(options, String(state.petIndex), (value) => {
    state.petIndex = Number(value);
    renderPetsPanel();
  });
  picker.root.id = 'pet-picker';
  picker.root.firstElementChild.setAttribute('aria-label', t('selectPet'));
  return make('div', { class: 'petBar' }, [
    picker.root,
    button(t('addPet'), addPet),
    button(t('delete'), removePet, { danger: true }),
  ]);
}

function addPet() {
  const list = currentPets();
  let index = list.length + 1;
  let id = (state.entry === 'main' ? 'pet-' : '') + index;
  while (list.some((pet) => pet.id === id)) {
    index += 1;
    id = (state.entry === 'main' ? 'pet-' : '') + index;
  }
  list.push({
    id: id,
    name: t('newPet'),
    size: 462,
    display: 'none',
    balanceEnabled: true,
    whisperEnabled: true,
    workStatusEnabled: true,
    fixedEnabled: false,
    position: { corner: 'bottom-right', marginX: 40, marginY: 40 },
  });
  state.petIndex = list.length - 1;
  markDirty(true);
  renderPetsPanel();
}

async function removePet() {
  const list = currentPets();
  const pet = list[state.petIndex];
  if (!pet) return;
  if (list.length <= 1) {
    await confirmDialog({
      title: t('cannotDeleteLast'),
      text:
        state.entry === 'main'
          ? t('lastMainPetHint')
          : t('lastPackPetHint'),
      confirmLabel: t('okay'),
      cancelLabel: null,
    });
    return;
  }
  const confirmed = await confirmDialog({
    title: t('deletePet'),
    text: t('deletePetConfirm', { name: pet.name || pet.id }),
    confirmLabel: t('delete'),
    danger: true,
  });
  if (!confirmed) return;
  list.splice(state.petIndex, 1);
  state.petIndex = Math.max(0, Math.min(state.petIndex, list.length - 1));
  markDirty(true);
  renderPetsPanel();
}

function petCard() {
  const list = currentPets();
  const pet = list[state.petIndex];
  if (!pet) {
    return card(t('pet'), null, [
      make('p', { class: 'empty', text: t('emptyEntry') }),
      make('div', { class: 'testRow' }, [button(t('addPet'), addPet)]),
    ]);
  }
  if (!pet.position) pet.position = { corner: 'bottom-right', marginX: 40, marginY: 40 };
  const sizePercent = typeof pet.sizePercent === 'number' ? String(pet.sizePercent) : '';
  const children = [
    petBar(),
    avatarRow(pet),
    textField('pet-name', t('displayName'), pet.name || '', (value) => { pet.name = value; }),
    textField('pet-id', t('petId'), pet.id, (value) => { pet.id = value.trim(); }, { disabled: true, hint: t('petIdHint') }),
    make('div', { class: 'grid2' }, [
      numberField('pet-size', t('petSizePx'), pet.size, (value) => { pet.size = value; }, { min: 1, step: 1 }),
      textField('pet-size-percent', t('petSizePercent'), sizePercent, (value) => {
        if (value.trim() === '') delete pet.sizePercent;
        else pet.sizePercent = Number(value);
      }, { hint: t('petSizePercentHint') }),
    ]),
    selectField('pet-display', t('display'), pet.display, DISPLAYS.map((value) => ({ value: value, label: displayLabel(value) })), (value) => { pet.display = value; }, t('displayHint')),
    make('div', { class: 'grid2' }, [
      selectField('pet-corner', t('corner'), pet.position.corner, CORNERS.map((value) => ({ value: value, label: cornerLabel(value) })), (value) => { pet.position.corner = value; }),
      numberField('pet-margin-x', t('horizontalMargin'), pet.position.marginX, (value) => { pet.position.marginX = value; }, { step: 1 }),
    ]),
    numberField('pet-margin-y', t('verticalMargin'), pet.position.marginY, (value) => { pet.position.marginY = value; }, { step: 1 }),
    toggleRow('pet-balance', t('petBalance'), t('petBalanceHint'), pet.balanceEnabled !== false, (value) => { pet.balanceEnabled = value; }),
    toggleRow('pet-reply-details', t('replyDetails'), t('replyDetailsHint'), pet.replyDetailsEnabled !== false, (value) => { pet.replyDetailsEnabled = value; }),
    toggleRow('pet-question-preview', t('questionPreview'), t('questionPreviewHint'), pet.questionPreviewEnabled !== false, (value) => { pet.questionPreviewEnabled = value; }),
    toggleRow('pet-whisper', t('whisper'), t('whisperHint'), pet.whisperEnabled !== false, (value) => { pet.whisperEnabled = value; }),
    toggleRow('pet-work', t('workStatus'), t('workStatusHint'), pet.workStatusEnabled !== false, (value) => { pet.workStatusEnabled = value; }),
    toggleRow('pet-fixed', t('fixedPet'), t('fixedPetHint'), pet.fixedEnabled === true, (value) => { pet.fixedEnabled = value; }),
    make('div', { class: 'field' }, [
      make('label', { for: 'pet-persona', text: t('petPersona') }),
      personaWrap(pet),
      make('p', { class: 'fieldHint', text: personaHint() }),
      make('p', { class: 'fieldHint', text: t('personaContextHint') }),
    ]),
  ];
  return card(t('pet'), t('petEntryHint', { entry: state.entry === 'main' ? t('defaultEntry') : state.entry }), children);
}

/** 条目人设提示：占位符里放的就是条目人设正文，这里只说规则。 */
function personaHint() {
  if (state.prompts[state.entry]) return t('personaInherits');
  return t('personaNoDefault');
}

/** 人设输入框连同右下角的字数统计；占位符用条目人设全文。 */
function personaWrap(pet) {
  const wrap = make('div', { class: 'personaWrap' });
  const area = make('textarea', { id: 'pet-persona' });
  area.value = typeof pet.whisperPrompt === 'string' ? pet.whisperPrompt : '';
  area.maxLength = 4000;
  area.rows = 4;
  const entryPrompt = state.prompts[state.entry] || '';
  area.placeholder = entryPrompt || t('personaEmptyPlaceholder');
  const count = make('span', { class: 'personaCount', text: t('characterCount', { count: area.value.length }) });
  area.addEventListener('input', () => {
    const text = area.value.trim();
    if (text) pet.whisperPrompt = area.value;
    else delete pet.whisperPrompt;
    count.textContent = t('characterCount', { count: area.value.length });
    markDirty(true);
  });
  wrap.append(area, count);
  return wrap;
}
`;
}
