package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"desktop/core"
)

// 日志达到 maxLogLines 并从头部裁掉时，即使新旧 a.log[0] 文本相同（空行/分隔线），
// logFilter 也必须增量解析新追加的行并准确维护问题计数，不能静默漏显。
func TestLogFilterAfterMaxLogLinesCollision(t *testing.T) {
	f, _ := newFakeApp(t)
	// 先塞满 maxLogLines：前 10 行全是相同的分隔线，后面混合 1 条错误和普通行
	f.appendLog(strings.Repeat("────\n", 10) + "❌ 初始错误")
	for len(f.log) < maxLogLines {
		f.appendLog("  ├─ folder: ⏭️ 已跳过（无变化）")
	}
	rows1, prob1 := f.logFilter()
	if prob1 != 1 || len(rows1) == 0 {
		t.Fatalf("初始解析异常: rows=%d prob=%d", len(rows1), prob1)
	}

	// 再追加 3 行（裁掉前 3 行，但 a.log[0] 仍然是相同的 "────"）
	f.appendLog("❌ 新出现的错误\n[set0] 🔥 已删除: a.jpg  (竖屏)\n正常一行")
	if f.log[0] != "────" {
		t.Fatalf("构造首行碰撞失败: got %q", f.log[0])
	}
	rows2, prob2 := f.logFilter()
	if prob2 != 3 {
		t.Fatalf("裁掉无问题首行并追加 2 条问题后 prob 应为 3，实际 %d", prob2)
	}
	lastIdx := rows2[len(rows2)-1]
	if f.log[lastIdx] != "正常一行" {
		t.Fatalf("最新追加的日志未进入显示列表: last=%q", f.log[lastIdx])
	}

	// 继续裁掉包含初始错误的前 20 行：初始错误应从问题数里扣掉
	for range 20 {
		f.appendLog("普通追加")
	}
	_, prob3 := f.logFilter()
	if prob3 != 2 {
		t.Fatalf("初始错误被裁掉后 prob 应降为 2，实际 %d", prob3)
	}
}

// autosave 写盘持续失败时，在退避窗口内不得反复递增 cfgRev 或触发 60Hz 刷盘。
func TestAutosaveFailureBackoffNoCfgRevStorm(t *testing.T) {
	f, _ := newFakeApp(t)
	blocker := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(blocker, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	f.cfgPath = filepath.Join(blocker, "config.json")
	f.num = 99
	rev0 := f.cfgRev

	f.autosave()
	if f.saveErr == "" {
		t.Fatalf("写入不可写路径应记录 saveErr")
	}
	if f.cfgRev != rev0+1 {
		t.Fatalf("首次变更应递增一次 cfgRev: got %d want %d", f.cfgRev, rev0+1)
	}

	// 同一份配置在退避期内再次调用 autosave：不得再递增 cfgRev
	f.autosave()
	f.autosave()
	if f.cfgRev != rev0+1 {
		t.Fatalf("退避期内不应继续递增 cfgRev: got %d want %d", f.cfgRev, rev0+1)
	}

	// 恢复可写路径且改一项设置后应立即恢复成功并清掉 saveErr
	f.cfgPath = filepath.Join(t.TempDir(), "config.json")
	f.num = 100
	f.autosave()
	if f.saveErr != "" {
		t.Fatalf("恢复可写路径后应保存成功，实际 err=%q", f.saveErr)
	}
}

// 从不删除原图的方案切到会删除原图的方案时，必须重置 skipConfirm；
// 方案切换了壁纸文件夹时，必须清空旧目录的撤销栈。
func TestApplyProfileResetsSkipConfirmAndClearsUndo(t *testing.T) {
	f, _ := newFakeApp(t)
	dirA := filepath.Join(t.TempDir(), "destA")
	dirB := filepath.Join(t.TempDir(), "destB")

	f.cfg.DestDir = dirA
	f.cfg.DeleteDuringFilter = false
	f.prevDelete = false
	f.skipConfirm = true
	if err := f.saveProfile("安全"); err != nil {
		t.Fatal(err)
	}

	f.cfg.DestDir = dirB
	f.cfg.DeleteDuringFilter = true
	if err := f.saveProfile("清理"); err != nil {
		t.Fatal(err)
	}

	// 先切回「安全」，再塞一条旧目录撤销记录和 skipConfirm=true
	if err := f.applyProfile("安全"); err != nil {
		t.Fatal(err)
	}
	f.skipConfirm = true
	f.undo = []removedWall{{wall: filepath.Join(dirA, "a.jpg"), dest: mountKey(dirA)}}

	// 切到「清理」（不同目录 + 开启删除）
	if err := f.applyProfile("清理"); err != nil {
		t.Fatal(err)
	}
	if f.skipConfirm {
		t.Errorf("切到会删除原图的方案时必须重置 skipConfirm")
	}
	if len(f.undo) != 0 {
		t.Errorf("切换壁纸文件夹后应清空撤销栈，实际剩 %d 条", len(f.undo))
	}
}

// 待删队列执行期间（pendingBusy），canRun / remoteBlocked / maybeAutoRun 必须避让，不能和 run.lock 撞锁。
func TestPendingBusyBlocksCanRunAndAutoRun(t *testing.T) {
	f, _ := newFakeApp(t)
	dir := t.TempDir()
	f.cfg.FilterAndSampleDirs = []string{dir}
	f.cfg.DestDir = t.TempDir()
	f.cfg.AutoRunHours = 1
	f.syncShadowFromConfig()
	f.setMountState(dir, mountOK)

	if !f.canRun() {
		t.Fatalf("前提应允许运行")
	}
	f.pendingBusy = true
	if f.canRun() {
		t.Errorf("pendingBusy 时 canRun 应为 false")
	}
	if msg := f.remoteBlocked(); msg == "" {
		t.Errorf("pendingBusy 时 remoteBlocked 应返回提示")
	}
	ran := false
	f.run = func(core.Config, core.Reporter) (core.Summary, error) {
		ran = true
		return core.Summary{}, nil
	}
	f.maybeAutoRun(f.started.Add(2 * time.Hour))
	if ran || f.running {
		t.Errorf("pendingBusy 时 maybeAutoRun 不应抢跑")
	}
}

func TestHasDirNormalizesPaths(t *testing.T) {
	f, _ := newFakeApp(t)
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("no home dir")
	}
	f.cfg.FilterAndSampleDirs = []string{"~/Pictures/TestLib/"}
	if !f.hasDir(filepath.Join(home, "Pictures", "TestLib")) {
		t.Errorf("展开 ~ 后应识别为同一个目录")
	}
	if f.hasDir(filepath.Join(home, "Pictures", "OtherLib")) {
		t.Errorf("不同目录不应误判重复")
	}
}
