//go:build windows

package scanner

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

// TestLnkMalformed 畸形 .lnk 必须安全返回无法判定（不 panic、不误报 broken）
func TestLnkMalformed(t *testing.T) {
	dir := t.TempDir()
	cases := map[string][]byte{
		"empty.lnk":   {},
		"tiny.lnk":    {0x4C, 0x00, 0x00}, // 小于 header
		"badmagic.lnk": append([]byte{0x00, 0x00, 0x00, 0x00}, make([]byte, 0x80)...),
		// 魔数对但 header 只有半截（flags 处截断）
		"trunc-hdr.lnk": append([]byte{0x4C, 0, 0, 0}, make([]byte, 0x10)...),
		// flags 声明有 LinkTargetIDList 但文件在 IDListSize 处截断
		"trunc-idlist.lnk": func() []byte {
			b := make([]byte, 0x4C)
			binary.LittleEndian.PutUint32(b, 0x4C)
			binary.LittleEndian.PutUint32(b[0x14:], 0x3) // HasLinkTargetIDList|HasLinkInfo
			return b
		}(),
		// IDListSize 巨大（跳远）→ off+0x24 > n → 无 LinkInfo
		"huge-idlist.lnk": func() []byte {
			b := make([]byte, 0x50)
			binary.LittleEndian.PutUint32(b, 0x4C)
			binary.LittleEndian.PutUint32(b[0x14:], 0x3)
			binary.LittleEndian.PutUint16(b[0x4C:], 0xFFFF)
			return b
		}(),
		// LinkInfo 存在但 uoff/aoff 指向缓冲外 → 无 target
		"bad-off.lnk": func() []byte {
			b := make([]byte, 0x4C+0x24)
			binary.LittleEndian.PutUint32(b, 0x4C)
			binary.LittleEndian.PutUint32(b[0x14:], 0x2) // HasLinkInfo only
			li := b[0x4C:]
			binary.LittleEndian.PutUint32(li[0x4:], 0x24)   // headerSize
			binary.LittleEndian.PutUint32(li[0x8:], 0x3)    // liFlags: volume+unicode
			binary.LittleEndian.PutUint32(li[0x10:], 0xFF)  // aoff 越界
			binary.LittleEndian.PutUint32(li[0x1C:], 0xFFF) // uoff 越界
			return b
		}(),
	}
	for name, raw := range cases {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, raw, 0o644); err != nil {
			t.Fatal(err)
		}
		if tgt, broken := lnkTarget(p); broken || tgt != "" {
			t.Fatalf("%s: 畸形文件应返回无法判定, got target=%q broken=%v", name, tgt, broken)
		}
	}
}
