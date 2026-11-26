import assert from 'node:assert/strict'
import test from 'node:test'

import { consumeAgentSse } from './agentSse.js'

test('preserves SSE event ids across split chunks for replay cursors', async () => {
  const encoder = new TextEncoder()
  const body = new ReadableStream({
    start(controller) {
      controller.enqueue(encoder.encode('id: 41\nevent: THINK\ndata: {"type":"THINK","data":{"content":"Inspect'))
      controller.enqueue(encoder.encode('ing"}}\n\nid: 42\nevent: FINAL\ndata: {"type":"FINAL","data":{"content":"Done"}}\n\n'))
      controller.close()
    }
  })
  const events = []

  await consumeAgentSse(body, event => events.push(event))

  assert.deepEqual(events, [
    { type: 'THINK', data: { content: 'Inspecting' }, eventId: '41' },
    { type: 'FINAL', data: { content: 'Done' }, eventId: '42' }
  ])
})

test('keepalive comment frames count as activity but never become events', async () => {
  const encoder = new TextEncoder()
  const body = new ReadableStream({
    start(controller) {
      controller.enqueue(encoder.encode(': keepalive\n\n'))
      controller.enqueue(encoder.encode('id: 7\nevent: THINK\ndata: {"type":"THINK","data":{"content":"Working"}}\n\n'))
      controller.enqueue(encoder.encode(': keepalive\n\n'))
      controller.close()
    }
  })
  const events = []
  let activity = 0

  await consumeAgentSse(body, event => events.push(event), () => { activity++ })

  assert.deepEqual(events, [{ type: 'THINK', data: { content: 'Working' }, eventId: '7' }])
  assert.equal(activity, 3)
})
