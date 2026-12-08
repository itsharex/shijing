package main

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"time"

	"desktop/core"
)

// autoRunHours 是「自动换壁纸」的选项（小时，0 为关闭），和设置页的分段控件一一对应。
var autoRunHours = []int{0, 6, 12, 24, 168}

var modes = []string{"copy", "symlink"}

// 分辨率预设；最后一项「自定义」显示两个数字输入框。
var resPresets = []struct {
	label string
	w, h  int
}{
	{"4K", 3840, 2160},
	{"5K", 5120, 2880},
	{"2K", 2560, 1440},
	{"1080p", 1920, 1080},
}

// presetFor 是最低分辨率对应的预设下标；对不上任何预设时返回 len(resPresets)（界面上是「自定义」）。
func presetFor(minW, minH int) int {
	for i, p := range resPresets {
		if p.w == minW && p.h == minH {
			return i
		}
	}
	return len(resPresets)
}

const autosaveRetryInterval = 10 * time.Second

// configState 集中管理运行时配置、自动保存退避状态，以及供 MyGo 控件直绑的影子字段。
// 控件变化后立刻调用 syncConfigFromShadow，配置变更入口通过 applySettings / setConfig 刷新影子，保证单一真相源。
type configState struct {
	cfg           core.Config
	saved         core.Config  // 最近一次写入磁盘的配置，用来判断是否需要自动保存
	saveFailedCfg *core.Config // 最近一次保存失败的配置快照，用于失败退避、避免 60Hz 刷盘与快照风暴
	saveFailAt    time.Time
	cfgRev        uint64 // 配置变更序号：用于 publishRemote 零开销判定是否需要重新序列化快照
	saveErr       string
	prevDelete    bool   // 上一帧「删除不合格原图」的值，用来发现它被重新打开
	prevDest      string // 上一帧规范化后的壁纸文件夹，变化时清空旧目录的撤销栈

	// 以下 6 个字段仅用于 MyGo 控件直绑（NumberInput 需 *float64，Segmented 需 *int）
	num     float64
	minW    float64
	minH    float64
	modeIdx int
	preset  int // resPresets 的下标，len(resPresets) 表示自定义
	autoIdx int // autoRunHours 的下标；配置里是别的值时为 -1
}

// settingsPatch 是需要局部修改的设置项；nil 字段保持原值。
// 设置页的预设切换与手机遥控 POST /api/settings 都通过 app.applySettings 应用，
// 保证 a.cfg 与界面影子字段（num/minW/minH/modeIdx/autoIdx/preset）始终同步。
type settingsPatch struct {
	SampleCount  *int    `json:"sample_count"`
	AutoRunHours *int    `json:"auto_run_hours"`
	Delete       *bool   `json:"delete_during_filter"`
	PreferUnseen *bool   `json:"prefer_unseen"`
	Refresh      *bool   `json:"refresh_wallpaper"`
	BalanceFirst *bool   `json:"balance_first"`
	Incremental  *bool   `json:"incremental"`
	Mode         *string `json:"mode"`
	MinWidth     *int    `json:"min_width"`
	MinHeight    *int    `json:"min_height"`
	Archive      *bool   `json:"archive_enabled"`
}

// syncShadowFromConfig 从 a.cfg 刷新界面控件绑定的影子字段。
func (c *configState) syncShadowFromConfig() {
	c.num = float64(c.cfg.SampleCount)
	c.minW = float64(c.cfg.MinWidth)
	c.minH = float64(c.cfg.MinHeight)
	c.modeIdx = max(0, slices.Index(modes, c.cfg.Mode))
	c.autoIdx = slices.Index(autoRunHours, c.cfg.AutoRunHours)
	c.preset = presetFor(c.cfg.MinWidth, c.cfg.MinHeight)
}

// syncConfigFromShadow 把界面控件直绑的影子字段写回 a.cfg，消除两套表示之间的漂移。
func (c *configState) syncConfigFromShadow() {
	c.cfg.SampleCount = int(c.num)
	c.cfg.MinWidth = int(c.minW)
	c.cfg.MinHeight = int(c.minH)
	c.cfg.Mode = modes[max(0, c.modeIdx)]
	if c.autoIdx >= 0 && c.autoIdx < len(autoRunHours) {
		c.cfg.AutoRunHours = autoRunHours[c.autoIdx]
	}
}

// currentAutoRunHours 无分配返回当前生效的自动换壁纸间隔（小时，0 表示关闭）。
func (c *configState) currentAutoRunHours() int {
	if c.autoIdx >= 0 && c.autoIdx < len(autoRunHours) {
		return autoRunHours[c.autoIdx]
	}
	return c.cfg.AutoRunHours
}

