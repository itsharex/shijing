package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"
)

// 客户端在等待 decodeSem 期间取消请求后，singleflight 应立即关闭 cancel 并从表里移除，
// 释放 decodeSem 后不会继续执行无意义的解码和编码。
func TestRemoteWallImageCanceledWhileQueuedBailsOut(t *testing.T) {
	h := newRemoteHarness(t)
	dest, _ := withWalls(t, h)
	imgPath := filepath.Join(dest, "c.jpg")
	rs := h.remote

	// 占满 decodeSem，迫使接下来的图片请求进入排队等待
	for range cap(rs.decodeSem) {
		rs.decodeSem <- struct{}{}
	}
	defer func() {
		for len(rs.decodeSem) > 0 {
			<-rs.decodeSem
		}
	}()

	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest(http.MethodGet, "/api/wallpapers/c.jpg/image", nil).WithContext(ctx)
	req.SetPathValue("name", "c.jpg")
	rec := httptest.NewRecorder()

	done := make(chan struct{})
	go func() {
		rs.handleWallImage(2732, false)(rec, req, "test-dev")
		close(done)
	}()

	// 等 flight 登记进 map
	deadline := time.Now().Add(2 * time.Second)
	var fl *imgFlight
	key := fmt.Sprintf("%d:%s", 2732, imgPath)
	for time.Now().Before(deadline) {
		rs.imgFlightsMu.Lock()
		fl = rs.imgFlights[key]
		rs.imgFlightsMu.Unlock()
		if fl != nil {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if fl == nil {
		t.Fatalf("未登记 imgFlight: %q (status=%d)", key, rec.Code)
	}

	// 模拟手机滑走取消请求
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatalf("取消请求后 handler 未及时返回")
	}
	select {
	case <-fl.cancel:
	default:
		t.Fatalf("无人等待时应关闭 fl.cancel")
	}
	select {
	case <-fl.done:
	case <-time.After(2 * time.Second):
		t.Fatalf("排队中的解码协程在 fl.cancel 后应立即退出，无需等 decodeSem 释放")
	}
	rs.imgFlightsMu.Lock()
	_, stillPresent := rs.imgFlights[key]
	rs.imgFlightsMu.Unlock()
	if stillPresent {
		t.Fatalf("取消后 imgFlights 不应残留旧 flight")
	}
}

// 排除名单超过内联阈值时切到虚拟化 ui.List，渲染稳定且无越界风险。
func TestExcludedSectionVirtualizedRender(t *testing.T) {
	f, tt := newFakeApp(t)
	f.page = pageLibrary
	for i := range 30 {
		f.cfg.Excluded = append(f.cfg.Excluded, fmt.Sprintf("/Volumes/Media0/set/img_%02d.jpg", i))
	}
	tt.Frame()
	if len(f.cfg.Excluded) != 30 {
		t.Fatalf("渲染不应改动 Excluded: %d", len(f.cfg.Excluded))
	}
}
