package main

import (
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/plugins/glass"
	"github.com/egoist/mygo/ui"
)

// previewKeys 处理预览里的键盘操作（快捷键在「快捷键」页可以改，见 shortcuts.go）。要在 Modal 里面调用：
// Modal 外面的 Shortcut 被弹层挡住收不到；删除确认框弹出时预览在它后面，这里同样收不到，回车 / Esc 归确认框。
// 回车不能当快捷键：弹层会把焦点放在按钮上，回车归那个按钮。
func (a *app) previewKeys(c *ui.Context, wall string, hasSrc, canDelete bool, step func(int)) {
	a.undoKey(c)
	if a.jumpKeys(c) {
		return
	}
	// 默认是空格 / ⇧空格翻页、A S D 整理（左手单手操作，按轻重从左到右），W / F / E 分别显示壁纸、显示原图、打开。
	// 移出、删除这类操作不吃按住不放的自动重复（once），免得一下子移出一串；
	// 命中任意快捷键时放弃正在输入的跳转编号。
	switch {
	case a.pressed(c, "prev", false), c.Shortcut(ui.Shift, ui.KeySpace):
		a.jumpBuf = ""
		step(-1)
	case a.pressed(c, "next", false), c.Shortcut(0, ui.KeySpace):
		a.jumpBuf = ""
		step(1)
	case a.pressed(c, "remove", true):
		a.jumpBuf = ""
		a.report(a.removeWallpaper(wall, false))
	case hasSrc && a.pressed(c, "exclude", true):
		a.jumpBuf = ""
		a.report(a.removeWallpaper(wall, true))
	case canDelete && a.pressed(c, "delete", true):
		a.jumpBuf = ""
		a.askDeleteOriginal(wall)
	case a.pressed(c, "open", true):
		a.jumpBuf = ""
		a.openPath(wall)
	case a.pressed(c, "reveal_wall", true):
		a.jumpBuf = ""
		a.revealPath(wall)
	case hasSrc && a.pressed(c, "reveal", true):
		a.jumpBuf = ""
		a.revealSource(a.wallSource(wall))
	}
}

// jumpKeys 处理输入编号跳转：数字键攒编号，回车跳过去，⌫ 删一位；Esc 放弃（不关预览）在 previewModal 里处理。
// 正在输入时别的快捷键照常用，按了就放弃输入的编号。返回 true 表示这一帧的按键被它用掉了。
func (a *app) jumpKeys(c *ui.Context) bool {
	for d := range 10 {
		if c.Shortcut(0, ui.Key0+ui.Key(d)) {
			if len(a.jumpBuf) < 6 && !(a.jumpBuf == "" && d == 0) {
				a.jumpBuf += strconv.Itoa(d)
			}
			return true
		}
	}
	if a.jumpBuf == "" {
		return false
	}
	switch {
	case c.Shortcut(0, ui.KeyEnter):
		n, _ := strconv.Atoi(a.jumpBuf)
		a.jumpBuf = ""
		if total := len(a.walls.all); n >= 1 && n <= total {
			a.previewIdx = n - 1
		} else {
			a.toast = fmt.Sprintf("第 %d 张不存在，共 %d 张", n, total)
		}
		return true
	case c.Shortcut(0, ui.KeyBackspace):
		a.jumpBuf = a.jumpBuf[:len(a.jumpBuf)-1]
		return true
	}
	return false
}

// glassKeyBtn 是沉浸式预览玻璃栏里的胶囊按钮：文字后面跟一个小 keycap。
func glassKeyBtn(c *ui.Context, label, key, tip string, fg ui.Color) ui.Element {
	white := ui.RGB(255, 255, 255)
	btn := ui.ButtonBase(c).Height(32).Padding(0, 11).Radius(16).Row().AlignItems(ui.Center).Gap(6).
		Label(label).Tooltip(tip).Cursor(ui.CursorPointer)
	bg := white.Alpha(0.11)
	if btn.Hovered() {
		bg = white.Alpha(0.22)
	}
	return btn.Background(bg).Children(func() {
		ui.Text(c, label).FontSize(12.5).TextColor(fg).SingleLine()
		if key != "" {
			ui.Text(c, key).FontSize(10.5).TextColor(fg.Alpha(0.75)).SingleLine().
				Padding(1, 5).Radius(5).Background(white.Alpha(0.12))
		}
	})
}

