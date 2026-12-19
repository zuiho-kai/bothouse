// Recognise a handoff at a clause boundary. A mention of a background
// service, quoted instruction or question isn't permission to start work.
const later = /(?:[做弄写跑查理算看搞][好完]|完成|结束|有了?结果|结果出来)(?:了|以后|后|再|就|时)*(?:回来)?(?:叫|喊|告诉|通知|提醒|回复|发给|回)(?:一下)?我(?:一声|一下|一条消息|就行|吧|哦|啊)*[。！!]*$/u
const background = /^(?:(?:放|转|丢|扔|挂|交|移)(?:在|到|给)|在|到|去)?(?:后台(?!开发|服务|管理|系统|接口|代码|页面|登录|进程)|异步(?!请求|函数|编程|接口|任务队列))/u
const polite = /^(?:请你?|麻烦你?|劳烦你?|你先|帮我|替我|给我|先|去|再|直接|慢慢|顺便)\s*/u
const action = /(?:把|将|跑|做|写|查|看|读|算|处理|执行|分析|测试|整理|复核|核对|检查|总结|审阅|评估|生成|对比|比较|搜|研究|起草|准备|汇总)/u
const target = new RegExp(String.raw`^(?:让|叫|用|在|到|交给|由|派给|拿到|送到|放在|放到|指定|安排)\s*(.{1,100}?)(?=\s*(?:在?后台|异步|帮我|替我|给我|先|慢慢|直接|${action.source}|$))`, 'u')
const startsTask = new RegExp('^' + action.source, 'u')
const computer = /^([a-zA-Z0-9_.-]+|.{1,40}?(?:电脑|设备|机器|主机|工作站|笔记本|服务器))\s*(?=在?后台|异步)/u

export function backgroundRequest({ text, engine, devices }) {
  const followUp = later.test(text)
  if (!followUp && !/后台|异步/u.test(text)) return
  if (/^\/|[\n?？“”‘’「」『』"'\x60]|(?:吗|呢|么|好不好|行不行)[。！!]*$/u.test(text)) return
  if (/^(?:我|你|他|她|别人|有人|同事)(?:说|问|提到)|不(?:要|用|必|许|准|需要|可以|想)|先不|暂不|(?:^|[先请暂你，,])别|别(?:在|再|让|用|帮|做|跑|执行|后台|异步|派)|请勿|禁止|取消|等我确认|是否|是不是|能不能|能否|会不会|可不可以|怎么|如何|什么|如果|假如/u.test(text)) return
  if (/^(?:请你?|麻烦你?)?(?:帮我)?(?:翻译|改写|复述|解释|润色)(?:这句|这段|一下|下面)|^在?后台.*(?:多久|哪[个些]|几[个项]|有没有)/u.test(text)) return

  let explicit = false
  const names = []
  for (const [index, clause] of text.split(/[，,。；;！!]/u).entries()) {
    let rest = clause.trim(), asked = false
    while (rest) {
      const intro = rest.match(polite)
      const marker = rest.match(background)
      // In “把文件交给电脑…” the object precedes the routing instruction.
      const object = rest.match(/^[把将].+?(?=交给|派给|拿到|送到|放在|放到|转到|在后台|在.{1,60}上)/u)
      if (marker) explicit = true
      if (intro || object) asked = true
      const prefix = marker || intro || object
      const choice = !prefix && (rest.match(target) || rest.match(computer))
      if (!prefix && !choice) break
      if (choice) {
        const name = choice[1].trim().replace(/\s*上(?:的|用)\s*/u,'/').replace(/\s*上$/u,'')
        // “在 X 上” names a machine even when a local model happens to be called X.
        const machine = /^(?:在|到|拿到|送到|放在|放到)|(?:电脑|设备|机器|主机|工作站|笔记本|服务器)上?$/u.test(choice[0])
        names.push({name, machine})
      }
      rest = rest.slice((prefix || choice)[0].length).trimStart()
    }
    // “后台跑任务挺费电的” describes a process. A bare verb requires
    // an explicit hand-back instruction or a destination, not just 后台.
    if (index === 0 && (!rest || later.exec(rest)?.index === 0 ||
        !asked && !names.length && !(followUp && startsTask.test(rest)))) return
  }
  if (!explicit && !followUp) return

  // Resolve the entire target, never a substring of an unknown device name.
  // A foreground selection is a default only when no target was specified.
  const options = devices().flatMap(({id, name, models}) => models.map(model => {
    const key = id === 'local' ? model : id + '/' + model
    const aliases = [id, name, ...(id === 'local' ? ['本机','本地'] : [])]
    return { device:id, model, key, aliases:[...aliases, ...aliases.map(a => a + '/' + model)] }
  }))
  const matches = options.filter(option => names.length
    ? names.every(({name,machine}) => option.aliases.includes(name) || !machine && option.model === name)
    : option.key === engine)
  // On one named computer the current model can break a tie. Never pick
  // between two different computers that happen to share a display name.
  const selected = matches.length === 1 ? matches[0] : matches.every(m=>m.device===matches[0].device)
    && matches.find(m=>m.key===engine)
  if (engine === '' && options.length)
    return {prompt:'尚未派出。当前选择了本地工具。请先选择模型，再发送这条任务。'}
  if (!selected) {
    const choices = options.map(o => o.key).join('、')
    return { prompt: choices
      ? '尚未派出。请指定一台设备和一个模型，用 /后台 模型名 任务内容 重新提交。可选 ' + choices + '。'
      : '尚未派出。请先连接可用的模型，再发一次任务。' }
  }
  const {device,model} = selected
  return { request:{ kind:'model', device, model, text } }
}
