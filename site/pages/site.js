// bothouse home: hero dot sky, three-scene theater, scroll-locked night timeline, forum vote demo,
// screenshot gallery tabs, film modal, copy buttons, scroll reveal.
document.documentElement.classList.add("js");
const REDUCED = matchMedia("(prefers-reduced-motion: reduce)").matches;
const $ = (s, r = document) => r.querySelector(s);
const $$ = (s, r = document) => [...r.querySelectorAll(s)];

// Theater pacing in ms. Source: 沿用已有配置 — the previous home page demo (site.js at da88bbb44) used STEP=1500, HOLD=4200.
const STEP = 1500, HOLD = 4200;
const FLOW = STEP / 2; // the dispatch light lands within half a step, before the next chat line

// ---------- hero sky: faint ice-blue dot field drifting slowly (SPEC: Gemini design "首屏顶部极淡冰蓝点阵微动幕", like conductor.build) ----------
(function () {
  const c = $("canvas.sky");
  if (!c) return;
  const g = c.getContext("2d");
  const GAP = parseFloat(getComputedStyle(c).getPropertyValue("--gap")); // dot spacing comes from style.css (.hero canvas.sky --gap)
  let w, h;
  function size() { const dpr = Math.min(devicePixelRatio || 1, 2); w = c.clientWidth; h = c.clientHeight; c.width = w * dpr; c.height = h * dpr; g.setTransform(dpr, 0, 0, dpr, 0, 0); }
  size(); addEventListener("resize", size);
  function draw(t) {
    g.clearRect(0, 0, w, h);
    for (let y = GAP / 2; y < h; y += GAP) for (let x = GAP / 2; x < w; x += GAP) {
      const v = Math.sin(x * 0.012 + t * 0.0006) * Math.cos(y * 0.018 - t * 0.0004) * 0.5 + 0.5;
      g.fillStyle = `rgba(143,184,222,${0.12 + v * 0.38})`;
      g.beginPath(); g.arc(x, y, 0.8 + v * 0.9, 0, 7); g.fill();
    }
    if (!REDUCED) requestAnimationFrame(draw);
  }
  requestAnimationFrame(draw);
})();

