import Foundation

/// 桌面端推过来的状态快照，字段与 desktop/remote.go 的 remoteState 一一对应（JSON 是蛇形命名）。
struct RemoteState: Codable, Equatable {
    var version: String
    var eyebrow: String
    var title: String
    var running: Bool
    var stopping: Bool
    /// 本次执行的阶段列表：filter / scan / copy / refresh
    var steps: [String]
    var stage: String?
    var done: Int
    var total: Int
    /// 0~1；-1 表示进度未知
    var fraction: Double
    var label: String?
    var lastLine: String?
    var runDelete: Bool
    var rejected: Int
    var deleted: Int
    var deleteFailed: Int
    /// 「换一批」点不了的原因
    var blocked: String?
    var unmounted: Int
    /// 手动运行会删除不合格原图，运行前要确认
    var willDelete: Bool
    var deleteNote: String?
    var last: LastRun?
    /// 下一次自动换的时间（Unix 秒），没开自动换时为 nil
    var nextAuto: Double?
    var wallpapers: Int
    /// 壁纸列表的指纹，变了就重新拉 /api/wallpapers（旧版桌面端没有这个字段）
    var wallsRev: String?
    var dest: String
    var sampleCount: Int
    var libraryDirs: Int
    /// 整库轮换进度（仅开启「优先选未更换过的」时有值；旧版桌面端没有）
    var rotated: Int? = nil
    var candidates: Int? = nil
    /// 手机上能改的几项设置（第 3 期；旧版桌面端没有，界面上就只读）
    var settings: RemoteSettings?
    /// 最近一次可以撤销的移出（壁纸文件名）
    var undoName: String?
    /// 「不再选」名单里有几张
    var excluded: Int?
    /// 图库没连上时在电脑上排队的删除原图，图库连上后自动执行（旧版桌面端没有）
    var pending: Int?
    /// 待删除队列的明细（手机上可以逐条取消；旧版桌面端没有）
    var pendingItems: [PendingItem]?
    /// 图库目录（只读：路径、类型、挂载状态、统计；旧版桌面端没有）
    var dirs: [LibraryDir]?
    /// 当前套用的配置方案名（场景预设；旧版桌面端没有）
    var activeProfile: String?
    /// 当前配置相对已激活方案是否有未保存的改动
    var activeProfileModified: Bool?
    /// 电脑上保存的配置方案列表（旧版桌面端没有）
    var profiles: [ConfigProfile]?

    var nextAutoDate: Date? { nextAuto.flatMap { $0 > 0 ? Date(timeIntervalSince1970: $0) : nil } }

    /// 整库轮换进度文案（如「15,034 / 28,305 张（53%）」）。
    static func rotationText(rotated: Int?, candidates: Int?) -> String? {
        guard let r = rotated, let c = candidates, r > 0, c > 0 else { return nil }
        let pct = Int((Double(r) / Double(c) * 100).rounded())
        return "\(r.formatted()) / \(c.formatted()) 张（\(pct)%）"
    }
}

/// 一套配置方案（场景预设；desktop/remotesnap.go 的 remoteProfile）。
struct ConfigProfile: Codable, Identifiable, Equatable, Hashable {
    var name: String
    var sampleCount: Int
    var minWidth: Int
    var minHeight: Int
    var libraryDirs: Int
    var mode: String
    /// 套用这套方案并换一批时是否会删除不合格原图
    var willDelete: Bool
    var id: String { name }

    /// 简短的参数摘要，例如「2 个图库 · 300 张 · 4K」。
    func summary(presets: [ResolutionPreset]?) -> String {
        let res = presets?.first(where: { $0.w == minWidth && $0.h == minHeight })?.label
            ?? "\(minWidth)×\(minHeight)"
        return "\(libraryDirs) 个图库 · \(sampleCount) 张 · \(res)"
    }
}

/// 待删除队列里的一条（desktop/remote.go 的 remotePendingItem）。
struct PendingItem: Codable, Identifiable, Equatable {
    /// 完整路径（取消时原样传回去）
    var path: String
    /// ~ 缩写的路径
    var display: String
    var wall: String?
    /// 什么时候排的队（Unix 秒）
    var at: Double
    var id: String { path }
    var name: String { (display as NSString).lastPathComponent }
    var date: Date { Date(timeIntervalSince1970: at) }
}

/// 一个图库目录（desktop/remote.go 的 remoteDir）。
struct LibraryDir: Codable, Identifiable, Equatable {
    /// ~ 缩写的路径
    var path: String
    /// true = 筛选 + 采样，false = 仅采样
    var filter: Bool
    /// ok / missing / slow / unknown
    var mount: String
    var images: Int
    var folders: Int
    var deleted: Int?
    var id: String { path }
    var name: String { (path as NSString).lastPathComponent }
    var mountText: String {
        switch mount {
        case "ok": "可访问"
        case "missing": "未挂载"
        case "slow": "无响应"
        default: "检查中"
        }
    }
}

/// 最低分辨率的一个预设（desktop/remoteextra.go 的 remotePreset）。
struct ResolutionPreset: Codable, Equatable, Hashable {
    var label: String
    var w: Int
    var h: Int
}

struct LastRun: Codable, Equatable {
    var at: Double
    /// ok / stopped / failed
    var status: String
    var error: String?
    var selected: Int
    var copied: Int
    var failed: Int
    var elapsed: Double
    var brief: String?
    var detail: String?

    var date: Date { Date(timeIntervalSince1970: at) }
}

