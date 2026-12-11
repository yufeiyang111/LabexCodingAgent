# Seti 图标资产

本目录是 vendored 资产，不是 npm 包。

## 来源

| 文件 | 来源 |
|---|---|
| `seti.woff` | VS Code 内置 `theme-seti` 扩展（`resources/app/extensions/theme-seti/icons/seti.woff`），上游 [seti-ui](https://github.com/jesseweed/seti-ui) |
| `folder-dark.svg` / `folder-light.svg` / `folder-open-dark.svg` / `folder-open-light.svg` | VS Code 内置 `theme-defaults` 扩展（`resources/app/extensions/theme-defaults/fileicons/images/`） |
| `../../components/icons/setiGlyphs.js` | 由下面的脚本从 `vs-seti-icon-theme.json` 生成 |

取自本机 VS Code 1.149.0。Seti 的图标主题 JSON 里没有 folder 定义，
所以文件夹图形用的是 VS Code 自带的那四个。

## 许可证

MIT，全文见同目录 `LICENSE.txt`；仓库根 `THIRD_PARTY_NOTICES.md` 的「图标资产」一节也登记了。

## 重新生成

VS Code 升级后一条命令重新生成（脚本会递归找带哈希的 `resources/app` 目录）：

```bash
node scripts/build-seti-icons.mjs
# 或指定安装根目录
node scripts/build-seti-icons.mjs "D:\Program Files\Microsoft VS Code"
```

脚本会复制上面五个资产并重写 `setiGlyphs.js`。`setiGlyphs.js` 是生成产物，不要手改。

## 为什么不用 data URI

CSP 是 `default-src 'self'`，`data:` 图片与字体都会被拦。
`vite.config.js` 里 `assetsInlineLimit: 0` 就是为了让这些小资源以同源文件形式产出。