// glassIconBtn 是沉浸式预览里的圆形图标按钮（上一张 / 下一张 / 关闭）。
func glassIconBtn(c *ui.Context, icon *ui.SVG, label, tip string) ui.Element {
	white := ui.RGB(255, 255, 255)
	btn := ui.ButtonBase(c).Size(28, 28).Radius(14).Center().
		Label(label).Tooltip(tip).Cursor(ui.CursorPointer)
	if btn.Hovered() {
		btn.Background(white.Alpha(0.22))
	}
	return btn.Children(func() {
		ui.Icon(c, icon).FontSize(14).TextColor(white.Alpha(0.92))
	})
}

// 三种操作的说法要让人一眼看出动不动原图：「移出」只删壁纸文件夹里的那份，「删除原图」才动图库。
const (
	actRemove     = "移出壁纸文件夹"
	actExclude    = "移出并不再选它"
	actDelete     = "删除图库里的原图…"
	actRemoveTip  = "只删除壁纸文件夹里的这一份，图库里的原图保留，以后仍可能再次选中"
	actExcludeTip = "从壁纸文件夹移出并加入「不再选的图片」，图库原图保留，后续采样将跳过（可在「图库」页恢复）"
	actDeleteTip  = "从图库里删除原图，不可撤销，会记进删除记录"
)

// wallMenu 是缩略图的右键菜单（和大图预览里的按钮是同一组操作）。
func (a *app) wallMenu(m *ui.Menu, wall string) {
	src := a.wallSource(wall)
	canDelete := src != "" && !a.isSampleOnlySource(src)
	if m.Item("查看大图").Chosen() {
		a.openPreviewOf(wall)
	}
	if m.Item("从这张开始幻灯片").Chosen() {
		a.openSlideshowOf(wall)
	}
	if m.Item("用默认应用打开").Chosen() {
		a.openPath(wall)
	}
	if m.Item("在 Finder 中显示").Chosen() {
		a.revealPath(wall)
	}
	if src != "" && m.Item("在 Finder 中显示原图").Chosen() {
		a.revealSource(src)
	}
	m.Separator()
	if m.Item(actRemove + "（原图保留）").Chosen() {
		a.report(a.removeWallpaper(wall, false))
	}
	if src != "" {
		if m.Item(actExclude + "（原图保留）").Chosen() {
			a.report(a.removeWallpaper(wall, true))
		}
		if canDelete {
			m.Separator()
			if m.Item(actDelete).Danger().Chosen() {
				a.askDeleteOriginal(wall)
			}
		}
	}
}

func (a *app) askDeleteOriginal(wall string) {
	if !a.wallDeletable(wall) {
		return
	}
	a.pendingDelWall, a.confirmDelSrc = wall, true
}

// openPreviewOf 打开某张壁纸的大图；预览可以翻看壁纸文件夹里的全部图片，不只是缩略图里那几张。
func (a *app) openPreviewOf(wall string) {
	if i := slices.Index(a.walls.all, wall); i >= 0 {
		a.preview, a.previewIdx = true, i
	}
}

// pumpPreview 在后台解码预览要用的大图：先当前这张，再预取下一张、上一张、下下张，同一时间只解一张。
// 按住空格连续翻时，翻过去的不会再解（以前每翻一张就开一个解码，十几张几千万像素的图同时解，内存一下冲上去）；
// 顺着翻时下一张已经提前解好，翻过去直接是清楚的大图。离当前太远的大图丢掉，只留前后几张。
func (a *app) pumpPreview() {
	if (!a.preview && !a.slideOpen) || a.update == nil || len(a.walls.all) == 0 {
		return
	}
	var list []string
	var center int
	if a.slideOpen {
		center, list = a.slideIndex()
	} else {
		list, center = a.walls.all, a.previewIdx
	}
	if len(list) == 0 || center < 0 || center >= len(list) {
		return
	}
	keep := map[string]bool{}
	if prev := a.slidePrevPath(); prev != "" {
		keep[prev] = true
	}
	var todo []string
	for _, d := range []int{0, 1, -1, 2} {
		p := list[(center+d+len(list))%len(list)]
		keep[p] = true
		if _, done := a.big[p]; !done && !slices.Contains(todo, p) {
			todo = append(todo, p)
		}
	}
	for p := range a.big {
		if !keep[p] {
			delete(a.big, p)
		}
	}
	if a.bigBusy || len(todo) == 0 {
		return
	}
	p := todo[0]
	a.bigBusy = true
	go func() {
		img := loadScaled(p, previewWidth)
		a.update(func() {
			a.bigBusy = false
			if !a.preview && !a.slideOpen {
				return // 预览和幻灯片都关了，不留
			}
			if a.big == nil {
				a.big = map[string]*ui.Bitmap{}
			}
			a.big[p] = nil
			if img != nil {
				a.big[p] = ui.NewBitmap(img)
			}
		})
	}()
}

