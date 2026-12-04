package main

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"desktop/core"
	"github.com/egoist/mygo/ui"
)

// previewFixture 准备 n 张壁纸（各有原图）并打开预览，停在第一张。
func previewFixture(t *testing.T, names ...string) (*fakeApp, *ui.Tester, []string, map[string]string) {
	f, tt := newFakeApp(t)
	dir := t.TempDir()
	var walls []string
	srcs := map[string]string{}
	for _, n := range names {
		w, s := filepath.Join(dir, "wall", n), filepath.Join(dir, "lib", n)
		for _, p := range []string{w, s} {
			os.MkdirAll(filepath.Dir(p), 0o755)
			os.WriteFile(p, []byte("x"), 0o644)
		}
		walls, srcs[n] = append(walls, w), s
	}
	f.walls = wallpapers{dir: core.ExpandUser(f.cfg.DestDir), all: slices.Clone(walls), sources: srcs}
	f.wallsLoadedGen = f.wallsGen
	f.preview, f.previewIdx = true, 0
	tt.Frame()
	return f, tt, walls, srcs
}

func TestUndoRemove(t *testing.T) {
	f, tt, walls, srcs := previewFixture(t, "u-a.jpg", "u-b.jpg", "u-c.jpg")
	tt.Key(0, ui.KeyRight)
	tt.Frame()
	tt.Key(0, ui.KeyA) // 移出 b
	tt.Frame()
	tt.Key(0, ui.KeyS) // 移出 c 并不再选
	tt.Frame()
	if len(f.walls.all) != 1 || !slices.Contains(f.cfg.Excluded, srcs["u-c.jpg"]) {
		t.Fatalf("J、K 后应只剩一张: %q", f.walls.all)
	}
	tt.Key(ui.Cmd, ui.KeyZ)
	tt.Frame()
	if _, err := os.Stat(walls[2]); err != nil || slices.Contains(f.cfg.Excluded, srcs["u-c.jpg"]) {
		t.Fatalf("⌘Z 应放回 c 并去掉不再选: excluded=%q err=%v", f.cfg.Excluded, err)
	}
	if !f.preview || f.walls.all[f.previewIdx] != walls[2] {
		t.Errorf("撤销后预览应停在放回的那张: %q idx=%d", f.walls.all, f.previewIdx)
	}
	tt.Key(ui.Cmd, ui.KeyZ)
	tt.Frame()
	if !slices.Equal(f.walls.all, walls) || f.walls.all[f.previewIdx] != walls[1] {
		t.Fatalf("再按 ⌘Z 应放回 b、顺序复原: %q idx=%d", f.walls.all, f.previewIdx)
	}
	tt.Key(ui.Cmd, ui.KeyZ) // 没有可撤销的了，不应出错
	tt.Frame()
	if len(f.walls.all) != 3 {
		t.Error("没有可撤销的移出时 ⌘Z 不应有动作")
	}

	// 关掉预览也能撤销（缩略图右键菜单移出的）
	f.removeWallpaper(walls[0], false)
	f.preview = false
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyZ)
	tt.Frame()
	if _, err := os.Stat(walls[0]); err != nil || len(f.walls.all) != 3 {
		t.Errorf("预览关着时 ⌘Z 也应撤销: %v", err)
	}

	// 开始换一批之后不能再撤销
	f.removeWallpaper(walls[0], false)
	f.clearUndo()
	if _, err := os.Stat(f.undoDir()); !os.IsNotExist(err) || len(f.undo) != 0 {
		t.Error("clearUndo 应清掉暂存")
	}
}

