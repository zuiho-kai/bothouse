// @vitest-environment jsdom
// #2751, #2818: one header tag shows a channel's folder and its members' access; its dialog changes the folders.
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import type { ComponentProps } from 'react'
import { FolderDialog, FolderLine, FolderTag, folderName } from '../src/client/FolderControls.tsx'
import { ServiceError, type RoomFolders } from '../src/client/channel-source.ts'
import { zh } from '../src/client/locales.ts'

afterEach(() => { cleanup(); vi.restoreAllMocks() })

const t = ((key: keyof typeof zh, values?: Record<string, unknown>) =>
  zh[key].replace(/\{(\w+)\}/g, (_, name: string) => String(values?.[name] ?? ''))) as ComponentProps<typeof FolderTag>['t']

const unset: RoomFolders = { workspace_path: '/home/me', extra_paths: [], folder_set: false, shared_with: [] }
const bound: RoomFolders = {
  workspace_path: '/work/proj', extra_paths: ['/work/docs', '/work/lib'], folder_set: true, shared_with: ['design'],
  access: { level: 'full', members: [{ id: 'cc', name: 'Claude', mode: 'bypassPermissions', level: 'full', source: 'default' }] },
}

function actions() {
  return {
    setRoomFolders: vi.fn(async (_id: number, change: { workspace_path?: string | null; extra_paths?: readonly string[] }) => ({
      ...bound, workspace_path: change.workspace_path ?? '', extra_paths: change.extra_paths ?? [], folder_set: Boolean(change.workspace_path),
    })),
    pickFolder: vi.fn(async (): Promise<{ path?: string; cancelled?: boolean }> => ({ cancelled: true })),
    listFolders: vi.fn(async (path?: string) => ({ path: path ?? '/home/me', parent: '/home', home: '/home/me', dirs: [{ name: 'proj', path: '/home/me/proj' }] })),
    recentFolders: vi.fn(async () => [{ path: '/work/proj', name: 'proj', rooms: ['general'] }]),
  }
}

describe('folder tag', () => {
  it('names the folder, counts extras and shows the access level in one button', () => {
    const onOpen = vi.fn()
    render(<FolderTag folders={bound} t={t} onOpen={onOpen} />)
    const tag = screen.getByRole('button')
    expect(tag.textContent).toBe('proj+2完全访问')
    fireEvent.click(tag)
    expect(onOpen).toHaveBeenCalledOnce()
  })

  it('says 选择文件夹 when no folder is chosen', () => {
    render(<FolderTag folders={unset} t={t} onOpen={() => {}} />)
    expect(screen.getByRole('button', { name: /选择文件夹/ })).toBeTruthy()
  })

  it('in a workspace is plain text: the folder name, path and channel on hover, nothing for an unset folder', () => {
    const { container, rerender } = render(<FolderLine folders={bound} channel="general" t={t} />)
    expect(screen.queryByRole('button')).toBeNull()
    expect(container.textContent).toBe('proj')
    expect(container.firstElementChild?.getAttribute('title')).toContain(bound.workspace_path)
    expect(container.firstElementChild?.getAttribute('title')).toContain('#general')
    rerender(<FolderLine folders={unset} channel="general" t={t} />)
    expect(container.textContent).toBe('')
  })

  it('takes the last part of a path', () => {
    expect(folderName('/Users/me/proj/')).toBe('proj')
    expect(folderName('C:\\Users\\me\\code')).toBe('code')
  })
})

const switchable: RoomFolders = {
  ...bound, shared_with: [],
  access: { level: 'ask', choice: 'ask', fence: 'half', members: [{ id: 'cc', name: 'Claude', mode: 'default', level: 'ask', source: 'channel', fence: 'half', switchable: true }] },
}

