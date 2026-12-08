package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"desktop/core"

	"github.com/egoist/mygo/ui"
)

// logState 集中管理运行日志缓冲、80ms 攒批通道与增量解析缓存。
type logState struct {
	logShown         bool
	logReveal        bool // 下一帧把日志滚到可见处（错误卡片的「查看日志」）
	log              []string
	logList          ui.ListState
	logParsed        []logEntry
	logDropped       uint64 // 从 a.log 头部累计裁掉的行数（单调递增，避免 a.log[0] 内容碰撞漏刷）
	logParsedDropped uint64
	logProblemsOnly  bool
	logRows          []int // 当前筛选下要显示的行号
	logRowsOnly      bool  // logRows 是按哪种筛选算出来的
	logProblems      int   // 解析结果里问题有几行

	pendMu    sync.Mutex
	pendLog   []string
	pendProg  *progress
	pendDel   []core.DeleteEvent
	pendSched bool
	logSeq    uint64 // 日志追加序号，用于 publishRemote 零开销判定 lastLine 是否可能变化
}

// 日志在 core 里是给命令行看的纯文本（带 emoji、分隔线、绝对路径）。界面上逐行解析成
// 不同的类型来排版：分隔线和空行不显示，阶段和来源目录做成小标题，警告、错误、删除用图标标出。
// 复制到剪贴板的仍是原文。

type logKind int

const (
	logSkip    logKind = iota // 空行、==== / ──── 分隔线
	logRun                    // ▶ 2026-11-09 18:58:24 开始运行
	logStage                  // 开始筛选 / 开始采样复制 / 扫描 / 开始处理
	logSource                 // 📁 /Volumes/Media0/xxx
	logFolder                 // 📂 处理文件夹: set0
	logSummary                // └─ set0: 处理 2 张，删除 1 张
	logCopy                   // 复制: a.jpg ➡️ b.jpg
	logInfo
	logSuccess
	logWarn
	logError
	logDelete // 待删除 / 已删除
	logStop
)

type logEntry struct {
	kind   logKind
	indent int
	text   string
	detail string // 第二段文字（来源目录的上级路径、复制的目标名、删除文件所在的文件夹），淡色显示
	label  string // 删除行的「待删除 / 已删除」
	reason string // 删除行的不合格原因（「竖屏 1080×1920」），旧日志没有
}

// isProblem 是「只看问题」时保留的行。
func (e logEntry) isProblem() bool {
	return e.kind == logWarn || e.kind == logError || e.kind == logDelete || e.kind == logStop
}

var stageMarks = []string{"开始筛选目录", "开始采样复制", "扫描图片文件", "开始处理图片"}

func parseLogLine(line string) logEntry {
	raw := strings.TrimSpace(line)
	if raw == "" || strings.HasPrefix(raw, "===") || strings.HasPrefix(raw, "───") {
		return logEntry{kind: logSkip}
	}
	text := strings.TrimSpace(cleanLogLine(raw))
	e := logEntry{kind: logInfo, text: text}
	if strings.HasPrefix(line, "  ") || strings.HasPrefix(line, "\t") {
		e.indent = 1
	}
	switch {
	case strings.HasPrefix(raw, "▶"):
		e.kind, e.indent = logRun, 0
		ts := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(raw, "▶"), "开始运行"))
		if at, err := time.ParseInLocation("2006-01-02 15:04:05", ts, time.Local); err == nil {
			if at.Year() != time.Now().Year() {
				e.text = at.Format("2006年1月2日 15:04:05")
			} else {
				e.text = at.Format("1月2日 15:04:05")
			}
		}
	case strings.HasPrefix(raw, "[") && (strings.Contains(raw, "🔥") || strings.Contains(raw, "🗑️")):
		// 「[set0] 🗑️ 待删除: x.jpg」/「[set0] 🔥 已删除: x.jpg」
		e.kind, e.indent = logDelete, 2
		folder, rest, _ := strings.Cut(strings.TrimPrefix(raw, "["), "] ")
		label, name, _ := strings.Cut(strings.TrimSpace(cleanLogLine(rest)), ":")
		name, reason, _ := strings.Cut(name, "  (")
		e.label, e.text, e.detail = strings.TrimSpace(label), strings.TrimSpace(name), folder
		e.reason = strings.TrimSuffix(strings.TrimSpace(reason), ")")
	case strings.Contains(raw, "❌") || strings.HasPrefix(text, "失败:") || strings.HasPrefix(text, "归档失败"):
		e.kind = logError
	case strings.Contains(raw, "⚠️"):
		e.kind = logWarn
	case strings.Contains(raw, "⏹️"):
		e.kind = logStop
	case strings.Contains(raw, "✅"):
		e.kind, e.indent = logSuccess, 0
	case strings.HasPrefix(raw, "📁 /") || strings.HasPrefix(raw, "📁 ~"):
		e.kind, e.indent = logSource, 0
		e.text, e.detail = filepath.Base(text), tildify(filepath.Dir(text))
	case strings.HasPrefix(raw, "📂"):
		e.kind, e.indent = logFolder, 1
		e.text = strings.TrimSpace(strings.TrimPrefix(text, "处理文件夹:"))
	case strings.HasPrefix(raw, "└─") || strings.HasPrefix(raw, "├─"):
		e.kind, e.indent = logSummary, 2
		e.text = strings.TrimSpace(cleanLogLine(strings.TrimSpace(raw[len("└─"):])))
	case strings.HasPrefix(text, "复制:") || strings.HasPrefix(text, "软链接:"):
		e.kind, e.indent = logCopy, 1
		body := strings.TrimSpace(text[strings.Index(text, ":")+1:])
		src, dst, ok := strings.Cut(body, "➡️")
		e.text = strings.TrimSpace(src)
		if ok {
			e.detail = strings.TrimSpace(dst)
		}
	default:
		for _, m := range stageMarks {
			if strings.Contains(raw, m) {
				e.kind, e.indent = logStage, 0
			}
		}
	}
	e.text = stripEmoji(e.text)
	if e.kind != logSource {
		e.text = tildifyIn(e.text)
	}
	return e
}

