// The right-hand panel: one at a time, any area can open one.
import { create } from 'zustand'
import type { ID } from '@/api/types'
export type Panel = { kind: 'thread'; rootId: ID; focusId?: ID; offset?: number } | { kind: 'channel'; channelId: ID; tab?: 'about' | 'members' | 'pins' | 'decisions' | 'files' | 'alerts' | 'notifications' | 'integrations' | 'jira' } | { kind: 'user'; userId: ID } | { kind: 'jira'; key: string } | { kind: 'run'; runId: ID } | { kind: 'running'; teamId: ID; environment: string; app: string }
export const usePanel = create<{ panel: Panel | null }>(() => ({ panel: null }))
export const openPanel = (panel: Panel | null) => usePanel.setState({ panel })
/** Dialogs any area can open from anywhere (slash commands, menus, quick switcher). */
export type AppDialog = { kind: 'jira-create'; messageId?: ID; channelId?: ID; rootId?: ID | null; summary?: string } | { kind: 'channel-create' } | { kind: 'channel-browse' } | { kind: 'direct' } | { kind: 'invite'; channelId?: ID; teamId?: ID } | { kind: 'status' } | { kind: 'team-create' } | { kind: 'run-start'; playbookId?: ID; messageId?: ID; upgradeId?: ID; step?: string } | { kind: 'shortcuts' } | { kind: 'switcher' } | { kind: 'forward'; messageId: ID } | { kind: 'move'; messageId: ID } | { kind: 'readers'; messageId: ID } | { kind: 'share'; channelId: ID } | { kind: 'revisions'; messageId: ID } | { kind: 'summary'; channelId?: ID; rootId?: ID }
export const useDialog = create<{ dialog: AppDialog | null }>(() => ({ dialog: null }))
export const openDialog = (dialog: AppDialog | null) => useDialog.setState({ dialog })
