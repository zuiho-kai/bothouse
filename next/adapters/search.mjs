function httpUrl(value) {
  const url = typeof value === 'string' && URL.parse(value)
  return url && ['https:', 'http:'].includes(url.protocol) && !url.username && !url.password ? url : null
}

// https://docs.searxng.org/dev/search_api.html
export async function searchWeb(baseUrl, query, { signal, fetchImpl = fetch } = {}) {
  const url = httpUrl(baseUrl)
  if (!url || url.search || url.hash) throw new Error('请配置有效的 SearXNG 服务地址')
  if (typeof query !== 'string' || !query.trim()) throw new Error('请输入搜索词')
  url.pathname = url.pathname.replace(/\/+$/, '') + '/search'
  url.search = new URLSearchParams({ q: query.trim(), format: 'json' })

  const timeout = AbortSignal.timeout(6000)
  const active = signal ? AbortSignal.any([signal, timeout]) : timeout
  let response, data
  try {
    active.throwIfAborted()
    response = await fetchImpl(url.href, { method: 'GET', redirect: 'error', signal: active })
    if (response.ok) data = await response.json()
    else await response.body?.cancel()
  } catch {
    if (signal?.aborted) throw new DOMException('搜索已取消', 'AbortError')
    if (timeout.aborted) throw new DOMException('搜索超时', 'TimeoutError')
    throw new Error(response ? '搜索服务没有返回有效 JSON' : '无法连接到搜索服务')
  }
  if (response.status === 403) throw new Error('搜索服务拒绝请求，请检查是否已启用 JSON 输出')
  if (!response.ok) throw new Error('搜索服务暂不可用')
  if (!Array.isArray(data?.results)) throw new Error('搜索结果格式不正确')

  // https://docs.searxng.org/dev/result_types/main/mainresult.html
  const sources = new Map()
  for (const item of data.results) {
    const link = httpUrl(item?.url)
    if (!link) continue
    const host = link.hostname.replace(/^www\./, '').replace(/\.$/, '')
    if (sources.has(host)) continue
    const title = typeof item.title === 'string' ? item.title.trim() : ''
    const text = typeof item.content === 'string' ? item.content.trim() : ''
    if (!title && !text) continue
    sources.set(host, {
      url: link.href, title: title || host,
      text: text.slice(0, 400).replace(/[\uD800-\uDBFF]$/, ''),
      publishedAt: typeof item.publishedDate === 'string' && item.publishedDate.trim() ? item.publishedDate : null,
    })
    if (sources.size === 3) break
  }
  return [...sources.values()]
}
