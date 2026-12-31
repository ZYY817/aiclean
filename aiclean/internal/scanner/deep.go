//go:build windows

package scanner

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"time"

	"aiclean/internal/junction"
	"aiclean/internal/model"
)

// deep.go — 全盘深度扫描：规则之外的"系统噪声"。
// 全部产出启发式项（Heuristic=true）：界面可勾选清理，自动清理永不触碰。

const (
	deepMaxEmpty = 300 // 各类条数上限：防噪声刷屏
	deepMaxJunk  = 500
	deepMaxLnk   = 100
	deepMaxInst  = 100 // 过期安装包
	deepMaxArc   = 200 // 冗余压缩包
	deepMaxFrag  = 60  // 碎片缓存目录
	deepMaxAged  = 150 // 陈旧工作区
	deepMaxDmp   = 60  // 崩溃转储目录
	deepMaxBak   = 100 // 游戏轮换备份日志（按目录聚合）

	installerMinSize = int64(5) << 20   // ≥5MB 才算安装包
	installerMinAge  = 30 * 24 * time.Hour // ≥30 天未动
)

// 以下为 var 而非 const：单测需要临时下调阈值
var (
	arcMinSize   = int64(20) << 20 // 单压缩文件 ≥20MB 才进冗余候选
	fragMinFiles = 300             // 碎片目录最少文件数
	fragShare    = 0.9             // 碎片后缀占比
	fragAvgMax   = int64(10) << 20 // 碎片均值上限
	agedMinBytes = int64(50) << 20 // 陈旧工作区体积下限
	agedMinDays  = 30              // 陈旧判定天数
)

// fragExts 流媒体/分片缓存的碎片后缀：同目录海量同后缀小文件 ≈ 缓存残留
var fragExts = map[string]bool{
	".hls": true, ".ts": true, ".m4s": true, ".seg": true,
	".frag": true, ".cnk": true, ".chunk": true, ".dash": true,
}

// arcExts 压缩包后缀：同名解压目录已存在时压缩包本体即冗余
var arcExts = map[string]bool{
	".rar": true, ".zip": true, ".7z": true, ".cab": true,
	".iso": true, ".tar": true,
}

var partRe = regexp.MustCompile(`(?i)\.part\d+$`)

// tempish 父目录名判定：工作区/草稿类目录名下、整体超龄未动的子目录疑似测试残留
func tempish(base string) bool {
	if strings.Contains(base, "temp") || strings.Contains(base, "tmp") {
		return true
	}
	switch base {
	case "scratch", "harness", "workdir", "workdirs", "testwork", "ciwork":
		return true
	}
	return false
}

// junkPat 垃圾文件特征：pat 为小写 glob；days 为最小文件龄（0=不限）；
// appdataOnly 限定只在 AppData/ProgramData 下判定（避免误伤用户文档里的同名正常文件）
var deepJunk = []struct {
	pat         string
	days        int
	appdataOnly bool
}{
	{`~$*`, 0, false},          // Office 锁文件残留
	{`*.~*`, 0, false},         // 编辑器备份尾巴（file.txt.~1~）
	{`thumbs.db`, 0, false},    // 缩略图缓存
	{`ehthumbs.db`, 0, false},  // 旧版缩略图
	{`.ds_store`, 0, false},    // macOS 交叉污染
	{`*.crdownload`, 0, false}, // Chrome 未完成下载
	{`*.partial`, 0, false},    // Edge/IE 未完成下载
	{`*.part`, 0, false},       // Firefox 未完成下载
	{`*.download`, 0, false},   // Safari 未完成下载
	{`etilqs_*`, 0, false},     // sqlite 临时残留
	{`*.tmp`, 30, true},        // 超龄临时文件
	{`*.temp`, 30, true},
	{`*.log`, 90, true},        // 超龄日志（AppData 内）
	{`*.dmp`, 0, true},         // 散落的崩溃转储
	{`*.bak`, 90, true},        // 超龄备份
	{`*.old`, 90, true},
}

// adScope appdataOnly 模式的判定域：真实 AppData 三层 + ProgramData 的规范化前缀
func adScope() []string {
	lad := os.Getenv("LOCALAPPDATA")
	return []string{
		normPath(lad), normPath(os.Getenv("APPDATA")),
		normPath(filepath.Join(lad, "..", "LocalLow")), normPath(os.Getenv("PROGRAMDATA")),
	}
}

// installerName 判定安装包文件名：msi/msix 按格式；exe 要求名字特征
var instExeHints = []string{"setup", "install", "installer", "unins", "_x64", "-x64", "_x86", "-x86",
	"amd64", "win64", "win32", "windows", "offline", "在线", "离线", "完整版", "安装"}

