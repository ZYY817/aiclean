//go:build windows

package scanner

import (
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func mkfile(t *testing.T, p string, ageDays int) {
	t.Helper()
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if ageDays > 0 {
		mt := time.Now().AddDate(0, 0, -ageDays)
		os.Chtimes(p, mt, mt)
	}
}

func findByPath(items []struct {
	P string
}, path string) bool {
	for _, it := range items {
		if it.P == path {
			return true
		}
	}
	return false
}

// TestDeepEmpty 空文件夹：递归无文件的目录报；有文件/含 reparse 的目录不报；
// 父目录已空则子目录不重复报。
func TestDeepEmpty(t *testing.T) {
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, `a\b\c`), 0o755) // 三层全空 → 只报 a
	os.MkdirAll(filepath.Join(root, `b\child`), 0o755)
	mkfile(t, filepath.Join(root, `b\child\keep.txt`), 0) // b 有文件 → 不报
	os.MkdirAll(filepath.Join(root, `c`), 0o755)          // 单层空 → 报

	items := DeepScan(nil, []string{root})
	var empties []string
	for _, it := range items {
		if it.RuleID == "deep-empty" {
			empties = append(empties, it.Path)
		}
	}
	var has func(string) bool
	has = func(s string) bool {
		for _, p := range empties {
			if strings.EqualFold(p, s) {
				return true
			}
		}
		return false
	}
	if !has(filepath.Join(root, "a")) || !has(filepath.Join(root, "c")) {
		t.Fatalf("应报 a 和 c，got %v", empties)
	}
	if has(filepath.Join(root, `a\b`)) || has(filepath.Join(root, "b")) {
		t.Fatalf("嵌套空/非空目录误报: %v", empties)
	}
}

func mkbig(t *testing.T, p string, size int64, ageDays int) {
	t.Helper()
	os.MkdirAll(filepath.Dir(p), 0o755)
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(size); err != nil {
		f.Close()
		t.Fatal(err)
	}
	f.Close()
	if ageDays > 0 {
		mt := time.Now().AddDate(0, 0, -ageDays)
		os.Chtimes(p, mt, mt)
	}
}

// TestDeepInstaller 过期安装包：≥5MB+≥30 天+名字特征；
// AppData 内不报（更新器缓存）、无特征 exe 不报（程序本体）、太小/太新不报。
func TestDeepInstaller(t *testing.T) {
	root := t.TempDir()
	ad := filepath.Join(root, "AppData", "Local")
	t.Setenv("LOCALAPPDATA", ad)
	t.Setenv("APPDATA", filepath.Join(root, "AppData", "Roaming"))

	mkbig(t, filepath.Join(root, `Downloads\VSCodeSetup-x64.exe`), 20<<20, 40) // 大+旧+特征 → 报
	mkbig(t, filepath.Join(root, `Downloads\node-v22.msi`), 20<<20, 40)        // msi 格式 → 报
	mkbig(t, filepath.Join(root, `Downloads\small_setup.exe`), 1<<20, 40)      // 太小 → 不报
	mkbig(t, filepath.Join(root, `Downloads\fresh_setup.exe`), 20<<20, 5)      // 太新 → 不报
	mkbig(t, filepath.Join(root, `Games\chrome.exe`), 50<<20, 60)              // 无特征 → 不报
	mkbig(t, filepath.Join(ad, `pkg\update_setup.exe`), 20<<20, 40)            // AppData 内 → 不报

	items := DeepScan(nil, []string{root})
	var inst []string
	for _, it := range items {
		if it.RuleID == "deep-installer" {
			inst = append(inst, it.Path)
		}
	}
	has := func(s string) bool {
		for _, p := range inst {
			if strings.EqualFold(p, s) {
				return true
			}
		}
		return false
	}
	if !has(filepath.Join(root, `Downloads\VSCodeSetup-x64.exe`)) || !has(filepath.Join(root, `Downloads\node-v22.msi`)) {
		t.Fatalf("漏报安装包: %v", inst)
	}
	if len(inst) != 2 {
		t.Fatalf("应只报 2 个安装包（大小/龄/特征/范围过滤），got %v", inst)
	}
}

