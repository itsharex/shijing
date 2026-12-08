package main

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"time"

	"desktop/core"

	"github.com/egoist/mygo/ui"
)

// maxLogLines 限制日志保留的行数，长时间运行也不会无限增长。
const maxLogLines = 20000

// 侧边栏页面的 ID。
const (
	pageOverview = "overview"
	pageWalls    = "walls"
	pageLibrary  = "library"
	pageSettings = "settings"
	pageDeleted  = "deleted"
	pageAbout    = "about"
	pageKeys     = "keys"
)

// runResult 是最近一次运行的结果。
type runResult struct {
	sum core.Summary
	err error
	at  time.Time
}

// progress 是运行中的阶段和进度。
type progress struct {
	stage       core.Stage
	done, total int
}

// runStats 是运行中的进度和筛选阶段的删除情况（由 core.Reporter.OnDelete 结构化回调维护）。
type runStats struct {
	prog                                  progress
	copyT0                                time.Time // 复制阶段开始的时间，算剩余时间用
	runDelete                             bool      // 这次运行是否真删（否则是模拟运行，只判定不合格）
	runRejected, runDeleted, runDelFailed int
	lastDel                               logEntry // 最近一张待删除/已删除的图片
}

// previewState 是大图预览、删除原图确认、编号跳转和移出的撤销记录。
type previewState struct {
	preview        bool
	previewIdx     int
	big            map[string]*ui.Bitmap // 解码好的大图（当前这张和前后几张，pumpPreview）；值为 nil 表示读不了
	bigBusy        bool                  // 正在后台解码一张大图：同一时间只解一张
	confirmDelSrc  bool
	pendingDelWall string    // 要删除原图的那张壁纸（壁纸文件夹里的路径）
	jumpBuf        string    // 正在输入的跳转编号
	wheelAcc       float32   // 触控板滚动攒下的距离，够一页翻一张（wheelStep）
	wheelAt        time.Time // 上一次触控板滚动的时间：停顿一会儿就把 wheelAcc 清零
	undo           []removedWall
	undoSeq        int
}

// keyRecorder 是「快捷键」页正在录制的状态。
type keyRecorder struct {
	recording    string   // 正在录制快捷键的操作 id
	recordIgnore []ui.Key // 开始录制时已经按着的键（比如按空格点的录制按钮），松开前不算
	keyErr       string   // 上次录制被拒绝的原因
	keyErrFor    string
}

// hostHooks 是由 main.go 注入的系统/窗口回调，测试里可替换为假实现。
type hostHooks struct {
	update         func(fn func())                             // 在主线程上执行 fn 并重绘
	pickDir        func(title string) string                   // 选择目录，取消返回 ""
	pickFile       func(title string) string                   // 选择 JSON 配置文件，取消返回 ""
	showErr        func(title, message string)                 // 弹出错误提示（不阻塞调用方）
	confirmDelete  func(detail string) (ok, dontAsk bool)      // 运行前确认删除原图（后台阻塞调用）；为 nil 时不确认
	openPath       func(path string)                           // 在 Finder 中打开
	revealPath     func(path string)                           // 在 Finder 中显示并选中这个文件
	statDir        func(path string) bool                      // 目录是否存在（可能阻塞）
	run            func(core.Config, core.Reporter) (core.Summary, error)
	scanWallpapers func(dir string) scannedWallpapers          // 读取壁纸文件夹、生成缩略图（后台调用）；为 nil 时不显示缩略图
	onRunState     func(running bool, err error)               // 在主线程上报运行开始/结束（更新 Dock 角标）
	setMenuKeys    func(map[string]string)                     // 把菜单栏命令的快捷键交给菜单
	showWindow     func()                                      // 把隐藏的窗口重新显示出来（手机请求配对时）
	isFullScreen   func() bool                                 // 查询窗口是否全屏
	setFullScreen  func(bool)                                  // 切换窗口全屏
	setKeepAwake   func(bool)                                  // 防显示器息屏
	stopTimers     func()                                      // 退出前停止后台定时器
}

