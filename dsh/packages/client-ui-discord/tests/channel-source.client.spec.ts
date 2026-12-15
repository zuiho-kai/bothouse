import { setImmediate } from 'node:timers/promises'
import { describe, expect, it, vi } from 'vitest'
import { createChannelSource, groupRooms, splitRooms, type ChannelRoom, type ChannelTransport, type EventStreamLike } from '../src/client/channel-source.ts'

function json(status: number, body: unknown): Response {
  return new Response(JSON.stringify(body), { status, headers: { 'content-type': 'application/json' } })
}

function fakeTransport(routes: (url: string, init?: RequestInit) => Response | Promise<Response>) {
  const streams: EventStreamLike[] = []
  const calls: string[] = []
  const transport: ChannelTransport = {
    fetch: (input, init) => { calls.push(`${init?.method ?? 'GET'} ${input}`); return Promise.resolve(routes(input, init)) },
    openEvents: () => {
      const stream: EventStreamLike = { onopen: null, onmessage: null, onerror: null, close() { closed.push(stream) } }
      streams.push(stream)
      return stream
    },
    url: path => `/${path}`,
  }
  const closed: EventStreamLike[] = []
  return { transport, streams, closed, calls }
}

const message = (id: number, text: string, roomId = 1) => ({
  id, room_id: roomId, author_kind: 'user', author: 'owner', name: '我', text, created_at: 1, card: null, from_turn: null,
})

function deferred<T>() {
  let resolve!: (value: T) => void
  const promise = new Promise<T>((done) => { resolve = done })
  return { promise, resolve }
}

const state = { rooms: [{ id: 1, name: 'general' }, { id: 2, name: 'other' }], members: [], thinking: {} }

