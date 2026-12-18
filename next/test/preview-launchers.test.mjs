import assert from 'node:assert/strict'
import { spawnSync } from 'node:child_process'
import { mkdir, mkdtemp, readFile, writeFile } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { dirname, join } from 'node:path'
import test from 'node:test'

// Exercise cmd.exe as shipped in a GitHub source archive and a Windows checkout.
// Stub the entrypoints so the suite never launches the user's browser.
for (const name of ['Start-Trial.cmd','Start-IM.cmd']) {
  test(name+' starts the requested preview from a Chinese path with LF and CRLF',
    {skip:process.platform!=='win32'}, async () => {
      const cwd=await mkdtemp(join(tmpdir(),'共栖 解压演练 '))
      const {SystemRoot,ComSpec}=process.env
      const PATH=dirname(process.execPath)+';'+join(SystemRoot,'System32')
      await mkdir(join(cwd,'examples'))
      await writeFile(join(cwd,'examples','try-import.txt'),'迁入演练\n')
      const stub='console.log("PREVIEW",JSON.stringify(process.argv.slice(2)))'
      await writeFile(join(cwd,'start.mjs'),stub)
      await writeFile(join(cwd,'examples','dual-entry.mjs'),stub)
      const script=await readFile(new URL('../'+name,import.meta.url),'utf8')
      for (const [label,eol] of [['LF','\n'],['CRLF','\r\n']]) {
        await writeFile(join(cwd,name),script.replace(/\r?\n/g,eol))
        const result=spawnSync(ComSpec,['/d','/c',name],{
          cwd,windowsHide:true,encoding:'utf8',input:'\n',timeout:10000,
          env:{SystemRoot,ComSpec,PATH,USERPROFILE:cwd},
        })
        assert.equal(result.status,0,label+' '+result.stdout+' '+result.stderr)
        assert.equal(result.stderr,'',label+' '+result.stderr)
        const args=JSON.parse(result.stdout.match(/^PREVIEW (.+)$/m)?.[1])
        if (name==='Start-Trial.cmd') assert.deepEqual(args,[
          '--config','try-import.json','--data',join(cwd,'.bothouse-next','try-import'),'--port','0','--open',
        ])
        else assert.deepEqual(args,['--open'])
      }
    })
}