// previewBitmap 是预览要显示的图：大图解码好了用大图，否则先用缩略图顶着，都没有返回 nil。
func (a *app) previewBitmap(wall string) *ui.Bitmap {
	if bmp := a.big[wall]; bmp != nil {
		return bmp
	}
	if bmp := a.walls.thumbs[wall]; bmp != nil {
		return bmp
	}
	if wall != "" && wall == a.walls.heroPath {
		return a.walls.hero
	}
	if wall != "" && wall == a.walls.slidePath {
		return a.walls.slide
	}
	return nil
}

// wheelStep 让鼠标滚轮 / 触控板在预览里翻页：往下（或往右）是下一张。
// 滚轮一格翻一张；触控板的小位移攒够 wheelPage 才翻，手指离开后的惯性滚动不算，免得一下翻过好几张。
func (a *app) wheelStep(ev ui.InputEvent, step func(int)) bool {
	if ev.Kind != ui.InputScroll {
		return false
	}
	d := ev.DY
	if abs32(ev.DX) > abs32(d) {
		d = ev.DX
	}
	switch {
	case ev.Momentum:
	case !ev.Precise:
		if d != 0 {
			step(sign32(d))
		}
	default:
		// 停顿一会儿再滑算新的一下：上一下没攒够的不留到这一下
		if ev.Time.Sub(a.wheelAt) > 300*time.Millisecond {
			a.wheelAcc = 0
		}
		a.wheelAt = ev.Time
		a.wheelAcc += d
		if abs32(a.wheelAcc) >= wheelPage {
			step(sign32(a.wheelAcc))
			a.wheelAcc = 0
		}
	}
	return true // 预览里没有要滚动的东西，滚动都在这里接住
}

const (
	wheelPage     = 60 // 触控板滑多远（DIP）翻一张
	previewMargin = 48 // 预览弹层离窗口边缘至少这么远
)

func abs32(x float32) float32 { return max(x, -x) }

func sign32(x float32) int {
	if x < 0 {
		return -1
	}
	return 1
}

// fitBox 让预览框和图片同比例（不留黑边），并且不超过 maxW × maxH。
func fitBox(imgW, imgH int, maxW, maxH float32) (w, h float32) {
	ratio := float32(16.0 / 10)
	if imgW > 0 && imgH > 0 {
		ratio = float32(imgW) / float32(imgH)
	}
	w = min(maxW, maxH*ratio)
	return w, w / ratio
}

