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
		if c.Shortcut(ui.Super|ui.Alt, ui.KeyS) {
			a.toggleSidebar()
		}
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
	// 幻灯片是纯黑不透明全窗口层：打开时直接跳过底下完全被遮挡的侧边栏、毛玻璃和页面树，避免无谓的布局与 GPU 合成
	if a.slideOpen {
		c.Root().Background(ui.RGB(0, 0, 0))
		if a.slideshowOverlay(c) {
			if !a.slideOpen {
				// 本帧中由按钮回调关闭了幻灯片，立刻排下一帧恢复主界面
				c.AnimationFrame()
			}
			a.commitState()
			return
		}
	}
	vibrant := c.Vibrancy()
	glassSide := a.liquidGlassSidebar
	if a.sidebarCollapsed {
		c.Root().Background(pageBg(t))
		ui.Box(c).Fill().Background(pageBg(t)).Children(func() {
			a.topBackdrop(c, t)
			const topDrag = float32(60)
			const topPad = topDrag + 6
			// 滚动容器同样用 Absolute() 叠在 topBackdrop 之上：MyGo 中所有 Absolute 子元素都在普通流之上绘制，
			// 若 sc 不用 Absolute 包裹，Height(112) 的 topBackdrop 会盖在页面顶部标题之上。
			ui.Box(c).Absolute().Top(0).Left(0).Right(0).Bottom(0).Children(func() {
				sc := ui.Scroll(c).Fill().ScrollbarInsets(topDrag, 0, 0)
				a.viewH, a.viewW = sc.LayoutBounds().H-topPad, sc.LayoutBounds().W
				sc.Children(func() {
					col := ui.Column(c).Padding(topPad, 36, 32, 36).Gap(22)
					a.pageColumn(c, col)
				})
				// 顶部悬浮导航底边在 y=50，软渐隐覆盖 y=0..60（高出胶囊 10pt），未滚动时不压到 y=66 起步的页面标题
				ui.Box(c).Absolute().Top(0).Left(0).Right(0).Height(topDrag).PassThrough().
					Material(glass.ScrollEdge{Background: pageBg(t)})
				ui.Box(c).Absolute().Top(0).Left(0).Right(0).Height(topDrag).DragWindow()
			})
			a.floatingTopNav(c)
		})
	} else if glassSide {
		c.Root().Background(pageBg(t))
		ui.Box(c).Fill().Background(pageBg(t)).Children(func() {
			// 1. 背景延伸层（模拟 Apple backgroundExtensionEffect）：
			//    将当前壁纸柔和放大、高斯模糊并向右渐变融入 pageBg，使悬浮在上的液态玻璃侧边栏透出当前壁纸氛围色调。
			a.sidebarBackdrop(c, t)

			// 2. 右侧内容区：滚动内容自然滑到顶部拖拽条下方，配合 macOS 26 / 27 Scroll Edge 柔和渐隐
			topDrag := float32(24)
			if c.TitleBar().Height > 0 {
				topDrag = 36
			}
			topPad := topDrag + 6
			ui.Box(c).Absolute().Top(0).Left(sidebarWidth + sidebarInset).Right(0).Bottom(0).Children(func() {
				sc := ui.Scroll(c).Fill().ScrollbarInsets(topDrag, 0, 0)
				a.viewH, a.viewW = sc.LayoutBounds().H-topPad, sc.LayoutBounds().W
				sc.Children(func() {
					col := ui.Column(c).Padding(topPad, 36, 32, 36).Gap(22)
					a.pageColumn(c, col)
				})
				ui.Box(c).Absolute().Top(0).Left(0).Right(0).Height(topDrag + 4).PassThrough().
					Material(glass.ScrollEdge{Background: pageBg(t)})
				ui.Box(c).Absolute().Top(0).Left(0).Right(0).Height(topDrag).DragWindow()
			})

			// 3. 悬浮液态玻璃侧边栏：浮在延伸背景与内容层之上，依赖光学折射边缘与 1px 高光细边建立层次，不叠人工投影
			ui.Themed(c, sidebarGlassTheme(t)).Absolute().
				Top(sidebarInset).Bottom(sidebarInset).Left(sidebarInset).Width(sidebarWidth).
				Radius(sidebarGlassRadius).Clip().
				Material(glass.Glass{Clarity: 0.35}).Children(func() {
				a.glassSidebar(c)
			})
		})
	} else {
		if vibrant {
			c.Root().Background(ui.Transparent)
		}
		ui.Row(c).Fill().AlignItems(ui.Stretch).Children(func() {
			side := ui.Column(c).Width(sidebarWidth).Shrink(0)
			if !vibrant {
				side.Background(sidebarBg(t))
			}
			side.Children(func() { a.sidebar(c, vibrant) })
			ui.Box(c).Width(1).Background(hairline(t))

			ui.Column(c).Grow(1).MinWidth(0).Background(pageBg(t)).Children(func() {
				topDrag := max(c.TitleBar().Height, 24)
				ui.Box(c).Height(topDrag).Shrink(0).DragWindow()
				sc := ui.Scroll(c).Grow(1)
				a.viewH, a.viewW = sc.LayoutBounds().H, sc.LayoutBounds().W
				sc.Children(func() {
					col := ui.Column(c).Padding(0, 36, 32, 36).Gap(22)
					a.pageColumn(c, col)
				})
			})
		})
	}
	// 预览是全局的：概览的缩略图、横幅，壁纸页的格子都能打开它
	a.previewModal(c)
	a.pairModal(c)
	a.qrPairModal(c)
	a.renameModal(c)
	// 若本帧在主界面内刚点开了幻灯片，立即叠加绘制，后续帧由顶部快路径独占渲染
	if a.slideOpen {
		a.slideshowOverlay(c)
	}
	a.commitState()
}