describe('access levels (#2841)', () => {
  it('the tag shows the weakest fence below full access, and none at full access or without a folder', () => {
    const { rerender } = render(<FolderTag folders={switchable} t={t} onOpen={() => {}} />)
    expect(screen.getByRole('button').textContent).toBe('proj+2需批准' + zh.fenceTagHalf)
    rerender(<FolderTag folders={bound} t={t} onOpen={() => {}} />)
    expect(screen.getByRole('button').textContent).toBe('proj+2完全访问')
    rerender(<FolderTag folders={{ ...switchable, folder_set: false }} t={t} onOpen={() => {}} />)
    expect(screen.getByRole('button').textContent).not.toContain(zh.fenceTagHalf)
  })

  it('a member the bridge cannot switch is marked, keeps its own level, and a missing fence claims nothing', async () => {
    const mixed = { ...switchable, access: { ...switchable.access!, members: [
      switchable.access!.members[0]!,
      { id: 'ds', name: 'Deep', mode: 'yolo', level: 'full' as const, source: 'config' as const, fence: 'off' as const, switchable: false },
      { id: 'zz', name: 'Zed', mode: 'default', level: 'ask' as const, source: 'config' as const, switchable: true },
    ] } }
    await act(async () => { render(<FolderDialog roomId={3} folders={mixed} actions={{ ...actions(), setRoomAccess: vi.fn() }} t={t} onClose={() => {}} onSaved={() => {}} />) })
    expect(screen.getByRole('radio', { name: '需批准' }).getAttribute('aria-checked')).toBe('true')
    expect(screen.getAllByText(zh.accessFixed).length).toBe(1)
    expect(screen.getAllByText(zh.fenceOff).length).toBe(1)
    expect(screen.getAllByText(zh.fenceHalf).length).toBeGreaterThan(0)
  })

  it('with a channel pick, tag and dialog describe the pick, and members freer than it are named (#2841)', async () => {
    const ds = { id: 'ds', name: 'Deep', mode: 'yolo', level: 'full' as const, source: 'default' as const, switchable: false }
    const picked = { ...switchable, access: { level: 'full' as const, choice: 'ask' as const, fence: 'half' as const, members: [switchable.access!.members[0]!, ds] } }
    render(<FolderTag folders={picked} t={t} onOpen={() => {}} />)
    const tag = screen.getByRole('button')
    expect(tag.textContent).toBe('proj+2需批准' + zh.fenceTagHalf + zh.accessExcept)
    expect(tag.getAttribute('title')).toContain('Deep: 完全访问')
    cleanup()
    const a = { ...actions(), setRoomAccess: vi.fn() }
    await act(async () => { render(<FolderDialog roomId={3} folders={picked} actions={a} t={t} onClose={() => {}} onSaved={() => {}} />) })
    expect(screen.getByRole('radio', { name: '需批准' }).getAttribute('aria-checked')).toBe('true')
    expect(screen.getAllByText(zh.accessAskHint).length).toBe(1)
    expect(screen.queryByText(zh.accessFullHint)).toBeNull()
    expect(screen.getAllByText(zh.fenceHalf).length).toBeGreaterThan(0)
  })

  it('without a channel pick the tag keeps showing the freest member and no exception mark', () => {
    const none = { ...switchable, access: { ...switchable.access!, level: 'full' as const, choice: null, fence: undefined } }
    render(<FolderTag folders={none} t={t} onOpen={() => {}} />)
    expect(screen.getByRole('button').textContent).toBe('proj+2完全访问')
  })

  it('the dialog switches the channel with a four-segment control and shows the fence', async () => {
    const a = { ...actions(), setRoomAccess: vi.fn(async () => ({ ...switchable, access: { ...switchable.access!, level: 'edit' as const, choice: 'edit' as const } })) }
    const onSaved = vi.fn()
    await act(async () => { render(<FolderDialog roomId={3} folders={switchable} actions={a} t={t} onClose={() => {}} onSaved={onSaved} />) })
    const group = screen.getByRole('radiogroup', { name: zh.accessGroupLabel })
    expect([...group.querySelectorAll('[role="radio"]')].map(b => b.textContent)).toEqual(['只读', '需批准', '自动编辑', '完全访问'])
    expect(screen.getByRole('radio', { name: '需批准' }).getAttribute('aria-checked')).toBe('true')
    expect(screen.getAllByText(zh.fenceHalf).length).toBeGreaterThan(0)
    await act(async () => { fireEvent.click(screen.getByRole('radio', { name: '自动编辑' })) })
    expect(a.setRoomAccess).toHaveBeenCalledWith(3, { level: 'edit' })
    expect(onSaved).toHaveBeenCalled()
  })

  it('an older service (no switchable members) shows the level without the control', async () => {
    const a = { ...actions(), setRoomAccess: vi.fn() }
    await act(async () => { render(<FolderDialog roomId={3} folders={bound} actions={a} t={t} onClose={() => {}} onSaved={() => {}} />) })
    expect(screen.queryByRole('radiogroup')).toBeNull()
    expect(screen.getByText(zh.accessFullHint)).toBeTruthy()
  })
})

