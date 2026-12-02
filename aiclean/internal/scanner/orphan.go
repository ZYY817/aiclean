//go:build windows

package scanner

import (
	"os"
	"path/filepath"
	"sort"
	"strings"

	"aiclean/internal/model"
	"golang.org/x/sys/windows/registry"
)

// orphan.go — 已卸载软件残留：AppData 各层顶层目录 ↔ 注册表已安装软件清单
// 对不上号的目录报"疑似残留"。全部 review 级，逐项确认才删——目录名对不上
// 不代表没用（便携软件/手动建的目录），所以永进一键清理。

const orphanMinSize = 1 << 20     // ≥1MB 才值得报
const progOrphanMinSize = 10 << 20 // Program Files 残留阈值高一档：小残留不值得报

// 永不判残留的目录名（系统组件/驱动/运行库/平台目录）
var orphanWhitelist = map[string]bool{
	"microsoft": true, "windows": true, "packages": true,
	"temp": true, "temporary internet files": true,
	"connecteddevicesplatform": true, "credentials": true,
	"credential manager": true, "crypto": true, "dpi": true, "dbx": true,
	"grouppolicy": true, "grouppolicyhistory": true, "internet explorer": true,
	"media player": true, "network shortcuts": true, "placeholdertiles": true,
	"protector": true, "recent": true, "sendto": true, "start menu": true,
	"systemcertificates": true, "templates": true, "themes": true,
	"fonts": true, "nvidia": true, "amd": true, "intel": true,
	"realtek": true, "dotnet": true, "mozilla maintenance service": true,
	"windowsapps": true, "programs": true, "crashdumps": true,
	"d3dscache": true, "fontcache": true, "openvpn": true,
	"microsoft help": true, "windows defender": true, "shell extensions": true,
	"google": true, // Chrome 更新服务常不挂 Uninstall，误判面大
}

// OrphanScan 返回疑似"软件已卸载但数据目录还在"的项。
// exclude 为规则已覆盖路径（精确匹配，目录级跳过）。
func OrphanScan(exclude map[string]bool, roots []string) []model.ScanItem {
	if len(roots) == 0 {
		lad := os.Getenv("LOCALAPPDATA")
		roots = []string{
			os.Getenv("APPDATA"), lad,
			filepath.Join(lad, "..", "LocalLow"), os.Getenv("PROGRAMDATA"),
		}
	}
	inst := installedSet()
	var out []model.ScanItem
	for _, root := range roots {
		ents, err := os.ReadDir(root)
		if err != nil {
			continue
		}
		for _, en := range ents {
			if !en.IsDir() {
				continue
			}
			p := filepath.Join(root, en.Name())
			low := normPath(p)
			if exclude[low] || isReparsePath(p) || orphanWhitelist[strings.ToLower(en.Name())] {
				continue
			}
			if matchInstalled(normName(en.Name()), inst) {
				continue
			}
			size, files := dirStatCap(p, 3000)
			if size < orphanMinSize {
				continue
			}
			out = append(out, model.ScanItem{
				RuleID: "deep-orphan", App: "深度扫描", Dir: root, Path: p,
				Size: size, Files: files,
				Note: "疑似已卸载软件残留（已安装清单中无匹配应用）",
				Risk: "review", RiskTxt: "待确认", Action: "none",
				StatusTxt: "需确认", State: "active", Category: "deep",
				CanMigrate: true,
			})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Size > out[j].Size })
	return out
}

