package main

import (
	"fmt"
	"path/filepath"
	"time"

	"github.com/egoist/mygo/ui"
)

// ── 设置 ──────────────────────────────────────────────────────────────────

// pathInput 是「输入框 + 选择按钮」。
func (a *app) pathInput(c *ui.Context, value *string, label, dialogTitle string) {
	ui.Row(c).Gap(8).Children(func() {
		ui.TextInput(c, value).Grow(1).Label(label)
		if ui.Button(c, "选择…").Label(label + " 选择").Clicked() {
			a.browse(dialogTitle, func(p string) { *value = p })
		}
	})
}

func (a *app) settingsPage(c *ui.Context) {
	t := c.Theme()
	pageHeader(c, "设置", "改动会自动保存，下次运行生效。", nil)
	a.columns(c, 24, func() {
		a.profilesGroup(c)

		group(c, "输出", "",
			func() {
				wideRow(c, "壁纸文件夹", "每次运行会先清空这个文件夹，再放入新选出的图片。系统壁纸幻灯片指向这里。", func() {
					a.pathInput(c, &a.cfg.DestDir, "壁纸文件夹", "选择壁纸文件夹")
				})
			},
			func() {
				settingRow(c, "存放方式", "复制：占用磁盘空间，图库未连接时仍可正常使用。\n软链接：节省空间，但图库未连接时这些壁纸无法显示。", func(ui.Element) {
					if ui.Segmented(c, &a.modeIdx, "复制", "软链接").Changed() {
						a.syncConfigFromShadow()
					}
				})
			})

		group(c, "采样", "",
			func() {
				note := ""
				if per, total := a.estimateBytes(int(a.num)); total > 0 && a.modeIdx == 0 {
					note = fmt.Sprintf("按上一轮平均每张 %s 算，大约占 %s", humanBytes(per), humanBytes(total))
				}
				settingRowNote(c, "每次张数", "", note, func(ui.Element) {
					if ui.NumberInput(c, &a.num, 1, 9999, 10).Width(150).Label("每次张数").Changed() {
						a.syncConfigFromShadow()
					}
				})
			},
			func() {
				settingRow(c, "平衡采样",
					"优先让每个子文件夹至少入选一张，避免少数几个大文件夹占满名额。\n同时开启「优先选未更换过的」时，本轮已经换完的文件夹会跳过，整库轮完一遍后再重新参与。", func(l ui.Element) {
						ui.Switch(c, &a.cfg.BalanceFirst).LabelledBy(l)
					})
			},
			func() {
				note := ""
				if g := a.lastGood; g != nil && g.Copy.Rotated > 0 && g.Copy.Candidates > 0 {
					note = fmt.Sprintf("本轮已更换 %s / %s 张（%.0f%%）", humanCount(g.Copy.Rotated), humanCount(g.Copy.Candidates),
						float64(g.Copy.Rotated)/float64(g.Copy.Candidates)*100)
				}
				settingRowNote(c, "优先选未更换过的",
					"优先选择本轮尚未更换过的图片，减少与近期壁纸重复。\n整个图库轮换一遍后自动开始新一轮。", note, func(l ui.Element) {
						ui.Switch(c, &a.cfg.PreferUnseen).LabelledBy(l)
					})
			})

		custom := a.preset >= len(resPresets)
		resRows := []func(){
			func() {
				note := fmt.Sprintf("%d × %d", int(a.minW), int(a.minH))
				if custom {
					note = "在下面填写宽和高"
				}
				settingRowNote(c, "最低分辨率", "", note, func(ui.Element) {
					labels := make([]string, 0, len(resPresets)+1)
					for _, p := range resPresets {
						labels = append(labels, p.label)
					}
					labels = append(labels, "自定义")
					if ui.Segmented(c, &a.preset, labels...).Changed() && a.preset < len(resPresets) {
						w, h := resPresets[a.preset].w, resPresets[a.preset].h
						a.applySettings(settingsPatch{MinWidth: &w, MinHeight: &h})
					}
				})
			},
		}
		if custom {
			resRows = append(resRows, func() {
				settingRow(c, "宽 × 高", "单位是像素。", func(ui.Element) {
					if ui.NumberInput(c, &a.minW, 1, 99999, 1).Width(130).Label("最小宽度").Changed() {
						a.syncConfigFromShadow()
					}
					ui.Text(c, "×").TextColor(t.TextMuted)
					if ui.NumberInput(c, &a.minH, 1, 99999, 1).Width(130).Label("最小高度").Changed() {
						a.syncConfigFromShadow()
					}
				})
			})
		}
		group(c, "画质要求", "仅选择横屏（宽高比大于 1.1）且分辨率不低于设定值的图片。", resRows...)
		a.archiveGroup(c)
	}, func() {

		group(c, "筛选", "只作用于「筛选 + 采样」目录。",
			func() {
				note, noteColor := "", t.TextMuted
				if a.cfg.DeleteDuringFilter {
					note, noteColor = "不合格的原图会被删除，不可撤销", t.Warning
				}
				settingRowNoteColor(c, "删除不合格原图", "关闭时仅检查并记录不合格图片，不删除原文件。", note, noteColor, func(l ui.Element) {
					if a.cfg.DeleteDuringFilter {
						ui.Icon(c, iconAlert).FontSize(14).TextColor(t.Warning)
					}
					ui.Switch(c, &a.cfg.DeleteDuringFilter).LabelledBy(l)
				})
			},
			func() {
				settingRow(c, "增量筛选", "跳过上次检查后没有变化的文件夹，只检查新增或修改过的。", func(l ui.Element) {
					ui.Switch(c, &a.cfg.Incremental).LabelledBy(l)
				})
			})

		group(c, "自动换壁纸", "应用运行期间（关闭窗口后仍在后台运行），按设定间隔自动更换一批壁纸。\n自动运行不删除原图，仅在手动点击「换一批壁纸」时执行删除。",
			func() {
				note := ""
				if next := a.nextAutoRun(); !next.IsZero() {
					note = "下一次：" + formatNextAuto(next, time.Now())
				}
				settingRowNote(c, "间隔", "从上次运行开始计时。", note, func(ui.Element) {
					labels := make([]string, len(autoRunHours))
					for i, h := range autoRunHours {
						labels[i] = autoRunLabel(h)
					}
					if ui.Segmented(c, &a.autoIdx, labels...).Label("自动换壁纸间隔").Changed() {
						a.syncConfigFromShadow()
					}
				})
			})

		group(c, "系统", "",
			func() {
				settingRow(c, "刷新系统壁纸", "更换壁纸后重启 macOS 壁纸服务，避免系统继续轮换已移除的旧图。", func(l ui.Element) {
					ui.Switch(c, &a.cfg.RefreshWallpaper).LabelledBy(l)
				})
			})

		group(c, "配置文件", "",
			func() {
				settingRowNote(c, "config.json", "", a.cfgPath, func(ui.Element) {
					iconButton(c, iconExternal, "在 Finder 中显示").OnClick(func() {
						a.openPath(filepath.Dir(a.cfgPath))
					})
					ui.Button(c, "导入配置…").OnClick(a.importConfig)
				})
			})

		a.remoteGroup(c)
	}).Disabled(a.running)
}

