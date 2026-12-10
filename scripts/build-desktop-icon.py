#!/usr/bin/env python3
"""生成 LabexAgent 桌面端图标资产。

用法: python scripts/build-desktop-icon.py

产出（deploy/windows/desktop/icon/）：
  labex.ico            多尺寸主图标（16/24/32/48/64/128/256），用于 exe 资源与安装器
  labex-{state}.ico    托盘状态变体（16/20/24/32）
  labex-{state}-16.png / -32.png  预览与侧边栏用

图形：等距立方体，三个面按明度区分（顶面最亮、右面最暗），
沿用 Cursor / Linear 的克制——纯色、零渐变、单个几何体。
托盘变体把顶面换成状态色，底色与侧面保持中性，16px 下仍可辨认。
"""
import os
from pathlib import Path
from PIL import Image, ImageDraw

OUT = Path(__file__).resolve().parent.parent / "deploy" / "windows" / "desktop" / "icon"

# 与 daemon/internal/tray/tray_icon_windows.go 的 trayStatusColorRGBA 保持一致。
STATUS = {
    "default": None,                    # 中性：顶面用标准亮色
    "connected": (0x10, 0xB9, 0x81),
    "pending": (0xD9, 0x77, 0x06),
    "error": (0xDC, 0x3F, 0x4D),
}

# 画布 128x128 的基准坐标；其他尺寸整体缩放。
BASE = 128.0
BG = (0x0A, 0x0A, 0x0B, 0xFF)
TOP = (0xFA, 0xFA, 0xFA, 0xFF)
LEFT = (0xA1, 0xA1, 0xAA, 0xFF)
RIGHT = (0x52, 0x52, 0x5B, 0xFF)

# 等距立方体：顶面菱形 + 左右两个平行四边形。
# 整体高 RY*2 + SIDE_H = 80，上下各留 24，使立方体在 128 画布上垂直居中，
# 不会被圆角底板（内缩 6）切掉底边。
C = (64, 44)          # 顶面中心
RX, RY = 36, 20       # 顶面菱形半轴
SIDE_H = 40           # 侧面高度
APEX = (C[0], C[1] - RY)                 # 顶
RIGHT_PT = (C[0] + RX, C[1])             # 右
BOTTOM_PT = (C[0], C[1] + RY)            # 底
LEFT_PT = (C[0] - RX, C[1])              # 左


def scale(points, size):
    k = size / BASE
    return [(x * k, y * k) for x, y in points]


def render(size, top_color=TOP, supersample=4):
    """渲染一张图标。超采样后缩小，避免小尺寸出现锯齿。"""
    s = size * supersample
    img = Image.new("RGBA", (s, s), (0, 0, 0, 0))
    d = ImageDraw.Draw(img)

    # 圆角底板
    k = s / BASE
    pad = 6 * k
    radius = 28 * k
    d.rounded_rectangle([pad, pad, s - pad, s - pad], radius=radius, fill=BG)

    # 顶面
    top_poly = [APEX, RIGHT_PT, BOTTOM_PT, LEFT_PT]
    d.polygon(scale(top_poly, s), fill=top_color)

    # 左侧面
    left_poly = [LEFT_PT, BOTTOM_PT, (BOTTOM_PT[0], BOTTOM_PT[1] + SIDE_H),
                 (LEFT_PT[0], LEFT_PT[1] + SIDE_H)]
    d.polygon(scale(left_poly, s), fill=LEFT)

    # 右侧面
    right_poly = [BOTTOM_PT, RIGHT_PT, (RIGHT_PT[0], RIGHT_PT[1] + SIDE_H),
                  (BOTTOM_PT[0], BOTTOM_PT[1] + SIDE_H)]
    d.polygon(scale(right_poly, s), fill=RIGHT)

    return img.resize((size, size), Image.LANCZOS)


def _save_ico(frames, path):
    """把多张已渲染的图写成一个多帧 .ico。

    帧必须是 BMP 格式（BITMAPINFOHEADER 开头），不能用 PNG：Windows 的
    CreateIconFromResourceEx 只接受纯 DIB，Pillow 默认写出的 PNG 帧会让
    CreateIconFromResourceEx 返回 0，图标静默设置失败。bitmap_format="bmp"
    让每一帧都走 DIB 编码。

    Pillow 的 _save 会按 sizes 逐个挑帧：先在 append_images 里找尺寸完全相同的图，
    找不到就把「主图」缩放到那个尺寸。而它会跳过所有大于主图尺寸的 size。
    所以主图必须是最大的那一帧，否则小尺寸的 append_images 根本不会被采纳。
    """
    sizes = sorted(frames)
    frames[sizes[-1]].save(
        path,
        format="ICO",
        bitmap_format="bmp",
        sizes=[(s, s) for s in sizes],
        append_images=[frames[s] for s in sizes[:-1]],
    )


def main():
    OUT.mkdir(parents=True, exist_ok=True)

    # 主图标：exe 资源与安装器用。
    main_sizes = [16, 24, 32, 48, 64, 128, 256]
    _save_ico({s: render(s) for s in main_sizes}, OUT / "labex.ico")
    render(256).save(OUT / "labex-256.png")

    # 托盘状态变体：16/20/24/32 四个尺寸。
    # 每个尺寸单独渲染后传入 save(sizes=...)；直接传一张 16px 图只会写出单帧，
    # 高分屏托盘（20/24/32px）会拿到被放大的模糊图。
    tray_sizes = (16, 20, 24, 32)
    for name, rgb in STATUS.items():
        color = TOP if rgb is None else (*rgb, 0xFF)
        frames = {s: render(s, color) for s in tray_sizes}
        _save_ico(frames, OUT / f"labex-{name}.ico")
        frames[16].save(OUT / f"labex-{name}-16.png")
        frames[32].save(OUT / f"labex-{name}-32.png")

    produced = sorted(p.name for p in OUT.iterdir())
    print(f"wrote {len(produced)} files to {OUT}")
    for name in produced:
        print(f"  {name}")


if __name__ == "__main__":
    main()
