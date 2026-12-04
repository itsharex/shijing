package main

import (
	"fmt"

	"desktop/core"

	"github.com/egoist/mygo/plugins/glass"
	"github.com/egoist/mygo/ui"
)

func (a *app) view(c *ui.Context) {
	if !a.initialized {
		a.initialized = true
		a.checkMounts()
	}
	if !a.preview && !a.slideOpen {
		a.undoKey(c) // 预览开着时由 previewKeys 接
	}
	if a.scanWallpapers != nil && !a.walls.loading &&
		(a.walls.dir != core.ExpandUser(a.cfg.DestDir) || a.wallsGen != a.wallsLoadedGen) {
		a.loadWallpapers()
	}
	if a.toast != "" {
		c.Toast(a.toast)
		a.toast = ""
	}
	if a.page != a.prevPage {
		closeHelpPopovers() // 说明气泡不跟着换页
		if a.prevPage == pageWalls {
			// 切离壁纸页后释放其内存缩略图（磁盘缓存仍在，切回时几毫秒重读）
			a.walls.browse = nil
			a.walls.browsing = false
			a.walls.browseSeq++
		}
		if a.page == pageDeleted || a.page == pageLibrary {
			// 切到删除记录或图库页时立刻刷新删除日志缓存，不受短 TTL 延迟影响
			a.invalidateDeleteCache()
		}
		a.prevPage = a.page
	}
	t := applyTheme(c)
	vibrant := c.Vibrancy()
	glassSide := a.liquidGlassSidebar
	switch {
	case glassSide:
		c.Root().Background(pageBg(t))
	case vibrant:
		c.Root().Background(ui.Transparent)
	}

	ui.Row(c).Fill().AlignItems(ui.Stretch).Children(func() {
		if glassSide {
			side := ui.Themed(c, sidebarGlassTheme(t)).Width(sidebarWidth).Shrink(0).
				Margin(sidebarInset, 0, sidebarInset, sidebarInset).
				Radius(sidebarGlassRadius).Clip()
			if !a.slideOpen {
				side.Material(glass.Glass{Native: true})
				if t.Dark {
					side.Shadow(0, 4, 16, 0, ui.RGBA(0, 0, 0, 0.30))
				} else {
					side.Shadow(0, 2, 12, 0, ui.RGBA(0, 0, 0, 0.08))
				}
			} else {
				side.Background(sidebarBg(t))
			}
			side.Children(func() { a.sidebar(c, true) })
		} else {
			side := ui.Column(c).Width(sidebarWidth).Shrink(0)
			if !vibrant {
				side.Background(sidebarBg(t))
			}
			side.Children(func() { a.sidebar(c, vibrant) })
			ui.Box(c).Width(1).Background(hairline(t))
		}

		ui.Column(c).Grow(1).MinWidth(0).Background(pageBg(t)).Children(func() {
			// 隐藏标题栏后，内容区顶部这一条用来拖动窗口；
			// macOS 26 / 27 的 NSToolbar 会把 TitleBar().Height 报成 66，悬浮侧边栏模式下收紧到 36 保持标题区紧凑。
			topDrag := max(c.TitleBar().Height, 24)
			if glassSide {
				if c.TitleBar().Height > 0 {
					topDrag = 36
				} else {
					topDrag = 24
				}
			}
			ui.Box(c).Height(topDrag).Shrink(0).DragWindow()
			sc := ui.Scroll(c).Grow(1)
			a.viewH, a.viewW = sc.LayoutBounds().H, sc.LayoutBounds().W
			sc.Children(func() {
				col := ui.Column(c).Padding(0, 36, 32, 36).Gap(22)
				// 概览页铺满窗口，缩略图跟着变多；设置类页面窗口宽时分两栏，窄时单栏（表单太宽不好读）
				// 其余页面有最大宽度，窗口更宽时居中放（单栏、两栏都一样）
				switch {
				case a.page == pageOverview || a.page == pageWalls:
				case a.twoCol() && a.page != pageAbout: // 关于页内容少，铺宽了显得空，始终单栏
					col.Width(min(max(a.viewW, 1), twoColMax)).AlignSelf(ui.Center)
				default:
					col.Width(min(max(a.viewW, 1), contentMax)).AlignSelf(ui.Center)
				}
				a.pageH = col.LayoutBounds().H
				if a.page != pageKeys && a.recording != "" {
					a.stopRecording() // 录制未完成时切换页面
				}
				if a.page != pageWalls && a.wallSelecting {
					a.endWallSelection() // 选择未完成时切换页面
				}
				col.Children(func() {
					switch a.page {
					case pageWalls:
						a.wallsPage(c)
					case pageLibrary:
						a.libraryPage(c)
					case pageSettings:
						a.settingsPage(c)
					case pageKeys:
						a.keysPage(c)
					case pageDeleted:
						a.deletedPage(c)
					case pageAbout:
						a.aboutPage(c)
					default:
						a.overviewPage(c)
					}
				})
				// 预览是全局的：概览的缩略图、横幅，壁纸页的格子都能打开它
				a.previewModal(c)
			})
		})
	})
	a.pairModal(c)
	a.qrPairModal(c)
	a.renameModal(c)
	a.slideshowOverlay(c)
	a.commitState()
}