describe('channel source', () => {
  it('a room-settings event that carries the access view bumps access_rev so the page reads the channel again (#2841)', async () => {
    const { transport, streams } = fakeTransport((url) => {
      if (url === '/collab/api/state') return json(200, { ...state, rooms: [{ id: 1, name: 'one', workspace_path: '/a' }, { id: 2, name: 'two', workspace_path: '/b' }] })
      return json(200, { messages: [] })
    })
    const { source } = createChannelSource(transport)
    const unsubscribe = source.subscribe(() => {})
    await vi.waitFor(() => expect(source.getSnapshot().roomId).toBe(1))
    const event = (access?: unknown) => ({ data: JSON.stringify({ type: 'room-settings', room_id: 1, lead_id: null, effective_lead_id: null, workspace_path: '/a', ...(access ? { access } : {}) }) }) as MessageEvent
    streams[0].onmessage?.(event({ level: 'full', members: [] }))
    expect(source.getSnapshot().rooms[0].access_rev).toBe(1)
    expect(source.getSnapshot().rooms[1].access_rev).toBeUndefined()
    streams[0].onmessage?.(event())
    expect(source.getSnapshot().rooms[0].access_rev).toBe(1)
    unsubscribe()
  })

  it('updates settings only in the addressed channel and its workspaces, then explicitly renews', async () => {
    const { transport, streams, calls } = fakeTransport((url, init) => {
      if (url === '/collab/api/state') return json(200, { ...state, rooms: [
        { id: 1, name: 'one', effective_lead_id: 'a', workspace_path: '/old' },
        { id: 2, name: 'two', effective_lead_id: 'b', workspace_path: '/two' },
        { id: 1000000, name: '工作区1', parent_id: 1, kind: 'workspace', effective_lead_id: 'a' },
      ] })
      if (url === '/collab/api/rooms/1/settings') {
        expect(init?.method).toBe('PATCH')
        return json(200, { lead_id: 'new', effective_lead_id: 'new', workspace_path: '/new' })
      }
      return json(200, { messages: [] })
    })
    const { source, actions } = createChannelSource(transport)
    const unsubscribe = source.subscribe(() => {})
    await vi.waitFor(() => expect(source.getSnapshot().roomId).toBe(1))
    await actions.setLead('new', 1)
    expect(source.getSnapshot().rooms[0].effective_lead_id).toBe('new')
    expect(source.getSnapshot().rooms[1].effective_lead_id).toBe('b')
    expect(source.getSnapshot().rooms[2].effective_lead_id).toBe('new')
    await actions.setWorkspacePath(1, '/new')
    expect(calls).not.toContain('POST /collab/api/rooms/1/renew')
    streams[0].onmessage?.({ data: JSON.stringify({ type: 'rooms', rooms: state.rooms }) } as MessageEvent)
    expect(source.getSnapshot().rooms[0].workspace_path).toBe('/new')
    await actions.renewRoom(1)
    expect(calls).toContain('POST /collab/api/rooms/1/renew')
    unsubscribe()
  })

  it('saves the relay cap through the channel settings route and updates its chat channel', async () => {
    const { transport, calls } = fakeTransport((url, init) => {
      if (url === '/collab/api/state') return json(200, { ...state, rooms: [
        { id: 1, name: 'one', max_relay: 6 },
        { id: 1000000, name: '工作区1', parent_id: 1, kind: 'workspace', max_relay: 6 },
      ] })
      if (url === '/collab/api/rooms/1/settings') {
        expect(init?.method).toBe('PATCH')
        expect(JSON.parse(String(init?.body))).toEqual({ max_relay: 8 })
        return json(200, { lead_id: null, effective_lead_id: null, workspace_path: '', max_relay: 8 })
      }
      return json(200, { messages: [] })
    })
    const { source, actions } = createChannelSource(transport)
    const unsubscribe = source.subscribe(() => {})
    await vi.waitFor(() => expect(source.getSnapshot().roomId).toBe(1))
    await actions.setMaxRelay(1, 8)
    expect(source.getSnapshot().rooms[0].max_relay).toBe(8)
    expect(source.getSnapshot().rooms[1].max_relay, 'the workspace shows its chat channel value').toBe(8)
    expect(calls).toContain('PATCH /collab/api/rooms/1/settings')
    unsubscribe()
  })

  it('uploads a new member portrait and removes the new member when upload fails so retry stays possible', async () => {
    let fail = false
    const { transport, calls } = fakeTransport((url, init) => {
      if (url === '/collab/api/state') return json(200, state)
      if (url === '/collab/api/members') {
        expect(JSON.parse(String(init?.body))).not.toHaveProperty('avatarPng')
        return json(200, { member: { id: 'new' } })
      }
      if (url.endsWith('/avatar')) {
        expect(JSON.parse(String(init?.body))).toEqual({ png: 'AQID' })
        return json(fail ? 400 : 200, fail ? { error: '头像错误' } : { member: { id: 'new' } })
      }
      return json(200, { messages: [] })
    })
    const { source, actions } = createChannelSource(transport)
    const unsubscribe = source.subscribe(() => {})
    await vi.waitFor(() => expect(source.getSnapshot().roomId).toBe(1))
    await actions.addMember({ name: 'New', persona: '', model: null, avatarPng: 'AQID' })
    expect(calls).toContain('POST /collab/api/members/new/avatar')
    fail = true
    await expect(actions.addMember({ name: 'New', persona: '', model: null, avatarPng: 'AQID' })).rejects.toThrow('头像错误')
    expect(calls).toContain('DELETE /collab/api/members/new')
    unsubscribe()
  })

  it('renames a room without replacing selection, history or dispatch settings', async () => {
    const { transport } = fakeTransport((url, init) => {
      if (url === '/collab/api/state') return json(200, { ...state, rooms: [{ id: 1, name: 'general', dispatch_mode: 'team' }] })
      if (url === '/collab/api/rooms/1') {
        expect(init?.method).toBe('PATCH')
        expect(JSON.parse(String(init?.body))).toEqual({ name: 'renamed' })
        return json(200, { room: { id: 1, name: 'renamed', kind: 'chat', parent_id: null } })
      }
      return json(200, { messages: [message(1, 'history')] })
    })
    const { source, actions } = createChannelSource(transport)
    const unsubscribe = source.subscribe(() => {})
    await vi.waitFor(() => expect(source.getSnapshot().messages).toHaveLength(1))
    await actions.renameRoom(1, 'renamed')
    expect(source.getSnapshot().roomId).toBe(1)
    expect(source.getSnapshot().rooms[0]).toMatchObject({ id: 1, name: 'renamed', dispatch_mode: 'team' })
    expect(source.getSnapshot().messages[0].text).toBe('history')
    unsubscribe()
  })

  it('ignores an old startup after the panel is closed and reopened', async () => {
    const oldState = deferred<Response>()
    let requests = 0
    const { transport, streams, closed } = fakeTransport((url) => {
      if (url === '/collab/api/state') return ++requests === 1 ? oldState.promise : json(200, state)
      return json(200, { messages: [] })
    })
    const { source } = createChannelSource(transport)
    source.subscribe(() => {})()
    const unsubscribe = source.subscribe(() => {})
    await vi.waitFor(() => expect(streams).toHaveLength(1))
    oldState.resolve(json(200, { ...state, rooms: [{ id: 9, name: 'obsolete' }] }))
    // Let the stale Response body and its continuations settle before checking
    // that they did not overwrite the new subscription.
    await setImmediate()
    expect(source.getSnapshot().rooms).toEqual(state.rooms)
    expect(streams).toHaveLength(1)
    unsubscribe()
    expect(closed).toEqual(streams)
  })

  it('reconciles every missed page, edits, deletions and presence on reconnect', async () => {
    let reconnected = false
    const { transport, streams } = fakeTransport((url) => {
      if (url === '/collab/api/state') return json(200, { ...state, members: [{ id: 'ju', name: '橘', kind: 'bot', online: !reconnected }], thinking: reconnected ? {} : { 1: ['ju'] } })
      if (!reconnected) return json(200, { messages: [message(1, 'old card'), message(2, 'deleted while offline')] })
      const rows = [message(1, 'finished card'), ...Array.from({ length: 450 }, (_, i) => message(i + 3, `reply ${i}`))]
      const after = Number(new URL(url, 'http://test').searchParams.get('after') ?? 0)
      return json(200, { messages: rows.filter(m => m.id > after).slice(0, 200) })
    })
    const { source } = createChannelSource(transport)
    const unsubscribe = source.subscribe(() => {})
    await vi.waitFor(() => expect(streams).toHaveLength(1))
    reconnected = true
    streams[0]?.onopen?.(new Event('open'))
    await vi.waitFor(() => expect(source.getSnapshot().messages).toHaveLength(451))
    expect(source.getSnapshot().messages[0]?.text).toBe('finished card')
    expect(source.getSnapshot().messages.some(m => m.id === 2)).toBe(false)
    expect(source.getSnapshot().members[0]?.online).toBe(false)
    expect(source.getSnapshot().thinking).toEqual({})
    unsubscribe()
  })

  it('does not let a delayed room load overwrite a newer visit to the same room', async () => {
    const oldRoom = deferred<Response>()
    let reads = 0
    const { transport, streams } = fakeTransport((url) => {
      if (url === '/collab/api/state') return json(200, state)
      if (url.startsWith('/collab/api/rooms/1/')) return ++reads === 2 ? oldRoom.promise : json(200, { messages: [message(1, reads === 1 ? 'first' : 'latest')] })
      return json(200, { messages: [] })
    })
    const { source, actions } = createChannelSource(transport)
    const unsubscribe = source.subscribe(() => {})
    await vi.waitFor(() => expect(streams).toHaveLength(1))
    const oldVisit = actions.selectRoom(1)
    await vi.waitFor(() => expect(reads).toBe(2))
    await actions.selectRoom(2)
    await actions.selectRoom(1)
    oldRoom.resolve(json(200, { messages: [message(1, 'stale')] }))
    await oldVisit
    expect(source.getSnapshot().messages[0]?.text).toBe('latest')
    unsubscribe()
  })

  it('keeps task events that arrive after a room switch but before its board read returns (PR #136 review 3)', async () => {
    const board = deferred<Response>()
    const task = (id: number, status: string, updated_at: number) => ({
      id, room_id: 2, parent_task: null, title: `t${id}`, owner: 'ds', owner_name: 'DS', created_by: 'ju', created_by_name: '橘',
      status, next_check_at: null, assign_msg_id: null, result_msg_id: null, note: null, created_at: 1, updated_at, returned_at: null,
    })
    const { transport, streams, calls } = fakeTransport((url) => {
      if (url === '/collab/api/state') return json(200, state)
      if (url === '/collab/api/rooms/2/tasks') return board.promise
      if (url.endsWith('/tasks')) return json(200, { chat_id: 1, tasks: [] })
      return json(200, { messages: [] })
    })
    const { source, actions } = createChannelSource(transport)
    const unsubscribe = source.subscribe(() => {})
    await vi.waitFor(() => expect(streams).toHaveLength(1))
    await actions.selectRoom(2)
    await vi.waitFor(() => expect(calls).toContain('GET /collab/api/rooms/2/tasks'))
    expect(source.getSnapshot().taskChat).toBeUndefined()
    const send = (event: unknown) => streams[0]?.onmessage?.(new MessageEvent('message', { data: JSON.stringify(event) }))
    // The server read the board before these were written: the board alone would be stale.
    send({ type: 'task', task: task(5, 'accepted', 20), chat_id: 2, active: 1 })
    send({ type: 'task', task: task(6, 'assigned', 30), chat_id: 2, active: 2 })
    send({ type: 'task', task: task(9, 'assigned', 30), chat_id: 7, active: 1 })
    board.resolve(json(200, { chat_id: 2, tasks: [task(5, 'assigned', 10), task(4, 'done', 40)] }))
    await vi.waitFor(() => expect(source.getSnapshot().taskChat).toBe(2))
    const rows = source.getSnapshot().tasks ?? []
    expect(rows.map(t => [t.id, t.status])).toEqual([[6, 'assigned'], [5, 'accepted'], [4, 'done']])
    unsubscribe()
  })

  it('keeps live edits and deletions received while a room baseline is loading', async () => {
    const baseline = deferred<Response>()
    let loading = false
    const { transport, streams } = fakeTransport((url) => {
      if (url === '/collab/api/state') return json(200, state)
      return loading ? baseline.promise : json(200, { messages: [] })
    })
    const { source, actions } = createChannelSource(transport)
    const unsubscribe = source.subscribe(() => {})
    await vi.waitFor(() => expect(streams).toHaveLength(1))
    loading = true
    const visit = actions.selectRoom(1)
    streams[0]?.onmessage?.(new MessageEvent('message', { data: JSON.stringify({ type: 'message', message: message(1, 'new') }) }))
    streams[0]?.onmessage?.(new MessageEvent('message', { data: JSON.stringify({ type: 'deleted', id: 2, room_id: 1 }) }))
    baseline.resolve(json(200, { messages: [message(1, 'old'), message(2, 'deleted')] }))
    await visit
    expect(source.getSnapshot().messages.map(m => m.text)).toEqual(['new'])
    unsubscribe()
  })

  it('keeps loading and reads again while the host restarts the channel page on first load (503 then ok)', async () => {
    let down = 2
    const { transport, streams } = fakeTransport((url) => {
      if (url === '/collab/api/state' && down > 0) { down -= 1; return new Response('<html>restarting</html>', { status: 503, statusText: 'Service Unavailable' }) }
      if (url === '/collab/api/state') return json(200, state)
      return json(200, { messages: [message(1, 'ok')] })
    })
    const { source } = createChannelSource(transport)
    const unsubscribe = source.subscribe(() => {})
    await vi.waitFor(() => expect(source.getSnapshot().phase).toBe('ready'))
    expect(down).toBe(0)
    expect(streams).toHaveLength(1)
    unsubscribe()
  })

  it('still shows a non-transient first-load failure as an error without retrying', async () => {
    let reads = 0
    const { transport } = fakeTransport((url) => {
      if (url === '/collab/api/state') { reads += 1; return json(500, { error: 'boom' }) }
      return json(200, { messages: [] })
    })
    const { source } = createChannelSource(transport)
    const unsubscribe = source.subscribe(() => {})
    await vi.waitFor(() => expect(source.getSnapshot().phase).toBe('error'))
    await setImmediate()
    expect(reads).toBe(1)
    expect(source.getSnapshot().error).toBe('boom')
    unsubscribe()
  })

  it('gives up after the bounded retries and shows the error when the host stays down', async () => {
    let reads = 0
    const { transport } = fakeTransport((url) => {
      if (url === '/collab/api/state') { reads += 1; return new Response('down', { status: 503, statusText: 'Service Unavailable' }) }
      return json(200, { messages: [] })
    })
    const { source } = createChannelSource(transport)
    const unsubscribe = source.subscribe(() => {})
    await vi.waitFor(() => expect(reads).toBe(7))
    await vi.waitFor(() => expect(source.getSnapshot().phase).toBe('error'))
    unsubscribe()
  })

  it('recovers from a failed reconnect query on the next stream open', async () => {
    let failing = false
    const { transport, streams } = fakeTransport((url) => {
      if (failing) return json(503, { error: 'temporarily unavailable' })
      if (url === '/collab/api/state') return json(200, state)
      return json(200, { messages: [message(1, 'ok')] })
    })
    const { source } = createChannelSource(transport)
    const unsubscribe = source.subscribe(() => {})
    await vi.waitFor(() => expect(streams).toHaveLength(1))
    failing = true
    streams[0]?.onopen?.(new Event('open'))
    await vi.waitFor(() => expect(source.getSnapshot().phase).toBe('error'))
    failing = false
    streams[0]?.onopen?.(new Event('open'))
    await vi.waitFor(() => expect(source.getSnapshot().phase).toBe('ready'))
    unsubscribe()
  })

  it('connects on first subscriber, loads the first room, applies live events, and closes with the last', async () => {
    const { transport, streams, closed, calls } = fakeTransport((url) => {
      if (url === '/collab/api/state') return json(200, { rooms: [{ id: 1, name: 'general' }], members: [], thinking: {} })
      if (url.startsWith('/collab/api/rooms/1/messages?limit')) return json(200, { messages: [message(1, 'a')] })
      // Reconnect reconciles the whole cached window from its oldest held id
      // (design §4.3), so edits and deletions inside the cache are reconciled.
      if (url.startsWith('/collab/api/rooms/1/messages?after=0')) return json(200, { messages: [message(1, 'a'), message(2, 'b')] })
      return json(404, { error: 'not found' })
    })
    const { source } = createChannelSource(transport)
    expect(source.getSnapshot().phase).toBe('idle')
    expect(calls).toEqual([])

    const unsubscribe = source.subscribe(() => {})
    await vi.waitFor(() => expect(streams).toHaveLength(1))
    expect(source.getSnapshot()).toMatchObject({ phase: 'ready', roomId: 1 })
    expect(source.getSnapshot().messages.map(m => m.text)).toEqual(['a'])
    expect(streams).toHaveLength(1)

    streams[0]?.onopen?.(new Event('open'))
    await vi.waitFor(() => expect(source.getSnapshot().messages.map(m => m.text)).toEqual(['a', 'b']))

    streams[0]?.onmessage?.(new MessageEvent('message', { data: JSON.stringify({ type: 'message', message: message(3, 'c') }) }))
    streams[0]?.onmessage?.(new MessageEvent('message', { data: JSON.stringify({ type: 'message', message: message(9, 'other room', 2) }) }))
    streams[0]?.onmessage?.(new MessageEvent('message', { data: JSON.stringify({ type: 'thinking', room_id: 1, members: ['ju'] }) }))
    streams[0]?.onmessage?.(new MessageEvent('message', { data: JSON.stringify({ type: 'deleted', id: 2, room_id: 1 }) }))
    expect(source.getSnapshot().messages.map(m => m.text)).toEqual(['a', 'c'])
    expect(source.getSnapshot().thinking['1']).toEqual(['ju'])

    unsubscribe()
    expect(closed).toEqual(streams)
  })

  it('reports a missing collab plugin as unavailable and does not open a stream', async () => {
    const { transport, streams } = fakeTransport(() => json(404, { error: 'not found' }))
    const { source } = createChannelSource(transport)
    const unsubscribe = source.subscribe(() => {})
    await vi.waitFor(() => expect(source.getSnapshot().phase).toBe('unavailable'))
    expect(streams).toHaveLength(0)
    unsubscribe()
  })

  it('names the DSH that holds the data instead of calling the service unconfigured (#216)', async () => {
    const holder = { pid: 58278, startedAt: 1_760_000_000_000, dataDir: '/Users/u/.conest-collab', host: 'mac' }
    const { transport, streams } = fakeTransport(url => url === '/collab/api/lock'
      ? json(200, { busy: true, owner: holder })
      : json(404, { error: 'not found' }))
    const { source } = createChannelSource(transport)
    const unsubscribe = source.subscribe(() => {})
    await vi.waitFor(() => expect(source.getSnapshot().phase).toBe('locked'))
    expect(source.getSnapshot().lockHolder).toEqual(holder)
    expect(source.getSnapshot().error).toBeUndefined()
    expect(streams).toHaveLength(0)
    unsubscribe()
  })

  it('keeps the unconfigured reading when the host has no holder record (#216)', async () => {
    // A host without the lock route answers 404 there too, exactly like a service that was
    // never configured: neither case may be reported as "held by another DSH".
    const { transport } = fakeTransport(() => json(404, { error: 'not found' }))
    const { source } = createChannelSource(transport)
    const unsubscribe = source.subscribe(() => {})
    await vi.waitFor(() => expect(source.getSnapshot().phase).toBe('unavailable'))
    expect(source.getSnapshot().lockHolder).toBeUndefined()
    unsubscribe()
  })

  // #216 regression (G哥 2026-11-06): the route said busy with owner null and the panel still
  // showed "configure it in collab.yml". busy alone has to mean "held", holder unknown — and
  // the page still needs the contended data directory so it can say where to look.
  it('reads a busy lock with no holder record as held, keeping the data directory (#216)', async () => {
    const { transport, streams } = fakeTransport(url => url === '/collab/api/lock'
      ? json(200, { busy: true, owner: null, dataDir: '/Users/u/.conest-collab' })
      : json(404, { error: 'not found' }))
    const { source } = createChannelSource(transport)
    const unsubscribe = source.subscribe(() => {})
    await vi.waitFor(() => expect(source.getSnapshot().phase).toBe('locked'))
    expect(source.getSnapshot().lockHolder).toBeUndefined()
    expect(source.getSnapshot().lockDataDir).toBe('/Users/u/.conest-collab')
    expect(source.getSnapshot().lockFree).not.toBe(true)
    expect(streams).toHaveLength(0)
    unsubscribe()
  })

  // #216: the holder quit, so the lock is free — but this page's plugin already refused at
  // start, so the panel asks for a DSH restart rather than naming a process that is gone.
  it('asks for a restart, not a reload, when the lock has become free (#216)', async () => {
    const { transport } = fakeTransport(url => url === '/collab/api/lock'
      ? json(200, { busy: false, free: true })
      : json(404, { error: 'not found' }))
    const { source } = createChannelSource(transport)
    const unsubscribe = source.subscribe(() => {})
    await vi.waitFor(() => expect(source.getSnapshot().phase).toBe('locked'))
    expect(source.getSnapshot().lockFree).toBe(true)
    expect(source.getSnapshot().lockHolder).toBeUndefined()
    unsubscribe()
  })

  it('shows the free lock after an SSE disconnect and automatically recovers when the host returns (#227)', async () => {
    let online = true
    const waits: ReturnType<typeof deferred<void>>[] = []
    const { transport, streams, calls } = fakeTransport(url => {
      if (url === '/collab/api/lock') return json(200, { busy: false, free: true })
      if (!online) return json(404, { error: 'owner offline' })
      if (url === '/collab/api/state') return json(200, state)
      return json(200, { messages: [] })
    })
    transport.delay = () => { const wait = deferred<void>(); waits.push(wait); return wait.promise }
    const { source } = createChannelSource(transport)
    const unsubscribe = source.subscribe(() => {})
    await vi.waitFor(() => expect(streams).toHaveLength(1))
    online = false
    streams[0].onerror?.(new Event('error'))
    await vi.waitFor(() => expect(source.getSnapshot()).toMatchObject({ phase: 'locked', lockFree: true }))
    expect(calls).toContain('GET /collab/api/lock')
    waits[0].resolve()
    await vi.waitFor(() => expect(streams).toHaveLength(2))
    streams[1].onerror?.(new Event('error'))
    await vi.waitFor(() => expect(calls.filter(call => call === 'GET /collab/api/lock')).toHaveLength(2))
    expect(source.getSnapshot()).toMatchObject({ phase: 'locked', lockFree: true })
    online = true
    waits[1].resolve()
    await vi.waitFor(() => expect(streams).toHaveLength(3))
    streams[2].onopen?.(new Event('open'))
    await vi.waitFor(() => expect(source.getSnapshot().phase).toBe('ready'))
    expect(source.getSnapshot().lockFree).toBeUndefined()
    unsubscribe()
  })

  it('ignores a late offline diagnostic after an SSE connection recovers (#227)', async () => {
    let online = true
    const diagnosis = deferred<Response>()
    const wait = deferred<void>()
    const { transport, streams, calls } = fakeTransport(url => {
      if (url === '/collab/api/lock') return diagnosis.promise
      if (!online) return json(404, { error: 'owner offline' })
      if (url === '/collab/api/state') return json(200, state)
      return json(200, { messages: [] })
    })
    transport.delay = () => wait.promise
    const { source } = createChannelSource(transport)
    const unsubscribe = source.subscribe(() => {})
    await vi.waitFor(() => expect(streams).toHaveLength(1))
    online = false
    streams[0].onerror?.(new Event('error'))
    await vi.waitFor(() => expect(calls).toContain('GET /collab/api/lock'))
    online = true
    wait.resolve()
    await vi.waitFor(() => expect(streams).toHaveLength(2))
    streams[1].onopen?.(new Event('open'))
    await vi.waitFor(() => expect(source.getSnapshot().phase).toBe('ready'))
    diagnosis.resolve(json(200, { busy: false, free: true }))
    await setImmediate()
    expect(source.getSnapshot().phase).toBe('ready')
    unsubscribe()
  })

  it('posts with a client key and surfaces the service refusal', async () => {
    let posted: unknown
    const { transport } = fakeTransport((url, init) => {
      if (url === '/collab/api/state') return json(200, { rooms: [{ id: 1, name: 'general' }], members: [], thinking: {} })
      if (init?.method === 'POST') {
        posted = JSON.parse(String(init.body))
        return (posted as { text: string }).text === 'bad' ? json(400, { error: 'message text is empty' }) : json(200, { message: message(5, 'hi') })
      }
      return json(200, { messages: [] })
    })
    const { source, actions } = createChannelSource(transport)
    const unsubscribe = source.subscribe(() => {})
    await vi.waitFor(() => expect(source.getSnapshot().phase).toBe('ready'))
    await actions.send('hi')
    expect(posted).toMatchObject({ text: 'hi', client_key: expect.any(String) })
    expect(source.getSnapshot().messages.map(m => m.text)).toEqual(['hi'])
    await expect(actions.send('bad')).rejects.toThrow('message text is empty')
    unsubscribe()
  })

  it('posts a permission decision and replaces the card with the decided one', async () => {
    const pending = { ...message(7, '需要权限', 1), author_kind: 'bot', card: { kind: 'permission', status: 'pending' } }
    const decided = { ...pending, card: { kind: 'permission', status: 'allow' } }
    let posted: { url: string, body: unknown } | undefined
    const { transport } = fakeTransport((url, init) => {
      if (url === '/collab/api/state') return json(200, { rooms: [{ id: 1, name: 'general' }], members: [], thinking: {} })
      if (init?.method === 'POST') {
        posted = { url, body: JSON.parse(String(init.body)) }
        return (posted.body as { decision: string }).decision === 'deny' ? json(409, { error: 'permission already decided' }) : json(200, { message: decided })
      }
      return json(200, { messages: [pending] })
    })
    const { source, actions } = createChannelSource(transport)
    const unsubscribe = source.subscribe(() => {})
    await vi.waitFor(() => expect(source.getSnapshot().messages).toHaveLength(1))
    await actions.decidePermission(7, 'allow')
    expect(posted).toEqual({ url: '/collab/api/messages/7/permission', body: { decision: 'allow' } })
    expect(source.getSnapshot().messages).toEqual([decided])
    await expect(actions.decidePermission(7, 'deny')).rejects.toThrow('permission already decided')
    expect(source.getSnapshot().messages).toEqual([decided])
    unsubscribe()
  })

  it('edits and withdraws your own message, reporting members that already started (#148)', async () => {
    const mine = message(3, '打错字')
    const edited = { ...mine, text: '改好了', edited_at: 2 }
    const sent: string[] = []
    const { transport } = fakeTransport((url, init) => {
      if (url === '/collab/api/state') return json(200, { rooms: [{ id: 1, name: 'general' }], members: [], thinking: {} })
      if (init?.method === 'PATCH') {
        sent.push(`PATCH ${url} ${String(init.body)}`)
        return JSON.parse(String(init.body)).text === 'x' ? json(403, { error: 'only your own plain messages can be edited' }) : json(200, { message: edited })
      }
      if (init?.method === 'DELETE') { sent.push(`DELETE ${url}`); return json(200, { ok: true, recalled: ['ju'], stopped: ['Qwen'], still_running: ['DeepSeek'] }) }
      return json(200, { messages: [mine, message(4, '别的')] })
    })
    const { source, actions } = createChannelSource(transport)
    const unsubscribe = source.subscribe(() => {})
    await vi.waitFor(() => expect(source.getSnapshot().messages).toHaveLength(2))
    await actions.editMessage(3, '改好了')
    expect(source.getSnapshot().messages[0]).toEqual(edited)
    await expect(actions.editMessage(3, 'x')).rejects.toThrow('only your own plain messages can be edited')
    expect(await actions.withdrawMessage(3)).toEqual({ stopped: ['Qwen'], stillRunning: ['DeepSeek'] })
    expect(source.getSnapshot().messages.map(m => m.id)).toEqual([4])
    expect(sent).toEqual(['PATCH /collab/api/messages/3 {"text":"改好了"}', 'PATCH /collab/api/messages/3 {"text":"x"}', 'DELETE /collab/api/messages/3'])
    unsubscribe()
  })

  it('groups each chat channel with its workspaces; orphans and old services stay top level (#139)', () => {
    const rooms: ChannelRoom[] = [
      { id: 1, name: 'general', kind: 'chat', parent_id: null },
      { id: 2, name: 'dev', kind: 'chat', parent_id: null },
      { id: 3, name: '工作区1', kind: 'workspace', parent_id: 1 },
      { id: 4, name: '工作区1', kind: 'workspace', parent_id: 2 },
      { id: 5, name: '工作区2', kind: 'workspace', parent_id: 1 },
      { id: 6, name: '工作区1', kind: 'workspace', parent_id: 99 },
      { id: 7, name: 'legacy' },
    ]
    expect(groupRooms(rooms).map(r => [r.room.id, r.depth])).toEqual([[1, 0], [3, 1], [5, 1], [2, 0], [4, 1], [6, 0], [7, 0]])
    const split = splitRooms(rooms)
    expect(split.chats.map(r => r.id)).toEqual([1, 2, 7])
    expect(split.workspaces.map(w => [w.room.id, w.parent?.id ?? null])).toEqual([[3, 1], [4, 2], [5, 1], [6, null]])
  })

  it('adds a new chat channel and its 工作区1 to the list, then selects the channel (#139)', async () => {
    let posted = false
    const created = { room: { id: 2, name: 'ops', kind: 'chat', parent_id: null }, workspace: { id: 3, name: '工作区1', kind: 'workspace', parent_id: 2 } }
    const { transport } = fakeTransport((url, init) => {
      if (url === '/collab/api/state') {
        const rooms = [{ id: 1, name: 'general', kind: 'chat', parent_id: null }, ...(posted ? [created.room, created.workspace] : [])]
        return json(200, { me: 'owner', rooms, members: [], thinking: {} })
      }
      if (url === '/collab/api/rooms' && init?.method === 'POST') { posted = true; return json(200, created) }
      return json(200, { messages: [] })
    })
    const { source, actions } = createChannelSource(transport)
    const unsubscribe = source.subscribe(() => {})
    await vi.waitFor(() => expect(source.getSnapshot().phase).toBe('ready'))
    await actions.createRoom('ops')
    expect(source.getSnapshot().rooms.map(r => r.name)).toEqual(['general', 'ops', '工作区1'])
    expect(source.getSnapshot().roomId).toBe(2)
    unsubscribe()
  })

  it('sends reply_to only for a reply and degrades a quote whose original is deleted', async () => {
    const posted: unknown[] = []
    const { transport, streams } = fakeTransport((url, init) => {
      if (url === '/collab/api/state') return json(200, { rooms: [{ id: 1, name: 'general' }], members: [], thinking: {} })
      if (init?.method === 'POST') { posted.push(JSON.parse(String(init.body))); return json(200, { message: message(7, 'r') }) }
      return json(200, { messages: [message(1, 'orig'), { ...message(2, 'reply'), reply_to: { id: 1, author_kind: 'user', author: 'owner', name: '我', text: 'orig' } }] })
    })
    const { source, actions } = createChannelSource(transport)
    const unsubscribe = source.subscribe(() => {})
    await vi.waitFor(() => expect(source.getSnapshot().messages).toHaveLength(2))
    await actions.send('plain')
    await actions.send('re', 1)
    expect(posted[0]).not.toHaveProperty('reply_to')
    expect(posted[1]).toMatchObject({ text: 're', reply_to: 1 })
    streams[0]?.onmessage?.(new MessageEvent('message', { data: JSON.stringify({ type: 'deleted', id: 1, room_id: 1 }) }))
    expect(source.getSnapshot().messages.find(m => m.id === 2)?.reply_to).toEqual({ id: 1, deleted: true })
    unsubscribe()
  })
  it('#144 posts attachments with the message and keeps them for a retry', async () => {
    const posted: unknown[] = []
    let fail = true
    const { transport } = fakeTransport((url, init) => {
      if (url === '/collab/api/state') return json(200, { rooms: [{ id: 1, name: 'general' }], members: [], thinking: {} })
      if (init?.method === 'POST') {
        posted.push(JSON.parse(String(init.body)))
        if (fail) { fail = false; return json(500, { error: 'boom' }) }
        return json(200, { message: message(7, '') })
      }
      return json(200, { messages: [] })
    })
    const { source, actions } = createChannelSource(transport)
    const unsubscribe = source.subscribe(() => {})
    await vi.waitFor(() => expect(source.getSnapshot().roomId).toBe(1))
    const file = { name: 'a.png', mime: 'image/png', data: 'iVBORw==' }
    await expect(actions.send('', undefined, [file])).rejects.toThrow()
    const key = source.getSnapshot().outbox?.[0]?.clientKey ?? (posted[0] as { client_key: string }).client_key
    await actions.retrySend(key)
    expect(posted[0]).toMatchObject({ text: '', attachments: [file] })
    expect(posted[1]).toMatchObject({ client_key: key, attachments: [file] })
    expect(posted[0]).not.toHaveProperty('reply_to')
    unsubscribe()
  })

  it('posts a retry request to /collab/api/messages/:id/retry (#146)', async () => {
    let retriedUrl: string | undefined
    const { transport } = fakeTransport((url, init) => {
      if (url === '/collab/api/state') return json(200, { rooms: [{ id: 1, name: 'general' }], members: [], thinking: {} })
      if (url === '/collab/api/messages/99/retry' && init?.method === 'POST') {
        retriedUrl = url
        return json(200, { ok: true, member_id: 'ds', trigger_id: 1 })
      }
      return json(200, { messages: [] })
    })
    const { source, actions } = createChannelSource(transport)
    const unsubscribe = source.subscribe(() => {})
    await vi.waitFor(() => expect(source.getSnapshot().phase).toBe('ready'))
    await actions.retryMessage(99)
    expect(retriedUrl).toBe('/collab/api/messages/99/retry')
    unsubscribe()
  })
})

