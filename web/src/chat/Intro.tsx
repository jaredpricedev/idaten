import { Pencil, UserPlus } from 'lucide-react'
import type { MyChannel } from '@/api/types'
import { Markdown } from '@/lib/markdown'
import { full } from '@/lib/time'
import { openDialog, openPanel } from '@/state/panel'
import { channelTitle, displayName, useMe, useShared } from '@/state/store'
import { Avatar, Button } from '@/ui'
import { Landscape } from '@/ui/Landscape'

/** The top of a channel: what it is for, and what to do in an empty one. */
export function Intro({ channel: c, empty }: { channel: MyChannel; empty: boolean }) {
  const me = useMe(), people = useShared((s) => c.memberIds.filter((i) => i !== me.id || c.memberIds.length === 1).slice(0, 7).map((i) => s.users[i])); const direct = c.kind === 'dm' || c.kind === 'group'
  if (direct) return <div className="intro"><div className="row">{people.map((u, i) => <Avatar key={u?.id ?? i} user={u} size={44} presence={c.kind === 'dm' ? u?.presence : undefined} />)}</div><h2>{channelTitle(c)}</h2><p className="muted">{c.memberIds.length === 1 ? 'Only you can see this. Use it for notes and files.' : c.kind === 'dm' ? `This is the start of your messages with ${displayName(people[0])}${people[0]?.title ? `, ${people[0].title}` : ''}.` : 'This is the start of your group messages.'}</p></div>
  return <div className="intro">{empty && <Landscape place={c.id} />}<h2>{empty ? `Start the conversation in ${c.name}` : `The start of ${c.name}`}</h2><p className="muted">A {c.kind} channel, created {full(c.createdAt).replace(/ at .*| \d{1,2}:.*/, '')}.</p>{c.purpose && <Markdown text={c.purpose} />}
    {c.role && !c.archivedAt && <div className="row">{(c.canManage || (c.kind === 'public' && !me.isGuest)) && <Button small onClick={() => openDialog({ kind: 'invite', channelId: c.id })}><UserPlus size={15} aria-hidden />Add people</Button>}{!c.purpose && c.canManage && <Button small onClick={() => openPanel({ kind: 'channel', channelId: c.id, tab: 'about' })}><Pencil size={15} aria-hidden />Say what this channel is for</Button>}</div>}</div>
}