// ---------- theater ----------
(function () {
  const th = $(".theater");
  if (!th) return;
  const data = JSON.parse($("#scenes").textContent);
  const people = data.people; // id -> {name, img}
  const tabs = $$(".tabs button", th), msgs = $(".msgs", th), board = $(".board", th), mem = $(".mem", th);
  const boardPane = $(".pane.b", th), memPane = $(".pane.m", th);
  const quota = $(".quota", th), office = $(".office", th), baton = $(".baton", th), stage = $(".stage", th);
  const flowSvg = $(".flow", th);
  let timers = [];
  const later = (fn, ms) => timers.push(setTimeout(fn, ms));
  const av = (id) => (people[id] && people[id].img ? `background-image:url(${people[id].img})` : "");

  function chat(m) {
    const el = document.createElement("div");
    if (m.sys) { el.className = "msg sys"; el.innerHTML = `<div class="t">${m.sys}</div>`; }
    else {
      const p = people[m.who] || {};
      el.className = "msg" + (m.who === "you" ? " you" : "");
      el.innerHTML = `<div class="av" style="${av(m.who)}">${m.who === "you" ? data.youShort : ""}</div><div class="bd"><div class="n"><b>${p.name || ""}</b><time>${m.time || ""}</time></div><div class="t">${m.text}</div></div>`;
    }
    msgs.appendChild(el);
    while (msgs.scrollHeight > msgs.clientHeight && msgs.children.length > 1) msgs.firstChild.remove();
    return el;
  }
  function seat(id, state, label) {
    $$(".seat", office).forEach((s) => { if (s.dataset.who === id) { s.className = "seat " + (state || ""); if (label) $("span", s).textContent = label; } });
  }
  function setQuota(q) {
    Object.entries(q).forEach(([id, v]) => {
      const row = $(`.q[data-who="${id}"]`, quota);
      if (!row) return;
      $("i", row).style.width = v + "%";
      $(".p", row).textContent = v + "%";
      row.classList.toggle("low", v < 15);
      row.classList.toggle("out", v === 0);
    });
  }
  function task(i, st) {
    const el = board.children[i];
    if (!el) return;
    if (st.who) $(".av", el).style.backgroundImage = `url(${people[st.who].img})`;
    el.className = "task " + (st.state || "");
    $(".st", el).textContent = st.label;
    $(".pg", el).style.width = (st.pct || 0) + "%";
  }
  function flowTo(fromEl, toIds) {
    if (REDUCED || !fromEl || getComputedStyle(flowSvg).display === "none") return;
    const s = stage.getBoundingClientRect(), a = fromEl.getBoundingClientRect();
    const targets = toIds ? $$(".seat", office).filter((x) => toIds.includes(x.dataset.who)) : [$(".desk .mid", th)];
    flowSvg.setAttribute("viewBox", `0 0 ${s.width} ${s.height}`);
    const ns = "http://www.w3.org/2000/svg";
    targets.forEach((t, k) => {
      const b = t.getBoundingClientRect();
      const x1 = a.right - s.left, y1 = a.top + a.height / 2 - s.top, x2 = b.left + b.width / 2 - s.left, y2 = b.top + b.height / 2 - s.top;
      const p = document.createElementNS(ns, "path"), c = document.createElementNS(ns, "circle");
      p.setAttribute("d", `M${x1},${y1} C${(x1 + x2) / 2},${y1} ${(x1 + x2) / 2},${y2} ${x2},${y2}`);
      c.setAttribute("r", 4);
      flowSvg.append(p, c);
      const len = p.getTotalLength(), tail = len / 5;
      p.style.strokeDasharray = `${tail} ${len}`;
      const t0 = performance.now() + (k * FLOW) / targets.length / 2;
      (function run(now) {
        const u = Math.min(1, Math.max(0, (now - t0) / FLOW));
        const e = u < .5 ? 2 * u * u : 1 - Math.pow(-2 * u + 2, 2) / 2;
        p.style.strokeDashoffset = String(tail - e * (len + tail));
        const pt = p.getPointAtLength(e * len); c.setAttribute("cx", pt.x); c.setAttribute("cy", pt.y);
        if (u < 1) requestAnimationFrame(run); else { p.remove(); c.remove(); }
      })(t0);
    });
  }
  function relay(from, to, label) {
    const a = $(`.seat[data-who="${from}"]`, office), b = $(`.seat[data-who="${to}"]`, office);
    if (!a || !b) return;
    baton.textContent = label;
    baton.style.transition = "none"; baton.style.left = a.style.left; baton.style.top = a.style.top; baton.style.opacity = 1;
    requestAnimationFrame(() => requestAnimationFrame(() => { baton.style.transition = ""; baton.style.left = b.style.left; baton.style.top = b.style.top; }));
    later(() => (baton.style.opacity = 0), STEP + FLOW);
  }
  function memo(step) {
    if (step.memAdd) {
      const r = document.createElement("div");
      r.className = "r new"; r.innerHTML = `<span>${step.memAdd}</span><span class="v">▲1</span>`;
      mem.appendChild(r);
    }
    if (step.memTop) {
      const rows = $$(".r", mem), first = rows.map((r) => r.getBoundingClientRect().top);
      const nr = mem.lastElementChild; mem.prepend(nr);
      $(".v", nr).textContent = step.memTop;
      rows.forEach((r, i) => { const dy = first[i] - r.getBoundingClientRect().top; r.style.transition = "none"; r.style.transform = `translateY(${dy}px)`; });
      requestAnimationFrame(() => requestAnimationFrame(() => rows.forEach((r) => { r.style.transition = ""; r.style.transform = ""; })));
    }
  }
  function load(n) {
    timers.forEach(clearTimeout); timers = [];
    const sc = data.scenes[n];
    const total = FLOW + sc.steps.length * STEP + HOLD;
    tabs.forEach((t, i) => {
      t.setAttribute("aria-selected", i === n);
      t.style.setProperty("--dur", total / 1000 + "s");
      const bar = $("i", t); bar.style.animation = "none"; void bar.offsetWidth; bar.style.animation = "";
    });
    msgs.innerHTML = "";
    $(".ph b", th).textContent = sc.room;
    board.innerHTML = (sc.tasks || []).map((t) => `<div class="task"><span class="av" style="${av(t.who)}"></span><span class="tt">${t.title}</span><span class="st">${data.waiting}</span><i class="pg"></i></div>`).join("");
    mem.innerHTML = (sc.mem || []).map((m) => `<div class="r"><span>${m[0]}</span><span class="v">${m[1]}</span></div>`).join("");
    boardPane.hidden = !!sc.mem; memPane.hidden = !sc.mem;
    $$(".seat", office).forEach((s) => (s.className = "seat"));
    setQuota(sc.quota);
    sc.steps.forEach((st, i) => later(() => {
      let el;
      if (st.chat) el = chat(st.chat);
      if (st.sys) el = chat({ sys: st.sys });
      if (st.flow) flowTo(el, st.flow === true ? null : st.flow);
      (st.tasks || []).forEach(([k, s]) => task(k, s));
      (st.seats || []).forEach(([id, s, l]) => seat(id, s, l));
      if (st.quota) setQuota(st.quota);
      if (st.relay) relay(...st.relay);
      memo(st);
    }, FLOW + i * STEP));
    later(() => load((n + 1) % data.scenes.length), total);
  }
  tabs.forEach((t, i) => t.addEventListener("click", () => load(i)));
  if (REDUCED) { load(0); return; }
  const io = new IntersectionObserver(([e]) => { if (e.isIntersecting) { io.disconnect(); load(0); } });
  io.observe(th);
})();

