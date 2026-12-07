/**
 * 设置页「测试连接」：用一次最小请求验证地址、模型与密钥，把常见失败翻成可操作的说明。
 *
 * 不复用正式通道：不污染限流窗口、忙状态与暂停标记，超时也是独立的 15 秒。
 * 不判断服务是否已释放（归 ./create），也不校验设置是否已保存（用户可能正在填表单）。
 * @module dsh-pet/src/standalone/ai-provider/test-connection
 */
import { DEFAULT_AI_SETTINGS, type StandaloneAiSettings } from '../ai-config.ts';
import { isAuthenticationFailure, isRateLimitFailure, sdkTextStream, type AiFetch } from '../ai-transport.ts';
import type { TestConnectionInput, TestConnectionResult } from './types.ts';
import type { Language } from '../../locales/index.ts';
import { settingsDicts, type SettingsText } from '../../locales/settings/index.ts';
import { createTranslator } from '../../locales/translate.ts';

/** 探测请求的封顶时长：与正式通道的设置超时无关，固定 15 秒。 */
const PROBE_TIMEOUT_MS = 15_000;
/** 收到这么多字符就认为连通，不再等模型把话说完。 */
const PROBE_MAX_CHARS = 40;

/** 三项必填的提示文案；都填了返回 null。 */
function missingField(baseUrl: string, model: string, apiKey: string): keyof SettingsText | null {
  if (!baseUrl) return 'baseUrlRequired';
  if (!model) return 'modelRequired';
  if (!apiKey) return 'apiKeyRequired';
  return null;
}

/** 把探测失败翻成可操作的一句话；原始 message 只在兜底分支透出。 */
function describeFailure(
  error: unknown,
  controller: AbortController,
  t: ReturnType<typeof createTranslator<keyof SettingsText>>,
): string {
  if (controller.signal.aborted) return t('connectionTimedOut', { seconds: PROBE_TIMEOUT_MS / 1000 });
  if (isAuthenticationFailure(error)) return t('providerAuthFailed');
  if (isRateLimitFailure(error)) return t('providerRateLimited');
  const raw = error instanceof Error ? error.message : String(error);
  if (raw.includes('404')) return t('providerModelMissing');
  if (raw.includes('ECONNREFUSED') || raw.includes('fetch failed')) return t('providerUnreachable');
  return t('providerConnectionFailed', { detail: raw });
}

/**
 * 跑一次探测请求。
 * @param fetcher - 传输实现（生产是官方 SDK 的 fetch）。
 * @param current - 当前已保存的设置：输入里缺省的字段从这里取。
 * @param input - 用户在表单里填的值。
 * @returns 成功时带一句模型回复；失败时 message 说明该改哪里。
 */
export async function testAiConnection(
  fetcher: AiFetch,
  current: StandaloneAiSettings,
  input: TestConnectionInput,
  language: Language = 'zh',
): Promise<TestConnectionResult> {
  const t = createTranslator(settingsDicts[language]);
  const protocol = input.protocol === 'anthropic' ? 'anthropic' : (input.protocol ?? current.protocol);
  const baseUrl = (input.baseUrl !== undefined ? input.baseUrl : current.baseUrl).trim();
  const model = (input.model !== undefined ? input.model : current.model).trim();
  const apiKey = (input.apiKey !== undefined && input.apiKey !== '' ? input.apiKey : current.apiKey).trim();
  const missing = missingField(baseUrl, model, apiKey);
  if (missing !== null) return { ok: false, message: t(missing) };

  const settings: StandaloneAiSettings = {
    ...DEFAULT_AI_SETTINGS,
    protocol: protocol as 'openai-compatible' | 'anthropic',
    baseUrl,
    model,
    apiKey,
    maxTokens: 32,
    timeoutMs: PROBE_TIMEOUT_MS,
  };
  const controller = new AbortController();
  const timer = setTimeout(() => controller.abort(), PROBE_TIMEOUT_MS);
  try {
    const probe = sdkTextStream(
      settings,
      { system: '', messages: [{ role: 'user', content: 'hi' }] },
      controller.signal,
      fetcher,
    );
    let reply = '';
    for await (const chunk of probe) {
      if (chunk.refusal) return { ok: false, message: t('modelRefusedProbe') };
      if (!chunk.text) continue;
      reply += chunk.text;
      if (reply.length >= PROBE_MAX_CHARS) break;
    }
    return reply.trim()
      ? { ok: true, message: t('modelResponded'), reply: reply.trim() }
      : { ok: true, message: t('endpointResponded'), reply: t('emptyModelReply') };
  } catch (error) {
    return { ok: false, message: describeFailure(error, controller, t) };
  } finally {
    clearTimeout(timer);
  }
}
