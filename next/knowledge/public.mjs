import { UserError } from '../input.mjs'

export const publicSearchInfo = {
  name: '公开来源',
  description: '仅查询中英文百科、GitHub 最新发布和城市天气。公开关键词会发给对应服务，不附带对话或本地资料。',
  sources: ['维基百科', 'GitHub Releases', 'Open-Meteo'],
}

const wiki = '维基百科'
const github = 'GitHub'
const weather = 'Open-Meteo'
const repoName = /^[a-z0-9][a-z0-9-]*\/[a-z0-9_][a-z0-9_.-]*$/i
// Some common project names differ from the name of their upstream repository.
const upstream = new Map([['node.js', 'nodejs/node'], ['nodejs', 'nodejs/node'], ['vllm', 'vllm-project/vllm']])
const invalid = name => new UserError(name + ' 返回的数据不完整，暂时无法核实。')

// Keep the detection and the project extracted for GitHub in sync. A bare
// statement like “今天发版了” is not a request for a public lookup.
export const releaseQuestion = /(?:最近|近期|刚刚|今天|昨天|昨日|前天|这周|本周|上周|本月|上月|今年)?\s*(?:(?:发版|发布(?:了?新版本?)?|[发出有]新版本?)(?:了)?(?:没(?:有)?|吗|嘛)|有没有(?:发版|发布新版本?|新版本?))[？?]?$/u
export function recentPaper(text) {
  return /论文|预印本|\b(?:papers?|preprints?)\b/i.test(text) &&
    /今天|今日|昨天|昨日|前天|最新|最近|近期|刚(?:刚)?发|本周|这周|上周|本月|上月|今年|\b(?:today|yesterday|latest|recent)\b/i.test(text)
}

// Require a named public place or service and a direct question about today's operations.
const operations = [/[停复通开]航|发船/, /[停复]运|发车|通车/, /[开闭][馆园]|营业|开放/]
export function serviceQuestion(text) {
  const action = text.match(/(?:还|正常|是否|会不会)?(\p{Script=Han}{2})了?(?:吗[?？]?|[?？])$/u)
  if (!action) return
  const status = operations.find(pattern => pattern.test(action[1]))
  if (!status) return
  const prefix = text.slice(0, action.index).replace(/^(?:请问|(?:请)?(?:帮我)?[查搜]一下)\s*/, '')
  const name = prefix.replace(/^(?:今天|今日)(?:从|在)?|(?:今天|今日)$/, '')
  if (name === prefix || /[我你他她咱从去问说写]|朋友|家人/.test(name)) return
  const place = name.match(/^(\p{Script=Han}{1,12}?(?:湾|港|站|馆|园|码头|机场|景区|地铁|公交|渡轮|轮渡))(?:渡轮|轮渡|公交|地铁)?$/u)
  if (place) return { subject: place[1], status }
}

async function encyclopedia(get, term) {
  const chinese = /\p{Script=Han}/u.test(term)
  const origin = chinese ? 'https://zh.wikipedia.org' : 'https://en.wikipedia.org'
  const response = await get(wiki, origin + '/w/api.php', {
    action: 'query', format: 'json', formatversion: 2, generator: 'search',
    gsrsearch: term, gsrlimit: 3, prop: 'extracts', exintro: 1, explaintext: 1,
    exlimit: 3, exchars: 380, ...(chinese && { variant: 'zh-cn' }),
  })
  if (response.error) throw invalid(wiki)
  if (!response.query && response.batchcomplete) return []
  const pages = response.query?.pages
  if (!Array.isArray(pages)) throw invalid(wiki)
  return pages.filter(page => typeof page?.title === 'string' && typeof page.extract === 'string' && page.extract.trim())
    .sort((a, b) => a.index - b.index).slice(0, 3)
    .map(page => ({
      url: origin + '/wiki/' + encodeURIComponent(page.title.replaceAll(' ', '_')),
      title: page.title + ' · ' + wiki, text: page.extract.trim().slice(0, 400).toWellFormed(), publishedAt: null,
    }))
}