// stripEmoji 去掉文字中间的 emoji（如「set0: ⏭️ 已跳过」），类型已经由图标表达。
func stripEmoji(s string) string {
	var b strings.Builder
	for _, r := range s {
		if unicode.Is(unicode.So, r) || r == 0xFE0F || r == 0x200D {
			continue
		}
		b.WriteRune(r)
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

// tildifyIn 把一行文字里出现的家目录换成 ~。
func tildifyIn(s string) string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return s
	}
	return strings.ReplaceAll(s, home+string(filepath.Separator), "~/")
}

// logFilter 返回当前筛选下要显示的行（下标指向 a.log），以及解析结果里问题有几行
// （工具条上的「只看问题 N」）。每帧都会调用，所以结果存起来：只解析新追加的行，
// 超过上限裁掉头部时也只增量剔除被裁掉的前缀，避免 20,000 行全量重解析与首行内容碰撞漏刷。
func (a *app) logFilter() ([]int, int) {
	if a.logDropped != a.logParsedDropped {
		drop := a.logDropped - a.logParsedDropped
		if drop >= uint64(len(a.logParsed)) {
			a.logParsed = nil
			a.logRows = nil
			a.logProblems = 0
		} else {
			d := int(drop)
			for _, e := range a.logParsed[:d] {
				if e.isProblem() {
					a.logProblems--
				}
			}
			a.logParsed = slices.Delete(a.logParsed, 0, d)
			kept := a.logRows[:0]
			for _, idx := range a.logRows {
				if idx >= d {
					kept = append(kept, idx-d)
				}
			}
			a.logRows = kept
		}
		a.logParsedDropped = a.logDropped
	}
	// 日志被外部清空或缩短：重来
	if len(a.logParsed) > len(a.log) || len(a.logRows) > len(a.log) {
		a.logParsed = nil
		a.logRows = nil
		a.logProblems = 0
		a.logParsedDropped = a.logDropped
	}
	if a.logRowsOnly != a.logProblemsOnly {
		// 筛选条件变了：用已经解析好的行重筛，不用重新解析
		a.logRows = a.logRows[:0]
		for i, e := range a.logParsed {
			if a.showsLog(e) {
				a.logRows = append(a.logRows, i)
			}
		}
		a.logRowsOnly = a.logProblemsOnly
	}
	// 新追加的行：接着解析、接着数、接着筛
	for i := len(a.logParsed); i < len(a.log); i++ {
		e := parseLogLine(a.log[i])
		a.logParsed = append(a.logParsed, e)
		if e.isProblem() {
			a.logProblems++
		}
		if a.showsLog(e) {
			a.logRows = append(a.logRows, i)
		}
	}
	return a.logRows, a.logProblems
}

