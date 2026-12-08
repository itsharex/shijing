package main

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/egoist/mygo/plugins/glass"
	"github.com/egoist/mygo/ui"
)

// 壁纸页：「壁纸」文件夹里的全部图片，可以按文件名搜索、按原图目录筛选，和手机上的「全部壁纸」页对齐。
// 点一张看大图，右键是同一组整理操作；点「选择」进入多选，可以一次移出 / 不再选一批。
// 网格用 GridView（只构建看得见的行），几百张也不至于每帧把所有格子都排一遍。
const (
	browseThumbWidth = 240 // 壁纸页缩略图的宽度（像素）：格子最窄 168 DIP，够看又不占太多内存
	browseMinCol     = 168 // 一格最窄多宽（DIP），据此算列数
	browseBatch      = 48  // 每次后台解码几张（覆盖可视区及其上下缓冲）
	browseMaxCached  = 240 // 壁纸页内存中最多常驻的缩略图张数，超出时淘汰视口外条目
)

// wallsBrowserState 集中管理当前壁纸文件夹、壁纸浏览页筛选/多选状态与视口排版尺寸。
type wallsBrowserState struct {
	walls          wallpapers      // 当前壁纸文件夹的缩略图
	wallQuery      string          // 壁纸页的搜索词（按文件名）
	wallFolder     string          // 壁纸页筛选的原图目录，"" 表示全部
	wallSelecting  bool            // 壁纸页在选择模式：点格子是勾选，不是看大图
	wallSel        map[string]bool // 壁纸页勾选的壁纸
	wallGrid       ui.GridState    // 壁纸页网格的滚动位置：GridView 只建看得见的行
	wallHeadH      float32         // 壁纸页头部（标题 + 筛选条）的高度，上一帧量到的
	wallFilterKey  string          // 上次的筛选条件；变了就把网格滚回顶部
	wallsGen       int             // 每次运行结束 +1，提示需要重新读取壁纸文件夹
	wallsLoadedGen int
	// 概览页与通用页排版：上一帧量到的可视高度、整页高度、内容区宽度，和据此算出的缩略图行列数
	viewH, pageH         float32
	viewW                float32
	stripCols, stripRows int
}

func (a *app) wallsPage(c *ui.Context) {
	// 换了一批之后，上次筛的那个目录可能已经不在了；同一帧只算一次目录分组，复用到筛选栏
	folders, counts := a.wallFolders()
	if a.wallFolder != "" && counts[a.wallFolder] == 0 {
		a.wallFolder = ""
	}
	a.pruneWallSel()
	list := a.filteredWalls()

	head := ui.Column(c).Gap(22).Children(func() {
		pageHeader(c, "壁纸", a.wallsSummary(list), func() {
			if a.wallSelecting {
				if ui.Button(c, "完成").Clicked() {
					a.endWallSelection()
				}
			} else if ui.Button(c, "选择").Clicked() {
				a.wallSelecting = true
			}
			if ui.Button(c, "打开文件夹").Clicked() {
				a.openWallpapers()
			}
		})
		a.wallsFilterBar(c, folders, counts)
	})
	a.wallHeadH = head.LayoutBounds().H

	switch {
	case len(a.walls.all) == 0 && a.walls.loading:
		muted(c, "正在读取壁纸文件夹…")
		return
	case len(a.walls.all) == 0:
		muted(c, "壁纸文件夹中没有图片。请先在概览页更换一批。")
		return
	case len(list) == 0:
		muted(c, "没有匹配的壁纸。")
		return
	}

	// 筛选变了就把网格滚回顶部（否则停在上一次的位置，看起来像空了）
	key := a.wallQuery + "\x00" + a.wallFolder
	if key != a.wallFilterKey {
		a.wallFilterKey = key
		a.wallGrid.ScrollTo(0, ui.Start)
	}
	if a.wallSelecting && c.Shortcut(0, ui.KeyEscape) {
		a.endWallSelection()
	}

	// 编号按 all 的完整顺序算（已随 wallFolders 缓存）：和大图预览的「N / 总数」、数字键跳转对得上
	numbers := a.walls.indexByPath

	// 网格占满窗口剩下的高度，自己滚动；行高按这一帧的宽度算（和 GridView 的列宽同一套算法）
	gap := c.Theme().Space(2)
	gw := max(200, a.viewW-72)
	cols := max(2, int((gw+gap)/(browseMinCol+gap)))
	cellH := (gw - gap*float32(cols-1)) / float32(cols) / stripAspect
	gridH := max(160, a.viewH-a.wallHeadH-22-32)

	visMin, visMax := len(list), -1
	ui.Box(c).Height(gridH).Children(func() {
		grid := ui.GridView(c, &a.wallGrid, len(list), browseMinCol, cellH, func(i int) {
			if i < visMin {
				visMin = i
			}
			if i > visMax {
				visMax = i
			}
			a.wallCell(c, list[i], numbers[list[i]])
		}).Fill()
		if a.running {
			grid.Disabled(true).Opacity(0.4).Tooltip("正在更换壁纸，当前显示上一批")
		}
		a.wallsSelectionBar(c, list)
	})
	// 只解码可视区及上下缓冲内的缩略图，避免几千张壁纸全量解码常驻内存
	if visMax < visMin {
		visMin, visMax = 0, min(len(list)-1, browseBatch-1)
	}
	loadStart := max(0, visMin-browseBatch/2)
	loadEnd := min(len(list), visMax+1+browseBatch/2)
	keepStart := max(0, visMin-browseBatch*2)
	keepEnd := min(len(list), visMax+1+browseBatch*2)
	var keepSet map[string]bool
	if len(a.walls.browse) > browseMaxCached {
		keepSet = make(map[string]bool, keepEnd-keepStart)
		for _, p := range list[keepStart:keepEnd] {
			keepSet[p] = true
		}
	}
	a.loadBrowseThumbs(list[loadStart:loadEnd], keepSet)
}

