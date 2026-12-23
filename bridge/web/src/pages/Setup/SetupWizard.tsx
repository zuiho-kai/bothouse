import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { withBase } from '@/lib/basePath';
import { useTranslation } from 'react-i18next';
import { Link, useNavigate, useSearchParams } from 'react-router-dom';
import { Bot, Check, CheckCircle2, Copy, ExternalLink, Globe, House, Loader2, Puzzle, MessageCircle, MessageSquare, MessagesSquare, Plus, RefreshCw, Smartphone, Trash2, XCircle } from 'lucide-react';
import { useThemeStore, DEFAULT_THEME } from '@/store/theme';
import './setup.css';
import { Badge, Button, Card, Input, Textarea } from '@/components/ui';
import PlatformSetupQR from '@/pages/Projects/PlatformSetupQR';
import { JevPreset, JEV_PRESET } from './JevPreset';
import { restartSystem } from '@/api/status';
import { shownNames } from '@/api/projects';
import {
  applyWizard, checkDiscord, getSetupPersona, getCLIs, getExistingBots, getLocalHub, getMatrix, getSetupState, listChannels, listFeishuChats,
  startLocalHub, testCloudWeb, testJev, saveJev,
  type CloudWebTest, type DiscordBotInfo, type LocalHubStatus, type DiscordChannel, type ExistingBot, type LocalCLI, type SupportedCLI, type ACPPreset, type MatrixCell,
  type SetupPersona, type SetupStateResp, type WizardRequest, type WizardResult, type WizardVendor, type WizardWiki,
} from '@/api/wizard';
import { getChannelPage, openChannelPage } from '@/api/channelPage';
import { channelsPageUrl } from '@/lib/collabPages';
import { backendLabel, nextRoleName, roleLabel, personaWithName } from '@/lib/roleIdentity';
import { wizardGate } from './wizardGate';
import DSHSetup, { clearDSHDraft, readDSHDraft } from './DSHSetup';
import DSHAdd from './DSHAdd';
import QQSetup from './QQSetup';
import TwitchSetup from './TwitchSetup';
import YouTubeSetup from './YouTubeSetup';
import CLIInstallButton from './CLIInstallButton';
import CLILoginAction from './CLILoginAction';
import { cliDisplay } from '@/lib/supportedCLIs';
import { PersonaLibrary, useLibrary } from '@/components/library';
import type { LibraryPersona } from '@/api/library';
import { ModelInput } from '@/components/ModelInput';
import { fmt, isZhLang, keptLangLabel, langLabel, libraryTexts, replyLangOptions, setupEntry, stepLabel, wizardTexts } from './texts';
import { copyText } from '@/lib/clipboard';

interface RoleDraft {
  key: number;
  reuse_project?: string;
  nameCustomized?: boolean;
  keepPersonaName?: boolean;
  name?: string; // 自建平台: the name shown on the platform (Discord takes the bot's username)
  token: string;
  info?: DiscordBotInfo;
  checking?: boolean;
  error?: string;
  agent_type: string;
  // acp: acp_preset = the card picked ('' = custom agent); agent_cmd = launch command with arguments;
  // agent_env = one KEY=VALUE per line; work_dir = '' for the default role folder
  acp_preset?: string;
  agent_cmd?: string;
  agent_env?: string;
  work_dir?: string;
  agentTouched?: boolean; // QQ: only an explicit CLI selection may replace an existing role's agent
  useProvider: boolean;
  provider: { vendor: string; base_url: string; api_key: string; model: string; max_tokens: string };
  persona: string;
  // library picks: undefined = not touched (the server keeps what it has); '' = cleared
  personaSlug?: string;
  avatar?: string;
  reply_language: string;
  replyTouched?: boolean; // picked by hand for this role: the language picker no longer changes it
  // existing bot (reuse_project): its persona file is only written when editPersona is ticked
  existingWorkDir?: string;
  existingPersona?: SetupPersona | null; // null = cannot be read (no work_dir, or the request failed)
  editPersona?: boolean;
}

// #1881 / #2353: the CLIs a role can run on come from the bridge's supported list (core.SupportedCLIs, also the
// channel page's list): names, order, install and sign-in commands. No copy of them here.

/** Gemini CLI (2026-06-18) and iFlow (2026-04-17) were shut down by their vendors; existing roles stay, not offered for new setups. */
const shownCli = (c: { agent_type: string }) => c.agent_type !== 'gemini' && c.agent_type !== 'iflow';

// Same as core memoryFileOfAgent: the instruction file each CLI reads from its work_dir.
const MEMORY_FILE: Record<string, string> = {
  claudecode: 'CLAUDE.md', codex: 'AGENTS.md', gemini: 'GEMINI.md', antigravity: 'GEMINI.md',
  opencode: 'OPENCODE.md', iflow: 'IFLOW.md', reasonix: 'REASONIX.md',
};
// Vendors without a default model need one typed in (core validateWizardProvider).


// acp: the environment box, one KEY=VALUE per line (lines without a key are dropped).
const parseEnvLines = (text?: string) => {
  const env: Record<string, string> = {};
  for (const line of (text || '').split('\n')) {
    const i = line.indexOf('=');
    const k = (i > 0 ? line.slice(0, i) : '').trim();
    if (k) env[k] = line.slice(i + 1).trim();
  }
  return env;
};
// Same rule as core/setup_wizard.go cleanProjectName.
const cleanName = (s: string) => s.toLowerCase().replace(/[^a-z0-9_-]+/g, '-').replace(/^-+|-+$/g, '');

const selectCls = 'w-full px-3 py-2 text-sm rounded-lg border border-gray-300 dark:border-gray-700 bg-white dark:bg-gray-800 text-gray-900 dark:text-white focus:outline-none focus:ring-2 focus:ring-accent/50';

let keySeq = 1;