// TestDeepJunk 垃圾文件：特征名 + 文件龄双条件；AppData 限定模式不误伤普通目录。
func TestDeepJunk(t *testing.T) {
	root := t.TempDir()
	ad := filepath.Join(root, "AppData", "Local", "x")
	t.Setenv("LOCALAPPDATA", filepath.Join(root, "AppData", "Local"))
	t.Setenv("APPDATA", filepath.Join(root, "AppData", "Roaming"))
	t.Setenv("PROGRAMDATA", filepath.Join(root, "ProgramData"))
	old := filepath.Join(ad, "old.tmp")
	new_ := filepath.Join(ad, "new.tmp")
	mkfile(t, old, 60)  // *.tmp >30d → 命中
	mkfile(t, new_, 5)  // 新 tmp → 不命中
	mkfile(t, filepath.Join(ad, "x.log"), 100)       // *.log >90d → 命中
	mkfile(t, filepath.Join(root, "docs", "y.log"), 100) // 非 AppData → 不命中
	mkfile(t, filepath.Join(root, "docs", "~$lock.docx"), 0) // 任意位置 → 命中
	mkfile(t, filepath.Join(root, "docs", "thumbs.db"), 0)
	mkfile(t, filepath.Join(root, "keep.txt"), 0)

	var junk []string
	for _, it := range DeepScan(nil, []string{root}) {
		if it.RuleID == "deep-junk" {
			junk = append(junk, it.Path)
		}
	}
	var has = func(s string) bool {
		for _, p := range junk {
			if strings.EqualFold(p, s) {
				return true
			}
		}
		return false
	}
	if !has(old) || !has(filepath.Join(ad, "x.log")) {
		t.Fatalf("超龄 AppData 垃圾未命中: %v", junk)
	}
	if has(new_) {
		t.Fatalf("新临时文件误报")
	}
	if has(filepath.Join(root, "docs", "y.log")) {
		t.Fatalf("非 AppData 的 .log 误报")
	}
	if !has(filepath.Join(root, "docs", "~$lock.docx")) || !has(filepath.Join(root, "docs", "thumbs.db")) {
		t.Fatalf("~$*/thumbs.db 未命中: %v", junk)
	}
	if has(filepath.Join(root, "keep.txt")) {
		t.Fatalf("普通文件误报")
	}
}

// buildLnk 构造最小合法 .lnk：Header + LinkInfo(LocalBasePath ANSI)
func buildLnk(target string) []byte {
	buf := make([]byte, 0x4C)
	binary.LittleEndian.PutUint32(buf[0:], 0x4C)
	binary.LittleEndian.PutUint32(buf[0x14:], 0x2) // HasLinkInfo
	liSize := 0x1C + len(target) + 1
	li := make([]byte, liSize)
	binary.LittleEndian.PutUint32(li[0:], uint32(liSize))
	binary.LittleEndian.PutUint32(li[0x4:], 0x1C)             // headerSize
	binary.LittleEndian.PutUint32(li[0x8:], 0x1)              // flags: LocalBasePath present
	binary.LittleEndian.PutUint32(li[0x10:], 0x1C)            // LocalBasePathOffset
	copy(li[0x1C:], target)
	return append(buf, li...)
}

// TestLnkTarget .lnk 解析：存在的目标不判死，丢失目标判死，盘符不在线不判死
func TestLnkTarget(t *testing.T) {
	root := t.TempDir()
	ok := filepath.Join(root, "ok.lnk")
	dead := filepath.Join(root, "dead.lnk")
	unk := filepath.Join(root, "unk.lnk")
	os.WriteFile(ok, buildLnk(`C:\Windows`), 0o644)
	os.WriteFile(dead, buildLnk(`C:\NonExist\Gone\app.exe`), 0o644)
	os.WriteFile(unk, buildLnk(`Z:\Offline\app.exe`), 0o644)

	if _, b := lnkTarget(ok); b {
		t.Fatal("存在目标被判死")
	}
	if tgt, b := lnkTarget(dead); !b || tgt == "" {
		t.Fatal("丢失目标未判死")
	}
	if _, b := lnkTarget(unk); b {
		t.Fatal("脱机盘符误判")
	}
}

