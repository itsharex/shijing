import AppIntents
import ImageIO
import SwiftUI
import UIKit
import WidgetKit

@main
struct ShiJingWidgets: WidgetBundle {
    var body: some Widget {
        StatusWidget()
        PhotoWidget()
        if #available(iOS 18.0, *) {
            RunControl()
        }
    }
}

// MARK: - 两种小组件

/// 功能小组件：背景是当前壁纸里的一张（按设定的间隔换），上面是 Mac 上拾景的状态和「换一批」/「停止」按钮。
/// 锁定屏幕上（圆形 / 矩形 / 一行字）只显示状态。连的是 App 里选中的那台 Mac（共享钥匙串里的 CurrentMac）。
struct StatusWidget: Widget {
    var body: some WidgetConfiguration {
        AppIntentConfiguration(kind: "status", intent: StatusWidgetConfig.self, provider: StatusProvider()) { entry in
            StatusView(entry: entry)
                .widgetURL(entry.openURL)
                .containerBackground(for: .widget) { WidgetBackdrop(entry: entry) }
        }
        .configurationDisplayName("拾景")
        .description("查看壁纸状态并一键更换，背景轮播当前壁纸，长按可调整轮播间隔。")
        .supportedFamilies(WidgetFamilies.status)
        .contentMarginsDisabled()
    }
}

/// 壁纸小组件：只显示当前壁纸里的一张，按设定的间隔换。点一下在拾景里打开这张的大图。
struct PhotoWidget: Widget {
    var body: some WidgetConfiguration {
        AppIntentConfiguration(kind: "photo", intent: PhotoWidgetConfig.self, provider: PhotoProvider()) { entry in
            PhotoView(entry: entry)
                .widgetURL(entry.openURL)
                .containerBackground(for: .widget) { WidgetBackdrop(entry: entry, dim: false) }
        }
        .configurationDisplayName("拾景壁纸")
        .description("轮播 Mac 当前的壁纸。长按可调整间隔，轻点查看大图。")
        .supportedFamilies(WidgetFamilies.photo)
        .contentMarginsDisabled()
    }
}

/// 控制中心 / 锁定屏幕底部 / 操作按钮里的「换一批壁纸」。
@available(iOS 18.0, *)
struct RunControl: ControlWidget {
    var body: some ControlWidgetConfiguration {
        StaticControlConfiguration(kind: "com.love1017best.shijing.ios.run") {
            ControlWidgetButton(action: RunWallpaperIntent()) {
                Label("换一批壁纸", systemImage: "shuffle")
            }
        }
        .displayName("换一批壁纸")
        .description("让 Mac 上的拾景换一批新壁纸（不删原图）。")
    }
}

// MARK: - 长按「编辑小组件」里的选项

enum RotateInterval: Int, AppEnum {
    case m1 = 60, m5 = 300, m15 = 900, m30 = 1800, h1 = 3600, h3 = 10800, h6 = 21600, h12 = 43200, d1 = 86400

    static let typeDisplayRepresentation: TypeDisplayRepresentation = "换图间隔"
    static let caseDisplayRepresentations: [RotateInterval: DisplayRepresentation] = [
        .m1: "1 分钟", .m5: "5 分钟", .m15: "15 分钟", .m30: "30 分钟", .h1: "1 小时",
        .h3: "3 小时", .h6: "6 小时", .h12: "12 小时", .d1: "1 天",
    ]
}

struct StatusWidgetConfig: WidgetConfigurationIntent {
    static let title: LocalizedStringResource = "拾景"
    static let description = IntentDescription("背景每隔多久换一张壁纸。")

    @Parameter(title: "背景换图间隔", default: .m15)
    var interval: RotateInterval
}

struct PhotoWidgetConfig: WidgetConfigurationIntent {
    static let title: LocalizedStringResource = "拾景壁纸"
    static let description = IntentDescription("设置壁纸轮播间隔与文件名显示。")

    @Parameter(title: "换图间隔", default: .m15)
    var interval: RotateInterval

    @Parameter(title: "显示文件名", default: false)
    var showName: Bool
}

// MARK: - 时间线

struct StatusProvider: AppIntentTimelineProvider {
    func placeholder(in context: Context) -> Entry { .sample }