// wallCell 是壁纸页的一格：缩略图、勾选圈（选择模式下）、右键菜单。
func (a *app) wallCell(c *ui.Context, p string, number int) {
	t := c.Theme()
	bmp, tried := a.walls.browse[p]
	selected := a.wallSel[p]
	cell := ui.Box(c).Fill().Radius(9).Clip().Background(hairline(t)).
		Label(fmt.Sprintf("第 %d 张 %s", number, filepath.Base(p))).
		Tooltip(fmt.Sprintf("第 %d 张 · %s", number, filepath.Base(p)))
	if selected {
		cell.Border(2, t.Accent)
	} else if a.wallSelecting {
		cell.Border(1, hairline(t))
	}
	if bmp != nil {
		cell.Cursor(ui.CursorPointer)
	} else if tried {
		// 解码过了但读不了：说明白，别留一块空白
		cell.Center()
	}
	if bmp != nil || tried || a.wallSelecting {
		cell.Children(func() {
			if bmp != nil {
				ui.Image(c, bmp).Absolute().Top(0).Left(0).Right(0).Bottom(0).Fit(ui.Cover)
			} else if tried {
				ui.Text(c, "无法读取").FontSize(11).TextColor(t.TextMuted)
			}
			if a.wallSelecting {
				ui.Box(c).Absolute().Top(6).Right(6).Size(20, 20).Radius(10).Border(1, ui.RGBA(255, 255, 255, 0.85)).
					Background(selectedBg(selected, t)).Center().Children(func() {
					if selected {
						ui.Icon(c, iconCheckSmall).FontSize(12).TextColor(ui.RGB(255, 255, 255))
					}
				})
			}
		})
	}
	if a.running {
		return
	}
	cell.ContextMenu(func(m *ui.Menu) {
		a.wallMenu(m, p)
		m.Separator()
		if m.Item("批量选择…").Chosen() {
			a.wallSelecting = true
			a.wallSel = map[string]bool{p: true}
		}
	})
	if cell.Clicked() {
		if a.wallSelecting {
			a.toggleWallSel(p)
		} else {
			a.openPreviewOf(p)
		}
	}
}

// selectedBg 是勾选圈的底色：选中是强调色，没选是半透明黑。
func selectedBg(selected bool, t *ui.Theme) ui.Color {
	if selected {
		return t.Accent
	}
	return ui.RGBA(0, 0, 0, 0.35)
}

