/**
 * #2404: the 新手引导 / 安装 data the old page (dsh/collab/page.html checkClis, installCli, pollInstall, loginCli,
 * connectCli, saveDshApi) kept in its own state, as one slice of the channel snapshot (`ChannelSnapshot.guide`).
 * Same backend routes: POST /collab/api/clis/check, /clis/install (+ GET ?cli= while it runs), /clis/login,
 * /clis/connect, /clis/dsh-api; the SSE `clis` event (a login ended) checks again.
 * A host without these routes (404) leaves `supported: false` and the page shows no guide.
 */

/** One CLI as POST /collab/api/clis/check reports it (`clis` and `all`, dsh/collab/plugin.mjs). */
export interface CliStatus {
  readonly cli: string
  readonly installed: boolean
  /** 'logged_in' | 'not_logged_in' | null (unknown). */
  readonly login: string | null
  /** Display name (`all` only), e.g. 「Claude Code」. */
  readonly label?: string
  /** The bridge's install command (`all` only). */
  readonly install?: string
  /** A member already runs on it (`all` only). */
  readonly member?: boolean
}

/** POST /collab/api/clis/check: `clis` = the ones that join by themselves; `all` = every CLI the bridge supports. */
export interface CliCheck {
  readonly clis: readonly CliStatus[]
  readonly all?: readonly CliStatus[]
  readonly error?: string
}

/** One install job, from POST/GET /collab/api/clis/install (dsh/collab cliInstall.view). */
export interface InstallJob {
  readonly state: 'running' | 'done' | 'failed'
  readonly elapsed_s?: number
  readonly line?: string
  readonly error?: string
  /** The command a person can type to install it by hand. */
  readonly typed?: string
}

/** The guide's slice of the channel snapshot. */
export interface GuideData {
  /** undefined until the first check answered; false when the host has no /collab/api/clis routes. */
  readonly supported: boolean | undefined
  /** The last check; null while the first one runs. */
  readonly check: CliCheck | null
  readonly checking: boolean
  /** Date.now() of the last finished check (the 「✓ 已检测」 for two seconds). */
  readonly checkedAt: number
  readonly installs: Readonly<Record<string, InstallJob>>
  /** CLIs whose 一键登录 is running in the background. */
  readonly loggingIn: Readonly<Record<string, boolean>>
  readonly loginFailed?: Readonly<Record<string, boolean>>
}

export const NO_GUIDE: GuideData = { supported: undefined, check: null, checking: false, checkedAt: 0, installs: {}, loggingIn: {} }

/** The DSH CLI's 接 API form (official DeepSeek key, or a relay's base URL + key). */
export interface DshApiInput {
  readonly mode: 'official' | 'relay'
  readonly apiKey: string
  readonly baseUrl?: string
}

/** What the guide can do; every call goes to this machine's collab service. */
export interface GuideActions {
  /** 重新检测本机. */
  checkClis(): Promise<void>
  /** 安装: starts the job and follows it until it ends, then checks again. */
  installCli(cli: string): Promise<void>
  /** The command that installs `cli` (for 「让我的 AI 装」), '' when the bridge has none. */
  installCommand(cli: string): Promise<string>
  /** 一键登录: opens the CLI's own login; the SSE `clis` event says when it ended. */
  loginCli(cli: string, roomId?: number): Promise<void>
  /** 连接: adds an installed CLI that does not join by itself as a member. */
  connectCli(cli: string): Promise<void>
  /** 接 API for the DSH CLI; the key is not kept. */
  saveDshApi(input: DshApiInput): Promise<void>
  /** #2731 选主 bot: the product-wide primary role (lead.json, the bridge's fallback_role); the SSE `lead` event follows. */
  setPrimary?(memberId: string): Promise<void>
  /** #2734 谁来接话: the gate mode the roles use now (bridge GET /setup/gate). */
  gateMode?(): Promise<GateInfo>
  /** #2734 谁来接话: write the mode for every role, the same write as the setup wizard's step 4. */
  setGateMode?(mode: GateMode): Promise<GateInfo>
}

/** #2734 谁来接话: 点名才回 / 判断模型自动判谁回 / 都回 (= setup wizard step 4: addressed / smart / off). */
export type GateMode = 'addressed' | 'smart' | 'off'
export const GATE_MODES: readonly GateMode[] = ['addressed', 'smart', 'off']

/** POST/GET /collab/api/gate. `note`: what 判断模型 still waits for (还在准备 …), '' when it runs. */
export interface GateInfo {
  /** '' when the roles use different modes. */
  readonly mode: GateMode | ''
  readonly note?: string
  readonly pending?: boolean
}

/** What the guide needs from the channel source. */
export interface GuideHost {
  request<T>(path: string, init?: RequestInit): Promise<T>
  get(): GuideData
  set(next: GuideData): void
  delay(ms: number): Promise<void>
  /** False once the source was disposed: loops stop. */
  alive(): boolean
}

