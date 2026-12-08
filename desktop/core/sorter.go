package core

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

type thresholds struct {
	MinWidth  int `json:"min_width"`
	MinHeight int `json:"min_height"`
	// Rules 是判断规则的版本：ImageVerdict 的逻辑改了就加 1，让旧的增量缓存失效，
	// 否则以前判过、之后没动过的目录会一直被跳过，新规则对它们永远不生效。
	// 2：按 EXIF 方向转正后再判断横竖屏（v0.3.18）
	// 3：状态里记下不合格但没删的图（Rejected），采样时排除（v0.3.20）
	Rules int `json:"rules,omitempty"`
}

const verdictRules = 3

type sampleDirCache struct {
	Sig      string   `json:"sig"`
	Rejected []string `json:"rejected,omitempty"`
}

type sorterState struct {
	Thresholds *thresholds `json:"thresholds,omitempty"`
	// DirsNano 按目录记录 Unix 纳秒 mtime（精确整数，无 float64 尾数截断）；
	// Dirs 仅用于向后兼容读取旧版 float64 秒格式状态文件，写回时会逐步迁移到 DirsNano。
	DirsNano map[string]int64   `json:"dirs_nano,omitempty"`
	Dirs     map[string]float64 `json:"dirs,omitempty"`
	// Rejected 是各目录里不合格、但还留在图库里的图（模拟运行、删除失败）：目录没变化被跳过时，
	// 靠它仍然知道里面哪些图不能选（SortResult.Remaining → 采样时排除）。
	Rejected map[string][]string `json:"rejected,omitempty"`
	// SampleCache 是「仅采样目录」里每个具体目录的图片签名与不合格文件名列表，
	// 目录内图片未增删改时跳过重复打开文件头检查分辨率。
	SampleCache map[string]sampleDirCache `json:"sample_cache,omitempty"`
}

// dirUnchanged 判断目录 mtime（Unix 纳秒）是否与状态中已记录的一致或未更新。
// 优先对比新格式 DirsNano，缺失时兼容读取旧格式 Dirs（float64 秒）。
func (s sorterState) dirUnchanged(root string, curNano int64) bool {
	if curNano <= 0 {
		return false
	}
	if prev, ok := s.DirsNano[root]; ok {
		return curNano <= prev
	}
	if prev, ok := s.Dirs[root]; ok {
		return float64(curNano)/1e9 <= prev
	}
	return false
}

func loadState(path string) sorterState {
	var s sorterState
	if data, err := os.ReadFile(path); err == nil {
		if json.Unmarshal(data, &s) != nil {
			s = sorterState{}
		}
	}
	return s
}

func saveState(path string, s sorterState) error {
	data, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return WriteFileAtomic(path, data, 0o644)
}

// SortOptions 是 SortImages 的筛选配置。
type SortOptions struct {
	Sources     []string
	SkipDirs    []string // 嵌套在 Sources 中的「仅采样」等保护目录：按最深匹配归属跳过，不筛选不删除
	MinWidth    int
	MinHeight   int
	Delete      bool
	Incremental bool
	StateFile   string // 增量状态文件
	DeleteLog   string // 实际删除的文件追加记录到这里；为空则不记录
}

// LogDeletion 往删除日志追加一行：RFC 3339 带时区时间、阈值、完整路径、原因（制表符分隔）。
// 早期的日志采用无时区本地时间或没有原因这一列，ReadDeleteLog 均兼容读取。
func LogDeletion(logPath, file string, minW, minH int, reason string) {
	if logPath == "" {
		return
	}
	f, err := os.OpenFile(logPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "%s\t(阈值 %dx%d)\t%s\t%s\n", time.Now().Format(time.RFC3339), minW, minH, file, reason)
}

// deleteLogWriter 在批量筛选删图时复用单个追加句柄，避免每删一张图都 open/close 一次文件。
type deleteLogWriter struct {
	path string
	f    *os.File
}