// applySettings 是修改常用设置的统一入口：同时更新 a.cfg 和界面影子字段（含分辨率预设下标），
// 返回实际发生变化的字段描述列表供日志记录。调用方负责前置参数范围校验。
func (c *configState) applySettings(p settingsPatch) (changed []string) {
	c.syncConfigFromShadow()
	if n := p.SampleCount; n != nil && c.cfg.SampleCount != *n {
		c.cfg.SampleCount = *n
		c.num = float64(*n)
		changed = append(changed, "每次张数 "+strconv.Itoa(*n))
	}
	if h := p.AutoRunHours; h != nil {
		if idx := slices.Index(autoRunHours, *h); idx >= 0 && c.autoIdx != idx {
			c.cfg.AutoRunHours = autoRunHours[idx]
			c.autoIdx = idx
			changed = append(changed, "自动换 "+autoRunLabel(autoRunHours[idx]))
		}
	}
	if m := p.Mode; m != nil {
		if idx := slices.Index(modes, *m); idx >= 0 && c.modeIdx != idx {
			c.cfg.Mode = modes[idx]
			c.modeIdx = idx
			changed = append(changed, "存放方式 "+modeLabel(modes[idx]))
		}
	}
	if p.MinWidth != nil || p.MinHeight != nil {
		w, h := c.cfg.MinWidth, c.cfg.MinHeight
		if p.MinWidth != nil {
			w = *p.MinWidth
		}
		if p.MinHeight != nil {
			h = *p.MinHeight
		}
		if c.cfg.MinWidth != w || c.cfg.MinHeight != h {
			c.cfg.MinWidth, c.cfg.MinHeight = w, h
			c.minW, c.minH = float64(w), float64(h)
			// 桌面设置页的预设选择跟着同步（对不上任何预设就是「自定义」）
			c.preset = presetFor(w, h)
			changed = append(changed, fmt.Sprintf("最低分辨率 %d×%d", w, h))
		}
	}
	setBool := func(dst *bool, v *bool, name string) {
		if v != nil && *dst != *v {
			*dst = *v
			changed = append(changed, name+onOff(*v))
		}
	}
	setBool(&c.cfg.DeleteDuringFilter, p.Delete, "删除不合格原图")
	setBool(&c.cfg.PreferUnseen, p.PreferUnseen, "优先选未更换过的")
	setBool(&c.cfg.RefreshWallpaper, p.Refresh, "刷新系统壁纸")
	setBool(&c.cfg.BalanceFirst, p.BalanceFirst, "平衡采样")
	setBool(&c.cfg.Incremental, p.Incremental, "增量筛选")
	setBool(&c.cfg.ArchiveEnabled, p.Archive, "归档")
	return changed
}

// buildConfig 从界面状态生成配置（目录列表复制一份，后台运行不受界面编辑影响）。
func (c *configState) buildConfig() core.Config {
	c.syncConfigFromShadow()
	cfg := c.cfg
	cfg.FilterAndSampleDirs = slices.Clone(c.cfg.FilterAndSampleDirs)
	cfg.SampleOnlyDirs = slices.Clone(c.cfg.SampleOnlyDirs)
	cfg.Excluded = slices.Clone(c.cfg.Excluded)
	cfg.Shortcuts = maps.Clone(c.cfg.Shortcuts)
	cfg.Profiles = core.CloneProfiles(c.cfg.Profiles)
	return cfg
}

func configsEqual(c, s *core.Config) bool {
	return c.DestDir == s.DestDir &&
		c.SampleCount == s.SampleCount &&
		c.MinWidth == s.MinWidth &&
		c.MinHeight == s.MinHeight &&
		c.Mode == s.Mode &&
		c.BalanceFirst == s.BalanceFirst &&
		c.Incremental == s.Incremental &&
		c.DeleteDuringFilter == s.DeleteDuringFilter &&
		c.RefreshWallpaper == s.RefreshWallpaper &&
		c.ArchiveEnabled == s.ArchiveEnabled &&
		c.ArchiveSubdirName == s.ArchiveSubdirName &&
		c.ArchiveDirOverride == s.ArchiveDirOverride &&
		c.ArchiveSMBRoot == s.ArchiveSMBRoot &&
		c.ArchiveNFSRoot == s.ArchiveNFSRoot &&
		c.PreferUnseen == s.PreferUnseen &&
		c.AutoRunHours == s.AutoRunHours &&
		c.RemoteEnabled == s.RemoteEnabled &&
		c.ActiveProfile == s.ActiveProfile &&
		slices.Equal(c.FilterAndSampleDirs, s.FilterAndSampleDirs) &&
		slices.Equal(c.SampleOnlyDirs, s.SampleOnlyDirs) &&
		slices.Equal(c.Excluded, s.Excluded) &&
		maps.Equal(c.Shortcuts, s.Shortcuts) &&
		core.ProfilesEqual(c.Profiles, s.Profiles)
}

// configMatchesSaved 无分配比较当前界面状态与上次落盘的 saved 是否一致。
func (c *configState) configMatchesSaved() bool {
	c.syncConfigFromShadow()
	return configsEqual(&c.cfg, &c.saved)
}

// autosave 在配置变化时写盘。失败只在侧边栏提示，不弹窗打断；
// 同一份配置保存失败后按退避间隔再试，避免每帧 60Hz 刷盘并反复触发远程快照重建。
func (a *app) autosave() {
	if a.configMatchesSaved() {
		a.saveErr = ""
		a.saveFailedCfg = nil
		return
	}
	sameFailed := a.saveFailedCfg != nil && configsEqual(&a.cfg, a.saveFailedCfg)
	if sameFailed && time.Since(a.saveFailAt) < autosaveRetryInterval {
		return
	}
	if !sameFailed {
		a.cfgRev++
	}
	cfg := a.buildConfig()
	if err := core.SaveConfig(a.cfgPath, cfg); err != nil {
		a.saveErr = err.Error()
		failed := cfg
		a.saveFailedCfg = &failed
		a.saveFailAt = time.Now()
		return
	}
	a.saved, a.saveErr, a.saveFailedCfg = cfg, "", nil
}
