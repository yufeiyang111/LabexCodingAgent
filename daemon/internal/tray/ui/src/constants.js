// 跨模块共用的固定链接：只在这里定义一次。
//
// RELEASE_DOWNLOAD_URL 与 daemon/internal/tray/constants.go 的同名常量对齐：
// 后端用它生成托盘菜单项，前端用它生成菜单栏与设备卡片的下载入口。

export const RELEASE_DOWNLOAD_URL = 'https://github.com/yufeiyang111/LabexCodingAgent/releases'