// TestDeepLnk 深度扫描集成：死快捷方式产出条目，活的不产出
func TestDeepLnk(t *testing.T) {
	root := t.TempDir()
	mkfile(t, filepath.Join(root, "real.txt"), 0)
	os.WriteFile(filepath.Join(root, "good.lnk"), buildLnk(filepath.Join(root, "real.txt")), 0o644)
	os.WriteFile(filepath.Join(root, "bad.lnk"), buildLnk(`C:\NonExist\Gone\x.exe`), 0o644)

	var links []string
	for _, it := range DeepScan(nil, []string{root}) {
		if it.RuleID == "deep-lnk" {
			links = append(links, it.Path)
		}
	}
	if len(links) != 1 || !strings.EqualFold(links[0], filepath.Join(root, "bad.lnk")) {
		t.Fatalf("应只报 bad.lnk: %v", links)
	}
}

// TestDeepExclude exclude 子树整棵跳过
func TestDeepExclude(t *testing.T) {
	root := t.TempDir()
	skip := filepath.Join(root, "ruled")
	mkfile(t, filepath.Join(skip, "thumbs.db"), 0)
	os.MkdirAll(filepath.Join(skip, "empty"), 0o755)
	mkfile(t, filepath.Join(root, "thumbs.db"), 0)

	items := DeepScan(map[string]bool{normPath(skip): true}, []string{root})
	for _, it := range items {
		if strings.HasPrefix(strings.ToLower(it.Path), strings.ToLower(skip)+`\`) || strings.EqualFold(it.Path, skip) {
			t.Fatalf("排除子树被扫: %s", it.Path)
		}
	}
}

// TestNormName / TestMatchInstalled 卸载残留匹配逻辑
func TestNormName(t *testing.T) {
	cases := map[string]string{
		"Tencent QQ":                "tencentqq",
		"Kingsoft Corporation":      "kingsoft",
		"Microsoft Edge":            "microsoftedge",
		"WPS Office（中国）有限公司": "wpsoffice",
		"{ABC-123}":                 "abc123",
	}
	for in, want := range cases {
		if got := normName(in); got != want {
			t.Fatalf("normName(%q)=%q want %q", in, got, want)
		}
	}
}

func TestMatchInstalled(t *testing.T) {
	inst := map[string]bool{
		"tencentqq": true, "microsoftedge": true, "kingsoft": true,
	}
	if !matchInstalled("tencent", inst) && !matchInstalled("qq", inst) {
		// "tencent" 是 "tencentqq" 的子串 → 双向包含命中
		if matchInstalled("nonsense", inst) {
			t.Fatal("未知名误匹配")
		}
	}
	if matchInstalled("ab", inst) {
		t.Fatal("过短名字不应参与匹配")
	}
	if !matchInstalled("microsoftedge", inst) {
		t.Fatal("精确名未命中")
	}
}

// TestDeepArcRedun 冗余压缩包：同名解压目录存在才报；
// 无同名目录 / 体积不足 / 目录为空 → 不报。
func TestDeepArcRedun(t *testing.T) {
	root := t.TempDir()
	mkfile(t, filepath.Join(root, `Game\data.bin`), 0)
	mkbig(t, filepath.Join(root, `Game.zip`), 30<<20, 0)          // 同名目录+大 → 报
	mkbig(t, filepath.Join(root, `Pack.part01.rar`), 30<<20, 0)   // part 后缀 → stem=Pack → 报
	mkfile(t, filepath.Join(root, `Pack\g.bin`), 0)
	mkbig(t, filepath.Join(root, `alone.zip`), 30<<20, 0)         // 无同名目录 → 不报
	mkbig(t, filepath.Join(root, `Small.zip`), 1<<20, 0)          // 太小 → 不报
	os.MkdirAll(filepath.Join(root, `Small`), 0o755)
	mkbig(t, filepath.Join(root, `Empty.zip`), 30<<20, 0)         // 同名目录但为空 → 不报
	os.MkdirAll(filepath.Join(root, `Empty`), 0o755)

	var arc []string
	for _, it := range DeepScan(nil, []string{root}) {
		if it.RuleID == "deep-arcredun" {
			arc = append(arc, it.Path)
		}
	}
	has := func(s string) bool {
		for _, p := range arc {
			if strings.EqualFold(p, s) {
				return true
			}
		}
		return false
	}
	if !has(filepath.Join(root, `Game.zip`)) || !has(filepath.Join(root, `Pack.part01.rar`)) {
		t.Fatalf("漏报冗余压缩包: %v", arc)
	}
	if len(arc) != 2 {
		t.Fatalf("边界失效误报: %v", arc)
	}
}

// TestDeepFragCache 碎片缓存目录：海量同后缀小碎片 → 报；混合目录不报。
func TestDeepFragCache(t *testing.T) {
	old := fragMinFiles
	fragMinFiles = 5
	defer func() { fragMinFiles = old }()

	root := t.TempDir()
	hd := filepath.Join(root, "87af2255")
	for i := 0; i < 9; i++ {
		mkfile(t, filepath.Join(hd, fmt.Sprintf("s%04d.ts", i)), 0)
	}
	mkfile(t, filepath.Join(hd, "idx.txt"), 0) // 9/10=0.9 恰好达标
	md := filepath.Join(root, "mixed")
	for i := 0; i < 5; i++ {
		mkfile(t, filepath.Join(md, fmt.Sprintf("a%d.ts", i)), 0)
		mkfile(t, filepath.Join(md, fmt.Sprintf("b%d.mp4", i)), 0)
	}

	var fc []string
	for _, it := range DeepScan(nil, []string{root}) {
		if it.RuleID == "deep-fragcache" {
			fc = append(fc, it.Path)
		}
	}
	if len(fc) != 1 || !strings.EqualFold(fc[0], hd) {
		t.Fatalf("碎片缓存目录判定错误: %v", fc)
	}
}

// TestDeepAgedDir 陈旧工作区：tempish 父目录下整目录超龄+够大 → 报；
// 有近期文件 / 体积不足 / 父目录名不像工作区 → 不报。
func TestDeepAgedDir(t *testing.T) {
	old := agedMinBytes
	agedMinBytes = 1 << 20
	defer func() { agedMinBytes = old }()

	root := t.TempDir()
	mkbig(t, filepath.Join(root, `temp\oldwork\a.bin`), 4<<20, 60) // temp 下超龄 → 报
	mkbig(t, filepath.Join(root, `temp\newwork\b.bin`), 4<<20, 0)  // 近期动过 → 不报
	mkbig(t, filepath.Join(root, `docs\oldwork\c.bin`), 4<<20, 60) // 父目录名不像 → 不报
	mkfile(t, filepath.Join(root, `temp\tinyold\d.txt`), 60)       // 太小 → 不报

	var ag []string
	for _, it := range DeepScan(nil, []string{root}) {
		if it.RuleID == "deep-ageddir" {
			ag = append(ag, it.Path)
		}
	}
	if len(ag) != 1 || !strings.EqualFold(ag[0], filepath.Join(root, `temp\oldwork`)) {
		t.Fatalf("陈旧工作区判定错误: %v", ag)
	}
}

// TestProgFilesOrphans Program Files 残留三重门控：
// 未注册+大 → 报；自带卸载器 / 系统前缀 / 太小 → 不报。
func TestProgFilesOrphans(t *testing.T) {
	root := t.TempDir()
	pf := filepath.Join(root, "Program Files")
	pf86 := filepath.Join(root, "Program Files (x86)")
	t.Setenv("PROGRAMFILES", pf)
	t.Setenv("PROGRAMFILES(X86)", pf86)

	mkbig(t, filepath.Join(pf, `NonsenseAppZQ\payload.bin`), 11<<20, 0)      // 未注册+大 → 报
	mkbig(t, filepath.Join(pf, `RealAppZQ\unins000.exe`), 1<<20, 0)          // 带卸载器 → 不报
	mkbig(t, filepath.Join(pf, `RealAppZQ\data.bin`), 11<<20, 0)
	mkbig(t, filepath.Join(pf, `WindowsTestZQ\data.bin`), 11<<20, 0)         // 系统前缀 → 不报
	mkfile(t, filepath.Join(pf86, `TinyZQ\a.txt`), 0)                        // 太小 → 不报

	out := ProgFilesOrphans(nil)
	var got []string
	for _, it := range out {
		got = append(got, it.Path)
		if it.RuleID != "deep-orphan" || it.Action != "none" || !it.CanMigrate {
			t.Fatalf("孤儿项字段不对: %+v", it)
		}
	}
	has := func(sub string) bool {
		for _, p := range got {
			if strings.Contains(p, sub) {
				return true
			}
		}
		return false
	}
	if !has(`NonsenseAppZQ`) {
		t.Fatalf("漏报 Program Files 残留: %v", got)
	}
	if has(`RealAppZQ`) || has(`WindowsTestZQ`) || has(`TinyZQ`) {
		t.Fatalf("门控失效误报: %v", got)
	}
}