// showsLog 是当前筛选下这一行要不要显示。
func (a *app) showsLog(e logEntry) bool {
	switch {
	case e.kind == logSkip:
		return false
	case a.logProblemsOnly && !e.isProblem() && e.kind != logRun:
		return false
	}
	return true
}

func (a *app) logRow(c *ui.Context, e logEntry) {
	t := c.Theme()
	if e.kind == logRun {
		ui.Row(c).Gap(10).AlignItems(ui.Center).Padding(12, 16, 6, 16).Children(func() {
			ui.Icon(c, iconPlay).FontSize(11).TextColor(t.Accent)
			ui.Text(c, "开始运行").FontSize(12).Bold().TextColor(t.Accent).SingleLine()
			ui.Text(c, e.text).FontSize(12).TextColor(t.TextMuted).SingleLine()
			ui.Box(c).Height(1).Grow(1).Background(hairline(t))
		})
		return
	}
	var icon *ui.SVG
	color, size, bold := t.Text.Alpha(0.86), float32(12.5), false
	switch e.kind {
	case logStage:
		icon, color, bold = iconChevronRight, t.Text, true
	case logSource:
		icon, color, bold = iconFolder, t.Text, true
	case logFolder:
		icon, color = iconFolderOpen, t.Text.Alpha(0.75)
	case logSummary, logCopy:
		color, size = t.TextMuted, 12
	case logSuccess:
		icon, color = iconCheck, t.Success
	case logWarn:
		icon, color = iconAlert, t.Warning
	case logError:
		icon, color = iconXCircle, t.Danger
	case logDelete:
		// 「待删除」只是判定不合格（模拟运行时也会出现），用警告色；「已删除」是真删掉了原图，用红色
		icon, color = iconTrash, t.Warning
		if e.label == "已删除" {
			color = t.Danger
		}
	case logStop:
		icon, color = iconCircleStop, t.TextMuted
	}
	top := float32(2)
	if e.kind == logStage || e.kind == logSource {
		top = 8
	}
	ui.Row(c).Gap(8).AlignItems(ui.Start).Padding(top, 16, 2, 16+float32(e.indent)*18).Children(func() {
		ib := ui.Box(c).Size(14, 17).Center().Shrink(0)
		if icon != nil {
			iconColor := color
			if e.kind == logStage || e.kind == logSource {
				iconColor = t.Accent
			}
			ib.Children(func() { ui.Icon(c, icon).FontSize(12).TextColor(iconColor) })
		}
		ui.Row(c).Grow(1).Shrink(1).MinWidth(0).Gap(6).AlignItems(ui.Baseline).Wrap().Children(func() {
			if e.kind == logDelete && e.label != "" {
				pill(c, e.label, color)
			}
			txt := ui.Text(c, e.text).FontSize(size).TextColor(color).Wrap()
			if bold {
				txt.Bold()
			}
			if e.kind == logCopy || e.kind == logDelete {
				txt.Font("Menlo").FontSize(11.5)
			}
			switch {
			case e.kind == logCopy && e.detail != "":
				ui.Text(c, "→").FontSize(11.5).TextColor(t.TextMuted.Alpha(0.7))
				ui.Text(c, e.detail).Font("Menlo").FontSize(11.5).TextColor(t.TextMuted).Wrap()
			case e.kind == logDelete:
				if e.reason != "" {
					ui.Text(c, e.reason).FontSize(11.5).TextColor(color.Alpha(0.8)).SingleLine()
				}
				if e.detail != "" {
					ui.Text(c, "在 "+e.detail).FontSize(11.5).TextColor(t.TextMuted).SingleLine()
				}
			case e.detail != "":
				ui.Text(c, e.detail).FontSize(11.5).TextColor(t.TextMuted).SingleLine()
			}
		})
	})
}

// cleanLogLine 去掉日志行开头的 emoji（保留缩进），颜色由 logColor 表达。
func cleanLogLine(s string) string {
	trimmed := strings.TrimLeft(s, " ")
	indent := s[:len(s)-len(trimmed)]
	rs := []rune(trimmed)
	i := 0
	for i < len(rs) && (unicode.Is(unicode.So, rs[i]) || rs[i] == 0xFE0F || rs[i] == 0x200D) {
		i++
	}
	if i == 0 {
		return s
	}
	return indent + strings.TrimLeft(string(rs[i:]), " ")
}