    func snapshot(for configuration: StatusWidgetConfig, in context: Context) async -> Entry {
        await TimelineMaker.make(context, interval: configuration.interval, photo: false, preview: true).entries.first ?? .sample
    }

    func timeline(for configuration: StatusWidgetConfig, in context: Context) async -> Timeline<Entry> {
        await TimelineMaker.make(context, interval: configuration.interval, photo: false, preview: false)
    }
}

struct PhotoProvider: AppIntentTimelineProvider {
    func placeholder(in context: Context) -> Entry { .sample }

    func snapshot(for configuration: PhotoWidgetConfig, in context: Context) async -> Entry {
        var e = await TimelineMaker.make(context, interval: configuration.interval, photo: true, preview: true).entries.first ?? .sample
        e.showName = configuration.showName
        return e
    }

    func timeline(for configuration: PhotoWidgetConfig, in context: Context) async -> Timeline<Entry> {
        let t = await TimelineMaker.make(context, interval: configuration.interval, photo: true, preview: false)
        let entries = t.entries.map { e in
            var e = e
            e.showName = configuration.showName
            return e
        }
        return Timeline(entries: entries, policy: t.policy)
    }
}

/// 两种小组件共用：取状态和壁纸列表（取不到就用上次缓存的），按换图间隔排几张背景。
///
/// 背景图在小组件自己的缓存目录里存一份缩好的 JPEG（按 Mac、文件名、像素尺寸），
/// 时间线里只放文件路径、显示时才解码：小组件进程内存只有几十 MB，不能把几张大图一起放在内存里。
/// 不在局域网里、Mac 睡着时，用缓存的状态和已经下过的图接着轮换，标上「离线」，一刻钟后再试。
enum TimelineMaker {
    /// 系统给小组件的时间不多（几十秒），超了直接把扩展杀掉，屏幕上是**一块空白**，要等下一次刷新才恢复。
    /// 所以整条时间线自己限时：状态和列表各 6 秒，设图最多几张，到点没下到的图就留空（显示渐变），状态照常给。
    private static let budget: TimeInterval = 20
    private static let fastTimeout: TimeInterval = 6
    /// 一次时间线最多新下几张图：第一次添加小组件时一张缓存都没有，排 60 张不该下 60 次
    private static let maxNewDownloads = 8
    /// 缓存池的下限：这一批壁纸比这个少时就留这一批的张数，多出来的旧批次、旧档位按下面 `prune` 的规则清掉
    private static let poolTarget = 48

