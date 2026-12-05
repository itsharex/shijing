package main

import (
	"errors"
	"fmt"
	"image"
	"image/color"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"desktop/core"

	"github.com/egoist/mygo/ui"
)

// fakeApp 用同步队列代替 Window.Update，用固定返回值代替系统对话框。
type fakeApp struct {
	*app
	mu      sync.Mutex
	queue   []func()
	dirs    []string // pickDir 依次返回的目录
	opened  []string
	runCfgs []core.Config
	runErr  error
	release chan struct{} // 非 nil 时，假的流程会等它关闭才返回
}

func newFakeApp(t *testing.T) (*fakeApp, *ui.Tester) {
	dir := t.TempDir()
	f := &fakeApp{app: newApp(filepath.Join(dir, "config.json"), core.PathsIn(dir))}
	f.update = func(fn func()) {
		f.mu.Lock()
		f.queue = append(f.queue, fn)
		f.mu.Unlock()
	}
	f.pickDir = func(string) string {
		f.mu.Lock()
		defer f.mu.Unlock()
		if len(f.dirs) == 0 {
			return ""
		}
		d := f.dirs[0]
		f.dirs = f.dirs[1:]
		return d
	}
	f.pickFile = func(string) string { return "" }
	f.showErr = func(title, msg string) { t.Errorf("意外的错误弹窗 %s: %s", title, msg) }
	f.openPath = func(p string) { f.opened = append(f.opened, p) }
	f.revealPath = func(p string) { f.opened = append(f.opened, "reveal:"+p) }
	f.statDir = func(p string) bool { return !strings.Contains(p, "Offline") }
	f.scanWallpapers = nil // 不读真实的壁纸文件夹
	f.run = func(cfg core.Config, rep core.Reporter) (core.Summary, error) {
		f.runCfgs = append(f.runCfgs, cfg)
		rep.Log("fake pipeline ran")
		rep.Progress(core.StageCopy, 1, 2)
		sum := core.Summary{Elapsed: 1500 * time.Millisecond}
		sum.Copy = core.CopyResult{Selected: 2, Copied: 2, Dest: "/tmp/wall"}
		for f.release != nil { // 等测试放行，或者被「停止」
			select {
			case <-f.release:
				return sum, f.runErr
			case <-time.After(5 * time.Millisecond):
				if rep.Stop() {
					sum.Copy.Copied = 1
					return sum, core.ErrCanceled
				}
			}
		}
		return sum, f.runErr
	}
	return f, ui.NewTesterWith(f.view, 1040, 1100, ui.TesterOptions{})
}

// settle 把后台排队的更新在"主线程"（测试 goroutine）上执行，再渲染一帧，直到 want 成立。
func (f *fakeApp) settle(t *testing.T, tt *ui.Tester, want func() bool) {
	t.Helper()
	for range 300 {
		f.mu.Lock()
		q := f.queue
		f.queue = nil
		f.mu.Unlock()
		for _, fn := range q {
			fn()
		}
		tt.Frame()
		if want() {
			return
		}
		time.Sleep(10 * time.Millisecond) // 让后台 goroutine 和日志刷新定时器执行
	}
	t.Fatal("等待超时")
}

func click(t *testing.T, tt *ui.Tester, label string) {
	t.Helper()
	if err := tt.Click(label); err != nil {
		t.Fatal(err)
	}
}

// control 按名字找输入控件（文本框；数字框在无障碍树里是 Group），跳过同名的标签文字。
func control(tt *ui.Tester, name string) (ui.AccessInfo, bool) {
	for _, r := range []ui.Role{ui.RoleTextField, ui.RoleGroup, ui.RoleStepper} {
		if info, ok := tt.AccessByRole(r, name); ok {
			return info, true
		}
	}
	return ui.AccessInfo{}, false
}

