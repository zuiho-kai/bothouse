import { existsSync, readFileSync } from 'node:fs';
import { join } from 'node:path';
import { z } from 'zod';
import { isValidPetId } from '../host/config/constants.ts';
import { writePrivateJson } from './ai-storage.ts';

const id = z.string().refine(isValidPetId);
export const selection = z.object({ pet: id, pets: z.array(id) }).strict();

// Only explicit rehearsal choices survive a restart. Never save a cue or an on-air flag.
export function rehearsal(home: string) {
  const file = join(home, 'dsh-pet', 'live-selection.json');
  return {
    active: false,
    read() {
      if (!existsSync(file)) return { pet: 'main', pets: [] };
      return selection.parse(JSON.parse(readFileSync(file, 'utf8')));
    },
    save(value: z.infer<typeof selection>) {
      writePrivateJson(file, value);
    },
  };
}