func TestPreviewJumpToNumber(t *testing.T) {
	names := make([]string, 12)
	for i := range names {
		names[i] = string(rune('a'+i)) + ".jpg"
	}
	f, tt, _, _ := previewFixture(t, names...)
	tt.Key(0, ui.Key1)
	tt.Key(0, ui.Key1)
	tt.Frame()
	if f.previewIdx != 0 || !tt.HasText("跳到第 11 张 ↩") {
		t.Fatalf("输入编号时应先显示、不跳: idx=%d %q", f.previewIdx, tt.Texts())
	}
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if f.previewIdx != 10 || f.jumpBuf != "" {
		t.Fatalf("回车应跳到第 11 张: idx=%d", f.previewIdx)
	}
	tt.Key(0, ui.Key9)
	tt.Key(0, ui.Key9)
	tt.Key(0, ui.KeyBackspace)
	tt.Frame()
	if f.jumpBuf != "9" || len(f.walls.all) != 12 {
		t.Fatalf("⌫ 应删掉一位而不是移出: buf=%q", f.jumpBuf)
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if f.jumpBuf != "" || !f.preview {
		t.Fatal("Esc 应只放弃输入的编号，不关预览")
	}
	tt.Key(0, ui.Key5)
	tt.Key(0, ui.Key0)
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if f.previewIdx != 10 {
		t.Errorf("超出范围的编号不应跳: idx=%d", f.previewIdx)
	}
	tt.Key(0, ui.Key0) // 开头的 0 不算
	tt.Key(0, ui.Key3)
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if f.previewIdx != 2 {
		t.Errorf("应跳到第 3 张: idx=%d", f.previewIdx)
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if f.preview {
		t.Error("没在输入编号时 Esc 应关闭预览")
	}
}

func TestPreviewWheelPages(t *testing.T) {
	f, tt, _, _ := previewFixture(t, "w-a.jpg", "w-b.jpg", "w-c.jpg")
	tt.SetSize(1000, 800)
	tt.Frame()
	x, y := float32(500), float32(400)
	tt.Wheel(x, y, 0, 40) // 滚轮往下一格：下一张
	tt.Frame()
	if f.previewIdx != 1 {
		t.Fatalf("滚轮往下应翻到下一张，现在是 %d", f.previewIdx)
	}
	tt.Wheel(x, y, 0, -40)
	tt.Frame()
	if f.previewIdx != 0 {
		t.Fatalf("滚轮往上应翻回上一张，现在是 %d", f.previewIdx)
	}
	for range 3 { // 触控板的小位移攒够一页才翻
		tt.Scroll(x, y, 0, 15)
	}
	tt.Frame()
	if f.previewIdx != 0 {
		t.Fatalf("触控板滑得不够远不应翻页，现在是 %d", f.previewIdx)
	}
	tt.Scroll(x, y, 0, 20)
	tt.Frame()
	if f.previewIdx != 1 {
		t.Fatalf("触控板攒够距离应翻一页，现在是 %d", f.previewIdx)
	}
}

func TestShuffleStable(t *testing.T) {
	a := []string{"/w/p-1.jpg", "/w/p-2.jpg", "/w/p-3.jpg", "/w/p-4.jpg", "/w/p-5.jpg"}
	b := slices.Clone(a)
	slices.Reverse(b)
	shuffleStable(a)
	shuffleStable(b)
	if !slices.Equal(a, b) {
		t.Fatalf("不管读目录的顺序，排出来应一样: %q vs %q", a, b)
	}
	c := slices.DeleteFunc(slices.Clone(a), func(s string) bool { return s == a[2] })
	shuffleStable(c)
	if !slices.Equal(c, slices.Delete(slices.Clone(a), 2, 3)) {
		t.Errorf("去掉一张后其余的先后不应变: %q", c)
	}
}

// 预览中输入跳转编号时按其他快捷键应清空编号，移出最后一张时不得误重开空预览。
func TestPreviewJumpClearedByShortcut(t *testing.T) {
	f, tt, _, _ := previewFixture(t, "w-only.jpg")
	tt.Frame()
	tt.Key(0, ui.Key1)
	tt.Frame()
	if f.jumpBuf != "1" {
		t.Fatalf("jumpBuf = %q, want 1", f.jumpBuf)
	}
	// 默认移出快捷键为 A
	tt.Key(0, ui.KeyA)
	tt.Frame()
	if f.jumpBuf != "" {
		t.Errorf("按其他快捷键后应清空 jumpBuf，实际 %q", f.jumpBuf)
	}
	if f.preview {
		t.Error("移出最后一张壁纸后应关闭预览，不得重新置为 true")
	}
}

// 预览弹层打开时，窗口顶部区域应留作窗口拖动区（点击不关闭预览、不丢焦点），点击下方遮罩才关闭预览。
func TestPreviewModalTopDragStrip(t *testing.T) {
	f, tt, _, _ := previewFixture(t, "d-a.jpg", "d-b.jpg")
	tt.SetTitleBar(ui.TitleBar{Height: 66})
	tt.Frame()

	dlg, ok := tt.AccessByRole(ui.RoleDialog, "壁纸预览")
	if !ok {
		t.Fatalf("应存在壁纸预览弹层")
	}
	if dlg.Bounds.Y < previewMargin-1 {
		t.Errorf("预览弹层顶边 Y=%.1f 压入顶部拖动区（previewMargin=%d）", dlg.Bounds.Y, previewMargin)
	}

	// 点击窗口顶部拖动区：不应关闭预览，且焦点保持在预览图片上，空格仍可翻页
	tt.ClickAt(400, 20)
	tt.Frame()
	if !f.preview {
		t.Fatalf("点击窗口顶部拖动区不应关闭预览")
	}
	if !tt.Focused("预览图片") {
		t.Errorf("点击顶部拖动区后应保留焦点在预览图片上")
	}
	tt.Key(0, ui.KeySpace)
	tt.Frame()
	if f.previewIdx != 1 {
		t.Errorf("点击拖动区后按空格应仍可翻页，实际 idx=%d", f.previewIdx)
	}

	// 点击弹层卡片内部空白区：不应关闭预览
	tt.ClickAt(dlg.Bounds.X+8, dlg.Bounds.Y+8)
	tt.Frame()
	if !f.preview {
		t.Fatalf("点击弹层卡片内部不应关闭预览")
	}

	// 点击顶部拖动区以下的暗色遮罩区域：应关闭预览
	tt.ClickAt(10, 300)
	tt.Frame()
	if f.preview {
		t.Fatalf("点击暗色遮罩区域应关闭预览")
	}
}