    static func make(_ context: TimelineProviderContext, interval: RotateInterval, photo: Bool, preview: Bool) async -> Timeline<Entry> {
        let now = Date()
        let deadline = now.addingTimeInterval(budget)
        guard var mac = CurrentMac.load() else {
            return Timeline(entries: [Entry(problem: "打开拾景配对一台 Mac")], policy: .after(now.addingTimeInterval(3600)))
        }
        var key = mac.cacheKey
        let legacyKey = "\(mac.host):\(mac.port)"
        var altKey: String? = legacyKey != key ? legacyKey : nil
        let accessory = context.family.isAccessory

        // 1. 状态和列表：在线就取新的并缓存，连不上且未离线时尝试短时 Bonjour 重定位，仍取不到用缓存
        var snap: WidgetCache.Snapshot?
        var offlineSince: Date?
        var problem: String?
        var client: APIClient?
        // App 里打开了离线模式（或只有蜂窝网络且打开了「使用蜂窝网络时离线」）：不发请求，直接用缓存
        let held = await OfflinePrefs.holdNow()
        let reqTimeout: TimeInterval = preview ? 2.0 : fastTimeout
        do {
            if held { throw CancellationError() }
            var c = try mac.client()
            let state: RemoteState
            do {
                state = try await c.state(timeout: reqTimeout)
            } catch {
                // 旧 IP 连不上时在剩余预算内短时按 Bonjour 寻找新地址，核对后回写共享钥匙串并重试；
                // 小组件画廊预览（preview）跳过 Bonjour 扫描，避免阻塞画廊并拉高并发内存。
                if !preview, MacRelocator.isNetworkFailure(error),
                   let recovered = await MacRelocator.recoverCurrentMac(mac, timeout: 3.0) {
                    mac = recovered
                    key = mac.cacheKey
                    altKey = legacyKey != key ? legacyKey : nil
                    c = try mac.client()
                    state = try await c.state(timeout: reqTimeout)
                } else {
                    throw error
                }
            }
            // 先读一次本地缓存：wallsRev 与电脑一致时直接复用缓存列表，省去 /api/wallpapers 往返；
            // 锁定屏幕上的功能小组件不用图，不拉列表。
            let cachedList = (WidgetCache.load(key) ?? (legacyKey != key ? WidgetCache.load(legacyKey) : nil))?.list
            let list: WallpaperList?
            if photo || !accessory {
                if let cachedList, let rev = state.wallsRev, !rev.isEmpty, cachedList.rev == rev {
                    list = cachedList
                } else {
                    list = (try? await c.wallpapers(timeout: reqTimeout)) ?? cachedList
                }
            } else {
                list = cachedList
            }
            snap = WidgetCache.Snapshot(state: state, list: list, at: now)
            WidgetCache.save(snap!, key)
            client = c
            if !preview { RunNotifier.observe(new: state, mac: mac.name, macKey: key) }
        } catch APIError.unauthorized {
            problem = "配对已失效，打开拾景重新配对"
        } catch {
            snap = WidgetCache.load(key) ?? (legacyKey != key ? WidgetCache.load(legacyKey) : nil)
            offlineSince = snap?.at
            if snap == nil {
                problem = held ? "离线模式：手机上尚无缓存" : "无法连接 \(mac.name)，Mac 可能处于睡眠状态或不在同一网络"
            }
        }

        var base = Entry(date: now, mac: mac.name, state: snap?.state, problem: problem)
        base.offlineSince = offlineSince
        let retry = now.addingTimeInterval(15 * 60)
        guard let snap, !(accessory && !photo) else {
            let running = snap?.state.running == true
            return Timeline(entries: [base], policy: .after(running ? now.addingTimeInterval(60) : retry))
        }

        // 2. 这段时间里依次显示哪几张：按「第几个间隔」挑，同一个间隔里重新取时间线还是同一张
        let step = TimeInterval(interval.rawValue)
        let running = snap.state.running && !photo
        // 一次排多久：1、5 分钟这种短间隔排 1 小时（1 分钟就是 60 条，之后靠系统再刷新接着排），其余排 2 小时；最多 60 条
        let horizon: TimeInterval = step <= 300 ? 3600 : 7200
        // 状态小组件每条都要带一份状态（几 KB），条数多了整条时间线会大得系统不渲染；壁纸小组件条目轻，可以多排
        let maxEntries = photo ? 60 : 12
        let count = preview || running ? 1 : min(maxEntries, max(2, Int((horizon / step).rounded(.up))))
        let slot0 = Int(now.timeIntervalSince1970 / step)
        let px = pixels(context)
        // 过滤手机离线队列里已标记待处理（删除原图 / 移出 / 不再选）的壁纸，避免继续出现在小组件轮播中
        let hidden = HiddenWalls.load(macKey: key)
        let rawNames = snap.list?.items.map(\.name) ?? []
        let allNames = hidden.isEmpty ? rawNames : rawNames.filter { !hidden.contains($0) }
        // 缓存池尽量留住这一批的全部：1 分钟一换时 48 张轮得太快，也没法离线看完整一批。
        // 一次时间线只新下 `maxNewDownloads` 张，池子小的时候每 15 分钟接着补，慢慢补满。
        let poolTarget = max(Self.poolTarget, allNames.count)
        // 单次遍历缓存目录建立文件名与 mtime 索引，避免时间线构建和 prune 期间触发上千次 fileExists / touch 系统调用。
        var dirIndex = WidgetCache.DirectoryIndex.scan()
        var touchedFiles: Set<String> = []
        // 手机（小组件自己的缓存目录）里已经存下来的图优先：轮换主要在这些图里转，1 分钟一换也不用等网络。
        // 离线时只有这一份；在线时算「本地缓存池」，池子还小就在后面用剩下的时间慢慢补。
        let cachedNames = allNames.filter { dirIndex.hasImage(key, legacyKey: altKey, $0, px) }
        let coldStart = cachedNames.isEmpty
        let names = coldStart ? (client == nil ? [] : allNames) : cachedNames
        let entryCount = names.isEmpty ? 1 : count
        var downloadedNames: [String] = []
        var downloadedSet: Set<String> = []
        var entries: [Entry] = []
        var newDownloads = 0
        for i in 0..<entryCount {
            var e = base
            e.date = i == 0 ? now : Date(timeIntervalSince1970: Double(slot0 + i) * step)
            // 壁纸小组件只看图，不需要每条都带一份完整状态：60 条 × 几 KB 会让整条时间线大到系统不渲染
            // （屏幕上一直是一块占位骨架，v0.3.145 踩过）
            if photo, i > 0 { e.state = nil }
            if !names.isEmpty {
                // 冷缓存且本轮新下载配额已用完时，复用到手的新缓存轮播，避免余下条目全成空白占位
                let budgetExhausted = newDownloads >= maxNewDownloads || Date() >= deadline
                let pool = (coldStart && budgetExhausted && !downloadedNames.isEmpty) ? downloadedNames : names
                let name = pool[pick(slot0 + i, pool.count)]
                e.wallName = name
                // 已经缓存上的直接用；没缓存的最多再下几张，其余的下次刷新再补
                var canDownload = false
                if !dirIndex.hasImage(key, legacyKey: altKey, name, px), !budgetExhausted {
                    canDownload = true
                    newDownloads += 1
                }
                e.imageFile = await image(
                    key, legacyKey: altKey, name, px,
                    client: canDownload ? client : nil,
                    hasHero: snap.list?.hero != nil,
                    deadline: deadline,
                    index: &dirIndex,
                    touched: &touchedFiles,
                    now: now
                )
                if coldStart, e.imageFile != nil, downloadedSet.insert(name).inserted {
                    downloadedNames.append(name)
                }
            }
            entries.append(e)
        }

        // 2.1 缓存池子还小的时候，用剩下的时间再存几张进来：池子越大，短间隔轮换的选择越多。
        // 小组件画廊预览（preview）只需要 1 张图，不跑 8 张补池和缓存清理，防止多个尺寸并发预览撞上 30MB 内存上限。
        if !preview, client != nil, cachedNames.count < poolTarget {
            for name in allNames where !dirIndex.hasImage(key, legacyKey: altKey, name, px) {
                guard newDownloads < maxNewDownloads, Date() < deadline else { break }
                newDownloads += 1
                _ = await image(
                    key, legacyKey: altKey, name, px,
                    client: client,
                    hasHero: snap.list?.hero != nil,
                    deadline: deadline,
                    index: &dirIndex,
                    touched: &touchedFiles,
                    now: now
                )
            }
        }

        // 3. 什么时候再取：离线一刻钟后重试；运行中一分钟；缓存池还没填满时也早点再来（1 分钟轮换要多备几张图）；
        //    功能小组件最多半小时刷一次状态；壁纸小组件轮完或 6 小时
        let end = Date(timeIntervalSince1970: Double(slot0 + count) * step)
        let filling = client != nil && cachedNames.count < poolTarget
        let next: Date = if client == nil {
            retry
        } else if running {
            now.addingTimeInterval(60)
        } else if filling {
            min(end, now.addingTimeInterval(15 * 60))
        } else {
            min(end, now.addingTimeInterval(photo ? 6 * 3600 : 30 * 60))
        }
        if !preview {
            WidgetCache.prune(keep: max(Self.poolTarget, rawNames.count), activeKey: key, online: client != nil, index: dirIndex)
        }
        return Timeline(entries: entries, policy: .after(next))
    }