export default function SetupWizard() {
  useEffect(() => {
    // Also cover entering setup from an already-open management page.
    if (!localStorage.getItem('cc_theme')) useThemeStore.getState().setTheme(DEFAULT_THEME);
  }, []);
  const { i18n, t } = useTranslation();
  const lang = i18n.language || 'en';
  const zh = isZhLang(lang);
  const T = wizardTexts(lang);
  // default reply language = the UI language picked at the top right, as is (zh-TW, ko … too)
  const sysReply = lang;

  // /setup?add=1&platform=qq — `bothouse module add qq` points here; the platform comes preselected
  const [searchParams] = useSearchParams();
  const platformParam = searchParams.get('platform');
  const fromLivestreams = searchParams.get('from') === 'livestreams' && (platformParam === 'youtube' || platformParam === 'twitch');
  // /setup?add=1 — the panel's "add role / model" entry: keeps every configured role, only adds
  const entry = setupEntry(searchParams);
  const addMode = entry !== 'initial';
  const [resumeDSH] = useState(() => !addMode && (!platformParam || platformParam === 'dsh') && !!readDSHDraft());
  const [step, setStep] = useState(fromLivestreams || resumeDSH ? 1 : 0);
  const [picked, setPlatform] = useState<'' | 'here' | 'qq' | 'discord' | 'feishu' | 'cloud_web' | 'dsh' | 'twitch' | 'youtube'>(
    resumeDSH ? 'dsh' : platformParam === 'qq' || platformParam === 'discord' || platformParam === 'feishu' || platformParam === 'cloud_web' || platformParam === 'dsh' || platformParam === 'twitch' || platformParam === 'youtube' ? platformParam : addMode ? '' : 'discord');
  // QQ: NapCat's forward WebSocket; the test is a dry run of the request (nothing written)
  // http_url / share_session_in_channel are the two fields the step did not send before (#710 件 5)
  const [qq, setQQ] = useState({ ws_url: '', token: '', clear_token: false, allow_from: '', http_url: '', share_session_in_channel: false });
  const [qqTest, setQQTest] = useState<{ running: boolean; key?: string; ok?: boolean; message?: string; fix?: string; nickname?: string; note?: string }>({ running: false });
  const qqKey = JSON.stringify(qq);
  const latestQQKey = useRef(qqKey);
  latestQQKey.current = qqKey;
  const qqNickname = qqTest.key === qqKey ? qqTest.nickname : undefined;
  const platform = picked;
  const [officialQQ, setOfficialQQ] = useState(false);
  // 自建平台 (cloud_web): the hub on this machine, or someone else's (address + token, tested)
  const [hub, setHub] = useState<LocalHubStatus | null>(null);
  const [hubBusy, setHubBusy] = useState<'' | 'detect' | 'start'>('');
  const [hubErr, setHubErr] = useState('');
  const [cwRemote, setCwRemote] = useState(false);
  const [cw, setCw] = useState({ url: '', token: '' });
  const [cwTest, setCwTest] = useState<{ running: boolean; key?: string; result?: CloudWebTest }>({ running: false });
  const [state, setState] = useState<SetupStateResp | null>(null);
  // project name → the name the user gave the role (team_name), from the setup state
  const shownProject = useMemo(
    () => shownNames((state?.projects || []).map((name, i) => ({ name, display_name: state?.project_display_names?.[i] }))),
    [state],
  );
  // Display names remain independent from stable project IDs; the server suffixes ID collisions.
  const configuredNames = useMemo(
    () => (state?.projects || []).map((name, i) => state?.project_display_names?.[i] || name).filter(Boolean),
    [state],
  );
  const [clis, setClis] = useState<LocalCLI[] | null>(null);
  const [acpPresets, setAcpPresets] = useState<ACPPreset[]>([]);
  const [supported, setSupported] = useState<SupportedCLI[]>([]);
  // #1881: the first page says which CLI is needed and can look again without losing what was typed
  const [cliError, setCliError] = useState(false);
  const [cliChecking, setCliChecking] = useState(false);
  const recheckCLIs = useCallback(() => {
    setCliChecking(true);
    return getCLIs().then((r) => { setClis(r.clis.filter(shownCli)); setAcpPresets(r.acp_presets || []); setSupported((r.supported || []).filter(shownCli)); setCliError(false); })
      .catch(() => { setCliError(true); }) // a failed check is not "nothing installed": keep the last list
      .finally(() => { setCliChecking(false); });
  }, []);
  const [vendors, setVendors] = useState<WizardVendor[]>([]);
  const [matrix, setMatrix] = useState<MatrixCell[]>([]);
  const LT = libraryTexts(lang);
  const { lib, error: libError, reload: reloadLib } = useLibrary(lang);
  const [existing, setExisting] = useState<ExistingBot[]>([]);
  // #2590: the wizard offers 直接在这里用 (our own chat page) unless DSH serves the channels; preselected
  // (hereFirst) only with no role on this machine yet; elsewhere it is shown unselected
  const navigate = useNavigate();
  const [here, setHere] = useState(false);
  const [hereFirst, setHereFirst] = useState(false);
  const [hereBusy, setHereBusy] = useState(false);
  const [hereError, setHereError] = useState('');
  useEffect(() => {
    getChannelPage().then((r) => {
      if (!r?.offered) return;
      setHere(true);
      if (addMode || r.fresh === false) return; // adding, or roles already here: shown, not preselected
      setHereFirst(true);
      if (!platformParam && !readDSHDraft()) setPlatform('here');
    }).catch(() => {}); // not offered: the platforms alone, as before
  }, [addMode, platformParam]);
  // the first screen of a fresh install is only the choice (no welcome, steps or nav): it fits the desktop window
  const choosing = hereFirst && step === 0;
  const rootRef = useRef<HTMLDivElement>(null);
  useEffect(() => { const page = rootRef.current?.closest('main'); if (page) page.scrollTop = 0; }, [step, here]); // a new step starts at its top
  const openHere = async () => {
    setHereBusy(true); setHereError('');
    try {
      await openChannelPage();
      // the desktop window keeps to itself (its /desktop shell frames the page); a browser goes to the page
      // through this panel's own /dsh/ mount (#3110): the page's own 127.0.0.1 port is another origin, which
      // the panel's sign-in does not reach and a panel opened over a proxy or the LAN cannot reach at all.
      if (searchParams.get('desktop') === '1') navigate('/desktop', { replace: true });
      else window.location.href = channelsPageUrl();
    } catch (e) {
      setHereError(e instanceof Error ? e.message : String(e));
      setHereBusy(false);
    }
  };
  const addPlatformMode = entry === 'platform';
  const newRole = useCallback((): RoleDraft => ({
    nameCustomized: false, keepPersonaName: true, key: keySeq++, token: '', agent_type: '', useProvider: false,
    provider: { vendor: 'deepseek', base_url: '', api_key: '', model: '', max_tokens: '' }, persona: '', reply_language: sysReply,
  }), [sysReply]);
  const [roles, setRoles] = useState<RoleDraft[]>(() => [newRole()]);
  // the language picker sets the reply language of every role not picked by hand
  useEffect(() => { setRoles((rs) => rs.map((r) => (r.replyTouched ? r : { ...r, reply_language: lang }))); }, [lang]);
  const [guildID, setGuildID] = useState('');
  const [channels, setChannels] = useState<DiscordChannel[]>([]);
  const [channelID, setChannelID] = useState('');
  const [feishu, setFeishu] = useState<{ app_id: string; app_secret: string; platform_type: string; owner_open_id?: string } | null>(null);
  const [chats, setChats] = useState<{ chat_id: string; name: string }[] | null>(null);
  const [chatID, setChatID] = useState('');
  const [fallback, setFallback] = useState('');
  const [gateMode, setGateMode] = useState<'smart' | 'addressed' | 'off'>('addressed');
  const [jev, setJev] = useState({ base_url: '', api_key: '', model: '' });
  // jevTest: the gate-style test (nothing written); jevSave: what 下一步 / 跳过 did to jev.json
  const [jevTest, setJevTest] = useState<{ running: boolean; usable?: boolean; reason?: string; hint?: string }>({ running: false });
  const [jevSave, setJevSave] = useState<{ saving?: boolean; saved?: boolean; cleared?: boolean; inUse?: string; error?: string }>({});
  const jevPrefilled = useRef(false);
  const [result, setResult] = useState<WizardResult | null>(null);
  const [saving, setSaving] = useState(false);
  const [restarted, setRestarted] = useState(false);
  const [restarting, setRestarting] = useState(false);
  const [restartError, setRestartError] = useState('');
  const [copied, setCopied] = useState('');
  // allow_from: defaults to * (everyone in the picked server) until the user edits it
  const [allowFrom, setAllowFrom] = useState<string | null>(null);
  // memory wiki models: start from what is in effect; only the ones changed go into the request
  const [wikiPick, setWikiPick] = useState<WizardWiki>({});
  const wikiInfo = state?.wiki;
  // the two "install globally" checkboxes: null = what the machine has now (off by default)
  const [memberWS, setMemberWS] = useState(false); // #1355: recommended for a team, the user ticks it
  const [globalPick, setGlobalPick] = useState<{ memory: boolean | null; guards: boolean | null }>({ memory: null, guards: null });
  const globalMemory = globalPick.memory ?? !!state?.global_memory;
  const globalGuards = globalPick.guards ?? !!state?.global_guards;

  useEffect(() => {
    // the routing checkbox starts from the saved choice (off stays off); no value = on
    getSetupState(lang).then((s) => { setState(s); }).catch(() => {});
    recheckCLIs();
    getMatrix().then((r) => { setVendors(r.vendors); setMatrix(r.matrix); }).catch(() => {});
    getExistingBots().then((r) => setExisting(r.bots)).catch(() => {});
  }, [lang, recheckCLIs]);
  const restoredGatePlatform = useRef('');
  useEffect(() => {
    if (!state || restoredGatePlatform.current === platform) return;
    restoredGatePlatform.current = platform;
    // a new install starts without the judge model (only the @-mentioned role answers); an existing one keeps what it had
    setGateMode(state.gate_modes?.[platform] || (!state.has_projects ? 'addressed' : state.gate_enabled === false && !state.gate_modes ? 'off' : 'smart'));
  }, [platform, state]);
  // refresh the jev hint with the fallback bot's name when reaching the jev step
  useEffect(() => { if (step === 5) getSetupState(lang, fallbackName).then(setState).catch(() => {}); }, [step]); // eslint-disable-line react-hooks/exhaustive-deps
  // the CLI step tells you to log in from a terminal: look again on reaching it and on coming back to the page
  useEffect(() => {
    if (step !== 2) return;
    const recheck = () => { getCLIs().then((r) => { setClis(r.clis.filter(shownCli)); setAcpPresets(r.acp_presets || []); setSupported((r.supported || []).filter(shownCli)); }).catch(() => {}); };
    recheck();
    window.addEventListener('focus', recheck);
    return () => window.removeEventListener('focus', recheck);
  }, [step]);

  // default CLI: first installed one that is logged in, else first supported
  const defaultAgent = useMemo(() => {
    const ok = (clis || []).filter((c) => c.supported);
    return (ok.find((c) => c.login === 'logged_in') || ok[0])?.agent_type || '';
  }, [clis]);
  useEffect(() => {
    if (!defaultAgent) return;
    setRoles((rs) => {
      const used = new Set(configuredNames);
      return rs.map((r) => {
        if (r.nameCustomized || r.reuse_project) {
          if (r.name) used.add(r.name);
          return r;
        }
        const name = platform === 'discord' && r.info?.username ? r.info.username
          : platform === 'qq' && qqNickname ? qqNickname
          : platform === 'feishu' ? '' : nextRoleName(r.agent_type || defaultAgent, [...used]);
        used.add(name);
        return { ...r, agent_type: r.agent_type || defaultAgent, name };
      });
    });
  }, [defaultAgent, configuredNames, platform, qqNickname]);

  const patchRole = (key: number, p: Partial<RoleDraft>) => setRoles((rs) => rs.map((r) => {
    if (r.key !== key) return r;
    const next = { ...r, ...p };
    const taken = [...configuredNames, ...rs.filter((x) => x.key !== key).map((x) => x.name || '')];
    if (p.agent_type && p.agent_type !== r.agent_type && !r.nameCustomized && !r.reuse_project && p.name === undefined) {
      next.name = platform === 'discord' && r.info?.username ? r.info.username
        : platform === 'qq' && qqNickname ? qqNickname
        : platform === 'feishu' ? '' : nextRoleName(p.agent_type, taken);
    }
    if (next.name !== r.name && next.keepPersonaName !== false && next.personaSlug && p.persona === undefined) {
      next.persona = personaWithName(next.persona, r.name || '', next.name || '');
    }
    return next;
  }));
  const addRole = () => setRoles(rs => [...rs, { ...newRole(), agent_type: defaultAgent,
    name: nextRoleName(defaultAgent, [...configuredNames, ...rs.map(r => r.name || '')]) }]);
  // Same rule as core ApplyWizard: an existing bot keeps its project name as is; a new bot's
  // name is cleaned, then falls back to role-N, then gets -N if taken.
  const projectNames = useMemo(() => {
    const taken = new Set<string>(state?.projects || []);
    const used = new Set<string>();
    return roles.map((r, i) => {
      if (r.reuse_project) { used.add(r.reuse_project); return r.reuse_project; }
      const same = existing.find((b) => b.bot_id && b.bot_id === r.info?.bot_id);
      if (same) { used.add(same.project); return same.project; } // the same bot is already configured
      const base = cleanName(r.name || r.info?.username || '') || `role-${i + 1}`;
      let n = base;
      for (let k = 2; taken.has(n) || used.has(n); k++) n = `${base}-${k}`;
      used.add(n);
      return n;
    });
  }, [roles, state?.projects, existing]);
  const projectOf = (r: RoleDraft) => projectNames[roles.indexOf(r)] ?? `role-${roles.indexOf(r) + 1}`;
  const nameOf = (r: RoleDraft) => r.name || r.info?.username || r.reuse_project || projectOf(r);
  // an existing bot whose persona is left alone keeps the reply language already in it
  const keptLang = (r: RoleDraft) => !!r.reuse_project && !r.editPersona;
  const keptRoles = roles.filter(keptLang);

  // ── Discord ──
  const check = async (r: RoleDraft, body: { token?: string; reuse_project?: string }) => {
    patchRole(r.key, { checking: true, error: undefined });
    try {
      const info = await checkDiscord({ ...body, lang });
      // A pasted token of a bot that is already configured is that existing bot: switch to the
      // reuse view (its persona is shown read-only and only written when 改人设 is ticked).
      const reuse = body.reuse_project || existing.find((b) => b.bot_id && b.bot_id === info.bot_id)?.project;
      patchRole(r.key, { info, checking: false, ...(!r.nameCustomized ? { name: info.username } : {}),
        ...(reuse ? { reuse_project: reuse, token: '' } : {}) });
      // an existing bot keeps its server: default to the guild already in its config (H3.3)
      const exGuild = reuse ? existing.find((b) => b.project === reuse)?.guild_id : undefined;
      if (!guildID) setGuildID(exGuild || info.guilds[0]?.id || '');
      if (reuse) {
        const ex = existing.find((b) => b.project === reuse);
        patchRole(r.key, { name: ex?.username || reuse, nameCustomized: true, agent_type: ex?.agent_type || r.agent_type, existingWorkDir: ex?.work_dir, editPersona: false, persona: '', existingPersona: undefined });
        if (ex?.work_dir) {
          getSetupPersona(ex.agent_type, ex.work_dir).then((p) => patchRole(r.key, { existingPersona: p })).catch(() => patchRole(r.key, { existingPersona: null }));
        } else {
          patchRole(r.key, { existingPersona: null });
        }
      }
    } catch (e: any) {
      patchRole(r.key, { checking: false, error: e?.message || String(e), info: undefined });
    }
  };
  const first = roles[0];
  useEffect(() => {
    if (!guildID || !first?.info) return;
    listChannels({ guild_id: guildID, ...(first.reuse_project ? { reuse_project: first.reuse_project } : { token: first.token }) })
      .then((r) => { setChannels(r.channels); setChannelID((c) => (r.channels.some((x) => x.id === c) ? c : r.channels[0]?.id || '')); })
      .catch(() => setChannels([]));
  }, [guildID, first?.info, first?.reuse_project, first?.token]);
  const guilds = first?.info?.guilds || [];

  // ── Feishu chats ──
  const loadChats = useCallback(async () => {
    if (!feishu) return;
    try {
      const r = await listFeishuChats(feishu);
      setChats(r.chats);
      if (r.chats[0]) setChatID((c) => c || r.chats[0].chat_id);
    } catch { setChats([]); }
  }, [feishu]);
  useEffect(() => { loadChats(); }, [loadChats]);

  // ── 自建平台 ──
  const detectHub = useCallback(async () => {
    setHubBusy('detect'); setHubErr('');
    try { setHub(await getLocalHub(lang)); } catch (e: any) { setHubErr(e?.message || String(e)); }
    setHubBusy('');
  }, [lang]);
  useEffect(() => { if (platform === 'cloud_web' && step === 1 && !hub) detectHub(); }, [platform, step]); // eslint-disable-line react-hooks/exhaustive-deps
  const startHub = async () => {
    setHubBusy('start'); setHubErr('');
    try { setHub(await startLocalHub(lang)); } catch (e: any) { setHubErr(e?.message || String(e)); }
    setHubBusy('');
  };
  // local hub this wizard started: address and token are filled in by the server (nothing to type or test)
  const cwLocalKnown = !cwRemote && !!hub?.running && hub.token_known;
  const cwURL = cwRemote ? cw.url : hub?.running ? hub.url || '' : '';
  const cwKey = `${cwURL}|${cw.token}`;
  const cwOK = cwLocalKnown || (cwTest.key === cwKey && cwTest.result?.ok === true);
  const runCwTest = useCallback(async (url: string, token: string) => {
    const key = `${url}|${token}`;
    setCwTest({ running: true, key });
    try { setCwTest({ running: false, key, result: await testCloudWeb({ url, token, lang }) }); } catch (e: any) {
      setCwTest({ running: false, key, result: { ok: false, code: 'error', message: e?.message || String(e) } });
    }
  }, [lang]);
  const cwTimer = useRef<number | undefined>(undefined);
  useEffect(() => {
    window.clearTimeout(cwTimer.current);
    if (platform !== 'cloud_web' || cwLocalKnown || !cwURL || !cw.token) return;
    cwTimer.current = window.setTimeout(() => runCwTest(cwURL, cw.token), 800); // 来源：同 jev，输入停顿后再测（无数据依据的交互延迟）
    return () => window.clearTimeout(cwTimer.current);
  }, [platform, cwLocalKnown, cwURL, cw.token, runCwTest]);
  const cwNames = roles.map((r) => nameOf(r));
  const cwNameTwice = cwNames.some((n, i) => cwNames.indexOf(n) !== i);
  // an existing Discord bot also joins the platform: same project (persona, CLI) — its Discord section is kept
  const pickExisting = (r: RoleDraft, b: ExistingBot) => {
    patchRole(r.key, { reuse_project: b.project, name: b.username || b.project, agent_type: b.agent_type || r.agent_type,
      existingWorkDir: b.work_dir, editPersona: false, persona: '', existingPersona: b.work_dir ? undefined : null });
    if (b.work_dir) {
      getSetupPersona(b.agent_type, b.work_dir).then((p) => patchRole(r.key, { existingPersona: p })).catch(() => patchRole(r.key, { existingPersona: null }));
    }
  };

  // ── fallback default = first bot ──
  const projects = roles.map(projectOf);
  useEffect(() => {
    if (!projects.includes(fallback)) setFallback(projects[0] || '');
  }, [projects.join('|')]); // eslint-disable-line react-hooks/exhaustive-deps
  const fallbackName = nameOf(roles.find((r) => projectOf(r) === fallback) || roles[0]);

  // ── jev: prefill the one in use; test on change (nothing written); 下一步 saves, 跳过 removes ──
  const existingJev = state?.jev?.logprobs ? state.jev : undefined;
  useEffect(() => {
    if (existingJev && !jevPrefilled.current) {
      jevPrefilled.current = true;
      setJev({ base_url: existingJev.url, api_key: '', model: existingJev.model });
    }
  }, [existingJev?.url, existingJev?.model]); // eslint-disable-line react-hooks/exhaustive-deps
  const jevUnchanged = !!existingJev && jev.base_url === existingJev.url && jev.model === existingJev.model && !jev.api_key;
  const jevTimer = useRef<number | undefined>(undefined);
  useEffect(() => {
    window.clearTimeout(jevTimer.current);
    setJevSave({});
    if (!jev.base_url || !jev.model || jevUnchanged) { setJevTest({ running: false }); return; }
    jevTimer.current = window.setTimeout(async () => {
      setJevTest({ running: true });
      try {
        const r = await testJev({ ...jev, lang, fallback_name: fallbackName });
        setJevTest({ running: false, usable: r.usable, reason: r.reason, hint: r.hint });
      } catch (e: any) {
        setJevTest({ running: false, usable: false, reason: e?.message || String(e) });
      }
    }, 800); // 来源：输入停顿后再测，免得每敲一个字发一次请求（无数据依据的交互延迟，可改）
    return () => window.clearTimeout(jevTimer.current);
  }, [jev, lang, fallbackName, jevUnchanged]);

  // 下一步 on the jev step: unchanged → keep; empty → remove; tested usable → save. 跳过 → remove.
  // 下一步 / 跳过 never remove a working jev: skipping (or leaving the boxes empty) keeps the one in
  // use. Only the explicit 不用 jev button removes jev.json. A tested, usable new jev is saved on 下一步.
  const keepExistingJev = () => setJev(existingJev ? { base_url: existingJev.url, api_key: '', model: existingJev.model } : { base_url: '', api_key: '', model: '' });
  const jevNext = async (mode: 'next' | 'skip' | 'remove' = 'next') => {
    if (mode === 'skip' || (mode === 'next' && (jevUnchanged || !jev.base_url))) { keepExistingJev(); go(1); return; }
    const body = mode === 'remove' ? { base_url: '', api_key: '', model: '', remove: true } : jev;
    setJevSave({ saving: true });
    try {
      const r = await saveJev({ ...body, lang, fallback_name: fallbackName });
      setJevSave({ saved: r.saved, cleared: r.cleared, inUse: r.in_use });
      if (r.saved || r.cleared) {
        if (r.cleared) { jevPrefilled.current = true; setJev({ base_url: '', api_key: '', model: '' }); setState((st) => (st ? { ...st, jev: undefined } : st)); }
        go(1);
      } else {
        setJevTest({ running: false, usable: false, reason: r.reason, hint: r.hint });
      }
    } catch (e: any) {
      setJevSave({ error: e?.message || String(e) });
    }
  };

  // default: everyone in the picked server (the bots stay pinned to it), so a team channel answers
  // its other members too; the owners still get admin_from on the server side
  const allowFromValue = allowFrom ?? '*';

  // ── request ──
  const buildRequest = (maskSecrets = false, connectionTest = false): WizardRequest => {
    if (platform === '') throw new Error('No platform selected');
    if (platform === 'dsh' || platform === 'here' || platform === 'youtube') throw new Error('This platform uses its own setup form');
    const mask = (s: string, ph: string) => (maskSecrets && s ? ph : s);
    const req: WizardRequest = {
      platform: platform === 'feishu' ? ((feishu?.platform_type as 'feishu' | 'lark') || 'feishu') : platform,
      language: lang,
      roles: roles.map((r, i) => ({
        ...(r.reuse_project ? { reuse_project: r.reuse_project } : platform === 'discord' ? { token: mask(r.token, `<BOT_TOKEN_${i + 1}>`) } : {}),
        ...(!r.reuse_project ? {
          name: platform !== 'cloud_web' && !r.nameCustomized ? undefined : nameOf(r),
          name_customized: !!r.nameCustomized, keep_persona_name: r.keepPersonaName,
        } : {}),
        // QQ: the connection test runs before we know whether this NapCat is already
        // configured, so it stays quiet about the CLI for every role; a real submit omits it only
        // for a reused role, and a new role sends the CLI the review step shows (#552)
        agent_type: platform === 'qq' && (connectionTest || (r.reuse_project && !r.agentTouched)) ? undefined : r.agent_type,
        ...(r.agent_type === 'acp' && !r.reuse_project ? {
          agent_cmd: (r.agent_cmd || '').trim(),
          ...(Object.keys(parseEnvLines(r.agent_env)).length ? { agent_env: parseEnvLines(r.agent_env) } : {}),
          ...((r.work_dir || '').trim() ? { work_dir: (r.work_dir || '').trim() } : {}),
        } : {}),
        ...(!r.reuse_project ? { persona: r.persona || undefined, reply_language: r.reply_language }
          : r.editPersona ? { persona: r.persona || undefined, reply_language: r.reply_language, edit_persona: true } : {}),
        ...(r.personaSlug !== undefined ? { persona_preset: r.personaSlug } : {}),
        ...(r.avatar !== undefined ? { avatar: r.avatar } : {}),
        ...(r.useProvider ? { provider: { vendor: r.provider.vendor, base_url: r.provider.base_url || undefined,
          api_key: mask(r.provider.api_key, '<API_KEY>'), model: r.provider.model || undefined,
          // #1498: only DSH has an output cap the wizard writes (llm-deepseek maxTokens); empty = the server default
          ...(r.agent_type === 'dsh' && Number(r.provider.max_tokens) > 0 ? { max_tokens: Math.floor(Number(r.provider.max_tokens)) } : {}) } } : {}),
      })),
      // 自建平台: by display name (unique there) — a re-run reuses an existing member of the same name,
      // so the project name guessed here (projectNames) can differ from the one the server plans
      // adding a role never moves the lead: the server keeps the recorded one, so none is sent
      fallback_role: addMode ? undefined : platform === 'cloud_web' ? nameOf(roles.find((r) => projectOf(r) === fallback) || roles[0])
        : platform !== 'feishu' && platform !== 'qq' ? fallback : undefined,
      fallback_bot_id: !addMode && platform === 'discord' ? roles.find((r) => projectOf(r) === fallback)?.info?.bot_id : undefined,
      ...(addMode ? { append_only: true } : {}),
    };
    if (platform === 'discord') {
      req.discord = { guild_id: guildID, channel_id: channelID };
      if (allowFromValue.trim()) req.allow_from = allowFromValue.trim();
    }
    // http_url: "" = not set, and the server keeps whatever the panel saved; share_session only
    // travels when ticked so a rerun never turns it off (#710 件 5)
    if (platform === 'qq') req.qq = {
      ws_url: qq.ws_url.trim(), token: mask(qq.token, '<NAPCAT_TOKEN>') || undefined, allow_from: qq.allow_from.trim(),
      ...(qq.clear_token ? { clear_token: true } : {}),
      ...(qq.http_url.trim() ? { http_url: qq.http_url.trim() } : {}),
      ...(qq.share_session_in_channel ? { share_session_in_channel: true } : {}),
    };
    if (platform === 'cloud_web') req.cloud_web = cwLocalKnown ? {} : { url: cwURL, token: mask(cw.token, '<PLATFORM_BOT_TOKEN>') };
    if (platform === 'feishu' && feishu) req.feishu = { ...feishu, app_secret: mask(feishu.app_secret, '<APP_SECRET>'), chat_id: chatID };
    if (wikiInfo) {
      const w: WizardWiki = {};
      (['daily', 'night', 'split'] as const).forEach((k) => { if (wikiPick[k] && wikiPick[k] !== wikiInfo.current[k]) w[k] = wikiPick[k]; });
      if (Object.keys(w).length) req.wiki = w;
    }
    req.global_memory = globalMemory;
    req.global_guards = globalGuards;
    if (roles.length > 1 && memberWS) req.member_workspaces = true;
    if (maskSecrets && jev.base_url) req.jev = { base_url: jev.base_url, api_key: mask(jev.api_key, '<JEV_KEY>'), model: jev.model };
    // the submitted request and the copyable AI command carry the same routing setting
    const gate = wizardGate(visibleSteps.includes(4), gateMode !== 'off', gateMode);
    if (gate) req.gate = gate;
    return req;
  };

  const save = async () => {
    setSaving(true);
    try { setResult(await applyWizard(buildRequest())); } catch (e: any) {
      setResult({ ok: false, error: e?.message || String(e), steps: [], roles: [], jev_ok: false, jev_hint: '', restart_required: false, dry_run: false });
    }
    setSaving(false);
    setStep(6);
  };

  const copy = async (id: string, text: string) => {
    await copyText(text); // clipboard blocked: text stays visible
    setCopied(id);
    window.setTimeout(() => setCopied(''), 1500); // 来源：“已复制”提示停留时间，纯界面
  };

  const cliPrompt = (r: RoleDraft) => {
    const body = JSON.stringify({ ...buildRequest(true), roles: [buildRequest(true).roles[roles.indexOf(r)]] }, null, 2);
    const vendor = vendors.find((v) => v.id === r.provider.vendor);
    return zh
      ? `请帮我把本机 bothouse 的角色「${nameOf(r)}」配置成用第三方 API${vendor ? `（${vendor.label}）` : ''}，挂在 ${r.agent_type} 上。\n` +
        `做法：在 bothouse 目录运行 \`bothouse setup matrix\` 看这家挂到 ${r.agent_type} 是原生还是转换；` +
        `然后把下面的 JSON 存成文件，把占位符换成真实值，运行 \`bothouse setup apply --json <文件>\`（或 POST 到 http://localhost:<管理端口>/api/v1/setup/apply）。\n` +
        `key 我会单独给你，不要打印或写进日志。做完把输出 JSON 里的 steps 告诉我。\n\n${body}`
      : `Please configure the bothouse role "${nameOf(r)}" on this machine to use a third-party API${vendor ? ` (${vendor.label})` : ''} on ${r.agent_type}.\n` +
        `Run \`bothouse setup matrix\` to see whether this provider is native or converted for ${r.agent_type}; then save the JSON below to a file, ` +
        `replace the placeholders, and run \`bothouse setup apply --json <file>\` (or POST it to http://localhost:<management port>/api/v1/setup/apply).\n` +
        `I will give you the key separately; never print or log it. Tell me the "steps" from the output JSON.\n\n${body}`;
  };

  // wiki model options: engines whose CLI is on this machine or used by a role, plus the one in effect
  const wikiOptions = (k: keyof WizardWiki) => {
    if (!wikiInfo) return [];
    const have = new Set([...(clis || []).map((c) => c.agent_type), ...roles.map((r) => r.agent_type)]);
    return wikiInfo.engines.filter((e) => have.has(e.agent_type) || e.id === wikiInfo.current[k]);
  };

  // ── step validity ──
  const dshNoLogin = clis?.find((c) => c.agent_type === 'dsh')?.login === 'not_logged_in';
  const stepOK = [
    picked !== '',
    platform === 'discord' ? roles.every((r) => r.info) && !!guildID : platform === 'cloud_web' ? cwOK && !cwNameTwice
      : platform === 'qq' ? !qqTest.running && qqTest.key === qqKey && !!qqTest.ok : !!feishu,
    roles.every((r) => {
      if (!r.agent_type) return false;
      // acp has no CLI to detect: without its launch command the bridge cannot start the role
      if (r.agent_type === 'acp' && !r.reuse_project && !(r.agent_cmd || '').trim()) return false;
      // DSH with no key anywhere fails every turn (core dshModelSetup): its own login, or a provider with a key
      if (r.agent_type === 'dsh' && !r.reuse_project && !r.useProvider && dshNoLogin) return false;
      if (!r.useProvider) return true;
      if (r.agent_type === 'dsh' && !r.provider.api_key) return false;
      const v = vendors.find((x) => x.id === r.provider.vendor);
      if (r.provider.vendor === 'custom' && !r.provider.base_url) return false; // custom: base_url required
      if (!v?.model && !r.provider.model) return false;                      // no default model: model required
      return true;
    }),
    true, !!fallback || platform === 'feishu' || platform === 'qq',
    // jev: empty (= skip), the one already in use, or tested usable; a failing one is never written — try another or skip
    !jevTest.running && !jevSave.saving && (!jev.base_url ? true : !jev.model ? false : jevUnchanged || jevTest.usable === true), true,
  ];
  // Adding roles preserves participation; every initial install offers the choice.
  const visibleSteps = picked === 'youtube' ? [0, 1] : (addMode ? [0, 1, 2, 3, 5, 6] : [0, 1, 2, 3, 4, 5, 6])
    .filter((s) => s !== 5 || gateMode === 'smart') // the judge model page only matters for smart routing
    .filter((s) => platform !== 'qq' || (s !== 4 && s !== 5)); // QQ: one bot, gate and jev are optional extras
  const pos = visibleSteps.indexOf(step);
  const go = (d: number) => setStep(visibleSteps[Math.min(Math.max(pos + d, 0), visibleSteps.length - 1)]);

  const loginBadge = (c: LocalCLI) =>
    c.login === 'logged_in' ? <Badge variant="success">{T.loggedIn}</Badge>
      : c.login === 'not_logged_in' ? <Badge variant="warning">{T.notLoggedIn}</Badge> : <Badge>{T.unknownLogin}</Badge>;

  if (picked === 'dsh' && step > 0) return addMode ? <DSHAdd lang={lang} onBack={() => { clearDSHDraft(); setStep(0); }} /> : <DSHSetup lang={lang} onBack={() => { clearDSHDraft(); setStep(0); }} />;

  if ((picked === 'youtube' || picked === 'twitch') && step > 0) {
    const LivestreamSetup = picked === 'youtube' ? YouTubeSetup : TwitchSetup;
    return <LivestreamSetup lang={lang}
      projects={state ? (state.projects || []).map(name => ({ name, label: shownProject(name) })) : null}
      initialProject={fromLivestreams ? searchParams.get('project') ?? undefined : undefined}
      onBack={() => fromLivestreams ? navigate('/livestreams') : setStep(0)} />;
  }

  if (picked === 'qq' && step > 0 && officialQQ) return <QQSetup clis={clis} projects={state?.projects || []} onBack={() => setOfficialQQ(false)} />;

  const needsTool = cliError || (clis !== null && !clis.some(tool => tool.supported && tool.login === 'logged_in' && (picked !== 'dsh' || tool.agent_type === 'dsh')));
  const cliPrereq = (
    <>
      {/* #1881: what the machine needs, before any bot is set up */}
      <div className="p-3 rounded-xl border border-gray-200 dark:border-gray-700 space-y-2" data-testid="cli-prereq">
        <div className="flex items-center justify-between gap-2">
          <p className="text-sm font-medium text-gray-800 dark:text-gray-200">{T.prereqTitle}</p>
          <Button size="sm" variant="secondary" disabled={cliChecking} onClick={() => { recheckCLIs(); }} data-testid="cli-recheck">
            {cliChecking ? <Loader2 size={12} className="animate-spin" /> : <RefreshCw size={12} />}{T.prereqRecheck}
          </Button>
        </div>
        <p className="text-xs text-gray-500">{picked === 'dsh' ? T.prereqDSH : T.prereqOne}</p>
        {cliError && <p role="alert" className="text-sm text-red-500" data-testid="cli-recheck-error">{T.prereqError}</p>}
        {/* #2907: every CLI bothouse can drive, installed ones first; the missing ones say so and how to install them */}
        {clis && ([[T.prereqHave, true], [T.prereqCanAdd, false]] as const).map(([title, installed]) => {
          const rows = supported.map((o) => ({ o, found: clis.find((c) => c.agent_type === o.agent_type && c.supported) })).filter((x) => !!x.found === installed);
          if (rows.length === 0) return null;
          return (
            <div key={title} className="space-y-1.5 pt-1" data-testid={installed ? 'cli-group-installed' : 'cli-group-missing'}>
              <p className="text-xs font-medium text-gray-500 dark:text-gray-400">{title} ({rows.length})</p>
              {rows.map(({ o, found }) => {
                const status = !found ? 'missing' : found.login === 'not_logged_in' ? 'login' : 'ready';
                const note = zh ? o.install_note_zh : o.install_note_en;
                return (
                  <div key={o.agent_type} className="flex flex-wrap items-center gap-x-2 gap-y-1 text-sm" data-testid={`cli-prereq-${o.agent_type}`} data-status={status}>
                    <span className={`w-32 shrink-0 font-medium ${found ? 'text-gray-900 dark:text-gray-100' : 'text-gray-500 dark:text-gray-400'}`}>{o.display || o.label}</span>
                    {status === 'missing' ? <Badge>{T.prereqMissing}</Badge> : status === 'login' ? <Badge variant="warning">{o.agent_type === 'dsh' ? T.prereqApiNeeded : T.prereqLogin}</Badge>
                      : found?.login === 'logged_in' ? <Badge variant="success">{T.prereqReady}</Badge> : <Badge>{T.unknownLogin}</Badge>}
                    {status === 'missing' && o.install && <>
                      <code className="min-w-0 break-words text-xs text-gray-600 dark:text-gray-300 select-all" title={T.prereqInstall}>{o.install}</code>
                      {note && <span className="text-xs text-amber-700 dark:text-amber-400">{note}</span>}
                      {/* no button: a Windows PowerShell line has no one-click install (core planCLIInstall); iFlow was shut down by its vendor */}
                      {!o.install.startsWith('powershell') && o.agent_type !== 'iflow' && <CLIInstallButton agentType={o.agent_type} T={T} onDone={recheckCLIs} />}
                    </>}
                    {status === 'login' && <CLILoginAction agentType={o.agent_type} loginCmd={o.login} T={T} onDone={recheckCLIs} />}
                    {found && <span className="ml-auto text-[11px] text-gray-400 truncate">{found.version || found.path}</span>}
                  </div>
                );
              })}
            </div>
          );
        })}
      </div>
    </>
  );
  const platformCards = [['qq', 'QQ', T.qqDesc, MessageCircle], ['discord', 'Discord', T.discordDesc, MessageSquare], ['feishu', zh ? '飞书 / Lark' : 'Feishu / Lark', T.feishuDesc, Smartphone],
          ['dsh', 'DSH', T.dshDesc, Puzzle],
          ['twitch', 'Twitch', zh ? '把 Twitch 频道聊天接到桌宠' : 'Connect Twitch channel chat to your desktop pet', MessageCircle],
          ['youtube', 'YouTube Live', zh ? '将直播聊天接到桌宠' : 'Connect livestream chat to your desktop pet', MessageCircle] /* 自建平台入口停用（用户 11-05 定不再维护）：, ['cloud_web', T.cloudWebLabel, T.cloudWebDesc, Globe] */] as const;
  const platformCard = ([k, label, desc, Icon]: (typeof platformCards)[number]) => (
    <button key={k} disabled={hereBusy} aria-pressed={!hereFirst && picked === k} data-testid={`platform-${k}`} onClick={() => {
      setPlatform(k);
      if (hereFirst) setStep(1); // the choice is the step: go straight to that platform's setup
      if (k === 'feishu' || k === 'qq') setRoles((rs) => rs.slice(0, 1));
      if ((k as string) === 'cloud_web' || k === 'dsh') setRoles((rs) => rs.map((r, i) => (i === 0 && !r.name && !r.reuse_project ? { ...r, name: T.cwDefaultName } : r)));
    }}
      className={`setup-platform w-full text-left p-4 rounded-xl border transition-all ${!hereFirst && picked === k ? 'border-accent bg-accent/5' : 'border-gray-200 dark:border-gray-700 hover:border-accent/50'}`}>
      <div className="flex items-center gap-2 font-medium text-gray-900 dark:text-white"><Icon size={16} />{label}{!hereFirst && picked === k && <Check size={14} className="text-accent" />}
        {state?.configured_platforms?.[k] && <Badge variant="success">{T.platformConfigured}</Badge>}</div>
      <p className="text-xs text-gray-500 mt-1">{desc}</p>
    </button>
  );
  // the big box: preselected on a fresh install; an old user sees it unpressed, their platform still the default
  const hereBox = (
    <>
      <button type="button" className="setup-here" aria-pressed={hereFirst} disabled={hereBusy} data-testid="platform-here" onClick={() => { setPlatform('here'); void openHere(); }}>
        <span className="setup-home" aria-hidden="true"><MessagesSquare size={34} strokeWidth={1.6} /></span>
        <strong>{T.hereTitle}</strong>
        <span className="setup-here-desc">{T.hereDesc}</span>
        <span className="setup-here-go bg-accent text-white dark:text-black yellow:text-gray-900">{hereBusy ? <><Loader2 size={16} className="animate-spin" />{T.hereOpening}</> : T.hereGo}</span>
      </button>
      {hereError && <p role="alert" className="text-center text-sm text-red-500" data-testid="here-error">{T.hereFailed}{hereError}</p>}
    </>
  );
  const toolCheck = (
    <details className="pt-1 text-sm" data-testid="cli-prereq-details" open={needsTool}>
      <summary className="cursor-pointer select-none font-medium text-ink">{T.prereqSummary}</summary>
      <div className="pt-2">{cliPrereq}</div>
    </details>
  );
  const platformChoice = (
    <>
      {hereFirst ? <>
        <h1 className="pb-2 text-center text-2xl font-bold text-gray-900 dark:text-white">{T.hereQ}</h1>
        {hereBox}
        {needsTool && toolCheck}
        <p className="pt-2 text-center text-sm text-gray-500 dark:text-gray-400">{T.hereOr}</p>
      </> : <p className="text-sm font-medium text-gray-800 dark:text-gray-200">{T.platformQ}</p>}
      <div className={hereFirst ? 'setup-others grid grid-cols-1 sm:grid-cols-3 gap-3' : 'grid grid-cols-1 sm:grid-cols-2 gap-3'}>
        {!hereFirst && here && (
          <button type="button" disabled={hereBusy} data-testid="platform-here" onClick={() => { setPlatform('here'); void openHere(); }}
            className="setup-platform w-full text-left p-4 rounded-xl border border-gray-200 dark:border-gray-700 hover:border-accent/50 transition-all">
            <div className="flex items-center gap-2 font-medium text-gray-900 dark:text-white"><MessagesSquare size={16} />{T.hereTitle}</div>
            <p className="text-xs text-gray-500 mt-1">{T.hereDesc}</p>
          </button>
        )}
        {platformCards.filter(([k]) => k !== 'qq' && (k !== 'youtube' || platformParam === 'youtube' ||
          (state?.youtube_setup && !!state.projects?.length))).map(platformCard)}
      </div>
      {!picked && <p role="status" className="text-xs text-amber-700 dark:text-amber-400" data-testid="platform-required">{T.platformRequired}</p>}
      {/* NapCat is no longer maintained: QQ stays folded under Advanced across initial and revisit flows (#3092). */}
      <details className="setup-others text-sm" data-testid="platform-advanced" open={platformParam === 'qq'}>
        <summary className="cursor-pointer select-none text-gray-500 dark:text-gray-400">{T.advanced}</summary>
        <p className="py-2 text-xs text-amber-700 dark:text-amber-400">{T.qqUnmaintained}</p>
        {platformCards.filter(([k]) => k === 'qq').map(platformCard)}
      </details>
    </>
  );

  return (
    <div ref={rootRef} className="setup-wizard animate-fade-in space-y-4 w-full max-w-4xl mx-auto" data-testid="setup-wizard">
      {/* /roles and / send an unconfigured install here (RoleList); say so, or the logo looks dead (#3090 #3) */}
      {searchParams.get('reason') === 'unconfigured' && (
        <p role="status" className="rounded-control bg-amber-500/10 px-3 py-2 text-sm text-amber-800 dark:text-amber-300" data-testid="setup-unconfigured">
          {t('setup.unconfiguredRedirect')}
        </p>
      )}
      {!choosing && !addMode && step > 0 && <div className="setup-welcome">
        <span className="setup-home" aria-hidden="true"><House size={26} strokeWidth={1.7} /></span>
        <p className="setup-eyebrow">{T.welcomeEyebrow}</p>
        <h1>{T.welcomeTitle}</h1>
        <p className="setup-intro">{T.welcomeIntro}</p>
        <div className="setup-team" aria-label={T.teamCliNames}>
          {[
            { src: withBase('/avatars/orange.png'), name: 'Claude' },
            { src: withBase('/avatars/dragon.png'), name: 'Codex' },
            { src: withBase('/avatars/whale.png'), name: 'DSH (DeepSeek Harness)' },
            { src: withBase('/avatars/lanxi.png'), name: 'MiniMax' },
          ].map(({ src, name }) => (
            <span key={name} title={name}>
              <img src={src} alt={name} width={42} height={42} />
              <small>{name.startsWith('DSH') ? 'DSH' : name}</small>
            </span>
          ))}
        </div>
      </div>}
      {!choosing && <div className="flex items-start justify-between gap-4">
        <div>
          {(step === 0 || addMode) && (
            <h1 className="text-lg font-bold text-gray-900 dark:text-white">
              {addPlatformMode || (!addMode && !hereFirst) ? T.addPlatformTitle : addMode ? t('nav.addRole') : T.title}
            </h1>
          )}
          {addMode && <p className="text-sm text-ink-soft" data-testid="add-mode-progress">{T.appendNote} {pos + 1}/{visibleSteps.length} · {T.steps[step]}</p>}
          {step > 0 && !addMode && <h2 className="text-lg font-bold text-gray-900 dark:text-white">{T.title}</h2>}
          <p className="text-sm text-gray-500 dark:text-gray-400" data-testid="setup-subtitle">{picked === 'dsh' ? (zh ? '检测 dsh → 安装插件 → 打开 DSH 网页。角色、CLI 和人设在 DSH 页面上配置。' : 'Detect dsh → install plugins → open DSH web. Configure roles, CLIs and personas in DSH.') : visibleSteps.map(s => T.steps[s]).join(' → ')}</p>
          {addMode && (state?.projects?.length ?? 0) > 0 && (
            <p className="text-xs text-gray-500 mt-1" data-testid="add-mode-existing">{zh ? '已有角色：' : 'Existing roles: '}<b>{(state!.project_display_names || state!.projects!).join(zh ? '、' : ', ')}</b></p>
          )}
          {picked !== 'dsh' && picked !== 'youtube' && roles.some((r) => !keptLang(r)) && (
            <p className="text-sm text-gray-700 dark:text-gray-300 mt-1" data-testid="reply-lang-line">{T.replyLangLine}<b>{langLabel(lang)}</b><span className="text-xs text-gray-500">{T.replyLangHow}</span></p>
          )}
          {keptRoles.length > 0 && (
            <p className="text-sm text-gray-700 dark:text-gray-300 mt-1" data-testid="reply-lang-kept">{T.replyLangKeptLine}
              {keptRoles.map((r, i) => <span key={r.key}>{i > 0 && '、'}{nameOf(r)} → <b>{keptLangLabel(T, r.existingPersona)}</b></span>)}
              <span className="text-xs text-gray-500">{T.replyLangKeptHow}</span></p>
          )}
        </div>
        <Link to="/roles?manual=1" className="text-xs text-gray-400 hover:text-accent whitespace-nowrap">{T.manualOther}</Link>
      </div>}

      {/* stepper: only shown once a platform flow is entered (#3092) */}
      {!choosing && step > 0 && <div className="setup-steps flex flex-wrap gap-1.5" aria-label={T.title}>
        {(picked === 'dsh' ? [0] : visibleSteps).map((s, i) => (
          <span key={s} aria-current={s === step ? 'step' : undefined} className={`px-2.5 py-1 rounded-full text-xs ${s === step ? 'bg-accent text-white dark:text-black yellow:text-gray-900' : i < pos ? 'bg-accent/15 text-accent' : 'bg-gray-100 dark:bg-white/[0.06] text-gray-500 yellow:bg-white yellow:ring-1 yellow:ring-inset yellow:ring-gray-200'}`}>
            {i + 1}. {T.steps[s]}
          </span>
        ))}
      </div>}

      <Card className="setup-card space-y-6 text-gray-800 dark:text-gray-200">
        {/* 0 platform */}
        {step === 0 && (
          <div className="space-y-3">
            {needsTool && !hereFirst && toolCheck}
            {platformChoice}
            {!needsTool && toolCheck}
          </div>
        )}

        {/* 1 bots (discord) */}
        {step === 1 && platform === 'discord' && (
          <div className="space-y-4">
            <p className="text-xs text-gray-500">{T.rolesNote}</p>
            {roles.map((r, idx) => (
              <div key={r.key} className="p-3 rounded-xl border border-gray-200 dark:border-gray-700 space-y-3" data-testid={`role-${idx}`}>
                <div className="flex items-center justify-between">
                  <span className="text-sm font-medium text-gray-800 dark:text-gray-200"><Bot size={14} className="inline mr-1" />{T.roleLabel} {idx + 1}{r.info && ` · ${r.info.username}`}</span>
                  {roles.length > 1 && <Button size="sm" variant="ghost" onClick={() => setRoles((rs) => rs.filter((x) => x.key !== r.key))}><Trash2 size={12} />{T.remove}</Button>}
                </div>
                {!addMode && existing.length > 0 && (
                  <div className="space-y-1.5">
                    <p className="text-xs text-gray-500">{T.existingBots}</p>
                    <div className="flex flex-wrap gap-2">
                      {existing.map((b) => {
                        const taken = roles.some((o) => o.key !== r.key && o.reuse_project === b.project);
                        const sel = r.reuse_project === b.project;
                        return (
                          <Button key={b.project} size="sm" variant={sel ? 'primary' : 'secondary'} disabled={taken || !!b.error}
                            onClick={() => check(r, { reuse_project: b.project })}>
                            {sel ? <Check size={12} /> : null}{b.username || shownProject(b.project)}<span className="opacity-60">({shownProject(b.project)})</span>
                          </Button>
                        );
                      })}
                    </div>
                  </div>
                )}
                {!r.reuse_project && (
                  <div className="space-y-2">
                    <p className="text-xs text-gray-500">{T.noBotHelp} <a className="text-accent inline-flex items-center gap-0.5" href="https://discord.com/developers/applications" target="_blank" rel="noreferrer">{T.openPortal}<ExternalLink size={11} /></a></p>
                    <div className="flex gap-2 items-end">
                      <div className="flex-1"><Input type="password" label={T.tokenLabel} value={r.token} data-testid={`token-${idx}`}
                        onChange={(e) => patchRole(r.key, { token: e.target.value.trim(), info: undefined })} /></div>
                      <Button disabled={!r.token || r.checking} onClick={() => check(r, { token: r.token })} data-testid={`check-${idx}`}>
                        {r.checking ? <Loader2 size={14} className="animate-spin" /> : null}{r.checking ? T.checking : T.check}
                      </Button>
                    </div>
                  </div>
                )}
                {r.error && <p className="text-xs text-red-500 flex items-center gap-1"><XCircle size={12} />{r.error}</p>}
                {r.info && (
                  <div className="text-xs space-y-1">
                    <p className="text-emerald-600 flex items-center gap-1"><CheckCircle2 size={12} />{r.info.username} ({r.info.bot_id})</p>
                    {r.info.intent_known === false
                      ? <p className="text-amber-600">{T.intentUnknown}</p>
                      : !r.info.message_content_intent && <p className="text-amber-600">{T.intentOff}</p>}
                    {guildID && !r.info.guilds.some((g) => g.id === guildID) && (
                      <p className="text-amber-600">{T.notInGuild} <a className="text-accent underline" target="_blank" rel="noreferrer"
                        href={`${r.info.invite_url}&guild_id=${guildID}`}>{T.invite}</a></p>
                    )}
                  </div>
                )}
              </div>
            ))}
            <Button variant="secondary" size="sm" onClick={addRole}><Plus size={12} />{T.addRole}</Button>
            {first?.info && (
              <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                <div>
                  <label className="block text-sm font-medium text-gray-700 dark:text-gray-300 mb-1.5">{T.server}</label>
                  <select className={selectCls} value={guildID} onChange={(e) => setGuildID(e.target.value)} data-testid="guild">
                    {guilds.map((g) => <option key={g.id} value={g.id}>{g.name}</option>)}
                  </select>
                  {guilds.length === 0 && <p className="text-xs text-amber-600 mt-1">{T.notInGuild} <a className="text-accent underline" href={first.info.invite_url} target="_blank" rel="noreferrer">{T.invite}</a></p>}
                </div>
                <div>
                  <label className="block text-sm font-medium text-gray-700 dark:text-gray-300 mb-1.5">{T.channel}</label>
                  <select className={selectCls} value={channelID} onChange={(e) => setChannelID(e.target.value)} data-testid="channel">
                    {channels.map((c) => <option key={c.id} value={c.id}>#{c.name}</option>)}
                  </select>
                </div>
              </div>
            )}
          </div>
        )}

        {/* 1 feishu */}
        {/* 1 QQ (NapCat / OneBot) */}
        {step === 1 && platform === 'qq' && (
          <div className="space-y-3" data-testid="qq-step">
            {/* #1539: this route logs a normal QQ account in through NapCat; the button that sat here, labelled
                「QQ 官方机器人」, read as the page title. The official bot (AppID from q.qq.com) is the switch at the bottom. */}
            <h3 className="font-semibold" data-testid="qq-title">{T.qqTitle}</h3>
            <p className="text-xs text-gray-500">{T.qqNote}</p>
            <Input label={T.qqWSURL} placeholder={T.qqAddressHint} value={qq.ws_url} data-testid="qq-ws-url" onChange={(e) => {
              setQQ({ ...qq, ws_url: e.target.value });
              patchRole(roles[0].key, { reuse_project: undefined, existingWorkDir: undefined, existingPersona: undefined, editPersona: false });
            }} />
            <Input type="password" label={T.qqToken} placeholder={T.qqTokenHint} disabled={qq.clear_token} value={qq.token} data-testid="qq-token" onChange={(e) => setQQ({ ...qq, token: e.target.value.trim() })} />
            <label className="flex items-center gap-2 text-sm">
              <input type="checkbox" data-testid="qq-clear-token" checked={qq.clear_token}
                onChange={(e) => setQQ({ ...qq, clear_token: e.target.checked, token: '' })} />{T.qqClearToken}
            </label>
            <Input label={T.qqAllowFrom} value={qq.allow_from} data-testid="qq-allow-from" onChange={(e) => setQQ({ ...qq, allow_from: e.target.value })} />
            {/* the two keys the panel (PATCH /projects/{name}/qq/settings) used to be the only
                way in; both optional, so an empty field keeps what is already saved (#710 件 5) */}
            <Input label={`${T.qqHTTPURL} (${T.qqOptional})`} value={qq.http_url} data-testid="qq-http-url" onChange={(e) => setQQ({ ...qq, http_url: e.target.value })} />
            <label className="flex items-center gap-2 text-sm">
              <input type="checkbox" checked={qq.share_session_in_channel} data-testid="qq-share-session"
                onChange={(e) => setQQ({ ...qq, share_session_in_channel: e.target.checked })} />{T.qqShareSession}
            </label>
            <div className="text-sm space-y-1">
              <Button size="sm" variant="secondary" disabled={qqTest.running || !qq.ws_url.trim() || !qq.allow_from.trim()} data-testid="qq-test-btn"
                onClick={async () => {
                  const key = qqKey;
                  setQQTest({ running: true, key });
                  try {
                    const r = await applyWizard({ ...buildRequest(false, true), dry_run: true });
                    if (latestQQKey.current !== key) {
                      setQQTest({ running: false });
                      return;
                    }
                    const reused = r.roles.find((role) => role.reused);
                    if (r.qq?.code === 'ok' && reused) {
                      pickExisting(roles[0], { project: reused.project, username: reused.name, agent_type: reused.agent_type, work_dir: reused.work_dir });
                    }
                    // only the QQ connection is judged here; the rest of the request (CLI, persona …) is checked on save
                    // a plan error after a good connection (no CLI yet, name taken …) is shown, not hidden; later steps can fix it
                    // the API's error already ends with "; " + fix for a bad connection; take the message alone and
                    // let the fix render once below (other failures have no qq block, so error is the only text)
                    setQQTest({ running: false, key, ok: r.qq?.code === 'ok', message: r.qq?.code === 'ok' ? r.qq.message : (r.qq?.message || r.error),
                      fix: r.qq?.fix, nickname: r.qq?.nickname, note: r.qq?.code === 'ok' ? r.error : undefined });
                  } catch (e: any) {
                    setQQTest({ running: false, key, ok: false, message: e?.message || String(e) });
                  }
                }}>
                {qqTest.running ? <Loader2 size={12} className="animate-spin" /> : null}{qqTest.running ? T.cwTesting : T.cwTest}
              </Button>
              {!qqTest.running && qqTest.key === qqKey && qqTest.message && (qqTest.ok
                ? <div><p className="text-emerald-600 flex items-center gap-1" data-testid="qq-test-ok"><CheckCircle2 size={13} />{qqTest.message}</p>
                  {qqTest.note && <p className="text-xs text-amber-600" data-testid="qq-test-note">{qqTest.note}</p>}</div>
                : <div data-testid="qq-test-fail"><p className="text-red-500 flex items-center gap-1"><XCircle size={13} />{qqTest.message}</p>
                  {qqTest.fix && <p className="text-xs text-gray-600 dark:text-gray-400">{qqTest.fix}</p>}</div>)}
            </div>
            <a className="text-xs text-accent inline-flex items-center gap-0.5" href="https://napneko.github.io/" target="_blank" rel="noreferrer">{T.qqHow}<ExternalLink size={11} /></a>
            <p className="text-xs text-gray-500 pt-2 border-t border-gray-100 dark:border-gray-800">{T.qqOfficialNote}{' '}
              <button type="button" className="text-accent-text underline" data-testid="qq-official" onClick={() => setOfficialQQ(true)}>{T.qqOfficialSwitch}</button></p>
          </div>
        )}

        {step === 1 && platform === 'feishu' && (
          !feishu ? (
            <PlatformSetupQR platformType="feishu" projectName="feishu-bot" onComplete={() => {}} onCancel={() => go(-1)}
              onCredentials={(c) => setFeishu(c)} />
          ) : (
            <div className="space-y-3">
              <p className="text-sm text-emerald-600 flex items-center gap-1"><CheckCircle2 size={14} />{T.feishuScanned}</p>
              <div>
                <label className="block text-sm font-medium text-gray-700 dark:text-gray-300 mb-1.5">{T.chatQ}</label>
                {chats && chats.length > 0 ? (
                  <select className={selectCls} value={chatID} onChange={(e) => setChatID(e.target.value)}>
                    {chats.map((c) => <option key={c.chat_id} value={c.chat_id}>{c.name || c.chat_id}</option>)}
                  </select>
                ) : <p className="text-xs text-gray-500">{T.chatEmpty}</p>}
                <Button size="sm" variant="ghost" onClick={loadChats}><RefreshCw size={12} />{T.refresh}</Button>
              </div>
            </div>
          )
        )}

        {/* 1 自建平台 (cloud_web) */}
        {step === 1 && platform === 'cloud_web' && (
          <div className="space-y-4">
            {!cwRemote && (
              <div className="p-3 rounded-xl border border-gray-200 dark:border-gray-700 space-y-2" data-testid="cw-local">
                <p className="text-sm font-medium text-gray-800 dark:text-gray-200">{T.cwLocalTitle}</p>
                {(hubBusy === 'detect' || (!hub && !hubErr)) && <p className="text-xs text-gray-500 flex items-center gap-1"><Loader2 size={12} className="animate-spin" />{T.cwDetecting}</p>}
                {hub && hubBusy !== 'detect' && (
                  <>
                    {hub.running && <p className="text-sm text-emerald-600 flex items-center gap-1" data-testid="cw-local-running"><CheckCircle2 size={14} />{T.cwRunning}{hub.url}</p>}
                    <p className="text-xs text-gray-600 dark:text-gray-400" data-testid="cw-local-hint">{hub.hint}</p>
                    {hub.running && !hub.token_known && (
                      <Input type="password" label={T.cwToken} value={cw.token} data-testid="cw-local-token" onChange={(e) => setCw({ ...cw, token: e.target.value.trim() })} />
                    )}
                    <div className="flex flex-wrap gap-2">
                      {!hub.running && (
                        <Button onClick={startHub} disabled={!hub.can_start || hubBusy === 'start'} data-testid="cw-start">
                          {hubBusy === 'start' ? <Loader2 size={14} className="animate-spin" /> : null}{hubBusy === 'start' ? T.cwStarting : T.cwStart}
                        </Button>
                      )}
                      <Button size="sm" variant="ghost" onClick={detectHub} disabled={!!hubBusy} data-testid="cw-redetect"><RefreshCw size={12} />{T.cwRedetect}</Button>
                      {hub.missing === 'uv' && <a className="text-xs text-accent inline-flex items-center gap-0.5 self-center" href="https://docs.astral.sh/uv/getting-started/installation/" target="_blank" rel="noreferrer">{T.cwUvHow}<ExternalLink size={11} /></a>}
                    </div>
                  </>
                )}
                {hubErr && <p className="text-xs text-red-500 whitespace-pre-wrap flex items-start gap-1" data-testid="cw-local-error"><XCircle size={12} className="mt-0.5" />{hubErr}</p>}
              </div>
            )}
            {cwRemote && (
              <div className="p-3 rounded-xl border border-gray-200 dark:border-gray-700 space-y-2" data-testid="cw-remote">
                <Input label={T.cwURL} placeholder="https://hub.example.com" value={cw.url} data-testid="cw-url" onChange={(e) => setCw({ ...cw, url: e.target.value.trim() })} />
                <Input type="password" label={T.cwToken} value={cw.token} data-testid="cw-token" onChange={(e) => setCw({ ...cw, token: e.target.value.trim() })} />
              </div>
            )}
            {!cwLocalKnown && cwURL && cw.token && (
              <div className="text-sm space-y-1" data-testid="cw-test">
                <Button size="sm" variant="secondary" disabled={cwTest.running} onClick={() => runCwTest(cwURL, cw.token)} data-testid="cw-test-btn">
                  {cwTest.running ? <Loader2 size={12} className="animate-spin" /> : null}{cwTest.running ? T.cwTesting : T.cwTest}
                </Button>
                {!cwTest.running && cwTest.key === cwKey && cwTest.result && (cwTest.result.ok
                  ? <p className="text-emerald-600 flex items-center gap-1"><CheckCircle2 size={13} />{cwTest.result.message}</p>
                  : <div><p className="text-red-500 flex items-center gap-1"><XCircle size={13} />{cwTest.result.message}</p>
                    {cwTest.result.fix && <p className="text-xs text-gray-600 dark:text-gray-400">{cwTest.result.fix}</p>}</div>)}
              </div>
            )}
            <Button size="sm" variant="ghost" data-testid="cw-toggle-remote" onClick={() => { setCwRemote(!cwRemote); setCw({ url: '', token: '' }); }}>
              {cwRemote ? T.cwUseLocal : T.cwRemote}
            </Button>

            <p className="text-xs text-gray-500">{T.cwRolesNote}</p>
            {roles.map((r, idx) => (
              <div key={r.key} className="p-3 rounded-xl border border-gray-200 dark:border-gray-700 space-y-2" data-testid={`cw-role-${idx}`}>
                <div className="flex items-center justify-between">
                  <span className="text-sm font-medium text-gray-800 dark:text-gray-200"><Bot size={14} className="inline mr-1" />{T.roleLabel} {idx + 1}</span>
                  {roles.length > 1 && <Button size="sm" variant="ghost" onClick={() => setRoles((rs) => rs.filter((x) => x.key !== r.key))}><Trash2 size={12} />{T.remove}</Button>}
                </div>
                {existing.length > 0 && (
                  <div className="space-y-1.5">
                    <p className="text-xs text-gray-500">{T.cwExisting}</p>
                    <div className="flex flex-wrap gap-2">
                      {existing.map((b) => {
                        const taken = roles.some((o) => o.key !== r.key && o.reuse_project === b.project);
                        const sel = r.reuse_project === b.project;
                        return (
                          <Button key={b.project} size="sm" variant={sel ? 'primary' : 'secondary'} disabled={taken}
                            onClick={() => (sel ? patchRole(r.key, { reuse_project: undefined, name: '', existingPersona: undefined, existingWorkDir: undefined }) : pickExisting(r, b))}>
                            {sel ? <Check size={12} /> : null}{b.username || shownProject(b.project)}<span className="opacity-60">({shownProject(b.project)})</span>
                          </Button>
                        );
                      })}
                    </div>
                  </div>
                )}
                <Input label={T.cwRoleName} value={r.name || ''} data-testid={`cw-name-${idx}`} onChange={(e) => patchRole(r.key, { name: e.target.value, nameCustomized: true })} />
              </div>
            ))}
            {cwNameTwice && <p className="text-xs text-red-500">{T.cwNameTwice}</p>}
            <Button variant="secondary" size="sm" data-testid="cw-add-role" onClick={addRole}><Plus size={12} />{T.cwAddRole}</Button>
          </div>
        )}

        {/* 2 CLI per role */}
        {step === 2 && (
          <div className="space-y-4">
            <p className="text-sm text-gray-700 dark:text-gray-300">{T.cliQ}</p>
            {clis && clis.filter((c) => c.supported).length === 0 && <p className="text-sm text-red-500">{T.noCLI}</p>}
            {clis && !clis.some((c) => c.agent_type === 'dsh') && <p className="text-xs text-gray-500" data-testid="dsh-install">{T.dshInstall}</p>}
            {roles.map((r, idx) => {
              const cell = matrix.find((m) => m.vendor === r.provider.vendor && m.agent_type === r.agent_type);
              const vendor = vendors.find((v) => v.id === r.provider.vendor);
              const attachable = ['claudecode', 'codex', 'gemini', 'opencode', 'dsh'].includes(r.agent_type);
              // DSH takes a vendor only at its native Anthropic endpoint: vendors without a matrix cell for it are greyed out
              const isDSH = r.agent_type === 'dsh';
              // custom = a relay: its base_url is taken as its Anthropic endpoint
              const served = (id: string) => !isDSH || id === 'custom' || matrix.some((m) => m.vendor === id && m.agent_type === 'dsh');
              const via = isDSH ? (r.provider.vendor === 'custom' ? 'native' : cell?.mode)
                : r.provider.base_url && vendor && r.provider.base_url !== vendor.openai_base && r.agent_type !== 'opencode' ? 'convert' : cell?.mode;
              const dshCustom = isDSH && r.provider.vendor === 'custom';
              return (
                <div key={r.key} className="p-3 rounded-xl border border-gray-200 dark:border-gray-700 space-y-3" data-testid={`cli-role-${idx}`}>
                  <p className="text-sm font-medium" data-testid={`role-label-${idx}`}>{roleLabel(nameOf(r), r.agent_type)}</p>
                  {platform === 'qq' && r.reuse_project && <p className="text-xs text-gray-500" data-testid={`existing-cli-${idx}`}>{T.existingCLI} {backendLabel(r.agent_type)}</p>}
                  <Input label={zh ? '名字' : 'Name'} data-testid={`role-name-${idx}`} value={r.name || ''} onChange={e => patchRole(r.key, { name: e.target.value, nameCustomized: true })} />
                  <div className="grid grid-cols-1 sm:grid-cols-2 gap-2">
                    {(clis || []).map((c) => (
                      <button key={c.label} disabled={!c.supported} onClick={() => patchRole(r.key, { agent_type: c.agent_type, agentTouched: true })}
                        data-testid={`cli-${idx}-${c.agent_type || c.label}`}
                        className={`text-left p-2.5 rounded-lg border text-sm text-gray-900 dark:text-gray-100 ${!c.supported ? 'opacity-50 cursor-not-allowed border-dashed border-gray-300' : r.agent_type === c.agent_type ? 'border-accent bg-accent/5' : 'border-gray-200 dark:border-gray-700 hover:border-accent/50'}`}>
                        <div className="flex items-center justify-between gap-2"><span className="font-medium">{cliDisplay(supported, c.agent_type, c.label)}</span>{c.supported ? loginBadge(c) : <Badge>{T.unsupported}</Badge>}</div>
                        <div className="text-[11px] text-gray-400 truncate">{c.version || c.path}</div>
                        {c.note && <div className="text-[11px] text-amber-600">{c.note}</div>}
                      </button>
                    ))}
                    {!r.reuse_project && acpPresets.map((p) => {
                      const on = r.agent_type === 'acp' && r.acp_preset === p.id;
                      return (
                        <button key={p.id} onClick={() => patchRole(r.key, { agent_type: 'acp', acp_preset: p.id, agent_cmd: p.cmd, agentTouched: true, useProvider: false })}
                          data-testid={`cli-${idx}-acp-${p.id}`}
                          className={`text-left p-2.5 rounded-lg border text-sm text-gray-900 dark:text-gray-100 ${on ? 'border-accent bg-accent/5' : 'border-gray-200 dark:border-gray-700 hover:border-accent/50'}`}>
                          <div className="flex items-center justify-between gap-2"><span className="font-medium">{p.label}</span>
                            {!p.found ? <Badge variant="warning">{zh ? '没找到' : 'Not found'}</Badge>
                              : p.running === false ? <Badge variant="warning">{zh ? '未启动' : 'Not running'}</Badge>
                              : <Badge variant="success">{p.running ? (zh ? '已启动' : 'Running') : (zh ? '已找到' : 'Found')}</Badge>}</div>
                          {p.found && <div className="text-[11px] text-gray-400 truncate">{p.version || p.path}</div>}
                          {!p.running && <div className="text-[11px] text-gray-400 truncate">{zh ? p.note_zh : p.note_en}</div>}
                        </button>
                      );
                    })}
                    {!r.reuse_project && (
                      <button onClick={() => patchRole(r.key, { agent_type: 'acp', acp_preset: '', agent_cmd: '', agentTouched: true, useProvider: false })}
                        data-testid={`cli-${idx}-acp`}
                        className={`text-left p-2.5 rounded-lg border text-sm text-gray-900 dark:text-gray-100 ${r.agent_type === 'acp' && !r.acp_preset ? 'border-accent bg-accent/5' : 'border-gray-200 dark:border-gray-700 hover:border-accent/50'}`}>
                        <div className="font-medium">{zh ? '自定义 Agent（ACP）' : 'Custom agent (ACP)'}</div>
                        <div className="text-[11px] text-gray-400">{zh ? '任何讲 ACP 协议的命令行 Agent，填启动命令就能接' : 'Any command-line agent that speaks ACP: give its launch command'}</div>
                      </button>
                    )}
                  </div>
                  {r.agent_type === 'acp' && !r.reuse_project && (
                    <div className="space-y-2" data-testid={`acp-form-${idx}`}>
                      {(() => {
                        const p = acpPresets.find((x) => x.id === r.acp_preset);
                        if (!p || p.found) return null;
                        return (
                          <p className="text-xs text-amber-600" data-testid={`acp-missing-${idx}`}>
                            {zh ? `这台机器上没找到 ${p.label}。` : `${p.label} was not found on this machine. `}
                            {p.install_url && <>{zh ? '装法见 ' : 'Install steps: '}<a className="underline" href={p.install_url} target="_blank" rel="noreferrer">{p.install_url}</a>{zh ? '。' : '. '}</>}
                            {zh ? `装好后回到这页，这张卡变成「已找到」再点它；也可以直接在下面填 ${p.bin} 的完整路径。` : `After installing, come back to this page and pick the card again once it says Found, or type the full path of ${p.bin} below.`}
                          </p>
                        );
                      })()}
                      <Input label={zh ? '启动命令（含参数）' : 'Launch command (with arguments)'} data-testid={`acp-cmd-${idx}`} value={r.agent_cmd || ''}
                        placeholder={zh ? '例如 jiuwenswarm-acp，或 /完整路径/agent acp' : 'e.g. jiuwenswarm-acp, or /full/path/agent acp'}
                        onChange={(e) => patchRole(r.key, { agent_cmd: e.target.value })} />
                      <div className="grid grid-cols-1 sm:grid-cols-2 gap-2">
                        <div>
                          <label className="block text-sm font-medium text-gray-700 dark:text-gray-300 mb-1">{zh ? '环境变量（可选，每行 KEY=VALUE）' : 'Environment (optional, one KEY=VALUE per line)'}</label>
                          <textarea className={selectCls} rows={2} data-testid={`acp-env-${idx}`} value={r.agent_env || ''}
                            onChange={(e) => patchRole(r.key, { agent_env: e.target.value })} />
                        </div>
                        <Input label={zh ? '工作目录（可选）' : 'Working directory (optional)'} data-testid={`acp-workdir-${idx}`} value={r.work_dir || ''}
                          placeholder={`${state?.data_dir || '~/.bothouse'}/roles/${projectOf(r)}`}
                          onChange={(e) => patchRole(r.key, { work_dir: e.target.value })} />
                      </div>
                    </div>
                  )}
                  {attachable && (
                    <label className="flex items-center gap-2 text-sm"><input type="checkbox" checked={r.useProvider} data-testid={`use-provider-${idx}`}
                      onChange={(e) => patchRole(r.key, { useProvider: e.target.checked })} />{T.thirdParty}</label>
                  )}
                  {!r.reuse_project && !isDSH && (() => {
                    const selCli = clis?.find((c) => c.agent_type === r.agent_type);
                    if (!selCli || selCli.login !== 'not_logged_in') return null;
                    const cmd = supported.find((s) => s.agent_type === r.agent_type)?.login;
                    return (
                      <div className="flex flex-wrap items-center gap-2 text-xs text-amber-600" data-testid={`role-cli-login-${idx}`}>
                        <span>{T.notLoggedIn}</span>
                        <CLILoginAction agentType={r.agent_type} loginCmd={cmd} T={T} onDone={recheckCLIs} />
                      </div>
                    );
                  })()}
                  {isDSH && !r.useProvider && <p className={`text-xs ${dshNoLogin && !r.reuse_project ? 'text-red-500' : 'text-gray-500'}`} data-testid={`dsh-own-${idx}`}>{dshNoLogin && !r.reuse_project ? T.dshNoKey : T.dshOwn}</p>}
                  {attachable && r.useProvider && (
                    <div className="space-y-2 pl-5">
                      <select className={selectCls} value={r.provider.vendor} data-testid={`vendor-${idx}`}
                        onChange={(e) => { const v = vendors.find((x) => x.id === e.target.value); patchRole(r.key, { provider: { ...r.provider, vendor: e.target.value, base_url: v?.id === 'custom' ? '' : v?.openai_base || '', model: v?.model || '' } }); }}>
                        {vendors.map((v) => <option key={v.id} value={v.id} disabled={!served(v.id)}>{v.label}</option>)}
                      </select>
                      {isDSH && <p className={`text-xs ${served(r.provider.vendor) ? 'text-gray-500' : 'text-red-500'}`} data-testid={`dsh-vendors-${idx}`}>{T.dshVendors}</p>}
                      <div className={`grid grid-cols-1 gap-2 ${isDSH && !dshCustom ? 'sm:grid-cols-2' : 'sm:grid-cols-3'}`}>
                        {(!isDSH || dshCustom) && <Input placeholder={dshCustom ? 'https://<relay>' : vendor?.openai_base || 'https://…/v1'} label={T.baseURL} value={r.provider.base_url}
                          data-testid={`provider-base-${idx}`}
                          onChange={(e) => patchRole(r.key, { provider: { ...r.provider, base_url: e.target.value.trim() } })} />}
                        <Input type="password" label={T.apiKey} value={r.provider.api_key} data-testid={`provider-key-${idx}`}
                          onChange={(e) => patchRole(r.key, { provider: { ...r.provider, api_key: e.target.value.trim() } })} />
                        {/* #2115: like CC Switch — 获取模型列表, pick one, or type it */}
                        <ModelInput label={T.model} placeholder={vendor?.model || ''} value={r.provider.model} testid={`provider-model-${idx}`}
                          vendor={r.provider.vendor} baseUrl={r.provider.base_url} apiKey={r.provider.api_key}
                          onChange={(v) => patchRole(r.key, { provider: { ...r.provider, model: v.trim() } })} />
                        {/* #1498: DSH sends its own 256000 when the overlay has no maxTokens, and relays answer 503 */}
                        {isDSH && <Input inputMode="numeric" label={T.maxTokens} placeholder="128000" value={r.provider.max_tokens}
                          data-testid={`provider-max-tokens-${idx}`}
                          onChange={(e) => patchRole(r.key, { provider: { ...r.provider, max_tokens: e.target.value.replace(/[^0-9]/g, '') } })} />}
                      </div>
                      {isDSH && <p className="text-xs text-gray-500" data-testid={`provider-max-tokens-hint-${idx}`}>{T.maxTokensHint}</p>}
                      {/* DSH's thinking is a two-value setting (dsh-llm-deepseek config: enabled | disabled): say so before the first 400 */}
                      {isDSH && <p className="text-xs text-gray-500" data-testid={`dsh-no-adaptive-${idx}`}>{T.dshNoAdaptive}</p>}
                      {via && <p className="text-xs text-gray-500"><Badge variant={via === 'native' ? 'success' : 'info'}>{via === 'native' ? T.native : T.convert}</Badge> {via === 'native' ? T.viaNative : T.viaConvert}</p>}
                      {vendor?.signup_url && <a className="text-xs text-accent inline-flex items-center gap-0.5" href={vendor.signup_url} target="_blank" rel="noreferrer">{vendor.signup_url}<ExternalLink size={10} /></a>}
                    </div>
                  )}
                  <Button size="sm" variant="ghost" onClick={() => copy(`p${r.key}`, cliPrompt(r))} data-testid={`copy-prompt-${idx}`}>
                    <Copy size={12} />{copied === `p${r.key}` ? T.copied : T.copyPrompt}
                  </Button>
                </div>
              );
            })}
          </div>
        )}

        {/* 3 persona */}
        {step === 3 && (
          <div className="space-y-4">
            <p className="text-sm text-gray-700 dark:text-gray-300">{zh ? '可以直接开始工作，无需选择人设。' : 'Ready to work. A persona is optional.'}</p>
            <p className="text-xs text-gray-500" data-testid="persona-about">{T.personaAbout}</p>
            {roles.map((r, idx) => (
              <div key={r.key} className="space-y-2 p-3 rounded-xl border border-gray-200 dark:border-gray-700" data-testid={`persona-role-${idx}`}>
                {roles.length > 1 && <p className="text-sm font-medium">{nameOf(r)}</p>}
                {r.reuse_project && (
                  <label className="flex items-center gap-2 text-sm" data-testid={`edit-persona-${idx}`}>
                    <input type="checkbox" checked={!!r.editPersona} disabled={!r.existingWorkDir}
                      onChange={(e) => patchRole(r.key, { editPersona: e.target.checked, persona: e.target.checked ? (r.existingPersona?.content || '') : '' })} />
                    {r.existingWorkDir ? T.editExistingPersona : T.noWorkDir}
                  </label>
                )}
                {r.reuse_project && !r.editPersona && platform === 'cloud_web' && roles.length > 1 && (
                  <p className="text-xs text-gray-500" data-testid={`cw-team-line-note-${idx}`}>{T.cwTeamLineNote}</p>
                )}
                {(!r.reuse_project || r.editPersona) ? (
                  <>
                    <details data-testid={`optional-persona-${idx}`}><summary className="cursor-pointer text-sm">{zh ? '可选：自定义名字、性格与说话风格、职责' : 'Optional: name, personality, speaking style and responsibilities'}</summary>
                    <Input label={zh ? '名字' : 'Name'} data-testid={`persona-name-${idx}`} value={r.name || ''} onChange={e => patchRole(r.key, { name: e.target.value, nameCustomized: true })} />
                    <label className="flex items-center gap-2 text-sm"><input type="checkbox" checked={r.keepPersonaName !== false} data-testid={`keep-name-${idx}`} onChange={e => patchRole(r.key, { keepPersonaName: e.target.checked })} />{zh ? '保留我的名字' : 'Keep my name'}</label>
                    {lib ? (
                      <PersonaLibrary lib={lib} lang={lang} T={LT} reload={reloadLib} selected={r.personaSlug}
                        onPick={(p: LibraryPersona | null) => patchRole(r.key, p
                          ? { persona: r.keepPersonaName !== false ? personaWithName(p.text, p.name, nameOf(r)) : p.text, personaSlug: p.slug, avatar: p.avatar || '', ...(r.keepPersonaName === false ? { name: p.name, nameCustomized: true } : {}) }
                          : { persona: '', personaSlug: '', avatar: '' })} />
                    ) : (
                      <p className="text-xs text-gray-500">{libError ? fmt(LT.loadFailed, { error: libError }) : LT.loading}</p>
                    )}
                    <Textarea rows={8} value={r.persona} onChange={(e) => patchRole(r.key, { persona: e.target.value })} data-testid={`persona-${idx}`} />
                    </details>
                    <div className="flex items-center gap-2">
                      <label className="text-sm text-gray-700 dark:text-gray-300 whitespace-nowrap">{T.replyLang}</label>
                      <select className={selectCls + ' max-w-[12rem]'} value={r.reply_language} onChange={(e) => patchRole(r.key, { reply_language: e.target.value, replyTouched: true })} data-testid={`reply-lang-${idx}`}>
                        {replyLangOptions(r.reply_language).map((c) => <option key={c} value={c}>{langLabel(c)}</option>)}
                      </select>
                    </div>
                  </>
                ) : (
                  <pre className="text-xs whitespace-pre-wrap max-h-48 overflow-auto p-2 rounded bg-gray-50 dark:bg-black/40 text-gray-600 dark:text-gray-400" data-testid={`existing-persona-${idx}`}>
                    {r.existingPersona?.exists ? r.existingPersona.content : T.noPersonaFile}
                  </pre>
                )}
                {(r.reuse_project ? r.existingWorkDir : true) && (
                  <p className="text-[11px] text-gray-400">{T.personaWhere} <code data-testid={`persona-path-${idx}`}>{
                    r.reuse_project
                      ? (r.existingPersona?.path || `${r.existingWorkDir}/${MEMORY_FILE[r.agent_type] || 'AGENTS.md'}`)
                      : `${state?.data_dir || '~/.bothouse'}/roles/${projectOf(r)}/${MEMORY_FILE[r.agent_type] || 'AGENTS.md'}`
                  }</code></p>
                )}
              </div>
            ))}
          </div>
        )}

        {/* 4 routing and primary role */}
        {step === 4 && (
          <div className="space-y-3">
            <label className="block text-sm font-medium text-gray-900 dark:text-white">
              {T.participation}
              <select className="mt-2 block w-full rounded border p-2 bg-white dark:bg-gray-900" data-testid="gate-mode" value={gateMode} onChange={(e) => setGateMode(e.target.value as typeof gateMode)}>
                <option value="addressed">{T.addressedMode}</option>
                <option value="smart">{T.gateEnabled}</option>
                <option value="off">{T.legacyMode}</option>
              </select>
            </label>
            <p className="text-xs text-gray-600 dark:text-gray-400">{gateMode === 'addressed' ? T.addressedHint : gateMode === 'smart' ? T.gateOnHint : T.gateOffHint}</p>
            <p className="text-sm text-gray-700 dark:text-gray-300">{gateMode === 'addressed' ? T.addressedLeadQ : T.fallbackQ}</p>
            <div className="space-y-1.5">
              {roles.map((r) => (
                <label key={r.key} className="flex items-center gap-2 text-sm" data-testid={`fallback-${projectOf(r)}`}>
                  <input type="radio" name="fallback" checked={fallback === projectOf(r)} onChange={() => setFallback(projectOf(r))} />
                  {nameOf(r)} <span className="text-gray-400">({projectOf(r)} · {r.agent_type})</span>
                </label>
              ))}
            </div>
          </div>
        )}

        {/* 5 jev */}
        {step === 5 && (
          <div className="space-y-3">
            <p className="text-sm font-medium text-gray-900 dark:text-white">{T.jevTitle}</p>
            <p className="text-xs text-gray-600 dark:text-gray-400">{T.jevQ}</p>
            <JevPreset lang={lang} active={jev.base_url === JEV_PRESET.base_url && jev.model === JEV_PRESET.model} onFill={() => setJev({ base_url: JEV_PRESET.base_url, api_key: '', model: JEV_PRESET.model })} />
            {gateMode === 'smart' && roles.length > 1 && platform !== 'feishu' && !jevUnchanged && jevTest.usable !== true && (
              <p className="text-xs text-amber-600" data-testid="jev-recommend">{T.jevRecommend.replace('{name}', fallbackName)}</p>
            )}
            <div className="grid grid-cols-1 sm:grid-cols-3 gap-2">
              <Input label="Base URL" placeholder={JEV_PRESET.base_url} value={jev.base_url} data-testid="jev-url" onChange={(e) => setJev({ ...jev, base_url: e.target.value.trim() })} />
              <Input label="Key" type="password" value={jev.api_key} data-testid="jev-key" onChange={(e) => setJev({ ...jev, api_key: e.target.value.trim() })} />
              <Input label={T.model} placeholder={JEV_PRESET.model} value={jev.model} data-testid="jev-model" onChange={(e) => setJev({ ...jev, model: e.target.value.trim() })} />
            </div>
            <div className="text-sm" data-testid="jev-status">
              {jevUnchanged && <p className="text-emerald-600 flex items-center gap-1"><CheckCircle2 size={13} />{T.jevInUse}{existingJev?.model} @ {existingJev?.url}</p>}
              {jevTest.running && <p className="text-gray-500 flex items-center gap-1"><Loader2 size={13} className="animate-spin" />{T.jevTesting}</p>}
              {!jevTest.running && jevTest.usable === true && <p className="text-emerald-600 flex items-center gap-1"><CheckCircle2 size={13} />{T.jevOK}</p>}
              {!jevTest.running && jevTest.usable === false && (
                <div className="space-y-2">
                  <p className="text-red-500 flex items-center gap-1"><XCircle size={13} />{jevTest.reason}</p>
                  <div className="flex gap-2">
                    <Button size="sm" variant="secondary" data-testid="jev-retry" onClick={() => setJev({ base_url: '', api_key: '', model: '' })}>{T.jevRetry}</Button>
                    <Button size="sm" variant="secondary" data-testid="jev-skip" onClick={() => jevNext('skip')}>{existingJev ? T.jevKeepOld : T.jevSkip}</Button>
                  </div>
                </div>
              )}
              {jevSave.error && <p className="text-red-500">{jevSave.error}</p>}
            </div>
            <p className="text-xs text-gray-500" data-testid="jev-hint">
              {(jevTest.hint && !jevTest.running) ? jevTest.hint : state?.jev_hint}
            </p>
          </div>
        )}

        {/* 6 review / done */}
        {step === 6 && (
          <div className="space-y-3" data-testid="result">
            {!result && (
              <>
                <p className="text-sm text-gray-700 dark:text-gray-300">{T.reviewNote}</p>
                <ul className="text-sm space-y-1">
                  {roles.map((r) => (
                    <li key={r.key}>• {nameOf(r)} → {r.agent_type}{r.useProvider ? ` + ${r.provider.vendor}` : ''}{keptLang(r)
                      ? <span data-testid="review-reply-lang-kept"> · {T.replyLang}: {keptLangLabel(T, r.existingPersona)}{T.replyLangKept}</span>
                      : <span data-testid="review-reply-lang"> · {T.replyLang}: {langLabel(r.reply_language)}</span>}{!addMode && fallback === projectOf(r) && platform !== 'feishu' && roles.length > 1 ? <Badge variant="info">{T.fallbackTag}</Badge> : null}</li>
                  ))}
                  {platform === 'discord' && <li>• {guilds.find((g) => g.id === guildID)?.name} / #{channels.find((c) => c.id === channelID)?.name}</li>}
                  {platform === 'qq' && <li data-testid="review-qq">• QQ: {qqTest.message} · {T.qqAllowFrom}: {qq.allow_from}</li>}
                  {platform === 'cloud_web' && <li data-testid="review-cloud-web">• {T.cwReview}{cwURL}{cwLocalKnown ? T.cwLocalTag : ''}</li>}
                  {(jevSave.saved || jevUnchanged) && <li>• {T.steps[5]}: {jev.model} @ {jev.base_url} ✓ {T.jevStored}</li>}
                </ul>
                {wikiInfo && (
                  <div className="space-y-2" data-testid="wiki-models">
                    <p className="text-sm font-medium text-gray-900 dark:text-white">{T.wikiTitle}</p>
                    <p className="text-xs text-gray-500">{T.wikiNote}</p>
                    {([['daily', T.wikiDaily, T.wikiDailyHelp], ['night', T.wikiNight, T.wikiNightHelp], ['split', T.wikiSplit, T.wikiSplitHelp]] as const).map(([k, label, help]) => (
                      <div key={k} className="grid grid-cols-1 sm:grid-cols-3 gap-2 items-center">
                        <span className="text-sm text-gray-700 dark:text-gray-300">{label}</span>
                        <select className={selectCls} data-testid={`wiki-${k}`} value={wikiPick[k] || wikiInfo.current[k] || ''}
                          onChange={(e) => setWikiPick({ ...wikiPick, [k]: e.target.value })}>
                          {wikiOptions(k).map((e) => <option key={e.id} value={e.id}>{e.label}{e.id === wikiInfo.defaults[k] ? ` (${T.wikiDefault})` : ''}</option>)}
                        </select>
                        <span className="text-xs text-gray-500">{help}</span>
                      </div>
                    ))}
                  </div>
                )}
                <div className="space-y-2" data-testid="global-hooks">
                  <p className="text-sm font-medium text-gray-900 dark:text-white">{T.globalTitle}</p>
                  <p className="text-xs text-gray-500">{T.globalNote}</p>
                  <label className="flex items-center gap-2 text-sm"><input type="checkbox" checked={globalMemory} data-testid="global-memory"
                    onChange={(e) => setGlobalPick({ ...globalPick, memory: e.target.checked })} />{T.globalMemory}</label>
                  <label className="flex items-center gap-2 text-sm"><input type="checkbox" checked={globalGuards} data-testid="global-guards"
                    onChange={(e) => setGlobalPick({ ...globalPick, guards: e.target.checked })} />{T.globalGuards}</label>
                </div>
                {roles.length > 1 && (
                  <div className="space-y-1" data-testid="member-workspaces">
                    <label className="flex items-center gap-2 text-sm"><input type="checkbox" checked={memberWS} data-testid="member-workspaces-check"
                      onChange={(e) => setMemberWS(e.target.checked)} />{T.memberWS}</label>
                    <p className="text-xs text-gray-500">{T.memberWSNote}</p>
                  </div>
                )}
                {platform === 'discord' && (
                  <div className="space-y-1">
                    <Input label={T.allowFromLabel} value={allowFromValue} data-testid="allow-from" onChange={(e) => setAllowFrom(e.target.value)} />
                    <p className="text-xs text-gray-500">{T.allowFromNote}</p>
                    {!allowFromValue.trim() && <p className="text-xs text-red-500" data-testid="allow-from-missing">{T.allowFromMissing}</p>}
                    {allowFromValue.split(',').some((v) => v.trim() === '*') && <p className="text-xs text-amber-600" data-testid="allow-from-everyone">{T.allowFromEveryone}</p>}
                  </div>
                )}
              </>
            )}
            {result && (result.ok || result.saved) && (
              <div className="space-y-2">
                {result.ok
                  ? <p className="text-emerald-600 font-medium flex items-center gap-1"><CheckCircle2 size={16} />{T.done} {result.restart_required ? T.doneRestart : ''}</p>
                  : <p className="text-amber-600 font-medium" data-testid="needs-action">{T.savedNeedsAction}</p>}
                {(result.warnings || []).filter((w) => w.blocking).map((w, i) => (
                  <div key={`b${i}`} className="text-sm rounded-lg border border-amber-300 bg-amber-50 dark:bg-amber-500/10 p-2.5" data-testid={`warning-${w.code}`}>
                    <p className="font-medium text-amber-700 dark:text-amber-400">{w.message}</p>
                    <p className="text-xs text-gray-700 dark:text-gray-300">{w.fix}{w.url && <> <a className="text-accent underline" href={w.url} target="_blank" rel="noreferrer">{T.openLink}</a></>}</p>
                  </div>
                ))}
                {(result.warnings || []).some((w) => !w.blocking && w.code !== 'gate_not_running') && <p className="text-xs text-gray-500">{T.alsoKnow}</p>}
                {(result.warnings || []).filter((w) => !w.blocking && w.code !== 'gate_not_running').map((w, i) => (
                  <p key={`n${i}`} className="text-xs text-amber-600" data-testid={`warning-${w.code}`}>{w.message} {w.fix}</p>
                ))}
                {!result.ok && result.restart_required && <p className="text-xs text-gray-500">{T.doneRestart}</p>}
                {result.hot_load && (
                  <div className="text-sm space-y-0.5" data-testid="hot-load">
                    {result.hot_load.projects_added.map((p) => (
                      <p key={`ha${p}`} className="text-emerald-600 flex items-center gap-1" data-testid="hot-load-online"><CheckCircle2 size={14} />{result.roles.find((r) => r.project === p)?.name || p} {zh ? '已上线' : 'is online'}</p>
                    ))}
                    {Object.entries(result.hot_load.projects_failed || {}).map(([p, why]) => (
                      <p key={`hf${p}`} className="text-red-600" data-testid="hot-load-failed">{result.roles.find((r) => r.project === p)?.name || p} {zh ? '没上线：' : 'is not online: '}{why}{(result.hot_load?.projects_removed || []).includes(p) ? (zh ? '（已从配置里撤掉，改好后重新添加）' : ' (taken back out of the config; fix it and add it again)') : ''}</p>
                    ))}
                    {result.hot_load.hot_load_error && <p className="text-red-600" data-testid="hot-load-failed">{zh ? '没能启动新角色：' : 'New roles were not started: '}{result.hot_load.hot_load_error}</p>}
                    {result.hot_load.rollback_error && <p className="text-red-600" data-testid="hot-load-rollback">{zh ? '没上线的角色没能从配置里撤掉，重启前请先删掉它：' : 'Could not take the failed roles out of the config; remove them before restarting: '}{result.hot_load.rollback_error}</p>}
                    {result.hot_load.reload_error && <p className="text-amber-600" data-testid="hot-load-restart-why">{zh ? '已在跑的角色没能更新，需要重启：' : 'The running roles could not be updated, a restart is needed: '}{result.hot_load.reload_error}</p>}
                    {(result.hot_load.restart_keys || []).length > 0 && <p className="text-amber-600" data-testid="hot-load-restart-why">{zh ? '这些设置要重启才生效：' : 'These settings take effect after a restart: '}{(result.hot_load.restart_keys || []).join('; ')}</p>}
                  </div>
                )}
                {/* #1798: the per-step list (with paths) folds into one line; it opens by itself when a step failed */}
                {result.steps.length > 0 && (() => {
                  const bad = result.steps.filter((s) => !s.ok).length;
                  const n = String(result.steps.length);
                  return (
                    <details className="text-xs text-gray-600 dark:text-gray-400" open={bad > 0} data-testid="save-steps">
                      <summary className="cursor-pointer select-none">{bad > 0 ? T.stepsSomeFailed.replace('{n}', n).replace('{bad}', String(bad)) : T.stepsAllOk.replace('{n}', n)}</summary>
                      <ul className="space-y-0.5 mt-1">
                        {result.steps.map((s, i) => <li key={i}>{s.ok ? '✓' : '✗'} {stepLabel(T, s.step)}{s.detail ? ` — ${s.detail}` : ''}</li>)}
                      </ul>
                    </details>
                  );
                })()}
                {result.roles.filter((r) => r.reply_language || r.reply_language_from === 'existing').map((r) => (
                  <p key={`l${r.project}`} className="text-xs text-gray-600 dark:text-gray-400" data-testid="reply-lang-saved">{T.replyLangSaved}{r.name} → {r.reply_language ? langLabel(r.reply_language) : T.replyLangNone}{r.reply_language_from === 'existing' ? T.replyLangKept : ''}</p>
                ))}
                {result.allow_from && <p className="text-xs text-gray-600 dark:text-gray-400" data-testid="allow-from-saved">{T.allowFromSaved}<code>{result.allow_from}</code></p>}
                {result.gate_hint && (
                  <div className="text-xs text-gray-600 dark:text-gray-400 bg-gray-50 dark:bg-white/[0.04] rounded-lg p-2.5" data-testid="gate-hint" data-gate-status={result.gate_status}>
                    <p className="font-medium">{T.gateTitle}</p><p>{result.gate_hint}</p>
                  </div>
                )}
                {result.config_backup && <p className="text-xs text-gray-500">{T.backupNote} <code>{result.config_backup}</code></p>}
                {/* the judge model only decides between roles, and only in smart mode: nothing to say otherwise */}
                {!(platform === 'cloud_web' && roles.length === 1) && gateMode === 'smart' && <p className="text-xs text-gray-500 bg-gray-50 dark:bg-white/[0.04] rounded-lg p-2.5">{result.jev_hint}</p>}
                {result.restart_required && <Button data-testid="wizard-restart" loading={restarting} onClick={async () => {
                  setRestarting(true); setRestartError('');
                  try { await restartSystem(); setRestarted(true); }
                  catch (e) { setRestartError(e instanceof Error ? e.message : String(e)); }
                  finally { setRestarting(false); }
                }} disabled={restarted}>{restarted ? T.restarted : T.restart}</Button>}
                {restartError && <p role="alert" className="text-red-500 text-sm" data-testid="wizard-restart-error">{restartError}</p>}
                {platform === 'cloud_web' && (
                  <div className="text-sm space-y-1" data-testid="cloud-web-open">
                    <a className="text-accent inline-flex items-center gap-1 underline" target="_blank" rel="noreferrer"
                      href={(cwLocalKnown && hub?.open_url) || result.cloud_web?.page_url || cwURL}>{T.cwOpen}<ExternalLink size={12} /></a>
                    <p className="text-xs text-gray-500">{T.cwTry.replace('{name}', nameOf(roles.find((r) => projectOf(r) === fallback) || roles[0]))}</p>
                  </div>
                )}
              </div>
            )}
            {result && !result.ok && !result.saved && <p className="text-red-500 text-sm">{T.failed}{result.error}</p>}
            <details className="text-xs">
              <summary className="cursor-pointer text-gray-500">{T.forAI}</summary>
              <pre className="mt-2 p-2 rounded bg-gray-50 dark:bg-black/40 text-gray-700 dark:text-gray-300 overflow-auto max-h-64" data-testid="ai-command">{`bothouse setup apply --json - <<'EOF'\n${JSON.stringify(buildRequest(true), null, 2)}\nEOF`}</pre>
              <Button size="sm" variant="ghost" onClick={() => copy('ai', `bothouse setup apply --json - <<'EOF'\n${JSON.stringify(buildRequest(true), null, 2)}\nEOF`)}><Copy size={12} />{copied === 'ai' ? T.copied : 'Copy'}</Button>
            </details>
          </div>
        )}

        {/* nav */}
        {!choosing && <div className="flex justify-between pt-2 border-t border-gray-100 dark:border-gray-800">
          <Button variant="secondary" onClick={() => go(-1)} disabled={pos === 0 || !!result?.ok || !!result?.saved} data-testid="back">{T.back}</Button>
          {step === 5 && existingJev && <Button variant="danger" size="sm" data-testid="jev-remove" onClick={() => jevNext('remove')}>{T.jevRemove}</Button>}
          {step === 5 && jevTest.usable !== false && <Button variant="ghost" data-testid="jev-skip-nav" onClick={() => jevNext('skip')}>{T.jevSkip}</Button>}
          {step < 6 && <Button onClick={() => (step === 5 ? jevNext() : go(1))} disabled={!stepOK[step]} data-testid="next">{T.next}</Button>}
          {step === 6 && !result?.ok && !result?.saved && <Button onClick={save} disabled={saving || (platform === 'discord' && !allowFromValue.trim())} data-testid="save">{saving ? T.saving : T.save}</Button>}
        </div>}
      </Card>
    </div>
  );
}
