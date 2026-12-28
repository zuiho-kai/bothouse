import { existsSync, readFileSync } from 'node:fs';
import { join } from 'node:path';
import { z } from 'zod';
import { isValidPetId } from '../host/config/constants.ts';
import type { StandaloneAiService } from './ai-provider.ts';
import { writePrivateJson } from './ai-storage.ts';

const id = z.string().refine(isValidPetId);
export const selection = z.object({ pet: id, pets: z.array(id) }).strict();

// Only explicit rehearsal choices survive a restart. Never save a cue or an on-air flag.
export function rehearsal(home: string, ai: Pick<StandaloneAiService, 'getSettings' | 'testConnection'>) {
  const file = join(home, 'dsh-pet', 'live-selection.json');
  let modelStatus = 'unchecked';
  return {
    getModelStatus: () => modelStatus,
    read() {
      if (!existsSync(file)) return { pet: 'main', pets: [] };
      return selection.parse(JSON.parse(readFileSync(file, 'utf8')));
    },
    save(value: z.infer<typeof selection>) {
      writePrivateJson(file, value);
    },
    async checkModel() {
      const { baseUrl, model, hasKey } = ai.getSettings();
      if (!baseUrl || !model) modelStatus = 'unconfigured';
      else if (!['localhost', '127.0.0.1', '[::1]'].includes(new URL(baseUrl).hostname)) modelStatus = 'not-local';
      else {
        modelStatus = 'checking';
        // The SDK requires a nonempty key even for local servers without authentication.
        const result = await ai.testConnection(hasKey ? {} : { apiKey: 'local' });
        modelStatus = result.ok ? 'ready' : 'unavailable';
      }
      return modelStatus;
    },
  };
}
