//go:build darwin

package main

import (
	"sync"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

var (
	nativeLiquidGlassOnce sync.Once
	nativeLiquidGlassOK   bool
)

// supportsNativeLiquidGlass 检测当前 macOS 是否原生支持液态玻璃（NSGlassEffectView，macOS 26 及 27+）。
// 与 MyGo 自身一致，按运行时类是否存在判断，覆盖 macOS 26 / 27 及后续版本，macOS 15 及更早系统返回 false。
func supportsNativeLiquidGlass() bool {
	nativeLiquidGlassOnce.Do(func() {
		_, _ = purego.Dlopen("/System/Library/Frameworks/AppKit.framework/AppKit", purego.RTLD_NOW|purego.RTLD_GLOBAL)
		nativeLiquidGlassOK = objc.GetClass("NSGlassEffectView") != 0
	})
	return nativeLiquidGlassOK
}