func TestLibraryAddRemoveAndMountStatus(t *testing.T) {
	f, tt := newFakeApp(t)
	click(t, tt, "图库")
	f.dirs = []string{"/Volumes/Media0/A", "/Volumes/Offline/B"}

	click(t, tt, "筛选 + 采样 添加")
	f.settle(t, tt, func() bool { return len(f.cfg.FilterAndSampleDirs) == 1 })
	click(t, tt, "仅采样 添加")
	f.settle(t, tt, func() bool { return len(f.cfg.SampleOnlyDirs) == 1 })

	// 重新检查挂载：Offline 那个应标成未挂载，侧边栏显示提示
	click(t, tt, "重新检查挂载")
	f.settle(t, tt, func() bool { return tt.HasText("未挂载") })
	if !tt.HasText("1 未挂载") {
		t.Errorf("侧边栏应提示有目录未挂载: %q", tt.Texts())
	}

	// 选中 A 再移除，自动保存到磁盘
	click(t, tt, "A")
	click(t, tt, "筛选 + 采样 移除")
	tt.Frame()
	if len(f.cfg.FilterAndSampleDirs) != 0 {
		t.Fatalf("移除后: %q", f.cfg.FilterAndSampleDirs)
	}
	saved, err := core.LoadConfig(f.cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(saved.FilterAndSampleDirs) != 0 || !slices.Equal(saved.SampleOnlyDirs, []string{"/Volumes/Offline/B"}) {
		t.Errorf("自动保存的配置不对: %+v", saved)
	}

	// 重复添加同一个目录会被拒绝
	f.dirs = []string{"/Volumes/Offline/B"}
	click(t, tt, "筛选 + 采样 添加")
	f.settle(t, tt, func() bool { f.mu.Lock(); defer f.mu.Unlock(); return len(f.dirs) == 0 && len(f.queue) == 0 })
	tt.Frame()
	if len(f.cfg.FilterAndSampleDirs) != 0 {
		t.Error("重复目录不应被添加")
	}
}

func TestSettingsAutosaveAndPresets(t *testing.T) {
	f, tt := newFakeApp(t)
	click(t, tt, "设置")

	click(t, tt, "软链接")
	click(t, tt, "2K")
	tt.Frame()
	saved, err := core.LoadConfig(f.cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if saved.Mode != "symlink" || saved.MinWidth != 2560 || saved.MinHeight != 1440 {
		t.Errorf("自动保存的配置不对: mode=%s %dx%d", saved.Mode, saved.MinWidth, saved.MinHeight)
	}
	if _, ok := control(tt, "最小宽度"); ok {
		t.Error("选了预设时不应显示自定义宽高")
	}
	if !tt.HasText("2560 × 1440") {
		t.Error("预设应标出实际像素")
	}
	click(t, tt, "自定义")
	if info, ok := control(tt, "最小宽度"); !ok || info.Disabled {
		t.Errorf("自定义时宽高应可编辑: %+v %v", info, ok)
	}

	tt.SetSize(1024, 1600) // 设置页比默认窗口长
	tt.Frame()
	click(t, tt, "刷新系统壁纸")
	if f.cfg.RefreshWallpaper {
		t.Fatal("开关应关闭")
	}
}

func TestArchiveToggleShowsFields(t *testing.T) {
	f, tt := newFakeApp(t)
	click(t, tt, "设置")
	if _, ok := tt.AccessByRole(ui.RoleTextField, "归档文件夹名"); ok {
		t.Error("归档没开启时不应显示它的设置")
	}
	click(t, tt, "启用归档")
	if !f.cfg.ArchiveEnabled {
		t.Fatal("归档应开启")
	}
	if info, ok := tt.AccessByRole(ui.RoleTextField, "归档文件夹名"); !ok || info.Disabled {
		t.Errorf("开启归档后字段应可编辑: %+v %v", info, ok)
	}
	if _, ok := tt.AccessByRole(ui.RoleTextField, "NFS 根路径"); !ok {
		t.Error("开启归档后应显示跨挂载点的路径")
	}
}

func TestRunShowsProgressThenResult(t *testing.T) {
	f, tt := newFakeApp(t)
	f.cfg.SampleOnlyDirs = []string{"/Volumes/Media0/Fav"}
	f.release = make(chan struct{})
	tt.Frame()

	click(t, tt, "换一批壁纸")
	if !f.running {
		t.Fatal("点击后应进入运行状态")
	}
	f.settle(t, tt, func() bool { return tt.HasText("复制 1 / 2 张") })
	if _, ok := tt.AccessByRole(ui.RoleProgress, "复制 1 / 2 张"); !ok {
		t.Error("运行中应显示进度条")
	}
	close(f.release)
	f.settle(t, tt, func() bool { return !f.running && tt.HasText("已更换 2 张壁纸") })

	if len(f.runCfgs) != 1 || !slices.Equal(f.runCfgs[0].SampleOnlyDirs, []string{"/Volumes/Media0/Fav"}) {
		t.Errorf("传给流程的配置: %+v", f.runCfgs)
	}
	click(t, tt, "打开壁纸文件夹")
	if !slices.Equal(f.opened, []string{"/tmp/wall"}) {
		t.Errorf("应打开目标目录: %q", f.opened)
	}
	click(t, tt, fmt.Sprintf("运行日志（%d 行）", len(f.log)))
	if !tt.HasText("fake pipeline ran") {
		t.Error("展开日志后应能看到流程输出")
	}
}

func TestRunFailureKeepsMessage(t *testing.T) {
	f, tt := newFakeApp(t)
	f.cfg.SampleOnlyDirs = []string{"/Volumes/Media0/Fav"}
	f.runErr = core.ErrNoImages
	tt.Frame()
	click(t, tt, "换一批壁纸")
	f.settle(t, tt, func() bool { return !f.running && tt.HasText("本次未完成更换") })
	if !errors.Is(f.last.err, core.ErrNoImages) || !tt.HasText(core.ErrNoImages.Error()) {
		t.Errorf("应显示失败原因: %q", tt.Texts())
	}
}

func TestRunDisabledWithoutDirs(t *testing.T) {
	f, tt := newFakeApp(t)
	tt.Frame()
	if info, ok := tt.AccessByRole(ui.RoleButton, "换一批壁纸"); !ok || !info.Disabled {
		t.Error("图库为空时不能运行")
	}
	_ = f
}

func TestRunStopAndResultSurvivesRestart(t *testing.T) {
	f, tt := newFakeApp(t)
	f.cfg.SampleOnlyDirs = []string{"/Volumes/Media0/Fav"}
	f.release = make(chan struct{})
	tt.Frame()
	click(t, tt, "换一批壁纸")
	f.settle(t, tt, func() bool { return tt.HasText("复制 1 / 2 张") })
	click(t, tt, "停止")
	f.settle(t, tt, func() bool { return !f.running && tt.HasText("已停止") })
	if !errors.Is(f.last.err, core.ErrCanceled) || !tt.HasText("已更换 1 张壁纸") {
		t.Errorf("停止后应说明保留了几张: %q", tt.Texts())
	}

	// 重启后「上次运行」仍在
	b := newApp(f.cfgPath, f.paths)
	if b.last == nil || !errors.Is(b.last.err, core.ErrCanceled) || b.last.sum.Copy.Copied != 1 ||
		!b.last.at.Equal(f.last.at) {
		t.Errorf("重启后应读回上次运行: %+v", b.last)
	}
}

func TestDeleteConfirmation(t *testing.T) {
	f, tt := newFakeApp(t)
	f.cfg.FilterAndSampleDirs = []string{"/Volumes/Media0/A"}
	f.cfg.DeleteDuringFilter = true
	var asked []string
	answer := [2]bool{false, false}
	f.confirmDelete = func(detail string) (bool, bool) {
		f.mu.Lock()
		defer f.mu.Unlock()
		asked = append(asked, detail)
		return answer[0], answer[1]
	}
	idle := func() bool { f.mu.Lock(); defer f.mu.Unlock(); return len(f.queue) == 0 }
	tt.Frame()

	// 取消：不运行
	click(t, tt, "换一批壁纸")
	f.settle(t, tt, func() bool { f.mu.Lock(); defer f.mu.Unlock(); return len(asked) == 1 })
	time.Sleep(20 * time.Millisecond)
	f.settle(t, tt, idle)
	if f.running || len(f.runCfgs) != 0 {
		t.Fatal("取消确认后不应运行")
	}
	if !strings.Contains(asked[0], "3840×2160") {
		t.Errorf("确认框应写明阈值: %s", asked[0])
	}

	// 确认并勾选「不再提示」：运行，下次不再问
	answer = [2]bool{true, true}
	click(t, tt, "换一批壁纸")
	f.settle(t, tt, func() bool { return !f.running && len(f.runCfgs) == 1 })
	click(t, tt, "换一批壁纸")
	f.settle(t, tt, func() bool { return !f.running && len(f.runCfgs) == 2 })
	if len(asked) != 2 {
		t.Errorf("勾了不再提示后不应再问，问了 %d 次", len(asked))
	}

	// 关掉再打开删除开关：恢复确认
	click(t, tt, "设置")
	click(t, tt, "删除不合格原图")
	click(t, tt, "删除不合格原图")
	if !f.cfg.DeleteDuringFilter || f.skipConfirm {
		t.Errorf("重新打开删除后应恢复确认: delete=%v skip=%v", f.cfg.DeleteDuringFilter, f.skipConfirm)
	}
}

func TestRunDisabledWhenAllUnmounted(t *testing.T) {
	f, tt := newFakeApp(t)
	f.cfg.SampleOnlyDirs = []string{"/Volumes/Offline/Fav"}
	f.checkMounts()
	f.settle(t, tt, func() bool { return f.unmountedCount() == 1 })
	if info, ok := tt.AccessByRole(ui.RoleButton, "换一批壁纸"); !ok || !info.Disabled {
		t.Error("目录都没挂载时不能运行")
	}
	if !tt.HasText("图库目录均未挂载，连接后可在「图库」中重新检查") {
		t.Errorf("横幅应说明原因: %q", tt.Texts())
	}
}

func TestThumbnailOpensItsImage(t *testing.T) {
	f, tt := newFakeApp(t)
	img := ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 16, 10)))
	all := []string{"/w/hero.jpg"}
	for i := range 40 {
		all = append(all, fmt.Sprintf("/w/%c%d.jpg", 'a'+i%26, i))
	}
	f.walls = wallpapers{dir: core.ExpandUser(f.cfg.DestDir), heroPath: "/w/hero.jpg", all: all,
		thumbs: map[string]*ui.Bitmap{all[0]: img, all[1]: img}}
	f.wallsLoadedGen = f.wallsGen
	tt.Frame()
	click(t, tt, "壁纸 2")
	tt.Frame()
	// 网格从第一张（横幅图）开始，「壁纸 2」是 all[1]
	if !f.preview || !tt.HasText(filepath.Base(all[1])) || !tt.HasText("2 / 41") {
		t.Errorf("点缩略图应打开大图预览，能翻看文件夹里的全部图片: %q", tt.Texts())
	}
	click(t, tt, "下一张")
	if !tt.HasText(filepath.Base(all[2])) || !tt.HasText("正在载入…") {
		t.Errorf("没有缩略图的图片也能预览: %q", tt.Texts())
	}
	f.previewIdx = len(all) - 1
	tt.Frame()
	click(t, tt, "下一张")
	if !tt.HasText("1 / 41") {
		t.Error("下一张应循环到第一张")
	}
	if !tt.HasText("移出壁纸文件夹") || tt.HasText("删除图库里的原图…") {
		t.Errorf("没有原图记录时只能移出: %q", tt.Texts())
	}
	f.preview = false
	tt.Frame()
	shown := f.stripCols*f.stripRows - 1
	if !tt.HasText(fmt.Sprintf("+%d", 41-shown)) {
		t.Fatalf("最后一格应显示剩下的张数（%d 格）: %q", shown, tt.Texts())
	}
	click(t, tt, "查看全部壁纸")
	tt.Frame()
	if f.page != pageWalls || f.preview || len(f.opened) != 0 {
		t.Errorf("「+N」应打开壁纸页看全部: page=%q preview=%v opened=%q", f.page, f.preview, f.opened)
	}
}

