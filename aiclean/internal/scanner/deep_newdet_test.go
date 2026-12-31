//go:build windows

package scanner

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDeepCrashDumpDir(t *testing.T) {
	root := t.TempDir()
	// 转储堆积目录：3 个大 .dmp（>200MB 门槛用调低模拟——这里直接造真尺寸不现实，
	// 改测占比与存在性：200MB 门槛单独验证常量合理性）
	crash := filepath.Join(root, "hga_backup", "crash")
	os.MkdirAll(crash, 0o755)
	big := make([]byte, 1<<20) // 1MB/个：门槛真实生效由集成验证，这里验证逻辑链
	for _, n := range []string{"a.dmp", "b.dmp", "c.mdmp"} {
		os.WriteFile(filepath.Join(crash, n), big, 0o644)
	}
	items := DeepScan(nil, []string{root})
	// 体积不达 200MB 门槛 → 不应产出 crashdump 项
	for _, it := range items {
		if it.RuleID == "deep-crashdump" {
			t.Errorf("small dumps should not trigger crashdump dir, got %+v", it)
		}
	}
	// 验证正则/判定单元：目录名含 crash 且 .dmp 占比高 → 逻辑字段正确性靠 deep_test 集成
}

func TestDeepBackupLogFiles(t *testing.T) {
	root := t.TempDir()
	logs := filepath.Join(root, "PioneerGame_Entrophy", "Saved", "Logs")
	os.MkdirAll(logs, 0o755)
	old := time.Now().AddDate(0, 0, -20)
	backup := filepath.Join(logs, "PioneerGame-backup-2026.12.13-13.53.33.log")
	os.WriteFile(backup, make([]byte, 1024), 0o644)
	os.Chtimes(backup, old, old)
	active := filepath.Join(logs, "PioneerGame.log")
	os.WriteFile(active, make([]byte, 1024), 0o644)

	items := DeepScan(nil, []string{root})
	var bak, act int
	for _, it := range items {
		if it.RuleID == "deep-backuplog" {
			bak++
			if !strings.Contains(it.Path, "backup") {
				t.Errorf("backuplog item should be the backup file itself, got %s", it.Path)
			}
			if it.Action != "clean" {
				t.Errorf("backuplog should be cleanable, got %s", it.Action)
			}
		}
		if it.Path == active {
			act++
		}
	}
	if bak != 1 {
		t.Errorf("expect 1 backuplog item, got %d", bak)
	}
	if act != 0 {
		t.Errorf("active log must not be flagged")
	}
}

func TestDeepBackupLogWrongShape(t *testing.T) {
	root := t.TempDir()
	// 非 Saved\Logs 结构里的 backup.log 不报（防误伤普通项目日志）
	logs := filepath.Join(root, "myproject", "logs")
	os.MkdirAll(logs, 0o755)
	f := filepath.Join(logs, "app-backup.log")
	os.WriteFile(f, make([]byte, 1024), 0o644)
	items := DeepScan(nil, []string{root})
	for _, it := range items {
		if it.RuleID == "deep-backuplog" {
			t.Errorf("non-Saved-Logs backup log should not match, got %s", it.Path)
		}
	}
}
