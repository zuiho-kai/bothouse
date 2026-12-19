// A poll that races a newer manual refresh must not advance its validator.
export function createStatePoll(request = fetch, view = '') {
  let etag, current, serial = 0
  return async (role,screen=view) => {
    const id = ++serial
    const params = new URLSearchParams()
    if (role) params.set('role',role)
    if (screen) params.set('view',screen)
    const url = '/api/state' + (params.size?'?'+params:'')
    if (url !== current) {
      current = url
      etag = undefined
    }
    const headers = etag ? { 'If-None-Match': etag } : {}
    const response = await request(url, { cache: 'no-store', headers })
    if (!response.ok) return { status: response.status }
    const data = await response.json()
    if (id === serial) etag = response.headers.get('ETag')
    return { status: response.status, data }
  }
}
