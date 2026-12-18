import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import { runInNewContext } from 'node:vm'
import { setImmediate } from 'node:timers/promises'

const read = file => readFileSync(new URL('../'+file, import.meta.url), 'utf8')
const { entry, contributes, permissions } = JSON.parse(read('plugin.json'))
const panel = contributes.panels.find(p => p.id === 'linux-tools')
const html = read(entry.panelDir+'/'+panel.entry)
const vm = 'community.driver.reims-linux:ubuntu-dev'
const config = {cpus:4, memory_mib:4096, gpu:'auto', ssh_port:2226, port_forwards:'', tasks:{}}

test('tools are contributed only to the VM card', () => {
  assert.equal(panel.slot,'vm.card')
  assert.equal(panel.entry,'tools.html')
  assert.equal(contributes.panels.length,1)
  assert.ok(!contributes.views?.length && !contributes.menus?.length)
  assert.ok(permissions.includes('ui:slot') && permissions.includes('vm:read'))
  assert.equal(contributes.commands.filter(c => c.id === 'linux-tools').length,1)
  assert.doesNotMatch(html,/linux-manager|ui\.navigate|vm\.list/)
})

function fixture() {
  const nodes = [...html.matchAll(/<(?:button|span|div|p|main|select|input|code|strong|small|option)\b[^>]*>/g)].map(([tag]) => {
    const node = {dataset:{}, value:'', hidden:tag.includes(' hidden'), setAttribute(k,v){this[k]=v}, focus(){}, scrollIntoView(){}}
    for (const [,key,value] of tag.matchAll(/([a-z-]+)="([^"]*)"/g)) {
      if (key.startsWith('data-')) node.dataset[key.slice(5)] = value
      else node[key] = value
    }
    if (tag.startsWith('<input') || tag.startsWith('<select')) {
      let value=node.value
      Object.defineProperty(node,'value',{get:()=>value,set:v=>{value=String(v)}})
    }
    return node
  })
  const el = Object.fromEntries(nodes.filter(n=>n.id).map(n=>[n.id,n]))
  const calls=[], timers=new Set()
  const document = {
    documentElement:{lang:'en',classList:{toggle(){}},style:{setProperty(){}}},
    getElementById:id=>el[id],querySelector:()=>nodes[0],addEventListener(){},
    querySelectorAll:selector=>nodes.filter(n=>Object.hasOwn(n.dataset,selector.slice(6,-1)))
  }
  const parent={postMessage:msg=>calls.push(structuredClone(msg))}
  const window={parent}
  const context={document,window,crypto,ResizeObserver:class { observe(){} },
    setTimeout:fn=>{timers.add(fn);return fn},clearTimeout:fn=>timers.delete(fn)}
  const script=html.split('<script>')[1].split('</script>')[0]
  for(let i=0;i<2;i++) runInNewContext(script,context)
  const send=(data,source=parent)=>window.onmessage({source,data})
  const reply=async(result,id=calls.at(-1).id,source)=>{
    send({type:'reims:rpc-result',ok:true,id,result},source)
    await setImmediate()
  }
  const select=(state='stopped',name=vm,source)=>send({type:'reims:vm',vm:name,state},source)
  const op=key=>nodes.find(n=>n.dataset.op===key)
  return {el,send,calls,timers,reply,select,op}
}

test('initialization and settings are scoped, deduplicated and ignore late responses',async()=>{
  const {el,send,calls,timers,reply,select}=fixture()
  select('running',vm,{})
  select('running','macos:ubuntu-dev')
  send({type:'reims:theme',locale:'zh-CN'})
  assert.equal(calls.length,0)
  select(); select()
  assert.deepEqual(calls[0].params,{command:'linux-tools',args:{vm:'ubuntu-dev',op:'read'}})
  assert.equal(calls[0].method,'command.invoke')
  await reply(config,'unrelated');await reply(config,calls[0].id,{})
  assert.ok(el.save.disabled)
  await reply(config)
  assert.equal(timers.size,0)
  assert.equal(el.save.disabled,false)
  select('running','community.driver.reims-linux:other')
  send({type:'reims:settings'})
  assert.equal(el.settings.hidden,false)
  el.cpus.value='6'
  el.save.onclick();el.save.onclick()
  send({type:'reims:i18n',locale:'zh-CN'})
  assert.equal(calls.length,2)
  assert.equal(calls[1].params.args.cpus,'6')
  assert.equal(calls[1].params.args.vm,'ubuntu-dev')
  assert.equal(calls[1].params.args.op,'save')
  send({type:'reims:rpc-result',id:calls[1].id,ok:false,error:'port conflict'})
  await setImmediate()
  assert.equal(el.message.textContent,'port conflict')
  el.save.onclick()
  ;[...timers][0]()
  await setImmediate()
  assert.match(el.message.textContent,/超时/)
  await reply(true)
  assert.equal(calls.length,3)
  el.save.onclick();await reply(true)
  assert.equal(calls[4].type,'reims:saved')
  await reply({...config,cpus:6})
  assert.equal(el.settings.hidden,true)
  assert.equal(el.cpus.value,'6')
})

