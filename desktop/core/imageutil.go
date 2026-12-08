package core

import (
	"bytes"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"

	_ "golang.org/x/image/bmp"
	_ "golang.org/x/image/tiff"
	_ "golang.org/x/image/webp"
)

// 支持的图片扩展名。
var validImageExtensions = map[string]bool{
	".jpg": true, ".jpeg": true, ".png": true, ".gif": true,
	".bmp": true, ".tiff": true, ".webp": true,
}

// Logf 是各步骤输出日志的回调函数。
type Logf func(format string, args ...any)

// IsValidImage 只按扩展名判断是否为支持的图片格式。
func IsValidImage(path string) bool {
	return validImageExtensions[strings.ToLower(filepath.Ext(path))]
}

// CheckImageResolution 判断图片是否横屏（宽高比 > 1.1）且不小于最小分辨率；按显示方向（EXIF）算宽高。
// image.DecodeConfig 只解析文件头，不解码整张图；打不开或解析失败的图片视为不合格。
func CheckImageResolution(path string, minWidth, minHeight int) bool {
	ok, _ := ImageVerdict(path, minWidth, minHeight)
	return ok
}

// headerBufPool 复用 32KB 文件头读取缓冲，将 ImageVerdict 的 EXIF 与尺寸解析合并为单次 Read 系统调用。
var headerBufPool = sync.Pool{
	New: func() any { return new([32 * 1024]byte) },
}

// prefixFileReader 将已读入内存的文件前缀与底层 *os.File 拼成同时支持 io.Reader 和 io.ReaderAt 的输入，
// 让 image.DecodeConfig（包括需按偏移定位的 TIFF）优先命中内存，仅在头部超过 32KB 时继续读文件。
type prefixFileReader struct {
	head []byte
	pos  int64
	f    *os.File
}

func (r *prefixFileReader) Read(p []byte) (int, error) {
	if r.pos < int64(len(r.head)) {
		n := copy(p, r.head[r.pos:])
		r.pos += int64(n)
		return n, nil
	}
	n, err := r.f.ReadAt(p, r.pos)
	r.pos += int64(n)
	return n, err
}

func (r *prefixFileReader) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, io.ErrUnexpectedEOF
	}
	if off < int64(len(r.head)) {
		n := copy(p, r.head[off:])
		if n == len(p) {
			return n, nil
		}
		m, err := r.f.ReadAt(p[n:], off+int64(n))
		return n + m, err
	}
	return r.f.ReadAt(p, off)
}

// ImageVerdict 和 CheckImageResolution 一样判断，另外给出不合格的原因（写进删除日志、显示在界面上）。
func ImageVerdict(path string, minWidth, minHeight int) (ok bool, reason string) {
	f, err := os.Open(path)
	if err != nil {
		return false, "打不开"
	}
	defer f.Close()

	bufPtr := headerBufPool.Get().(*[32 * 1024]byte)
	defer headerBufPool.Put(bufPtr)

	n, readErr := f.Read(bufPtr[:])
	if n == 0 && readErr != nil {
		return false, "无法解析"
	}
	head := bufPtr[:n]

	// 先从已读入的 32KB 头部解析 EXIF 方向；仅当头部不足以定位（如超大 TIFF 或 APP1 前有超长 ICC 段）时回退查文件。
	orient := 1
	switch {
	case len(head) >= 8 && ((head[0] == 'I' && head[1] == 'I') || (head[0] == 'M' && head[1] == 'M')):
		var done bool
		if orient, done = tiffOrientationFromSlice(head); !done {
			var h8 [8]byte
			copy(h8[:], head[:8])
			orient = tiffOrientationFromSeeker(f, h8)
		}
	case len(head) >= 2 && head[0] == 0xFF && head[1] == 0xD8:
		var done bool
		if orient, done = jpegOrientationFromSlice(head); !done {
			if _, serr := f.Seek(0, io.SeekStart); serr == nil {
				orient = exifOrientation(f)
			}
		}
	}

	var r io.Reader
	if readErr == io.EOF {
		r = bytes.NewReader(head)
	} else {
		r = &prefixFileReader{head: head, f: f}
	}
	cfg, _, err := image.DecodeConfig(r)
	if err != nil || cfg.Height == 0 {
		return false, "无法解析"
	}
	if orient >= 5 {
		cfg.Width, cfg.Height = cfg.Height, cfg.Width
	}
	size := fmt.Sprintf("%d×%d", cfg.Width, cfg.Height)
	switch ratio := float64(cfg.Width) / float64(cfg.Height); {
	case ratio < 1/DefaultMaxAspectRatio:
		return false, "竖屏 " + size
	case ratio <= DefaultMaxAspectRatio:
		return false, "接近正方形 " + size
	case cfg.Width < minWidth || cfg.Height < minHeight:
		return false, "分辨率不足 " + size
	}
	return true, ""
}

