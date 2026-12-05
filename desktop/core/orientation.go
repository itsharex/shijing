package core

import (
	"bufio"
	"encoding/binary"
	"io"
)

// exifOrientation 读 JPEG / TIFF 里 EXIF 的方向标记（1–8，没有或读不出来时为 1）。
// 相机和修图软件常把竖拍的照片按横的像素存、再用这个标记让看图软件转 90°：
// 像素是 6240×4160，系统壁纸、Finder、预览里显示的却是 4160×6240 的竖图。
// 判断横竖屏要按显示出来的方向（ImageVerdict），只看像素宽高会把这种竖图当成横屏。
func exifOrientation(r io.Reader) int {
	// 优先在支持 Seek 的输入（*os.File、*bytes.Reader）上直接按 TIFF IFD0 偏移定位，
	// 避免大 TIFF 把 IFD0 写在像素数据之后时超过固定读取上限。
	if rs, ok := r.(io.ReadSeeker); ok {
		var head [8]byte
		if _, err := io.ReadFull(rs, head[:]); err != nil {
			return 1
		}
		if (head[0] == 'I' && head[1] == 'I') || (head[0] == 'M' && head[1] == 'M') {
			return tiffOrientationFromSeeker(rs, head)
		}
		if _, err := rs.Seek(0, io.SeekStart); err != nil {
			return 1
		}
	}
	br := bufio.NewReaderSize(r, 4096)
	head, err := br.Peek(4)
	if err != nil {
		return 1
	}
	switch {
	case head[0] == 'I' && head[1] == 'I' || head[0] == 'M' && head[1] == 'M': // 非 Seeker 的 TIFF 流兜底
		data := make([]byte, 64*1024)
		n, _ := io.ReadFull(br, data)
		return tiffOrientation(data[:n])
	case head[0] == 0xFF && head[1] == 0xD8: // JPEG：在 SOS 之前的段里找 APP1「Exif」
		br.Discard(2)
		for {
			b, err := br.ReadByte()
			if err != nil || b != 0xFF {
				return 1
			}
			// JPEG 标准允许任意 marker 前存在多个 0xFF 填充字节
			var marker byte
			for {
				marker, err = br.ReadByte()
				if err != nil {
					return 1
				}
				if marker != 0xFF {
					break
				}
			}
			if marker == 0xDA || marker == 0xD9 || marker == 0x00 { // 到图像数据或结束，没有 EXIF
				return 1
			}
			// RSTn (0xD0-0xD7)、SOI (0xD8)、TEM (0x01) 没有段长度字段
			if marker == 0x01 || (marker >= 0xD0 && marker <= 0xD8) {
				continue
			}
			var lenBuf [2]byte
			if _, err := io.ReadFull(br, lenBuf[:]); err != nil {
				return 1
			}
			size := int(binary.BigEndian.Uint16(lenBuf[:]))
			if size < 2 {
				return 1
			}
			if marker != 0xE1 {
				if _, err := br.Discard(size - 2); err != nil {
					return 1
				}
				continue
			}
			seg := make([]byte, size-2)
			if _, err := io.ReadFull(br, seg); err != nil {
				return 1
			}
			if len(seg) > 6 && string(seg[:6]) == "Exif\x00\x00" {
				return tiffOrientation(seg[6:])
			}
		}
	}
	return 1
}

// parseTIFFHeader 解析 8 字节 TIFF 文件头，返回字节序和 IFD0 偏移量。
func parseTIFFHeader(b []byte) (binary.ByteOrder, int64, bool) {
	if len(b) < 8 {
		return nil, 0, false
	}
	var bo binary.ByteOrder
	switch string(b[:2]) {
	case "II":
		bo = binary.LittleEndian
	case "MM":
		bo = binary.BigEndian
	default:
		return nil, 0, false
	}
	if bo.Uint16(b[2:4]) != 42 {
		return nil, 0, false
	}
	off := int64(bo.Uint32(b[4:8]))
	if off < 8 {
		return nil, 0, false
	}
	return bo, off, true
}

