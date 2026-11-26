export const DIRECT_TERMINAL_TRANSCRIPT_RECOVERY = Object.freeze({
  maxAttempts: 3,
  retryDelayMs: 150
})

/**
 * 直连 Agent 流的空闲看门狗。后端 keepalive 周期是 labex.agent.task-event-heartbeat-ms（15s）；
 * 连续 6 帧没到就当连接已死，中断后由调用方按同一 task 的 durable 状态对账并改走 /subscribe。
 */
export const DIRECT_STREAM_IDLE_WATCHDOG = Object.freeze({
  idleMs: 90_000
})
