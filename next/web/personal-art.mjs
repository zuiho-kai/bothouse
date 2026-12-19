// Portraits are local to this browser origin. Only the resized pixels are retained.
export const personalArtAccept = 'image/jpeg,image/png,image/webp'
const presets = new Set(['claude', 'gpt', 'deepseek', 'xia', 'yu'])

function checkTarget(owner, role) {
  if (typeof owner !== 'string' || !owner.trim() || !presets.has(role))
    throw new Error('请选择当前账号的预设角色。')
}

async function portrait(file) {
  const invalid = '请选择可以打开的 JPEG、PNG 或 WebP 图片。'
  if (!(file instanceof File) || !file.size || (file.type && !personalArtAccept.split(',').includes(file.type)))
    throw new Error(invalid)
  if (file.size > 12 * 1024 * 1024) throw new Error('图片不能超过 12 MB，请先缩小后再选择。')
  // The chooser's MIME filter alone also permits renamed GIFs and other decodable formats.
  const bytes = await file.slice(0, 12).arrayBuffer().catch(() => { throw new Error(invalid) })
  const header = String.fromCharCode(...new Uint8Array(bytes))
  const type = header.startsWith('\xff\xd8\xff') ? 'image/jpeg'
    : header.startsWith('\x89PNG\r\n\x1a\n') ? 'image/png'
      : header.startsWith('RIFF') && header.slice(8) === 'WEBP' ? 'image/webp' : ''
  if (!type || (file.type && file.type !== type)) throw new Error(invalid)

  const image = await createImageBitmap(file).catch(() => { throw new Error(invalid) })
  try {
    const scale = Math.min(1, 1536 / Math.max(image.width, image.height))
    const canvas = document.createElement('canvas')
    canvas.width = Math.max(1, Math.round(image.width * scale))
    canvas.height = Math.max(1, Math.round(image.height * scale))
    const ctx = canvas.getContext('2d')
    if (!ctx) throw new Error('浏览器无法处理图片，请刷新后重试。')
    ctx.imageSmoothingQuality = 'high'
    ctx.drawImage(image, 0, 0, canvas.width, canvas.height)
    const url = canvas.toDataURL('image/webp', .92)
    if (!url.startsWith('data:image/') || url.length > 4 * 1024 * 1024)
      throw new Error('处理后的图片过大，请先缩小后再选择。')
    return url
  } finally {
    image.close()
  }
}

async function transact(mode, run) {
  const db = await new Promise((resolve, reject) => {
    const open = indexedDB.open('bothouse-personal-art', 1)
    open.onupgradeneeded = () => {
      const store = open.result.createObjectStore('portraits', { keyPath: ['owner', 'role'] })
      store.createIndex('owner', 'owner')
    }
    open.onerror = () => reject(open.error)
    open.onsuccess = () => resolve(open.result)
  })
  try {
    return await new Promise((resolve, reject) => {
      const tx = db.transaction('portraits', mode)
      const request = run(tx.objectStore('portraits'))
      tx.oncomplete = () => resolve(request.result)
      tx.onabort = () => reject(tx.error)
    })
  } finally {
    db.close()
  }
}

export async function loadPersonalArt(owner) {
  if (typeof owner !== 'string' || !owner.trim()) return {}
  // Storage can be disabled in a private window. The default artwork is still usable.
  const rows = await transact('readonly', store => store.index('owner').getAll(owner)).catch(() => [])
  return Object.fromEntries(rows.map(({ role, url }) => [role, url]))
}

export async function savePersonalArt(owner, role, file) {
  checkTarget(owner, role)
  const url = await portrait(file)
  await transact('readwrite', store => store.put({ owner, role, url })).catch(() => {
    throw new Error('浏览器无法保存图片，请检查本地存储权限和剩余空间。')
  })
  return url
}

export async function removePersonalArt(owner, role) {
  checkTarget(owner, role)
  await transact('readwrite', store => store.delete([owner, role])).catch(() => {
    throw new Error('无法恢复默认图片，请检查浏览器的本地存储权限。')
  })
}