// findTIFFOrientation 在连续的 IFD0 条目字节切片（每条 12 字节）中查找 0x0112（Orientation）。
func findTIFFOrientation(bo binary.ByteOrder, entries []byte, n int) int {
	for i := range n {
		e := i * 12
		if e+12 > len(entries) {
			return 1
		}
		if bo.Uint16(entries[e:]) == 0x0112 {
			if v := int(bo.Uint16(entries[e+8:])); v >= 1 && v <= 8 {
				return v
			}
			return 1
		}
	}
	return 1
}

// tiffOrientationFromSeeker 在支持 Seek 的 TIFF 文件里直接跳到 IFD0 读取 0x0112（Orientation）。
func tiffOrientationFromSeeker(rs io.ReadSeeker, head [8]byte) int {
	bo, off, ok := parseTIFFHeader(head[:])
	if !ok {
		return 1
	}
	if _, err := rs.Seek(off, io.SeekStart); err != nil {
		return 1
	}
	var countBuf [2]byte
	if _, err := io.ReadFull(rs, countBuf[:]); err != nil {
		return 1
	}
	n := int(bo.Uint16(countBuf[:]))
	if n == 0 || n > 4096 {
		return 1
	}
	entries := make([]byte, n*12)
	if _, err := io.ReadFull(rs, entries); err != nil {
		return 1
	}
	return findTIFFOrientation(bo, entries, n)
}

// jpegOrientationFromSlice 在已读入内存的 JPEG 头部切片中解析 EXIF 方向，零分配。
// done 为 false 表示遇到跨出切片边界的段，调用方应回退到流式 exifOrientation。
func jpegOrientationFromSlice(b []byte) (orient int, done bool) {
	if len(b) < 2 || b[0] != 0xFF || b[1] != 0xD8 {
		return 1, true
	}
	i := 2
	for i < len(b) {
		if b[i] != 0xFF {
			return 1, true
		}
		for i < len(b) && b[i] == 0xFF {
			i++
		}
		if i >= len(b) {
			return 1, false
		}
		marker := b[i]
		i++
		if marker == 0xDA || marker == 0xD9 || marker == 0x00 {
			return 1, true
		}
		if marker == 0x01 || (marker >= 0xD0 && marker <= 0xD8) {
			continue
		}
		if i+2 > len(b) {
			return 1, false
		}
		size := int(binary.BigEndian.Uint16(b[i : i+2]))
		i += 2
		if size < 2 {
			return 1, true
		}
		payloadLen := size - 2
		if i+payloadLen > len(b) {
			return 1, false
		}
		if marker == 0xE1 && payloadLen > 6 && string(b[i:i+6]) == "Exif\x00\x00" {
			return tiffOrientation(b[i+6 : i+payloadLen]), true
		}
		i += payloadLen
	}
	return 1, false
}

// tiffOrientationFromSlice 尝试在已读入内存的 TIFF 头部切片里解析 IFD0 方向。
// 当 IFD0 偏移或条目超出切片范围时返回 done=false，交由 tiffOrientationFromSeeker 定位读取。
func tiffOrientationFromSlice(b []byte) (orient int, done bool) {
	bo, off64, ok := parseTIFFHeader(b)
	if !ok {
		return 1, true
	}
	off := int(off64)
	if off+2 > len(b) {
		return 1, false
	}
	n := int(bo.Uint16(b[off : off+2]))
	if n == 0 || n > 4096 {
		return 1, true
	}
	if off+2+n*12 > len(b) {
		return 1, false
	}
	return findTIFFOrientation(bo, b[off+2:], n), true
}

// tiffOrientation 在 TIFF 结构的第一个 IFD 里找 0x0112（Orientation）。
func tiffOrientation(b []byte) int {
	bo, off64, ok := parseTIFFHeader(b)
	if !ok {
		return 1
	}
	off := int(off64)
	if off+2 > len(b) {
		return 1
	}
	n := int(bo.Uint16(b[off : off+2]))
	return findTIFFOrientation(bo, b[off+2:], n)
}