async function latestRelease(get, project) {
  // An unqualified name can be ambiguous. Only consider exact name matches,
  // and always show the full owner/repo in the citation and the answer.
  let repo = upstream.get(project.toLowerCase()) ?? project
  if (!repoName.test(repo)) {
    if (!/^[a-z0-9][a-z0-9_.-]*$/i.test(project))
      throw new UserError('请提供 GitHub 的组织名和仓库名，例如 nodejs/node 最新版本。')
    const search = await get(github, 'https://api.github.com/search/repositories', {
      q: project + ' in:name', per_page: 5, sort: 'stars',
    })
    if (!Array.isArray(search.items)) throw invalid(github)
    repo = search.items.find(item => typeof item?.name === 'string' && item.name.toLowerCase() === project.toLowerCase())?.full_name
    if (!repo || !repoName.test(repo)) throw new UserError('未找到同名公开仓库，请用“组织名/仓库名”查询。')
  }
  const release = await get(github, 'https://api.github.com/repos/' + repo + '/releases/latest')
  const tag = release.tag_name
  if (typeof tag !== 'string' || !tag.trim() || release.draft ||
      typeof release.published_at !== 'string' || !Number.isFinite(Date.parse(release.published_at)))
    throw invalid(github)
  // Latest can carry a prerelease tag even when GitHub's flag is false.
  // Ignore SemVer build metadata and match markers such as -alpha.1 or 3.1rc2.
  const prerelease = release.prerelease === true ||
    /(?:^|[\d._/-])(?:alpha|beta|rc|pre(?:view|release)?|nightly|canary|snapshot|dev)(?=$|[\d._/-])/i.test(tag.split('+', 1)[0])
  return [{
    url: 'https://github.com/' + repo + '/releases/tag/' + encodeURIComponent(tag),
    title: repo + ' · GitHub Releases' + (prerelease ? ' · 预发布' : ''), publishedAt: release.published_at,
    text: repo + ' 在 GitHub 上标记的最新发布为 ' + tag + (prerelease ? '（预发布）' : '') +
      '，发布于 ' + release.published_at + '。' +
      (prerelease ? '该版本不能作为稳定版推荐。仅凭 GitHub 的 Latest 标记无法确认长期支持版（LTS）。' : ''),
  }]
}

