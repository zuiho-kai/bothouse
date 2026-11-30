// bothouse home: live group-chat demo, scroll reveal, spotlight hover, copy buttons.
document.documentElement.classList.add("js");

// Pacing of the live demo, in ms. Source: design values picked by eye so each chat line can be read,
// matching the step-by-step pace of the agent demo window on cursor.com (visual comparison, not measured).
const FIRST = 700, STEP = 1500, HOLD = 4200, IDLE = 800, COPIED = 1200;

// Live demo: every element with data-on="step:class step:class" gets that class at that step.
// data-p="step:percent ..." drives progress bars. Loops forever; pauses while the tab is hidden.
(function () {
  const demo = document.querySelector("[data-demo]");
  if (!demo) return;
  const els = [...demo.querySelectorAll("[data-on],[data-p]")];
  const parse = (s) => (s || "").trim().split(/\s+/).filter(Boolean).map((x) => x.split(":"));
  let last = 0;
  els.forEach((el) => parse(el.dataset.on).concat(parse(el.dataset.p)).forEach(([n]) => (last = Math.max(last, +n))));
  let step = 0;
  function reset() {
    els.forEach((el) => {
      parse(el.dataset.on).forEach(([, c]) => el.classList.remove(c));
      if (el.dataset.p) el.style.width = "";
    });
  }
  function apply(s) {
    els.forEach((el) => {
      parse(el.dataset.on).forEach(([n, c]) => {
        if (+n !== s) return;
        if (c === "done") el.classList.remove("busy");
        el.classList.add(c);
      });
      parse(el.dataset.p).forEach(([n, w]) => { if (+n === s) el.style.width = w + "%"; });
    });
  }
  function tick() {
    if (document.hidden) return setTimeout(tick, IDLE);
    if (step > last) { setTimeout(() => { reset(); step = 0; tick(); }, HOLD); return; }
    apply(step++);
    setTimeout(tick, step === 1 ? FIRST : STEP);
  }
  if (matchMedia("(prefers-reduced-motion: reduce)").matches) { for (let s = 0; s <= last; s++) apply(s); return; }
  setTimeout(tick, FIRST);
})();

// Scroll reveal (Linear-style blur-up) and the hero window tilting flat as it scrolls in.
(function () {
  const io = new IntersectionObserver((es) => es.forEach((e) => {
    if (e.isIntersecting) { e.target.classList.add("on"); io.unobserve(e.target); }
  }));
  document.querySelectorAll(".rv,.stage").forEach((el) => io.observe(el));
})();

// Spotlight that follows the mouse on cards.
document.querySelectorAll(".spot").forEach((el) => el.addEventListener("pointermove", (e) => {
  const r = el.getBoundingClientRect();
  el.style.setProperty("--x", e.clientX - r.left + "px");
  el.style.setProperty("--y", e.clientY - r.top + "px");
}));

// Copy buttons.
document.querySelectorAll(".copy").forEach((b) => b.addEventListener("click", () => {
  const t = b.parentElement.querySelector("pre").innerText;
  navigator.clipboard && navigator.clipboard.writeText(t).then(() => {
    const o = b.textContent; b.textContent = "✓"; setTimeout(() => (b.textContent = o), COPIED);
  });
}));