func (w *deleteLogWriter) write(file string, minW, minH int, reason string) {
	if w.path == "" {
		return
	}
	if w.f == nil {
		f, err := os.OpenFile(w.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err != nil {
			return
		}
		w.f = f
	}
	fmt.Fprintf(w.f, "%s\t(阈值 %dx%d)\t%s\t%s\n", time.Now().Format(time.RFC3339), minW, minH, file, reason)
}

func (w *deleteLogWriter) close() {
	if w.f != nil {
		_ = w.f.Close()
		w.f = nil
	}
}

// ReasonManual 是手动删除（预览 / 右键菜单 / 手机上的「删除图库里的原图」）记进日志的原因；
// 别的原因（竖屏、分辨率不足…，以及没有原因的旧日志）都是筛选按规则删的。
const ReasonManual = "手动删除"

// CountDeletions 把删除记录分成按筛选规则删的和手动删的两类计数。
func CountDeletions(recs []DeleteRecord) (byFilter, manual int) {
	for _, r := range recs {
		if r.Manual() {
			manual++
		} else {
			byFilter++
		}
	}
	return byFilter, manual
}

// Manual 表示这一条是手动删除的（不是筛选按规则删的）。
func (r DeleteRecord) Manual() bool { return r.Reason == ReasonManual }

// DeleteRecord 是删除日志里的一行。
type DeleteRecord struct {
	At     time.Time
	Path   string
	Reason string // 旧日志为空
}

// parseDeleteLogTime 优先按带时区的 RFC 3339 解析，失败时回退兼容旧版无时区本地时间格式。
func parseDeleteLogTime(s string) (time.Time, error) {
	if at, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return at.Local(), nil
	}
	return time.ParseInLocation("2006-01-02 15:04:05", s, time.Local)
}