describe('messageTooLarge (#144)', () => {
  it('flags a message whose text alone no longer fits the server body cap', async () => {
    const { MAX_MESSAGE_BODY, messageTooLarge } = await import('../src/client/channel-source.ts')
    expect(messageTooLarge('hi', [])).toBe(false)
    expect(messageTooLarge('字'.repeat(MAX_MESSAGE_BODY / 3), [])).toBe(true)
  })
})

describe('textTooLarge (#1445)', () => {
  it('counts characters, the unit the store compares against MAX_TEXT', async () => {
    const { DEFAULT_MAX_TEXT_CHARS, textTooLarge } = await import('../src/client/channel-source.ts')
    // 131072 Chinese characters are ~400 KB of UTF-8, well under MAX_MESSAGE_BODY, so the byte
    // check alone would pass them; the store compares text.length, so one over that is refused.
    expect(DEFAULT_MAX_TEXT_CHARS).toBe(128 * 1024)
    expect(textTooLarge('字'.repeat(DEFAULT_MAX_TEXT_CHARS), DEFAULT_MAX_TEXT_CHARS)).toBe(false)
    expect(textTooLarge('字'.repeat(DEFAULT_MAX_TEXT_CHARS + 1), DEFAULT_MAX_TEXT_CHARS)).toBe(true)
    expect(textTooLarge('字'.repeat(20000), DEFAULT_MAX_TEXT_CHARS)).toBe(false)
  })

  it('reads the cap the service publishes on /collab/api/state', async () => {
    const { transport } = fakeTransport(url => url === '/collab/api/state' ? json(200, { ...state, max_text_chars: 64 }) : json(200, { messages: [] }))
    const { source } = createChannelSource(transport)
    const unsubscribe = source.subscribe(() => {})
    await vi.waitFor(() => expect(source.getSnapshot().phase).toBe('ready'))
    expect(source.getSnapshot().maxTextChars).toBe(64)
    unsubscribe()
  })
})

