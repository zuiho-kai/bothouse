import { wizardPersona } from './wizard-persona.mjs'

const utf8 = new TextDecoder('utf-8', { fatal: true })
const text = value => typeof value === 'string' ? value.trim() : ''

function decode64(value) {
  let binary
  try { binary = atob(value) } catch { throw new Error('角色卡里的 Base64 数据已损坏。') }
  const bytes = new Uint8Array(binary.length)
  for (let i = 0; i < binary.length; i++) bytes[i] = binary.charCodeAt(i)
  return bytes
}

function pngCard(bytes) {
  const view = new DataView(bytes.buffer)
  let payload
  for (let offset = 8; offset + 12 <= bytes.length;) {
    const type = String.fromCharCode(...bytes.subarray(offset + 4, offset + 8))
    const start = offset + 8
    const end = start + view.getUint32(offset)
    if (end + 4 > bytes.length) break
    if (type === 'tEXt') {
      // V3 cards may include an older chara copy. Decode only the preferred one.
      const prefix = String.fromCharCode(...bytes.subarray(start, Math.min(start + 6, end))).toLowerCase()
      if (prefix.startsWith('ccv3\0')) payload = bytes.subarray(start + 5, end)
      if (prefix === 'chara\0') payload ??= bytes.subarray(start + 6, end)
    }
    if (type === 'IEND') {
      if (!payload) throw new Error('这张 PNG 没有角色卡信息，可以把它作为头像上传。')
      return decode64(new TextDecoder().decode(payload))
    }
    offset = end + 4 // Skip the chunk CRC. The caller decodes the portrait.
  }
  throw new Error('PNG 文件不完整，请重新导出角色卡。')
}

export const isWizardFile = file => /\.md$/i.test(file.name)

export async function readCard(file) {
  if (file.size > 16 * 1024 * 1024) throw new Error('角色卡不能超过 16 MB。')
  const bytes = new Uint8Array(await file.arrayBuffer())
  if (isWizardFile(file)) {
    let markdown
    try { markdown = utf8.decode(bytes) } catch { throw new Error('旧版人设需要 UTF-8 编码，请检查文件。') }
    return wizardPersona(markdown)
  }
  const png = [137, 80, 78, 71, 13, 10, 26, 10].every((byte, i) => bytes[i] === byte)
  const json = png ? pngCard(bytes) : bytes
  let parsed
  try { parsed = JSON.parse(utf8.decode(json)) } catch {
    throw new Error('无法读取角色资料，请选择有效的 JSON、带角色卡信息的 PNG 或旧版向导人设 .md。')
  }
  const card = parsed?.data ?? parsed
  const name = text(card?.name)
  const description = text(card?.description) || text(card?.persona)
  if (!name && !description) throw new Error('角色卡中没有可用的名字或角色设定。')
  const fields = { name, description, hobby: text(card.hobby) }
  if (png) return { ...fields, portrait: file }

  const avatar = text(card.avatar ?? parsed.avatar)
  const embedded = /^data:(image\/(?:png|jpeg|webp));base64,/i.exec(avatar)
  if (embedded) fields.portrait = new Blob([decode64(avatar.slice(embedded[0].length))], { type: embedded[1] })
  return fields
}
