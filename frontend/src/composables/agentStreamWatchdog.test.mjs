import assert from 'node:assert/strict'
import test from 'node:test'

import { createIdleWatchdog } from './agentStreamWatchdog.js'

const wait = ms => new Promise(resolve => setTimeout(resolve, ms))

test('idle watchdog fires once when no activity arrives within the window', async () => {
  let fired = 0
  const watchdog = createIdleWatchdog({ idleMs: 15, onIdle: () => { fired++ } })
  watchdog.touch()
  await wait(40)

  assert.equal(fired, 1)
  assert.equal(watchdog.triggered, true)
  watchdog.dispose()
})

test('each activity pushes the deadline back and dispose cancels it', async () => {
  let fired = 0
  const watchdog = createIdleWatchdog({ idleMs: 30, onIdle: () => { fired++ } })
  watchdog.touch()
  await wait(20)
  watchdog.touch()
  await wait(20)
  watchdog.touch()
  watchdog.dispose()
  await wait(60)

  assert.equal(fired, 0)
  assert.equal(watchdog.triggered, false)
})

test('the watchdog only arms after the first byte so queueing is not mistaken for a dead stream', async () => {
  let fired = 0
  const watchdog = createIdleWatchdog({ idleMs: 10, onIdle: () => { fired++ } })
  await wait(30)

  assert.equal(fired, 0)
  watchdog.dispose()
})
