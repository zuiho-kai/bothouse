import { useId, useLayoutEffect, useState, type RefObject } from 'react';
import type { ChannelConnection } from './activityMap';

type Box = { x: number; y: number; width: number; height: number };
type Path = { d: string; key: string; bothWays: boolean };

type Point = [number, number];

function roundedPath(points: Point[]) {
  const unique = points.filter(([x, y], i) => i === 0 || x !== points[i - 1][0] || y !== points[i - 1][1]);
  const commands = unique.map(([x, y], i) => {
    const before = unique[i - 1];
    const after = unique[i + 1];
    if (!before) return `M ${x} ${y}`;
    if (!after) return `L ${x} ${y}`;
    const radius = Math.min(7, (Math.abs(before[0] - x) + Math.abs(before[1] - y)) / 2, (Math.abs(after[0] - x) + Math.abs(after[1] - y)) / 2);
    return `L ${x + Math.sign(before[0] - x) * radius} ${y + Math.sign(before[1] - y) * radius} Q ${x} ${y} ${x + Math.sign(after[0] - x) * radius} ${y + Math.sign(after[1] - y) * radius}`;
  });
  return commands.join(' ');
}

function connector(from: Box, to: Box, cards: Box[]) {
  const ax = from.x + from.width / 2;
  const bx = to.x + to.width / 2;
  const ay = from.y + from.height / 2;
  const by = to.y + to.height / 2;
  const between = (value: number, a: number, b: number) => value > Math.min(a, b) && value < Math.max(a, b);
  const clearance = 4;
  const rail = 14;

  if (from.y === to.y) {
    const right = ax < bx;
    const intermediate = cards.some(card => card.y === from.y && between(card.x, from.x, to.x));
    if (!intermediate) {
      return roundedPath([[right ? ax + from.width / 2 + clearance : from.x - clearance, ay],
        [right ? to.x - clearance : bx + to.width / 2 + clearance, by]]);
    }
    return roundedPath([[ax, from.y - clearance], [ax, from.y - rail], [bx, to.y - rail], [bx, to.y - clearance]]);
  }

  const down = ay < by;
  const startY = down ? from.y + from.height + clearance : from.y - clearance;
  const endY = down ? to.y - clearance : to.y + to.height + clearance;
  const intermediate = cards.some(card => between(card.y, from.y, to.y));
  if (!intermediate) {
    const gutter = (startY + endY) / 2;
    return roundedPath([[ax, startY], [ax, gutter], [bx, gutter], [bx, endY]]);
  }

  // Long links travel through a column gutter, clear of every unrelated card.
  const gutterX = from.x - rail;
  const gutterY = down ? to.y - rail : to.y + to.height + rail;
  return roundedPath([[from.x - clearance, ay], [gutterX, ay], [gutterX, gutterY], [bx, gutterY], [bx, endY]]);
}

export function RelayTracks({ stage, connections }: {
  stage: RefObject<HTMLDivElement | null>;
  connections: ChannelConnection[];
}) {
  const arrow = useId();
  const [paths, setPaths] = useState<Path[]>([]);

  useLayoutEffect(() => {
    const map = stage.current;
    if (!map || !connections.length) return;
    const measure = () => {
      const cards = [...map.querySelectorAll<HTMLElement>('[data-channel-key]')];
      const area = map.getBoundingClientRect();
      const boxes = new Map(cards.map(card => {
        const { left, top, width, height } = card.getBoundingClientRect();
        return [card.dataset.channelKey, { x: left - area.left, y: top - area.top, width, height }];
      }));
      const cardsByPosition = [...boxes.values()];
      setPaths(connections.flatMap(({ from, to, bothWays }) => {
        const a = boxes.get(from.key);
        const b = boxes.get(to.key);
        return a && b ? [{ d: connector(a, b, cardsByPosition), key: JSON.stringify([from.key, to.key]), bothWays }] : [];
      }));
    };
    measure();
    const observer = new ResizeObserver(measure);
    observer.observe(map);
    return () => observer.disconnect();
  }, [connections, stage]);

  if (!connections.length) return null;
  return (
    <svg className="tracker-tracks" aria-hidden="true">
      <defs>
        <marker id={arrow} viewBox="0 0 8 8" refX="7" refY="4" markerWidth="7" markerHeight="7" orient="auto-start-reverse">
          <path d="M1 1L7 4L1 7" fill="none" stroke="currentColor" strokeWidth="1.35" strokeLinecap="round" strokeLinejoin="round" />
        </marker>
      </defs>
      {paths.map(({ d, key, bothWays }) => (
        <g key={key}>
          <path className="tracker-track-bed" d={d} />
          <path className="tracker-track-line" d={d} data-both-ways={bothWays} markerEnd={`url(#${arrow})`} markerStart={bothWays ? `url(#${arrow})` : undefined} />
        </g>
      ))}
    </svg>
  );
}
