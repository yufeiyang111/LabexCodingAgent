// 语言推断契约：只覆盖工作区常见类型，其余落 plaintext。

import assert from 'node:assert/strict'
import test from 'node:test'
import {
  LARGE_FILE_BYTES,
  LARGE_FILE_LINES,
  isLargeFile,
  languageForPath,
} from './languages.js'

test('常见扩展名映射到对应语言', () => {
  const cases = {
    'src/main.js': 'javascript',
    'src/app.mjs': 'javascript',
    'src/app.ts': 'typescript',
    'src/App.vue': 'html',
    'package.json': 'json',
    'src/styles/theme.css': 'css',
    'src/styles/theme.scss': 'scss',
    'index.html': 'html',
    'README.md': 'markdown',
    'tools/run.py': 'python',
    'cmd/main.go': 'go',
    'src/Main.java': 'java',
    'docker-compose.yml': 'yaml',
    'config.yaml': 'yaml',
    'scripts/build.sh': 'shell',
    'db/schema.sql': 'sql',
    'pom.xml': 'xml',
  }
  for (const [path, want] of Object.entries(cases)) {
    assert.equal(languageForPath(path), want, `${path} 应为 ${want}`)
  }
})

test('未知扩展名、无扩展名与点开头文件落 plaintext', () => {
  for (const path of [
    'bin/tool.exe',
    'Makefile',
    'LICENSE',
    '.gitignore',
    '.env',
    'archive.tar.gz',
    'weird.',
    '',
  ]) {
    assert.equal(languageForPath(path), 'plaintext', `${path || '(空)'} 应为 plaintext`)
  }
})

test('扩展名大小写不敏感', () => {
  assert.equal(languageForPath('SRC/Main.JS'), 'javascript')
  assert.equal(languageForPath('SRC/App.VUE'), 'html')
})

// Monaco 在 textModel 构造时按 20 MB / 30 万行决定是否永久关闭语法着色，
// 这里的判定必须与它一致，否则状态栏的提示会与实际行为不符。
test('大文件判定与 Monaco 的 textModel 阈值一致', () => {
  assert.equal(LARGE_FILE_BYTES, 20 * 1024 * 1024)
  assert.equal(LARGE_FILE_LINES, 300 * 1000)

  assert.equal(isLargeFile(''), false)
  assert.equal(isLargeFile('package main\n'), false)
  // 正好等于阈值不算大文件（Monaco 用的是 > 而不是 >=）。
  assert.equal(isLargeFile('a'.repeat(LARGE_FILE_BYTES)), false)
  assert.equal(isLargeFile('a'.repeat(LARGE_FILE_BYTES + 1)), true)
  // 行数阈值：30 万行整不算，多一行算。
  assert.equal(isLargeFile('a\n'.repeat(LARGE_FILE_LINES - 1)), false)
  assert.equal(isLargeFile('a\n'.repeat(LARGE_FILE_LINES)), true)
})

test('大文件判定不因超长单行而误判为行数超限', () => {
  // 单行 100 万字符：行数只有 1，但字节数远低于 20 MB，不该被判为大文件。
  assert.equal(isLargeFile('a'.repeat(1_000_000)), false)
})