    /// 第 slot 个间隔显示第几张：在整个壁纸文件夹里跳着取，看着随机，但同一个间隔总是同一张。
    private static func pick(_ slot: Int, _ count: Int) -> Int {
        var x = UInt64(truncatingIfNeeded: slot) &* 0x9E37_79B9_7F4A_7C15
        x ^= x >> 29
        return Int(x % UInt64(count))
    }

    /// 背景图要多少像素：按小组件实际尺寸（3 倍屏、宽图铺满高的小组件时按 16:10 算宽），封顶 1000。
    /// 别再往上加：大尺寸小组件的 1800 档图在渲染进程里要十几 MB，超过小组件渲染的内存限制，
    /// 结果是背景退回渐变、内容被系统涂成占位骨架（v0.3.149 实测）。systemLarge 也就 1050 px 宽，1000 够。
    /// 取整到 200 一档，缓存好命中。
    private static func pixels(_ context: TimelineProviderContext) -> Int {
        let s = context.displaySize
        let need = max(s.width, s.height * 1.6) * 3
        return min(WidgetCache.maxPx, max(WidgetCache.minPx, Int((need / 200).rounded(.up)) * 200))
    }

    /// 缓存里有就直接用（含旧版 host:port 缓存键回退与原地迁移）；没有且在线就下载（横幅尺寸，旧版桌面端退回缩略图）、缩好存起来。
    /// 超时按剩下的时间预算压短：慢慢传的时候宁可这张先空着，也不能让整个时间线拖过系统的上限。
    private static func image(
        _ key: String, legacyKey: String?, _ name: String, _ px: Int,
        client: APIClient?, hasHero: Bool, deadline: Date,
        index: inout WidgetCache.DirectoryIndex, touched: inout Set<String>, now: Date
    ) async -> URL? {
        if let existing = index.cachedImageFile(key, legacyKey: legacyKey, name, px) {
            let fname = existing.lastPathComponent
            // 每张图在单次时间线中至多 touch 一次，且 mtime 在 1 小时内不重复写磁盘元数据
            if touched.insert(fname).inserted {
                let mtime = index.mtimes[fname] ?? .distantPast
                if now.timeIntervalSince(mtime) > 3600 {
                    WidgetCache.touch(existing, now: now)
                    index.mtimes[fname] = now
                }
            }
            return existing
        }
        let file = WidgetCache.imageFile(key, name, px)
        guard let client else { return nil }
        let remaining = deadline.timeIntervalSinceNow
        guard remaining > 1 else { return nil }
        let kinds: [ImageKind] = hasHero ? [.hero, .thumb] : [.thumb]
        for kind in kinds {
            if let data = try? await client.imageData(name, kind: kind, timeout: max(2, min(remaining, 12))),
               let jpeg = downsample(data, maxPixels: px) {
                try? jpeg.write(to: file, options: .atomic)
                index.record(file, mtime: now)
                return file
            }
        }
        return nil
    }