// wallsSelectionBar 是多选时悬浮在网格底部的液态玻璃操作条：全选 / 取消 / 批量移出 / 批量不再选。
// 不做批量删除原图，不可撤销的事一张一张来。
func (a *app) wallsSelectionBar(c *ui.Context, list []string) {
	if !a.wallSelecting {
		return
	}
	t := c.Theme()
	n := len(a.wallSel)
	tint := ui.RGBA(255, 255, 255, 0.14)
	if t.Dark {
		tint = ui.RGBA(0, 0, 0, 0.28)
	}
	ui.Row(c).Absolute().Bottom(16).Left(0).Right(0).Justify(ui.Center).PassThrough().Children(func() {
		bar := ui.Row(c).AlignItems(ui.Center).Gap(8).Padding(8, 16).Radius(24).
			Material(glass.Glass{Tint: tint})
		_ = bar.Clicked() // 拦住操作条空白处点击，避免穿透到下方壁纸格
		bar.Children(func() {
			ui.Text(c, fmt.Sprintf("已选 %d 张", n)).FontSize(13).Bold().Padding(0, 4, 0, 2)
			ui.Box(c).Size(1, 16).Background(hairline(t)).Margin(0, 2)
			if ui.Button(c, "全选").Tooltip("选中当前筛选出来的全部壁纸").Clicked() {
				if a.wallSel == nil {
					a.wallSel = map[string]bool{}
				}
				for _, p := range list {
					a.wallSel[p] = true
				}
			}
			if ui.Button(c, "取消").Clicked() {
				a.endWallSelection()
			}
			remove := ui.Button(c, fmt.Sprintf("移出 %d 张", n)).Disabled(n == 0)
			if remove.Clicked() {
				a.removeSelectedWalls(false)
			}
			exclude := ui.Button(c, fmt.Sprintf("不再选 %d 张", n)).Disabled(n == 0)
			if exclude.Clicked() {
				a.removeSelectedWalls(true)
			}
		})
	})
}

// toggleWallSel 勾选 / 取消勾选一张。
func (a *app) toggleWallSel(p string) {
	if a.wallSel == nil {
		a.wallSel = map[string]bool{}
	}
	if a.wallSel[p] {
		delete(a.wallSel, p)
	} else {
		a.wallSel[p] = true
	}
}

// pruneWallSel 去掉已经不在壁纸文件夹里的勾选（单张移出、换了一批之后）。
func (a *app) pruneWallSel() {
	if len(a.wallSel) == 0 {
		return
	}
	idx := a.walls.indexByPath
	if idx == nil {
		a.wallFolders()
		idx = a.walls.indexByPath
	}
	for p := range a.wallSel {
		if idx[p] == 0 {
			delete(a.wallSel, p)
		}
	}
}

// endWallSelection 退出选择模式并清掉勾选。
func (a *app) endWallSelection() {
	a.wallSelecting = false
	a.wallSel = nil
}

// removeSelectedWalls 把勾选的壁纸一次移出（原图保留，exclude 时还加进「不再选」）。
// 每张各推一条撤销记录，⌘Z 一次撤回一张。
func (a *app) removeSelectedWalls(exclude bool) {
	var todo []string
	for _, p := range a.walls.all {
		if a.wallSel[p] {
			todo = append(todo, p)
		}
	}
	if len(todo) == 0 {
		return
	}
	done := 0
	for _, p := range todo {
		if err := a.removeWallpaper(p, exclude); err != nil {
			a.endWallSelection()
			a.report(err) // 出错就停，已经移出的照样能 ⌘Z
			return
		}
		done++
	}
	a.endWallSelection()
	if exclude {
		a.toast = fmt.Sprintf("已移出 %d 张，图库中的原图未删除；后续采样将跳过这些图片", done)
	} else {
		a.toast = fmt.Sprintf("已移出 %d 张，图库中的原图未删除（⌘Z 一次撤回一张）", done)
	}
}

// wallsSummary 是页面标题下的说明：一共几张、筛选出几张。
func (a *app) wallsSummary(list []string) string {
	if len(a.walls.all) == 0 {
		return ""
	}
	hint := "单击图片预览大图，右键打开操作菜单。"
	if a.wallSelecting {
		hint = "单击图片勾选，选好后用下方按钮一起移出。"
	}
	if len(list) == len(a.walls.all) {
		return fmt.Sprintf("当前本地壁纸文件夹图片数量：%d，%s", len(list), hint)
	}
	return fmt.Sprintf("筛选结果 %d 张，全部 %d 张，%s", len(list), len(a.walls.all), hint)
}

