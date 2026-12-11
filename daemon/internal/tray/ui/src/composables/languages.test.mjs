// 语言推断契约：只覆盖工作区常见类型，其余落 plaintext。

import assert from 'node:assert/strict'
import test from 'node:test'
import { languageForPath } from './languages.js'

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
