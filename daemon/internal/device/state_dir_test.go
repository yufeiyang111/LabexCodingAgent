package device

import (
	"runtime"
	"testing"
)

// TestDecodeStateDirSidecarRejectsNonUTF8 覆盖旧安装器写入的中文路径。
//
// 旧安装器用 Inno 的 SaveStringToFile（ANSI 代码页）写 state-dir.txt，
// Go 按 UTF-8 读会得到非法字节。这种情况必须拒绝而不是猜测编码：
// 猜错会指向另一个同样错误的目录，用户看到的是「数据凭空消失」。
func TestDecodeStateDirSidecarRejectsNonUTF8(t *testing.T) {
	// "D:\ai\" + GBK 编码的「班」等汉字，构成非法 UTF-8。
	gbkBytes := []byte{'D', ':', '\\', 'a', 'i', '\\', 0xB0, 0xE0, 0x5F, 0xB9, 0xAB}
	if got := decodeStateDirSidecar(gbkBytes); got != "" {
		t.Fatalf("非 UTF-8 的 sidecar 必须被忽略，实际得到 %q", got)
	}
}

func TestDecodeStateDirSidecarAcceptsUTF8(t *testing.T) {
	cases := []struct {
		name  string
		input string
		want  string
	}{
		{"ascii", `D:\ai\workspace`, `D:\ai\workspace`},
		{"chinese", `D:\ai\232013班_公司差旅管理系统`, `D:\ai\232013班_公司差旅管理系统`},
		{"trailing newline", "D:\\data\\labex\n", `D:\data\labex`},
		{"with bom", "\ufeffD:\\data\\labex", `D:\data\labex`},
		{"empty", "", ""},
		{"whitespace only", "   \n\t", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := decodeStateDirSidecar([]byte(tc.input)); got != tc.want {
				t.Fatalf("decodeStateDirSidecar(%q) = %q, want %q", tc.input, got, tc.want)
			}
		})
	}
}

// TestNormalizeStateDirRequiresAbsolute 覆盖安装器写入值的校验。
//
// 相对路径会随进程工作目录漂移，同一台机器上会冒出多个状态目录
// （多个 IPC 管道名、多把 runtime 锁），必须拒绝。
func TestNormalizeStateDirRequiresAbsolute(t *testing.T) {
	type dirCase struct {
		name  string
		input string
		want  string
	}
	cases := []dirCase{
		{"relative", `data\labex`, ""},
		{"relative slash", "data/labex", ""},
		{"bare name", `labex`, ""},
		{"empty", "", ""},
		{"spaces", "   ", ""},
	}
	if runtime.GOOS == "windows" {
		cases = append(cases,
			dirCase{"absolute", `D:\data\labex`, `D:\data\labex`},
			dirCase{"absolute with dotdot", `D:\data\labex\..\other`, `D:\data\other`},
			dirCase{"chinese absolute", `D:\ai\班_项目`, `D:\ai\班_项目`},
		)
	} else {
		cases = append(cases,
			dirCase{"absolute", "/var/lib/labex", "/var/lib/labex"},
			dirCase{"absolute with dotdot", "/var/lib/labex/../other", "/var/lib/other"},
			dirCase{"chinese absolute", "/opt/ai/班_项目", "/opt/ai/班_项目"},
			dirCase{"windows drive rejected on posix", `D:\data\labex`, ""},
		)
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := normalizeStateDir(tc.input); got != tc.want {
				t.Fatalf("normalizeStateDir(%q) = %q, want %q", tc.input, got, tc.want)
			}
		})
	}
}

// TestStateDirEnvOverridesInstalled 验证环境变量优先级高于安装器记录。
func TestStateDirEnvOverridesInstalled(t *testing.T) {
	want := t.TempDir()
	t.Setenv(StateDirEnv, want)
	if got := DefaultStateDir(); got != want {
		t.Fatalf("环境变量必须覆盖安装器记录，实际 %q，期望 %q", got, want)
	}
}
