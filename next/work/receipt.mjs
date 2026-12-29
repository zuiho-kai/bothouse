// Keep a visible marker and an intact last code point on both local and remote devices.
export function receiptText(text, limit) {
  if (text.length <= limit) return text
  const suffix = '\n（已截断）'
  return text.slice(0, limit - suffix.length).replace(/[\uD800-\uDBFF]$/, '') + suffix
}

export function receiptPreview(text) {
  const line = text.replace(/\s+/g, ' ').trim()
  return line.length <= 96 ? line : line.slice(0, 95).replace(/[\uD800-\uDBFF]$/, '') + '…'
}

// Remote counts are optional. Ignore invalid measurements without discarding the answer.
export function reportedUsage(raw) {
  if (!raw) return
  const {input,output,cached=0,written=0}=raw
  if (![input,output,cached,written].every(n=>Number.isSafeInteger(n) && n>=0) ||
      cached+written>input || !Number.isSafeInteger(input+output)) return
  const {reasoning} = raw
  return {input,output,...(cached && {cached}),...(written && {written}),
    ...(Number.isSafeInteger(reasoning) && reasoning>0 && reasoning<=output && {reasoning})}
}