describe('folder dialog', () => {
  it('asks a new channel for its folder, stays open after saving a recent one, and closes on 完成', async () => {
    const a = actions(); const onClose = vi.fn()
    const props = { roomId: 7, folders: unset, asking: true, actions: a, t, onClose, onSaved: vi.fn() }
    let view!: ReturnType<typeof render>
    await act(async () => { view = render(<FolderDialog {...props} />) })
    expect(screen.getByRole('heading', { name: zh.folderAskTitle })).toBeTruthy()
    expect(screen.getByRole('button', { name: zh.folderSkip })).toBeTruthy()
    await act(async () => { fireEvent.click(screen.getByRole('button', { name: /proj/ })) })
    expect(a.setRoomFolders).toHaveBeenCalledWith(7, { workspace_path: '/work/proj', extra_paths: [] })
    expect(onClose).not.toHaveBeenCalled()
    view.rerender(<FolderDialog {...props} folders={{ ...unset, folder_set: true, workspace_path: '/work/proj' }} />)
    fireEvent.click(screen.getByRole('button', { name: zh.folderDone }))
    expect(onClose).toHaveBeenCalledOnce()
  })

  it('暂不选择 closes without saving', async () => {
    const a = actions(); const onClose = vi.fn()
    await act(async () => { render(<FolderDialog roomId={7} folders={unset} asking actions={a} t={t} onClose={onClose} onSaved={() => {}} />) })
    fireEvent.click(screen.getByRole('button', { name: zh.folderSkip }))
    expect(onClose).toHaveBeenCalled()
    expect(a.setRoomFolders).not.toHaveBeenCalled()
  })

  it('the empty main folder is one button that opens the computer\'s own dialog', async () => {
    const a = actions(); const onSaved = vi.fn(); const onClose = vi.fn()
    a.pickFolder.mockResolvedValueOnce({ path: '/work/new' })
    await act(async () => { render(<FolderDialog roomId={7} folders={unset} actions={a} t={t} onClose={onClose} onSaved={onSaved} />) })
    expect(screen.queryByText(zh.folderExtraTitle)).toBeNull()
    await act(async () => { fireEvent.click(screen.getByRole('button', { name: new RegExp(zh.folderChoose) })) })
    expect(a.setRoomFolders).toHaveBeenCalledWith(7, { workspace_path: '/work/new', extra_paths: [] })
    expect(onSaved).toHaveBeenCalled()
    expect(onClose).not.toHaveBeenCalled()
  })

  it('falls back to browsing when the native dialog is not available here', async () => {
    const a = actions()
    a.pickFolder.mockRejectedValueOnce(new ServiceError(403, '只能在这台电脑上弹出选文件夹的窗口', 'not-local'))
    await act(async () => { render(<FolderDialog roomId={7} folders={unset} asking actions={a} t={t} onClose={() => {}} onSaved={() => {}} />) })
    await act(async () => { fireEvent.click(screen.getByRole('button', { name: new RegExp(zh.folderChoose) })) })
    expect(a.listFolders).toHaveBeenCalled()
    await act(async () => { fireEvent.click(screen.getByRole('button', { name: /proj/ })) })
    expect(a.listFolders).toHaveBeenLastCalledWith('/home/me/proj')
    await act(async () => { fireEvent.click(screen.getByRole('button', { name: zh.folderUseThis })) })
    expect(a.setRoomFolders).toHaveBeenCalledWith(7, { workspace_path: '/home/me/proj', extra_paths: [] })
  })

  it('shows name and path of each folder, the access level, and full access has no fence', async () => {
    const a = actions()
    await act(async () => { render(<FolderDialog roomId={3} folders={bound} actions={a} t={t} onClose={() => {}} onSaved={() => {}} />) })
    expect(screen.getByText('/work/proj')).toBeTruthy()
    expect(screen.getByText('docs')).toBeTruthy()
    expect(screen.getByText(zh.accessFullHint)).toBeTruthy()
    expect(screen.getAllByText(zh.fenceOff).length).toBeGreaterThan(0)
    expect(screen.getByText('Claude')).toBeTruthy()
    expect(screen.getByText(t('folderShared', { rooms: '#design' }))).toBeTruthy()
  })

  it('adds an extra folder and removes one, each saved at once', async () => {
    const a = actions()
    a.pickFolder.mockResolvedValueOnce({ path: '/work/more' })
    await act(async () => { render(<FolderDialog roomId={3} folders={bound} actions={a} t={t} onClose={() => {}} onSaved={() => {}} />) })
    await act(async () => { fireEvent.click(screen.getByRole('button', { name: zh.folderAddExtra })) })
    expect(a.setRoomFolders).toHaveBeenLastCalledWith(3, { workspace_path: '/work/proj', extra_paths: ['/work/docs', '/work/lib', '/work/more'] })
    await act(async () => { fireEvent.click(screen.getAllByRole('button', { name: zh.folderRemove })[1]!) })
    expect(a.setRoomFolders).toHaveBeenLastCalledWith(3, { workspace_path: '/work/proj', extra_paths: ['/work/lib'] })
  })

  it('removing the main folder drops the extras too and notes when full access reverts', async () => {
    const a = actions()
    a.setRoomFolders.mockResolvedValueOnce({
      ...unset,
      access: { level: 'readonly', choice: 'readonly', members: [{ id: 'cc', name: 'Claude', mode: 'plan', level: 'readonly', source: 'channel', switchable: true }] },
    })
    await act(async () => { render(<FolderDialog roomId={3} folders={bound} actions={a} t={t} onClose={() => {}} onSaved={() => {}} />) })
    await act(async () => { fireEvent.click(screen.getAllByRole('button', { name: zh.folderRemove })[0]!) })
    expect(a.setRoomFolders).toHaveBeenLastCalledWith(3, { workspace_path: null })
    expect(screen.getByRole('status').textContent).toBe(zh.folderRemovedFullDowngraded)
  })

  it('notes full access was revoked rather than read only when another channel level remains', async () => {
    const mixed: RoomFolders = {
      ...bound,
      access: { level: 'full', choice: null, members: [{ id: 'cc', name: 'Claude', mode: 'bypassPermissions', level: 'full', source: 'member', switchable: true }] },
    }
    const a = actions()
    a.setRoomFolders.mockResolvedValueOnce({
      ...unset,
      access: { level: 'edit', choice: 'edit', members: [{ id: 'cc', name: 'Claude', mode: 'acceptEdits', level: 'edit', source: 'channel', switchable: true }] },
    })
    await act(async () => { render(<FolderDialog roomId={3} folders={mixed} actions={a} t={t} onClose={() => {}} onSaved={() => {}} />) })
    await act(async () => { fireEvent.click(screen.getAllByRole('button', { name: zh.folderRemove })[0]!) })
    expect(screen.getByRole('status').textContent).toBe(zh.folderRemovedFullCleared)
  })

  it('notes full access was revoked rather than read only when a fixed full member remains', async () => {
    const withFixedFull: RoomFolders = {
      ...bound,
      access: {
        level: 'full',
        choice: 'full',
        members: [
          { id: 'cc', name: 'Claude', mode: 'bypassPermissions', level: 'full', source: 'channel', switchable: true },
          { id: 'ds', name: 'Deep', mode: 'yolo', level: 'full', source: 'config', switchable: false },
        ],
      },
    }
    const a = actions()
    a.setRoomFolders.mockResolvedValueOnce({
      ...unset,
      access: {
        level: 'full',
        choice: 'readonly',
        members: [
          { id: 'cc', name: 'Claude', mode: 'plan', level: 'readonly', source: 'channel', switchable: true },
          { id: 'ds', name: 'Deep', mode: 'yolo', level: 'full', source: 'config', switchable: false },
        ],
      },
    })
    await act(async () => { render(<FolderDialog roomId={3} folders={withFixedFull} actions={a} t={t} onClose={() => {}} onSaved={() => {}} />) })
    await act(async () => { fireEvent.click(screen.getAllByRole('button', { name: zh.folderRemove })[0]!) })
    expect(screen.getByRole('status').textContent).toBe(zh.folderRemovedFullCleared)
  })

  it('shows the service refusal in its own words', async () => {
    const a = actions()
    a.setRoomFolders.mockRejectedValueOnce(new ServiceError(400, '这是成员 Claude 自己的目录，里面放着它的人设和规则，不能当频道文件夹', 'invalid'))
    await act(async () => { render(<FolderDialog roomId={3} folders={bound} actions={a} t={t} onClose={() => {}} onSaved={() => {}} />) })
    await act(async () => { fireEvent.click(screen.getAllByRole('button', { name: zh.folderRemove })[1]!) })
    expect(screen.getByRole('alert').textContent).toContain('自己的目录')
  })
})

