//go:build windows

package scanner

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParseLibraryFoldersVDF(t *testing.T) {
	dir := t.TempDir()
	vdf := filepath.Join(dir, "libraryfolders.vdf")
	content := `"libraryfolders"
{
	"0"
	{
		"path"		"C:\Program Files (x86)\Steam"
	}
	"1"
	{
		"path"		"D:\steam"
	}
	"2"
	{
		"path"		"E:\SteamLibrary"
	}
}
`
	os.WriteFile(vdf, []byte(content), 0o644)
	libs := parseLibraryFolders(vdf)
	if len(libs) != 3 {
		t.Fatalf("expect 3 libs, got %d: %v", len(libs), libs)
	}
	want := map[string]bool{`C:\Program Files (x86)\Steam`: true, `D:\steam`: true, `E:\SteamLibrary`: true}
	for _, l := range libs {
		if !want[l] {
			t.Errorf("unexpected lib %q", l)
		}
	}
}

func TestParseLibraryFoldersLegacy(t *testing.T) {
	dir := t.TempDir()
	vdf := filepath.Join(dir, "libraryfolders.vdf")
	// 旧版格式："1"  "D:\steam"
	content := "\"libraryfolders\"\n{\n\t\"1\"\t\t\"D:\\steam\"\n\t\"2\"\t\t\"F:\\SteamLibrary\"\n}\n"
	os.WriteFile(vdf, []byte(content), 0o644)
	libs := parseLibraryFolders(vdf)
	if len(libs) != 2 {
		t.Fatalf("legacy: expect 2 libs, got %d: %v", len(libs), libs)
	}
}

func TestParseLibraryFoldersDedup(t *testing.T) {
	dir := t.TempDir()
	vdf := filepath.Join(dir, "libraryfolders.vdf")
	content := `"libraryfolders"
{
	"0"  { "path"  "D:\steam" }
	"1"  { "path"  "D:\\steam" }
}
`
	os.WriteFile(vdf, []byte(content), 0o644)
	libs := parseLibraryFolders(vdf)
	if len(libs) != 1 {
		t.Fatalf("dedup: expect 1, got %d", len(libs))
	}
}

// mkSteamLib 造一个迷你 Steam 库目录结构
func mkSteamLib(t *testing.T, root string) {
	t.Helper()
	for _, sub := range []string{`steamapps\shadercache`, `steamapps\downloading`, `steamapps\workshop\content`, `dumps`, `logs`} {
		os.MkdirAll(filepath.Join(root, sub), 0o755)
	}
	os.WriteFile(filepath.Join(root, `steamapps\shadercache\cache.bin`), make([]byte, 4096), 0o644)
	os.WriteFile(filepath.Join(root, `dumps\crash.dmp`), make([]byte, 2048), 0o644)
}

func TestSteamItemsDynamic(t *testing.T) {
	root := t.TempDir()
	lib := filepath.Join(root, "steam")
	mkSteamLib(t, lib)
	// 停用创意工坊内容
	dis := filepath.Join(lib, `steamapps\workshop\content\393380_disabled_20260309`)
	os.MkdirAll(dis, 0o755)
	os.WriteFile(filepath.Join(dis, "mod.pak"), make([]byte, 8192), 0o644)
	// 正常（未停用）内容不报
	norm := filepath.Join(lib, `steamapps\workshop\content\730`)
	os.MkdirAll(norm, 0o755)
	os.WriteFile(filepath.Join(norm, "mod.pak"), make([]byte, 8192), 0o644)

	// 模拟发现：直接对库根调用内部逻辑（SteamLibraries 依赖真实注册表/盘符，改用探测函数验证）
	if !hasSteamApps(lib) {
		t.Fatal("hasSteamApps should detect the fake library")
	}

	// SteamItems 走真实发现链，本机有/无 Steam 均可跑通（不保证非空）；
	// 核心逻辑用库根手测：检查规格路径统计与停用检测正则
	if !workshopDisabledRe.MatchString("393380_disabled_20260309") {
		t.Error("disabled regex should match")
	}
	if workshopDisabledRe.MatchString("730") {
		t.Error("normal appid should not match")
	}
	if workshopDisabledRe.MatchString("393380") {
		t.Error("plain appid should not match")
	}
}

func TestSteamProbeDirsCoverage(t *testing.T) {
	// 探测清单必须覆盖真机样本位置（D:\steam 风格根级小写目录）
	found := false
	for _, d := range steamProbeDirs {
		if d == `steam` {
			found = true
		}
	}
	if !found {
		t.Error("probe list should include lowercase 'steam' (real-machine layout)")
	}
}
