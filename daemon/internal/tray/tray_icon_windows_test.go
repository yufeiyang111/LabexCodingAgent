//go:build windows

package tray

import (
	"encoding/binary"
	"testing"
)

// TestTrayIconAssetsEmbed 确认四个状态图标都嵌进来了，且是合法的多帧 .ico。
func TestTrayIconAssetsEmbed(t *testing.T) {
	for _, state := range []string{"unpaired", "connected", "pending", "retry", "error", "revoked"} {
		data := trayIconForState(state)
		if len(data) < 6 {
			t.Fatalf("state %s has no embedded icon asset", state)
		}
		if got := binary.LittleEndian.Uint16(data[2:4]); got != 1 {
			t.Fatalf("state %s ico type = %d, want 1 (icon)", state, got)
		}
		count := int(binary.LittleEndian.Uint16(data[4:6]))
		if count < 2 {
			t.Fatalf("state %s has only %d frame(s); high-DPI tray needs several", state, count)
		}
	}
}

// TestTrayIconFramesAreBMP 确认每一帧都是 DIB 而不是 PNG。
//
// CreateIconFromResourceEx 只接受 BITMAPINFOHEADER 开头的纯 DIB。Pillow 默认
// 会把帧写成 PNG，那样调用会静默返回 0——图标看起来「设置了」但实际没生效，
// 而且不报任何错。这条测试把格式钉死。
func TestTrayIconFramesAreBMP(t *testing.T) {
	for _, state := range []string{"unpaired", "connected", "pending", "error"} {
		data := trayIconForState(state)
		count := int(binary.LittleEndian.Uint16(data[4:6]))
		for i := 0; i < count; i++ {
			entry := data[6+i*16 : 6+(i+1)*16]
			width := int(entry[0])
			if width == 0 {
				width = 256
			}
			offset := int(binary.LittleEndian.Uint32(entry[12:16]))
			length := int(binary.LittleEndian.Uint32(entry[8:12]))
			if offset+length > len(data) {
				t.Fatalf("state %s frame %dpx: directory entry out of range", state, width)
			}
			head := data[offset : offset+4]
			if head[0] != 0x28 || head[1] != 0 || head[2] != 0 || head[3] != 0 {
				t.Fatalf("state %s frame %dpx: header % x is not BITMAPINFOHEADER (PNG frames make CreateIconFromResourceEx fail silently)", state, width, head)
			}
		}
	}
}

// TestTrayIconForStateDistinct 确认不同状态用不同文件。
func TestTrayIconForStateDistinct(t *testing.T) {
	seen := make(map[string]string)
	for _, state := range []string{"unpaired", "connected", "pending", "error"} {
		data := string(trayIconForState(state))
		if prev, ok := seen[data]; ok {
			t.Fatalf("state %s and %s share the same icon", state, prev)
		}
		seen[data] = state
	}
}

// TestPickIconFrame 覆盖选帧规则：优先取不小于目标的最小帧，
// 全部小于目标时取最大帧。
func TestPickIconFrame(t *testing.T) {
	data := trayIconForState("connected")
	if data == nil {
		t.Fatal("missing connected icon asset")
	}

	for _, want := range []int{16, 20, 24, 32, 48, 64} {
		frame := PickIconFrame(data, want)
		if frame == nil {
			t.Fatalf("want=%d selected no frame", want)
		}
		if len(frame) == 0 {
			t.Fatalf("want=%d selected an empty frame", want)
		}
	}

	// 目标尺寸超出最大帧时仍要返回一帧，而不是 nil。
	if frame := PickIconFrame(data, 256); frame == nil {
		t.Fatal("want beyond largest frame must fall back to the largest frame")
	}
	// 目标尺寸小于最小帧时返回最小帧。
	if frame := PickIconFrame(data, 8); frame == nil {
		t.Fatal("want below smallest frame must fall back to the smallest frame")
	}
}

// TestPickIconFrameRejectsTruncated 确认损坏数据不会导致越界读取。
func TestPickIconFrameRejectsTruncated(t *testing.T) {
	cases := map[string][]byte{
		"nil":            nil,
		"short header":   {0, 0, 1, 0},
		"huge frame cnt": {0, 0, 1, 0, 0xff, 0xff, 0, 0},
	}
	for name, data := range cases {
		if frame := PickIconFrame(data, 16); frame != nil {
			t.Fatalf("%s: want nil, got %d bytes", name, len(frame))
		}
	}

	// 目录项指向数据区之外时必须跳过该帧。
	bad := make([]byte, 6+16)
	binary.LittleEndian.PutUint16(bad[2:4], 1)
	binary.LittleEndian.PutUint16(bad[4:6], 1)
	bad[6] = 16
	binary.LittleEndian.PutUint32(bad[6+8:6+12], 9999)
	binary.LittleEndian.PutUint32(bad[6+12:6+16], 9999)
	if frame := PickIconFrame(bad, 16); frame != nil {
		t.Fatal("out-of-range directory entry must yield nil")
	}
}

// TestTrayIconPixelSize 确认 DPI 换算落在 16..32 之间。
func TestTrayIconPixelSize(t *testing.T) {
	size := trayIconPixelSize()
	if size < 16 || size > 32 {
		t.Fatalf("tray icon size = %d, want within 16..32", size)
	}
}