func sidebarBg(t *ui.Theme) ui.Color {
	if t.Dark {
		return ui.Hex("#232228")
	}
	return ui.Hex("#ECEBF1")
}

// ── 侧边栏 ────────────────────────────────────────────────────────────────

// sidebarTopSpace 返回侧边栏顶部给红绿灯按钮预留的拖拽区高度。
// macOS 26 / 27 上红绿灯底边在窗口 y=33（即悬浮侧边栏内部 y=23），预留 38 让品牌区紧贴红绿灯下方；
// 全屏隐藏红绿灯后收紧为常规顶部留白。
func (a *app) sidebarTopSpace(c *ui.Context) float32 {
	if !a.liquidGlassSidebar {
		return titleBarHeight
	}
	if c.TitleBar().Height == 0 && a.isFullScreen != nil && a.isFullScreen() {
		return 16
	}
	return 38
}

func (a *app) sidebar(c *ui.Context, vibrant bool) {
	t := c.Theme()
	ui.Box(c).Height(a.sidebarTopSpace(c)).Shrink(0).DragWindow()
	listPad := []float32{0, 8}
	if a.liquidGlassSidebar {
		listPad = []float32{0, 10, 10, 10}
	}
	ui.Row(c).Gap(10).AlignItems(ui.Center).Padding(0, 18, 14, 18).DragWindow().Children(func() {
		if appIcon != nil {
			ui.Image(c, appIcon).Size(34, 34)
		}
		ui.Column(c).Gap(1).Children(func() {
			ui.Text(c, appName).FontSize(16).Bold()
			ui.Text(c, "壁纸采样").FontSize(11).TextColor(t.TextMuted)
		})
	})

	list := ui.Sidebar(c, &a.page, func() {
		ui.SidebarItem(c, pageOverview, iconHome, "概览")
		ui.SidebarItem(c, pageWalls, iconGrid, "壁纸").Children(func() {
			if n := len(a.walls.all); n > 0 {
				ui.Badge(c, fmt.Sprint(n))
			}
		})
		ui.SidebarItem(c, pageLibrary, iconFolder, "图库").Children(func() {
			if n := a.unmountedCount(); n > 0 {
				ui.Badge(c, fmt.Sprintf("%d 未挂载", n)).Background(t.Warning).TextColor(ui.RGB(255, 255, 255))
			} else {
				ui.Badge(c, fmt.Sprint(len(a.allDirs())))
			}
		})
		ui.SidebarItem(c, pageSettings, iconSliders, "设置")
		ui.SidebarItem(c, pageDeleted, iconTrash, "删除记录").Children(func() {
			if n := len(a.deleteRecords()); n > 0 {
				ui.Badge(c, humanCount(n))
			}
		})
		ui.SidebarItem(c, pageKeys, iconKeyboard, "快捷键")
		ui.SidebarItem(c, pageAbout, iconInfo, "关于")
	}).Grow(1).Padding(listPad...).Label("页面")
	list.Background(ui.Transparent)

	// 设置是自动保存的（设置页标题下写着），平时不占地方；只在保存失败时提示
	if a.saveErr != "" {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Padding(10, 20, 14, 20).Children(func() {
			ui.Icon(c, iconAlert).FontSize(12).TextColor(t.Danger)
			ui.Text(c, "保存失败："+a.saveErr).FontSize(11).TextColor(t.Danger).Wrap()
		})
	}
}
