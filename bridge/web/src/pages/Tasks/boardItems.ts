import type { BoardRow } from '@/api/teamBoard';

// Waiting is a user question. Paused is an internal pause (teamTaskBoardStateOf).
export const BOARD_STATES = ['waiting', 'stuck', 'review', 'paused', 'running', 'release', 'on_hold', 'done'] as const;
const rank = (state: string) => {
  const i = BOARD_STATES.findIndex((s) => s === state);
  return i < 0 ? BOARD_STATES.length : i;
};

export type Step = { row: BoardRow; children: Step[]; reference?: boolean };

export function boardItems(rows: BoardRow[]) {
  const byID = new Map(rows.map((row) => [row.id, row]));
  const goals = rows.filter((row) => row.goal);
  const childIDs = new Set(goals.flatMap((goal) => goal.goal_steps ?? []));
  const placed = new Set<number>();

  // A direct parent takes precedence only inside the same goal tree.
  // An independent goal can reference the step without listing its parent.
  function groupsIn(root: BoardRow) {
    const groups = new Set<number>();
    function add(group: BoardRow) {
      if (groups.has(group.id)) return;
      groups.add(group.id);
      for (const id of group.goal_steps ?? []) {
        const child = byID.get(id);
        if (child?.goal) add(child);
      }
    }
    add(root);
    return groups;
  }

  // A milestone can list both a group and its leaves. Visit groups first for older
  // boards, and respect the direct step_goal when its group is present.
  function visit(row: BoardRow, seen: Set<number>, groups: Set<number>): Step {
    // Deduplicate within an item, but keep a selectable reference across items.
    const reference = placed.has(row.id);
    seen.add(row.id);
    placed.add(row.id);
    const children: Step[] = [];
    const refs = row.goal_steps ?? [];
    const ordered = refs.map((id) => byID.get(id)).filter((child): child is BoardRow => !!child)
      .sort((a, b) => Number(!!b.goal) - Number(!!a.goal));
    for (const child of ordered) {
      if (seen.has(child.id)) continue;
      const direct = child.step_goal && byID.get(child.step_goal);
      if (direct && direct.id !== row.id && groups.has(direct.id) && direct.goal_steps?.includes(child.id)) continue;
      children.push(visit(child, seen, groups));
    }
    return { row, children, reference };
  }

  // The second pass includes rootless cycles once. Build the forest before filtering
  // so a cross-channel step can select its parent without becoming a second item.
  const roots = rows.filter((row) => !childIDs.has(row.id));
  const items = [];
  for (const row of [...roots, ...goals]) {
    if (placed.has(row.id)) continue;
    const tree = visit(row, new Set(), groupsIn(row));
    const members: BoardRow[] = [];
    const missing = new Set<number>();
    function collect(step: Step) {
      members.push(step.row);
      for (const id of step.row.goal_steps ?? []) if (!byID.has(id)) missing.add(id);
      step.children.forEach(collect);
    }
    collect(tree);
    const leaves = members.filter((member) => !member.goal);
    // No incomplete leaf is running when the only remaining steps are held,
    // paused or in review. Completed steps alone never complete the goal.
    const active = leaves.filter((leaf) => leaf.state !== 'done');
    const attention = members.find((r) => r.state === 'waiting') ?? members.find((r) => r.state === 'stuck');
    const current = row.goal && row.state === 'running'
      ? active.find((leaf) => leaf.state === 'running') ?? active[0]
      : undefined;
    items.push({
      tree, members, summary: attention ?? current ?? row,
      complete: leaves.filter((leaf) => leaf.state === 'done').length,
      total: leaves.length + missing.size,
      missing: missing.size,
    });
  }
  items.sort((a, b) => rank(a.summary.state) - rank(b.summary.state)
    || b.tree.row.id - a.tree.row.id);
  return { items, byID };
}

export type BoardItem = ReturnType<typeof boardItems>['items'][number];
