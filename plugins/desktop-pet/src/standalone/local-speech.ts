import { execFile } from 'node:child_process';
import { existsSync } from 'node:fs';
import { homedir } from 'node:os';
import { join } from 'node:path';

const transcribe = `
import sys, wave
with wave.open(sys.stdin.buffer, 'rb') as clip:
    if (clip.getframerate(), clip.getnchannels(), clip.getsampwidth()) != (16000, 1, 2):
        raise ValueError('expected mono 16 kHz PCM16')
    pcm = clip.readframes(384000)
import numpy, mlx_whisper, zhconv
audio = numpy.frombuffer(pcm, dtype='<i2').astype(numpy.float32) / 32768
result = mlx_whisper.transcribe(audio, path_or_hf_repo='mlx-community/whisper-large-v3-turbo',
    language='zh', condition_on_previous_text=False, verbose=None)
text = ''.join(part['text'] for part in result['segments'] if part.get('no_speech_prob', 0) < 0.6)
print(zhconv.convert(text, 'zh-cn').strip())
`;

export function localSpeech() {
  const home = homedir();
  const python = join(home, 'ai-voice/voice-train/.venv-asr/bin/python');
  if (process.platform !== 'darwin' || !existsSync(python)) return undefined;
  let busy = false;
  return {
    listProviders: () => ['mlx-whisper'],
    resolve: (input: { audio: Uint8Array }) => input.audio,
    async transcribe(audio: Uint8Array, signal: AbortSignal) {
      if (busy) throw new Error('正在识别上一段语音');
      busy = true;
      try {
        return await new Promise<{ text: string }>((resolve, reject) => {
          const child = execFile(
            python,
            ['-I', '-c', transcribe],
            {
              signal,
              env: { HOME: home, HF_HUB_OFFLINE: '1', PYTHONUTF8: '1' },
            },
            (error, stdout) => {
              if (error) reject(new Error('请检查本机离线识别模型和录音格式'));
              else resolve({ text: stdout.trim() });
            },
          );
          child.stdin?.on('error', () => reject(new Error('录音读取失败')));
          child.stdin?.end(audio);
        });
      } finally {
        busy = false;
      }
    },
  };
}
