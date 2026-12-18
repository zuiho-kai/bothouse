import { randomUUID } from 'node:crypto'
import { field, UserError } from '../input.mjs'
import { plan, messagePrompt, taskPrompt, replyTo } from './briefs.mjs'
import { companion, groupMembers, progressFollowUp, receiptNumber, reviewIntent, taskLabel } from './companion.mjs'
import { createGroups } from './groups.mjs'
import { createMilestones, handoff } from './milestones.mjs'
import { createArtifactReviews } from './artifact-reviews.mjs'
import { createRegistry } from './registry.mjs'
import { createSessions } from './sessions.mjs'
import { createStreams } from './stream.mjs'
import { receiptPreview, receiptText } from '../work/receipt.mjs'
import { assignment } from './workflow.mjs'
import { workflowProgress } from '../unified-status.mjs'

const inventoryLimit = '文件清单只能盘点工作目录，不能代替模型参与分工、提案或复核'

function groupHeader({ id, title, mode, members, updatedAt, paused, mirror, tasks }) {
  return { id, title, mode, members, updatedAt, paused, mirror,
    tasks: tasks.map(({ id, status, assignee, progress, blocker, error }) => ({
      id, status, assignee, progress, blocker:receiptText(blocker,100), error:receiptText(error,100),
    })),
  }
}

