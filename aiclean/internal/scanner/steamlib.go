//go:build windows

package scanner

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows/registry"

	"aiclean/internal/model"
)

// steamlib.go — Steam 多库发现：静态规则只认 C:\Program Files (x86)\Steam，
// 真实用户常把库放在 D:\steam / E:\SteamLibrary 等任意盘。
// 发现链：注册表 SteamPath → libraryfolders.vdf 解析 → 各固定盘常见位置探测。

// steamProbeDirs 各盘根下常见的 Steam 库位置（相对盘根）
var steamProbeDirs = []string{
	`Steam`, `steam`, `SteamLibrary`, `steamlibrary`,
	`Games\Steam`, `Games\SteamLibrary`,
	`Program Files (x86)\Steam`, `Program Files\Steam`,
}

var procGetDriveTypeW = k32.NewProc("GetDriveTypeW")

const driveFixed = 3 // DRIVE_FIXED

// FixedDrives 枚举固定盘盘符（C/D/E…，跳过光驱/可移动/网络盘）
func FixedDrives() []string {
	var out []string
	for l := 'C'; l <= 'Z'; l++ {
		root := string(l) + `:\`
		rp, err := syscall.UTF16PtrFromString(root)
		if err != nil {
			continue
		}
		dt, _, _ := procGetDriveTypeW.Call(uintptr(unsafe.Pointer(rp)))
		if dt == driveFixed {
			out = append(out, string(l))
		}
	}
	return out
}

// steamVDFPathRe libraryfolders.vdf 里 "path" 条目：
//   "1"    { "path"  "D:\steam"  ... }   或旧版   "1"  "D:\steam"
var steamVDFPathRe = regexp.MustCompile(`(?i)"path"\s+"([^"]+)"`)
var steamVDFLegacyRe = regexp.MustCompile(`(?m)^\s*"\d+"\s+"([A-Za-z]:[^"]+)"`)

