import en from './en.json' with { type: 'json' };
import zh from './zh.json' with { type: 'json' };
import type { Language } from '../index.ts';

export const settingsDicts = { en, zh } satisfies Record<Language, Readonly<Record<keyof typeof zh, string>>>;
export type SettingsText = Readonly<typeof zh>;
