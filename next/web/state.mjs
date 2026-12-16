// A poll that races a newer manual refresh must not advance its validator.
export function createStatePoll(request = fetch) {
  let etag, serial = 0
  return async () => {
    const id = ++serial
    const headers = etag ? { 'If-None-Match': etag } : {}
    const response = await request('/api/state', { cache: 'no-store', headers })
    if (!response.ok) return { status: response.status }
    const data = await response.json()
    if (id === serial) etag = response.headers.get('ETag')
    return { status: response.status, data }
  }
}
