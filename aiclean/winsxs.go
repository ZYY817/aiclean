package main

/* WinSxS 组件存储清理：系统更新残留是 C 盘最大单项之一。
   安全原则：绝不直接碰 WinSxS 文件——唯一受支持的通道是 DISM API。
   AnalyzeComponentStore 输出是本地化文本（中文系统出中文），解析按
   「数字+单位」结构提取而非关键字，兼容中英双语。 */

import (
	"fmt"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
)

// parseSizeText "8.51 GB" / "200.00 MB" / "1,024.50 MB" → bytes
func parseSizeText(s string) int64 {
	s = strings.ReplaceAll(s, ",", "")
	m := regexp.MustCompile(`([\d.]+)\s*(GB|MB|KB|字节|bytes?|TB)`).FindStringSubmatch(strings.ToUpper(s))
	if m == nil {
		return 0
	}
	v, err := strconv.ParseFloat(m[1], 64)
	if err != nil {
		return 0
	}
	switch m[2] {
	case "TB":
		return int64(v * 1024 * 1024 * 1024 * 1024)
	case "GB":
		return int64(v * 1024 * 1024 * 1024)
	case "MB":
		return int64(v * 1024 * 1024)
	case "KB":
		return int64(v * 1024)
	case "字节", "BYTES", "BYTE":
		return int64(v)
	}
	return 0
}

// dismAnalyze 解析 AnalyzeComponentStore 输出（中英双语）：
// 按行序提取所有「数字+单位」尺寸行——中文输出顺序为：
//
//	资源管理器报告大小 / 实际大小 / 共享组件 / 备份和已禁用功能 / 缓存和临时数据
//
// 英文输出同序（Reported Size / Actual Size / Shared with Windows / Backups and Disabled Features / Cache and Temporary Data）
func dismAnalyze(out string) (reported, actual, shared, backups, cache int64, recommend bool) {
	var sizes []int64
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if !strings.Contains(line, ":") && !strings.Contains(line, "：") {
			continue
		}
		if sz := parseSizeText(line); sz > 0 {
			sizes = append(sizes, sz)
		}
		low := strings.ToLower(line)
		if strings.Contains(line, "建议使用组件存储清理") || strings.Contains(low, "component store cleanup recommended") {
			if strings.Contains(line, "是") || strings.Contains(low, "yes") {
				recommend = true
			}
		}
	}
	// 尺寸行按文档顺序：reported/actual/shared/backups/cache（缺一补 0，顺序不乱）
	if len(sizes) >= 5 {
		reported, actual, shared, backups, cache = sizes[0], sizes[1], sizes[2], sizes[3], sizes[4]
	} else if len(sizes) >= 2 {
		reported, actual = sizes[0], sizes[1]
	}
	return
}

// winsxsAnalyze: JS `await winsxsAnalyze()` → 组件存储占用报告
func winsxsAnalyze(_ ...any) (any, error) {
	stop := startHeartbeat()
	defer close(stop)
	if !isAdmin() {
		return map[string]any{"ok": false, "needAdmin": true, "error": "分析组件存储需要管理员权限"}, nil
	}
	c := exec.Command("dism.exe", "/Online", "/Cleanup-Image", "/AnalyzeComponentStore")
	c.SysProcAttr = hideWindowAttr()
	out, err := c.CombinedOutput()
	text := string(out)
	if err != nil && text == "" {
		return map[string]any{"ok": false, "error": fmt.Sprintf("DISM 分析失败：%v", err)}, nil
	}
	reported, actual, shared, backups, cache, recommend := dismAnalyze(text)
	reclaimable := backups + cache
	return map[string]any{
		"ok": true, "reported": reported, "actual": actual, "shared": shared,
		"backups": backups, "cache": cache, "reclaimable": reclaimable, "recommend": recommend,
	}, nil
}

// dismPercent 从 DISM 进度行提取百分比（"已完成 45.2%" / "[==== 45.2% ==]"）
func dismPercent(line string) int {
	m := regexp.MustCompile(`(\d+(?:\.\d+)?)\s*%`).FindStringSubmatch(line)
	if m == nil {
		return -1
	}
	v, err := strconv.ParseFloat(m[1], 64)
	if err != nil {
		return -1
	}
	return int(v)
}

// winsxsClean: JS `await winsxsClean()` → StartComponentCleanup（不进隔离区：
// 这是系统自己的清理 API，删除的是 Windows 更新取代的旧组件副本，系统级安全语义）
func winsxsClean(_ ...any) (any, error) {
	stop := startHeartbeat()
	defer close(stop)
	if !isAdmin() {
		return map[string]any{"ok": false, "needAdmin": true, "error": "需要管理员权限"}, nil
	}
	// 前置快照：清理完成后算差值得到真实释放量
	before, err2 := winsxsAnalyze()
	var beforeSize int64
	if err2 == nil {
		if bm, ok := before.(map[string]any); ok {
			beforeSize, _ = bm["actual"].(int64)
		}
	}
	c := exec.Command("dism.exe", "/Online", "/Cleanup-Image", "/StartComponentCleanup")
	c.SysProcAttr = hideWindowAttr()
	out, err := c.CombinedOutput()
	text := string(out)
	// DISM 输出量大进度行刷不出来（重定向后无控制台进度），用完成态回报
	if err != nil {
		return map[string]any{"ok": false, "error": fmt.Sprintf("清理失败：%v。%s", err, tail(text, 300))}, nil
	}
	after, _ := winsxsAnalyze()
	var afterSize int64
	if am, ok := after.(map[string]any); ok {
		afterSize, _ = am["actual"].(int64)
	}
	freed := beforeSize - afterSize
	if freed < 0 {
		freed = 0
	}
	s, _ := mustStore()
	if s != nil {
		s.LogApp("clean", "系统更新残留", `C:\Windows\WinSxS`, freed, true, "DISM StartComponentCleanup")
	}
	return map[string]any{"ok": true, "freed": freed, "before": beforeSize, "after": afterSize}, nil
}

func tail(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) > n {
		return "…" + s[len(s)-n:]
	}
	return s
}