test('a state change during a read refreshes once and missing tools give a recovery hint',async()=>{
  const {el,send,calls,reply,select,op}=fixture()
  send({type:'reims:theme',locale:'zh-CN'})
  select();select('starting');select('running')
  await reply(config)
  assert.equal(calls.length,2)
  await reply(config)
  el.user.value='demo';el.identity.value='key-path';el.known.value='known-path'
  op('detect').onclick()
  send({type:'reims:rpc-result',id:calls.at(-1).id,ok:false,error:'desktop tool version mismatch: reims-guest'})
  await setImmediate()
  assert.match(el.message.textContent,/同批/)
})

test('running VM locks hardware, asks for connection details, confirms clipboard and stops by VM',async()=>{
  const {el,calls,reply,select,op}=fixture()
  select();await reply(config)
  assert.ok(op('detect').disabled && el.clipboard.disabled)
  select('running');await reply(config)
  assert.ok(el.save.disabled && !el.clipboard.disabled)
  op('detect').onclick()
  assert.equal(el.auth.hidden,false)
  assert.equal(calls.length,2)
  el.user.value='demo';el.identity.value='key-path';el.known.value='known-path';el.direction.value='host-to-guest'
  el.clipboard.onclick()
  assert.equal(el.confirm.hidden,false)
  assert.equal(calls.length,2)
  el.accept.onclick()
  assert.equal(calls[2].params.args.op,'clipboard')
  await reply(true);await reply({clipboard:'connecting',direction:'host-to-guest'})
  assert.equal(el.clipboard['aria-checked'],'true')
  el.clipboard.onclick()
  assert.deepEqual(calls.at(-1).params.args,{vm:'ubuntu-dev',op:'stop',task:'clipboard'})
  await reply(true);await reply({})
  assert.equal(el.clipboard['aria-checked'],'false')
})

test('inline edits patch only changed fields and merge a host refresh',async()=>{
  const {el,calls,reply,select,send}=fixture()
  select();await reply({...config,port_forwards:'18080:8080'})
  el.port_forwards.value=''
  send({type:'reims:settings-changed'})
  await reply({...config,cpus:8,port_forwards:'18080:8080'})
  assert.equal(el.cpus.value,'8')
  assert.equal(el.port_forwards.value,'')
  el.save.onclick()
  assert.deepEqual(calls.at(-1).params.args,{vm:'ubuntu-dev',op:'save',partial:'yes',port_forwards:''})
})

test('clipboard remains stoppable while the first two status requests fail',async()=>{
  const {el,calls,reply,select,send,timers}=fixture()
  select('running');await reply(config)
  el.user.value='demo';el.identity.value='key';el.known.value='hosts'
  el.clipboard.onclick();el.accept.onclick();await reply(true)
  for (let i=0;i<2;i++) {
    assert.equal(calls.at(-1).params.args.op,'poll')
    send({type:'reims:rpc-result',id:calls.at(-1).id,ok:false,error:'unavailable'})
    await setImmediate()
    assert.equal(el.clipboard['aria-checked'],'true')
    assert.equal(el.clipboard.disabled,false)
    assert.equal(el.retry.hidden,false)
    assert.equal(timers.size,1)
    if (i===0) {const tick=[...timers][0];timers.delete(tick);tick()}
  }
  el.clipboard.onclick()
  assert.deepEqual(calls.at(-1).params.args,{vm:'ubuntu-dev',op:'stop',task:'clipboard'})
  await reply(true);await reply({})
  assert.equal(el.clipboard['aria-checked'],'false')
  assert.equal(timers.size,0)
})

test('a new panel reflects active share permissions, including older snapshots',async()=>{
  for (const shareMode of ['ro','rw',undefined]) {
    const {el,select,reply}=fixture()
    select('running');await reply({...config,tasks:{share:'active',shareOp:'share',port:'9443',shareMode}})
    assert.equal(el.write.disabled,true)
    assert.equal(el.write.checked,shareMode==='rw')
    assert.equal(el.write.indeterminate,!shareMode)
    assert.equal(el.share.disabled,false)
  }
})

test('stop does not wait for a hung poll and ignores its late response',async()=>{
  const {el,calls,reply,select}=fixture()
  select('running');await reply(config)
  el.user.value='demo';el.identity.value='key';el.known.value='hosts'
  el.clipboard.onclick();el.accept.onclick();await reply(true)
  const first=calls.at(-1)
  assert.equal(first.params.args.op,'poll')
  assert.equal(el.clipboard.disabled,false)
  el.clipboard.onclick();await reply(true);await reply({})
  await reply({clipboard:'active'},first.id)
  assert.equal(el.clipboard['aria-checked'],'false')
})