it('chains picking a folder into enabling full access in one click', async () => {
  const folders: RoomFolders = { ...unset, access: { level: 'readonly', choice: 'readonly', members: [{ id: 'cc', name: 'Claude', mode: 'plan', level: 'readonly', source: 'channel', switchable: true }] } }
  const boundReadonly: RoomFolders = { ...folders, folder_set: true, workspace_path: '/project' }
  const boundFull: RoomFolders = { ...boundReadonly, access: { ...folders.access!, level: 'full', choice: 'full', members: [{ ...folders.access!.members[0]!, level: 'full' }] } }
  const a = actions()
  let resolveFolders!: (value: RoomFolders) => void
  const setRoomFolders = vi.fn(() => new Promise<RoomFolders>(resolve => { resolveFolders = resolve }))
  const setRoomAccess = vi.fn(async () => boundFull)
  const onSaved = vi.fn()
  const props = { roomId: 1, folders, actions: { ...a, setRoomFolders, setRoomAccess }, t, onClose: vi.fn(), onSaved }
  await act(async () => { render(<FolderDialog {...props} />) })
  const fullButton = screen.getByRole('radio', { name: '完全访问' }) as HTMLButtonElement
  expect(fullButton.disabled).toBe(false)
  expect(screen.getByText(zh.accessChooseFolderAction)).toBeTruthy()

  // Cancelling the native picker leaves access unchanged and explains why.
  a.pickFolder.mockResolvedValueOnce({ cancelled: true })
  await act(async () => { fireEvent.click(fullButton) })
  expect(a.pickFolder).toHaveBeenCalledTimes(1)
  expect(setRoomFolders).not.toHaveBeenCalled()
  expect(setRoomAccess).not.toHaveBeenCalled()
  expect(screen.getByRole('status').textContent).toBe(zh.accessFullCancelled)

  // Picking a folder waits for the folder save to finish before enabling full access.
  a.pickFolder.mockResolvedValueOnce({ path: '/project' })
  await act(async () => { fireEvent.click(fullButton) })
  expect(setRoomFolders).toHaveBeenCalledWith(1, { workspace_path: '/project', extra_paths: [] })
  expect(setRoomAccess).not.toHaveBeenCalled()
  await act(async () => { resolveFolders(boundReadonly) })
  expect(setRoomAccess).toHaveBeenCalledWith(1, { level: 'full' })
  expect(onSaved.mock.calls.map(call => call[0])).toEqual([boundReadonly, boundFull])
})