func TestHeroOpensItsImage(t *testing.T) {
	f, tt := newFakeApp(t)
	img := image.NewRGBA(image.Rect(0, 0, 16, 10))
	opened := ""
	f.openPath = func(p string) { opened = p }
	f.walls = wallpapers{dir: core.ExpandUser(f.cfg.DestDir), hero: ui.NewBitmap(img), heroPath: "/w/hero.jpg",
		thumbs: map[string]*ui.Bitmap{"/w/a.jpg": ui.NewBitmap(img)},
		all:    []string{"/w/hero.jpg", "/w/a.jpg", "/w/b.jpg"}}
	f.wallsLoadedGen = f.wallsGen
	tt.Frame()
	click(t, tt, "打开壁纸文件夹")
	tt.Frame()
	if f.preview || f.slideOpen || opened == "" {
		t.Fatalf("点横幅上的按钮不应打开预览或幻灯片: preview=%v slide=%v opened=%q", f.preview, f.slideOpen, opened)
	}
	click(t, tt, "横幅壁纸")
	tt.Frame()
	if !f.slideOpen || f.slidePath != "/w/hero.jpg" || !tt.HasText("播放中 · 1 / 3") {
		t.Errorf("点横幅应进入横幅图的幻灯片模式: slide=%v path=%q texts=%q", f.slideOpen, f.slidePath, tt.Texts())
	}
	click(t, tt, "查看并整理当前壁纸")
	tt.Frame()
	if f.slideOpen || !f.preview || !tt.HasText("hero.jpg") || !tt.HasText("1 / 3") {
		t.Errorf("点幻灯片时钟/文件名卡应跳转到当前图的大图预览: slide=%v preview=%v texts=%q", f.slideOpen, f.preview, tt.Texts())
	}
}

func TestSettingsColumnsFollowWindowWidth(t *testing.T) {
	for _, tc := range []struct {
		w    int
		want bool
	}{{1500, true}, {800, false}} {
		f, _ := newFakeApp(t)
		f.page = pageSettings
		tt := ui.NewTesterWith(f.view, tc.w, 800, ui.TesterOptions{})
		tt.Frame()
		tt.Frame()
		if f.twoCol() != tc.want {
			t.Errorf("窗口宽 %d 时两栏应为 %v（内容区宽 %.0f）", tc.w, tc.want, f.viewW)
		}
		if !tt.HasText("输出") || !tt.HasText("配置文件") {
			t.Errorf("两种布局都要显示全部设置: %q", tt.Texts())
		}
	}
}

