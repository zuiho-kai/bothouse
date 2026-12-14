// 频道页明暗：照管理面板 bridge/web/src/store/theme.ts，同一个 localStorage 键（cc_theme）、同样的图标（lucide
// Sun/Moon/Monitor）、同样点一下轮着换。两处不同：没选过时跟随系统；没有「黄白明亮」这套，读到它按浅色。
// 在 <head> 里同步跑，先定 <html data-theme> 再画页面。配色在 hub.html 最上面的样式里。
(() => {
  const NEXT = {light: "dark", dark: "system", system: "light"};
  const LABEL = {light: "浅色", dark: "深色", system: "跟随系统"};
  const svg = (d) => `<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">${d}</svg>`;
  const ICON = {
    light: svg('<circle cx="12" cy="12" r="4"/><path d="M12 2v2M12 20v2M4.93 4.93l1.41 1.41M17.66 17.66l1.41 1.41M2 12h2M20 12h2M6.34 17.66l-1.41 1.41M19.07 4.93l-1.41 1.41"/>'),
    dark: svg('<path d="M12 3a6 6 0 0 0 9 9 9 9 0 1 1-9-9Z"/>'),
    system: svg('<rect width="20" height="14" x="2" y="3" rx="2"/><path d="M8 21h8M12 17v4"/>'),
  };
  const osDark = matchMedia("(prefers-color-scheme: dark)");
  let theme;
  function load() {
    let v = null;
    try { v = localStorage.getItem("cc_theme"); } catch (e) { /* 存储被禁：跟随系统 */ }
    theme = v === "yellow" ? "light" : NEXT[v] ? v : "system";
  }
  function apply() {
    const dark = theme === "dark" || (theme === "system" && osDark.matches);
    document.documentElement.dataset.theme = dark ? "dark" : "light";
    document.querySelector("meta[name=theme-color]").content = dark ? "#313338" : "#ffffff";   // 手机状态栏，同 --chat
    const b = document.getElementById("theme");
    if (b) { b.innerHTML = ICON[theme]; b.title = LABEL[theme]; }
  }
  load(); apply();
  osDark.addEventListener("change", apply);
  addEventListener("storage", (e) => { if (e.key === "cc_theme" || e.key === null) { load(); apply(); } });   // 别的标签页换了
  document.addEventListener("DOMContentLoaded", () => {
    apply();
    document.getElementById("theme").addEventListener("click", () => {
      theme = NEXT[theme];
      try {
        localStorage.setItem("cc_theme", theme);
        localStorage.setItem("cc_theme_v", "2");   // 同 theme.ts：自己选的不再被迁移
      } catch (e) { /* 存不了：这次打开期间有效 */ }
      apply();
    });
  });
})();
