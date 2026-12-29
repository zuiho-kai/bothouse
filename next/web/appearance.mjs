import { $, button, el, options } from './forms.mjs'
import { icon } from './ui.mjs'
import { illustration, residentIds } from './portraits.mjs'
import { personalArtAccept, savePersonalArt, removePersonalArt } from './personal-art.mjs'

export function setupAppearance(portraits,account) {
  const root = document.documentElement
  const picker = $('#appearance')
  const palette = $('#styles')
  const toggle = $('#theme')
  const skins = [...picker.querySelectorAll('[data-skin-choice]')]
  const modes = [...picker.querySelectorAll('[data-mode]')]
  const list = $('#illustrations')
  const files = $('#artUpload'), resident = $('#artRole'), revert = $('#restoreArt')
  const result = $('#artResult')
  files.accept = personalArtAccept
  function choices() {
    if (!resident.value) return
    for (const node of list.children) {
      node.ariaPressed=String(node.dataset.art===portraits.style(resident.value))
      node.querySelector('img').src=illustration(resident.value,node.dataset.art).portrait
    }
    revert.disabled = !portraits.has(resident.value)
    result.textContent = revert.disabled ? '选择只影响这位角色。图片保存在本机，不上直播。' : '正在使用本机图片。恢复默认后显示所选造型。'
  }
  for (const [id,name] of [['original','共栖原版'],['daily','日常站姿'],['paint','奇幻绘本']]) {
    const item = button('',()=>{ portraits.choose(resident.value,id); choices() })
    item.dataset.art=id
    const preview=el('span')
    const image=el('img')
    image.alt=''
    preview.append(image)
    item.append(preview,el('strong',name))
    list.append(item)
  }
  resident.onchange=choices
  portraits.onChange(()=>{ if (picker.open) choices() })
  async function update(file) {
    const {owner} = account()
    const id = resident.value
    files.disabled = revert.disabled = resident.disabled = true
    try {
      const url = file ? await savePersonalArt(owner,id,file) : await removePersonalArt(owner,id)
      portraits.change(id,url)
      choices()
    } catch (error) {
      revert.disabled = !portraits.has(id)
      result.textContent=error.message
    } finally {
      files.disabled = resident.disabled = false
      files.value=''
    }
  }
  files.onchange=()=>{ if (files.files.length) update(files.files[0]) }
  revert.onclick=()=>update()

  function apply() {
    const skin = localStorage.getItem('bh-skin')
    const dark = localStorage.getItem('bh-theme') === 'dark'
    root.dataset.skin = ['plain','signal'].includes(skin) ? skin : 'coast'
    root.dataset.theme = dark ? 'dark' : 'light'
    toggle.title = toggle.ariaLabel = dark ? '浅色模式' : '深色模式'
    toggle.replaceChildren(icon(dark ? 'sun' : 'moon'))
    for (const item of skins) item.ariaPressed = String(root.dataset.skin === item.dataset.skinChoice)
    for (const item of modes) item.ariaPressed = String(root.dataset.theme === item.dataset.mode)
    $('meta[name=theme-color]').content = getComputedStyle(root).getPropertyValue('--bg').trim()
  }
  function choose(key,value) {
    localStorage.setItem(key,value)
    apply()
  }
  palette.onclick = () => {
    const {roles,selected} = account()
    const available=roles.filter(r=>residentIds.includes(r.id))
    options(resident,available.map(r=>[r.id,r.name]))
    if (available.some(r=>r.id===selected)) resident.value=selected
    $('#residentArt').hidden=!available.length
    choices()
    picker.showModal()
  }
  picker.querySelector('.bar button').onclick = () => picker.close()
  picker.onclick = event => {
    if (event.target !== picker) return
    const box = picker.getBoundingClientRect()
    if (event.clientX < box.left || event.clientX > box.right || event.clientY < box.top || event.clientY > box.bottom) picker.close()
  }
  for (const item of skins) item.onclick = () => {
    choose('bh-skin',item.dataset.skinChoice)
    picker.close()
  }
  for (const item of modes) item.onclick = () => choose('bh-theme',item.dataset.mode)
  toggle.onclick = () => choose('bh-theme',root.dataset.theme === 'dark' ? 'light' : 'dark')
  window.addEventListener('storage', e => {
    if (e.key === 'bh-theme' || e.key === 'bh-skin' || !e.key) apply()
  })
  apply()
}
