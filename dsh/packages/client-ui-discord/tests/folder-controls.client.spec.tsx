// @vitest-environment jsdom
// #2751: the header shows which folder a channel works in and how freely its members change files.
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import type { ComponentProps } from 'react'
import { FolderDialog, FolderTags, folderName } from '../src/client/FolderControls.tsx'
import { ServiceError, type RoomFolders } from '../src/client/channel-source.ts'
import { zh } from '../src/client/locales.ts'

afterEach(() => { cleanup(); vi.restoreAllMocks() })

const t = ((key: keyof typeof zh, values?: Record<string, unknown>) =>
  zh[key].replace(/\{(\w+)\}/g, (_, name: string) => String(values?.[name] ?? ''))) as ComponentProps<typeof FolderTags>['t']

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

describe('folder tags', () => {
  it('names the folder, counts extras, warns about full access and other channels', () => {
    render(<FolderTags folders={bound} t={t} onOpen={() => {}} />)
    expect(screen.getByText('proj')).toBeTruthy()
    expect(screen.getByText('+2 个附加')).toBeTruthy()
    const access = screen.getByRole('button', { name: /完全访问/ })
    fireEvent.click(access)
    expect(screen.getByText(zh.accessFullHint)).toBeTruthy()
    expect(screen.getByText('Claude')).toBeTruthy()
    expect(screen.getByText('这个文件夹还有 #design 频道在用')).toBeTruthy()
  })

  it('shows a clickable 未选文件夹 when no folder is chosen', () => {
    const onOpen = vi.fn()
    render(<FolderTags folders={unset} t={t} onOpen={onOpen} />)
    fireEvent.click(screen.getByRole('button', { name: /未选文件夹/ }))
    expect(onOpen).toHaveBeenCalledOnce()
    expect(screen.queryByText(/频道在用/)).toBeNull()
  })

  it('takes the last part of a path', () => {
    expect(folderName('/Users/me/proj/')).toBe('proj')
    expect(folderName('C:\\Users\\me\\code')).toBe('code')
  })
})

describe('folder dialog', () => {
  it('asks a new channel for its folder and saves a recent one at once', async () => {
    const a = actions(); const onClose = vi.fn()
    render(<FolderDialog roomId={7} folders={unset} asking actions={a} t={t} onClose={onClose} onSaved={() => {}} />)
    expect(screen.getByRole('heading', { name: zh.folderAskTitle })).toBeTruthy()
    await act(async () => { fireEvent.click(screen.getByRole('button', { name: zh.folderRecent })) })
    await act(async () => { fireEvent.click(screen.getByRole('button', { name: /proj/ })) })
    expect(a.setRoomFolders).toHaveBeenCalledWith(7, { workspace_path: '/work/proj', extra_paths: [] })
    expect(onClose).toHaveBeenCalled()
  })

  it('先不选 closes without saving', () => {
    const a = actions(); const onClose = vi.fn()
    render(<FolderDialog roomId={7} folders={unset} asking actions={a} t={t} onClose={onClose} onSaved={() => {}} />)
    fireEvent.click(screen.getByRole('button', { name: zh.folderSkip }))
    expect(onClose).toHaveBeenCalled()
    expect(a.setRoomFolders).not.toHaveBeenCalled()
  })

  it('falls back to browsing when the native dialog is not available here', async () => {
    const a = actions()
    a.pickFolder.mockRejectedValueOnce(new ServiceError(403, '只能在这台电脑上弹出选文件夹的窗口', 'not-local'))
    render(<FolderDialog roomId={7} folders={unset} asking actions={a} t={t} onClose={() => {}} onSaved={() => {}} />)
    await act(async () => { fireEvent.click(screen.getByRole('button', { name: zh.folderPickLocal })) })
    expect(a.listFolders).toHaveBeenCalled()
    await act(async () => { fireEvent.click(screen.getByRole('button', { name: /proj/ })) })
    expect(a.listFolders).toHaveBeenLastCalledWith('/home/me/proj')
    await act(async () => { fireEvent.click(screen.getByRole('button', { name: zh.folderUseThis })) })
    expect(a.setRoomFolders).toHaveBeenCalledWith(7, { workspace_path: '/home/me/proj', extra_paths: [] })
  })

  it('removes an extra folder and saves the rest', async () => {
    const a = actions()
    render(<FolderDialog roomId={3} folders={bound} actions={a} t={t} onClose={() => {}} onSaved={() => {}} />)
    fireEvent.click(screen.getAllByRole('button', { name: zh.folderRemove })[0]!)
    await act(async () => { fireEvent.click(screen.getByRole('button', { name: zh.folderSave })) })
    expect(a.setRoomFolders).toHaveBeenCalledWith(3, { workspace_path: '/work/proj', extra_paths: ['/work/lib'] })
  })

  it('shows the service refusal in its own words', async () => {
    const a = actions()
    a.setRoomFolders.mockRejectedValueOnce(new ServiceError(400, '这是成员 Claude 自己的目录，里面放着它的人设和规则，不能当频道文件夹', 'invalid'))
    render(<FolderDialog roomId={3} folders={bound} actions={a} t={t} onClose={() => {}} onSaved={() => {}} />)
    fireEvent.click(screen.getAllByRole('button', { name: zh.folderRemove })[0]!)
    await act(async () => { fireEvent.click(screen.getByRole('button', { name: zh.folderSave })) })
    expect(screen.getByRole('alert').textContent).toContain('自己的目录')
  })
})
