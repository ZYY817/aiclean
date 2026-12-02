// Command climigrate 命令行迁移：复用 internal/migrate + ops 账本，
// 与界面迁移同一套流程（复制 → 校验 → junction → 记账 → 清备份）。
//
//	go run ./cmd/climigrate -dst D:
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"aiclean/internal/junction"
	"aiclean/internal/migrate"
	"aiclean/internal/ops"
)

func gb(b int64) string { return fmt.Sprintf("%.2f GB", float64(b)/1e9) }

func main() {
	drive := flag.String("dst", "D:", "目标盘")
	flag.Parse()

	s, err := ops.NewStore()
	if err != nil {
		fmt.Fprintln(os.Stderr, "store:", err)
		os.Exit(1)
	}

	home := os.Getenv("USERPROFILE")
	lad := filepath.Join(home, "AppData", "Local")
	type job struct{ src, ruleID string }
	jobs := []job{
		// GPU/系统着色器缓存（重建型，增长大户）
		{filepath.Join(lad, "D3DSCache"), "dx-d3dscache"},
		{filepath.Join(lad, "NVIDIA", "DXCache"), "nv-dxcache"},
		{filepath.Join(lad, "NVIDIA", "GLCache"), "nv-glcache"},
		// 开发工具包缓存（重建型）
		{filepath.Join(home, ".nuget", "packages"), "nuget-packages"},
		{filepath.Join(home, ".gradle", "caches"), "gradle-caches"},
		{filepath.Join(home, ".cargo", "registry"), "cargo-registry"},
		{filepath.Join(lad, "pnpm", "store"), "pnpm-store"},
		{filepath.Join(lad, "go-build"), "go-build"},
		{filepath.Join(lad, "ms-playwright"), "ms-playwright"},
	}
	// 浏览器逐 Profile 缓存子目录（glob 展开，有多少算多少）
	browserKinds := []string{
		"Cache", "Code Cache", "GPUCache", "Crashpad",
		"DawnGraphiteCache", "DawnWebGPUCache",
		filepath.Join("Service Worker", "CacheStorage"),
	}
	isProfile := func(name string) bool {
		if name == "Default" || name == "System Profile" || name == "Guest Profile" {
			return true
		}
		return strings.HasPrefix(name, "Profile ") && len(name) == len("Profile ")+1
	}
	for bname, root := range map[string]string{
		"chrome": filepath.Join(lad, "Google", "Chrome", "User Data"),
		"edge":   filepath.Join(lad, "Microsoft", "Edge", "User Data"),
	} {
		profs, _ := os.ReadDir(root)
		for _, p := range profs {
			if !p.IsDir() || !isProfile(p.Name()) {
				continue // 只迁真实 Profile——User Data 下几十个系统组件目录不是
			}
			for _, k := range browserKinds {
				// 目录不存在也加入（任务循环会建空目录再挂 junction——
				// 让浏览器未来写入直接落 D:）。CacheStorage 要求 Service Worker 父目录存在。
				if k == filepath.Join("Service Worker", "CacheStorage") {
					if _, err := os.Stat(filepath.Join(root, p.Name(), "Service Worker")); err != nil {
						continue
					}
				}
				jobs = append(jobs, job{filepath.Join(root, p.Name(), k),
					"browser-" + bname + "-" + strings.ReplaceAll(strings.ToLower(p.Name()), " ", "-")})
			}
		}
	}

	var freed int64
	for _, j := range jobs {
		dst := filepath.Join(*drive+`\`, "AIClean-Moved", j.ruleID, filepath.Base(j.src))
		fmt.Printf("\n== %s → %s\n", j.src, dst)
		// 已迁过的跳过；不存在的先建空目录（让 junction 占位，未来写入自动落 D:）
		if junction.IsJunction(j.src) {
			fmt.Println("  已是 junction，跳过")
			continue
		}
		if _, err := os.Lstat(j.src); err != nil {
			os.MkdirAll(j.src, 0o755)
		}

		// 预检
		bad := false
		for _, c := range migrate.Preflight(j.src, dst) {
			mark := "✓"
			if !c.OK {
				mark, bad = "✗", true
			}
			fmt.Printf("  %s %s %s\n", mark, c.Name, c.Msg)
		}
		if bad {
			fmt.Println("  跳过（预检未过）")
			continue
		}

		rec, err := migrate.Migrate(j.src, dst)
		if err != nil {
			fmt.Printf("  ✗ 迁移失败: %v (rolledBack=%v)\n", err, rec.RolledB)
			s.Log("migrate", j.src, rec.Size, false, err.Error())
			continue
		}
		s.MigAdd(j.src, dst, rec.Bak, rec.Size)
		s.Log("migrate", j.src, rec.Size, true, "→ "+dst)
		fmt.Printf("  ✓ junction 已建（%s, %d 文件）\n", gb(rec.Size), rec.Files)

		// 抽查：通过 junction 原路径读一个文件
		ents, _ := os.ReadDir(j.src)
		if len(ents) == 0 && rec.Files > 0 {
			fmt.Println("  ✗ junction 读不到内容，保留备份不动")
			continue
		}

		// 验证通过 → 删备份、标记完成（同界面"清理备份"）
		if err := os.RemoveAll(rec.Bak); err != nil {
			fmt.Printf("  ✗ 备份删除失败（数据安全，可手动删 %s）: %v\n", rec.Bak, err)
			continue
		}
		s.MigFinish(j.src)
		s.Log("migrate", j.src, rec.Size, true, "已清理备份（原 → "+dst+"）")
		freed += rec.Size
		fmt.Printf("  ✓ 备份已清，释放 %s\n", gb(rec.Size))
	}
	fmt.Printf("\n合计释放 %s\n", gb(freed))
}
