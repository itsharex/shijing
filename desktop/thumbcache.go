package main

import (
	"fmt"
	"hash/fnv"
	"image"
	"image/draw"
	"image/jpeg"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// 缩略图和横幅图的磁盘缓存：缩小后的图存成 JPEG 放在数据目录的 thumbs/ 里，下次打开应用直接读，
// 不用再从几十 MB 的原图解码。按「路径 + 大小 + 修改时间 + 宽度」算文件名，图片换了自然对不上；
// 每次读壁纸文件夹时把不属于现在这批的删掉（pruneThumbCache），所以不会越攒越多。
// thumbCacheDir 为空时不缓存（测试里不设）。
const thumbJPEGQuality = 82 // 缩略图与横幅缓存 JPEG 品质（兼顾画质、磁盘占用与局域网传输体积）

var (
	thumbCacheDir   string
	thumbCacheAsync bool // main.go 设为 true，缓存写盘在后台异步完成不阻塞上屏；测试保持同步以保证断言确定性
	thumbWriteSem   = make(chan struct{}, 2)
	thumbPruning    atomic.Bool
)

func thumbCacheKey(path string, fi os.FileInfo, width int) string {
	h := fnv.New64a()
	fmt.Fprintf(h, "%s\x00%d\x00%d\x00%d", path, fi.Size(), fi.ModTime().UnixNano(), width)
	return fmt.Sprintf("%016x.jpg", h.Sum64())
}

// thumbCacheFile 返回这张图在指定宽度下的磁盘缓存文件路径；未启用缓存或源文件不可读时返回 ""。
func thumbCacheFile(path string, width int) string {
	if thumbCacheDir == "" {
		return ""
	}
	fi, err := os.Stat(path)
	if err != nil {
		return ""
	}
	return filepath.Join(thumbCacheDir, thumbCacheKey(path, fi, width))
}

// toRGBA 在后台线程把任意 image.Image 转为 *image.RGBA，避免主线程 ui.NewBitmap 逐像素转换 YCbCr。
func toRGBA(img image.Image) *image.RGBA {
	if img == nil {
		return nil
	}
	if rgba, ok := img.(*image.RGBA); ok {
		return rgba
	}
	b := img.Bounds()
	out := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(out, out.Bounds(), img, b.Min, draw.Src)
	return out
}

// decodeCachedThumb 从磁盘缓存读回图片并直接产出 *image.RGBA（优先用 ImageIO 硬件解码）。
func decodeCachedThumb(file string, width int) image.Image {
	if img := systemDecode(file, width); img != nil {
		return img
	}
	f, err := os.Open(file)
	if err != nil {
		return nil
	}
	img, err := jpeg.Decode(f)
	f.Close()
	if err != nil {
		return nil
	}
	return toRGBA(img)
}

// cachedScaled 和 loadScaled 一样，但先查磁盘缓存，解码后写进缓存（返回 *image.RGBA 供主线程零拷贝上屏）。
func cachedScaled(path string, width int) image.Image {
	file := thumbCacheFile(path, width)
	if file == "" {
		return loadScaled(path, width)
	}
	if img := decodeCachedThumb(file, width); img != nil {
		return img
	}
	img := loadScaled(path, width)
	if img != nil {
		if thumbCacheAsync {
			go func(dst string, im image.Image) {
				thumbWriteSem <- struct{}{}
				defer func() { <-thumbWriteSem }()
				writeThumbCache(dst, im)
			}(file, img)
		} else {
			writeThumbCache(file, img)
		}
	}
	return img
}

// writeThumbCache 先写临时文件再改名，两个解码同时写同一张也不会读到写了一半的。
func writeThumbCache(file string, img image.Image) bool {
	return writeThumbCacheWith(file, func(tmp *os.File) error {
		return jpeg.Encode(tmp, img, &jpeg.Options{Quality: thumbJPEGQuality})
	})
}

// writeThumbCacheBytes 把已编码好的 JPEG 字节原子落盘到缩略图缓存。
func writeThumbCacheBytes(file string, data []byte) bool {
	return writeThumbCacheWith(file, func(tmp *os.File) error {
		_, err := tmp.Write(data)
		return err
	})
}

func writeThumbCacheWith(file string, write func(*os.File) error) bool {
	if os.MkdirAll(filepath.Dir(file), 0o755) != nil {
		return false
	}
	tmp, err := os.CreateTemp(filepath.Dir(file), ".tmp-*")
	if err != nil {
		return false
	}
	err = write(tmp)
	if tmp.Close() != nil || err != nil {
		_ = os.Remove(tmp.Name())
		return false
	}
	if os.Rename(tmp.Name(), file) != nil {
		_ = os.Remove(tmp.Name())
		return false
	}
	return true
}

// pruneThumbCacheAsync 在后台异步清理过期缩略图缓存（防重入），不阻塞首屏缩略图返回。
func pruneThumbCacheAsync(files []string) {
	if thumbCacheDir == "" || !thumbPruning.CompareAndSwap(false, true) {
		return
	}
	list := append([]string(nil), files...)
	go func() {
		defer thumbPruning.Store(false)
		pruneThumbCache(list)
	}()
}

// pruneThumbCache 删掉不属于 files 的缓存（换了一批、移出了的）。
// 软链接模式下 NAS 断网会让所有 os.Stat 失败：此时跳过清理，避免把本地缓存全部清空；
// 同时跳过 1 分钟内的 .tmp-*，避免删掉其他协程正在写入的临时文件。
func pruneThumbCache(files []string) {
	if thumbCacheDir == "" {
		return
	}
	entries, err := os.ReadDir(thumbCacheDir)
	if err != nil {
		return
	}
	infos := make([]os.FileInfo, len(files))
	if len(files) > 0 {
		workers := min(8, len(files))
		var idx atomic.Int64
		var wg sync.WaitGroup
		for range workers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for {
					i := int(idx.Add(1) - 1)
					if i >= len(files) {
						return
					}
					if fi, err := os.Stat(files[i]); err == nil {
						infos[i] = fi
					}
				}
			}()
		}
		wg.Wait()
	}
	keep := make(map[string]bool, len(files)*3)
	statted := 0
	for i, fi := range infos {
		if fi != nil {
			statted++
			f := files[i]
			keep[thumbCacheKey(f, fi, thumbWidth)] = true
			keep[thumbCacheKey(f, fi, heroWidth)] = true
			keep[thumbCacheKey(f, fi, browseThumbWidth)] = true
		}
	}
	if len(files) > 0 && statted == 0 {
		return
	}
	now := time.Now()
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, ".tmp-") {
			if info, err := e.Info(); err == nil && now.Sub(info.ModTime()) < time.Minute {
				continue
			}
			os.Remove(filepath.Join(thumbCacheDir, name))
			continue
		}
		if !keep[name] {
			os.Remove(filepath.Join(thumbCacheDir, name))
		}
	}
}
