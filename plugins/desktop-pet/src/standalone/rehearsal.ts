import { existsSync, readFileSync } from 'node:fs';
import { join } from 'node:path';
import { z } from 'zod';
import { isValidPetId } from '../host/config/constants.ts';
import { writePrivateJson } from './ai-storage.ts';

const id = z.string().refine(isValidPetId);
export const selection = z.object({ pet: id, pets: z.array(id) }).strict();

// Bothouse supplies only the selected room's Chat Completions settings over stdin.
export const publicModel = z.object({
  model: z.string(),
  url: z.string(),
  headers: z.record(z.string(), z.string()).optional(),
});
export type PublicModel = z.infer<typeof publicModel>;

export async function checkPublicModel(room?: PublicModel) {
  if (!room?.model || !room.url) return 'unconfigured';
  try {
    const response = await fetch(room.url, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', ...room.headers },
      body: JSON.stringify({
        model: room.model,
        stream: false,
        max_tokens: 180,
        tool_choice: 'none',
        messages: [{ role: 'user', content: 'Greet the audience in one short sentence.' }],
      }),
      redirect: 'error',
      signal: AbortSignal.timeout(25_000),
    });
    if (response.status !== 200 || !response.body) {
      await response.body?.cancel();
      return 'unavailable';
    }
    const reader = response.body.getReader();
    const chunks: Uint8Array[] = [];
    let size = 0;
    for (;;) {
      const { done, value } = await reader.read();
      if (done) break;
      size += value.length;
      if (size > 65536) {
        await reader.cancel();
        return 'unavailable';
      }
      chunks.push(value);
    }
    const { choices } = JSON.parse(Buffer.concat(chunks).toString());
    const choice = choices?.[0];
    const message = choice?.message;
    const text = message?.content?.trim();
    return choices?.length === 1 &&
      choice.finish_reason === 'stop' &&
      message.role === 'assistant' &&
      !message.tool_calls?.length &&
      !message.function_call &&
      text &&
      text.length <= 240 &&
      !/<\/?think>/.test(text)
      ? 'ready'
      : 'unavailable';
  } catch {
    // Errors can contain a URL, header or response. Only a status crosses the plugin boundary.
    return 'unavailable';
  }
}

// Only explicit rehearsal choices survive a restart. Never save a cue or an on-air flag.
export function rehearsal(home: string, room?: PublicModel) {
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
      modelStatus = 'checking';
      modelStatus = await checkPublicModel(room);
      return modelStatus;
    },
  };
}
