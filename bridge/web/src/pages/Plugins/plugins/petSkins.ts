/**
 * 内置桌宠形象清单：与桌宠包 plugins/desktop-pet/assets/roles/skins.json 一致（桌宠是独立 npm 包，
 * 面板读不到它的运行时文件，所以这里登记一份；缩略图直接引用仓库里的同一份素材，与
 * pages/TaskTracker/TrackerMascot.tsx 同一引法）。skin id 会写进角色绑定的 avatar_pack，
 * 桌宠宿主按它穿内置形象（src/host/skins.ts）。
 */
import maomao from '../../../../../../plugins/desktop-pet/assets/roles/maomao/memes/可爱.png';
import maomaoQ from '../../../../../../plugins/desktop-pet/assets/roles/maomao-q/memes/可爱.png';
import longniang from '../../../../../../plugins/desktop-pet/assets/roles/longniang/memes/可爱.png';
import jingyu from '../../../../../../plugins/desktop-pet/assets/roles/jingyu/memes/可爱.png';
import caihongmao from '../../../../../../plugins/desktop-pet/assets/roles/caihongmao/memes/可爱.png';
import grokkin from '../../../../../../plugins/desktop-pet/assets/roles/grok/memes/可爱.png';
import claude from '../../../../../../plugins/desktop-pet/assets/roles/claude/memes/可爱.png';
import gpt from '../../../../../../plugins/desktop-pet/assets/roles/gpt/memes/可爱.png';
import deepseek from '../../../../../../plugins/desktop-pet/assets/roles/deepseek/memes/可爱.png';
import gemini from '../../../../../../plugins/desktop-pet/assets/roles/gemini/memes/可爱.png';
import grokAi from '../../../../../../plugins/desktop-pet/assets/roles/grok-ai/memes/可爱.png';

export interface BuiltinPetSkin {
  id: string;
  name: string;
  /** skins.json 的分组：自家角色一组、按模型命名的一组 */
  group: '自家角色' | '模型';
  thumb: string;
}

/** 没选也没绑定角色时桌宠穿的默认形象（skins.json default）。 */
export const DEFAULT_PET_SKIN = 'maomao';

export const BUILTIN_PET_SKINS: BuiltinPetSkin[] = [
  { id: 'maomao', name: '橘·小人版', group: '自家角色', thumb: maomao },
  { id: 'maomao-q', name: '橘', group: '自家角色', thumb: maomaoQ },
  { id: 'longniang', name: '龙娘', group: '自家角色', thumb: longniang },
  { id: 'jingyu', name: '鲸鱼娘', group: '自家角色', thumb: jingyu },
  { id: 'caihongmao', name: '彩虹猫', group: '自家角色', thumb: caihongmao },
  { id: 'grok', name: 'grok娘', group: '自家角色', thumb: grokkin },
  { id: 'claude', name: 'Claude', group: '模型', thumb: claude },
  { id: 'gpt', name: 'GPT', group: '模型', thumb: gpt },
  { id: 'deepseek', name: 'DeepSeek', group: '模型', thumb: deepseek },
  { id: 'gemini', name: 'Gemini', group: '模型', thumb: gemini },
  { id: 'grok-ai', name: 'Grok', group: '模型', thumb: grokAi },
];

const BUILTIN_IDS = new Set(BUILTIN_PET_SKINS.map(s => s.id));

/** 绑定值是内置形象 id 还是形象包/自定义：内置形象缩略图点选，其余走「自定义形象」。 */
export function isBuiltinPetSkin(id: string | undefined | null): boolean {
  return !!id && BUILTIN_IDS.has(id);
}

export function builtinPetSkin(id: string | undefined | null): BuiltinPetSkin | undefined {
  return BUILTIN_PET_SKINS.find(s => s.id === id);
}