describe('#197 streamed uploads', () => {
  it('streams the file to its own route, reports progress, and gives back the id the message names', async () => {
    // A transport whose upload reports half, then all of the bytes.
    const upload = vi.fn(async (url: string, body: Blob, onProgress: (sent: number, total: number) => void) => {
      onProgress(body.size / 2, body.size)
      onProgress(body.size, body.size)
      return { status: 201, body: { attachment: { id: 'abc', name: '照片.png', mime: 'image/png', size: body.size } } }
    })
    const { transport } = fakeTransport(url => url === '/collab/api/state' ? json(200, { ...state, max_upload_bytes: 64 * 1024 * 1024 }) : json(200, { messages: [] }))
    transport.upload = upload
    const { source, actions } = createChannelSource(transport)
    const unsubscribe = source.subscribe(() => {})
    await vi.waitFor(() => expect(source.getSnapshot().phase).toBe('ready'))
    expect(source.getSnapshot().maxUploadBytes).toBe(64 * 1024 * 1024)

    const file = new File([new Uint8Array([1, 2, 3])], '照片.png', { type: 'image/png' })
    const seen: number[] = []
    const stored = await actions.uploadAttachment?.(file, (sent, total) => seen.push(sent / total))
    expect(upload).toHaveBeenCalledOnce()
    expect(upload.mock.calls[0]?.[0]).toBe('/collab/api/attachments?name=' + encodeURIComponent('照片.png') + '&mime=image%2Fpng')
    expect(seen).toEqual([0.5, 1])
    expect(stored).toEqual({ id: 'abc', name: '照片.png', mime: 'image/png', size: 3 })
    unsubscribe()
  })

  it('refuses a file over the reported cap without any request, and follows a smaller cap the service reports', async () => {
    const { UploadTooLarge } = await import('../src/client/channel-source.ts')
    const upload = vi.fn(async () => ({ status: 413, body: { error: 'too large', code: 'too-large', max_upload_bytes: 1024 } }))
    const { transport } = fakeTransport(url => url === '/collab/api/state' ? json(200, { ...state, max_upload_bytes: 2048 }) : json(200, { messages: [] }))
    transport.upload = upload
    const { source, actions } = createChannelSource(transport)
    const unsubscribe = source.subscribe(() => {})
    await vi.waitFor(() => expect(source.getSnapshot().phase).toBe('ready'))

    const tooBig = new File([new Uint8Array(4096)], 'big.bin', { type: 'application/octet-stream' })
    await expect(actions.uploadAttachment?.(tooBig)).rejects.toBeInstanceOf(UploadTooLarge)
    expect(upload).not.toHaveBeenCalled()

    // The service's own cap may be smaller than the one /state reported: it wins, and later files check against it.
    const allowed = new File([new Uint8Array(1500)], 'edge.bin', { type: 'application/octet-stream' })
    const failure = await actions.uploadAttachment?.(allowed).catch((error: unknown) => error)
    expect(failure).toBeInstanceOf(UploadTooLarge)
    expect((failure as InstanceType<typeof UploadTooLarge>).limit).toBe(1024)
    expect((failure as InstanceType<typeof UploadTooLarge>).fileName).toBe('edge.bin')
    await expect(actions.uploadAttachment?.(new File([new Uint8Array(2000)], 'later.bin'))).rejects.toBeInstanceOf(UploadTooLarge)
    unsubscribe()
  })

  it('posts the attachment ids on the message, never the bytes', async () => {
    const bodies: string[] = []
    const { transport } = fakeTransport((url, init) => {
      if (url === '/collab/api/state') return json(200, { ...state, max_upload_bytes: 1024 * 1024 })
      if (url === '/collab/api/rooms/1/messages') {
        bodies.push(String(init?.body))
        return json(200, { message: message(9, '带文件') })
      }
      return json(200, { messages: [] })
    })
    transport.upload = async (url: string, body: Blob) => ({ status: 201, body: { attachment: { id: 'aaaa-bbbb', name: 'run.log', mime: 'text/plain', size: body.size } } })
    const { source, actions } = createChannelSource(transport)
    const unsubscribe = source.subscribe(() => {})
    await vi.waitFor(() => expect(source.getSnapshot().phase).toBe('ready'))

    const stored = await actions.uploadAttachment?.(new File([new Uint8Array([1, 2, 3])], 'run.log', { type: 'text/plain' }))
    await actions.send('带文件', undefined, stored === undefined ? [] : [stored])
    expect(JSON.parse(bodies[0] ?? '{}')).toMatchObject({ text: '带文件', attachments: [{ id: 'aaaa-bbbb', name: 'run.log', mime: 'text/plain', size: 3 }] })
    expect(bodies[0]).not.toContain('data')
    unsubscribe()
  })
})