// ---------- night timeline: step list drives the sticky viewport (diabrowser.com-style) ----------
(function () {
  const steps = $$(".step"), view = $(".night .view");
  if (!steps.length) return;
  // one copy of each screen lives in its step (shown inline on phones); the desktop viewport shows clones of them
  if (view) steps.forEach((s) => { const c = $(".scr", s); if (c) view.appendChild(c.cloneNode(true)); });
  const scrs = $$(".view .scr");
  const io = new IntersectionObserver((es) => es.forEach((e) => {
    if (!e.isIntersecting) return;
    const i = steps.indexOf(e.target);
    steps.forEach((s, k) => s.classList.toggle("on", k === i));
    scrs.forEach((s, k) => s.classList.toggle("on", k === i));
  }), { rootMargin: "-45% 0px -45% 0px" }); // a step is "current" while it crosses the middle tenth of the screen (SPEC: Dia-style scroll lock)
  steps.forEach((s) => io.observe(s));
  steps[0].classList.add("on"); scrs[0] && scrs[0].classList.add("on");
})();

// ---------- forum card: thumbs-down sinks the wrong rule, the right one rises (FLIP) ----------
(function () {
  const f = $(".forum");
  if (!f) return;
  function flip(mutate) {
    const els = $$(".post", f), before = new Map(els.map((e) => [e, e.getBoundingClientRect().top]));
    mutate();
    $$(".post", f).forEach((e) => {
      const b = before.get(e); if (b === undefined) return;
      const dy = b - e.getBoundingClientRect().top;
      if (!dy) return;
      e.animate([{ transform: `translateY(${dy}px)` }, { transform: "none" }], { duration: REDUCED ? 0 : FLOW, easing: "cubic-bezier(.2,.8,.2,1)" });
    });
  }
  $$(".post button", f).forEach((b) => b.addEventListener("click", () => {
    const bad = b.closest(".post"), good = $(".post.hide", f);
    flip(() => {
      bad.classList.add("bad"); b.remove();
      $(".vote", bad).textContent = bad.dataset.down;
      f.appendChild(bad);
      if (good) { good.classList.remove("hide"); good.classList.add("up"); f.prepend(good); }
    });
    $(".forum-note").hidden = false;
  }));
})();

// ---------- gallery tabs ----------
(function () {
  const bs = $$(".gal li button"), shots = $$(".gal .shot");
  bs.forEach((b, i) => b.addEventListener("click", () => {
    bs.forEach((x, k) => x.setAttribute("aria-selected", k === i));
    shots.forEach((s, k) => s.classList.toggle("on", k === i));
  }));
})();

// ---------- film modal ----------
(function () {
  const m = $(".modal");
  if (!m) return;
  const fr = $("iframe", m);
  $$("[data-film]").forEach((a) => a.addEventListener("click", (e) => { e.preventDefault(); fr.src = fr.dataset.src; m.classList.add("on"); }));
  const close = () => { m.classList.remove("on"); fr.src = "about:blank"; };
  m.addEventListener("click", (e) => { if (e.target === m || e.target.classList.contains("x")) close(); });
  addEventListener("keydown", (e) => e.key === "Escape" && close());
})();

// ---------- copy buttons ----------
$$(".copy").forEach((b) => b.addEventListener("click", () => {
  const t = b.parentElement.querySelector("pre").innerText;
  navigator.clipboard && navigator.clipboard.writeText(t).then(() => {
    const o = b.textContent; b.textContent = "✓"; setTimeout(() => (b.textContent = o), STEP);
  });
}));

// ---------- scroll reveal ----------
(function () {
  const io = new IntersectionObserver((es) => es.forEach((e) => { if (e.isIntersecting) { e.target.classList.add("on"); io.unobserve(e.target); } }));
  $$(".rv").forEach((el) => io.observe(el));
})();