it('chains the in-page folder browser into full access when the native dialog is unavailable', async () => {
  const folders: RoomFolders = { ...unset, access: { level: 'readonly', choice: 'readonly', members: [{ id: 'cc', name: 'Claude', mode: 'plan', level: 'readonly', source: 'channel', switchable: true }] } }
  const a = actions()
  const setRoomAccess = vi.fn(async () => ({ ...folders, folder_set: true, workspace_path: '/home/me', access: { ...folders.access!, level: 'full' as const, choice: 'full' as const } }))
  a.pickFolder.mockRejectedValueOnce(new ServiceError(403, '只能在这台电脑上弹出选文件夹的窗口', 'not-local'))
  await act(async () => { render(<FolderDialog roomId={2} folders={folders} actions={{ ...a, setRoomAccess }} t={t} onClose={vi.fn()} onSaved={vi.fn()} />) })
  await act(async () => { fireEvent.click(screen.getByRole('radio', { name: '完全访问' })) })
  await act(async () => { fireEvent.click(screen.getByRole('button', { name: zh.cancel })) })
  expect(a.setRoomFolders).not.toHaveBeenCalled()
  expect(setRoomAccess).not.toHaveBeenCalled()
  expect(screen.getByRole('status').textContent).toBe(zh.accessFullCancelled)

  a.pickFolder.mockRejectedValueOnce(new ServiceError(403, '只能在这台电脑上弹出选文件夹的窗口', 'not-local'))
  await act(async () => { fireEvent.click(screen.getByRole('radio', { name: '完全访问' })) })
  await act(async () => { fireEvent.click(screen.getByRole('button', { name: zh.folderUseThis })) })
  expect(a.setRoomFolders).toHaveBeenCalledWith(2, { workspace_path: '/home/me', extra_paths: [] })
  expect(setRoomAccess).toHaveBeenCalledWith(2, { level: 'full' })
})

