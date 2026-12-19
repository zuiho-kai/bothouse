import { useRef } from 'react';
import { gsap } from 'gsap';
import { useGSAP } from '@gsap/react';

gsap.registerPlugin(useGSAP);

/**
 * 列表进场：容器内带 data-entrance 的元素依次淡入并上升 20px。
 * 间隔 70ms、位移 20px、时长 0.42s 取自 taste-skill 的 Move 章（60–90ms、16–32px 的入场）；
 * 减少动态效果时只淡入、不位移。
 * 只在列表第一次出现时跑一次：筛选重排不重复播，免得列表一直在动。
 * ready：列表已经渲染出来（容器挂上了 ref）。页面先显示「加载中」时传 false，等列表出来再播；
 * 之前挂载时容器还没出来，gsap 拿空的 scope 报 Invalid scope 警告，进场也没播。
 */
export function useEntrance<T extends HTMLElement>(ready = true) {
  const scope = useRef<T>(null);
  const played = useRef(false);

  useGSAP(
    () => {
      // No container (still loading, or a view without the animated list): nothing to animate, and gsap must
      // not be handed an empty scope.
      if (!ready || played.current || !scope.current) return;
      const items = gsap.utils.toArray<HTMLElement>('[data-entrance]', scope.current);
      // gsap.matchMedia needs window.matchMedia (absent in jsdom): no animation there.
      if (!items.length || typeof window.matchMedia !== 'function') return;
      played.current = true;

      const mm = gsap.matchMedia();
      mm.add('(prefers-reduced-motion: no-preference)', () => {
        gsap.from(items, {
          y: 20,
          opacity: 0,
          duration: 0.42,
          ease: 'power2.out',
          stagger: 0.07,
          clearProps: 'transform,opacity',
        });
      });
      mm.add('(prefers-reduced-motion: reduce)', () => {
        gsap.from(items, { opacity: 0, duration: 0.2, ease: 'none', stagger: 0.03, clearProps: 'opacity' });
      });

      return () => mm.revert();
    },
    { dependencies: [ready] }
  );

  return scope;
}