it('#2404 re-reads the whole board when the bridge says its board changed in this channel', async () => {
  const task = (id: number) => ({ id, room_id: 1, parent_task: null, title: `t${id}`, owner: 'ds', owner_name: 'DS', created_by: '', created_by_name: '',
    status: 'accepted', next_check_at: null, assign_msg_id: null, result_msg_id: null, note: null, created_at: 1, updated_at: 1, returned_at: null })
  let board = [task(1), task(2)]
  const { transport, streams, calls } = fakeTransport((url) => {
    if (url === '/collab/api/state') return json(200, state)
    if (url === '/collab/api/rooms/1/tasks') return json(200, { chat_id: 1, tasks: board })
    return json(200, { messages: [] })
  })
  const { source } = createChannelSource(transport)
  const unsubscribe = source.subscribe(() => {})
  await vi.waitFor(() => expect(source.getSnapshot().tasks?.map(t => t.id)).toEqual([2, 1]))
  const reads = () => calls.filter(c => c === 'GET /collab/api/rooms/1/tasks').length
  const before = reads()
  const send = (event: unknown) => streams[0]?.onmessage?.(new MessageEvent('message', { data: JSON.stringify(event) }))
  send({ type: 'board', room_id: 2 })
  await setImmediate()
  expect(reads()).toBe(before)
  board = [task(3), task(2)]
  send({ type: 'board', room_id: 1 })
  // Item 1 left the bridge board: a whole re-read drops it instead of merging it back.
  await vi.waitFor(() => expect(source.getSnapshot().tasks?.map(t => t.id)).toEqual([3, 2]))
  unsubscribe()
})

