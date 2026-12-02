// Command cliwipe 撤销 climigrate 误建的浏览器 junction：
// 遍历迁移账本，移除所有 src 位于浏览器 User Data 下的记录——
// 删掉 junction 点（不伤目标），删除 D: 侧空目录，账本除名。
package main

import (
	"flag"
	"fmt"
	"os"
	"strings"

	"aiclean/internal/junction"
	"aiclean/internal/ops"
)

func main() {
	dry := flag.Bool("dry", false, "只报告不执行")
	flag.Parse()
	s, err := ops.NewStore()
	if err != nil {
		fmt.Println("store:", err)
		os.Exit(1)
	}
	var n int
	for _, m := range s.MigListAll() {
		src, _ := m["src"].(string)
		dst, _ := m["dst"].(string)
		if !strings.Contains(src, `\User Data\`) {
			continue
		}
		n++
		fmt.Println("==", src)
		if *dry {
			continue
		}
		if junction.IsJunction(src) {
			if err := os.Remove(src); err != nil {
				fmt.Println("  ✗ junction 移除失败:", err)
				continue
			}
		}
		os.RemoveAll(dst) // 目标都是空目录
		s.MigRemove(src)
		fmt.Println("  ✓ 已撤销")
	}
	fmt.Printf("\n处理 %d 条\n", n)
}
