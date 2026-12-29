export function tokens({input,output,cached,written}) {
  const cache = [cached && '读缓存 '+cached, written && '写缓存 '+written].filter(Boolean)
  return '输入 '+input+(cache.length?'（含'+cache.join('、')+'）':'')+' · 输出 '+output+' Token'
}

export function groupTokens({used,usage=[]}) {
  if (!usage.length) return '后台派发 '+used+' 次，暂无用量记录'
  let input=0, output=0
  for (const row of usage) {
    input+=row.input
    output+=row.output
  }
  const missing = used-usage.length
  return '后台已报 '+usage.length+' 次 · '+tokens({input,output})+(missing?' · 另有 '+missing+' 次用量未知':'')
}