it('#3253 re-reads the board by itself while it is shown, so a missed board event cannot leave an old row', async () => {
  vi.useFakeTimers()
  try {
    const task = (id: number) => ({ id, room_id: 1, parent_task: null, title: `t${id}`, owner: 'ds', owner_name: 'DS', created_by: '', created_by_name: '',
      status: 'accepted', next_check_at: null, assign_msg_id: null, result_msg_id: null, note: null, created_at: 1, updated_at: 1, returned_at: null })
    let board = [task(1), task(2)]
    const { transport, calls } = fakeTransport((url) => {
      if (url === '/collab/api/state') return json(200, state)
      if (url === '/collab/api/rooms/1/tasks') return json(200, { chat_id: 1, tasks: board })
      return json(200, { messages: [] })
    })
    const { source } = createChannelSource(transport)
    const unsubscribe = source.subscribe(() => {})
    await vi.advanceTimersByTimeAsync(0)
    expect(source.getSnapshot().tasks?.map(t => t.id)).toEqual([2, 1])
    const reads = () => calls.filter(c => c === 'GET /collab/api/rooms/1/tasks').length
    const before = reads()
    // No board event at all: the task was archived while the page was asleep. The timed re-read drops it.
    board = [task(2)]
    await vi.advanceTimersByTimeAsync(5_000)
    expect(reads()).toBeGreaterThan(before)
    expect(source.getSnapshot().tasks?.map(t => t.id)).toEqual([2])
    // Closing the page stops the fallback: no more reads after the last subscriber leaves.
    unsubscribe()
    const closed = reads()
    await vi.advanceTimersByTimeAsync(15_000)
    expect(reads()).toBe(closed)
  } finally {
    vi.useRealTimers()
  }
})