func (a *app) pageColumn(c *ui.Context, col ui.Element) {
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
}

// sidebarBackdrop 在悬浮液态玻璃侧边栏下方铺一层柔和延伸背景，模拟 macOS 26 / 27 的 backgroundExtensionEffect。
// 使用后台一次性预模糊的低分辨率位图（shownHeroBlur），避免每帧在 Metal 后端执行离屏 glass.Blur。
func (a *app) sidebarBackdrop(c *ui.Context, t *ui.Theme) {
	bg := pageBg(t)
	bandW := float32(sidebarWidth + sidebarInset*2 + 96)
	blurBmp := a.walls.shownHeroBlur()
	ui.Box(c).Absolute().Top(0).Left(0).Bottom(0).Width(bandW).Clip().PassThrough().Children(func() {
		if blurBmp != nil {
			alpha := float32(0.32)
			if t.Dark {
				alpha = 0.42
			}
			ui.Image(c, blurBmp).Absolute().Top(0).Left(0).Right(0).Bottom(0).Fit(ui.Cover).Opacity(alpha)
		} else {
			tint := t.Accent.Alpha(0.10)
			if t.Dark {
				tint = t.Accent.Alpha(0.16)
			}
			ui.Box(c).Absolute().Top(0).Left(0).Right(0).Bottom(0).LinearGradient(ui.LinearGradient{
				Angle: 160,
				Stops: []ui.GradientStop{
					{Color: tint, At: 0},
					{Color: ui.Transparent, At: 0.75},
				},
			})
		}
		// 向右平滑过渡到 pageBg，消除延伸层右边缘边界感
		leftFade := float32(0.18)
		if t.Dark {
			leftFade = 0.08
		}
		ui.Box(c).Absolute().Top(0).Left(0).Right(0).Bottom(0).LinearGradient(ui.LinearGradient{
			Angle: 90,
			Stops: []ui.GradientStop{
				{Color: bg.Alpha(leftFade), At: 0},
				{Color: bg.Alpha(0.42), At: 0.58},
				{Color: bg, At: 1},
			},
		})
	})
}

func sidebarBg(t *ui.Theme) ui.Color {
	if t.Dark {
		return ui.Hex("#232228")
	}
	return ui.Hex("#ECEBF1")
}

// ── 侧边栏 ────────────────────────────────────────────────────────────────

// sidebarTopSpace 返回侧边栏顶部给红绿灯按钮预留的拖拽区高度。
// macOS 26 / 27 上红绿灯底边在窗口 y=33（即悬浮侧边栏内部 y=23），预留 44 给红绿灯留出呼吸感；
// 全屏隐藏红绿灯后收紧为常规顶部留白。
func (a *app) sidebarTopSpace(c *ui.Context) float32 {
	if !a.liquidGlassSidebar {
		return titleBarHeight
	}
	if c.TitleBar().Height == 0 && a.isFullScreen != nil && a.isFullScreen() {
		return 16
	}
	return 44
}

type navEntry struct {
	id    string
	icon  *ui.SVG
	label string
	badge func()
}

