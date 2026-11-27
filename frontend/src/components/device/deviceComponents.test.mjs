import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'
import test from 'node:test'

const COMPONENT_DIR = new URL('./', import.meta.url)
const VIEW_URL = new URL('../../views/Devices.vue', import.meta.url)
const ROUTER_URL = new URL('../../router/index.js', import.meta.url)
const API_URL = new URL('../../api/index.js', import.meta.url)

const COMPONENTS = ['DevicePairCard.vue', 'DeviceListCard.vue', 'DeviceSetupGuide.vue', 'DeviceRevokeDialog.vue']

async function readComponent(name) {
  return readFile(new URL(name, COMPONENT_DIR), 'utf8')
}

test('device components and view style themselves only through theme tokens', async () => {
  const targets = await Promise.all([
    ...COMPONENTS.map(async name => ({ name, source: await readComponent(name) })),
    readFile(VIEW_URL, 'utf8').then(source => ({ name: 'Devices.vue', source }))
  ])
  for (const { name, source } of targets) {
    const style = source.slice(source.indexOf('<style'))
    assert.ok(style.includes('var(--theme-'), `${name} must use theme variables`)
    const hardCoded = style.match(/#[0-9a-fA-F]{3,8}\b|\brgba?\(|\bhsla?\(/g) ?? []
    assert.deepEqual(hardCoded, [], `${name} must not hardcode colors`)
  }
})

test('device components never call axios, fetch, or api module directly', async () => {
  for (const name of COMPONENTS) {
    const source = await readComponent(name)
    assert.ok(!source.includes('axios'), `${name} must not import axios`)
    assert.ok(!/@\/api/.test(source), `${name} must not import api module`)
    assert.ok(!source.includes('fetch('), `${name} must not call fetch`)
    assert.ok(source.includes('唯一职责'), `${name} must declare its single responsibility`)
  }
})

test('DevicePairCard disables copy when expired and delegates issue/copy actions', async () => {
  const source = await readComponent('DevicePairCard.vue')
  assert.match(source, /:disabled="!canCopy"/)
  assert.match(source, /配对码已过期，请点击「重新生成」/)
  assert.match(source, /emit\('issue'\)/)
  assert.match(source, /emit\('copy'\)/)
})

test('DeviceListCard renders confirm button only for pending rows and shows 3-step daemon guide when empty', async () => {
  const [listCard, guide, constants] = await Promise.all([
    readComponent('DeviceListCard.vue'),
    readComponent('DeviceSetupGuide.vue'),
    readFile(new URL('../../constants/device.js', import.meta.url), 'utf8')
  ])
  assert.match(listCard, /v-if="canConfirmDevice\(device\)"/)
  assert.match(listCard, /确认添加/)
  assert.match(listCard, /待确认/)
  assert.match(listCard, /device\.online/)
  assert.match(listCard, /deviceOsLabel\(device\.os\)/)
  assert.match(listCard, /device\.hostname/)
  assert.match(listCard, /device\.daemonVersion/)
  assert.match(listCard, /formatDeviceTime\(device\.lastSeenAt\)/)
  assert.match(listCard, /<DeviceSetupGuide/)
  assert.match(guide, /DAEMON_GUIDE_DOWNLOAD/)
  assert.match(guide, /DAEMON_GUIDE_PAIR/)
  assert.match(guide, /DAEMON_GUIDE_RUN/)
  assert.match(guide, /DAEMON_RUN_COMMAND/)
  assert.doesNotMatch(guide, /github\.com|尚未配对|保持终端窗口开着/, 'DeviceSetupGuide must import copy and URL from constants/device.js')
  assert.match(constants, /DAEMON_RELEASE_URL/)
  assert.match(constants, /保持终端窗口开着/)
})

test('DeviceRevokeDialog warns about immediate kick and exposes cancel/confirm', async () => {
  const source = await readComponent('DeviceRevokeDialog.vue')
  assert.match(source, /吊销后该设备立即被踢下线，需要重新配对/)
  assert.match(source, /emit\('cancel'\)/)
  assert.match(source, /emit\('confirm'\)/)
})

test('Devices view manages lifecycle polling and router protects /devices with auth', async () => {
  const [view, router, api] = await Promise.all([
    readFile(VIEW_URL, 'utf8'),
    readFile(ROUTER_URL, 'utf8'),
    readFile(API_URL, 'utf8')
  ])
  assert.match(view, /onMounted\(\(\) => \{\s*void start\(\)\s*\}\)/)
  assert.match(view, /onBeforeUnmount\(\(\) => \{\s*stop\(\)\s*\}\)/)
  assert.match(view, /useDeviceManager\(\{/)
  assert.match(router, /path:\s*'\/devices',\s*name:\s*'Devices',\s*component:\s*Devices,\s*meta:\s*\{\s*requiresAuth:\s*true/)
  assert.match(api, /export const deviceApi = \{[\s\S]*\/devices\/pair-code[\s\S]*request\.get\('\/devices',\s*\{\s*silent:\s*true\s*\}\)[\s\S]*\/confirm[\s\S]*request\.delete\('\/devices\/'/)
  assert.doesNotMatch(api, /request\.(get|post|put|delete)\([^)]*\/devices\/register/, 'frontend must never call daemon-only /devices/register')
})
