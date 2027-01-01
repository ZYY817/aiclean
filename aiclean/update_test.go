package main

import "testing"

func TestSemverLess(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
	}{
		{"1.5.3", "1.6.0", true},
		{"1.5.3", "1.5.4", true},
		{"1.5.3", "1.5.3", false},
		{"1.6.0", "1.5.3", false},
		{"v1.5.3", "v1.6.0", true},
		{"1.5.3", "2.0.0", true},
		{"0.9.9", "1.0.0", true},
		{"1.10.0", "1.9.0", false}, // 数字段比较，不是字符串比较
		{"1.5", "1.5.1", true},     // 缺段按 0
		{"dev", "1.0.0", true},     // 畸形输入不 panic
	}
	for _, c := range cases {
		if got := semverLess(c.a, c.b); got != c.want {
			t.Errorf("semverLess(%q,%q) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
}
