// Bundled skills write one description as "中文说明。English description." Show only the half that
// matches the UI language; a description in one language comes back as it is.
const CJK = /[　-〿぀-ヿ㐀-鿿＀-￯]/;

export function descForLang(desc: string, lang: string): string {
  let last = -1;
  for (let i = desc.length - 1; i >= 0; i--) {
    if (CJK.test(desc[i])) { last = i; break; }
  }
  if (last < 0) return desc;
  const cjkPart = desc.slice(0, last + 1).trim();
  const latinPart = desc.slice(last + 1).trim();
  // Only split when the tail is a real English sentence, not a trailing name or a short term.
  if (!/^[A-Z]/.test(latinPart) || latinPart.split(/\s+/).length < 4 || !CJK.test(cjkPart)) return desc;
  return /^(zh|ja)/.test(lang) ? cjkPart : latinPart;
}
