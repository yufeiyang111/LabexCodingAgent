// 菜单栏的数据结构：只有「标题 / 助记键 / 菜单项」，没有任何动作实现。
//
// 顺序与助记键是契约（menu-bar.test.mjs 断言）。不做「运行」「终端」菜单：
// 这两件事本项目没有能力实现，摆一个点开什么都没有的菜单比没有菜单更糟。
//
// 条目 id 与 useMenuActions.js 的 MENU_ACTIONS 一一对应；测试会断言「菜单里出现的
// 每一项都有实现」，所以加菜单项必须同时加动作。
//
// accelerator 只写在真有按键监听的项上，不画未接通的快捷键。

export const MENU_TITLES = [
  { id: 'file', label: '文件', mnemonic: 'F' },
  { id: 'edit', label: '编辑', mnemonic: 'E' },
  { id: 'selection', label: '选择', mnemonic: 'S' },
  { id: 'view', label: '查看', mnemonic: 'V' },
  { id: 'goto', label: '转到', mnemonic: 'G' },
  { id: 'help', label: '帮助', mnemonic: 'H' },
]

export const MENU_SEPARATOR = { separator: true }

// MENU_ITEMS[menuId] 是该菜单的条目列表。
//
// submenu: 'recent' 表示这一项展开子菜单；子项是「最近打开的本地文件夹」，
// 来自 GET /api/workspaces，不写死在这里。
export const MENU_ITEMS = {
  file: [
    { id: 'newFile', label: '新建文件', accelerator: 'Ctrl+N' },
    { id: 'newFolder', label: '新建文件夹', accelerator: 'Ctrl+Shift+N' },
    MENU_SEPARATOR,
    { id: 'openFolder', label: '打开文件夹…' },
    { id: 'recent', label: '最近打开', submenu: 'recent' },
    MENU_SEPARATOR,
    { id: 'save', label: '保存', accelerator: 'Ctrl+S' },
    { id: 'saveAll', label: '全部保存', accelerator: 'Ctrl+Shift+S' },
    { id: 'revert', label: '还原文件' },
    MENU_SEPARATOR,
    { id: 'closeEditor', label: '关闭编辑器', accelerator: 'Ctrl+W' },
    { id: 'reopenEditor', label: '重新打开编辑器', accelerator: 'Ctrl+Shift+T' },
    { id: 'closeFolder', label: '关闭文件夹' },
  ],
  edit: [
    { id: 'undo', label: '撤销', accelerator: 'Ctrl+Z' },
    { id: 'redo', label: '重做', accelerator: 'Ctrl+Y' },
    MENU_SEPARATOR,
    { id: 'cut', label: '剪切', accelerator: 'Ctrl+X' },
    { id: 'copy', label: '复制', accelerator: 'Ctrl+C' },
    { id: 'paste', label: '粘贴', accelerator: 'Ctrl+V' },
    MENU_SEPARATOR,
    { id: 'find', label: '查找', accelerator: 'Ctrl+F' },
    { id: 'replace', label: '替换', accelerator: 'Ctrl+H' },
  ],
  selection: [{ id: 'selectAll', label: '全选', accelerator: 'Ctrl+A' }],
  view: [
    { id: 'commandPalette', label: '命令面板…', accelerator: 'Ctrl+Shift+P' },
    MENU_SEPARATOR,
    { id: 'explorer', label: '资源管理器', accelerator: 'Ctrl+B' },
    { id: 'search', label: '在工作区中搜索', accelerator: 'Ctrl+Shift+F' },
    { id: 'theme', label: '切换主题' },
    MENU_SEPARATOR,
    { id: 'zoomIn', label: '放大' },
    { id: 'zoomOut', label: '缩小' },
    { id: 'zoomReset', label: '重置缩放' },
    MENU_SEPARATOR,
    { id: 'wordWrap', label: '自动换行', toggle: true },
    { id: 'minimap', label: '显示缩略图', toggle: true },
    { id: 'renderWhitespace', label: '显示空白字符', toggle: true },
    MENU_SEPARATOR,
    { id: 'editorFontSizeUp', label: '增大编辑器字号' },
    { id: 'editorFontSizeDown', label: '减小编辑器字号' },
    { id: 'editorFontSizeReset', label: '重置编辑器字号' },
  ],
  goto: [
    { id: 'gotoFile', label: '转到文件…', accelerator: 'Ctrl+P' },
    { id: 'gotoLine', label: '转到行…' },
    MENU_SEPARATOR,
    { id: 'nextTab', label: '下一个标签', accelerator: 'Ctrl+Tab' },
    { id: 'prevTab', label: '上一个标签', accelerator: 'Ctrl+Shift+Tab' },
  ],
  help: [
    { id: 'about', label: '关于' },
    { id: 'download', label: '打开下载页' },
  ],
}

// menuActionId 把 (菜单, 条目) 拼成全局唯一的动作 id。
export const menuActionId = (menuId, itemId) => `${menuId}.${itemId}`

// itemsOf 返回某个菜单的条目（未知菜单给空数组，调用方不必判空）。
export const itemsOf = (menuId) => MENU_ITEMS[menuId] || []