    /// 解码时直接缩到目标尺寸，再存成 JPEG；用 autoreleasepool 及时回收中间位图，避免连续缩图顶破扩展 30MB 内存限制。
    private static func downsample(_ data: Data, maxPixels: Int) -> Data? {
        autoreleasepool {
            let srcOpts = [kCGImageSourceShouldCache: false] as CFDictionary
            guard let src = CGImageSourceCreateWithData(data as CFData, srcOpts) else { return nil }
            let opts: [CFString: Any] = [
                kCGImageSourceCreateThumbnailFromImageAlways: true,
                kCGImageSourceThumbnailMaxPixelSize: maxPixels,
                kCGImageSourceCreateThumbnailWithTransform: true,
                kCGImageSourceShouldCache: false,
            ]
            guard let cg = CGImageSourceCreateThumbnailAtIndex(src, 0, opts as CFDictionary) else { return nil }
            return UIImage(cgImage: cg).jpegData(compressionQuality: 0.85)
        }
    }
}

/// 小组件自己的缓存目录（免费签名没有 App Groups，和 App 不共享，也用不着共享）。
enum WidgetCache {
    struct Snapshot: Codable {
        var state: RemoteState
        var list: WallpaperList?
        var at: Date
    }

    static let dir: URL = {
        let d = FileManager.default.urls(for: .cachesDirectory, in: .userDomainMask)[0].appending(path: "widget", directoryHint: .isDirectory)
        try? FileManager.default.createDirectory(at: d, withIntermediateDirectories: true)
        return d
    }()

    private static func hash(_ s: String) -> String {
        var h: UInt64 = 0xcbf2_9ce4_8422_2325
        for b in s.utf8 { h = (h ^ UInt64(b)) &* 0x100_0000_01b3 }
        return String(h, radix: 36)
    }

    private static func stateFile(_ key: String) -> URL { dir.appending(path: "state-\(hash(key)).json") }

    static func save(_ s: Snapshot, _ key: String) {
        if let data = try? LocalJSONCodec.makeEncoder().encode(s) { try? data.write(to: stateFile(key), options: .atomic) }
    }

    static func load(_ key: String) -> Snapshot? {
        (try? Data(contentsOf: stateFile(key))).flatMap { try? LocalJSONCodec.makeDecoder().decode(Snapshot.self, from: $0) }
    }