// ReadDeleteLog 读出删除日志，按时间从新到旧排列（同一秒内保留后写入的在前）。文件不存在时返回 nil。
func ReadDeleteLog(logPath string) []DeleteRecord {
	f, err := os.Open(logPath)
	if err != nil {
		return nil
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	var out []DeleteRecord
	for sc.Scan() {
		line := sc.Text()
		t1 := strings.IndexByte(line, '\t')
		if t1 < 0 {
			continue
		}
		t2 := strings.IndexByte(line[t1+1:], '\t')
		if t2 < 0 {
			continue
		}
		rest := line[t1+1+t2+1:]
		at, err := parseDeleteLogTime(line[:t1])
		if err != nil {
			continue
		}
		r := DeleteRecord{At: at}
		if t3 := strings.IndexByte(rest, '\t'); t3 >= 0 {
			r.Path = rest[:t3]
			r.Reason = rest[t3+1:]
		} else {
			r.Path = rest
		}
		out = append(out, r)
	}
	slices.Reverse(out)
	slices.SortStableFunc(out, func(a, b DeleteRecord) int {
		return b.At.Compare(a.At)
	})
	return out
}

func relPath(root, source string) string {
	if rel, err := filepath.Rel(source, root); err == nil {
		return rel
	}
	return filepath.Base(root)
}

type dirImages struct {
	root   string
	images []string
}

// SortImages 删除（或模拟删除）竖屏/正方形/分辨率不足的图片。
func SortImages(o SortOptions, rep Reporter) SortResult {
	logf := rep.logf
	res := SortResult{Simulated: !o.Delete}
	var state sorterState
	if o.Incremental {
		state = loadState(o.StateFile)
	}
	// 阈值或判断规则变化时让旧缓存整体失效，否则调严分辨率后未变化的目录会被一直跳过
	th := thresholds{o.MinWidth, o.MinHeight, verdictRules}
	stateDirty := false
	if o.Incremental && (state.Thresholds == nil || *state.Thresholds != th) {
		if len(state.DirsNano) > 0 || len(state.Dirs) > 0 || len(state.Rejected) > 0 || len(state.SampleCache) > 0 {
			logf("🔄 筛选阈值或判断规则变了，增量缓存失效，本次全部重新检查")
			stateDirty = true
		}
		state = sorterState{}
	}
	state.Thresholds = &th

	start := time.Now()
	totalImages, deleteCount, deleted, processedDirs := 0, 0, 0, 0
	dirMtimes := map[string]int64{} // 已检查完的目录的 mtime（Unix 纳秒），保存状态时复用
	dirRejected := map[string][]string{}

	// 单趟并发遍历所有含图片的目录（边遍历边上报进度），增量模式下在同一次遍历中
	// 收集各非噪声文件 mtime 并自底向上聚合子树 mtime，避免对嵌套目录重复 ReadDir/lstat。
	type found struct {
		source string
		isLeaf bool
		dirImages
	}
	var dirs []found
	subtreeMtimes := map[string]int64{}
	scanned := map[string][]scannedDir{}
	// 规范化并去重 Sources，同时记录需跳过的保护目录（如嵌套在筛选目录内的「仅采样」目录）。
	// 存在嵌套目录时按最深匹配归属；同一目录同时出现在 Sources 和 SkipDirs 时按 SkipDirs 处理以防误删。
	type resolvedSrc struct {
		raw      string
		resolved string
	}
	var uniqueSources []resolvedSrc
	seenSrc := map[string]bool{}
	for _, s := range o.Sources {
		rs := resolvePath(s)
		if seenSrc[rs] {
			continue
		}
		seenSrc[rs] = true
		uniqueSources = append(uniqueSources, resolvedSrc{raw: s, resolved: rs})
	}
	var resolvedSkips []string
	for _, s := range o.SkipDirs {
		if s != "" {
			resolvedSkips = append(resolvedSkips, resolvePath(s))
		}
	}
	seen := 0
	for _, src := range uniqueSources {
		source := src.raw
		if rep.stopped() {
			break
		}
		if !exists(source) {
			continue
		}
		// 收集遍历当前 source 时需要跳过的目录：
		// 1) 与当前 source 相同或嵌套在其内部的 SkipDir（按最深匹配归属保护，同路径优先保护）
		// 2) 严格嵌套在当前 source 内部的其他 source（留给外层循环遍历到它自己时单独处理，避免重复扫描）
		var skipForSrc []string
		for _, sk := range resolvedSkips {
			if len(sk) >= len(src.resolved) && pathWithinDir(sk, src.resolved) {
				skipForSrc = append(skipForSrc, sk)
			}
		}
		for _, other := range uniqueSources {
			if other.resolved != src.resolved && len(other.resolved) > len(src.resolved) && pathWithinDir(other.resolved, src.resolved) {
				skipForSrc = append(skipForSrc, other.resolved)
			}
		}
		var skipFn func(string) bool
		if len(skipForSrc) > 0 {
			skipFn = func(dir string) bool {
				rd := resolvePath(dir)
				for _, sk := range skipForSrc {
					if pathWithinDir(rd, sk) {
						return true
					}
				}
				return false
			}
		}
		scanned[source] = nil
		srcMtimes := walkStopTreeSkip(source, o.Incremental, skipFn, rep.stopped, func(root string, subDirs []string, files []string) {
			seen++
			rep.progress(StageFilter, seen, 0)
			var images []string
			for _, f := range files {
				if IsValidImage(f) {
					images = append(images, filepath.Join(root, f))
				}
			}
			if len(images) > 0 {
				dirs = append(dirs, found{source: source, isLeaf: len(subDirs) == 0, dirImages: dirImages{root, images}})
			}
		})
		for k, v := range srcMtimes {
			subtreeMtimes[k] = v
		}
	}
	if rep.stopped() {
		logf("\n⏹️ 已停止筛选")
		return res
	}
	logf("🔎 找到 %d 个含图片的文件夹（共遍历 %d 个）", len(dirs), seen)

	delLog := deleteLogWriter{path: o.DeleteLog}
	defer delLog.close()

	rep.progress(StageFilter, 0, len(dirs))
	lastSource := ""
	for i, d := range dirs {
		if rep.stopped() {
			logf("\n⏹️ 已停止筛选，剩下的文件夹下次再检查")
			break
		}
		if d.source != lastSource {
			logf("\n📁 %s", d.source)
			lastSource = d.source
		}
		rel := relPath(d.root, d.source)
		dirMtime := subtreeMtimes[d.root]
		if o.Incremental {
			// 仅在有历史记录、当前 mtime 有效且未变，并且真删模式下没有遗留的待删不合格图时跳过。
			// 否则模拟/自动运行记过 mtime 后，后续开启真删会把已知不合格图永久跳过。
			if state.dirUnchanged(d.root, dirMtime) && !(o.Delete && len(state.Rejected[d.root]) > 0) {
				res.Remaining = append(res.Remaining, state.Rejected[d.root]...)
				res.Skipped++
				scanned[d.source] = append(scanned[d.source], scannedDir{root: d.root, isLeaf: d.isLeaf, images: d.images})
				logf("  ├─ %s: ⏭️ 已跳过（无变化）", rel)
				rep.progress(StageFilter, i+1, len(dirs))
				continue
			}
		}
		processedDirs++
		logf("\n📂 处理文件夹: %s", rel)
		dirDelete := 0
		var kept []string                                                              // 不合格但没删掉的
		var surviving []string                                                         // 供采样阶段复用（真删模式排除已删图）
		ok, reasons := checkVerdicts(d.images, o.MinWidth, o.MinHeight, rep.stopped) // 并发读文件头，删除和日志仍按顺序串行
		if rep.stopped() {
			logf("\n⏹️ 已停止筛选，剩下的文件夹下次再检查")
			break
		}
		if o.Delete {
			surviving = make([]string, 0, len(d.images))
		} else {
			surviving = d.images
		}
		for k, file := range d.images {
			totalImages++
			name := filepath.Base(file)
			if ok[k] {
				if o.Delete {
					surviving = append(surviving, file)
				}
				continue
			}
			dirDelete++
			deleteCount++
			// 每张不合格的图只打一行：模拟运行「待删除」，真删「已删除」或「删除失败」
			if !o.Delete {
				rep.onDelete(DeleteEvent{Kind: DeleteSimulated, Folder: rel, Name: name, Reason: reasons[k]})
				logf("    [%s] 🗑️ 待删除: %s  (%s)", rel, name, reasons[k])
				kept = append(kept, file)
				continue
			}
			if err := os.Remove(file); err != nil {
				rep.onDelete(DeleteEvent{Kind: DeleteFailed, Folder: rel, Name: name, Reason: err.Error()})
				logf("    [%s] ❌ 删除失败: %s - %v", rel, name, err)
				kept = append(kept, file)
				surviving = append(surviving, file)
				continue
			}
			deleted++
			delLog.write(file, o.MinWidth, o.MinHeight, reasons[k])
			rep.onDelete(DeleteEvent{Kind: DeleteRemoved, Folder: rel, Name: name, Reason: reasons[k]})
			logf("    [%s] 🔥 已删除: %s  (%s)", rel, name, reasons[k])
		}
		logf("  └─ %s: 处理 %d 张，删除 %d 张", rel, len(d.images), dirDelete)
		res.Remaining = append(res.Remaining, kept...)
		if len(surviving) > 0 {
			scanned[d.source] = append(scanned[d.source], scannedDir{root: d.root, isLeaf: d.isLeaf, images: surviving})
		}
		if o.Incremental {
			if dirMtime > 0 {
				dirMtimes[d.root] = dirMtime
			}
			dirRejected[d.root] = kept
			stateDirty = true
		}
		rep.progress(StageFilter, i+1, len(dirs))
	}
	res.Dirs, res.Images, res.Rejected, res.Deleted = processedDirs, totalImages, deleteCount, deleted
	if !rep.stopped() {
		res.scanned = scanned
	}

	stateSaved := false
	if o.Incremental && stateDirty {
		if state.DirsNano == nil {
			state.DirsNano = map[string]int64{}
		}
		for k, v := range dirMtimes {
			state.DirsNano[k] = v
			delete(state.Dirs, k) // 已迁移至精确纳秒字段，清理旧的 float64 项
		}
		if len(state.Dirs) == 0 {
			state.Dirs = nil
		}
		if state.Rejected == nil {
			state.Rejected = map[string][]string{}
		}
		for k, v := range dirRejected {
			if len(v) > 0 {
				state.Rejected[k] = v
			} else {
				delete(state.Rejected, k)
			}
		}
		if err := saveState(o.StateFile, state); err != nil {
			logf("⚠️ 保存增量状态失败: %v", err)
		} else {
			stateSaved = true
		}
	}

	sep := strings.Repeat("=", 50)
	logf("\n%s", sep)
	logf("✅ 扫描完成! 用时: %.1f秒", time.Since(start).Seconds())
	logf("📁 已处理目录: %d 个", processedDirs)
	logf("🖼️ 总图片数: %d", totalImages)
	logf("🗑️ 待删除图片: %d", deleteCount)
	if o.Delete {
		logf("🔥 实际已删除: %d 张", deleted)
	} else {
		logf("⚠️ 提示: 此为模拟运行，未实际删除文件")
	}
	if stateSaved {
		logf("💾 状态已保存到: %s", o.StateFile)
	}
	logf("%s", sep)
	return res
}
