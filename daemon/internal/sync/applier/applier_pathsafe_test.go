package applier

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// ---- 路径安全（FR-W-06 / FR-W-07） ----

func TestSafeRelPathRejectsEscapeForms(t *testing.T) {
	cases := []struct {
		name string
		path string
	}{
		{"空路径", ""},
		{"父目录", "../outside.txt"},
		{"深层父目录", "src/../../outside.txt"},
		{"绝对路径", "/etc/passwd"},
		{"盘符绝对路径", `C:\Windows\system32\evil.dll`},
		{"UNC 前缀", `\\server\share\file.txt`},
		{"正斜杠 UNC", "//server/share/file.txt"},
		{"NTFS 数据流", "file.txt:stream"},
		{"单点", "."},
		{"保留设备名 CON", "CON"},
		{"保留设备名 NUL", "src/NUL"},
		{"保留设备名带扩展名", "nul.txt"},
		{"保留设备名小写", "com1"},
		{"保留设备名带空格", "NUL "},
		{"敏感目录 ssh", ".ssh/id_rsa"},
		{"敏感目录 aws", "config/.aws/credentials"},
		{"敏感目录嵌套", "home/.gnupg/secring.gpg"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if _, err := SafeRelPath(c.path); err == nil {
				t.Fatalf("SafeRelPath(%q) 应被拒绝，实际通过", c.path)
			}
		})
	}
}

func TestSafeRelPathAcceptsNormalPaths(t *testing.T) {
	cases := []string{
		"src/app.js",
		"a/b/c/d.txt",
		"file.md",
		"a/../b/file.txt", // 清洗后仍在根内
		"src/console.ts",  // console 不是保留名
		"docs/readme.md",
		"my.ssh-notes/file.txt", // 不是完整的 .ssh 段
	}
	for _, path := range cases {
		if _, err := SafeRelPath(path); err != nil {
			t.Errorf("SafeRelPath(%q) 应被接受，实际报错：%v", path, err)
		}
	}
}

func TestResolveTargetRejectsSymlink(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()

	// 在 root 内建一个指向 outside 的符号链接目录
	linkPath := filepath.Join(root, "escape")
	if err := os.Symlink(outside, linkPath); err != nil {
		t.Skipf("本环境无法创建符号链接：%v", err)
	}

	_, err := ResolveTarget(root, "escape/pwned.txt")
	if err == nil {
		t.Fatal("经过符号链接的路径应被拒绝")
	}
	if !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("错误信息应说明是符号链接问题，实际：%v", err)
	}
}

func TestResolveTargetAllowsNormalPath(t *testing.T) {
	root := t.TempDir()
	target, err := ResolveTarget(root, "src/app.js")
	if err != nil {
		t.Fatalf("正常路径应通过：%v", err)
	}
	if !strings.HasSuffix(target, filepath.Join("src", "app.js")) {
		t.Fatalf("解析结果异常：%s", target)
	}
}

// ---- 写入原语（FR-W-02 / FR-W-04） ----

func TestWriteDeleteReadRoundTrip(t *testing.T) {
	root := t.TempDir()
	a := &Applier{Root: root}

	if err := a.Write("src/a/b.txt", []byte("hello")); err != nil {
		t.Fatalf("Write: %v", err)
	}
	content, exists, err := a.Read("src/a/b.txt")
	if err != nil || !exists {
		t.Fatalf("Read: exists=%v err=%v", exists, err)
	}
	if string(content) != "hello" {
		t.Fatalf("content = %q", content)
	}

	if err := a.Delete("src/a/b.txt"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	_, exists, err = a.Read("src/a/b.txt")
	if err != nil || exists {
		t.Fatalf("删除后应不存在：exists=%v err=%v", exists, err)
	}
}

// 删除必须幂等：重复投递同一 change-set 时第二次删除不能失败。
func TestDeleteIsIdempotent(t *testing.T) {
	root := t.TempDir()
	a := &Applier{Root: root}
	if err := a.Delete("never-existed.txt"); err != nil {
		t.Fatalf("删除不存在的文件应成功（幂等），实际：%v", err)
	}
}

// Read 必须区分「不存在」与「读不到」。
func TestReadDistinguishesAbsentFromUnreadable(t *testing.T) {
	root := t.TempDir()
	a := &Applier{Root: root}

	_, exists, err := a.Read("missing.txt")
	if err != nil {
		t.Fatalf("不存在的文件不应报错：%v", err)
	}
	if exists {
		t.Fatal("不存在的文件 exists 应为 false")
	}
}

func TestWriteRejectsOversizedFile(t *testing.T) {
	root := t.TempDir()
	a := &Applier{Root: root, MaxFileBytes: 16}
	if err := a.Write("big.bin", []byte("0123456789abcdefX")); err == nil {
		t.Fatal("超过上限的文件应被拒绝")
	}
}

func TestCleanTempFiles(t *testing.T) {
	root := t.TempDir()
	a := &Applier{Root: root}
	if err := a.Write("keep.txt", []byte("data")); err != nil {
		t.Fatalf("Write: %v", err)
	}
	// 模拟中断留下的临时文件
	if err := os.WriteFile(filepath.Join(root, ".labex-orphan.tmp"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	removed, err := a.CleanTempFiles()
	if err != nil {
		t.Fatalf("CleanTempFiles: %v", err)
	}
	if removed != 1 {
		t.Fatalf("应清理 1 个临时文件，实际 %d", removed)
	}
	// 正常文件必须保留
	if _, err := os.Stat(filepath.Join(root, "keep.txt")); err != nil {
		t.Fatal("正常文件被误删")
	}
}

// 本地祖先路径被普通文件占位时（Linux 返回 ENOTDIR，Windows 返回 ERROR_PATH_NOT_FOUND），
// Read / Exists / Delete 必须跨平台统一判定为目标路径不存在；而目标自身为目录等真实不可读错误不得被吞掉。
func TestReadExistsDeleteTreatNonDirAncestorAsAbsent(t *testing.T) {
	root := t.TempDir()
	a := &Applier{Root: root}
	blockedDir := filepath.Join(root, "blocked")
	if err := os.Mkdir(blockedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(blockedDir, "file"), []byte("not a directory"), 0o600); err != nil {
		t.Fatal(err)
	}

	rel := filepath.Join("blocked", "file", "child")
	content, exists, err := a.Read(rel)
	if err != nil {
		t.Fatalf("父路径被普通文件占位时 Read 应视为不存在而不是报错：%v", err)
	}
	if exists || content != nil {
		t.Fatalf("父路径被普通文件占位时目标不应存在：exists=%v content=%q", exists, content)
	}

	ok, err := a.Exists(rel)
	if err != nil {
		t.Fatalf("父路径被普通文件占位时 Exists 应视为不存在：%v", err)
	}
	if ok {
		t.Fatal("Exists 应返回 false")
	}

	if err := a.Delete(rel); err != nil {
		t.Fatalf("父路径被普通文件占位时 Delete 应按幂等不存在成功：%v", err)
	}

	// 反向对照：目标路径本身已存在为目录时，Read 必须继续报错，不得误判为不存在。
	if _, _, err := a.Read("blocked"); err == nil {
		t.Fatal("目录本身不可当作普通文件读取，必须返回错误")
	}
}