func TestPreviewKeyboard(t *testing.T) {
	f, tt := newFakeApp(t)
	dir := t.TempDir()
	var walls []string
	srcs := map[string]string{}
	for _, n := range []string{"s-a.jpg", "s-b.jpg", "s-c.jpg", "s-d.jpg"} {
		w, s := filepath.Join(dir, "wall", n), filepath.Join(dir, "lib", n)
		for _, p := range []string{w, s} {
			os.MkdirAll(filepath.Dir(p), 0o755)
			os.WriteFile(p, []byte("x"), 0o644)
		}
		walls, srcs[n] = append(walls, w), s
	}
	opened := ""
	f.openPath = func(p string) { opened = p }
	f.revealPath = func(p string) { opened = "reveal:" + p }
	f.walls = wallpapers{dir: core.ExpandUser(f.cfg.DestDir), all: slices.Clone(walls), sources: srcs}
	f.wallsLoadedGen = f.wallsGen
	f.preview, f.previewIdx = true, 0
	tt.Frame()

	tt.Key(0, ui.KeyRight)
	tt.Frame()
	if f.previewIdx != 1 || !tt.HasText("s-b.jpg") {
		t.Fatalf("→ 应切到下一张: idx=%d", f.previewIdx)
	}
	tt.Key(0, ui.KeySpace)
	tt.Frame()
	if f.previewIdx != 2 {
		t.Fatalf("空格应切到下一张: idx=%d", f.previewIdx)
	}
	tt.Key(ui.Shift, ui.KeySpace)
	tt.Frame()
	if f.previewIdx != 1 {
		t.Fatalf("⇧空格应切到上一张: idx=%d", f.previewIdx)
	}
	tt.Key(0, ui.KeyLeft)
	tt.Key(0, ui.KeyLeft)
	tt.Frame()
	if f.previewIdx != 3 {
		t.Fatalf("← 应切到上一张并循环: idx=%d", f.previewIdx)
	}
	tt.Key(0, ui.KeyE)
	if opened != walls[3] {
		t.Errorf("E 应打开当前这张: %q", opened)
	}
	tt.Key(0, ui.KeyW)
	if opened != "reveal:"+walls[3] {
		t.Errorf("W 应在 Finder 里选中这张壁纸: %q", opened)
	}
	tt.Key(0, ui.KeyF)
	f.settle(t, tt, func() bool { return opened == "reveal:"+srcs["s-d.jpg"] })
	if opened != "reveal:"+srcs["s-d.jpg"] {
		t.Errorf("F 应在 Finder 里选中原图: %q", opened)
	}
	tt.Key(0, ui.KeyA)
	tt.Frame()
	if _, err := os.Stat(walls[3]); !os.IsNotExist(err) || len(f.walls.all) != 3 || !f.preview {
		t.Fatalf("A 应移出当前这张、预览留着看下一张: all=%q", f.walls.all)
	}
	if _, err := os.Stat(srcs["s-d.jpg"]); err != nil {
		t.Error("A 不应动原图")
	}
	cur := f.walls.all[f.previewIdx]
	tt.Key(0, ui.KeyS)
	tt.Frame()
	if len(f.walls.all) != 2 || !slices.Contains(f.cfg.Excluded, srcs[filepath.Base(cur)]) {
		t.Fatalf("S 应移出并加进不再选: excluded=%q", f.cfg.Excluded)
	}
	cur = f.walls.all[f.previewIdx]
	tt.Key(0, ui.KeyD)
	tt.Frame()
	if !f.confirmDelSrc {
		t.Fatal("D 应先弹删除确认")
	}
	tt.Key(0, ui.KeyRight) // 确认框开着时预览不应翻页
	tt.Frame()
	if f.walls.all[f.previewIdx] != cur {
		t.Error("确认框打开时方向键不应作用到预览")
	}
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if _, err := os.Stat(srcs[filepath.Base(cur)]); !os.IsNotExist(err) {
		t.Error("回车确认后应删除原图")
	}
	if !tt.HasText("D") && len(f.walls.all) > 0 {
		t.Errorf("按钮上应标出快捷键: %q", tt.Texts())
	}
}

func TestRunNeedsDestDir(t *testing.T) {
	f, tt := newFakeApp(t)
	f.cfg.SampleOnlyDirs = []string{"/Volumes/Media0/Fav"}
	f.cfg.DestDir = " "
	tt.Frame()
	if info, ok := tt.AccessByRole(ui.RoleButton, "换一批壁纸"); !ok || !info.Disabled {
		t.Error("没有壁纸文件夹时不能运行")
	}
	if !tt.HasText("尚未设置壁纸文件夹，请先在「设置」中选择") {
		t.Errorf("横幅应提示设置壁纸文件夹: %q", tt.Texts())
	}
}

func TestLibraryContextMenu(t *testing.T) {
	f, tt := newFakeApp(t)
	root := t.TempDir()
	dirA, dirB := filepath.Join(root, "A"), filepath.Join(root, "B")
	for _, d := range []string{dirA, dirB} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	f.cfg.FilterAndSampleDirs = []string{dirA, dirB}
	click(t, tt, "图库")
	if err := tt.RightClick("B"); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem("在 Finder 中打开"); err != nil {
		t.Fatalf("%v, 菜单: %q", err, tt.Menu())
	}
	f.settle(t, tt, func() bool { return len(f.opened) == 1 })
	if !slices.Equal(f.opened, []string{dirB}) {
		t.Errorf("应在 Finder 中打开目录: %q", f.opened)
	}
	if err := tt.RightClick("A"); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem("移除"); err != nil {
		t.Fatalf("%v, 菜单: %q", err, tt.Menu())
	}
	tt.Frame()
	if !slices.Equal(f.cfg.FilterAndSampleDirs, []string{dirB}) {
		t.Errorf("右键移除后: %q", f.cfg.FilterAndSampleDirs)
	}
}

func TestCommonParent(t *testing.T) {
	for _, c := range []struct {
		dirs []string
		want string
	}{
		{[]string{"/Volumes/Media0/A", "/Volumes/Media0/B/"}, "/Volumes/Media0"},
		{[]string{"/Volumes/Media0/A", "/Volumes/Offline/B"}, ""},
		{nil, ""},
	} {
		if got := commonParent(c.dirs); got != c.want {
			t.Errorf("commonParent(%q) = %q, want %q", c.dirs, got, c.want)
		}
	}
}

func TestAboutPage(t *testing.T) {
	f, tt := newFakeApp(t)
	click(t, tt, "关于")
	for _, s := range []string{"@love1017best", "开发版"} {
		if !tt.HasText(s) {
			t.Errorf("关于页应显示 %q: %q", s, tt.Texts())
		}
	}
	f.version = "0.2.101"
	tt.Frame()
	if !tt.HasText("v0.2.101") {
		t.Errorf("应显示版本号: %q", tt.Texts())
	}
	click(t, tt, "数据文件夹 在 Finder 中显示")
	if !slices.Equal(f.opened, []string{filepath.Dir(f.cfgPath)}) {
		t.Errorf("应打开数据目录: %q", f.opened)
	}
}