/// 手机上能改的设置（desktop/remoteextra.go 的 remoteSettings）。
/// 第 5 期的几个字段是可选的：旧版桌面端不推，界面上就不显示那几项。
struct RemoteSettings: Codable, Equatable {
    var sampleCount: Int
    /// 0 表示不自动换
    var autoRunHours: Int
    var autoOptions: [Int]
    var deleteDuringFilter: Bool
    var preferUnseen: Bool
    var refreshWallpaper: Bool
    var balanceFirst: Bool?
    var incremental: Bool?
    /// copy / symlink
    var mode: String?
    var minWidth: Int?
    var minHeight: Int?
    var minPresets: [ResolutionPreset]?
    var archiveEnabled: Bool?
    var archiveSubdir: String?
    var archiveDir: String?

    /// 和桌面端 autoRunLabel 一样的说法。
    static func autoLabel(_ h: Int) -> String {
        switch h {
        case ...0: "关闭"
        case 24: "每天"
        case 168: "每周"
        case let h where h % 24 == 0: "每 \(h / 24) 天"
        default: "每 \(h) 小时"
        }
    }

    /// 当前分辨率对应的预设下标；对不上任何预设时是 presets.count（「自定义」）。
    var presetIndex: Int {
        let presets = minPresets ?? []
        if let i = presets.firstIndex(where: { $0.w == minWidth && $0.h == minHeight }) { return i }
        return presets.count
    }
}

/// 「不再选」名单里的一张原图。
struct ExcludedItem: Codable, Identifiable, Hashable {
    /// 完整路径（恢复时原样传回去）
    var path: String
    /// ~ 缩写的路径
    var display: String
    var id: String { path }
    var name: String { (display as NSString).lastPathComponent }
    var folder: String { (display as NSString).deletingLastPathComponent }
}

/// 删除记录里的一条。
struct Deletion: Codable, Identifiable, Hashable {
    var at: Double
    var name: String
    var dir: String
    var reason: String?
    var id: String { "\(at)|\(dir)/\(name)" }
    var date: Date { Date(timeIntervalSince1970: at) }
}

struct DeletionList: Codable {
    var total: Int
    /// 按筛选规则删的、手动删的张数（全部记录，不只是 items 里这些）；旧版桌面端没有
    var filter: Int?
    var manual: Int?
    var items: [Deletion]
}

/// 壁纸文件夹里的一张（desktop/remotewalls.go 的 remoteWall）。
struct Wallpaper: Codable, Identifiable, Hashable {
    /// 壁纸文件夹里的文件名，也是接口路径里的 id
    var name: String
    /// 原图路径；旧版本换上的没有记录，只能移出
    var source: String?
    /// 原图位于「仅采样」目录：不可删除原图，只能移出或不再选（旧版桌面端没有，默认 false）
    var sampleOnly: Bool?
    var id: String { name }
    var hasSource: Bool { !(source ?? "").isEmpty }
    var isSampleOnly: Bool { sampleOnly == true }
    var canDeleteOriginal: Bool { hasSource && !isSampleOnly }
}

struct WallpaperList: Codable {
    var rev: String
    /// 横幅图（和桌面概览顶部那张一样）；旧版桌面端没有
    var hero: String?
    var items: [Wallpaper]
}

/// 要哪种尺寸的图：缩略图（360 宽）、横幅（1600 宽）、大图（2732 宽）或图库里的原始文件。
enum ImageKind: String, CaseIterable {
    case thumb, hero, image, original

    var isLarge: Bool { self != .thumb }

    /// 磁盘缓存的文件名前缀。大图的宽度变了就换前缀，旧的缓存不会再被命中（换一批时整个目录删掉）。
    var cachePrefix: String {
        switch self {
        case .thumb: "thumb"
        case .hero: "hero"
        case .image: "image2732"
        case .original: "original"
        }
    }

    /// 有原图缓存时，就按这个宽度在本地缩出来（原图本身不缩，返回 nil）。别为了一张图再联网。
    var targetWidth: Int? {
        switch self {
        case .thumb: 360
        case .hero: 1600
        case .image: 2732
        case .original: nil
        }
    }
}

struct ServerInfo: Codable {
    var app: String
    var name: String
    /// 桌面端持久化的唯一标识；旧版桌面端没有这个字段
    var serverId: String?
    var api: Int
    var version: String
    var paired: Bool
}

/// 运行步骤的显示名，顺序与桌面端一致。
enum Step: String, CaseIterable {
    case filter, scan, copy, refresh

    var title: String {
        switch self {
        case .filter: "筛选"
        case .scan: "采样"
        case .copy: "复制"
        case .refresh: "刷新"
        }
    }
}

/// 一台配对过的 Mac。令牌不放这里，存在钥匙串里（见 Keychain）。
struct SavedMac: Codable, Identifiable, Hashable {
    var id = UUID()
    var name: String
    /// 桌面端持久化的唯一标识；Mac 换 IP 或改名时优先靠它精准匹配
    var serverID: String? = nil
    /// Bonjour 服务名；旧版桌面端没有 serverID 时靠它兜底重解析
    var serviceName: String? = nil
    var host: String
    var port: Int
}

struct MacAddress: Hashable {
    var host: String
    var port: Int

    var baseURL: URL? {
        // IPv6 地址要加方括号
        let h = host.contains(":") ? "[\(host)]" : host
        return URL(string: "http://\(h):\(port)")
    }
}

extension SavedMac {
    var address: MacAddress { MacAddress(host: host, port: port) }
}
