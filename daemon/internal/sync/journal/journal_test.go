package journal

import (
	"os"
	"path/filepath"
	"testing"
)

// ---- journal 语义（FR-C-04 / FR-C-05） ----

func TestJournalAppendAndCursor(t *testing.T) {
	j := NewJournal()
	j.Append(JournalEntry{ChangeSetID: 5, Path: "a.txt", Op: "write"})
	if j.Cursor != 5 {
		t.Fatalf("cursor = %d，期望 5", j.Cursor)
	}
	// 游标只增不减
	j.Append(JournalEntry{ChangeSetID: 3, Path: "b.txt", Op: "write"})
	if j.Cursor != 5 {
		t.Fatalf("游标不应回退，实际 %d", j.Cursor)
	}
}

func TestBuildRollbackStepsIsReverseOrder(t *testing.T) {
	j := NewJournal()
	j.Append(JournalEntry{ChangeSetID: 1, Path: "a.txt", Op: "write", PreviousExisted: false, AppliedExisted: true, AppliedContent: StringPtr("A")})
	j.Append(JournalEntry{ChangeSetID: 2, Path: "b.txt", Op: "write", PreviousExisted: true, PreviousContent: StringPtr("old"), AppliedExisted: true, AppliedContent: StringPtr("B")})

	steps := BuildRollbackSteps(j, 0)
	if len(steps) != 2 {
		t.Fatalf("应有 2 步，实际 %d", len(steps))
	}
	// 最近应用的先回退
	if steps[0].Path != "b.txt" {
		t.Fatalf("第一步应是 b.txt，实际 %s", steps[0].Path)
	}
	if string(steps[0].Content) != "old" {
		t.Fatalf("b.txt 应恢复为 old，实际 %q", steps[0].Content)
	}
	// a.txt 同步前不存在 → 回退是删除
	if steps[1].Op != "delete" {
		t.Fatalf("a.txt 回退应为删除，实际 %s", steps[1].Op)
	}
}

func TestBuildRollbackStepsLimit(t *testing.T) {
	j := NewJournal()
	for i := 1; i <= 5; i++ {
		j.Append(JournalEntry{ChangeSetID: int64(i), Path: "f.txt", Op: "write", PreviousExisted: false})
	}
	steps := BuildRollbackSteps(j, 2)
	if len(steps) != 2 {
		t.Fatalf("limit=2 应返回 2 步，实际 %d", len(steps))
	}
}

// 删除操作的回退：若此前不存在，回退时无需动作。
func TestRollbackOfDeleteWhenPreviouslyAbsent(t *testing.T) {
	j := NewJournal()
	j.Append(JournalEntry{
		ChangeSetID: 1, Path: "gone.txt", Op: "delete",
		PreviousExisted: false, AppliedExisted: false,
	})
	steps := BuildRollbackSteps(j, 0)
	if len(steps) != 0 {
		t.Fatalf("此前不存在的删除回退应无动作，实际 %d 步", len(steps))
	}
}

func TestMarkRolledBackTrimsAndRecomputesCursor(t *testing.T) {
	j := NewJournal()
	j.Append(JournalEntry{ChangeSetID: 1, Path: "a", Op: "write"})
	j.Append(JournalEntry{ChangeSetID: 2, Path: "b", Op: "write"})
	j.Append(JournalEntry{ChangeSetID: 3, Path: "c", Op: "write"})

	j.MarkRolledBack(2)
	if len(j.Entries) != 1 {
		t.Fatalf("应剩 1 条，实际 %d", len(j.Entries))
	}
	if j.Cursor != 1 {
		t.Fatalf("游标应重算为 1，实际 %d", j.Cursor)
	}
}

func TestJournalPaths(t *testing.T) {
	j := NewJournal()
	j.Append(JournalEntry{Path: "a.txt"})
	j.Append(JournalEntry{Path: "b.txt"})
	j.Append(JournalEntry{Path: "a.txt"})
	paths := j.Paths()
	if len(paths) != 2 {
		t.Fatalf("应去重为 2 个路径，实际 %d", len(paths))
	}
}

func TestTrimRemovesOldest(t *testing.T) {
	j := NewJournal()
	for i := 1; i <= 10; i++ {
		j.Append(JournalEntry{ChangeSetID: int64(i), Path: "f.txt", AppliedContent: StringPtr("content")})
	}
	removed := j.Trim(3, 0)
	if removed != 7 {
		t.Fatalf("应删除 7 条，实际 %d", removed)
	}
	if len(j.Entries) != 3 {
		t.Fatalf("应剩 3 条，实际 %d", len(j.Entries))
	}
	// 保留的是最新的
	if j.Entries[0].ChangeSetID != 8 {
		t.Fatalf("保留的第一条应是 8，实际 %d", j.Entries[0].ChangeSetID)
	}
}