    static func imageFileName(_ key: String, _ name: String, _ px: Int) -> String {
        "img-\(hash(key + "|" + name))-\(px).jpg"
    }

    static func imageFile(_ key: String, _ name: String, _ px: Int) -> URL {
        dir.appending(path: imageFileName(key, name, px))
    }

    /// 一次目录遍历建立的内存索引，供单次时间线构建复用（免重复 fileExists 与二次扫盘）。
    struct DirectoryIndex {
        var byName: [String: URL]
        var mtimes: [String: Date]

        static func scan() -> DirectoryIndex {
            let fm = FileManager.default
            guard let files = try? fm.contentsOfDirectory(at: WidgetCache.dir, includingPropertiesForKeys: [.contentModificationDateKey]) else {
                return DirectoryIndex(byName: [:], mtimes: [:])
            }
            var byName: [String: URL] = [:]
            var mtimes: [String: Date] = [:]
            byName.reserveCapacity(files.count)
            mtimes.reserveCapacity(files.count)
            for f in files {
                let name = f.lastPathComponent
                byName[name] = f
                mtimes[name] = (try? f.resourceValues(forKeys: [.contentModificationDateKey]).contentModificationDate) ?? .distantPast
            }
            return DirectoryIndex(byName: byName, mtimes: mtimes)
        }

        func hasImage(_ key: String, legacyKey: String?, _ name: String, _ px: Int) -> Bool {
            if byName[WidgetCache.imageFileName(key, name, px)] != nil { return true }
            if let legacyKey, legacyKey != key {
                return byName[WidgetCache.imageFileName(legacyKey, name, px)] != nil
            }
            return false
        }

        mutating func cachedImageFile(_ key: String, legacyKey: String?, _ name: String, _ px: Int) -> URL? {
            let newName = WidgetCache.imageFileName(key, name, px)
            if let u = byName[newName] { return u }
            if let legacyKey, legacyKey != key {
                let oldName = WidgetCache.imageFileName(legacyKey, name, px)
                if let old = byName[oldName] {
                    let dst = WidgetCache.dir.appending(path: newName)
                    if (try? FileManager.default.moveItem(at: old, to: dst)) != nil {
                        let m = mtimes.removeValue(forKey: oldName) ?? Date()
                        byName.removeValue(forKey: oldName)
                        byName[newName] = dst
                        mtimes[newName] = m
                        return dst
                    }
                    return old
                }
            }
            return nil
        }

        mutating func record(_ file: URL, mtime: Date) {
            let name = file.lastPathComponent
            byName[name] = file
            mtimes[name] = mtime
        }
    }

    /// 用到的图更新修改时间，清理时按它留最近用过的。
    static func touch(_ file: URL, now: Date = Date()) {
        try? FileManager.default.setAttributes([.modificationDate: now], ofItemAtPath: file.path)
    }

    /// 背景图的像素档范围，和 `TimelineMaker.pixels` 的上下限一致
    static let minPx = 400
    static let maxPx = 1000

    /// 清缓存：默认留 120 张，多了删最久没用的。
    /// `keep` 传这一批壁纸的张数：缓存容量与当前批次张数保持一致，离线时整批都能轮换。
    /// 在线时（`online`）顺手清掉 7 天没被轮到过的：换了档位、换了批次之后就再也用不上的那些。
    /// 离线时不动，免得把人不在电脑边时要用的缓存清空。
    static func prune(keep: Int = 120, activeKey: String? = nil, online: Bool = false, index: DirectoryIndex? = nil) {
        let fm = FileManager.default
        let idx = index ?? DirectoryIndex.scan()
        let now = Date()
        let activeStateName = activeKey.map { stateFile($0).lastPathComponent }
        let entries = idx.byName.keys.map { name in
            WidgetCachePruner.Entry(name: name, mtime: idx.mtimes[name] ?? .distantPast)
        }
        let toRemove = WidgetCachePruner.namesToRemove(
            entries: entries,
            keep: keep,
            activeStateName: activeStateName,
            online: online,
            now: now,
            minPx: minPx,
            maxPx: maxPx
        )
        for name in toRemove {
            if let f = idx.byName[name] {
                try? fm.removeItem(at: f)
            }
        }
    }
}
