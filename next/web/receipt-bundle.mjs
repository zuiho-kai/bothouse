// Only the coordinator can mark a delivery. Older notices and private replies
// can have identical text, so neither the wording nor the current board is proof.
export function receiptGroups(messages) {
  const rows = []
  let run, day
  for (const message of messages) {
    if (message.from !== 'notice' || message.channel !== 'hive' || !message.group || message.delivered !== true) {
      rows.push([message])
      run = undefined
      continue
    }
    const current = new Date(message.at).toDateString()
    if (!run || run[0].group !== message.group || run[0].role !== message.role || current !== day) {
      day = current
      run = []
      rows.push(run)
    }
    run.push(message)
  }
  return rows
}

export function renderReceiptBundle(rows, groups, host, bubble) {
  if (rows.length === 1) return bubble(rows[0])
  const title = groups.find(g => g.id === rows[0].group)?.title || '协作群'
  const details = host.ownerDocument.createElement('details')
  details.className = 'receipt-bundle'
  const summary = host.ownerDocument.createElement('summary')
  summary.textContent = (title.endsWith('群') ? title : title + '群') + ' · ' + rows.length + ' 条结果'
  details.append(summary, ...rows.map(message => bubble(message)))
  // The oldest row may have fallen out of the 50-message chat window.
  details.open = rows.some(m => host.querySelector('.receipt-bundle[open] article[data-id="' + m.id + '"]'))
  return details
}
