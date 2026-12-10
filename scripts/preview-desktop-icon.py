#!/usr/bin/env python3
"""把生成的图标资产拼成一张对照图，用于人工检查各尺寸与状态变体的可读性。"""
from pathlib import Path
from PIL import Image, ImageDraw, ImageFont

ICON = Path(__file__).resolve().parent.parent / "deploy" / "windows" / "desktop" / "icon"
OUT = Path(__file__).resolve().parent.parent / "deploy" / "windows" / "desktop" / "icon" / "_preview.png"

BG = (0x08, 0x09, 0x0C)
FG = (0xE2, 0xE8, 0xF0)
MUTED = (0x64, 0x74, 0x8B)
PANEL_DARK = (0x18, 0x18, 0x1B)
PANEL_LIGHT = (0xE4, 0xE4, 0xE7)


def font(size):
    for name in ("segoeui.ttf", "arial.ttf"):
        try:
            return ImageFont.truetype(name, size)
        except OSError:
            continue
    return ImageFont.load_default()


def main():
    states = ["default", "connected", "pending", "error"]
    sizes = [16, 24, 32, 48, 64, 128, 256]

    pad = 36
    row_h = 150
    label_w = 130
    canvas_w = label_w + sum(s + 26 for s in sizes) + pad * 2
    canvas_h = pad * 2 + 46 + row_h * len(states) + 40 + 150

    img = Image.new("RGB", (canvas_w, canvas_h), BG)
    d = ImageDraw.Draw(img)

    d.text((pad, pad - 8), "LabexAgent 桌面端图标 · 实际产出", fill=FG, font=font(20))
    y = pad + 34
    d.text((pad, y), "尺寸", fill=MUTED, font=font(13))
    x = pad + label_w
    for s in sizes:
        d.text((x, y), f"{s}px", fill=MUTED, font=font(13))
        x += s + 26
    y += 30

    for state in states:
        d.text((pad, y + 40), state, fill=FG, font=font(15))
        x = pad + label_w
        for s in sizes:
            src = ICON / f"labex-{state}.ico"
            frame = _best_frame(src, s)
            img.paste(frame, (x, y + 8), frame)
            x += s + 26
        y += row_h

    # 任务栏实况：16px 在深浅两种底色上
    y += 10
    d.text((pad, y), "任务栏 16px 实况", fill=MUTED, font=font(13))
    y += 26
    for name, panel in (("深色", PANEL_DARK), ("浅色", PANEL_LIGHT)):
        d.rounded_rectangle([pad, y, pad + 620, y + 34], radius=8, fill=panel)
        d.text((pad + 12, y + 10), name, fill=MUTED, font=font(12))
        x = pad + 70
        for state in states:
            frame = _best_frame(ICON / f"labex-{state}.ico", 16)
            img.paste(frame, (x, y + 9), frame)
            x += 40
        y += 44

    img.save(OUT)
    print(f"wrote {OUT}")


def _best_frame(ico_path, size):
    """从 .ico 里取最接近目标尺寸的一帧；缺失时用 PNG 缩放。"""
    with Image.open(ico_path) as im:
        try:
            im.size = (size, size)
        except (ValueError, AttributeError):
            pass
        frame = im.convert("RGBA")
    if frame.size != (size, size):
        frame = frame.resize((size, size), Image.LANCZOS)
    return frame


if __name__ == "__main__":
    main()