// parseLibraryFolders 解析 libraryfolders.vdf 提取全部库路径
func parseLibraryFolders(vdf string) []string {
	b, err := os.ReadFile(vdf)
	if err != nil {
		return nil
	}
	s := string(b)
	seen := map[string]bool{}
	var out []string
	add := func(p string) {
		p = strings.ReplaceAll(p, `\`, `\`)
		p = filepath.Clean(p)
		low := strings.ToLower(p)
		if !seen[low] {
			seen[low] = true
			out = append(out, p)
		}
	}
	for _, m := range steamVDFPathRe.FindAllStringSubmatch(s, -1) {
		add(m[1])
	}
	for _, m := range steamVDFLegacyRe.FindAllStringSubmatch(s, -1) {
		add(m[1])
	}
	return out
}

// hasSteamApps 目录是否是 Steam 库根（含 steamapps 子目录）
func hasSteamApps(dir string) bool {
	st, err := os.Stat(filepath.Join(dir, "steamapps"))
	return err == nil && st.IsDir()
}

// SteamLibraries 发现全部 Steam 库根路径（去重、排序、稳定输出）。
// 注册表/盘符探测失败时静默跳过——无 Steam 机器返回空。
func SteamLibraries() []string {
	seen := map[string]bool{}
	var out []string
	add := func(p string) {
		if p == "" {
			return
		}
		p = filepath.Clean(p)
		low := strings.ToLower(p)
		if seen[low] || !hasSteamApps(p) {
			return
		}
		seen[low] = true
		out = append(out, p)
	}

	// 1) 注册表 SteamPath（安装根本身也是一个库）
	if k, err := registry.OpenKey(registry.CURRENT_USER, `Software\Valve\Steam`, registry.QUERY_VALUE); err == nil {
		if v, _, err := k.GetStringValue("SteamPath"); err == nil {
			v = strings.ReplaceAll(v, "/", `\`)
			add(v)
			// 2) libraryfolders.vdf 列出全部附加库
			vdf := filepath.Join(v, "steamapps", "libraryfolders.vdf")
			for _, lib := range parseLibraryFolders(vdf) {
				add(lib)
			}
		}
		k.Close()
	}

	// 3) 各固定盘常见位置探测（覆盖绿色安装/注册表缺失）
	for _, d := range FixedDrives() {
		for _, sub := range steamProbeDirs {
			cand := filepath.Join(d+`:\`, sub)
			add(cand)
			// 命中库根后顺带解析其 vdf（非默认安装根的附加库）
			vdf := filepath.Join(cand, "steamapps", "libraryfolders.vdf")
			for _, lib := range parseLibraryFolders(vdf) {
				add(lib)
			}
		}
	}
	sort.Strings(out)
	return out
}

// steamItemSpec 库内清理点规格（与静态规则同构，但路径动态）
type steamItemSpec struct {
	id, sub, note, risk, action string
}

var steamSpecs = []steamItemSpec{
	{"steamlib-shadercache", `steamapps\shadercache`, "着色器缓存：自动重建，删除后首次进游戏稍慢", "safe", "delete"},
	{"steamlib-depotcache", `steamapps\depotcache`, "预载/解密缓存残留", "safe", "delete"},
	{"steamlib-downloading", `steamapps\downloading`, "未完成下载：删除后对应游戏需重新下载", "caution", "review"},
	{"steamlib-workshop-dl", `steamapps\workshop\downloads`, "创意工坊下载缓存", "safe", "delete"},
	{"steamlib-dumps", `dumps`, "Steam 客户端崩溃转储", "safe", "delete"},
	{"steamlib-appcache-http", `appcache\httpcache`, "客户端网页缓存", "safe", "delete"},
	{"steamlib-appcache-html", `appcache\htmlcache`, "客户端网页缓存", "safe", "delete"},
	{"steamlib-logs", `logs`, "客户端日志", "safe", "delete"},
}

var workshopDisabledRe = regexp.MustCompile(`(?i)^\d+_disabled`)

// steamItemsFn 可替换的扫描钩子：单测置空防真实机器的 Steam 库污染断言
var steamItemsFn = SteamItems

// SteamItems 对各库生成动态扫描项；exclude 为静态规则已覆盖路径（防重复）。
// 全部走通用统计与进程检查，产出与规则项一致的 ScanItem。
func SteamItems(exclude map[string]bool, procs map[string]bool) []model.ScanItem {
	var out []model.ScanItem
	for _, lib := range SteamLibraries() {
		for _, spec := range steamSpecs {
			p := filepath.Join(lib, spec.sub)
			st, err := os.Stat(p)
			if err != nil || !st.IsDir() {
				continue
			}
			low := normPath(p)
			if exclude[low] {
				continue // 默认安装位置已被静态规则覆盖
			}
			sz, files, lastMod, skipped := dirSize(p)
			if sz == 0 && files == 0 {
				continue
			}
			r := model.Rule{ID: spec.id, Tool: "Steam 库 " + shortDir(lib), Category: "game", Risk: spec.risk, Action: spec.action, RequiresClosed: []string{"steam"}}
			it := r.ToItem(p, shortDir(p))
			it.Note = spec.note + "（" + lib + "）"
			it.Size, it.Files, it.LastMod, it.Skipped = sz, files, lastMod.Format("2006-01-02"), skipped
			if procMatch(procs, "steam") {
				it.LockedBy = append(it.LockedBy, "steam")
				it.State, it.StatusTxt, it.RiskTxt = "locked", "暂不可操作", "运行中"
			}
			out = append(out, it)
		}
		// 创意工坊已停用内容：<appid>_disabled_xxx（不再加载的死重）
		content := filepath.Join(lib, `steamapps\workshop\content`)
		if entries, err := os.ReadDir(content); err == nil {
			for _, e := range entries {
				if !e.IsDir() || !workshopDisabledRe.MatchString(e.Name()) {
					continue
				}
				p := filepath.Join(content, e.Name())
				sz, files, lastMod, _ := dirSize(p)
				if sz == 0 {
					continue
				}
				r := model.Rule{ID: "steamlib-workshop-disabled", Tool: "Steam 库 " + shortDir(lib), Category: "game", Risk: "caution", Action: "review", RequiresClosed: []string{"steam"}}
				it := r.ToItem(p, shortDir(p))
				it.Note = "已停用的创意工坊内容：游戏不再加载，重新订阅需重新下载（" + lib + "）"
				it.Size, it.Files, it.LastMod = sz, files, lastMod.Format("2006-01-02")
				out = append(out, it)
			}
		}
	}
	return out
}

