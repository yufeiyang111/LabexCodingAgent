// 唯一职责：检查指定目录下源码文件是否超过行数上限（默认 400 行），
//            目标目录不可读或扫不到源码时同样失败退出。
// 用法：node scripts/check-file-lines.mjs [--max=400] [目录...]
//
// 默认只检查新增模块目录；既有历史目录不纳入，避免与存量代码冲突。
// **落地新的受约束目录时必须在这里登记**（如 I3-c 的 frontend/src/components/sync），
// 否则"≤400 行"这条硬约束对新目录不生效。
//
// 为什么缺失目录也算失败：曾经的实现把 readdir 的异常吞成空数组，于是
//   node scripts/check-file-lines.mjs <写错的目录>
// 会打印"文件行数检查通过：0 个文件均不超过 400 行"并 exit 0 ——
// 门禁永远通过，比没有门禁更危险（它会让"检查过了"变成一句假话）。
// 现在：目标不可读 / 目标下没有可检查源码 / 总检查数为 0，一律 exit 1。

import { readdir, readFile } from 'node:fs/promises'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

// 目标目录一律相对**仓库根**解析，而不是 cwd：在 frontend/ 里执行时按 cwd 解析会得到
// frontend/frontend/src/... 这种假失败（报“目标目录不可读”），误导性强。
const repoRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..')

const DEFAULT_TARGETS = [
  'frontend/src/composables/sync',
  'frontend/src/components/sync',
  'frontend/src/composables/device',
  'frontend/src/components/device',
  // I7 桌面端同步：daemon 的同步模块同样受 ≤400 行约束。
  // 没有这一行，applier_batch.go 长到 600+ 行也不会被拦下（S2 期间真实发生过）。
  'daemon/internal/sync',
  // I7 目录锁（FR-T-08）：路径规范化与跨进程 OS 排他锁同样受约束。
  'daemon/internal/dirlock',
  // I7 设备通道（S4）：连接状态机与凭据存储同样受约束。
  'daemon/internal/device',
  // I5 执行层（D3）：进程启动、Job Object、输出采集与分片同样受约束。
  'daemon/internal/exec',
  // I5/I7 托盘与本地 UI（D5）：菜单、状态投影与平台托盘宿主同样受约束。
  'daemon/internal/tray',
  // I7 桌面端 CLI 入口（D6）：版本注入与子命令入口同样受约束。
  'daemon/cmd/labex-daemon',
  // G6 Windows WebView2 GUI 宿主与启动器：保持单文件可控体积。
  'daemon/cmd/labex-gui',
  // 桌面端账号凭据与认证代理：保持单文件可控体积。
  'daemon/internal/account',
  // G7 Linux Chrome/Chromium app-mode 宿主、CDP 与环境预检：保持单文件可控体积。
  'daemon/internal/linuxui'
]
const SOURCE_EXTENSIONS = ['.js', '.mjs', '.vue', '.ts', '.go', '.java']
// 跳过依赖与版本库元数据：这些不是本仓库维护的源码。
const SKIPPED_DIRECTORIES = new Set(['node_modules', '.git'])
// 构建产物按精确路径跳过，而不是「任何叫 dist 的目录」。
//
// dist 里的全部内容来自 node_modules 的第三方代码（Monaco 的 ts.worker 单个 6.7 万行、
// html.worker 490 行），按行数衡量没有意义，也不是我们维护的东西。
// 用精确路径是为了避免将来有人在受检目录里建一个同名源码目录被静默放过——
// 「任何 dist 都跳过」那种规则会让门禁在那种情况下永远通过。
const SKIPPED_PATHS = new Set(['daemon/internal/tray/ui/dist'])

async function collectFiles(directory) {
  const absolute = path.resolve(repoRoot, directory)
  let entries
  try {
    entries = await readdir(absolute, { withFileTypes: true })
  } catch (error) {
    throw new Error(`目标目录不可读：${absolute}（${error.code || error.message}）`)
  }
  const files = []
  for (const entry of entries) {
    const full = path.join(absolute, entry.name)
    if (entry.isDirectory()) {
      if (SKIPPED_DIRECTORIES.has(entry.name)) continue
      if (SKIPPED_PATHS.has(path.relative(repoRoot, full).split(path.sep).join('/'))) continue
      files.push(...await collectFiles(full))
      continue
    }
    if (SOURCE_EXTENSIONS.includes(path.extname(entry.name))) files.push(full)
  }
  return files
}

const args = process.argv.slice(2)
const maxArgument = args.find(arg => arg.startsWith('--max='))
if (maxArgument && !Number.isFinite(Number(maxArgument.slice('--max='.length)))) {
  console.error(`--max 需要一个数字，收到：${maxArgument.slice('--max='.length)}`)
  process.exit(2)
}
const maxLines = maxArgument ? Number(maxArgument.slice('--max='.length)) : 400
const targets = args.filter(arg => !arg.startsWith('--'))
const scanTargets = targets.length > 0 ? targets : DEFAULT_TARGETS

const violations = []
const emptyTargets = []
let checked = 0

for (const target of scanTargets) {
  let files
  try {
    files = await collectFiles(target)
  } catch (error) {
    console.error(`文件行数检查失败：${error.message}`)
    process.exit(1)
  }
  if (files.length === 0) {
    // 目标存在但没有任何受检源码：要么路径写错，要么模块被误删，两者都必须让人看见。
    emptyTargets.push(target)
    continue
  }
  for (const file of files) {
    const content = await readFile(file, 'utf8')
    const lines = content.split('\n').length
    checked += 1
    if (lines > maxLines) {
      violations.push({ file: path.relative(repoRoot, file), lines })
    }
  }
}

if (violations.length > 0) {
  console.error(`文件行数超限（上限 ${maxLines} 行）：`)
  for (const item of violations) console.error(`  ${item.lines} 行  ${item.file}`)
  console.error('')
  console.error('请拆分文件：单文件单一职责是硬约束，不接受"先合并、以后再说"。')
  process.exit(1)
}

if (emptyTargets.length > 0 || checked === 0) {
  console.error('文件行数检查失败：以下目标没有可检查的源码文件')
  for (const target of emptyTargets) console.error(`  ${target}`)
  console.error('')
  console.error(`受检扩展名：${SOURCE_EXTENSIONS.join(' / ')}`)
  console.error('若是路径写错或目录被改名，请修正参数或 DEFAULT_TARGETS；')
  console.error('若是新目录尚未创建，请不要提前登记——登记即代表必须随时可检查。')
  process.exit(1)
}

console.log(`文件行数检查通过：${checked} 个文件均不超过 ${maxLines} 行。`)
