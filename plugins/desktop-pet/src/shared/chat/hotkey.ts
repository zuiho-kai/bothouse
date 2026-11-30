/**
 * 悬停快捷键的判据：鼠标停在某只宠物上时，按 `L` 打开对话、按 `S` 截图。
 * 按键规则归 shared/hotkey，本模块只绑定「哪个键 + 菜单文案」。
 * @module dsh-pet/src/shared/chat/hotkey
 */
import { dicts, formatMenuKey } from '../../menu-locales/index.ts';
import { isBareKey } from '../hotkey.ts';
import type { HotkeyEvent } from '../hotkey.ts';

export { isTypingTarget } from '../hotkey.ts';
export type { HotkeyEvent } from '../hotkey.ts';

export const CHAT_HOTKEY = 'l';
export const CHAT_HOTKEY_HINT = formatMenuKey(dicts.zh, CHAT_HOTKEY);

/** 截图的显示文案；没有菜单项，只给设置页那张卡用。 */
export const CAPTURE_HOTKEY_HINT = 'S 键';

/**
 * 这次按键该不该打开对话。
 *
 * @param e - 键盘事件。
 * @returns 裸按 `L`（含大写）时为 true，输入框里打字则为 false。
 */
export function isChatHotkey(e: HotkeyEvent): boolean {
  return isBareKey(e, CHAT_HOTKEY);
}

/**
 * 这次按键该不该截图。
 *
 * @param e - 键盘事件。
 * @returns 裸按 `S`（含大写）时为 true，输入框里打字则为 false。
 */
export function isCaptureHotkey(e: HotkeyEvent): boolean {
  return isBareKey(e, 's');
}