func TestParseLogLine(t *testing.T) {
	for _, c := range []struct {
		line   string
		kind   logKind
		text   string
		detail string
	}{
		{"", logSkip, "", ""},
		{"==================================================", logSkip, "", ""},
		{strings.Repeat("─", 50), logSkip, "", ""},
		{"▶ 2026-11-09 18:58:24 开始运行", logRun, "11月9日 18:58:24", ""},
		{"⚠️  目录不存在（可能卷未挂载）: /Volumes/Offline/X", logWarn, "目录不存在（可能卷未挂载）: /Volumes/Offline/X", ""},
		{"🗑️  开始筛选目录：3 个", logStage, "开始筛选目录：3 个", ""},
		{"📁 /Volumes/Media0/物恋传媒", logSource, "物恋传媒", "/Volumes/Media0"},
		{"📂 处理文件夹: set0", logFolder, "set0", ""},
		{"    [set0] 🗑️ 待删除: portrait.png", logDelete, "portrait.png", "set0"},
		{"    [set0] 🔥 已删除: a.jpg", logDelete, "a.jpg", "set0"},
		{"    [set0] ❌ 删除失败: a.jpg - busy", logError, "[set0] 删除失败: a.jpg - busy", ""},
		{"🗑️ 待删除图片: 3", logInfo, "待删除图片: 3", ""},
		{"  ├─ set0: ⏭️ 已跳过（无变化）", logSummary, "set0: 已跳过（无变化）", ""},
		{"  └─ set0: 处理 2 张，删除 1 张", logSummary, "set0: 处理 2 张，删除 1 张", ""},
		{"  复制: IMG_1.jpg  ➡️ A-IMG_1.jpg", logCopy, "IMG_1.jpg", "A-IMG_1.jpg"},
		{"失败: x.jpg - permission denied", logError, "失败: x.jpg - permission denied", ""},
		{"✅ 所有操作完成 - 壁纸已更新", logSuccess, "所有操作完成 - 壁纸已更新", ""},
		{"⏹️ 已停止", logStop, "已停止", ""},
	} {
		e := parseLogLine(c.line)
		if e.kind != c.kind || (c.kind != logSkip && (e.text != c.text || e.detail != c.detail)) {
			t.Errorf("parseLogLine(%q) = %d %q %q, want %d %q %q", c.line, e.kind, e.text, e.detail, c.kind, c.text, c.detail)
		}
	}
}

func TestLogFilterProblems(t *testing.T) {
	f, tt := newFakeApp(t)
	f.appendLog("▶ 2026-11-09 18:58:24 开始运行\n📸 开始采样复制：2 个目录\n⚠️ 出了点问题\n  复制: a.jpg")
	f.logShown = true
	tt.Frame()
	tt.Advance(time.Second)
	tt.Frame()
	if !tt.HasText("开始采样复制：2 个目录") {
		t.Fatalf("全部模式应显示所有行: %q", tt.Texts())
	}
	click(t, tt, "只看问题 1")
	if tt.HasText("开始采样复制：2 个目录") || !tt.HasText("出了点问题") {
		t.Errorf("只看问题时应只剩警告: %q", tt.Texts())
	}
}

// 日志非空且展开时点击「清空」不得发生越界 panic，并应清空日志列表。
func TestLogClearNoPanic(t *testing.T) {
	f, tt := newFakeApp(t)
	f.appendLog("▶ 2026-11-24 12:00:00 开始运行\n⚠️ 出了点问题")
	f.logShown = true
	tt.Frame()
	tt.Advance(time.Second)
	tt.Frame()
	click(t, tt, "清空")
	tt.Frame()
	if len(f.log) != 0 || len(f.logParsed) != 0 || len(f.logRows) != 0 {
		t.Fatalf("点击清空后日志应为空: log=%d parsed=%d rows=%d", len(f.log), len(f.logParsed), len(f.logRows))
	}
}

func TestRunShowsDeletionsAndOverlap(t *testing.T) {
	f, tt := newFakeApp(t)
	f.cfg.FilterAndSampleDirs = []string{"/Volumes/Media0/Lib"}
	f.cfg.DeleteDuringFilter = true
	f.skipConfirm = true
	f.release = make(chan struct{})
	inner := f.run
	f.run = func(cfg core.Config, rep core.Reporter) (core.Summary, error) {
		rep.Progress(core.StageFilter, 1, 3)
		rep.OnDelete(core.DeleteEvent{Kind: core.DeleteRemoved, Folder: "set0", Name: "a.jpg", Reason: "竖屏"})
		rep.Log("    [set0] 🔥 已删除: a.jpg")
		rep.OnDelete(core.DeleteEvent{Kind: core.DeleteRemoved, Folder: "set1", Name: "b:删除失败  (1).jpg", Reason: "竖屏 1080×1920"})
		rep.Log("    [set1] 🔥 已删除: b:删除失败  (1).jpg  (竖屏 1080×1920)")
		rep.OnDelete(core.DeleteEvent{Kind: core.DeleteFailed, Folder: "set1", Name: "c.jpg", Reason: "permission denied"})
		rep.Log("    [set1] ❌ 删除失败: c.jpg - permission denied")
		sum, err := inner(cfg, rep)
		sum.Copy.Selected, sum.Copy.PrevSelected, sum.Copy.Repeated = 2, 2, 1
		return sum, err
	}
	tt.Frame()
	click(t, tt, "换一批壁纸")
	f.settle(t, tt, func() bool { return tt.HasText("已删除 2 张不合格原图") })
	for _, s := range []string{"1 张删除失败", "b:删除失败  (1).jpg", "在 set1"} {
		if !tt.HasText(s) {
			t.Errorf("运行卡片上应显示 %q", s)
		}
	}
	close(f.release)
	f.settle(t, tt, func() bool { return !f.running && tt.HasText("已更换 1 张") })
	if !tt.HasText("重合 50%") {
		t.Error("上次运行应显示和上一轮的重合率")
	}
}

func TestOverlapPercent(t *testing.T) {
	for _, c := range []struct {
		sel, rep int
		want     string
	}{{0, 0, "0%"}, {400, 0, "0%"}, {400, 1, "<1%"}, {400, 28, "7%"}, {4, 4, "100%"}} {
		if got := overlapPercent(core.CopyResult{Selected: c.sel, Repeated: c.rep}); got != c.want {
			t.Errorf("%d/%d = %s, 想要 %s", c.rep, c.sel, got, c.want)
		}
	}
}

func TestStripLayout(t *testing.T) {
	for _, c := range []struct {
		grid               ui.Rect
		pageH, viewH       float32
		wantCols, wantRows int
	}{
		{ui.Rect{}, 0, 0, 6, 1},                    // 第一帧还没量到
		{ui.Rect{W: 750, H: 90}, 900, 700, 5, 1},   // 页面已经比窗口高：只放一行
		{ui.Rect{W: 750, H: 90}, 700, 1000, 5, 4},  // 剩 390 高：每格 88.75 高，4 行加 3 个间距 385
		{ui.Rect{W: 1100, H: 90}, 700, 2000, 7, 6}, // 再高也最多 6 行
		{ui.Rect{W: 400, H: 90}, 700, 700, 4, 1},   // 很窄也至少 4 列
		{ui.Rect{W: 3000, H: 90}, 700, 700, 12, 1}, // 很宽最多 12 列
	} {
		cols, rows := stripLayout(c.grid, c.pageH, c.viewH)
		if cols != c.wantCols || rows != c.wantRows {
			t.Errorf("stripLayout(%v, %v, %v) = %d×%d，想要 %d×%d", c.grid, c.pageH, c.viewH, cols, rows, c.wantCols, c.wantRows)
		}
	}
}