// previewModal 是沉浸式大图预览：无白框直接呈现壁纸，控制栏与页码浮于液态玻璃胶囊中。
func (a *app) previewModal(c *ui.Context) {
	w := &a.walls
	if a.preview && (a.previewIdx >= len(w.all) || a.running) {
		a.preview = false
	}
	step := func(d int) {
		if n := len(w.all); n > 0 {
			a.previewIdx = (a.previewIdx + d + n) % n
		}
	}
	if a.preview {
		a.pumpPreview()
	} else {
		a.jumpBuf, a.wheelAcc = "", 0
		if !a.slideOpen {
			a.big = nil // 关掉预览且没开幻灯片就把大图都放掉（每张几十 MB）
		}
	}
	vw, vh := c.Size()
	wasOpen := a.preview
	if a.preview && a.previewIdx < len(w.all) {
		wall := w.all[a.previewIdx]
		src := a.wallSource(wall)
		hasSrc := src != ""
		sampleOnly := hasSrc && a.isSampleOnlySource(src)
		canDelete := hasSrc && !sampleOnly
		bmp := a.previewBitmap(wall)
		var iw, ih int
		if bmp != nil {
			iw, ih = bmp.Size()
		}
		white := ui.RGB(255, 255, 255)
		coral := ui.Hex("#FF6961")
		warmAccent := ui.Hex("#FFB067")
		dragH := min(max(c.TitleBar().Height, 36), previewMargin)

		ui.Overlay(c, func() {
			back := ui.Box(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().
				Background(ui.RGBA(10, 10, 14, 0.78)).Modal()
			if back.Clicked() || back.OverlayShortcut(0, ui.KeyEscape) {
				a.preview = false
			}
			back.Children(func() {
				// 顶部保留与标题栏对齐的窗口拖拽区，不误触关闭预览也不丢失键盘焦点
				ui.Box(c).Absolute().Top(0).Left(0).Right(0).Height(dragH).DragWindow().KeepFocus()

				a.previewKeys(c, wall, hasSrc, canDelete, step)
				// 沉浸式无白框布局：图片占比更大，底部液态玻璃操作栏约占 116pt
				maxW := max(vw-2*previewMargin, 240)
				maxH := max(vh-2*previewMargin-124, 140)
				boxW, boxH := fitBox(iw, ih, maxW, maxH)
				barW := min(max(boxW, 760), maxW)

				dlg := ui.Column(c).Role(ui.RoleDialog).Label("壁纸预览").Gap(14).AlignItems(ui.Center).
					HandleInput(func(ev ui.InputEvent) bool { return a.wheelStep(ev, step) })
				_ = dlg.Clicked() // 拦住预览主体内空白处点击，避免穿透到遮罩误关闭
				dlg.Children(func() {
					// 1. 无白框壁纸画布 + 右上角悬浮页码/翻页玻璃胶囊
					//    焦点放在图片上而不是第一个按钮上：按钮有焦点时空格 / 回车会按下它，翻页的空格就不灵了
					box := ui.Box(c).Size(boxW, boxH).Radius(14).Clip().
						Shadow(0, 20, 56, 0, ui.RGBA(0, 0, 0, 0.50)).
						Label("预览图片").Focusable().FocusRing(false).AutoFocus()
					if bmp == nil {
						msg := "正在载入…"
						if _, tried := a.big[wall]; tried {
							msg = "无法读取这张图片"
						}
						box.Background(ui.RGBA(255, 255, 255, 0.08)).Center().Children(func() {
							ui.Text(c, msg).FontSize(12.5).TextColor(white.Alpha(0.75))
						})
					} else {
						box.Children(func() {
							ui.Image(c, bmp).Absolute().Top(0).Left(0).Right(0).Bottom(0).Fit(ui.Cover)
						})
					}
					box.Children(func() {
						ui.Row(c).Absolute().Top(12).Right(12).Gap(4).AlignItems(ui.Center).
							Padding(4, 6).Radius(18).
							Material(glass.Glass{Style: glass.Clear, Tint: ui.RGBA(0, 0, 0, 0.34)}).Children(func() {
							glassIconBtn(c, iconChevronLeft, "上一张", withKey("上一张", a.keyLabel("prev"))+"，⇧空格也行").OnClick(func() { step(-1) })
							if a.jumpBuf != "" {
								ui.Text(c, fmt.Sprintf("跳到第 %s 张 ↩", a.jumpBuf)).FontSize(12).Bold().TextColor(warmAccent).
									Padding(0, 6).SingleLine().Tooltip("回车跳过去，⌫ 删一位，Esc 放弃")
							} else {
								ui.Text(c, fmt.Sprintf("%d / %d", a.previewIdx+1, len(w.all))).FontSize(12).TextColor(white.Alpha(0.92)).
									Padding(0, 6).SingleLine().Tooltip("直接输入编号再按回车可以跳到那一张")
							}
							glassIconBtn(c, iconChevronRight, "下一张", withKey("下一张", a.keyLabel("next"))+"，空格也行").OnClick(func() { step(1) })
							ui.Box(c).Size(1, 14).Background(white.Alpha(0.22)).Margin(0, 2)
							glassIconBtn(c, iconX, "关闭预览", "关闭预览（Esc）").OnClick(func() { a.preview = false })
						})
					})

					// 2. 底部悬浮液态玻璃控制栏：浮在暗化页面之上，用 Regular 磨砂玻璃柔化下层文字，保持前景按钮高对比
					ui.Column(c).Width(barW).Gap(10).Padding(12, 16).Radius(22).
						Material(glass.Glass{Tint: ui.RGBA(18, 18, 24, 0.62)}).Children(func() {
						ui.Row(c).AlignSelf(ui.Stretch).Gap(12).AlignItems(ui.Center).Children(func() {
							ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Gap(2).Children(func() {
								ui.Text(c, filepath.Base(wall)).FontSize(13.5).Bold().TextColor(white).SingleLine()
								sub := "原图：无记录（由旧版本更换）"
								if src != "" {
									sub = "原图：" + tildify(src)
								}
								ui.Text(c, sub).FontSize(11.5).TextColor(white.Alpha(0.68)).SingleLine().Tooltip(src)
							})
							note := "「移出」不删除原图，可按 ⌘Z 撤销；「删除图库里的原图」不可撤销。"
							if !hasSrc {
								note = "这张由旧版本更换，找不到对应的原图，无法删除，只能移出（⌘Z 可以撤销）。"
							} else if sampleOnly {
								note = "这张来自仅采样目录，不可删除原图，只能移出或不再选（⌘Z 可撤销移出）。"
							}
							ui.Text(c, note).FontSize(11.5).TextColor(white.Alpha(0.62)).SingleLine().Shrink(1)
							ui.Icon(c, iconInfo).FontSize(13.5).TextColor(white.Alpha(0.70)).Label("键盘用法").Tooltip(
								"「移出」只删除壁纸文件夹里的这一份，图库里的原图保留；「不再选它」还会让以后的采样跳过它。\n" + a.previewKeyHint())
						})

						ui.Row(c).AlignSelf(ui.Stretch).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
							glassKeyBtn(c, "打开", a.keyLabel("open"), withKey("用默认应用打开", a.keyLabel("open")), white).OnClick(func() { a.openPath(wall) })
							glassKeyBtn(c, "显示壁纸", a.keyLabel("reveal_wall"), withKey("在 Finder 中显示这张壁纸（在壁纸文件夹里选中它）", a.keyLabel("reveal_wall")), white).OnClick(func() { a.revealPath(wall) })
							if src != "" {
								glassKeyBtn(c, "显示原图", a.keyLabel("reveal"), withKey("在 Finder 中显示原图（在图库里选中它）", a.keyLabel("reveal")), white).OnClick(func() { a.revealSource(src) })
							}
							ui.Spacer(c)
							glassKeyBtn(c, actRemove, a.keyLabel("remove"), actRemoveTip, white).OnClick(func() { a.report(a.removeWallpaper(wall, false)) })
							if hasSrc {
								glassKeyBtn(c, actExclude, a.keyLabel("exclude"), actExcludeTip, white).OnClick(func() { a.report(a.removeWallpaper(wall, true)) })
							}
							if canDelete {
								glassKeyBtn(c, actDelete, a.keyLabel("delete"), actDeleteTip, coral).OnClick(func() { a.askDeleteOriginal(wall) })
							}
						})
					})
				})
			})
		})
	}
	// 正在输入编号时按 Esc：弹层自己的 Esc 先于里面的快捷键生效，会把预览关掉；这里改成只放弃编号
	if wasOpen && !a.preview && a.jumpBuf != "" {
		a.jumpBuf = ""
		if len(a.walls.all) > 0 {
			a.preview = true
		}
	}

	// 删除原图前确认
	if a.confirmDelSrc {
		src := a.wallSource(a.pendingDelWall)
		msg := fmt.Sprintf("会从图库里删除原图 %s，并移出壁纸文件夹。删除不可撤销，会记进删除记录。", tildify(src))
		if ui.AlertDialog(c, &a.confirmDelSrc, "删除图库里的这张原图？", msg, "取消", "删除原图") == 1 {
			a.deleteOriginalAsync(a.pendingDelWall)
		}
	}
}

// previewKeyHint 是预览底部那句键盘说明，跟着自定义的快捷键变。
func (a *app) previewKeyHint() string {
	nav := strings.TrimSpace(a.keyLabel("prev") + " " + a.keyLabel("next"))
	hint := "按钮上标着快捷键（可以在「快捷键」页修改）；"
	if nav != "" {
		hint += nav + " 或 空格 / ⇧空格 切换图片，"
	} else {
		hint += "空格 / ⇧空格 切换图片，"
	}
	if d := a.keyLabel("delete"); d != "" {
		hint += d + " 后按回车确认删除，"
	}
	return hint + "输入编号按回车跳转，⌘Z 撤销移出，Esc 关闭。"
}
