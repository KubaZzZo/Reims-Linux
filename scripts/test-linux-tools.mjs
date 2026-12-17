import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import { runInNewContext } from 'node:vm'

const read = path => readFileSync(new URL('../' + path, import.meta.url), 'utf8')
const { entry, contributes, permissions } = JSON.parse(read('plugin.json'))

test('one unconditional sidebar view and the existing VM command', () => {
  const views = contributes.views.filter(v => v.id === 'linux-tools')
  assert.equal(views.length, 1)
  assert.equal(views[0].location, 'sidebar')
  // Older hosts pass the entry through unchanged. New hosts also accept this prefix.
  assert.equal(views[0].entry, entry.panelDir + '/tools.html')
  assert.ok(!views[0].when)
  assert.equal(views[0].title['zh-CN'], 'Linux 工具')
  assert.equal(views[0].title['en-US'], 'Linux Tools')
  assert.ok(permissions.includes('ui:slot'))
  assert.equal(contributes.commands.filter(c => c.id === 'linux-manager').length, 1)
  assert.equal(contributes.menus.filter(m => m.slot === 'vm.toolbar' && m.command === 'linux-manager').length, 1)
})

test('reload, locale changes and double clicks dispatch once, only on user action', () => {
  const view = contributes.views.find(v => v.id === 'linux-tools')
  const html = read(view.entry)
  const script = html.split('<script>')[1].split('</script>')[0]
  const elements = Object.fromEntries([...html.matchAll(/ id="([^"]+)"/g)].map(m => [m[1], {}]))
  const document = { documentElement: { lang: 'en' }, getElementById: id => elements[id] }
  const calls = []
  const parent = { postMessage: msg => calls.push(structuredClone(msg)) }
  const window = { parent }
  let timeout
  const context = { document, window, crypto, setTimeout: fn => { timeout = fn }, clearTimeout: () => { timeout = null } }
  const send = (data, source = parent) => window.onmessage({ source, data })
  const reply = (id, fields, source) => send({ type: 'reims:rpc-result', id, ...fields }, source)
  for (let n = 0; n < 2; n++) runInNewContext(script, context)
  assert.equal(elements.label.textContent, 'Open manager')
  send({ type: 'reims:theme', locale: 'zh-CN' })
  assert.equal(elements.label.textContent, '打开管理窗口')
  assert.equal(calls.length, 0)
  elements.open.onclick()
  send({ type: 'reims:i18n', locale: 'zh-CN' })
  elements.open.onclick()
  assert.equal(calls.length, 1)
  const { id } = calls[0]
  assert.ok(typeof id === 'string' && id.length > 0)
  assert.deepEqual(calls[0], { type: 'reims:rpc', id, method: 'command.invoke', params: { command: 'linux-manager', args: {} } })
  reply(id, { ok: true, result: { pid: 1 } }, {})
  reply('unrelated', { ok: true })
  assert.ok(elements.open.disabled)
  reply(id, { ok: false, error: 'missing desktop' })
  assert.match(elements.status.textContent, /missing desktop/)
  assert.equal(timeout, null)
  elements.open.onclick()
  reply(id, { ok: true, result: { pid: 1 } })
  assert.ok(elements.open.disabled)
  timeout()
  assert.match(elements.status.textContent, /未收到/)
  elements.open.onclick()
  reply(calls[2].id, { ok: true, result: { pid: 42 } })
  assert.match(elements.status.textContent, /已启动/)
  assert.equal(elements.open.disabled, false)
  assert.equal(calls.length, 3)
})