func (a *app) navEntries(c *ui.Context, t *ui.Theme) []navEntry {
	return []navEntry{
		{pageOverview, iconHome, "概览", nil},
		{pageWalls, iconGrid, "壁纸", func() {
			if n := len(a.walls.all); n > 0 {
				ui.Badge(c, fmt.Sprint(n))
			}
		}},
		{pageLibrary, iconFolder, "图库", func() {
			if n := a.unmountedCount(); n > 0 {
				ui.Badge(c, fmt.Sprintf("%d 未挂载", n)).Background(t.Warning).TextColor(ui.RGB(255, 255, 255))
			} else {
				ui.Badge(c, fmt.Sprint(a.dirCount()))
			}
		}},
		{pageSettings, iconSliders, "设置", nil},
		{pageDeleted, iconTrash, "删除记录", func() {
			if n := len(a.deleteRecords()); n > 0 {
				ui.Badge(c, humanCount(n))
			}
		}},
		{pageKeys, iconKeyboard, "快捷键", nil},
		{pageAbout, iconInfo, "关于", nil},
	}
}

// toggleSidebar 切换侧边栏展开 / 折叠，并持久化到 ui_state.json。
func (a *app) toggleSidebar() {
	a.sidebarCollapsed = !a.sidebarCollapsed
	a.saveUIState()
}

// topBackdrop 在折叠态顶部悬浮液态玻璃导航条后方铺一层柔和的壁纸延伸色晕，向下平滑融入 pageBg。
func (a *app) topBackdrop(c *ui.Context, t *ui.Theme) {
	bg := pageBg(t)
	blurBmp := a.walls.shownHeroBlur()
	ui.Box(c).Absolute().Top(0).Left(0).Right(0).Height(112).Clip().PassThrough().Children(func() {
		if blurBmp != nil {
			alpha := float32(0.24)
			if t.Dark {
				alpha = 0.34
			}
			ui.Image(c, blurBmp).Absolute().Top(0).Left(0).Right(0).Bottom(0).Fit(ui.Cover).Opacity(alpha)
		}
		topFade := float32(0.24)
		if t.Dark {
			topFade = 0.14
		}
		ui.Box(c).Absolute().Top(0).Left(0).Right(0).Bottom(0).LinearGradient(ui.LinearGradient{
			Angle: 180,
			Stops: []ui.GradientStop{
				{Color: bg.Alpha(topFade), At: 0},
				{Color: bg.Alpha(0.65), At: 0.55},
				{Color: bg, At: 1},
			},
		})
	})
}

// floatingTopNav 是侧边栏折叠后浮在界面顶部的液态玻璃图标导航胶囊：
// 左侧为展开侧边栏按钮，右侧为全部页面图标（悬停显示提示，图库有未挂载目录时右上角显示琥珀色提醒点）。
func (a *app) floatingTopNav(c *ui.Context) {
	t := c.Theme()
	activeWin := c.WindowActive()
	entries := a.navEntries(c, t)
	ui.Row(c).Absolute().Top(10).Left(0).Right(0).Justify(ui.Center).PassThrough().Children(func() {
		bar := ui.Themed(c, sidebarGlassTheme(t)).Row().AlignItems(ui.Center).Gap(4).
			Padding(4, 8).Radius(20).
			Material(glass.Glass{Clarity: 0.25})
		_ = bar.Clicked() // 拦住悬浮条空白处点击，避免穿透到下方拖拽条或页面内容
		bar.Children(func() {
			gt := c.Theme()
			expand := ui.ButtonBase(c).Size(32, 32).Radius(16).Center().
				Label("展开侧边栏").Tooltip("展开侧边栏（⌥⌘S）").Cursor(ui.CursorPointer)
			if expand.Hovered() {
				expand.Background(gt.SurfaceHover)
			}
			expand.Children(func() {
				ui.Icon(c, iconPanelLeft).FontSize(15).TextColor(gt.TextMuted)
			})
			if expand.Clicked() {
				a.toggleSidebar()
			}
			ui.Box(c).Size(1, 16).Background(hairline(t)).Margin(0, 3)

			for _, it := range entries {
				selected := a.page == it.id
				btn := ui.ButtonBase(c).Key(it.id).Size(36, 32).Radius(16).Center().
					Label(it.label).Tooltip(it.label).Cursor(ui.CursorPointer)
				var bg ui.Color
				iconColor := gt.TextMuted
				switch {
				case selected && activeWin:
					if t.Dark {
						bg = t.Accent.Alpha(0.26)
					} else {
						bg = t.Accent.Alpha(0.15)
					}
					iconColor = t.Accent
				case selected:
					bg = gt.SurfacePressed
					iconColor = gt.Text
				case btn.Hovered():
					bg = gt.SurfaceHover
					iconColor = gt.Text
				}
				if bg.A > 0 {
					btn.Background(bg)
				}
				if btn.Clicked() {
					a.page = it.id
				}
				btn.Children(func() {
					ui.Icon(c, it.icon).FontSize(15.5).TextColor(iconColor)
					if it.id == pageLibrary && a.unmountedCount() > 0 {
						ui.Box(c).Absolute().Top(5).Right(6).Size(6, 6).Radius(3).Background(t.Warning)
					}
				})
			}
		})
	})
}