// app 是窗口显示的全部状态。view 只在主线程运行；后台 goroutine 通过 update 改状态。
// 各业务域字段收拢到对应的嵌入子结构中，分别维护在各自领域文件里。
type app struct {
	cfgPath string
	paths   core.Paths
	version string // 打包后的版本号（mygo.json 的 version）；开发运行和测试里为空

	// 导航与窗口框架
	page               string
	prevPage           string // 上一帧的页面：切页时把开着的说明气泡收起来
	liquidGlassSidebar bool   // macOS 26 / 27 悬浮液态玻璃侧边栏（main.go 按系统能力启用）
	sidebarCollapsed   bool   // 侧边栏折叠状态：收起后在顶部以液态玻璃图标悬浮条呈现导航
	winVisible         atomic.Bool // 主窗口是否可见（background.go / main.go 维护），隐藏时跳过 10s 横幅唤醒
	toast              string
	initialized        bool

	// 运行生命周期与结果
	started       time.Time     // 应用启动时间：从没运行过时，自动换壁纸从这里开始计时
	running       bool
	confirmingRun bool          // 运行前删除原图确认框正在显示：防止重复触发叠弹
	skipConfirm   bool          // 删除原图前不再弹确认框（重新打开删除开关后恢复）
	stopReq       atomic.Bool   // 用户点了「停止」，流程在安全的地方停下
	last          *runResult
	lastGood      *core.Summary // 最近一次成功运行的结果（图库统计、空间预估用；运行中 a.last 是 nil）

	// 按业务领域拆分的子状态
	configState       // 配置、自动保存与控件绑定影子（configstate.go）
	mountTracker      // 图库目录列表与挂载探测（mounts.go）
	logState          // 运行日志缓冲、攒批与增量解析（logview.go）
	deletedPageState  // 删除记录页与排除名单列表状态（deletedview.go）
	wallsBrowserState // 壁纸文件夹缩略图、浏览筛选与排版尺寸（wallsview.go）
	runStats          // 本次运行进度与筛选删除统计（开始运行时清零）
	previewState      // 大图预览与撤销栈（preview.go、undo.go）
	slideshowState    // 幻灯片模式（slideshow.go）
	keyRecorder       // 「快捷键」页录制状态（keysview.go）
	remoteUIState     // 手机遥控服务、配对弹层与快照指纹（remoteview.go）
	pendingQueueState // 图库未连接时排队的原图删除（pending.go）
	hostHooks         // main.go 注入的宿主回调
}

func newApp(cfgPath string, paths core.Paths) *app {
	a := &app{
		cfgPath: cfgPath, paths: paths, page: pageOverview, started: time.Now(),
		mountTracker:   mountTracker{mounts: map[string]mountState{}},
		slideshowState: defaultSlideshowState(),
	}
	a.logList.FollowEnd = true
	a.run = func(cfg core.Config, rep core.Reporter) (core.Summary, error) {
		return core.RunPipeline(cfg, paths, rep, nil)
	}
	a.scanWallpapers = scanWallpapers
	a.statDir = func(p string) bool {
		st, err := os.Stat(p)
		return err == nil && st.IsDir()
	}
	cfg, err := core.LoadConfig(cfgPath)
	switch {
	case err == nil:
	case errors.Is(err, os.ErrNotExist):
		// 第一次运行：用默认值，有改动时自动保存
	default:
		// 坏文件先改名留着：下一次自动保存会用默认值写 config.json，不备份就丢了
		msg := "⚠️ 读取配置失败，已使用默认值: " + err.Error()
		if bak := core.BackupBadConfig(cfgPath); bak != "" {
			msg += "（原文件已另存为 " + filepath.Base(bak) + "）"
		}
		a.appendLog(msg)
	}
	a.setConfig(cfg)
	a.saved = a.buildConfig()
	a.loadUIState()
	a.remote = newRemoteServer(a, filepath.Join(filepath.Dir(cfgPath), "remote_devices.json"))
	return a
}

// setConfig 把配置载入界面状态。
func (a *app) setConfig(cfg core.Config) {
	a.cfg = cfg
	a.filter.dirs = &a.cfg.FilterAndSampleDirs
	a.sample.dirs = &a.cfg.SampleOnlyDirs
	a.filter.chosen.Clear()
	a.sample.chosen.Clear()
	a.prevDelete = cfg.DeleteDuringFilter
	a.prevDest = mountKey(cfg.DestDir)
	a.syncShadowFromConfig()
}

// commitState 同步依赖配置的派生状态、按需落盘并向手机遥控发布最新快照。
// view()（窗口可见）与 a.update / remote.onMain（后台或窗口隐藏）统一调用，
// 避免窗口隐藏时遥控修改设置或「不再选」名单未落盘。
func (a *app) commitState() {
	// 「删除不合格原图」被重新打开：恢复运行前的确认
	if a.cfg.DeleteDuringFilter && !a.prevDelete && a.skipConfirm {
		a.skipConfirm = false
		a.saveUIState()
	}
	a.prevDelete = a.cfg.DeleteDuringFilter
	if curDest := mountKey(a.cfg.DestDir); curDest != a.prevDest {
		if a.prevDest != "" {
			a.clearUndo()
		}
		a.prevDest = curDest
	}
	a.autosave()
	a.publishRemote()
	a.committed = true
}

func (a *app) allDirs() []string {
	return append(slices.Clone(a.cfg.FilterAndSampleDirs), a.cfg.SampleOnlyDirs...)
}

// dirCount 无分配返回已配置图库目录总数。
func (a *app) dirCount() int {
	return len(a.cfg.FilterAndSampleDirs) + len(a.cfg.SampleOnlyDirs)
}
