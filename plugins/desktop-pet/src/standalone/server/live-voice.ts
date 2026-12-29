import { execFile } from 'node:child_process';
import { access, mkdtemp, readFile, rm } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

export interface LiveVoiceStatus {
  readonly available: boolean;
  readonly engine?: 'say' | 'espeak' | 'espeak-ng';
  readonly installUrl?: string;
}

function commandAvailable(command: string, args: readonly string[]): Promise<boolean> {
  return new Promise((resolve) => {
    execFile(command, [...args], { timeout: 3000, windowsHide: true }, (error) => resolve(!error));
  });
}

/** Check the same local engines used by liveVoice before the user starts rehearsal. */
export async function liveVoiceStatus(): Promise<LiveVoiceStatus> {
  if (process.platform === 'darwin') {
    try {
      await access('/usr/bin/say');
      return { available: true, engine: 'say' };
    } catch {
      return {
        available: false,
        installUrl: 'https://support.apple.com/guide/mac-help/change-the-voice-your-mac-uses-mchlp2290/mac',
      };
    }
  }
  if (await commandAvailable('espeak', ['--version'])) return { available: true, engine: 'espeak' };
  if (await commandAvailable('espeak-ng', ['--version'])) return { available: true, engine: 'espeak-ng' };
  return { available: false, installUrl: 'https://github.com/espeak-ng/espeak-ng/releases' };
}

function render(command: string, text: string, file: string, signal: AbortSignal, voice?: string): Promise<void> {
  const mac = command === '/usr/bin/say';
  const args = mac
    ? ['-o', file, '--file-format=WAVE', '--data-format=LEI16@22050', ...(voice ? ['-v', voice] : [])]
    : ['-w', file, '-v', voice ?? 'en', '--stdin'];
  return new Promise((resolve, reject) => {
    const child = execFile(command, args, { signal, timeout: 8000, windowsHide: true }, (error) => {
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
