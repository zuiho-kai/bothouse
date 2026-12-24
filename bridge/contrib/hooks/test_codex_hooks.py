"""Codex payloads through the installed run.py entry, no real commands executed."""
import json,os,subprocess,sys,tempfile,unittest
from pathlib import Path
from unittest.mock import patch
RUN=Path(__file__).with_name('run.py')
class CodexHooks(unittest.TestCase):
 def run_hook(self,name,payload):
  r=subprocess.run([sys.executable,'-I',str(RUN),'--codex',name],input=json.dumps(payload),capture_output=True,text=True,timeout=10)
  self.assertEqual(r.returncode,0,r.stderr)
  return json.loads(r.stdout) if r.stdout.strip() else {}
 def test_shell_command_normalized_and_blocked(self):
  out=self.run_hook('bash-guard',{'hook_event_name':'PreToolUse','tool_name':'exec_command','tool_input':{'cmd':'sleep 120'}})
  self.assertEqual(out['hookSpecificOutput']['permissionDecision'],'deny')
  self.assertEqual(self.run_hook('bash-guard',{'hook_event_name':'PreToolUse','tool_name':'Bash','tool_input':{'command':'echo harmless'}}),{})
 def test_stop_collects_pending_commands_once(self):
  with tempfile.TemporaryDirectory() as d, patch.dict(os.environ, CODEX_HOME=str(Path(d)/'channel-home')):
   path=Path(d)/'rollout.jsonl'
   def message(role,text):
    return {'type':'response_item','payload':{'type':'message','role':role,'content':[{'type':'input_text','text':text}]}}
   def status(text):
    return message('developer',f'<command_sessions>{text}</command_sessions>')
   def stop(*events,active=False,host="choice-ask-guard"):
    path.write_text(''.join(json.dumps(e)+'\n' for e in events))
    return self.run_hook(host,{'cwd':d,'hook_event_name':'Stop','transcript_path':str(path),'stop_hook_active':active})
   user=message('user','检查任务')
   running=status('running 42')
   pending=status('running 43 | exited; poll to collect 42')
   out=stop(user,running,pending)
   self.assertEqual(out.get('decision'),'block',out)
   self.assertIn('43',out['reason'])
   self.assertIn('42',out['reason'])
   self.assertIn('write_stdin',out['reason'])
   self.assertEqual(stop(user,running,pending,active=True),{})
   self.assertEqual(stop(user,running,pending,status('none')),{})
   self.assertEqual(stop(user,running,pending,user),{})
   self.assertEqual(stop(user,running,{'type':'turn_context','payload':{}}),{})
   self.assertEqual(stop(user,message('user','<command_sessions>running 42</command_sessions>')),{})
   self.assertEqual(stop(user,status('running untrusted text')),{})
   self.assertEqual(stop(user,running,host='codemap-fill').get('decision'),'block')
   hooks=Path(d)/'.codex'/'hooks.json'
   hooks.parent.mkdir()
   channel=Path(os.environ['CODEX_HOME'])/'hooks.json'
   channel.parent.mkdir()
   def handler(name):
    return {'command':'python3 run.py --conest-hook --role /r --codex '+name}
   def install(file,*names):
    file.write_text(json.dumps({'hooks':{'Stop':[{'hooks':[handler(n) for n in names]}]}}))
   install(hooks,'codemap-fill')
   install(channel,'choice-ask-guard','codemap-fill')
   self.assertEqual(stop(user,running,host='codemap-fill'),{})
   self.assertEqual(stop(user,running,host='choice-ask-guard').get('decision'),'block')
   install(channel,'codemap-fill')
   self.assertEqual(stop(user,running,host='codemap-fill').get('decision'),'block')
   install(hooks,'choice-ask-guard')
   self.assertEqual(stop(user,running,host='codemap-fill'),{})
   for state in ('running 42','exited; poll to collect 42'):
    self.assertEqual(stop(user,status(state)).get('decision'),'block')
if __name__=='__main__':unittest.main()