func TestWallpaperActions(t *testing.T) {
	f, _ := newFakeApp(t)
	dir := t.TempDir()
	wall, src := filepath.Join(dir, "wall", "s-a.jpg"), filepath.Join(dir, "lib", "s", "a.jpg")
	for _, p := range []string{wall, src} {
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte("x"), 0o644)
	}
	img := ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 4, 4)))
	reset := func() {
		os.WriteFile(wall, []byte("x"), 0o644)
		f.walls = wallpapers{thumbs: map[string]*ui.Bitmap{wall: img}, all: []string{wall}, sources: map[string]string{"s-a.jpg": src}}
	}

	reset()
	f.removeWallpaper(wall, true)
	if _, err := os.Stat(wall); !os.IsNotExist(err) || len(f.walls.thumbs) != 0 || len(f.walls.all) != 0 {
		t.Error("应从壁纸文件夹移除")
	}
	if !slices.Equal(f.cfg.Excluded, []string{src}) || !slices.Equal(f.buildConfig().Excluded, []string{src}) {
		t.Errorf("应加进排除名单: %q", f.cfg.Excluded)
	}

	reset()
	f.deleteOriginal(wall)
	if _, err := os.Stat(src); !os.IsNotExist(err) {
		t.Error("应删除原图")
	}
	reset()
	f.removeWallpaper(wall, false)
	if _, err := os.Stat(filepath.Dir(src)); err != nil {
		t.Error("移出壁纸文件夹不应动原图所在目录")
	}
	if recs := core.ReadDeleteLog(f.paths.DeleteLog); len(recs) != 1 || recs[0].Path != src || recs[0].Reason != "手动删除" {
		t.Errorf("应记进删除记录: %+v", recs)
	}
}

func TestRemovingHeroClearsBanner(t *testing.T) {
	f, tt := newFakeApp(t)
	dir := t.TempDir()
	hero, other := filepath.Join(dir, "a.jpg"), filepath.Join(dir, "b.jpg")
	for _, p := range []string{hero, other} {
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	img := ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 4, 4)))
	f.walls = wallpapers{dir: dir, hero: img, heroPath: hero, all: []string{hero, other},
		thumbs: map[string]*ui.Bitmap{hero: img, other: img}}
	f.wallsLoadedGen = f.wallsGen
	tt.Frame()
	if !tt.HasText("横幅壁纸") {
		t.Fatalf("移出前横幅应该显示着: %q", tt.Texts())
	}

	// 手机遥控删 / 移出的也是这条路径：横幅图不在了就不能继续显示它
	f.removeWallpaper(hero, false)
	tt.Frame()
	if f.walls.hero != nil || f.walls.heroPath != "" {
		t.Fatalf("移出横幅图后横幅不能还显示它: hero=%v path=%q", f.walls.hero, f.walls.heroPath)
	}
	if slices.Contains(f.walls.all, hero) || tt.HasText("横幅壁纸") {
		t.Errorf("移出的横幅图不该还留在列表和横幅上: %q", f.walls.all)
	}
}

func TestDeletedPageAndLibraryStats(t *testing.T) {
	f, tt := newFakeApp(t)
	f.cfg.FilterAndSampleDirs = []string{"/Volumes/Media0/Lib"}
	core.LogDeletion(f.paths.DeleteLog, "/Volumes/Media0/Lib/set1/p.jpg", 3840, 2160, "竖屏 1080×1920")
	f.lastGood = &core.Summary{Copy: core.CopyResult{Sources: []core.SourceStat{{Dir: "/Volumes/Media0/Lib", Images: 23456, Folders: 12}}}}
	tt.Frame()
	click(t, tt, "删除记录")
	for _, s := range []string{"p.jpg", "竖屏 1080×1920", "共 1 张"} {
		if !tt.HasText(s) {
			t.Errorf("删除记录页应显示 %q: %q", s, tt.Texts())
		}
	}
	click(t, tt, "图库")
	if !tt.HasText("2.3 万 张 · 12 个文件夹 · 删过 1 张") {
		t.Errorf("图库页应显示目录统计: %q", tt.Texts())
	}
}

func TestAutoRunSkipsDeletion(t *testing.T) {
	f, tt := newFakeApp(t)
	f.cfg.FilterAndSampleDirs = []string{"/Volumes/Media0/Lib"}
	f.cfg.DeleteDuringFilter = true
	f.autoIdx = slices.Index(autoRunHours, 6)
	tt.Frame()
	f.maybeAutoRun(f.started.Add(5 * time.Hour))
	if f.running {
		t.Fatal("还没到时间不应运行")
	}
	f.maybeAutoRun(f.started.Add(6*time.Hour + time.Minute))
	f.settle(t, tt, func() bool { return !f.running })
	if len(f.runCfgs) != 1 || f.runCfgs[0].DeleteDuringFilter || f.runCfgs[0].AutoRunHours != 6 {
		t.Errorf("定时运行不应删除原图: %+v", f.runCfgs)
	}
}

func TestFitBoxKeepsImageRatio(t *testing.T) {
	for _, c := range []struct {
		iw, ih     int
		maxW, maxH float32
		w, h       float32
	}{
		{1600, 900, 1000, 800, 1000, 562.5}, // 宽度先到上限
		{1600, 900, 1000, 450, 800, 450},    // 高度先到上限
		{900, 1600, 1000, 800, 450, 800},    // 竖图
		{0, 0, 800, 800, 800, 500},          // 还没有图：按 16:10
	} {
		w, h := fitBox(c.iw, c.ih, c.maxW, c.maxH)
		if w != c.w || h != c.h {
			t.Errorf("fitBox(%d×%d, %v×%v) = %v×%v，想要 %v×%v", c.iw, c.ih, c.maxW, c.maxH, w, h, c.w, c.h)
		}
	}
}

