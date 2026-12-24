import { execFile } from 'node:child_process';
import { mkdtemp, readFile, rm } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

function render(command: string, text: string, file: string, signal: AbortSignal, voice?: string): Promise<void> {
  const mac = command === '/usr/bin/say';
  const args = mac
    ? ['-o', file, '--file-format=WAVE', '--data-format=LEI16@22050', ...(voice ? ['-v', voice] : [])]
    : ['-w', file, '-v', voice ?? 'en', '--stdin'];
  return new Promise((resolve, reject) => {
    const child = execFile(command, args, { signal, timeout: 8000 }, (error) => {
      if (error) reject(error);
      else resolve();
    });
    child.stdin?.on('error', () => {});
    child.stdin?.end(text + '\n');
  });
}

async function speak(text: string, file: string, signal: AbortSignal, voice?: string): Promise<void> {
  if (process.platform === 'darwin') return render('/usr/bin/say', text, file, signal, voice);
  try {
    await render('espeak', text, file, signal, voice);
  } catch (error) {
    if (signal.aborted || (error as NodeJS.ErrnoException).code !== 'ENOENT') throw error;
    await render('espeak-ng', text, file, signal, voice);
  }
}

export async function liveVoice(text: string, signal: AbortSignal): Promise<Buffer> {
  const directory = await mkdtemp(join(tmpdir(), 'bothouse-live-'));
  const file = join(directory, 'speech.wav');
  try {
    const chinese = /[\u3400-\u9fff]/u.test(text);
    const voice = chinese ? (process.platform === 'darwin' ? 'Tingting' : 'zh') : undefined;
    try {
      await speak(text, file, signal, voice);
    } catch (error) {
      if (!voice || signal.aborted || (error as NodeJS.ErrnoException).code === 'ENOENT') throw error;
      await speak(text, file, signal);
    }
    const wav = await readFile(file);
    if (wav.length <= 44 || wav.toString('ascii', 0, 4) !== 'RIFF') throw new Error('Missing WAV audio');
    return wav;
  } finally {
    await rm(directory, { recursive: true, force: true });
  }
}