// walk 自顶向下遍历目录：dirs 里包含指向目录的软链接但不下钻，读目录出错的子树静默跳过。
//
// 读目录是并发的（SMB 冷缓存时每次 readdir 要几十毫秒，串行遍历几百个文件夹要二十多秒），
// 但 fn 仍在调用方的 goroutine 里按先序遍历的顺序逐个调用，
// 某个目录读完、它前面的都回调过了就立刻回调，调用方可以边遍历边上报进度。
func walk(root string, fn func(dir string, dirs, files []string)) {
	walkStop(root, nil, fn)
}

// walkStop 与 walk 语义一致，支持在读取目录、下钻与回调前响应 stop() 信号及时中止，
// 返回前会等待所有已派发的读目录 goroutine 退出。
func walkStop(root string, stop func() bool, fn func(dir string, dirs, files []string)) {
	walkStopTreeSkip(root, false, nil, stop, fn)
}

// walkStopSkip 与 walkStop 相同，但在遍历前和下钻子目录前调用 skipDir；
// skipDir 返回 true 的目录不会进入遍历，也不再下钻其子树。
func walkStopSkip(root string, skipDir func(dir string) bool, stop func() bool, fn func(dir string, dirs, files []string)) {
	walkStopTreeSkip(root, false, skipDir, stop, fn)
}

// walkStopTree 并发遍历目录树并按先序实时回调 fn；当 wantMtime 为 true 时，
// 在读目录的同一趟内对每个非噪声非目录条目取一次 mtime，并在遍历结束后自底向上汇总每个目录的子树最新 mtime（Unix 纳秒），
// 避免增量筛选时对嵌套目录重复执行 ReadDir 与 lstat。
func walkStopTree(root string, wantMtime bool, stop func() bool, fn func(dir string, dirs, files []string)) map[string]int64 {
	return walkStopTreeSkip(root, wantMtime, nil, stop, fn)
}

// walkStopTreeSkip 是 walkStopTree 的带跳过判定版本，用于跳过嵌套在父图库中的其他源目录或「仅采样」子目录。
func walkStopTreeSkip(root string, wantMtime bool, skipDir func(dir string) bool, stop func() bool, fn func(dir string, dirs, files []string)) map[string]int64 {
	stopped := func() bool { return stop != nil && stop() }
	if skipDir != nil && skipDir(root) {
		return nil
	}
	type node struct {
		path        string
		dirs, files []string
		selfMtime   int64
		children    []*node
		ok          bool
		done        chan struct{}
	}
	sem := make(chan struct{}, metaWorkers)
	var statSem chan struct{}
	if wantMtime {
		statSem = make(chan struct{}, metaWorkers)
	}
	var wg sync.WaitGroup
	var read func(n *node)
	read = func(n *node) {
		defer wg.Done()
		defer close(n.done)
		if stopped() {
			return
		}
		sem <- struct{}{}
		if stopped() {
			<-sem
			return
		}
		entries, err := os.ReadDir(n.path)
		<-sem
		if err != nil || stopped() {
			return
		}
		dirs, files, descend, selfMtime := splitDirEntriesMtime(n.path, entries, wantMtime, statSem, stopped)
		if !stopped() {
			n.ok, n.dirs, n.files, n.selfMtime = true, dirs, files, selfMtime
			for _, d := range descend {
				if stopped() {
					break
				}
				childPath := filepath.Join(n.path, d)
				if skipDir != nil && skipDir(childPath) {
					continue
				}
				c := &node{path: childPath, done: make(chan struct{})}
				n.children = append(n.children, c)
				wg.Add(1)
				go read(c)
			}
		}
	}
	top := &node{path: root, done: make(chan struct{})}
	wg.Add(1)
	go read(top)
	var visit func(n *node)
	visit = func(n *node) {
		<-n.done
		if !n.ok || stopped() {
			return
		}
		fn(n.path, n.dirs, n.files)
		for _, c := range n.children {
			if stopped() {
				return
			}
			visit(c)
		}
	}
	visit(top)
	wg.Wait()
	if !wantMtime || stopped() {
		return nil
	}
	mtimes := map[string]int64{}
	var agg func(n *node) int64
	agg = func(n *node) int64 {
		if !n.ok {
			return 0
		}
		m := n.selfMtime
		for _, c := range n.children {
			if cm := agg(c); cm > m {
				m = cm
			}
		}
		mtimes[n.path] = m
		return m
	}
	agg(top)
	return mtimes
}

