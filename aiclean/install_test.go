package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSamePath(t *testing.T) {
	cases := []struct{ a, b string; want bool }{
		{`C:\x\a.exe`, `C:\x\a.exe`, true},
		{`C:\x\A.EXE`, `c:\X\a.exe`, true},   // 大小写不敏感
		{`C:\x\a.exe`, `C:\x\b.exe`, false},
		{`C:\x\a.exe`, `C:\x\a.exe\`, true}, // Clean 归一后等价
	}
	for _, c := range cases {
		if got := samePath(c.a, c.b); got != c.want {
			t.Errorf("samePath(%q,%q)=%v want %v", c.a, c.b, got, c.want)
		}
	}
}

func TestCopySelfIntegrity(t *testing.T) {
	// copySelf 复制的是 os.Executable——测试里就是测试二进制自身，恰好可验证完整性
	dst := filepath.Join(t.TempDir(), "sub", "aiclean.exe")
	if err := copySelf(dst); err != nil {
		t.Fatal(err)
	}
	a, _ := os.Stat(dst)
	self, _ := selfPath()
	b, _ := os.Stat(self)
	if a.Size() != b.Size() || a.Size() == 0 {
		t.Errorf("大小不一致 dst=%d self=%d", a.Size(), b.Size())
	}
	// .tmp 不残留
	if _, err := os.Stat(dst + ".tmp"); !os.IsNotExist(err) {
		t.Error(".tmp 残留")
	}
}