async function forecast(get, query) {
  const city = query.replace(/今天|今日|明天|后天|当前|现在|实时|天气(?:预报)?|气温|怎么样|如何|多少度|会不会|下雨|下雪|要不要|带雨?伞|[的吗呢]/g, '')
    .replace(/\b(?:the|current|weather|forecast|in|for|today|tomorrow|now)\b/gi, '').trim()
  if (!/^[\p{L} .'-]{2,40}$/u.test(city) || /这里|附近|本地|我|周末|下周|本周|\b(?:my|near|me)\b/i.test(city))
    throw new UserError('请提供城市名，可查今天、明天或后天的天气，例如“北京明天天气”。')
  const geo = await get(weather, 'https://geocoding-api.open-meteo.com/v1/search', {
    name: city, count: 1, language: 'zh', format: 'json',
  })
  if (geo.results !== undefined && !Array.isArray(geo.results)) throw invalid(weather)
  const place = geo.results?.[0]
  if (!place) return []
  const { latitude, longitude } = place
  if (!Number.isFinite(latitude) || !Number.isFinite(longitude) || !place.name) throw invalid(weather)
  const url = new URL('https://api.open-meteo.com/v1/forecast')
  url.search = new URLSearchParams({
    latitude, longitude, current: 'temperature_2m',
    daily: 'temperature_2m_max,temperature_2m_min,precipitation_probability_max',
    timezone: 'auto', forecast_days: 3,
  })
  const { current, daily, timezone } = await get(weather, url.href)
  if (!Number.isFinite(current?.temperature_2m) || !current.time || !timezone || !Array.isArray(daily?.time) || !daily.time.length)
    throw invalid(weather)
  const location = [...new Set([place.country, place.admin1, place.name].filter(Boolean))].join(' · ')
  const lines = [location + '（' + timezone + '）' + current.time + ' 气温 ' + current.temperature_2m + '°C。']
  for (const [i, date] of daily.time.slice(0, 3).entries()) {
    const low = daily.temperature_2m_min?.[i], high = daily.temperature_2m_max?.[i]
    const rain = daily.precipitation_probability_max?.[i]
    if (!Number.isFinite(low) || !Number.isFinite(high)) throw invalid(weather)
    lines.push(date + ' ' + low + ' 至 ' + high + '°C' + (Number.isFinite(rain) ? '，最高降水概率 ' + rain + '%' : ''))
  }
  return [{ url: url.href, title: location + ' 天气 · Open-Meteo', text: lines.join('\n'), publishedAt: null }]
}

// Same callback contract as createLookup's SearXNG adapter. Never use the
// supplied base as an endpoint or include anything beyond the explicit query.
export function createPublicSearch({ fetchImpl = fetch } = {}) {
  return async function searchWeb(_base, query, signal) {
    if (typeof query !== 'string' || !query.trim()) throw new UserError('请输入公开搜索词。')
    const privateInput = /[\r\n@\\=]|:\/\/|\b(?:localhost|bearer|password|api[_ -]?key|token)\b|密钥|口令|密码|私钥|身份证|手机号|(?:\d{1,3}\.){3}\d{1,3}|\d{11}/i
    if (query.length > 256 || privateInput.test(query))
      throw new UserError('请只输入公开关键词，去掉链接、私人信息和凭据后再查。')
    const timeout = AbortSignal.timeout(8000)
    const active = signal ? AbortSignal.any([signal, timeout]) : timeout
    async function get(name, address, params) {
      const url = new URL(address)
      if (params) url.search = new URLSearchParams(params)
      try {
        active.throwIfAborted()
        const response = await fetchImpl(url.href, {
          method: 'GET', signal: active, credentials: 'omit', redirect: 'error',
          headers: { Accept: 'application/json', 'User-Agent': 'BotHouse/0.1 (https://github.com/zuiho-kai/bothouse; public lookup)' },
        })
        if (!response.ok) {
          await response.body?.cancel()
          if (name === github && response.status === 404)
            throw new UserError('GitHub 没有找到该公开仓库的发布记录，请核对仓库名。')
          if (name === github && [403, 429].includes(response.status))
            throw new UserError('GitHub 限制了匿名查询（HTTP ' + response.status + '），请稍后再试。')
          throw new UserError(name + ' 查询失败（HTTP ' + response.status + '），请稍后再试。')
        }
        const data = await response.json()
        if (!data || typeof data !== 'object') throw invalid(name)
        return data
      } catch (error) {
        if (signal?.aborted) throw new DOMException('搜索已取消', 'AbortError')
        if (timeout.aborted) throw new DOMException('搜索超时', 'TimeoutError')
        if (error instanceof UserError) throw error
        if (error instanceof SyntaxError) throw invalid(name)
        throw new UserError('无法连接到 ' + name + '，请检查网络后重试。')
      }
    }
    const term = query.trim().replace(/^(?:请问|请|帮我)?(?:查一下|搜一下|什么是|谁是|介绍一下|what (?:is|are) |who is )?\s*/i, '')
      .replace(/(?:是什么|是谁|[？?。！!])+$/u, '').trim()
    if (!term) throw new UserError('请输入公开搜索词。')
    if (serviceQuestion(query.trim()))
      throw new UserError('内置来源无法核实今天的运营情况，请查看运营方的当日公告。')
    if (recentPaper(term))
      throw new UserError('内置来源无法核实近期论文。可配置 SearXNG 搜索带日期的论文来源。')
    if (/天气|气温|下雨|下雪|带雨?伞|\bweather\b/i.test(term)) return forecast(get, term)
    if (releaseQuestion.test(term))
      return latestRelease(get, term.replace(releaseQuestion, '').replace(/^github\s+/i, '').trim())
    const project = term.replace(/^github\s+/i, '')
      .replace(/^(?:the\s+)?latest (?:release|version) (?:of|for) /i, '')
      .replace(/(?:\s+(?:latest\s+)?(?:release|version)|的?(?:最新版(?:本)?|当前版本|版本|最新发布)(?:是多少|是哪个)?)$/i, '').trim()
    if (repoName.test(project) || (project !== term && /最新版|版本|最新发布|\b(?:release|version)\b/i.test(term)))
      return latestRelease(get, project)
    if (term.includes('/')) throw new UserError('请勿提交本地路径，仓库请使用 组织名/仓库名 查询。')
    if (/股价|汇率|最新消息|最新新闻|实时价格|\b(?:latest news|current price)\b/i.test(term))
      throw new UserError('公开来源暂不提供实时行情或新闻。')
    return encyclopedia(get, term)
  }
}
