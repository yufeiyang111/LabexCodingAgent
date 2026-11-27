// S0 对照实验：同一台机器、同一份数据、交替执行，比较 Go 与 Node 的原生写盘。
//
// 目的不是证明 Go 比 Node 快（两者都是原生系统调用，不该有量级差异），
// 而是校准 S0 的绝对数值：如果 Go 与 Node 接近，说明测到的是这台机器的
// 文件系统上限，而不是 Go 的实现问题；浏览器基线的 79 ms/文件 才有可比性。
import { mkdirSync, mkdtempSync, rmSync, closeSync, openSync, writeSync, fsyncSync, renameSync } from 'node:fs'
import { join } from 'node:path'
import { tmpdir } from 'node:os'
import { performance } from 'node:perf_hooks'
import { spawnSync } from 'node:child_process'

const FILE_COUNT = 73
const FILE_BYTES = 137 * 1024
const ROUNDS = 5

const body = Buffer.alloc(FILE_BYTES, 0x61)

function nodeWrite(root, withFsync) {
  const started = performance.now()
  for (let i = 0; i < FILE_COUNT; i += 1) {
    const dir = join(root, 'src', `m${String(i % 7).padStart(2, '0')}`)
    mkdirSync(dir, { recursive: true })
    const target = join(dir, `f${String(i).padStart(3, '0')}.js`)
    const tmp = join(dir, `.labex-${i}.tmp`)
    const fd = openSync(tmp, 'w')
    writeSync(fd, body)
    if (withFsync) fsyncSync(fd)
    closeSync(fd)
    renameSync(tmp, target)
  }
  return performance.now() - started
}

const root = mkdtempSync(join(process.env.TEMP ?? '/tmp', 'labex-ctrl-'))

console.log(`数据集：${FILE_COUNT} 文件 × ${FILE_BYTES} B，交替 ${ROUNDS} 轮\n`)
console.log('轮次\tNode 含fsync(ms)\tNode 无fsync(ms)\tGo(ms)')

const nodeWith = []
const nodeWithout = []
const goTimes = []

// Go 侧用一个只跑单轮的二进制，参数从命令行读
const GO_BIN = process.argv[2]
if (!GO_BIN) {
  console.error('用法: node control.mjs <go-bench-binary>')
  process.exit(2)
}

for (let round = 1; round <= ROUNDS; round += 1) {
  const a = join(root, `node-sync-${round}`)
  const b = join(root, `node-nosync-${round}`)
  mkdirSync(a, { recursive: true })
  mkdirSync(b, { recursive: true })
  const tw = nodeWrite(a, true)
  const tn = nodeWrite(b, false)
  nodeWith.push(tw)
  nodeWithout.push(tn)

  const goDir = join(root, `go-${round}`)
  const out = spawnSync(GO_BIN, ['-n=1', `-dir=${goDir}`, '-quiet'], { encoding: 'utf8' })
  const match = /PROD_MEDIAN=([\d.]+)/.exec(out.stdout ?? '')
  const tg = match ? Number(match[1]) : Number.NaN
  goTimes.push(tg)
  console.log(`${round}\t${tw.toFixed(1)}\t${tn.toFixed(1)}\t${Number.isNaN(tg) ? 'n/a' : tg.toFixed(1)}`)
}

const median = xs => {
  const s = [...xs].sort((p, q) => p - q)
  const mid = Math.floor(s.length / 2)
  return s.length % 2 ? s[mid] : (s[mid - 1] + s[mid]) / 2
}

console.log(`\n中位数\t${median(nodeWith).toFixed(1)}\t${median(nodeWithout).toFixed(1)}\t${median(goTimes).toFixed(1)}`)
console.log(`每文件\t${(median(nodeWith) / FILE_COUNT).toFixed(1)} ms\t${(median(nodeWithout) / FILE_COUNT).toFixed(1)} ms\t${(median(goTimes) / FILE_COUNT).toFixed(1)} ms`)

rmSync(root, { recursive: true, force: true })