it('#2404 reads guest, guests, joins, local and me from state; accounts/joins/guests events update them', async () => {
  const { transport, streams } = fakeTransport((url) => {
    if (url === '/collab/api/state') return json(200, { ...state, guest: false, guests: [{ id: 'g1', name: '小明', kind: 'human', online: true }], joins: [{ id: 'j1', name: '小红' }], local: true, me: 'owner' })
    return json(200, { messages: [], tasks: [] })
  })
  const { source } = createChannelSource(transport)
  const unsubscribe = source.subscribe(() => {})
  await vi.waitFor(() => expect(source.getSnapshot().joins).toEqual([{ id: 'j1', name: '小红' }]))
  const snap = source.getSnapshot()
  expect([snap.guest, snap.local, snap.me, snap.guests?.map(g => g.id)]).toEqual([false, true, 'owner', ['g1']])
  const tick = snap.accountsTick ?? 0
  const send = (event: unknown) => streams[0]?.onmessage?.(new MessageEvent('message', { data: JSON.stringify(event) }))
  send({ type: 'accounts' })
  send({ type: 'joins', joins: [] })
  send({ type: 'guests', guests: [] })
  await vi.waitFor(() => expect(source.getSnapshot().accountsTick).toBe(tick + 1))
  expect(source.getSnapshot().joins).toEqual([])
  expect(source.getSnapshot().guests).toEqual([])
  unsubscribe()
})

