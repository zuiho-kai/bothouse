import {$,button,el,field,form} from './forms.mjs'
import {action,copy,heading,stamp} from './ui.mjs'
import {renderLinks} from './links-view.mjs'
import {renderEngines} from './engines-view.mjs'

function external(host,{data,mutate}) {
  const create = ()=>{
    form('接入外部 Agent','创建专用令牌',async()=>{
      const {name,token} = await mutate('external',{op:'register',name:input.value})
      const panel = form(name+' · 专用令牌','已保存')
      panel.append(el('p','令牌仅显示这一次。请在自己的 MCP 客户端保存，不要发在群里。'),
        el('pre',token),action('copy','复制令牌',()=>copy(token)))
      $('#sheet').addEventListener('close',()=>panel.replaceChildren(),{once:true})
    }).append(el('p','它只能查看加入的协作群和发给自己的消息。需要时，可以在这里撤销令牌。'))
    const input = field('成员名')
    input.required=true
    input.maxLength=40
    input.placeholder='例如，书房的编程助手'
  }
  const entries = data.hive.agents.filter(a=>a.kind==='mcp')
  const panel = el('section',undefined,'external-list')
  panel.append(heading('外部 Agent',action('plus','接入外部 Agent',create,'primary')))
  panel.append(el('p','用 MCP 连接已有助手。加入群后，它可以收信、认领任务、汇报进度、向成员提问和交付成果。'))
  for (const agent of entries) {
    const revoke = ()=>form('撤销 '+agent.name+' 的访问权限？','撤销',async()=>{
      await mutate('external',{op:'revoke',id:agent.id})
    }).append(el('p','已有聊天和交付记录会保留。撤销后旧令牌立即失效。'))
    const row = el('div',undefined,'record')
    row.append(heading(agent.name,button('撤销令牌',revoke,'danger')),
      el('small',agent.lastSeen?'最后访问 · '+stamp(agent.lastSeen):'尚未连接'))
    panel.append(row)
  }
  const url = data.publicOrigin || location.origin
  const config = {mcpServers:{bothouse:{command:'node',args:['/path/to/bothouse/next/hive/mcp.mjs'],
    env:{BOTHOUSE_HIVE_URL:url,BOTHOUSE_HIVE_TOKEN:'<专用令牌>'}}}}
  const snippet=JSON.stringify(config,null,2)
  panel.append(heading('连接配置',action('copy','复制模板',()=>copy(snippet),'ghost')),
    el('p','将脚本路径换成本机绝对路径，填入令牌。异机连接请填自己的 HTTPS 入口。'),
    el('pre',snippet),el('p','连接后从「蜂巢」中选择该成员。外部客户端需要主动调用工具查阅任务。'))
  host.replaceChildren(panel)
}

export function renderSettings(root,screen,ctx) {
  if (ctx.arriving || !root.querySelector('.settings-panel')) {
    const tabs=el('div',undefined,'settings-bar')
    for (const [page,title] of [['engines','模型'],['links','我的电脑'],['external','外部 Agent']]) {
      const b = button(title,()=>ctx.navigate(page))
      b.setAttribute('aria-pressed',String(screen===page))
      tabs.append(b)
    }
    tabs.append(action('settings','账号',ctx.account))
    root.replaceChildren(tabs,el('div',undefined,'settings-panel'))
  }
  const host = root.querySelector('.settings-panel')
  const {mutate,data} = ctx
  if (screen==='links') return renderLinks(host,{data,act:body=>mutate('link',body)})
  if (screen==='external') return external(host,ctx)
  const version=JSON.stringify(data.engines)
  if (host.dataset.version!==version) {
    host.dataset.version=version
    renderEngines(host,{data,act:body=>mutate('engine',body)})
  }
}
