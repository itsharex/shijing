import Foundation

#if DEBUG
// MARK: - 演示模式（只在 Debug 构建里）：启动参数带 -demo / -demoRunning 时不连真的 Mac，
// 直接显示一份假状态，用来在模拟器里截图检查布局。
extension RemoteSession {
    static var demoMode: String? {
        let args = ProcessInfo.processInfo.arguments
        if args.contains("-demoRunning") { return "running" }
        return args.contains("-demo") || args.contains("-demoPreview") || args.contains("-demoSlideshow") ? "idle" : nil
    }

    static func demo(_ mode: String, store: MacStore) -> RemoteSession {
        let mac = SavedMac(name: "演示 Mac", serviceName: nil, host: "192.168.1.20", port: 52819)
        let s = RemoteSession(mac: mac, store: store)
        let running = mode == "running"
        let now = Date().timeIntervalSince1970
        s.state = RemoteState(
            version: "0.3.7", eyebrow: running ? "正在更换壁纸" : "当前壁纸 · 11月11日 15:04 更换",
            title: running ? "正在更换壁纸…" : "已更换 300 张壁纸",
            running: running, stopping: false, steps: ["filter", "scan", "copy", "refresh"],
            stage: running ? "copy" : nil, done: running ? 128 : 0, total: running ? 300 : 0,
            fraction: running ? 128.0 / 300 : -1, label: running ? "复制 128 / 300 张 · 还剩约 1 分钟" : nil,
            lastLine: running ? "[风景/冰岛] ✅ 已复制: 风景-冰岛-0423.jpg" : nil,
            runDelete: true, rejected: 3, deleted: 3, deleteFailed: 0,
            blocked: nil, unmounted: 0, willDelete: true,
            deleteNote: "此操作会删除图库中的不合格原图：会检查「筛选 + 采样」中的 2 个目录，删除竖屏、正方形和低于 3840×2160 的图片，不可撤销。",
            last: running ? nil : LastRun(at: now - 3600, status: "ok", error: nil, selected: 300, copied: 300, failed: 0,
                                         elapsed: 73, brief: "重合 4% · 删 3 张",
                                         detail: "和上一轮相比：新更换 288 张，重复 12 张（重合率 4%）\n筛选删除 3 张\n覆盖 300 / 415 个文件夹（另有 42 个本轮已轮完）\n整库轮换进度：15,034 / 28,305 张（53%）"),
            nextAuto: now + 6 * 3600, wallpapers: 300, wallsRev: "demo", dest: "~/Pictures/Wallpapers0", sampleCount: 300, libraryDirs: 3,
            rotated: 15034, candidates: 28305)
        s.state?.settings = RemoteSettings(
            sampleCount: 300, autoRunHours: 6, autoOptions: [0, 6, 12, 24, 168],
            deleteDuringFilter: true, preferUnseen: true, refreshWallpaper: true,
            balanceFirst: true, incremental: true, mode: "copy", minWidth: 3840, minHeight: 2160,
            minPresets: [
                ResolutionPreset(label: "4K", w: 3840, h: 2160),
                ResolutionPreset(label: "5K", w: 5120, h: 2880),
                ResolutionPreset(label: "2K", w: 2560, h: 1440),
                ResolutionPreset(label: "1080p", w: 1920, h: 1080),
            ],
            archiveEnabled: true, archiveSubdir: "_WallpaperArchive", archiveDir: "")
        s.state?.dirs = [
            LibraryDir(path: "~/Media0/风景", filter: true, mount: "ok", images: 12840, folders: 415, deleted: 12),
            LibraryDir(path: "~/Media0/收藏", filter: false, mount: "ok", images: 3120, folders: 57, deleted: 0),
            LibraryDir(path: "~/Media0/旧图", filter: true, mount: "missing", images: 0, folders: 0, deleted: 0),
        ]
        s.state?.undoName = running ? nil : "风景-京都-0012.jpg"
        s.state?.excluded = 12
        // 截图用：-demoProfiles 摆出多套配置方案
        if ProcessInfo.processInfo.arguments.contains("-demoProfiles") {
            s.state?.activeProfile = "日常风景"
            s.state?.profiles = [
                ConfigProfile(name: "日常风景", sampleCount: 300, minWidth: 3840, minHeight: 2160, libraryDirs: 2, mode: "copy", willDelete: true),
                ConfigProfile(name: "暗色极简", sampleCount: 80, minWidth: 5120, minHeight: 2880, libraryDirs: 1, mode: "copy", willDelete: false),
            ]
        }
        // 截图用：-demoPending 摆出「图库没连上，删除原图在电脑上排队」的样子
        if ProcessInfo.processInfo.arguments.contains("-demoPending") {
            s.state?.pending = 2
            s.state?.pendingItems = [
                PendingItem(path: "/Volumes/Media0/风景/京都/0163.jpg", display: "~/Media0/风景/京都/0163.jpg",
                            wall: "风景-京都-0012.jpg", at: now - 600),
                PendingItem(path: "/Volumes/Media0/风景/冰岛/0288.jpg", display: "~/Media0/风景/冰岛/0288.jpg",
                            wall: "风景-冰岛-0077.jpg", at: now - 300),
            ]
        }
        s.connection = .live
        let places = ["冰岛", "阿尔卑斯", "京都", "黄石", "新西兰", "巴塔哥尼亚", "挪威", "托斯卡纳", "大理", "落基山"]
        s.walls = (0..<300).map { i in
            Wallpaper(name: "风景-\(places[i % places.count])-\(String(format: "%04d", i)).jpg",
                      source: i % 7 == 6 ? nil : "/Volumes/Media0/风景/\(places[i % places.count])/\(String(format: "%04d", i)).jpg")
        }
        s.wallsRev = "demo"
        s.heroName = s.walls.first?.name // 和真的桌面一样给一张横幅图
        // 截图用：-demoQueue / -demoQueuePage 在连着的状态下摆出「待处理操作」（含待确认删除原图）和概览上的提醒
        if ProcessInfo.processInfo.arguments.contains("-demoQueue")
            || ProcessInfo.processInfo.arguments.contains("-demoQueuePage") { s.seedQueuedForDemo() }
        // 截图用：-demo -demoOffline 显示「离线，显示的是上次同步的壁纸」的样子
        if ProcessInfo.processInfo.arguments.contains("-demoOffline") {
            s.connection = .offline("无法连接到这台 Mac：确认 Mac 未休眠、拾景正在运行、设置中已打开「允许手机遥控」，手机与 Mac 处于同一网络。")
            s.snapshotAt = Date().addingTimeInterval(-3 * 3600 - 2400)
            // 顺便把演示图写入磁盘缓存，使「离线也能看图」逻辑实际执行一遍（读取的是磁盘，而不是内存里的演示图）
            ImageStore.shared.seedDiskCache(macID: mac.id.uuidString, names: s.walls.prefix(24).map(\.name), hero: s.heroName)
            s.seedQueuedForDemo()
            // 记录页：存一份演示数据，断线时记录页显示的就是它
            let at = Date().addingTimeInterval(-3 * 3600 - 2400)
            OfflineStore.shared.saveRecord(mac.id.uuidString, .log, [
                "[风景/冰岛] ✅ 已复制: 风景-冰岛-0423.jpg",
                "[风景/京都] ✅ 已复制: 风景-京都-0011.jpg",
                "[筛选] 风景/落基山 没有变化，跳过 12 个文件夹",
            ], at: at)
            OfflineStore.shared.saveRecord(mac.id.uuidString, .deletions, DeletionList(
                total: 3, filter: 2, manual: 1,
                items: [
                    Deletion(at: now - 3600, name: "0163.jpg", dir: "/Volumes/Media0/风景/京都", reason: "竖屏"),
                    Deletion(at: now - 4000, name: "0288.jpg", dir: "/Volumes/Media0/风景/冰岛", reason: "分辨率不足"),
                    Deletion(at: now - 86400, name: "0512.jpg", dir: "/Volumes/Media0/风景/阿尔卑斯", reason: "手动删除"),
                ]), at: at)
            OfflineStore.shared.saveRecord(mac.id.uuidString, .excluded, [
                ExcludedItem(path: "/Volumes/Media0/风景/京都/0163.jpg", display: "~/Media0/风景/京都/0163.jpg"),
                ExcludedItem(path: "/Volumes/Media0/风景/大理/0077.jpg", display: "~/Media0/风景/大理/0077.jpg"),
            ], at: at)
        } else {
            ImageStore.shared.demo = true
        }
        return s
    }
}
#endif
