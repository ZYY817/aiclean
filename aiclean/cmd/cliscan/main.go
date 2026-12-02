// Command cliscan 是 AIClean 的命令行扫描/清理入口：复用同一套 rules.json、
// scanner 与 ops，安全过滤与界面"自动清理"完全一致（只清 active 的按龄项和
// 低风险整删项；锁定/管理员/报告项/review/特殊项一律不碰）。
//
// 用法（在 aiclean 模块根目录）：
//	go run ./cmd/cliscan            # 扫描 + 报告，不删任何东西
//	go run ./cmd/cliscan -clean     # 扫描 + 清理安全项
//	go run ./cmd/cliscan -top 30    # 报告显示前 30 项
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"unsafe"

	"aiclean/internal/model"
	"aiclean/internal/ops"
	"aiclean/internal/scanner"
)

var (
	advapi             = syscall.NewLazyDLL("advapi32.dll")
	kernel32           = syscall.NewLazyDLL("kernel32.dll")
	procOpenProcTok    = advapi.NewProc("OpenProcessToken")
	procGetTokInfo     = advapi.NewProc("GetTokenInformation")
	procCurrentProcess = kernel32.NewProc("GetCurrentProcess")
	procCloseHandle    = kernel32.NewProc("CloseHandle")
)

func isAdmin() bool {
	var tok syscall.Handle
	h, _, _ := procCurrentProcess.Call()
	r, _, _ := procOpenProcTok.Call(h, 0x0008 /*TOKEN_QUERY*/, uintptr(unsafe.Pointer(&tok)))
	if r == 0 {
		return false
	}
	defer procCloseHandle.Call(uintptr(tok))
	var elev uint32
	var retLen uint32
	r, _, _ = procGetTokInfo.Call(uintptr(tok), 20 /*TokenElevation*/, uintptr(unsafe.Pointer(&elev)), 4, uintptr(unsafe.Pointer(&retLen)))
	return r != 0 && elev != 0
}

func normPath(p string) string { return strings.ToLower(filepath.Clean(p)) }

// ignorePaths 与 main.go applyIgnoreFilters 同源：用户在界面点过"不再提示"的项，
// 命令行同样跳过。
func ignorePaths(s *ops.Store) map[string]bool {
	ps := map[string]bool{}
	p := s.Prefs()
	for _, v := range anySlice(p["ignorePaths"]) {
		if str, ok := v.(string); ok {
			ps[normPath(str)] = true
		}
	}
	for _, v := range anySlice(p["ignoreRules"]) {
		if str, ok := v.(string); ok {
			ps["rule:"+str] = true
		}
	}
	return ps
}

func anySlice(v any) []any {
	if a, ok := v.([]any); ok {
		return a
	}
	return nil
}

// candidates 与 main.go autoCleanCandidates 逐条对应：状态 active、非报告/特殊/
// 管理员项；可整删的仅 risk=cache 且非启发式；或按龄项走 Prune。
func candidates(items []model.ScanItem) (prune, del []model.ScanItem) {
	for _, it := range items {
		if it.State != "active" || it.ReportOnly || it.Special != "" || it.NeedsAdmin {
			continue
		}
		if it.Prunable && it.PruneDays > 0 {
			prune = append(prune, it)
		} else if it.Action == "clean" && !it.Heuristic && it.Risk == "cache" {
			del = append(del, it)
		}
	}
	return
}

func gb(b int64) string {
	if b >= 1e9 {
		return fmt.Sprintf("%.2f GB", float64(b)/1e9)
	}
	return fmt.Sprintf("%.1f MB", float64(b)/1e6)
}

func main() {
	rulesPath := flag.String("rules", filepath.Join("..", "rules.json"), "rules.json 路径")
	clean := flag.Bool("clean", false, "清理安全项（默认只报告）")
	deep := flag.Bool("deep", false, "深度扫描（空目录/垃圾/快捷方式/残留）")
	top := flag.Int("top", 25, "报告显示条数")
	flag.Parse()

	scanner.Admin = isAdmin()
	fmt.Printf("admin=%v\n", scanner.Admin)

	rules, err := scanner.LoadRules(*rulesPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "加载规则失败:", err)
		os.Exit(1)
	}
	var items []model.ScanItem
	if *deep {
		fmt.Printf("规则 %d 条，深度扫描中…\n", len(rules))
		items = scanner.ScanDeep(rules)
	} else {
		fmt.Printf("规则 %d 条，扫描中…\n", len(rules))
		items = scanner.Scan(rules)
	}

	st, serr := ops.NewStore()
	if serr != nil {
		fmt.Fprintln(os.Stderr, "store 初始化失败:", serr)
		os.Exit(1)
	}
	ignored := ignorePaths(st)

	var active, locked, admin, review, other int64
	var rep []model.ScanItem
	for _, it := range items {
		if ignored[normPath(it.Path)] || ignored["rule:"+it.RuleID] {
			continue
		}
		rep = append(rep, it)
		switch {
		case it.NeedsAdmin:
			admin += it.Size
		case it.State == "locked":
			locked += it.Size
		case it.State == "active" && it.Action == "clean":
			active += it.Size
		default:
			other += it.Size
		}
		if it.Risk != "cache" {
			review += it.Size
		}
	}
	sort.Slice(rep, func(i, j int) bool { return rep[i].Size > rep[j].Size })

	fmt.Printf("\n命中 %d 项 | 可清理(active) %s | 锁定 %s | 需管理员 %s | 其他/review %s\n\n",
		len(rep), gb(active), gb(locked), gb(admin), gb(other))
	n := *top
	if len(rep) < n {
		n = len(rep)
	}
	for _, it := range rep[:n] {
		state := it.State
		if it.NeedsAdmin {
			state = "admin"
		}
		fmt.Printf("%9s  %-7s %-8s %s  (%s)\n", gb(it.Size), state, it.App, it.Path, it.Risk)
	}

	if !*clean {
		fmt.Println("\n只报告，未删除。加 -clean 执行安全清理。")
		return
	}

	prune, del := candidates(rep)
	fmt.Printf("\n清理：按龄 %d 项 + 整删 %d 项\n", len(prune), len(del))
	var freed int64
	for _, it := range prune {
		b, f, e := st.PruneApp(it.Path, it.PruneDays, it.App)
		if e != nil {
			fmt.Printf("  ✗ prune %s: %v\n", it.Path, e)
			continue
		}
		if b > 0 {
			fmt.Printf("  ✓ prune %s  → %s (%d 文件)\n", it.Path, gb(b), f)
			freed += b
		}
	}
	for _, it := range del {
		sz, _, e := st.Delete(it.Path, it.App)
		if e != nil {
			fmt.Printf("  ✗ del %s: %v\n", it.Path, e)
			continue
		}
		if sz > 0 {
			fmt.Printf("  ✓ del %s  → %s\n", it.Path, gb(sz))
		}
		freed += sz
	}
	st.LogApp("cliclean", "AIClean", "命令行", freed, true, fmt.Sprintf("CLI 清理释放 %s", gb(freed)))
	fmt.Printf("\n共释放 %s\n", gb(freed))
}