// pathWithinDir 判断 resolved 路径 p 是否等于目录 dir 或位于其子树下。
func pathWithinDir(p, dir string) bool {
	if p == dir {
		return true
	}
	if dir == "" {
		return false
	}
	if dir == string(filepath.Separator) {
		return strings.HasPrefix(p, dir)
	}
	return strings.HasPrefix(p, dir+string(filepath.Separator))
}

// 遍历图库与计算目录 mtime 时忽略的元数据/缓存条目：
// AppleDouble 影子文件和 NAS 索引/回收站目录既不参与采样筛选，也不应把真实图片目录判成非叶子目录。
var ignoredNames = map[string]bool{
	".DS_Store": true, "Thumbs.db": true, "desktop.ini": true,
	"@eaDir": true, "#recycle": true, "@Recycle": true, ".@__thumb": true,
	".SynologyWorkingDirectory": true,
}

func isIgnoredEntry(name string) bool {
	return strings.HasPrefix(name, "._") || ignoredNames[name]
}

// splitDirEntriesMtime 按 os.walk 的方式把 ReadDir 结果分出子目录（含指向目录的软链接）、文件，
// 以及需要下钻的子目录（不含软链接），跳过已知的系统/NAS 噪声条目。
// wantMtime 为 true 时同步统计目录内所有非噪声非目录条目的最新 mtime；
// 单目录文件较多时借共享 statSem 并发执行 lstat，避免含数千张图的平坦 NAS 目录退化为串行 RTT。
func splitDirEntriesMtime(dir string, entries []fs.DirEntry, wantMtime bool, statSem chan struct{}, stopped func() bool) (dirs, files, descend []string, selfMtime int64) {
	var statTargets []fs.DirEntry
	for _, e := range entries {
		if stopped != nil && stopped() {
			return nil, nil, nil, 0
		}
		name := e.Name()
		if isIgnoredEntry(name) {
			continue
		}
		isDir := e.IsDir()
		if wantMtime && !isDir {
			statTargets = append(statTargets, e)
		}
		if !isDir && e.Type()&fs.ModeSymlink != 0 {
			// os.walk 用 entry.is_dir()（跟随软链接）分类，但 followlinks=False 不下钻
			if st, serr := os.Stat(filepath.Join(dir, name)); serr == nil && st.IsDir() {
				dirs = append(dirs, name)
				continue
			}
		}
		if isDir {
			dirs = append(dirs, name)
			descend = append(descend, name)
		} else {
			files = append(files, name)
		}
	}
	if wantMtime && len(statTargets) > 0 {
		if len(statTargets) <= 16 || statSem == nil {
			for _, e := range statTargets {
				if stopped != nil && stopped() {
					return nil, nil, nil, 0
				}
				if info, ierr := e.Info(); ierr == nil {
					if m := info.ModTime().UnixNano(); m > selfMtime {
						selfMtime = m
					}
				}
			}
		} else {
			workers := min(cap(statSem), len(statTargets))
			var next atomic.Int64
			var maxMtime atomic.Int64
			var wg sync.WaitGroup
			for range workers {
				wg.Add(1)
				go func() {
					defer wg.Done()
					var localMax int64
					for {
						if stopped != nil && stopped() {
							break
						}
						idx := int(next.Add(1) - 1)
						if idx >= len(statTargets) {
							break
						}
						statSem <- struct{}{}
						info, ierr := statTargets[idx].Info()
						<-statSem
						if ierr == nil {
							if m := info.ModTime().UnixNano(); m > localMax {
								localMax = m
							}
						}
					}
					for cur := maxMtime.Load(); localMax > cur; cur = maxMtime.Load() {
						if maxMtime.CompareAndSwap(cur, localMax) {
							break
						}
					}
				}()
			}
			wg.Wait()
			selfMtime = maxMtime.Load()
		}
	}
	return dirs, files, descend, selfMtime
}

