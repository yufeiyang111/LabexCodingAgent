package applier

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWriteCreatesNestedDirectories(t *testing.T) {
	root := t.TempDir()
	a := &Applier{Root: root}

	if err := a.Write("a/b/c/file.txt", []byte("hello")); err != nil {
		t.Fatalf("Write: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(root, "a", "b", "c", "file.txt"))
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if string(got) != "hello" {
		t.Fatalf("content = %q, want %q", got, "hello")
	}
}

func TestWriteOverwritesAndLeavesNoTempFiles(t *testing.T) {
	root := t.TempDir()
	a := &Applier{Root: root}

	if err := a.Write("file.txt", []byte("first")); err != nil {
		t.Fatalf("first write: %v", err)
	}
	if err := a.Write("file.txt", []byte("second")); err != nil {
		t.Fatalf("second write: %v", err)
	}

	got, err := os.ReadFile(filepath.Join(root, "file.txt"))
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if string(got) != "second" {
		t.Fatalf("content = %q, want %q", got, "second")
	}

	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".tmp") {
			t.Fatalf("temp file left behind: %s", entry.Name())
		}
	}
}

func TestWriteRejectsUnsafePaths(t *testing.T) {
	root := t.TempDir()
	a := &Applier{Root: root}

	cases := []string{
		"",
		"../outside.txt",
		"src/../../outside.txt",
		"/etc/passwd",
		`C:\Windows\system32\evil.dll`,
		"file.txt:stream",
		".",
	}
	for _, rel := range cases {
		err := a.Write(rel, []byte("x"))
		if !errors.Is(err, ErrUnsafePath) {
			t.Errorf("Write(%q) error = %v, want ErrUnsafePath", rel, err)
		}
	}

	// 拒绝之后不得在根目录外留下任何东西
	if _, err := os.Stat(filepath.Join(filepath.Dir(root), "outside.txt")); err == nil {
		t.Fatal("write escaped the root directory")
	}
}

func TestSafeRelPathNormalizesInnerParentSegments(t *testing.T) {
	// `a/../b` 清洗后仍在根内，属于可接受输入：Clean 之后没有 `..` 段。
	got, err := SafeRelPath("a/../b/file.txt")
	if err != nil {
		t.Fatalf("SafeRelPath: %v", err)
	}
	if got != filepath.Join("b", "file.txt") {
		t.Fatalf("got %q, want %q", got, filepath.Join("b", "file.txt"))
	}
}