// glassSidebar 是 macOS 26 / 27 液态玻璃侧边栏：红绿灯下方精简为轻量分区标题与通透胶囊导航项，
// 选中态使用柔和半透明着色胶囊 + 强调色图标，未选中项采用克制单色图标。
func (a *app) glassSidebar(c *ui.Context) {
	t := c.Theme()
	ui.Box(c).Height(a.sidebarTopSpace(c)).Shrink(0).DragWindow()
	ui.Row(c).Padding(0, 10, 8, 14).AlignItems(ui.Center).DragWindow().Children(func() {
		ui.Text(c, appName).FontSize(12).Bold().TextColor(t.TextMuted).Grow(1).SingleLine()
		collapse := ui.ButtonBase(c).Size(26, 26).Radius(8).Center().
			Label("收起侧边栏").Tooltip("收起侧边栏（⌥⌘S）").Cursor(ui.CursorPointer)
		if collapse.Hovered() {
			collapse.Background(t.SurfaceHover)
		}
		collapse.Children(func() {
			ui.Icon(c, iconPanelLeft).FontSize(14).TextColor(t.TextMuted)
		})
		if collapse.Clicked() {
			a.toggleSidebar()
		}
	})
	entries := a.navEntries(c, t)
	activeWin := c.WindowActive()
	ui.Scroll(c).Grow(1).Padding(0, 6, 10, 6).Gap(2).Role(ui.RoleTree).Label("页面").Children(func() {
		for _, it := range entries {
			selected := a.page == it.id
			row := ui.ButtonBase(c).Key(it.id).Row().AlignItems(ui.Center).Gap(9).
				Padding(7, 10).Radius(t.Radius).Shrink(0).Role(ui.RoleTreeItem).
				Cursor(ui.CursorPointer)
			var bg ui.Color
			iconColor := t.TextMuted
			textColor := t.Text
			switch {
			case selected && activeWin:
				if t.Dark {
					bg = t.Accent.Alpha(0.24)
				} else {
					bg = t.Accent.Alpha(0.14)
				}
				iconColor = t.Accent
			case selected:
				bg = t.SurfacePressed
				iconColor = t.Text
			case row.Hovered():
				bg = t.SurfaceHover
				iconColor = t.Text
			}
			if bg.A > 0 {
				row.Background(bg)
			}
			if row.Clicked() {
				a.page = it.id
			}
			row.Children(func() {
				ui.Icon(c, it.icon).FontSize(15.5).TextColor(iconColor)
				lbl := ui.Text(c, it.label).FontSize(13.5).TextColor(textColor).Grow(1).SingleLine()
				if selected {
					lbl.Bold()
				}
				if it.badge != nil {
					it.badge()
				}
			})
		}
	})

	if a.saveErr != "" {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Padding(10, 14, 14, 14).Children(func() {
			ui.Icon(c, iconAlert).FontSize(12).TextColor(t.Danger)
			ui.Text(c, "保存失败："+a.saveErr).FontSize(11).TextColor(t.Danger).Wrap()
		})
	}
}

func (a *app) sidebar(c *ui.Context, vibrant bool) {
	t := c.Theme()
	ui.Box(c).Height(a.sidebarTopSpace(c)).Shrink(0).DragWindow()
	listPad := []float32{0, 8}
	if a.liquidGlassSidebar {
		listPad = []float32{0, 10, 10, 10}
	}
	ui.Row(c).Gap(10).AlignItems(ui.Center).Padding(0, 14, 14, 18).DragWindow().Children(func() {
		if appIcon != nil {
			ui.Image(c, appIcon).Size(34, 34)
		}
		ui.Column(c).Gap(1).Grow(1).Children(func() {
			ui.Text(c, appName).FontSize(16).Bold()
			ui.Text(c, "壁纸采样").FontSize(11).TextColor(t.TextMuted)
		})
		collapse := ui.ButtonBase(c).Size(26, 26).Radius(7).Center().
			Label("收起侧边栏").Tooltip("收起侧边栏（⌥⌘S）").Cursor(ui.CursorPointer)
		if collapse.Hovered() {
			collapse.Background(t.SurfaceHover)
		}
		collapse.Children(func() {
			ui.Icon(c, iconPanelLeft).FontSize(14).TextColor(t.TextMuted)
		})
		if collapse.Clicked() {
			a.toggleSidebar()
		}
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
				ui.Badge(c, fmt.Sprint(a.dirCount()))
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
