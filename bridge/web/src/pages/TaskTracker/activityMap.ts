import type { ActivityLead, ActivitySnapshot } from '@/api/activity';

export interface TrackerSession {
  key: string;
  name: string;
  role: string;
  title: string;
  kind: 'working' | 'relay';
  href?: string;
}

export interface TrackerChannel {
  key: string;
  name: string;
  platform: string;
  lead?: ActivityLead;
  sessions: TrackerSession[];
}

export interface TrackerRelay {
  from: TrackerChannel;
  to: TrackerChannel;
  sender: string;
  recipient: TrackerSession;
}

export interface ChannelConnection {
  from: TrackerChannel;
  to: TrackerChannel;
  bothWays: boolean;
}

export function activityMap(snapshot: ActivitySnapshot) {
  const channels = new Map<string, TrackerChannel>();
  const relays: TrackerRelay[] = [];

  function channelFor(key: string, name: string, platform: string) {
    const existing = channels.get(key);
    if (existing) {
      if (!existing.name) existing.name = name;
      return existing;
    }
    const channel: TrackerChannel = { key, name, platform, lead: snapshot.channel_leads?.[key], sessions: [] };
    channels.set(key, channel);
    return channel;
  }

  for (const row of snapshot.dsh_channels) {
    const channel = channelFor(row.channel_key ?? `dsh:${row.key}`, row.name, 'dsh');
    for (const [index, member] of (row.members ?? []).entries()) {
      channel.sessions.push({ key: `dsh:${row.key}:${index}`, name: '', role: member, title: member, kind: 'working' });
    }
  }
  for (const project of snapshot.projects) {
    for (const row of project.sessions) {
      const role = project.display_name || project.name;
      const platform = row.platform ?? '';
      // Older endpoints lack channel identity. Keep their activity visible without merging by name.
      const channel = channelFor(row.channel_key ?? `project:${project.name}`, row.channel_name ?? (row.channel_key ? '' : role), platform);
      const session: TrackerSession = {
        key: JSON.stringify([project.name, row.key]),
        name: row.name,
        role,
        title: project.name,
        kind: row.relay ? 'relay' : 'working',
        href: row.session_id ? `/sessions/${encodeURIComponent(project.name)}/${encodeURIComponent(row.session_id)}` : undefined,
      };
      channel.sessions.push(session);
      if (row.relay_from) {
        const origin = row.relay_from;
        const from = channelFor(origin.channel_key, '', origin.platform);
        relays.push({ from, to: channel, sender: origin.display_name || origin.project, recipient: session });
      }
    }
  }

  const connections = new Map<string, ChannelConnection>();
  for (const { from, to } of relays) {
    if (from === to) continue;
    const key = JSON.stringify([from.key, to.key].sort());
    const pair = connections.get(key);
    if (!pair) connections.set(key, { from, to, bothWays: false });
    else if (pair.from === to) pair.bothWays = true;
  }

  return {
    channels: [...channels.values()].sort((a, b) => a.name.localeCompare(b.name) || a.key.localeCompare(b.key)),
    relays,
    connections: [...connections.values()],
  };
}
