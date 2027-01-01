package main

/* 自动更新：GitHub Release 检查 → 下载 → SHA256 校验 → 外部脚本替换重启。
   这是全盘唯一的联网路径，且只在用户主动检查或设置允许时使用。 */

import (
	"syscall"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const updateRepoAPI = "https://api.github.com/repos/ZYY817/aiclean/releases/latest"

type ghRelease struct {
	TagName string `json:"tag_name"`
	Body    string `json:"body"`
	Assets  []struct {
		Name               string `json:"name"`
		BrowserDownloadURL string `json:"browser_download_url"`
		Size               int64  `json:"size"`
	} `json:"assets"`
}

// semverLess: 1.5.3 < 1.6.0 数字段比较；前缀 v 与后缀噪声容忍
func semverLess(a, b string) bool {
	parse := func(s string) [3]int {
		s = strings.TrimPrefix(strings.TrimSpace(s), "v")
		var out [3]int
		for i, seg := range strings.Split(s, ".") {
			if i > 2 {
				break
			}
			seg = strings.TrimRight(seg, "-+abcdefghijklmnopqrstuvwxyz") // 1.6.0-beta → 数字部分截断
			n, _ := strconv.Atoi(strings.TrimRight(seg, "\r\n"))
			out[i] = n
		}
		return out
	}
	x, y := parse(a), parse(b)
	for i := 0; i < 3; i++ {
		if x[i] != y[i] {
			return x[i] < y[i]
		}
	}
	return false
}

func httpClient() *http.Client {
	return &http.Client{Timeout: 20 * time.Second}
}

func fetchLatestRelease() (*ghRelease, error) {
	req, err := http.NewRequest("GET", updateRepoAPI, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "AIClean/"+Version)
	resp, err := httpClient().Do(req)
	if err != nil {
		return nil, fmt.Errorf("网络请求失败：%v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("GitHub 返回 %d", resp.StatusCode)
	}
	var rel ghRelease
	if err := json.NewDecoder(resp.Body).Decode(&rel); err != nil {
		return nil, fmt.Errorf("发布信息解析失败")
	}
	return &rel, nil
}

// checkUpdate: JS `await checkUpdate()` → {hasUpdate, version, notes, size, error?}
func checkUpdate(_ ...any) (any, error) {
	rel, err := fetchLatestRelease()
	if err != nil {
		return map[string]any{"ok": false, "error": err.Error()}, nil
	}
	cur := strings.TrimPrefix(Version, "v")
	latest := strings.TrimPrefix(rel.TagName, "v")
	if !semverLess(cur, latest) {
		return map[string]any{"ok": true, "hasUpdate": false, "version": rel.TagName}, nil
	}
	var exeURL, sumURL string
	var size int64
	for _, a := range rel.Assets {
		switch a.Name {
		case "aiclean.exe":
			exeURL, size = a.BrowserDownloadURL, a.Size
		case "checksums.txt":
			sumURL = a.BrowserDownloadURL
		}
	}
	if exeURL == "" {
		return map[string]any{"ok": false, "error": "新版本缺少安装文件"}, nil
	}
	if sumURL == "" {
		return map[string]any{"ok": false, "error": "新版本缺少校验信息，已拒绝（安全考虑）"}, nil
	}
	return map[string]any{
		"ok": true, "hasUpdate": true, "version": rel.TagName,
		"notes": rel.Body, "size": size, "exeUrl": exeURL, "sumUrl": sumURL,
	}, nil
}

func downloadTo(url, dst string, prog func(done, total int64)) error {
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "AIClean/"+Version)
	resp, err := httpClient().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("下载失败：HTTP %d", resp.StatusCode)
	}
	f, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer f.Close()
	total := resp.ContentLength
	buf := make([]byte, 64*1024)
	var done int64
	last := time.Now()
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := f.Write(buf[:n]); werr != nil {
				return werr
			}
			done += int64(n)
			if prog != nil && time.Since(last) > 150*time.Millisecond {
				prog(done, total)
				last = time.Now()
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return rerr
		}
	}
	if prog != nil {
		prog(done, total)
	}
	return nil
}

func fetchChecksum(url, wantName string) (string, error) {
	tmp := filepath.Join(os.TempDir(), "aiclean_checksums.txt")
	if err := downloadTo(url, tmp, nil); err != nil {
		return "", fmt.Errorf("校验文件下载失败")
	}
	defer os.Remove(tmp)
	b, err := os.ReadFile(tmp)
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(string(b), "\n") {
		f := strings.Fields(line)
		if len(f) >= 2 && strings.TrimPrefix(f[1], "*") == wantName {
			return strings.ToLower(f[0]), nil
		}
	}
	return "", fmt.Errorf("校验文件中找不到 %s", wantName)
}

