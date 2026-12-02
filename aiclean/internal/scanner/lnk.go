//go:build windows

package scanner

import (
	"encoding/binary"
	"os"
	"strings"
	"unicode/utf16"
)

// lnk.go — Shell Link (.lnk) 目标解析：只读 LinkInfo 的 LocalBasePath，
// 足够判断"快捷方式指向的程序还在不在"。不解析完整 ShellLink 规范。

// lnkTarget 返回 (target, broken)：
//   - 目标提取失败/非本地路径/盘符不在线 → broken=false（无法判定不误报）
//   - 目标是存在的路径 → false；不存在 → true
func lnkTarget(path string) (string, bool) {
	f, err := os.Open(path)
	if err != nil {
		return "", false
	}
	defer f.Close()
	buf := make([]byte, 256*1024)
	n, _ := f.Read(buf)
	buf = buf[:n]
	if n < 0x4C || binary.LittleEndian.Uint32(buf) != 0x4C {
		return "", false
	}
	flags := binary.LittleEndian.Uint32(buf[0x14:])
	off := 0x4C
	if flags&0x1 != 0 { // HasLinkTargetIDList
		if off+2 > n {
			return "", false
		}
		off += 2 + int(binary.LittleEndian.Uint16(buf[off:]))
	}
	if flags&0x2 == 0 || off+0x24 > n { // 无 LinkInfo
		return "", false
	}
	li := buf[off:]
	liFlags := binary.LittleEndian.Uint32(li[0x8:])
	hdrSize := binary.LittleEndian.Uint32(li[0x4:])
	var target string
	// 优先 Unicode（LinkInfoHeaderSize>=0x24 且 LocalBasePathAndCommonSuffixOffsetUnicodePresent）
	if liFlags&0x2 != 0 && hdrSize >= 0x24 && len(li) >= 0x24 {
		uoff := int(binary.LittleEndian.Uint32(li[0x1C:]))
		if uoff > 0 && uoff < len(li) {
			target = utf16zstr(li[uoff:])
		}
	}
	if target == "" && liFlags&0x1 != 0 { // LocalBasePath ANSI
		aoff := int(binary.LittleEndian.Uint32(li[0x10:]))
		if aoff > 0 && aoff < len(li) {
			target = azstr(li[aoff:])
		}
	}
	if target == "" || len(target) < 3 || target[1] != ':' {
		return "", false // shell 对象/相对路径/无本地目标——无法判定
	}
	if !driveOnline(target) {
		return "", false // 盘符不在线：无法判定不误报
	}
	_, err = os.Stat(target)
	return target, os.IsNotExist(err)
}

func azstr(b []byte) string {
	if i := indexByte(b, 0); i >= 0 {
		b = b[:i]
	}
	return string(b)
}

func utf16zstr(b []byte) string {
	var u []uint16
	for i := 0; i+1 < len(b); i += 2 {
		c := binary.LittleEndian.Uint16(b[i:])
		if c == 0 {
			break
		}
		u = append(u, c)
	}
	return string(utf16.Decode(u))
}

func indexByte(b []byte, c byte) int {
	for i, x := range b {
		if x == c {
			return i
		}
	}
	return -1
}

// driveOnline 目标盘根是否存在（脱机盘符按"无法判定"处理，沿用 missing-target 同一口径）
func driveOnline(target string) bool {
	if len(target) < 3 {
		return true
	}
	vol := strings.ToUpper(target[:2]) + `\`
	_, err := os.Stat(vol)
	return err == nil
}