// A group owns the shared brief and receipts. Queue rows are execution attempts.
// Routes back to a private room, including the one-off write grant, never sync.
export function createHive(db, { profiles, links, work, queue, home, now, notify }) {
  const registry = createRegistry(db, { profiles, links, now })
  const sessions = createSessions(db,{work,queue,now})
  const streams = createStreams(db,{now,authenticated:owner=>!!profiles.get(owner).webToken,
    isSession:(owner,id)=>!!sessions.get(owner,id)})
  const groups = createGroups(streams,{now})
  db.exec( `
    CREATE TABLE IF NOT EXISTS hive_routes (
      owner TEXT NOT NULL, id TEXT NOT NULL, role TEXT NOT NULL,
      source TEXT NOT NULL, writer TEXT, PRIMARY KEY(owner,id)
    ) STRICT;
    CREATE TABLE IF NOT EXISTS hive_origins (
      owner TEXT NOT NULL, group_id TEXT NOT NULL, kind TEXT NOT NULL, id TEXT NOT NULL,
      role TEXT NOT NULL, source TEXT NOT NULL, PRIMARY KEY(owner,group_id,kind,id)
    ) STRICT;
  `)
  const bind = db.prepare('INSERT OR IGNORE INTO hive_routes VALUES (?,?,?,?,?)')
  const destination = db.prepare('SELECT role,source,writer FROM hive_routes WHERE owner=? AND id=?')
  const remember = db.prepare('INSERT OR IGNORE INTO hive_origins VALUES (?,?,?,?,?,?)')
  const origin = db.prepare('SELECT role,source FROM hive_origins WHERE owner=? AND group_id=? AND kind=? AND id=?')
  const addedTasks = db.prepare("SELECT id FROM hive_origins WHERE owner=? AND group_id=? AND kind='task'")
  const routeIds = db.prepare('SELECT id FROM hive_routes WHERE owner=?')
  const roster = owner => new Map(registry.agents(owner).agents.map(a=>[a.id,a]))
  const reviews = createArtifactReviews(db, work, groups, roster)
  const members = (owner,group) => groupMembers(group,registry.agents(owner))
  const milestones = createMilestones({now,report,target,members})
  const names = registry => new Map([...registry].map(([id,a])=>[id,a.name]))

  function withUsage(owner, group, detail=false) {
    if (!group.workflow) return group
    const used = queue.attempts(owner,group.id)
    const blocked = used >= group.workflow.limit && group.tasks.some(t=>t.status==='open') &&
      !queue.activeGroup(owner,group.id).length
    const workflow = {...group.workflow,used,blocked}
    if (detail && !group.mirror) workflow.usage = queue.groupUsage(owner,group.id)
    return { ...group, workflow }
  }

  // Only the owner's board is cached. MCP reads still go through groups.get/list
  // with a member identity. Online state, activity and sessions change separately.
  const boards = new Map()
  function snapshot(owner, view) {
    const revision = streams.cursor(owner)
    let board = boards.get(owner)
    if (board?.revision !== revision) {
      const all = groups.list(owner)
      const busy = new Set(), waiting = new Set()
      for (const group of all) {
        if (group.mirror) continue
        for (const task of group.tasks) {
          if (task.status==='running') busy.add(task.assignee)
          if (task.status==='waiting') waiting.add(task.assignee)
        }
      }
      board = { revision, all, headers:all.map(groupHeader), busy, waiting, grants:reviews.flags(owner) }
      boards.set(owner,board)
    }
    const { agents,devices } = registry.agents(owner)
    const threads = view==='progress' ? [] : sessions.list(owner)
    const byAgent = new Map(threads.map(s=>[s.agentId,s]))
    // Explicit group assignments take precedence over ordinary work on the
    // same executor. Both lists keep claim order and contain only live jobs.
    const byAssignment = Map.groupBy(work.activity?.(owner) ?? [], job=>job.agent)
    const personal = byAssignment.get(undefined) ?? []
    for (const agent of agents) {
      agent.artifactReady = agent.kind === 'model' ? reviews.ready(owner,agent.device) : ''
      agent.session = byAgent.get(agent.id)
      const ordinary = personal.filter(job=>job.device===agent.device && job.kind===agent.kind &&
        (job.kind==='inventory' || (job.device==='local' ? job.model : job.device+'/'+job.model)===agent.model))
      agent.activities = (byAssignment.get(agent.id) ?? []).concat(ordinary)
      agent.activity = agent.activities[0] ?? null
      if (agent.status!=='offline') {
        if (board.busy.has(agent.id) || agent.activity) agent.status = 'busy'
        else if (board.waiting.has(agent.id)) agent.status = 'waiting'
      }
    }
    // The progress page links to details. Never include chat, private sessions,
    // mirrored assignments or the execution payloads in its polling response.
    if (view==='progress') return {
      agents:agents.map(({id,name,device,status})=>({id,name,device,status})),
      devices:devices.map(({id,name})=>({id,name})),
      groups:board.all.filter(g=>!g.mirror && g.tasks.length && !sessions.get(owner,g.id))
        .map(group=>group.workflow ? workflowProgress(withUsage(owner,group)) : ({
          id:group.id,title:group.title,paused:group.paused,
          tasks:group.tasks.map(({id,title,status,assignee,progress,dependsOn,revision,updatedAt,results})=>({
            id,title,status,assignee,progress,dependsOn,revision,updatedAt,
            preview:status==='done' ? receiptPreview(results.findLast(row=>row.revision===revision).text) : undefined,
          })),
        })),
    }
    const byGroup = new Map(threads.map(s=>[s.id,s]))
    const complete = !view || view==='hive'
    const selected = board.headers.map((header,i) => {
      const detail = complete || view==='group/'+header.id
      const group = withUsage(owner,board.all[i],detail)
      const row = detail ? group : header
      const result = { ...row, ...board.grants.get(header.id), session:byGroup.get(header.id) }
      if (group.workflow) {
        const {title,workflow} = workflowProgress(group)
        if (row===header) result.title = title
        result.workflow = { ...row.workflow, ...workflow }
      }
      return result
    })
    const result = {agents,devices,groups:selected,
      sessions:threads,idleMinutes:sessions.options(owner).idleMinutes}
    if (!view) result.events = selected.flatMap(g=>g.messages.map(m=>({...m,groupId:g.id})))
      .sort((a,b)=>b.at-a.at).slice(0,300)
    return result
  }

  function report(owner, group, route, key, text, delivered) {
    notify({owner, role:route.role, source:JSON.parse(route.source), group:group.id, delivered,
      ref:'hive:' + group.id + ':' + key, text:'「' + group.title + '」' + text})
  }

  // Backtrack to the most recent user turn, even if several agents relayed it.
  // A synced or legacy message with no local origin must never go to an old IM.
  function target(owner, group, route, {message,task}) {
    if (task) return origin.get(owner,group.id,'task',task) ?? route
    for (let i = group.messages.length - 1; i >= 0; i--) {
      const m = group.messages[i]
      if (m.id !== message) continue
      if (m.from === 'user') return origin.get(owner,group.id,'message',message) ?? {role:route.role,source:'{}'}
      message = m.replyTo
    }
    return {role:route.role,source:'{}'}
  }

  function announce(owner, group, route) {
    const latest = group.messages.at(-1)
    if (!latest) return
    const manual = latest.taskId && origin.get(owner,group.id,'task',latest.taskId)
    if (latest.type==='message') route = target(owner,group,route,{message:latest.id})
    else if (manual) route = manual
    if (['block','fail'].includes(latest.type)) {
      const agent = members(owner,group).get(latest.from)
      const task = group.tasks.find(t=>t.id===latest.taskId)
      const reason = latest.type==='block' ? '待你决定' : '执行失败'
      return report(owner,group,route,latest.id,reason + ' · ' + taskLabel(task) + ' · ' +
        (agent?.label ?? latest.from) + '\n' + latest.text)
    }
    if (latest.type==='message' && latest.from!=='user' && latest.to!=='all' && !latest.wake.length) {
      const agent = members(owner,group).get(latest.from)
      const sender = agent && agent.label!==agent.name ? agent.label + ' · ' : ''
      const note = latest.to==='user' ? '' : '转达已记录。为避免循环，没有再次唤起成员。\n'
      return report(owner,group,route,latest.id,sender + note + latest.text)
    }
    if (latest.type!=='deliver') return
    const team = members(owner,group)
    if (manual || group.mode==='chat') {
      const task = group.tasks.find(t=>t.id===latest.taskId)
      return report(owner,group,route,latest.id,'已收到 ' + (team.get(latest.from)?.label ?? latest.from) +
        ' 的回复，待你核对。\n' + taskLabel(task) + ' · ' + receiptNumber(latest.id) + '\n' + receiptText(latest.text,3000),true)
    }
    const added = new Set(addedTasks.all(owner,group.id).map(t=>t.id))
    const planned = group.tasks.filter(t=>!added.has(t.id))
    if (!planned.every(t=>t.status==='done')) {
      const text = handoff(group,planned,latest,team)
      if (text) report(owner,group,route,'handoff:'+planned.map(t=>t.revision).join(','),text)
      return
    }
    const final = planned.at(-1).id==='summary' ? planned.slice(-1) : planned
    const digest = final.flatMap(task=>task.results.filter(r=>r.revision===task.revision).map(r=>
      taskLabel(task) + ' · ' + (team.get(r.from)?.label ?? r.from) + ' · ' + receiptNumber(r.id) +
        '\n' + receiptText(r.text,1000))).join('\n')
    report(owner,group,route,'done:' + latest.id,'已收到 ' + planned.length + '/' + planned.length +
      ' 项回复，待你核对。\n' + receiptText(digest,3000),true)
  }

  // One transition may release several independent jobs. Never run a job merely
  // because a replica supplied an event or a background poll read the board.
  function schedule(owner, group, sent) {
    const route = destination.get(owner,group.id)
    if (!route || group.mirror) return
    const agents = roster(owner)
    const session = sessions.get(owner,group.id)
    if (session && !agents.has(session.agentId)) return sessions.end(owner,group.id)
    if (session && !sent) return
    milestones.watch(owner,group,route)
    const active = queue.activeGroup(owner,group.id)
    const byTask = new Map(group.tasks.map(t=>[t.id,t]))
    const answered = new Set(group.messages.filter(m=>m.replyTo && m.from!=='user').map(m=>m.replyTo+'|'+m.from))
    const pending = new Set()
    for (const j of active) {
      const h = j.source.hive, task = byTask.get(h.task)
      if (group.paused || !agents.has(h.agent) || (h.task && (task?.revision!==h.revision ||
          !['open','running'].includes(task.status) || task.assignee!==h.agent)) ||
          (h.message && answered.has(h.message+'|'+h.agent))) {
        work.cancelGroupJob(owner,j.id)
      } else pending.add(h.task ? 't:'+h.task : 'm:'+h.message)
    }
    if (group.paused) return
    const labels = names(agents)
    const grant = reviews.get(owner,group.id)
    let remaining = group.workflow ? group.workflow.limit - queue.attempts(owner,group.id) : Infinity
    function enqueue(h, text, edit=false, artifact) {
      const agent = agents.get(h.agent)
      const via = target(owner,group,route,h)
      if (!agent) {
        const key = h.task ? 'task:' + h.task + ':' + h.revision : 'message:' + h.message
        return report(owner,group,via,'unavailable:'+key,group.workflow
          ? '执行成员已移除。可转派给群内其他合适成员，换用新成员请新建一轮验收。'
          : '执行成员已移除，请转派给其他成员。')
      }
      if (agent.kind==='mcp') return
      if (remaining <= 0) {
        return report(owner,group,via,'limit:'+group.workflow.limit,
          '执行次数已达上限（' + group.workflow.limit + ' 次），未继续派工。可在群内查看回执或增加上限。')
      }
      work.schedule(owner,via.role,{
        id:randomUUID(), source:{hive:{group:group.id,...h}}, model:agent.kind==='model' ? agent.model : undefined,
        device:agent.device, workspace:group.workspace, text:receiptText(text,32000), edit, artifact,
      })
      remaining--
    }
    for (const task of group.tasks) {
      const removed = task.status==='running' && !agents.has(task.assignee)
      if (!task.assignee || (!removed && task.status!=='open') || pending.has('t:'+task.id)) continue
      if (task.dependsOn.some(key=>byTask.get(key).status!=='done')) continue
      const edit = task.id==='draft' && route.writer===task.assignee && task.revision===1
      const artifact = reviews.request(owner,grant,group,task)
      enqueue({agent:task.assignee, task:task.id, revision:task.revision}, taskPrompt(group,task,labels,artifact),edit,artifact)
    }
    for (const m of group.messages) {
      if (session && m.id!==sent) continue
      if (!m.wake.length || pending.has('m:'+m.id) || answered.has(m.id+'|'+m.to)) continue
      enqueue({agent:m.to,message:m.id},messagePrompt(group,m,labels,session))
    }
  }

  function openSession(owner,agentId,role,via) {
    const member = roster(owner).get(agentId)
    if (!member) throw new UserError('成员已移除，请重新选择',409)
    if (member.kind==='inventory') throw new UserError('文件清单只能盘点工作目录，无法进行单独会话')
    const current = sessions.thread(owner,agentId)
    let group
    if (current) group = groups.get(owner,current)
    else {
      const title = member.name + ' · 单独会话'
      group = groups.list(owner).find(g=>g.members.length===1 && g.members[0]===agentId &&
        !g.mirror && g.mode==='chat' && !g.paused && !g.tasks.length && !g.goal && !g.workspace &&
        (g.messages.length || g.title===title) && g.messages.every(m=>m.private) &&
        destination.get(owner,g.id)) ?? change(owner,{op:'create',title,members:[agentId]},'user',role,via)
      sessions.bind(owner,group.id,agentId)
    }
    return { ...group, session:sessions.view(owner,group.id) }
  }

  function change(owner, input, actor='user', role=home.defaultRole(owner), via={platform:'web'}, fromChat=false) {
    if (actor==='user') {
      if (input.op==='session') return openSession(owner,input.agentId,role,via)
      if (input.op==='end-all') return sessions.endAll(owner)
      if (input.op==='session-timeout') return sessions.timeout(owner,input.idleMinutes)
      if (input.op==='end-session') {
        const group = groups.get(owner,input.id)
        if (!sessions.get(owner,group.id)) throw new UserError('普通群请使用暂停操作',409)
        sessions.end(owner,group.id)
        return { ...group, session:sessions.view(owner,group.id) }
      }
    }
    const creating = input.op==='create'
    const web = actor==='user' && via.platform==='web' && !fromChat
    const session = !creating && sessions.get(owner,field(input.id,'编号',256))
    if (session) {
      if (input.op!=='message') throw new UserError('单独会话只支持收发消息，请另建群进行协作',409)
      if (actor!=='user' && session.endedAt!==null) throw new UserError('会话已结束',409)
      const to = actor==='user' ? session.agentId : 'user'
      if (input.to && input.to!==to) throw new UserError('单独会话只能向对方发消息',409)
      input = {...input,to,private:true}
    }
    if (!creating && !session && ['join','message','deliver','evaluate','extend'].includes(input.op)) {
      const current = groups.get(owner,input.id)
      if (current.workflow) {
        if (input.op==='join') throw new UserError('请为新的成员组合新建一轮验收。')
        if (input.op==='deliver' && actor==='user') throw new UserError('请等待执行端交回结果。',403)
        if (input.op==='message' && input.to && !['all','user'].includes(input.to) &&
            queue.attempts(owner,current.id)>=current.workflow.limit) {
          if (actor==='user') throw new UserError('执行次数已达上限，请先核对已用次数。',409)
          input = {...input,to:'user',text:'达到执行次数上限，未转交。\n'+input.text}
        }
      }
    }
    // An owner chooses the executor. Only the executor can acknowledge pickup.
    if (actor==='user' && input.op==='claim') {
      const current = groups.get(owner,input.id)
      if (current.messages.some(m=>m.id===input.requestId && m.type==='assign' && m.from==='user')) return current
      const task = current.tasks.find(t=>t.id===input.taskId)
      if (task?.status!=='open') throw new UserError('任务已被认领',409)
      if (task.assignee) {
        if (input.assignee && task.assignee!==input.assignee) throw new UserError('请使用转派更换执行成员',409)
        // The device has not picked this up yet. Keep the pending attempt and its original grant.
        return current
      }
      input = {...input,op:'assign'}
    }
    const recipient = input.op==='message' ? input.to : input.assignee
    if (recipient && recipient!=='all' && recipient!=='user') {
      const member = roster(owner).get(recipient)
      if (!member) throw new UserError('成员已移除，请重新选择',409)
      if (input.op!=='message' && member.kind==='inventory' && groups.get(owner,input.id).mode!=='chat')
        throw new UserError(inventoryLimit)
    }
    let writer = null
    if (creating || input.op==='join') {
      const agents = roster(owner)
      if (!Array.isArray(input.members) || !input.members.length || input.members.length>16 ||
          input.members.some(id=>!agents.has(id))) throw new UserError('请选择本人设备上 1 到 16 位可用成员')
      const mode = creating ? input.mode ?? 'chat' : groups.get(owner,input.id).mode
      if (mode!=='chat' && input.members.some(id=>agents.get(id).kind==='inventory'))
        throw new UserError(inventoryLimit)
      if (creating && mode!=='chat') {
        if (new Set(input.members).size<2) throw new UserError('分工需要至少两位不同的成员')
        if (!input.goal?.trim()) throw new UserError('请填写协作目标')
        input = assignment(input,agents)
      }
      if (creating && mode==='chat' && input.workflow) throw new UserError('请先选择分工、独立方案或审阅。')
      if (creating) reviews.authorize(owner,input,web,agents)
      if (creating && input.edit) {
        const author = agents.get(input.lead)
        if (!web || input.mode!=='review' || author.kind!=='model' ||
            !links.list(owner).some(d=>d.id===author.device && d.editable))
          throw new UserError('只有明确授权的执行电脑可以写入，审阅人只读。',403)
        writer = author.id
      }
    }
    if (!creating && actor==='user') reviews.guard(owner,input,web)
    const local = actor==='user' && (input.op==='task' || input.op==='message')
    if (local && !input.requestId) input = {...input,requestId:randomUUID()}
    let group = groups.change(owner,input,actor)
    const id = group.id
    let sent
    if (local) {
      const key = input.op==='task' ? input.taskId ?? input.requestId : input.requestId
      if (remember.run(owner,id,input.op,key.trim(),role,JSON.stringify(via)).changes) sent = key.trim()
    }
    if (session && (sent || actor!=='user')) sessions.touch(owner,id)
    if (creating) {
      const fresh = bind.run(owner,id,role,JSON.stringify(via),writer).changes
      if (fresh) {
        const parts = plan(group,names(roster(owner)),input)
        if (input.artifact === true) reviews.save(owner,id,parts,input.check)
        for (const part of parts) {
          group = groups.change(owner,{op:'task',id,...part})
        }
      }
    }
    const full = actor==='user' ? group : groups.get(owner,id)
    const route = destination.get(owner,id)
    if (route && actor!=='user') announce(owner,full,route)
    schedule(owner,full,sent)
    return session ? { ...group, session:sessions.view(owner,id) } : withUsage(owner,group,actor==='user')
  }

  function started(job) {
    const h = job.source.hive
    if (!h.task) return
    const current = groups.get(job.owner,h.group).tasks.find(t=>t.id===h.task)
    if (current.status==='open') {
      const group = groups.change(job.owner,{ op:'claim',id:h.group, taskId:h.task,
        revision:h.revision, requestId:'claim-'+job.id },h.agent)
      milestones.watch(job.owner,group,destination.get(job.owner,h.group))
    }
  }

  function finish(job, kind) {
    const h = job.source.hive, owner=job.owner
    const group = groups.get(owner,h.group)
    const route = destination.get(owner,h.group)
    const task = group.tasks.find(t=>t.id===h.task)
    if (group.paused || (h.task && task?.revision!==h.revision)) return
    if (kind==='waiting') {
      const device = links.list(owner).find(d=>d.id===job.device)
      const subject = task ? taskLabel(task) : '消息 ' + receiptNumber(h.message)
      report(owner,group,target(owner,group,route,h),'waiting:'+job.id,subject + ' · ' +
        (device?.name ?? job.device) + ' 还没接单，可以等它上线或转给别人。')
      return
    }
    const ok = job.status==='done'
    const text = ok ? job.result : (job.error || '设备失联，未收到完整结果，请核对后决定是否重试。')
    const requestId = 'receipt-'+job.id
    if (task) {
      const op = !ok ? 'fail' : /^(?:需要决定|等你决定|待确认)[：:]/u.test(text) ? 'block' : 'deliver'
      change(owner,{op,id:h.group,taskId:h.task,text,revision:h.revision,requestId},h.agent)
    } else {
      const parent = group.messages.find(m=>m.id===h.message)
      const reply = ok ? replyTo(group,parent,names(roster(owner)),text)
        : {op:'message',id:h.group,to:'user',replyTo:parent.id,private:parent.private,text:'执行未完成。'+text}
      change(owner,{...reply,requestId},h.agent)
    }
  }

  function reconcile(owner) {
    for (const {id} of routeIds.all(owner)) schedule(owner,groups.get(owner,id))
  }

  return {
    snapshot, change, finish, started, reconcile, checkProgress:milestones.check, sync:streams.sync, registry,
    cursor:owner=>[streams.cursor(owner),sessions.options(owner).revision,registry.cursor(owner),
      Object.keys(profiles.get(owner).devices).map(device=>reviews.ready(owner,device)).join(','),
      work.activityCursor?.(owner) ?? 0].join('.'),
    start() {
      sessions.start()
      for (const owner of profiles.keys()) reconcile(owner)
    },
    stop:sessions.stop,
    async mcp(req, body) {
      const {owner,id:agent} = registry.authorize(req)
      const { dispatchMcp } = await import('./mcp.mjs')
      return dispatchMcp({owner,agent,groups:{...groups,change}},body)
    },
    async speak(owner,role,text,source) {
      const entry = reviewIntent.test(text) || /群|蜂巢|成员|设备|伙伴|智能体|汇总|方案|分工|分头|谁在|谁有|谁空|负责/u.test(text)
      if (!entry && !progressFollowUp.test(text) && !/进展|卡在|进度|传话|说一声|发消息|转告|通知|补一句|告诉|发到|发给|打个招呼|决定|私信|暂停|喊停|继续|恢复|工作目录|文件夹/u.test(text)) return null
      const context = snapshot(owner,'hive')
      if (!context.groups.length && !entry) return null
      return companion(text,{ ...context,
        recentGroup(includeReceipt) {
          // The current user message was just saved. A receipt can answer a
          // progress question or ask for a decision, but cannot steer "继续".
          const prior = home.messages(owner,role).slice(0,-1)
          const last = includeReceipt ? prior.at(-1) : prior.findLast(m=>m.from!=='notice')
          return last?.group
        },
        act:profiles.get(owner).legacyIntake===true ? payload=>change(owner,payload,'user',role,source,true) : undefined })
    },
  }
}