// applyUpdate: JS `await applyUpdate({exeUrl,sumUrl})` → 下载校验后脚本替换重启
func applyUpdate(a ...any) (any, error) {
	if len(a) < 1 {
		return nil, fmt.Errorf("missing args")
	}
	m, _ := a[0].(map[string]any)
	exeURL, _ := m["exeUrl"].(string)
	sumURL, _ := m["sumUrl"].(string)
	if exeURL == "" || sumURL == "" {
		return map[string]any{"ok": false, "error": "参数缺失"}, nil
	}
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	self, _ = filepath.EvalSymlinks(self)
	tmpDir := filepath.Join(os.TempDir(), "aiclean_update")
	os.MkdirAll(tmpDir, 0o755)
	newExe := filepath.Join(tmpDir, "aiclean-new.exe")
	sumExe := filepath.Join(tmpDir, "aiclean-new-verify.exe")

	prog := func(done, total int64) {
		b, _ := json.Marshal(map[string]any{"done": done, "total": total})
		evalJS(fmt.Sprintf("window.__aicProg && window.__aicProg('update',%s)", string(b)))
	}
	if err := downloadTo(exeURL, newExe, prog); err != nil {
		os.Remove(newExe)
		return map[string]any{"ok": false, "error": "下载失败：" + err.Error()}, nil
	}

	wantSum, err := fetchChecksum(sumURL, "aiclean.exe")
	if err != nil {
		os.Remove(newExe)
		return map[string]any{"ok": false, "error": err.Error()}, nil
	}
	// 独立哈希流再读一遍（避免下载器实现错误的盲区）
	h := sha256.New()
	if err := func() error {
		src, err := os.Open(newExe)
		if err != nil {
			return err
		}
		defer src.Close()
		dst, err := os.Create(sumExe)
		if err != nil {
			return err
		}
		defer dst.Close()
		_, err = io.Copy(io.MultiWriter(dst, h), src)
		return err
	}(); err != nil {
		os.Remove(newExe)
		os.Remove(sumExe)
		return map[string]any{"ok": false, "error": "校验读取失败"}, nil
	}
	os.Remove(sumExe)
	gotSum := hex.EncodeToString(h.Sum(nil))
	if gotSum != wantSum {
		os.Remove(newExe)
		s, _ := mustStore()
		if s != nil {
			s.LogApp("system", "AIClean", "更新校验失败", 0, false, "want "+wantSum+" got "+gotSum)
		}
		return map[string]any{"ok": false, "error": "SHA256 校验不一致，已拒绝安装（文件可能被篡改或下载损坏）"}, nil
	}

	// 外部 PS1 更新器：等本进程退出 → 覆盖 exe → 重启 → 自清理
	escPS := func(s string) string { return strings.ReplaceAll(s, "'", "''") }
	ps := fmt.Sprintf(`$pid0 = %d
$src = '%s'
$dst = '%s'
for ($i = 0; $i -lt 40; $i++) {
  if (-not (Get-Process -Id $pid0 -ErrorAction SilentlyContinue)) { break }
  Start-Sleep -Milliseconds 500
}
if (Get-Process -Id $pid0 -ErrorAction SilentlyContinue) { exit 1 }
try {
  Copy-Item -LiteralPath $src -Destination $dst -Force -ErrorAction Stop
} catch {
  Start-Sleep -Seconds 2
  Copy-Item -LiteralPath $src -Destination $dst -Force
}
Start-Process -FilePath $dst
Remove-Item -LiteralPath $src -Force -ErrorAction SilentlyContinue
Remove-Item -LiteralPath $PSCommandPath -Force -ErrorAction SilentlyContinue
`, os.Getpid(), escPS(newExe), escPS(self))
	psPath := filepath.Join(tmpDir, "aiclean-updater.ps1")
	// UTF-8 BOM：PowerShell 5.1 靠 BOM 识别中文路径
	buf := append([]byte{0xEF, 0xBB, 0xBF}, []byte(ps)...)
	if err := os.WriteFile(psPath, buf, 0o644); err != nil {
		return map[string]any{"ok": false, "error": "更新器写入失败"}, nil
	}
	cmd := exec.Command("powershell", "-NoProfile", "-ExecutionPolicy", "Bypass", "-WindowStyle", "Hidden", "-File", psPath)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if err := cmd.Start(); err != nil {
		return map[string]any{"ok": false, "error": "更新器启动失败：" + err.Error()}, nil
	}
	s, _ := mustStore()
	if s != nil {
		s.LogApp("system", "AIClean", "开始更新", 0, true, "→ 替换后自动重启")
	}
	// 前端收到 ok 后提示并自行退出（quitApp）；不在这里直接退，给 IPC 回程时间
	return map[string]any{"ok": true}, nil
}
