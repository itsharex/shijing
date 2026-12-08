package main

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/skip2/go-qrcode"
)

// remoteUIState 集中管理手机遥控服务实例、配对/重命名弹层、方案编辑草稿与远程快照发布去重状态。
type remoteUIState struct {
	remote          *remoteServer // 手机遥控服务，只在设置里打开时监听
	pairOpen        bool          // 配对码弹层是否显示
	pairCode        string        // 弹层显示的是哪一个配对码（新的请求来了重新弹出）
	qrOpen          bool          // 「扫码配对」二维码弹层是否显示
	qrCode          string        // 二维码里那个配对码（配对成功后收起弹层）
	qrBitmap        *ui.Bitmap    // 二维码图
	qrURL           string        // 二维码里的地址（shijing://pair?…）
	renameOpen      bool          // 「重命名手机」弹层是否显示
	renameFrom      string        // 改的是列表里哪一台（改之前的名字）
	renameText      string        // 输入框里的新名字
	profileDraft    string        // 设置页「新建配置方案」的名称草稿
	profileErr      string        // 新建/保存方案失败时的行内提示
	committed       bool          // 本轮 a.update 是否已执行过 commitState，防止 onMain 与 a.update 重复发布
	lastRemoteStamp remoteStamp   // 上一次发布给手机遥控的状态指纹，未变化时跳过快照序列化
	remotePublished bool          // 是否已经成功发布过至少一次快照
}

// remoteGroup 是设置页的「手机遥控」分组：开关、监听地址、配对过的手机。
func (a *app) remoteGroup(c *ui.Context) {
	t := c.Theme()
	rows := []func(){
		func() {
			help := "开启后，同一局域网内已配对的 iPhone 与 iPad 可查看进度、更换壁纸或停止运行。"
			note := ""
			if a.cfg.RemoteEnabled {
				switch port, errText := a.remote.status(); {
				case errText != "":
					note = "无法监听端口：" + errText + "。关闭后重新开启即可重试。"
				case port > 0:
					note = fmt.Sprintf("正在监听端口 %d", port)
					if ips := cachedLocalIPs(); len(ips) > 0 {
						help += fmt.Sprintf("\n在移动端打开拾景会自动发现这台 Mac；未自动发现时可手动输入 %s:%d。", ips[0], port)
					}
				}
			}
			settingRowNote(c, "允许手机遥控", help, note, func(l ui.Element) {
				ui.Switch(c, &a.cfg.RemoteEnabled).LabelledBy(l)
			})
		},
	}
	devs := a.remote.deviceList()
	for _, d := range devs {
		rows = append(rows, func() {
			note := "配对于 " + d.PairedAt.Format("2006年1月2日 15:04")
			settingRowNote(c, d.Name, "", note, func(ui.Element) {
				if d.online {
					pill(c, "已连接", t.Success)
				}
				ui.Button(c, "重命名").Label("重命名「" + d.Name + "」").OnClick(func() {
					a.renameOpen = true
					a.renameFrom = d.Name
					a.renameText = d.Name
				})
				ui.Button(c, "取消配对").Label("取消和「" + d.Name + "」的配对").OnClick(func() {
					a.remote.unpair(d.Name)
					a.toast = fmt.Sprintf("已取消和「%s」的配对", d.Name)
				})
			})
		})
	}
	if len(devs) == 0 && a.cfg.RemoteEnabled {
		rows = append(rows, func() {
			settingRowNote(c, "暂无已配对的手机", "", "在 iPhone 上打开拾景 App、选这台 Mac，这里会弹出 6 位配对码。", func(ui.Element) {})
		})
	}
	if a.cfg.RemoteEnabled {
		rows = append(rows, func() {
			settingRow(c, "扫码配对", "在手机上打开拾景 › 添加其他 Mac › 扫描二维码，扫完直接连上，不用输配对码。",
				func(ui.Element) {
					ui.Button(c, "显示二维码").OnClick(a.openQRPair)
				})
		})
	}
	group(c, "手机遥控",
		"同一局域网内已配对的手机和平板可远程控制拾景。\n从移动端更换壁纸前会先确认是否删除不合格原图。",
		rows...)
}

// renameModal 改一台已配对手机在列表里显示的名字。系统不把用户设置的设备名给 App
// （iOS 16 起要有 Apple 批准的授权），默认都是「iPhone」，只能在电脑上自己起个名字区分。
func (a *app) renameModal(c *ui.Context) {
	if !a.renameOpen {
		return
	}
	modalDialog(c, &a.renameOpen, "重命名手机", func() {
		ui.Column(c).Width(360).Gap(12).Padding(20).Children(func() {
			ui.Text(c, "重命名手机").FontSize(15).Bold()
			muted(c, "这个名字只在这里显示，用来区分几台手机和平板，手机上不用重新配对。")
			ui.TextInput(c, &a.renameText).Width(300).Label("设备名称")
			ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
				ui.Button(c, "取消").OnClick(func() { a.renameOpen = false })
				ui.Button(c, "保存").OnClick(func() {
					name := strings.TrimSpace(a.renameText)
					if name == "" {
						a.toast = "名称不能为空"
						return
					}
					if got, ok := a.remote.renameDevice(a.renameFrom, name); ok {
						a.toast = fmt.Sprintf("已改名为「%s」", got)
						a.renameOpen = false
					}
				})
			})
		})
	})
}

