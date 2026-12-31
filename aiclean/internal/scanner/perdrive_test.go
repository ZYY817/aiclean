//go:build windows

package scanner

import (
	"strings"
	"testing"

	"aiclean/internal/model"
)

func TestExpandPerDrive(t *testing.T) {
	rules := []model.Rule{
		{ID: "recycle-bin", Path: `C:\$Recycle.Bin`, PerDrive: true},
		{ID: "normal", Path: `%LOCALAPPDATA%\foo`},
	}
	out := expandPerDrive(rules)
	var rec, norm int
	for _, r := range out {
		if strings.HasPrefix(r.ID, "recycle-bin-") {
			rec++
			if len(r.Path) < 3 || r.Path[1] != ':' {
				t.Errorf("bad perDrive path %q", r.Path)
			}
			if !strings.HasSuffix(r.Path, `$Recycle.Bin`) {
				t.Errorf("perDrive path lost tail: %q", r.Path)
			}
		}
		if r.ID == "normal" {
			norm++
		}
	}
	if rec < 1 {
		t.Error("perDrive rule should expand to at least one fixed drive")
	}
	if norm != 1 {
		t.Errorf("non-perDrive rule should pass through exactly once, got %d", norm)
	}
	// C 盘必须在内（本机一定有）
	found := false
	for _, r := range out {
		if r.ID == "recycle-bin-c" {
			found = true
		}
	}
	if !found {
		t.Error("C drive recycle bin expansion missing")
	}
}

func TestFixedDrivesIncludesC(t *testing.T) {
	drives := FixedDrives()
	found := false
	for _, d := range drives {
		if d == "C" {
			found = true
		}
	}
	if !found {
		t.Error("FixedDrives must include C")
	}
}
