package ops

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestVolQuarPreferred 源在 D: → 隔离项落卷级目录而非中央 store。
// 这是分卷隔离的核心语义：同卷 rename 秒移，不跨卷搬运、不占别的盘空间。
func TestVolQuarPreferred(t *testing.T) {
	s := tStore(t)
	src, _ := mkTree(t)
	m, err := s.Quarantine(src, "App", "", 30)
	if err != nil {
		t.Fatalf("quarantine: %v", err)
	}
	vol := strings.ToUpper(strings.TrimSuffix(filepath.VolumeName(src), ":"))
	wantDir := filepath.Join(s.volQuarBase, vol+"-qar")
	if got := s.findQuar(m.ID); !strings.HasPrefix(got, wantDir) {
		t.Fatalf("应落卷级目录 %s，实际 %s", wantDir, got)
	}
	// 中央目录里不应有
	if _, err := os.Stat(filepath.Join(s.quarDir(), m.ID)); err == nil {
		t.Fatal("不应落中央隔离区")
	}
}

// TestVolQuarFallback 卷级目录建不了（base 是个文件，MkdirAll 必败）→ 回退中央。
// 对应生产场景：C:\ 根要管理员、公司策略机锁盘根。
func TestVolQuarFallback(t *testing.T) {
	s := tStore(t)
	// 把重定向 base 换成一个文件：MkdirAll(文件/D-qar) 必失败
	blocker := filepath.Join(t.TempDir(), "blocker")
	os.WriteFile(blocker, []byte("x"), 0o644)
	s.volQuarBase = blocker
	src, _ := mkTree(t)
	m, err := s.Quarantine(src, "App", "", 30)
	if err != nil {
		t.Fatalf("quarantine: %v", err)
	}
	if got := s.findQuar(m.ID); !strings.HasPrefix(got, s.quarDir()) {
		t.Fatalf("建不了卷级应回退中央，实际 %s", got)
	}
}

// TestVolQuarRestoreCrossRoot 卷级隔离项可正常还原（跨根查找链路）
func TestVolQuarRestoreCrossRoot(t *testing.T) {
	s := tStore(t)
	src, size := mkTree(t)
	m, err := s.Quarantine(src, "App", "", 30)
	if err != nil {
		t.Fatalf("quarantine: %v", err)
	}
	// 确认确实落在卷级（重定向）目录，而非中央——否则这个测试没意义
	if strings.HasPrefix(s.findQuar(m.ID), s.quarDir()) {
		t.Skip("未落卷级目录，跨根语义未被覆盖")
	}
	if err := s.Restore(m.ID); err != nil {
		t.Fatalf("restore: %v", err)
	}
	if st, err := os.Stat(src); err != nil || !st.IsDir() {
		t.Fatal("还原后原路径不存在")
	}
	if _, f := dirStat(src); f == 0 {
		t.Fatal("还原后内容为空")
	}
	_ = size
}

// TestVolQuarPurgeCrossRoot 卷级隔离项可永久删除
func TestVolQuarPurgeCrossRoot(t *testing.T) {
	s := tStore(t)
	src, _ := mkTree(t)
	m, err := s.Quarantine(src, "App", "", 30)
	if err != nil {
		t.Fatalf("quarantine: %v", err)
	}
	if err := s.Purge(m.ID); err != nil {
		t.Fatalf("purge: %v", err)
	}
	if s.findQuar(m.ID) != "" {
		t.Fatal("purge 后仍能定位")
	}
}

// TestVolQuarIDValidation 敌意 id 必须被拒（分卷重构后校验语义不变）
func TestVolQuarIDValidation(t *testing.T) {
	s := tStore(t)
	for _, bad := range []string{"", ".", "..", `..\x`, `a/b`, `a\b`} {
		if err := s.Purge(bad); err == nil {
			t.Fatalf("Purge(%q) 应拒绝", bad)
		}
		if err := s.Restore(bad); err == nil {
			t.Fatalf("Restore(%q) 应拒绝", bad)
		}
	}
}