it('keeps the folder saved when enabling full access fails, and skips full access when folder save fails', async () => {
  const folders: RoomFolders = { ...unset, access: { level: 'readonly', choice: 'readonly', members: [{ id: 'cc', name: 'Claude', mode: 'plan', level: 'readonly', source: 'channel', switchable: true }] } }
  const boundReadonly: RoomFolders = { ...folders, folder_set: true, workspace_path: '/project' }
  const a = actions()
  const onSaved = vi.fn()
  const setRoomAccess = vi.fn(async () => { throw new ServiceError(400, '切换失败', 'invalid') })
  await act(async () => { render(<FolderDialog roomId={1} folders={folders} actions={{ ...a, setRoomAccess }} t={t} onClose={vi.fn()} onSaved={onSaved} />) })

  a.pickFolder.mockResolvedValueOnce({ path: '/forbidden' })
  a.setRoomFolders.mockRejectedValueOnce(new ServiceError(400, '不能当频道文件夹', 'invalid'))
  await act(async () => { fireEvent.click(screen.getByRole('radio', { name: '完全访问' })) })
  expect(setRoomAccess).not.toHaveBeenCalled()
  expect(screen.getByRole('alert').textContent).toBe('不能当频道文件夹')

  a.pickFolder.mockResolvedValueOnce({ path: '/project' })
  a.setRoomFolders.mockResolvedValueOnce(boundReadonly)
  await act(async () => { fireEvent.click(screen.getByRole('radio', { name: '完全访问' })) })
  expect(onSaved).toHaveBeenCalledWith(boundReadonly)
  expect(setRoomAccess).toHaveBeenCalledWith(1, { level: 'full' })
  expect(screen.getByRole('alert').textContent).toBe('切换失败')
})
