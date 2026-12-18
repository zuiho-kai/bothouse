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
