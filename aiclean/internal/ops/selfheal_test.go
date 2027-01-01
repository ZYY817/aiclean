package ops

import (
	"os"
	"path/filepath"
	"testing"
)

// TestCentralQuarDirRecreated 中央隔离目录被外部删掉后，回退路径的复制流仍能自愈
func TestCentralQuarDirRecreated(t *testing.T) {
	s := tStore(t)
	// 强制中央：base 用文件 blocker 让卷级建不了
	blocker := filepath.Join(t.TempDir(), "b")
	os.WriteFile(blocker, []byte("x"), 0o644)
	s.volQuarBase = blocker
	// 删掉中央隔离目录本身
	os.RemoveAll(s.quarDir())
	src, _ := mkTree(t)
	m, err := s.Quarantine(src, "App", "", 30)
	if err != nil {
		t.Fatalf("中央目录缺失时应自愈: %v", err)
	}
	if s.findQuar(m.ID) == "" {
		t.Fatal("隔离项不可定位")
	}
}
