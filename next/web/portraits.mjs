import { loadPersonalArt } from './personal-art.mjs'

export const residentIds = ['claude','gpt','deepseek']

const originalPoses = { claude:'talk', gpt:'think', deepseek:'happy' }
export function expression(id,pose) {
  const suffix = pose===originalPoses[id] ? 'original-hero' : pose
  return '/art/'+id+'-'+suffix+'.webp'
}

// One ID follows a resident throughout the house. A local picture never enters a chat payload.
export function illustration(id,mode) {
  const source = '/art/'+id
  if (mode==='paint') return { avatar:source+'-face.webp', portrait:source+'-hero.webp', framing:'bust' }
  return { avatar:source+'-original-face.webp',
    portrait:mode==='daily' ? source+'-walk.webp' : expression(id,id==='gpt'?'think':'talk'),
    framing:'full', expressive:mode!=='daily' }
}

export function createPortraits(redraw) {
  let owner, pictures = {}
  const changes = new EventTarget()
  const key = id=>'bh-illustration:'+owner+':'+id
  const style = id=>localStorage.getItem(key(id)) || localStorage.getItem('bh-illustration') || 'original'
  const reload = async () => {
    pictures = await loadPersonalArt(owner)
  }
  window.addEventListener('storage',async e=>{
    if (!owner) return
    if (!e.key || e.key==='bh-art-revision') await reload()
    else if (e.key!=='bh-illustration' && !residentIds.some(id=>e.key===key(id))) return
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
    choose(id,mode) {
      localStorage.setItem(key(id),mode)
      redraw()
    },
    apply(roles) {
      return roles.map(role=>{
        if (!residentIds.includes(role.id)) return role
        const custom = pictures[role.id]
        const art = custom ? {avatar:custom,portrait:custom,framing:'personal'} : illustration(role.id,style(role.id))
        return {...role,expressive:false,...art}
      })
    },
  }
}