// wallsFilterBar 是搜索框和目录筛选。
func (a *app) wallsFilterBar(c *ui.Context, folders []string, counts map[string]int) {
	if len(a.walls.all) == 0 {
		return
	}
	ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
		ui.SearchField(c, &a.wallQuery).Grow(1).Label("按文件名搜索壁纸").Placeholder("按文件名搜索")
		label := "全部目录"
		if a.wallFolder != "" {
			label = fmt.Sprintf("%s（%d）", a.wallFolder, counts[a.wallFolder])
		}
		ui.MenuButton(c, label, func(m *ui.Menu) {
			if m.Item("全部目录").Checked(a.wallFolder == "").Chosen() {
				a.wallFolder = ""
			}
			if len(folders) > 0 {
				m.Separator()
			}
			for _, f := range folders {
				if m.Item(fmt.Sprintf("%s（%d）", f, counts[f])).Checked(a.wallFolder == f).Chosen() {
					a.wallFolder = f
				}
			}
		}).Label("按原图目录筛选")
		if a.wallQuery != "" || a.wallFolder != "" {
			if ui.Button(c, "清除筛选").Clicked() {
				a.wallQuery, a.wallFolder = "", ""
			}
		}
	})
}

// filteredWalls 是按搜索词和目录筛选后的壁纸，保持 all 的顺序。搜索按文件名、不区分大小写，结果按条件缓存。
func (a *app) filteredWalls() []string {
	w := &a.walls
	q := strings.ToLower(strings.TrimSpace(a.wallQuery))
	if q == "" && a.wallFolder == "" {
		return w.all
	}
	rev := w.cachedRev()
	if w.filterRev == rev && w.filterSrcLen == len(w.sources) && w.filterQuery == q && w.filterFolder == a.wallFolder {
		return w.filterList
	}
	if w.folderByPath == nil || w.folderRev != rev || w.folderSrcLen != len(w.sources) {
		a.wallFolders()
	}
	out := make([]string, 0, len(w.all))
	for _, p := range w.all {
		if q != "" && !strings.Contains(strings.ToLower(filepath.Base(p)), q) {
			continue
		}
		if a.wallFolder != "" && w.folderByPath[p] != a.wallFolder {
			continue
		}
		out = append(out, p)
	}
	w.filterRev = rev
	w.filterSrcLen = len(w.sources)
	w.filterQuery = q
	w.filterFolder = a.wallFolder
	w.filterList = out
	return out
}

// wallFolders 列出壁纸按原图目录分组的目录名和张数（筛选菜单用），并一并缓存编号和目录映射。
func (a *app) wallFolders() ([]string, map[string]int) {
	w := &a.walls
	rev := w.cachedRev()
	if w.folderRev == rev && w.folderSrcLen == len(w.sources) && w.folderCounts != nil && w.indexByPath != nil && w.folderByPath != nil {
		return w.folders, w.folderCounts
	}
	counts := map[string]int{}
	byPath := make(map[string]string, len(w.all))
	idxByPath := make(map[string]int, len(w.all))
	var folders []string
	for i, p := range w.all {
		idxByPath[p] = i + 1
		f := a.wallFolderOf(p)
		byPath[p] = f
		if counts[f] == 0 {
			folders = append(folders, f)
		}
		counts[f]++
	}
	slices.Sort(folders)
	w.folderRev = rev
	w.folderSrcLen = len(w.sources)
	w.folders = folders
	w.folderCounts = counts
	w.folderByPath = byPath
	w.indexByPath = idxByPath
	return folders, counts
}

// wallFolderOf 是这张壁纸的原图所在的图库目录：去掉 /Volumes/<卷名> 后最多留两级
// （和手机「全部壁纸」的 folderName 一样）。旧版本换上的没有原图记录，单独归一组。
func (a *app) wallFolderOf(wall string) string {
	src := a.wallSource(wall)
	if src == "" {
		return "未记录原图"
	}
	parts := strings.Split(filepath.Dir(src), "/")
	parts = slices.DeleteFunc(parts, func(s string) bool { return s == "" })
	if len(parts) >= 2 && parts[0] == "Volumes" {
		parts = parts[2:]
	}
	if len(parts) > 2 {
		parts = parts[len(parts)-2:]
	}
	if len(parts) == 0 {
		return "根目录"
	}
	return strings.Join(parts, "/")
}