// openQRPair 生成一个配对请求并把二维码显示出来：手机扫一扫就完成配对（配对码就在二维码里），
// 不用电脑上再点一次确认。只有手机能在局域网里扫到，和手动输入配对码的安全性一样。
func (a *app) openQRPair() {
	if a.remote == nil {
		return
	}
	port, errText := a.remote.status()
	ips := localIPs()
	switch {
	case errText != "" || port == 0:
		a.toast = "手机遥控没有在监听，先打开「允许手机遥控」"
		return
	case len(ips) == 0:
		a.toast = "找不到这台 Mac 的局域网地址（请检查 Wi‑Fi 或网线连接）"
		return
	}
	p := a.remote.startPair("iPhone", "", true)
	a.qrURL = fmt.Sprintf("shijing://pair?h=%s&p=%d&c=%s", ips[0], port, p.code)
	img, err := qrcode.New(a.qrURL, qrcode.Medium)
	if err != nil {
		a.toast = "生成二维码失败：" + err.Error()
		return
	}
	img.DisableBorder = false
	a.qrBitmap = ui.NewBitmap(img.Image(480))
	a.qrCode = p.code
	a.qrOpen = true
}

// qrPairModal 是「扫码配对」的二维码弹层。手机扫完并配对成功后自动收起。
func (a *app) qrPairModal(c *ui.Context) {
	if a.remote == nil {
		return
	}
	// 用户关掉了弹层：这次配对作废，二维码就不再有效（期间换成别的配对请求就不动它）
	if !a.qrOpen {
		if a.qrCode != "" {
			if _, ok := a.remote.qrPair(); ok {
				a.remote.cancelPair()
			}
			a.qrCode = ""
		}
		return
	}
	// 配对成功：收起弹层（成功时的提示由 handlePairFinish 弹出）；配对码过期也收起
	if a.remote.takePaired(a.qrCode) {
		a.qrOpen, a.qrCode = false, ""
		return
	}
	if _, ok := a.remote.qrPair(); !ok {
		a.qrOpen, a.qrCode = false, ""
		// 是被另一台手机的手动配对请求顶掉的就不提示过期（那种情况会弹配对码）
		if _, _, manual := a.remote.currentPair(); !manual {
			a.toast = "配对码已过期，如需重新配对请再次点击「显示二维码」"
		}
		return
	}
	modalDialog(c, &a.qrOpen, "扫码配对", func() {
		ui.Column(c).Width(380).Gap(12).Padding(24).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "扫码配对").FontSize(17).Bold()
			ui.Image(c, a.qrBitmap).Size(220, 220).Label("配对二维码")
			muted(c, "在手机上打开拾景 ›「添加其他 Mac」› 扫描二维码。").TextAlign(ui.Center)
			ui.Text(c, "或者手动输入配对码 "+spacedCode(a.qrCode)).FontSize(13)
			muted(c, "2 分钟内有效").TextAlign(ui.Center)
		})
	})
}

// pairModal 是手机请求配对时弹出的配对码。点「拒绝」或 Esc 取消这次配对。
func (a *app) pairModal(c *ui.Context) {
	if a.remote == nil {
		return
	}
	dev, code, ok := a.remote.currentPair()
	if !ok {
		a.pairOpen, a.pairCode = false, ""
		return
	}
	if code != a.pairCode { // 新的配对请求
		a.pairCode, a.pairOpen = code, true
	}
	t := c.Theme()
	modalDialog(c, &a.pairOpen, "手机配对", func() {
		ui.Column(c).Width(380).Gap(14).Padding(24).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, iconPhone).FontSize(30).TextColor(t.Accent)
			ui.Text(c, fmt.Sprintf("「%s」请求遥控拾景", dev)).FontSize(15).Bold().TextAlign(ui.Center)
			muted(c, "在手机上输入下面的配对码。不是你的手机就点拒绝。").TextAlign(ui.Center)
			ui.Text(c, spacedCode(code)).FontSize(34).Bold().Label("配对码 " + code)
			muted(c, "2 分钟内有效").TextAlign(ui.Center)
			ui.Button(c, "拒绝").OnClick(func() { a.pairOpen = false })
		})
	})
	if !a.pairOpen {
		a.remote.cancelPair()
		a.pairCode = ""
		a.toast = "已拒绝配对"
	}
}

// spacedCode 把 123456 显示成「123 456」，好读。
func spacedCode(code string) string {
	if len(code) == 6 {
		return code[:3] + " " + code[3:]
	}
	return code
}
