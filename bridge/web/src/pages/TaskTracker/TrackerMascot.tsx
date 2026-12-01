import { Hash, Sparkle } from 'lucide-react';
import type { ActivityLead } from '@/api/activity';
import { matchAvatarFamily, resolveRoleAvatar, type AvatarFamily } from '@/lib/avatarMap';
import claude from '../../../../../plugins/desktop-pet/assets/roles/claude/memes/干活中.png';
import gemini from '../../../../../plugins/desktop-pet/assets/roles/gemini/memes/干活中.png';
import codex from '../../../../../plugins/desktop-pet/assets/roles/gpt/memes/干活中.png';
import whale from '../../../../../plugins/desktop-pet/assets/roles/jingyu/memes/说话.png';
import orange from '../../../../../plugins/desktop-pet/assets/roles/maomao-q/memes/打瞌睡.png';

const portraits: Partial<Record<AvatarFamily, string>> = { claude, gemini, gpt: codex, deepseek: whale };
const toneCount = 4;

export function channelColor(key: string) {
  return Array.from(key).reduce((hash, char) => (hash * 31 + char.charCodeAt(0)) >>> 0, 0) % toneCount;
}

function leadPortrait(lead?: ActivityLead) {
  if (!lead) return;
  const identity = { name: lead.name };
  const appearance = { ...identity, agentType: lead.agent_type, model: lead.model };
  const family = matchAvatarFamily(identity) ?? matchAvatarFamily(appearance);
  return family && (portraits[family] ?? resolveRoleAvatar(identity, 'chibi') ?? resolveRoleAvatar(appearance, 'chibi'));
}

export function TrackerMascot({ lead, resting = false }: { lead?: ActivityLead; resting?: boolean }) {
  const portrait = resting ? orange : leadPortrait(lead);
  return (
    <span className={`tracker-mascot${resting ? ' is-resting' : ''}`} aria-hidden="true">
      <span className="tracker-mascot-shadow" />
      {portrait ? (
        <>
          <img src={portrait} alt="" draggable={false} />
          <Sparkle className="tracker-sparkle" size={15} strokeWidth={2.1} />
        </>
      ) : (
        <span className="tracker-mascot-initial">
          {lead ? Array.from(lead.name)[0]?.toUpperCase() : <Hash size={26} strokeWidth={1.7} />}
        </span>
      )}
    </span>
  );
}