// installedSet 从三个 Uninstall 蜂巢收集已装软件标识：
// DisplayName / Publisher / InstallLocation 基名 / 子键名
func installedSet() map[string]bool {
	set := map[string]bool{}
	hives := []struct {
		root registry.Key
		path string
	}{
		{registry.CURRENT_USER, `SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall`},
		{registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall`},
		{registry.LOCAL_MACHINE, `SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall`},
	}
	for _, h := range hives {
		k, err := registry.OpenKey(h.root, h.path, registry.READ|registry.WOW64_64KEY)
		if err != nil {
			continue
		}
		subs, _ := k.ReadSubKeyNames(-1)
		k.Close()
		for _, sn := range subs {
			sk, err := registry.OpenKey(h.root, h.path+`\`+sn, registry.QUERY_VALUE|registry.WOW64_64KEY)
			if err != nil {
				continue
			}
			for _, vn := range []string{"DisplayName", "Publisher", "InstallLocation"} {
				if s, _, e := sk.GetStringValue(vn); e == nil && s != "" {
					if vn == "InstallLocation" {
						s = filepath.Base(strings.TrimRight(s, `\`))
					}
					set[normName(s)] = true
				}
			}
			sk.Close()
			// 子键名也常被用来命名（{GUID} 除外）
			if !strings.HasPrefix(sn, "{") {
				set[normName(sn)] = true
			}
		}
	}
	return set
}

// normName 归一化名称：小写、去空格与标点、去公司尾巴
func normName(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	for _, tail := range []string{
		" corporation", " technologies", " technology", " company",
		" limited", " inc.", " inc", " ltd.", " ltd", " llc", " co.",
		" corp.", " corp", " gmbh", "（中国）", "（中国）有限公司", "有限公司",
	} {
		s = strings.TrimSuffix(s, tail)
	}
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r >= 0x4e00 && r <= 0x9fff:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// matchInstalled 目录名归一化后与已安装集做包含/前缀匹配（双向，≥4 字符）
func matchInstalled(dir string, inst map[string]bool) bool {
	if dir == "" {
		return true // 无法归一化的名字不误报
	}
	if inst[dir] {
		return true
	}
	for name := range inst {
		if len(name) < 4 || len(dir) < 4 {
			continue
		}
		if strings.Contains(name, dir) || strings.Contains(dir, name) {
			return true
		}
	}
	return false
}

// progFilesPrefixes Program Files 顶层永不判残留的目录名前缀（系统组件/运行时/平台）
var progFilesPrefixes = []string{
	"common files", "dotnet", "internet explorer", "iis", "msbuild",
	"microsoft", "modifiablewindowsapps", "openssh", "powershell",
	"reference assemblies", "uninstall information", "windows", "xbox",
}

// hasSelfUninstaller 目录顶层自带卸载器（unins*/uninstall*.exe）→ 仍是正常安装形态，
// 不判残留（没注册表条目的便携/绿色软件也一样保下来）。
func hasSelfUninstaller(dir string) bool {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, en := range ents {
		if en.IsDir() {
			continue
		}
		n := strings.ToLower(en.Name())
		if (strings.HasPrefix(n, "unins") || strings.HasPrefix(n, "uninstall")) &&
			(strings.HasSuffix(n, ".exe") || strings.HasSuffix(n, ".bat")) {
			return true
		}
	}
	return false
}

// ProgFilesOrphans Program Files / Program Files (x86) 顶层疑似卸载残留。
// 判定比 AppData 残留更严三重门：未注册 + 无自带卸载器 + ≥10MB，且系统前缀目录
// 一律不碰。便携软件误报面仍在——提示语写明，全部 review 级逐项确认。
func ProgFilesOrphans(exclude map[string]bool) []model.ScanItem {
	pfs := []string{os.Getenv("PROGRAMFILES"), os.Getenv("PROGRAMFILES(X86)")}
	inst := installedSet()
	var out []model.ScanItem
	for _, root := range pfs {
		if root == "" {
			continue
		}
		ents, err := os.ReadDir(root)
		if err != nil {
			continue
		}
		for _, en := range ents {
			if !en.IsDir() {
				continue
			}
			p := filepath.Join(root, en.Name())
			low := strings.ToLower(en.Name())
			skip := exclude[normPath(p)] || isReparsePath(p) || orphanWhitelist[low] || hasSelfUninstaller(p)
			for _, pre := range progFilesPrefixes {
				if skip || strings.HasPrefix(low, pre) {
					skip = true
					break
				}
			}
			if skip || matchInstalled(normName(en.Name()), inst) {
				continue
			}
			size, files := dirStatCapN(p, 3000, progOrphanMinSize*8)
			if size < progOrphanMinSize {
				continue
			}
			out = append(out, model.ScanItem{
				RuleID: "deep-orphan", App: "深度扫描", Dir: root, Path: p,
				Size: size, Files: files,
				Note: "疑似已卸载残留（Program Files 顶层、未注册且无卸载器；也可能是便携软件，删前确认不再使用）",
				Risk: "review", RiskTxt: "待确认", Action: "none",
				StatusTxt: "需确认", State: "active", Category: "deep",
				CanMigrate: true,
			})
		}
	}
	return out
}

// dirStatCap 快速统计目录大小：达到 8×orphanMinSize 或 capFiles 早退——
// 残留检测只需要"够不够大"，尺寸报下限即可，巨型目录不全量遍历
func dirStatCap(root string, capFiles int) (size, files int64) {
	return dirStatCapN(root, capFiles, orphanMinSize*8)
}

func dirStatCapN(root string, capFiles int, maxSize int64) (size, files int64) {
	type e struct{ p string }
	stack := []e{{root}}
	for len(stack) > 0 && files < int64(capFiles) && size < maxSize {
		cur := stack[len(stack)-1].p
		stack = stack[:len(stack)-1]
		if isReparsePath(cur) {
			continue
		}
		ents, err := os.ReadDir(cur)
		if err != nil {
			continue
		}
		for _, en := range ents {
			if en.IsDir() {
				stack = append(stack, e{filepath.Join(cur, en.Name())})
				continue
			}
			if fi, err := en.Info(); err == nil {
				size += fi.Size()
			}
			files++
		}
	}
	return
}