const post = (body: unknown): RequestInit => ({ method: 'POST', headers: { 'content-type': 'application/json' }, body: JSON.stringify(body) })
const statusOf = (error: unknown): number | undefined => (error as { status?: unknown } | null)?.status as number | undefined

/**
 * The guide's actions over the channel source's request helper.
 * @param host - request, the guide slice, and a clock.
 * @returns the actions and the SSE hook.
 */
export function createCliGuide(host: GuideHost): GuideActions & { onClisEvent(cli: string, result?: string): void } {
  const patch = (next: Partial<GuideData>): void => { host.set({ ...host.get(), ...next }) }
  let running: Promise<void> | undefined

  const checkClis = async (): Promise<void> => {
    if (running) return running
    running = (async () => {
      patch({ checking: true })
      // Like the old page: show 检测中 at least half a second, so a click visibly did something.
      const minShow = host.delay(500)
      try {
        const check = await host.request<CliCheck>('collab/api/clis/check', post({}))
        await minShow
        const loggingIn = { ...host.get().loggingIn }
        const loginFailed = { ...host.get().loginFailed }
        for (const item of check.all ?? check.clis) {
          if (item.login === 'logged_in') {
            delete loggingIn[item.cli]
            delete loginFailed[item.cli]
          }
        }
        patch({ supported: true, check, checking: false, checkedAt: Date.now(), loggingIn, loginFailed })
      } catch (error) {
        await minShow
        if (statusOf(error) === 404) patch({ supported: false, checking: false })
        else patch({ supported: true, check: { clis: [], ...host.get().check, error: error instanceof Error ? error.message : String(error) }, checking: false, checkedAt: 0 })
      }
    })()
    try { await running } finally { running = undefined }
  }

  const refreshAfterChange = async (): Promise<void> => {
    if (running) await running
    if (host.alive()) await checkClis()
  }

  const setJob = (cli: string, job: InstallJob | undefined): void => {
    const { [cli]: _old, ...rest } = host.get().installs
    void _old
    patch({ installs: job === undefined ? rest : { ...rest, [cli]: job } })
  }

  const installCli = async (cli: string): Promise<void> => {
    try { setJob(cli, await host.request<InstallJob>('collab/api/clis/install', post({ cli }))) }
    catch (error) { setJob(cli, { state: 'failed', error: error instanceof Error ? error.message : String(error) }); return }
    // Asked once a second while it runs; when it is done, check again so the new CLI joins (or shows 一键登录).
    while (host.alive() && host.get().installs[cli]?.state === 'running') {
      await host.delay(1000)
      try { setJob(cli, await host.request<InstallJob>('collab/api/clis/install?cli=' + encodeURIComponent(cli))) }
      catch (error) { setJob(cli, { ...host.get().installs[cli], state: 'failed', error: error instanceof Error ? error.message : String(error) }); return }
    }
    const job = host.get().installs[cli]
    if (job?.state !== 'done') return
    await refreshAfterChange()
    const found = host.get().check
    if ([...(found?.clis ?? []), ...(found?.all ?? [])].some(c => c.cli === cli && c.installed)) setJob(cli, undefined)
    else setJob(cli, { ...job, state: 'failed', error: 'not-detected' })
  }

  return {
    checkClis,
    installCli,
    async installCommand(cli) {
      let typed = ''
      try { typed = (await host.request<InstallJob>('collab/api/clis/install?cli=' + encodeURIComponent(cli))).typed ?? '' } catch { /* fall back below */ }
      return typed || host.get().check?.all?.find(a => a.cli === cli)?.install || ''
    },
    async loginCli(cli, roomId) {
      patch({ loggingIn: { ...host.get().loggingIn, [cli]: true }, loginFailed: { ...host.get().loginFailed, [cli]: false } })
      try { await host.request('collab/api/clis/login', post({ cli, room_id: roomId })) }
      catch (error) {
        const loggingIn = { ...host.get().loggingIn }
        delete loggingIn[cli]
        patch({ loggingIn })
        throw error
      }
    },
    async connectCli(cli) {
      await host.request('collab/api/clis/connect', post({ cli }))
      await refreshAfterChange()
    },
    async setPrimary(memberId) {
      await host.request('collab/api/lead', { method: 'PATCH', headers: { 'content-type': 'application/json' }, body: JSON.stringify({ lead_id: memberId }) })
    },
    async gateMode() {
      return await host.request<GateInfo>('collab/api/gate')
    },
    async setGateMode(mode) {
      return await host.request<GateInfo>('collab/api/gate', post({ mode }))
    },
    async saveDshApi({ mode, apiKey, baseUrl }) {
      await host.request('collab/api/clis/dsh-api', post({ mode, api_key: apiKey, ...(mode === 'relay' ? { base_url: baseUrl ?? '' } : {}) }))
      await refreshAfterChange()
    },
    onClisEvent(cli, result) {
      const { [cli]: _done, ...rest } = host.get().loggingIn
      void _done
      patch({ loggingIn: rest, loginFailed: { ...host.get().loginFailed, [cli]: result === 'failed' } })
      void refreshAfterChange()
    },
  }
}
