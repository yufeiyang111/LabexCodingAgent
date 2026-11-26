/**
 * 直连 Agent 流的空闲看门狗。后端每 15s 发一帧 keepalive 注释，所以"有字节到达"就是"连接活着"；
 * 超过 idleMs 没有任何字节，说明连接已经半死，由 onIdle 中断它，让上层走 durable 对账恢复订阅。
 *
 * 首次 touch 才开始计时：请求刚发出、任务还在排队时没有字节是正常的，不能当成死连接。
 */
export function createIdleWatchdog({ idleMs, onIdle }) {
  let timer = null
  const watchdog = {
    triggered: false,
    touch() {
      if (watchdog.triggered || !(idleMs > 0)) return
      if (timer) clearTimeout(timer)
      timer = setTimeout(() => {
        timer = null
        watchdog.triggered = true
        onIdle()
      }, idleMs)
    },
    dispose() {
      if (timer) clearTimeout(timer)
      timer = null
    }
  }
  return watchdog
}
