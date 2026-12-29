import { $, el, field, form, request } from './forms.mjs'
import { personaLimit } from './wizard-persona.mjs'

export function roleForm(done, person, inSpace = false) {
  const builtIn = !!person?.builtin
  const title = person ? '编辑角色' : '添加角色'
  const submit = person ? '保存修改' : inSpace ? '加入共居空间' : '添加并开始对话'
  const fields = form(title, submit, async () => {
    const avatar = picture && canvas.toDataURL('image/webp', .92)
    const resident = await request(person ? 'edit-role' : 'roles', {
      role: person?.id, name: name.value, description: info.value, avatar, hobby: hobby.value,
    })
    await done(resident)
  })
  let picture
  const intro = el('div',undefined,'portrait-tools')
  const initial = el('img')
  initial.src = person?.avatar || '/art/guest.svg'
  initial.alt = '当前头像'
  const canvas = el('canvas')
  canvas.width = canvas.height = 320
  canvas.hidden = true
  canvas.setAttribute('aria-label','裁剪预览')
  const controls = el('div')
  intro.append(initial,canvas,controls)
  fields.append(intro)
  if (builtIn) controls.append(el('strong',person.name),el('p','可以调整性格和日常喜好。'))
  else {
    if (!person) {
      const card = field('从角色卡导入（可选）','file')
      card.accept = '.md,application/json,.json,image/png,.png'
      controls.append(card.parentElement,el('small','支持旧版向导人设（.md）、JSON 和 PNG 角色卡'))
      const preview = el('p')
      preview.setAttribute('role', 'status')
      preview.hidden = true
      fields.append(preview)
      card.onchange = () => read(card, async file => {
        const { readCard, isWizardFile } = await import('./card.mjs')
        const data = await readCard(file)
        name.value = data.name
        info.value = data.description
        hobby.value = data.hobby ?? ''
        photo.value = ''
        await load(data.portrait)
        preview.hidden = !isWizardFile(file)
        if (!preview.hidden) {
          preview.textContent = '本机预览，已略去向导标记和后文。' + (data.name ? '' : '请补上名字。') +
            '请检查并移除隐私信息，点击「' + submit + '」才会保存表单内容。'
          if (!data.name) name.focus()
        }
      })
    }
    const photo = field('头像（可选）','file')
    photo.accept = 'image/png,image/jpeg,image/webp'
    controls.append(photo.parentElement)
    photo.onchange = () => read(photo, load)
  }
  const offset = field('调整头像位置','range')
  offset.parentElement.hidden = true
  offset.oninput = draw
  const name = field('名字','text',person?.name)
  name.required = true
  name.maxLength = 24
  name.parentElement.hidden = builtIn
  const info = field('角色设定','textarea',person?.description)
  info.placeholder = '说话习惯、性格，以及希望怎样相处'
  info.required = true
  info.maxLength = personaLimit
  info.rows = 4
  const hobby = field('平时喜欢做什么','text',person?.hobby)
  hobby.placeholder = '在窗边休息'
  hobby.maxLength = 24
  fields.append(el('p','每个角色都有独立的对话和记忆。角色名与所用模型相互独立，实际回复由你选择的模型生成。角色卡只提供人设和头像。'))
  $('#sheet').addEventListener('close', () => picture?.close(), {once:true})

  async function read(input, use) {
    if (!input.files.length) return
    $('#formError').textContent = ''
    $('#confirm').disabled = true
    try { await use(input.files[0]) }
    catch (e) { $('#formError').textContent = e.message }
    finally { $('#confirm').disabled = false }
  }
  async function load(file) {
    const next = file && await createImageBitmap(file).catch(()=>{ throw new Error('无法读取头像，请选择 PNG、JPEG 或 WebP。') })
    picture?.close()
    picture = next
    initial.hidden = !!next
    canvas.hidden = !next
    offset.parentElement.hidden = !next || next.width === next.height
    if (!next) return
    offset.value = next.height > next.width ? '15' : '50'
    draw()
  }
  function draw() {
    const { width, height } = picture
    const side = Math.min(width,height)
    const pos = Number(offset.value) / 100
    const painter = canvas.getContext('2d')
    painter.clearRect(0,0,320,320)
    painter.drawImage(picture, (width-side)*pos, (height-side)*pos, side,side,0,0,320,320)
  }
}