func TestLogFilterCache(t *testing.T) {
	f, _ := newFakeApp(t)
	f.appendLog("▶ 2026-11-09 18:58:24 开始运行\n⚠️ 出了点问题")
	rows, problems := f.logFilter()
	if len(rows) != 2 || problems != 1 {
		t.Fatalf("两行应都显示、一个问题: %v 行 %d 个", rows, problems)
	}
	// 新追加的行接着解析，前面的结果留着
	f.appendLog("  复制: a.jpg")
	rows, problems = f.logFilter()
	if len(rows) != 3 || problems != 1 {
		t.Fatalf("追加后应三行、一个问题: %v 行 %d 个", rows, problems)
	}
	// 只看问题：运行那行也留着（它是每次运行的分隔），复制行不要
	f.logProblemsOnly = true
	rows, problems = f.logFilter()
	if len(rows) != 2 || rows[0] != 0 || rows[1] != 1 || problems != 1 {
		t.Fatalf("只看问题应剩开始运行和警告: %v 行 %d 个", rows, problems)
	}
	f.logProblemsOnly = false
	if rows, _ := f.logFilter(); len(rows) != 3 {
		t.Fatalf("取消筛选应恢复三行: %v", rows)
	}
	// 清空日志
	f.log, f.logParsed = nil, nil
	if rows, problems := f.logFilter(); len(rows) != 0 || problems != 0 {
		t.Fatalf("清空后应为空: %v 行 %d 个", rows, problems)
	}
	// 超过上限从前面截掉：解析结果跟着重来，行号不能错位
	f.log = nil
	for i := range maxLogLines + 5 {
		f.appendLog(fmt.Sprintf("  复制: %d.jpg", i))
	}
	rows, _ = f.logFilter()
	if len(rows) != maxLogLines {
		t.Fatalf("截断后应剩 %d 行: %d", maxLogLines, len(rows))
	}
	if e := f.logParsed[rows[len(rows)-1]]; e.text != fmt.Sprintf("%d.jpg", maxLogLines+4) {
		t.Fatalf("最后一行应对上最新的那条: %q", e.text)
	}
}

func TestFinishDeleteOriginalGuardsStaleAndUndo(t *testing.T) {
	f, _ := newFakeApp(t)
	dir := t.TempDir()
	wall := filepath.Join(dir, "same.jpg")
	src := filepath.Join(dir, "nas-src.jpg")
	if err := os.WriteFile(wall, []byte("new-batch"), 0o644); err != nil {
		t.Fatal(err)
	}
	f.walls.dir = dir
	f.walls.all = []string{wall}
	f.walls.sources = map[string]string{"same.jpg": src}
	f.wallsGen = 2

	// 场景 1：旧批次（gen=1）删原图完成，期间已换成新批次（wallsGen=2）——不得删除新批次里的同名本地壁纸
	if err := f.finishDeleteOriginal(wall, src, 1, removeSrcDone, nil); err != nil {
		t.Fatalf("旧批次删除落地不应报错: %v", err)
	}
	if _, err := os.Stat(wall); err != nil {
		t.Fatalf("换批后不应误删新批次同名壁纸: %v", err)
	}
	if len(f.walls.all) != 1 {
		t.Fatalf("新批次列表不应被移出: %v", f.walls.all)
	}

	// 场景 2：旧批次超时转队列——只排进 pending，不动新批次壁纸也不写入 undo
	src2 := filepath.Join(dir, "nas-src2.jpg")
	if err := f.finishDeleteOriginal(wall, src2, 1, removeSrcQueue, nil); err != nil {
		t.Fatalf("旧批次转队列不应报错: %v", err)
	}
	if len(f.pending) != 1 || f.pending[0].Path != src2 {
		t.Fatalf("应写入待删队列: %+v", f.pending)
	}
	if _, err := os.Stat(wall); err != nil || len(f.undo) != 0 {
		t.Fatalf("换批后转队列不应移动新批次壁纸或污染撤销栈: err=%v undo=%d", err, len(f.undo))
	}

	// 场景 3：同批次异步删原图期间桌面先按 J 移出（压入 undo）——原图删除落地后应清理对应撤销项与暂存文件
	if err := f.removeWallpaper(wall, false); err != nil {
		t.Fatalf("removeWallpaper 失败: %v", err)
	}
	if len(f.undo) != 1 {
		t.Fatalf("移出后应有 1 条撤销项，实际 %d", len(f.undo))
	}
	stash := f.undo[0].stash
	if err := f.finishDeleteOriginal(wall, src, f.wallsGen, removeSrcDone, nil); err != nil {
		t.Fatalf("同批次删除落地失败: %v", err)
	}
	if len(f.undo) != 0 {
		t.Fatalf("原图已删除后应清掉对应撤销项，实际剩 %d", len(f.undo))
	}
	if _, err := os.Stat(stash); !os.IsNotExist(err) {
		t.Fatalf("撤销暂存文件应一并清理: %v", err)
	}
}

func TestSampleOnlySourceRules(t *testing.T) {
	f, _ := newFakeApp(t)
	f.cfg.SampleOnlyDirs = []string{"/Volumes/Media0/Sample/", "/Volumes/Media0/Mixed/Keep", "/Volumes/Media0/Same"}
	f.cfg.FilterAndSampleDirs = []string{"/Volumes/Media0/Mixed", "/Volumes/Media0/Sample/SortSub", "/Volumes/Media0/Same"}

	cases := []struct {
		src  string
		want bool
	}{
		{"", false},
		{"/Volumes/Media0/Sample/a.jpg", true},
		{"/Volumes/Media0/Sample/sub/a.jpg", true},
		{"/Volumes/Media0/Sample2/a.jpg", false},        // 相似前缀不误匹配
		{"/Volumes/Media0/Mixed/a.jpg", false},          // 筛选并采样目录
		{"/Volumes/Media0/Mixed/Keep/a.jpg", true},      // 更深的仅采样目录优先
		{"/Volumes/Media0/Sample/SortSub/a.jpg", false}, // 更深的筛选并采样目录优先
		{"/Volumes/Media0/Same/a.jpg", true},            // 同路径重复配置时安全优先
	}
	for _, tc := range cases {
		if got := f.isSampleOnlySource(tc.src); got != tc.want {
			t.Errorf("isSampleOnlySource(%q) = %v, want %v", tc.src, got, tc.want)
		}
	}
}