// ---- journal 持久化 ----

func TestJournalStoreSaveAndLoad(t *testing.T) {
	dir := t.TempDir()
	store := NewJournalStore(filepath.Join(dir, "journal.jsonl"))

	j := NewJournal()
	j.Append(JournalEntry{ChangeSetID: 7, Path: "a.txt", Op: "write", AppliedExisted: true, AppliedContent: StringPtr("A")})
	if err := store.Save(j); err != nil {
		t.Fatalf("Save: %v", err)
	}

	loaded, err := store.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if loaded.Cursor != 7 {
		t.Fatalf("cursor = %d，期望 7", loaded.Cursor)
	}
	if len(loaded.Entries) != 1 {
		t.Fatalf("条目数 = %d，期望 1", len(loaded.Entries))
	}
	if loaded.Entries[0].Path != "a.txt" {
		t.Fatalf("path = %q", loaded.Entries[0].Path)
	}
}

func TestJournalStoreLoadMissingFile(t *testing.T) {
	dir := t.TempDir()
	store := NewJournalStore(filepath.Join(dir, "absent.jsonl"))
	j, err := store.Load()
	if err != nil {
		t.Fatalf("文件不存在应返回空 journal，实际报错：%v", err)
	}
	if j.Cursor != 0 || len(j.Entries) != 0 {
		t.Fatal("空 journal 应无条目且游标为 0")
	}
}

// 崩溃留下的半行必须被跳过，不能让整个 journal 不可读。
func TestJournalStoreToleratesTruncatedTail(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "journal.jsonl")
	store := NewJournalStore(path)

	j := NewJournal()
	j.Append(JournalEntry{ChangeSetID: 3, Path: "a.txt", Op: "write"})
	if err := store.Save(j); err != nil {
		t.Fatalf("Save: %v", err)
	}

	// 追加一个半截的 JSON 行，模拟崩溃
	file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteString(`{"path":"broken`); err != nil {
		t.Fatal(err)
	}
	file.Close()

	loaded, err := store.Load()
	if err != nil {
		t.Fatalf("半行不应导致整体失败：%v", err)
	}
	if len(loaded.Entries) != 1 {
		t.Fatalf("应保留 1 条完整条目，实际 %d", len(loaded.Entries))
	}
}

// 条目里的 changeSetId 比 header 游标大时，取较大值。
// 游标偏小会导致重复应用（幂等，可接受），偏大则会漏同步（不可接受）。
func TestJournalStoreCursorTakesMax(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "journal.jsonl")
	// 手工构造：header 游标 2，但条目里有 changeSetId=9
	content := `{"version":1,"cursor":2}` + "\n" +
		`{"changeSetId":9,"path":"a.txt","op":"write"}` + "\n"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	store := NewJournalStore(path)
	loaded, err := store.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if loaded.Cursor != 9 {
		t.Fatalf("游标应取最大值 9，实际 %d", loaded.Cursor)
	}
}

// journal 父路径被普通文件占位时，Load/SizeBytes 应与 Windows ERROR_PATH_NOT_FOUND 一致视为尚未创建，
// Save 必须在尝试创建目录/临时文件时显式返回错误。
func TestJournalStoreLoadAndSaveWhenParentOccupiedByFile(t *testing.T) {
	dir := t.TempDir()
	journalAsFile := filepath.Join(dir, "journal")
	if err := os.WriteFile(journalAsFile, []byte("occupied"), 0o600); err != nil {
		t.Fatal(err)
	}

	store := NewJournalStore(filepath.Join(journalAsFile, "42.jsonl"))
	loaded, err := store.Load()
	if err != nil {
		t.Fatalf("journal 父路径为普通文件时 Load 应视为空 journal（跨平台一致）：%v", err)
	}
	if loaded.Cursor != 0 || len(loaded.Entries) != 0 {
		t.Fatalf("应返回空 journal，实际 cursor=%d entries=%d", loaded.Cursor, len(loaded.Entries))
	}

	size, err := store.SizeBytes()
	if err != nil || size != 0 {
		t.Fatalf("journal 父路径为普通文件时 SizeBytes 应返回 (0, nil)，实际 (%d, %v)", size, err)
	}

	loaded.Append(JournalEntry{ChangeSetID: 1, Path: "a.txt", Op: "write"})
	if err := store.Save(loaded); err == nil {
		t.Fatal("journal 目录被同名文件占用时 Save 必须显式报错")
	}
}