// resolvePath 等价于 Path.resolve()（strict=False）：解析存在的那部分路径里的软链接，
// 不存在的尾部原样接上（macOS 的 /var → /private/var 这类前缀也要解析，否则比较会失配）。
func resolvePath(p string) string {
	abs, err := filepath.Abs(p)
	if err != nil {
		abs = filepath.Clean(p)
	}
	var tail []string
	for cur := abs; ; {
		if r, err := filepath.EvalSymlinks(cur); err == nil {
			for i := len(tail) - 1; i >= 0; i-- {
				r = filepath.Join(r, tail[i])
			}
			return r
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return abs
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
	}
}

// 访问 NAS 时的并发数。SMB 上每次 stat / 打开文件都是一次网络往返，冷缓存下约 1ms，
// 串行时几乎全部时间都在等网络；并发能把这些等待重叠起来。
const (
	metaWorkers = 8 // stat、读图片文件头
	copyWorkers = 6 // 复制整张图片：再多带宽也不涨了
)

// parallelFor 用最多 workers 个 goroutine 对 0..n-1 调用 fn，全部完成后返回。
// fn 只能写各自下标对应的结果，顺序相关的处理（日志、删除）留给调用方事后串行做。
func parallelFor(n, workers int, fn func(i int)) {
	parallelForStop(n, workers, nil, fn)
}

// parallelForStop 同 parallelFor，但在派发每个下标前检查 stop()，停止后不再继续执行剩余任务。
func parallelForStop(n, workers int, stop func() bool, fn func(i int)) {
	stopped := func() bool { return stop != nil && stop() }
	workers = min(workers, n)
	if workers <= 1 {
		for i := range n {
			if stopped() {
				return
			}
			fn(i)
		}
		return
	}
	var next atomic.Int64
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				if stopped() {
					return
				}
				i := int(next.Add(1) - 1)
				if i >= n {
					return
				}
				fn(i)
			}
		}()
	}
	wg.Wait()
}

// checkResolutions 并发检查一批图片，返回与 paths 一一对应的结果；stop 非空时支持提前中止。
func checkResolutions(paths []string, minWidth, minHeight int, stop func() bool) []bool {
	ok, _ := checkVerdicts(paths, minWidth, minHeight, stop)
	return ok
}

// checkVerdicts 同 checkResolutions，另外返回不合格的原因；stop 非空时支持提前中止。
func checkVerdicts(paths []string, minWidth, minHeight int, stop func() bool) (ok []bool, reasons []string) {
	ok, reasons = make([]bool, len(paths)), make([]string, len(paths))
	parallelForStop(len(paths), metaWorkers, stop, func(i int) {
		ok[i], reasons[i] = ImageVerdict(paths[i], minWidth, minHeight)
	})
	return ok, reasons
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// lexists 不跟随软链接：断掉的软链接也算"已存在"，生成目标文件名时用它避免撞名。
func lexists(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}
