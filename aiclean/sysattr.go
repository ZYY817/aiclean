package main

import "syscall"

// hideWindowAttr 子进程不弹黑窗
func hideWindowAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{HideWindow: true}
}