func TestPreviewSampleOnlyCannotDelete(t *testing.T) {
	f, tt := newFakeApp(t)
	dest, sampleDir := t.TempDir(), t.TempDir()
	f.cfg.DestDir = dest
	f.cfg.SampleOnlyDirs = []string{sampleDir}

	src1 := filepath.Join(sampleDir, "a.jpg")
	src2 := filepath.Join(sampleDir, "b.jpg")
	wall1 := filepath.Join(dest, "s-a.jpg")
	wall2 := filepath.Join(dest, "s-b.jpg")
	for _, p := range []string{src1, src2, wall1, wall2} {
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	f.walls.dir = dest
	f.walls.all = []string{wall1, wall2}
	f.walls.sources = map[string]string{
		"s-a.jpg": src1,
		"s-b.jpg": src2,
	}
	f.walls.thumbs = map[string]*ui.Bitmap{
		wall1: ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 8, 8))),
		wall2: ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 8, 8))),
	}
	f.wallsLoadedGen = f.wallsGen

	// 概览页右键菜单不应包含「删除图库里的原图…」，但保留移出与不再选
	tt.Frame()
	if err := tt.RightClick("壁纸 1"); err != nil {
		t.Fatalf("右键点击缩略图失败: %v", err)
	}
	menu := tt.Menu()
	if slices.Contains(menu, actDelete) {
		t.Fatalf("仅采样目录右键菜单不应包含删除原图: %q", menu)
	}
	if !slices.Contains(menu, actRemove+"（原图保留）") || !slices.Contains(menu, actExclude+"（原图保留）") {
		t.Fatalf("仅采样目录右键菜单应保留移出与不再选: %q", menu)
	}

	// 打开大图预览：不应有删除原图按钮，按 D 不弹确认框
	f.openPreviewOf(wall1)
	tt.Frame()
	if tt.HasText(actDelete) {
		t.Fatalf("仅采样目录预览不应显示删除原图按钮: %q", tt.Texts())
	}
	if !tt.HasText(actRemove) || !tt.HasText(actExclude) {
		t.Fatalf("仅采样目录预览应保留移出和不再选按钮: %q", tt.Texts())
	}
	if !tt.HasText("仅采样目录，不可删除原图") {
		t.Fatalf("仅采样目录预览应显示不可删除说明: %q", tt.Texts())
	}

	tt.Key(0, ui.KeyD)
	tt.Frame()
	if f.confirmDelSrc {
		t.Fatal("仅采样目录图片按 D 不应弹出删除确认")
	}
	f.askDeleteOriginal(wall1)
	if f.confirmDelSrc {
		t.Fatal("askDeleteOriginal 对仅采样目录图片不应打开确认框")
	}
	if err := f.deleteOriginal(wall1); err == nil {
		t.Fatal("deleteOriginal 对仅采样目录图片应返回错误")
	}
	f.deleteOriginalAsync(wall1)
	if _, err := os.Stat(src1); err != nil {
		t.Fatalf("仅采样目录原图不应被删除: %v", err)
	}

	// 按 S 移出并不再选：原图保留、进入不再选名单
	tt.Key(0, ui.KeyS)
	tt.Frame()
	if _, err := os.Stat(wall1); !os.IsNotExist(err) {
		t.Fatalf("S 应移出壁纸文件夹中的副本: %v", err)
	}
	if _, err := os.Stat(src1); err != nil {
		t.Fatalf("S 不应删除原图: %v", err)
	}
	if !slices.Contains(f.cfg.Excluded, src1) {
		t.Fatalf("S 应将原图加入不再选: %q", f.cfg.Excluded)
	}

	// 按 A 移出第二张：原图保留
	tt.Key(0, ui.KeyA)
	tt.Frame()
	if _, err := os.Stat(wall2); !os.IsNotExist(err) {
		t.Fatalf("A 应移出壁纸文件夹中的副本: %v", err)
	}
	if _, err := os.Stat(src2); err != nil {
		t.Fatalf("A 不应删除原图: %v", err)
	}
}

// TestCollapsedSidebarHeaderUnoccluded 验证收起侧边栏后顶部延伸背景与 ScrollEdge 不会盖住页面标题文字。
func TestCollapsedSidebarHeaderUnoccluded(t *testing.T) {
	f, tt := newFakeApp(t)
	tt.SetSize(1100, 720)
	tt.SetScale(2)
	tt.SetTitleBar(ui.TitleBar{Height: 38})

	img := image.NewRGBA(image.Rect(0, 0, 64, 40))
	for y := range 40 {
		for x := range 64 {
			img.SetRGBA(x, y, color.RGBA{R: 230, G: 215, B: 205, A: 255})
		}
	}
	bmp := ui.NewBitmap(img)
	f.walls = wallpapers{
		dir:      core.ExpandUser(f.cfg.DestDir),
		hero:     bmp,
		heroBlur: bmp,
		heroPath: "/w/a.jpg",
		thumbs:   map[string]*ui.Bitmap{"/w/a.jpg": bmp},
		all:      []string{"/w/a.jpg"},
	}
	f.wallsLoadedGen = f.wallsGen
	f.sidebarCollapsed = true

	for _, dark := range []bool{false, true} {
		tt.SetDark(dark)
		tt.Frame()
		tt.Frame()
		r, ok := tt.Find("概览")
		if !ok {
			t.Fatalf("dark=%v: 找不到「概览」标题", dark)
		}
		out := tt.Image()
		x0, y0 := int(r.X*2), int(r.Y*2)
		x1, y1 := int((r.X+r.W)*2), int((r.Y+r.H)*2)
		minLum, maxLum := 255, 0
		for y := max(0, y0); y < min(out.Bounds().Dy(), y1); y++ {
			for x := max(0, x0); x < min(out.Bounds().Dx(), x1); x++ {
				c := out.RGBAAt(x, y)
				lum := (int(c.R)*299 + int(c.G)*587 + int(c.B)*114) / 1000
				if lum < minLum {
					minLum = lum
				}
				if lum > maxLum {
					maxLum = lum
				}
			}
		}
		if !dark && minLum > 80 {
			t.Fatalf("浅色模式收起侧边栏后「概览」最暗亮度=%d，疑似被顶部背景或渐隐层遮挡", minLum)
		}
		if dark && maxLum < 180 {
			t.Fatalf("深色模式收起侧边栏后「概览」最亮亮度=%d，疑似被顶部背景或渐隐层遮挡", maxLum)
		}
	}
}

func TestResultDetailIncludesExhaustedFoldersAndRotation(t *testing.T) {
	f, _ := newFakeApp(t)
	f.cfg.BalanceFirst = true
	f.cfg.PreferUnseen = true
	f.last = &runResult{
		at: time.Now(),
		sum: core.Summary{
			Copy: core.CopyResult{
				Selected:         400,
				Copied:           400,
				LeafFolders:      495,
				CoveredFolders:   390,
				ExhaustedFolders: 105,
				Rotated:          15034,
				Candidates:       28305,
			},
			Elapsed: 46 * time.Second,
		},
	}
	f.lastGood = &f.last.sum

	detail := f.resultDetail()
	if !strings.Contains(detail, "覆盖 390 / 495 个文件夹（另有 105 个本轮已轮完）") {
		t.Fatalf("明细缺少已轮完文件夹说明:\n%s", detail)
	}
	if !strings.Contains(detail, "整库轮换进度：15,034 / 28,305 张（53%）") {
		t.Fatalf("明细缺少整库轮换进度:\n%s", detail)
	}
	snap := f.remoteSnapshot()
	if snap.Rotated != 15034 || snap.Candidates != 28305 {
		t.Fatalf("远程快照应透传整库轮换进度: rotated=%d candidates=%d", snap.Rotated, snap.Candidates)
	}
}