func installerName(name string) bool {
	if strings.HasSuffix(name, ".msi") || strings.HasSuffix(name, ".msix") {
		return true
	}
	if !strings.HasSuffix(name, ".exe") {
		return false
	}
	for _, h := range instExeHints {
		if strings.Contains(name, h) {
			return true
		}
	}
	return false
}

func inScope(low string, roots []string) bool {
	for _, r := range roots {
		if r != "" && (low == r || strings.HasPrefix(low, r+`\`)) {
			return true
		}
	}
	return false
}

// normPath 与 main.go 同款：小写 + Clean，供 exclude 路径键一致比较
func normPath(p string) string { return strings.ToLower(filepath.Clean(p)) }

// DeepScan 遍历用户域目录（默认 USERPROFILE + ProgramData），
// exclude 为规则已覆盖的路径（连同子树跳过，防止与规则项重复计数）。
func DeepScan(exclude map[string]bool, roots []string) []model.ScanItem {
	if len(roots) == 0 {
		home := os.Getenv("USERPROFILE")
		roots = []string{home, os.Getenv("PROGRAMDATA")}
	}
	now := time.Now()
	scope := adScope()
	// 自管巨树跳过：UWP Packages（几十万文件、系统自管、深扫无意义）
	skip := map[string]bool{
		normPath(filepath.Join(os.Getenv("LOCALAPPDATA"), "Packages")): true,
	}
	const maxVisit = 400_000 // 遍历封顶：病理环境也不让深扫失控
	var visited int64
	var out []model.ScanItem

	// 目录文件计数：文件命中即给全部祖先 +1，结束后 0 计数的目录即"空"
	counts := map[string]int{}
	var dirs []string
	markNonEmpty := func(p string) { counts[normPath(p)]++ }

	// 新探测器的状态（同一趟遍历顺带收集，不增加 IO）：
	// nbytes 各祖先目录的累计体积；fresh "tempish 父目录直属子目录"的最新文件时间
	// （陈旧工作区判定）；direct/frag 各目录直属文件数·体积·碎片后缀分布（碎片缓存判定）
	nbytes := map[string]int64{}
	fresh := map[string]time.Time{}
	type dstat struct {
		n     int
		bytes int64
	}
	direct := map[string]dstat{}
	frag := map[string]map[string]int{}
	type lstat struct {
		n     int
		bytes int64
		last  time.Time
	}
	dmpstat := map[string]lstat{} // 各目录直属 .dmp/.mdmp 统计
	type arcCand struct {
		p, dir, stem, alt string
		fi                fs.FileInfo
	}
	var arcCands []arcCand

	for _, root := range roots {
		root = filepath.Clean(root)
		if root == "" {
			continue
		}
		filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if Cancelled() || visited > maxVisit {
				return fs.SkipAll
			}
			if err != nil {
				markNonEmpty(p) // 进不去的目录按"有内容"处理，不误报为空
				return nil
			}
			low := normPath(p)
			if d.IsDir() {
				if exclude[low] || skip[low] || isReparsePath(p) {
					markNonEmpty(p)
					return fs.SkipDir
				}
				counts[low] += 0
				dirs = append(dirs, p)
				return nil
			}
			visited++
			fi, e := d.Info()
			regular := e == nil && fi.Mode().IsRegular()
			useStat := regular && !isCloudPlaceholder(fi)
			var sz int64
			var mt time.Time
			if regular {
				sz, mt = fi.Size(), fi.ModTime()
			}
			// 文件：给所有祖先目录记数；顺带聚合体积与"tempish 子目录"新鲜度
			for pp := filepath.Dir(p); ; pp = filepath.Dir(pp) {
				counts[normPath(pp)]++
				if useStat {
					nbytes[pp] += sz
					if tempish(strings.ToLower(filepath.Base(filepath.Dir(pp)))) && mt.After(fresh[pp]) {
						fresh[pp] = mt
					}
				}
				if pp == root || filepath.Dir(pp) == pp {
					break
				}
			}
			if !useStat {
				return nil
			}
			name := strings.ToLower(d.Name())
			// 直属父目录统计（碎片缓存判定）+ 压缩包冗余候选收集
			dp := filepath.Dir(p)
			dc := direct[dp]
			dc.n++
			dc.bytes += sz
			direct[dp] = dc
			ext := filepath.Ext(name)
			if fragExts[ext] {
				m := frag[dp]
				if m == nil {
					m = map[string]int{}
					frag[dp] = m
				}
				m[ext[1:]]++
			}
			// 崩溃转储统计：.dmp/.mdmp 按目录聚合（真机样本：Razer 1.2GB、hga_backup 12GB）
			if ext == ".dmp" || ext == ".mdmp" {
				ls := dmpstat[dp]
				ls.n++
				ls.bytes += sz
				if mt.After(ls.last) {
					ls.last = mt
				}
				dmpstat[dp] = ls
			}
			// 游戏轮换备份日志：<Game>\Saved\Logs\*backup*.log（UE/Unity 通用结构。
			// 真机样本：PioneerGame-backup 单文件 2.4GB）。按单文件产出——
			// 绝不能按目录聚合（目录里还有当前活跃日志，整删会误伤）。
			if ext == ".log" && strings.Contains(name, "backup") &&
				strings.EqualFold(filepath.Base(dp), "logs") &&
				strings.EqualFold(filepath.Base(filepath.Dir(dp)), "saved") &&
				len(out) < deepMaxJunk+deepMaxLnk+deepMaxInst+deepMaxBak {
				out = append(out, deepItem(p, fi, "游戏轮换备份日志（当前日志不带 backup，不受影响）", "deep-backuplog"))
			}
			if sz >= arcMinSize && arcExts[ext] {
				base := strings.TrimSuffix(name, ext)
				arcCands = append(arcCands, arcCand{p: p, dir: dp, stem: partRe.ReplaceAllString(base, ""), alt: base, fi: fi})
			}
			// 失效快捷方式（任何位置：桌面/开始菜单/散落各处）
			if strings.HasSuffix(name, ".lnk") && len(out) < deepMaxLnk {
				if tgt, broken := lnkTarget(p); broken {
					out = append(out, deepItem(p, fi, "失效快捷方式 → "+tgt, "deep-lnk"))
				}
			}
			// 过期安装包：≥5MB、≥30 天未动的安装包。
			// AppData/ProgramData 内不判（更新器缓存归规则管）；
			// .msi/.msix 按格式判定，.exe 要求名字带安装包特征防误报程序本体。
			if len(out) < deepMaxJunk+deepMaxLnk+deepMaxInst && !inScope(low, scope) &&
				fi.Size() >= installerMinSize && now.Sub(fi.ModTime()) >= installerMinAge && installerName(name) {
				out = append(out, deepItem(p, fi, "安装包（30 天以上未动，装完一般就用不到了）", "deep-installer"))
				return nil
			}
			// 垃圾文件特征
			if len(out) < deepMaxJunk+deepMaxLnk {
				for _, j := range deepJunk {
					if j.appdataOnly && !inScope(low, scope) {
						continue
					}
					if ok, _ := filepath.Match(j.pat, name); !ok {
						continue
					}
					if j.days > 0 && now.Sub(fi.ModTime()) < time.Duration(j.days)*24*time.Hour {
						continue
					}
					out = append(out, deepItem(p, fi, "无用文件（"+j.pat+"）", "deep-junk"))
					break
				}
			}
			return nil
		})
	}

	// 空文件夹：0 文件计数；只报最外层（父空则子不重复报）
	sort.Slice(dirs, func(i, j int) bool { return len(dirs[i]) < len(dirs[j]) })
	reported := map[string]bool{}
	n := 0
	for _, d := range dirs {
		if n >= deepMaxEmpty {
			break
		}
		low := normPath(d)
		if counts[low] > 0 {
			continue
		}
		under := false
		for pp := filepath.Dir(low); ; pp = filepath.Dir(pp) {
			if reported[pp] {
				under = true
				break
			}
			if filepath.Dir(pp) == pp {
				break
			}
		}
		if under {
			continue
		}
		reported[low] = true
		n++
		out = append(out, model.ScanItem{
			RuleID: "deep-empty", App: "深度扫描", Dir: shortDir(d), Path: d,
			Note: "空文件夹（内部无任何文件）", Risk: "cache", RiskTxt: "低风险",
			Action: "clean", StatusTxt: "可清理", State: "active",
			Category: "deep", Heuristic: true,
		})
	}

	// 冗余压缩包：同名解压目录已存在（且非空）→ 压缩包本体冗余。
	// 真机样本：F:\yzrl\yzr\PBZ.part*.rar 134GB，旁边 PBZ\ 143GB 即解压件。
	n = 0
	for _, c := range arcCands {
		if n >= deepMaxArc {
			break
		}
		for _, stem := range []string{c.stem, c.alt} {
			if stem == "" {
				continue
			}
			xd := filepath.Join(c.dir, stem)
			if di, e := os.Stat(xd); e != nil || !di.IsDir() {
				continue
			}
			if ents, e := os.ReadDir(xd); e != nil || len(ents) == 0 {
				continue
			}
			out = append(out, deepItem(c.p, c.fi, "压缩包冗余（同名目录已存在，疑似已解压）", "deep-arcredun"))
			n++
			break
		}
	}

	// 碎片缓存目录：海量同后缀小碎片的目录 = 流媒体/分片缓存残留。
	// 真机样本：F:\87af2255…\ 几千个 .hls 碎片共 3.2GB。
	n = 0
	for dp, dc := range direct {
		if n >= deepMaxFrag {
			break
		}
		if dc.n < fragMinFiles || dc.n == 0 || dc.bytes/int64(dc.n) >= fragAvgMax {
			continue
		}
		top, topN := "", 0
		for e, c := range frag[dp] {
			if c > topN {
				top, topN = e, c
			}
		}
		if topN == 0 || float64(topN)/float64(dc.n) < fragShare {
			continue
		}
		out = append(out, deepDirItem(dp, dc.bytes, dc.n,
			fmt.Sprintf("流式缓存碎片目录（%d 个 .%s 碎片）", topN, top), "deep-fragcache"))
		n++
	}

	// 陈旧工作区：temp/tmp/scratch 类父目录名下、整目录超龄未动的子目录。
	// 真机样本：F:\temp\ 下 336 个 7 天未动的测试目录。AppData 内归规则管，不判。
	n = 0
	cut := now.AddDate(0, 0, -agedMinDays)
	for w, mt := range fresh {
		if n >= deepMaxAged {
			break
		}
		if mt.After(cut) || nbytes[w] < agedMinBytes || counts[normPath(w)] == 0 || inScope(normPath(w), scope) {
			continue
		}
		out = append(out, deepDirItem(w, nbytes[w], counts[normPath(w)],
			fmt.Sprintf("陈旧工作区（%d 天未动，疑似测试残留）", int(now.Sub(mt).Hours()/24)), "deep-ageddir"))
		n++
	}

	// 崩溃转储目录：直属 .dmp/.mdmp 体积占比高且总量大 = 转储堆积。
	// 待确认级：开发机可能正在调试（真机 hga_backup 12GB 就是活跃调试产物），不自动勾。
	n = 0
	for dp, ls := range dmpstat {
		if n >= deepMaxDmp {
			break
		}
		dc := direct[dp]
		if ls.bytes < 200<<20 || dc.bytes == 0 || float64(ls.bytes)/float64(dc.bytes) < 0.5 {
			continue
		}
		if inScope(normPath(dp), scope) {
			continue // AppData 内散落的 .dmp 归 deep-junk 单文件规则管
		}
		out = append(out, model.ScanItem{
			RuleID: "deep-crashdump", App: "深度扫描", Dir: shortDir(dp), Path: dp,
			Size: ls.bytes, Files: int64(ls.n), LastMod: ls.last.Format("2006-01-02"),
			Note:       fmt.Sprintf("崩溃转储目录（%d 个转储文件）——调试用不上就可删", ls.n),
			Risk:       "review", RiskTxt: "待确认",
			Action:     "none", StatusTxt: "需确认", State: "active",
			Category:   "deep", Heuristic: true,
		})
		n++
	}

	return out
}

// deepDirItem 目录级深扫项（碎片缓存/陈旧工作区）：Path 为整目录
func deepDirItem(d string, size int64, files int, note, id string) model.ScanItem {
	return model.ScanItem{
		RuleID: id, App: "深度扫描", Dir: shortDir(d), Path: d,
		Size: size, Files: int64(files),
		Note: note, Risk: "cache", RiskTxt: "低风险",
		Action: "clean", StatusTxt: "可清理", State: "active",
		Category: "deep", Heuristic: true,
	}
}

func deepItem(p string, fi fs.FileInfo, note, id string) model.ScanItem {
	return model.ScanItem{
		RuleID: id, App: "深度扫描", Dir: shortDir(p), Path: p,
		Size: fi.Size(), Files: 1, LastMod: fi.ModTime().Format("2006-01-02"),
		Note: note, Risk: "cache", RiskTxt: "低风险",
		Action: "clean", StatusTxt: "可清理", State: "active",
		Category: "deep", Heuristic: true,
	}
}

func isReparsePath(p string) bool {
	fi, err := os.Lstat(p)
	if err != nil {
		return false
	}
	if sys, ok := fi.Sys().(*syscall.Win32FileAttributeData); ok && sys.FileAttributes&0x400 != 0 {
		return true
	}
	return junction.IsJunction(p)
}

// isCloudPlaceholder OneDrive/云盘占位文件：只下载元数据，扫尺寸不应触发云端拉取
func isCloudPlaceholder(fi fs.FileInfo) bool {
	sys, ok := fi.Sys().(*syscall.Win32FileAttributeData)
	if !ok {
		return false
	}
	const recallOnDataAccess = 0x400000 // FILE_ATTRIBUTE_RECALL_ON_DATA_ACCESS
	const recallOnOpen = 0x40000        // FILE_ATTRIBUTE_RECALL_ON_OPEN
	return sys.FileAttributes&(recallOnDataAccess|recallOnOpen) != 0
}