it('#2404 account, quota, join and inbox actions call the old page\'s endpoints', async () => {
  const seen: string[] = []
  const { transport } = fakeTransport((url, init) => {
    seen.push(`${init?.method ?? 'GET'} ${url} ${typeof init?.body === 'string' ? init.body : ''}`.trim())
    if (url === '/collab/api/accounts') return json(200, { clis: [{ cli: 'codex', label: 'Codex', accounts: [], active: null }] })
    if (url === '/collab/api/members/cx/quota') return json(200, { quota: { windows: [{ name: '5h', remaining_percent: 40 }] } })
    if (url === '/collab/panel/api/v1/team/inbox') return json(200, { data: { items: [1, 2] } })
    return json(200, {})
  })
  const { actions } = createChannelSource(transport)
  expect((await actions.listAccounts!()).map(c => c.cli)).toEqual(['codex'])
  await actions.selectAccount!('codex', null)
  await actions.addAccount!('codex', 3)
  expect(await actions.memberQuota!('cx')).toEqual({ windows: [{ name: '5h', remaining_percent: 40 }] })
  await actions.decideJoin!('j1', true)
  expect(await actions.inboxCount!()).toBe(2)
  expect(seen).toEqual(expect.arrayContaining([
    'POST /collab/api/accounts/select {"cli":"codex","id":null}',
    'POST /collab/api/accounts/add {"cli":"codex","room_id":3}',
    'POST /collab/api/pair/joins/j1 {"approve":true}',
  ]))
  const { actions: down } = createChannelSource(fakeTransport(() => json(401, { error: 'no' })).transport)
  expect(await down.inboxCount!()).toBe(0)
})

it('inbox badge count comes from the server and never counts accepted results', async () => {
  const { transport } = fakeTransport((url) => {
    if (url === '/collab/panel/api/v1/team/inbox') return json(200, { data: { badge_count: 1, items: [{ kind: 'ask' }, { kind: 'result' }] } })
    return json(200, {})
  })
  const { actions } = createChannelSource(transport)
  expect(await actions.inboxCount!()).toBe(1)
  const { transport: legacy } = fakeTransport((url) => {
    if (url === '/collab/panel/api/v1/team/inbox') return json(200, { data: { items: [{ kind: 'result' }, { kind: 'exception' }] } })
    return json(200, {})
  })
  const { actions: legacyActions } = createChannelSource(legacy)
  expect(await legacyActions.inboxCount!()).toBe(1)
})
