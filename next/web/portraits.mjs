import { loadPersonalArt } from './personal-art.mjs'

export const residentIds = ['claude','gpt','deepseek']

// One ID follows a resident throughout the house. A local picture never enters a chat payload.
export function illustration(id,mode) {
  const source = '/art/'+id
  if (mode==='paint') return { avatar:source+'-face.webp', portrait:source+'-hero.webp', framing:'bust' }
  return { avatar:source+'-original-face.webp',
    portrait:source+(mode==='daily'?'-walk.webp':'-original-hero.webp'), framing:'full' }
}

export function createPortraits(redraw) {
  let owner, pictures = {}
  const changes = new EventTarget()
  const style = ()=>localStorage.getItem('bh-illustration') || 'original'
  const reload = async () => {
    pictures = await loadPersonalArt(owner)
  }
  window.addEventListener('storage',async e=>{
    if (!owner) return
    if (!e.key || e.key==='bh-art-revision') await reload()
    else if (e.key!=='bh-illustration') return
    redraw()
    changes.dispatchEvent(new Event('change'))
  })
  return {
    style,
    onChange(listener) { changes.addEventListener('change',listener) },
    async start(account) {
      owner = account
      await reload()
    },
    has(id) { return Object.hasOwn(pictures,id) },
    change(id,url) {
      if (url) pictures[id]=url
      else delete pictures[id]
      localStorage.setItem('bh-art-revision',crypto.randomUUID())
      redraw()
    },
    choose(mode) {
      localStorage.setItem('bh-illustration',mode)
      redraw()
    },
    apply(roles) {
      return roles.map(role=>{
        if (!residentIds.includes(role.id)) return role
        const custom = pictures[role.id]
        const art = custom ? {avatar:custom,portrait:custom,framing:'personal'} : illustration(role.id,style())
        return {...role,...art}
      })
    },
  }
}
