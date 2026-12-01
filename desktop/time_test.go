package main

import (
	"os"
	"testing"
	"time"

	"desktop/core"
)

func TestNextAutoRunUsesLastRunAcrossRestart(t *testing.T) {
	f, _ := newFakeApp(t)
	f.autoIdx = 1 // 6 小时
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.Local)
	f.started = now
	// 场景 1：重启前 2 小时刚运行过，应从上次运行起算 6 小时（16:00），而非从重启起算（18:00）
	lastAt := now.Add(-2 * time.Hour)
	f.last = &runResult{at: lastAt}
	want := lastAt.Add(6 * time.Hour)
	if got := f.nextAutoRun(); !got.Equal(want) {
		t.Fatalf("重启后 nextAutoRun = %v，期望按上次运行起算 %v", got, want)
	}

	// 场景 2：重启时距离上次运行已超过 6 小时，应立即到期并格式化为「即将运行」
	overdueAt := now.Add(-10 * time.Hour)
	f.last = &runResult{at: overdueAt}
	next := f.nextAutoRun()
	if !next.Equal(overdueAt.Add(6 * time.Hour)) {
		t.Fatalf("超期 nextAutoRun = %v，期望 %v", next, overdueAt.Add(6*time.Hour))
	}
	if got := formatNextAuto(next, now); got != "即将运行" {
		t.Fatalf("超期格式化 = %q，期望「即将运行」", got)
	}

	// 场景 3：last.at 为零值时回退到 started
	f.last = &runResult{}
	if got := f.nextAutoRun(); !got.Equal(now.Add(6 * time.Hour)) {
		t.Fatalf("零值 last.at 应回退到 started，实际 %v", got)
	}
}

func TestDateFormattingCrossYearAndZeroUnixGuard(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.Local)
	sameYear := time.Date(2026, 5, 3, 9, 8, 0, 0, time.Local)
	lastYear := time.Date(2025, 12, 1, 9, 8, 0, 0, time.Local)

	if got := formatDayHeading(sameYear, now); got != "5月3日" {
		t.Errorf("当年分组标题 = %q", got)
	}
	if got := formatDayHeading(lastYear, now); got != "2025年12月1日" {
		t.Errorf("跨年分组标题 = %q", got)
	}
	if got := formatShortTime(sameYear, now); got != "5月3日 09:08" {
		t.Errorf("当年短时间 = %q", got)
	}
	if got := formatShortTime(lastYear, now); got != "2025年12月1日 09:08" {
		t.Errorf("跨年短时间 = %q", got)
	}

	if unixSec(time.Time{}) != 0 {
		t.Fatalf("零值时间应返回 0，实际 %d", unixSec(time.Time{}))
	}
	if unixSec(sameYear) != sameYear.Unix() {
		t.Fatalf("有效时间应返回 Unix 秒")
	}

	// remoteSnapshot 中零值 last.at 与 pending.AddedAt 不得输出负数时间戳
	f, _ := newFakeApp(t)
	f.last = &runResult{}
	f.pending = []core.PendingDelete{{Path: "/Volumes/NAS/a.jpg"}}
	snap := f.remoteSnapshot()
	if snap.Last == nil || snap.Last.At != 0 {
		t.Errorf("零值 last.at 应序列化为 0，实际 %+v", snap.Last)
	}
	if len(snap.PendingList) != 1 || snap.PendingList[0].At != 0 {
		t.Errorf("零值 pending AddedAt 应序列化为 0，实际 %+v", snap.PendingList)
	}
}

func TestDeletedPageShowsYearForPreviousYearGroup(t *testing.T) {
	f, tt := newFakeApp(t)
	lastYear := time.Now().AddDate(-1, 0, 0)
	line := lastYear.Format(time.RFC3339) + "\t(阈值 3840x2160)\t/Volumes/Media0/Lib/old.jpg\t竖屏\n"
	if err := os.WriteFile(f.paths.DeleteLog, []byte(line), 0o644); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	click(t, tt, "删除记录")
	tt.Frame()
	want := lastYear.Format("2006年1月2日")
	if !tt.HasText(want) {
		t.Fatalf("跨年删除记录分组标题应包含年份 %q，实际文本: %q", want, tt.Texts())
	}
}
