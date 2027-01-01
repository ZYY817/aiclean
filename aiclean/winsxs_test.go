package main

import "testing"

const zhSample = `
组件存储(WinSxS)信息:

Windows 资源管理器报告的组件存储大小 : 9.47 GB
组件存储的实际大小 : 9.12 GB
与 Windows 共享的组件 : 5.60 GB
备份和已禁用的功能 : 3.21 GB
缓存和临时数据 : 312.55 MB
上次清理日期 : 2026-11-20 08:30:15
回收的程序包数 : 4
建议使用组件存储清理 : 是
`

const enSample = `
Component Store (WinSxS) information:

Windows Explorer Reported Size of Component Store : 8.23 GB
Actual Size of Component Store : 7.98 GB
Shared with Windows : 5.10 GB
Backups and Disabled Features : 2.50 GB
Cache and Temporary Data : 390.20 MB
Date of Last Cleanup : 2026-11-20 08:30:15
Number of Reclaimable Packages : 3
Component Store Cleanup Recommended : Yes
`

func gb(v float64) int64  { return int64(v * 1024 * 1024 * 1024) }
func mb(v float64) int64  { return int64(v * 1024 * 1024) }

func TestDismAnalyzeZH(t *testing.T) {
	rep, act, sh, bak, cch, rec := dismAnalyze(zhSample)
	if rep != gb(9.47) || act != gb(9.12) || sh != gb(5.60) {
		t.Errorf("zh sizes wrong: %d %d %d", rep, act, sh)
	}
	if bak != gb(3.21) || cch != mb(312.55) {
		t.Errorf("zh reclaimable wrong: bak=%d cache=%d", bak, cch)
	}
	if !rec {
		t.Error("zh recommend not detected")
	}
}

func TestDismAnalyzeEN(t *testing.T) {
	rep, act, _, bak, _, rec := dismAnalyze(enSample)
	if rep != gb(8.23) || act != gb(7.98) || bak != gb(2.50) {
		t.Errorf("en sizes wrong: %d %d %d", rep, act, bak)
	}
	if !rec {
		t.Error("en recommend not detected")
	}
}

func TestDismPercent(t *testing.T) {
	if dismPercent("已完成 45.2%") != 45 {
		t.Error("zh percent")
	}
	if dismPercent("[==========  67.9%  ]") != 67 {
		t.Error("en percent")
	}
	if dismPercent("无进度行") != -1 {
		t.Error("no percent should be -1")
	}
}

func TestParseSizeText(t *testing.T) {
	if parseSizeText("大小 : 1,024.50 MB") != mb(1024.50) {
		t.Error("thousands separator")
	}
	if parseSizeText("312.55 MB") != mb(312.55) {
		t.Error("mb plain")
	}
	if parseSizeText("没有尺寸") != 0 {
		t.Error("no size should be 0")
	}
}