// archiveGroup 是设置里的「归档」分组：开关一行，打开后才显示位置和跨挂载点换算。
func (a *app) archiveGroup(c *ui.Context) {
	rows := []func(){
		func() {
			settingRow(c, "启用归档", "把每次选中的图片在图库旁另存一份链接，方便集中查看。\n优先建硬链接（不占额外空间），不支持时改用软链接；每次换壁纸前清空上一批归档。", func(l ui.Element) {
				ui.Switch(c, &a.cfg.ArchiveEnabled).LabelledBy(l)
			})
		},
	}
	if a.cfg.ArchiveEnabled {
		rows = append(rows,
			func() {
				settingRow(c, "归档文件夹名", "归档子文件夹的名称，将创建在下方指定的归档位置中。", func(ui.Element) {
					ui.TextInput(c, &a.cfg.ArchiveSubdirName).Width(220).Label("归档文件夹名")
				})
			},
			func() {
				wideRow(c, "归档位置", "选填。留空时建在各图库目录的上一级；填了 NFS 根目录时，建在 NFS 根目录下。", func() {
					a.pathInput(c, &a.cfg.ArchiveDirOverride, "归档位置", "选择归档位置（留空时默认使用各图库目录的上一级）")
				})
			},
			func() {
				wideRow(c, "SMB / NFS 路径映射", "选填，留空时直接使用图库原路径。\n"+
					"SMB 挂载不支持硬链接。同一个共享目录同时挂了 NFS 时，填好两边的根目录，归档会改在 NFS 路径下建硬链接（不占空间，Windows 也能读）。\n"+
					"采样与复制仍使用图库原路径。", func() {
					ui.Column(c).Gap(10).Children(func() {
						mountFlow(c, a.cfg.ArchiveSMBRoot, a.cfg.ArchiveNFSRoot)
						a.pathInput(c, &a.cfg.ArchiveSMBRoot, "SMB 根路径", "选择 SMB 挂载根目录")
						a.pathInput(c, &a.cfg.ArchiveNFSRoot, "NFS 根路径", "选择对应的 NFS 挂载根目录")
					})
				})
			})
	}
	group(c, "归档", "", rows...)
}

// mountFlow 画出 SMB → NFS 的换算关系。
func mountFlow(c *ui.Context, smb, nfs string) {
	t := c.Theme()
	node := func(kind, path string, color ui.Color) {
		ui.Column(c).Grow(1).Basis(0).MinWidth(0).Gap(2).Padding(10, 12).Radius(9).
			Background(color.Alpha(0.08)).Border(1, color.Alpha(0.22)).Children(func() {
			ui.Text(c, kind).FontSize(11).Bold().TextColor(color)
			if path == "" {
				path = "未设置"
			}
			ui.Text(c, path).FontSize(12.5).SingleLine()
		})
	}
	ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
		node("SMB · 采样和复制", smb, t.TextMuted)
		ui.Icon(c, iconArrowRight).FontSize(16).TextColor(t.TextMuted)
		node("NFS（用于创建归档硬链接）", nfs, t.Accent)
	})
}
