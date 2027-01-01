package main

/* 自安装：把单文件 exe 安置到 %LOCALAPPDATA%\Programs\AIClean，登记开始菜单
   快捷方式和 Windows「应用和功能」卸载入口。全程 HKCU/用户目录，不需要管理员。
   自动更新替换的是安装后的本体，因此安装与更新天然兼容。 */

import (
	"syscall"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"

	"golang.org/x/sys/windows/registry"
)

const (
	installDirName = `Programs\AIClean`
	uninstallKey   = `Software\Microsoft\Windows\CurrentVersion\Uninstall\AIClean`
)

func installDir() (string, error) {
	lad, err := os.UserCacheDir() // %LOCALAPPDATA%
	if err != nil {
		return "", err
	}
	return filepath.Join(lad, installDirName), nil
}

// selfPath 解析自身 exe 真实路径
func selfPath() (string, error) {
	p, err := os.Executable()
	if err != nil {
		return "", err
	}
	if rp, err := filepath.EvalSymlinks(p); err == nil {
		p = rp
	}
	return p, nil
}

// installStatus: JS `await installStatus()` → {installed, path, runningHere}
func installStatus(_ ...any) (any, error) {
	dir, err := installDir()
	if err != nil {
		return nil, err
	}
	target := filepath.Join(dir, "aiclean.exe")
	_, statErr := os.Stat(target)
	self, _ := selfPath()
	return map[string]any{
		"ok":          true,
		"installed":   statErr == nil,
		"path":        target,
		"runningHere": samePath(self, target),
	}, nil
}

func samePath(a, b string) bool {
	// Windows 路径大小写不敏感；Clean 归一后折小写比较
	return equalFoldASCII(filepath.Clean(a), filepath.Clean(b))
}

func equalFoldASCII(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := 0; i < len(a); i++ {
		ca, cb := a[i], b[i]
		if ca >= 'A' && ca <= 'Z' {
			ca += 32
		}
		if cb >= 'A' && cb <= 'Z' {
			cb += 32
		}
		if ca != cb {
			return false
		}
	}
	return true
}

// copySelf 复制自身到目标（流式，带校验）
func copySelf(dst string) error {
	self, err := selfPath()
	if err != nil {
		return err
	}
	src, err := os.Open(self)
	if err != nil {
		return err
	}
	defer src.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	tmp := dst + ".tmp"
	out, err := os.Create(tmp)
	if err != nil {
		return err
	}
	n, err := io.Copy(out, src)
	out.Close()
	if err != nil {
		os.Remove(tmp)
		return err
	}
	st, _ := src.Stat()
	if st != nil && n != st.Size() {
		os.Remove(tmp)
		return fmt.Errorf("复制不完整（%d/%d）", n, st.Size())
	}
	return os.Rename(tmp, dst)
}

// mkShortcut 用 WScript.Shell 建开始菜单快捷方式（powershell 单条，路径单引号转义）
func mkShortcut(lnk, target string) error {
	esc := func(s string) string {
		out := []byte(s)
		var r []byte
		for _, c := range out {
			if c == '\'' {
				r = append(r, '\'')
			}
			r = append(r, c)
		}
		return string(r)
	}
	ps := fmt.Sprintf(`$w = New-Object -ComObject WScript.Shell; $s = $w.CreateShortcut('%s'); $s.TargetPath = '%s'; $s.WorkingDirectory = '%s'; $s.IconLocation = '%s,0'; $s.Save()`,
		esc(lnk), esc(target), esc(filepath.Dir(target)), esc(target))
	c := exec.Command("powershell", "-NoProfile", "-ExecutionPolicy", "Bypass", "-Command", ps)
	c.SysProcAttr = hideWindowAttr()
	return c.Run()
}

// installSelf: JS `await installSelf()` → 复制+快捷方式+卸载登记
func installSelf(_ ...any) (any, error) {
	dir, err := installDir()
	if err != nil {
		return map[string]any{"ok": false, "error": err.Error()}, nil
	}
	target := filepath.Join(dir, "aiclean.exe")
	self, _ := selfPath()
	if samePath(self, target) {
		return map[string]any{"ok": false, "error": "当前运行的就是安装位置中的本体，无需重复安装"}, nil
	}
	if err := copySelf(target); err != nil {
		return map[string]any{"ok": false, "error": "复制失败：" + err.Error()}, nil
	}
	// 开始菜单快捷方式
	lad, _ := os.UserConfigDir() // %APPDATA%
	lnkDir := filepath.Join(lad, `Microsoft\Windows\Start Menu\Programs`)
	os.MkdirAll(lnkDir, 0o755)
	lnk := filepath.Join(lnkDir, "AIClean.lnk")
	if err := mkShortcut(lnk, target); err != nil {
		s, _ := mustStore()
		if s != nil {
			s.LogApp("system", "AIClean", "安装-快捷方式失败", 0, false, err.Error())
		}
	}
	// 「应用和功能」卸载登记（HKCU，免管理员）
	k, _, err := registry.CreateKey(registry.CURRENT_USER, uninstallKey, registry.SET_VALUE)
	if err == nil {
		defer k.Close()
		k.SetStringValue("DisplayName", "AIClean")
		k.SetStringValue("DisplayVersion", Version)
		k.SetStringValue("Publisher", "智宇丶817")
		k.SetStringValue("InstallLocation", dir)
		k.SetStringValue("DisplayIcon", target)
		k.SetStringValue("UninstallString", `"`+target+`" --uninstall`)
		k.SetDWordValue("NoModify", 1)
		k.SetDWordValue("NoRepair", 1)
	}
	s, _ := mustStore()
	if s != nil {
		s.LogApp("system", "AIClean", "安装到系统", 0, true, target)
	}
	return map[string]any{"ok": true, "path": target}, nil
}

// removeInstallArtifacts 卸载时摘除自安装的所有痕迹。
// 运行中的 exe 文件删不掉——借 delayedRmDir 同款延迟 cmd 处理。
func removeInstallArtifacts() {
	registry.DeleteKey(registry.CURRENT_USER, uninstallKey)
	lad, err := os.UserConfigDir()
	if err == nil {
		os.Remove(filepath.Join(lad, `MicrosoftWindowsStart MenuProgramsAIClean.lnk`))
	}
	dir, err := installDir()
	if err != nil {
		return
	}
	target := filepath.Join(dir, "aiclean.exe")
	self, _ := selfPath()
	if samePath(self, target) {
		delayedRmFile(target) // 本进程退出后删自己
	} else {
		os.Remove(target)
	}
	// 目录空了就收掉（不强行 rd /s：里面可能有用户自己放的东西）
	os.Remove(dir)
	os.Remove(filepath.Dir(dir))
}

// delayedRmFile 进程退出后删单个文件（与 delayedRmDir 同一延迟机制）
func delayedRmFile(path string) {
	line := `cmd /C ping 127.0.0.1 -n 4 >nul & del /f /q "` + path + `"`
	c := exec.Command("cmd")
	c.SysProcAttr = &syscall.SysProcAttr{CmdLine: line, HideWindow: true}
	_ = c.Start()
}
