/**
 * The seats the channels panel gets: the snapshot source and every action. One list for the DSH
 * plugin (index.ts apply) and the page bothouse opens without DSH (src/standalone/main.tsx, #2404).
 */
import type { createChannelSource } from './channel-source.ts'
import type { ChannelsInjected } from './ChannelsPage.tsx'

/**
 * @param channels - the channel source to read and act on.
 * @param openModelSettings - opens the shell's model settings, where there is a shell.
 */
export function injectedFor(channels: ReturnType<typeof createChannelSource>, openModelSettings?: () => void): ChannelsInjected {
  return {
    openModelSettings,
    hooks: { channels: channels.source },
    selectRoom: channels.actions.selectRoom,
    send: channels.actions.send,
    uploadAttachment: channels.actions.uploadAttachment,
    openDm: channels.actions.openDm,
    closeDm: channels.actions.closeDm,
    deleteWorkspace: channels.actions.deleteWorkspace,
    retrySend: channels.actions.retrySend,
    dismissSend: channels.actions.dismissSend,
    loadOlder: channels.actions.loadOlder,
    loadNewer: channels.actions.loadNewer,
    keepLatest: channels.actions.keepLatest,
    showLatest: channels.actions.showLatest,
    createRoom: channels.actions.createRoom,
    renameRoom: channels.actions.renameRoom,
    listModels: channels.actions.listModels,
    listClis: channels.actions.listClis,
    listPersonas: channels.actions.listPersonas,
    addMember: channels.actions.addMember,
    updateMember: channels.actions.updateMember,
    removeMember: channels.actions.removeMember,
    setDispatchMode: channels.actions.setDispatchMode,
    setMaxRelay: channels.actions.setMaxRelay,
    setLead: channels.actions.setLead,
    setWorkspacePath: channels.actions.setWorkspacePath,
    renewRoom: channels.actions.renewRoom,
    // #2751: the channel's folders and how to pick one.
    roomFolders: channels.actions.roomFolders,
    setRoomFolders: channels.actions.setRoomFolders,
    setRoomAccess: channels.actions.setRoomAccess,
    pickFolder: channels.actions.pickFolder,
    listFolders: channels.actions.listFolders,
    recentFolders: channels.actions.recentFolders,
    decidePermission: channels.actions.decidePermission,
    retryMessage: channels.actions.retryMessage,
    editMessage: channels.actions.editMessage,
    withdrawMessage: channels.actions.withdrawMessage,
    // #2404: 新手引导 / 安装 (guide/), shown wherever the host answers /collab/api/clis/check.
    guide: channels.actions.guide,
    // #2404: the old page's accounts card, quota, join requests and inbox badge.
    listAccounts: channels.actions.listAccounts,
    selectAccount: channels.actions.selectAccount,
    addAccount: channels.actions.addAccount,
    memberQuota: channels.actions.memberQuota,
    memberHeartbeat: channels.actions.memberHeartbeat,
    setMemberHeartbeat: channels.actions.setMemberHeartbeat,
    decideJoin: channels.actions.decideJoin,
    inboxCount: channels.actions.inboxCount,
  }
}
