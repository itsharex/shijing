import Observation
import SwiftUI
import UserNotifications

@main
struct ShiJingApp: App {
    private static var isTesting: Bool {
        #if DEBUG
        ProcessInfo.processInfo.environment["XCTestConfigurationFilePath"] != nil
        #else
        false
        #endif
    }

    init() {
        #if canImport(UIKit)
        RunNotifier.isForeground = { UIApplication.shared.applicationState == .active }
        #endif
        guard !Self.isTesting else { return }
        // 以前 App 的图片也进过系统的 HTTP 缓存，现在不用了（图片自己有磁盘缓存），清掉攒下的那份
        Task.detached(priority: .utility) { URLCache.shared.removeAllCachedResponses() }
        Notifications.setUp()
    }

    var body: some Scene {
        WindowGroup {
            #if DEBUG
            if Self.isTesting {
                Color.clear
            } else if ProcessInfo.processInfo.arguments.contains("-demoWidgets") {
                WidgetDemo()
            } else {
                RootView()
            }
            #else
            RootView()
            #endif
        }
    }
}

/// 顶层：没配对过任何 Mac 时整屏是「找 Mac / 配对」；配对过之后是三个标签——概览、设置、记录，
/// 对应电脑上侧边栏的概览 / 设置 / 删除记录（iPad、展开的内屏上系统把标签栏放在顶部，不占侧边）。
/// 切换、添加、移除 Mac 收在概览的标题菜单里（点顶部的 Mac 名字）——这些只在第一次装的时候用，不值得常驻一个侧栏。
private struct TabActiveKey: EnvironmentKey {
    static let defaultValue = true
}

extension EnvironmentValues {
    /// 当前标签页（或分页子栏）是否处于可见状态，用于在离开该页后暂停后台轮询与横幅轮播。
    var isTabActive: Bool {
        get { self[TabActiveKey.self] }
        set { self[TabActiveKey.self] = newValue }
    }
}

enum RootTab: Hashable {
    case overview, settings, records

    var title: String {
        switch self {
        case .overview: "概览"
        case .settings: "设置"
        case .records: "记录"
        }
    }

    var icon: String {
        switch self {
        case .overview: "photo.on.rectangle"
        case .settings: "gearshape"
        case .records: "clock.arrow.circlepath"
        }
    }
}

struct RootView: View {
    @State private var store = MacStore()
    @State private var discovery = Discovery()
    @State private var session: RemoteSession?
    @State private var pendingWall: String?
    @State private var tab = RootTab.overview
    @Environment(\.scenePhase) private var scenePhase

    var body: some View {
        Group {
            if let session {
                tabs(session)
            } else {
                SetupView(store: store, discovery: discovery)
            }
        }
        .onAppear {
            syncSession()
            #if DEBUG
            // 截图用：-demoSettings / -demoRecords 直接打开那个标签
            let args = ProcessInfo.processInfo.arguments
            if args.contains("-demoSettings") { tab = .settings }
            if args.contains("-demoAbout") { tab = .settings }
            if args.contains("-demoLibraryPage") { tab = .settings }
            if args.contains("-demoQueuePage") { tab = .settings }
            if args.contains("-demoRecords") { tab = .records }
            #endif
        }
        // 小组件点进来：shijing://wall/<壁纸文件名>，打开那张的大图
        .onOpenURL { url in
            guard url.scheme == "shijing", url.host() == "wall" else { return }
            pendingWall = url.lastPathComponent
            tab = .overview // 大图预览挂在概览上
            deliverPendingWall()
        }
        .onChange(of: SessionKey(id: store.selectedID, pairRevision: store.pairRevision)) { old, new in
            syncSession(force: old.pairRevision != new.pairRevision)
        }
        .onChange(of: store.selected?.address) { _, _ in
            if let cur = store.selected {
                session?.syncMac(cur)
            }
        }
        // 点开「换完了」「签名快到期」这些通知：切到对应的标签（通知里带 target）
        .onChange(of: NotificationRouter.shared.tab, initial: true) { _, target in
            guard let target else { return }
            tab = target
            NotificationRouter.shared.tab = nil
        }
        .onChange(of: scenePhase) { oldPhase, phase in
            #if DEBUG
            if RemoteSession.demoMode != nil { return }
            #endif
            switch phase {
            case .active:
                discovery.setPaused(false)
                session?.endBackground(disconnect: false)
                // 控制中心 / 通知中心 / 分享面板等短暂 .inactive 返回时若 SSE 仍健康，不再读钥匙串或断流重连
                let needsReconnect = oldPhase == .background
                    || session?.paused == true
                    || session?.connection != .live
                if needsReconnect {
                    store.syncFromCurrentMac()
                    if let cur = store.selected {
                        session?.syncMac(cur)
                    }
                    session?.start()
                }
            case .background:
                discovery.setPaused(true)
                session?.enterBackground()
                ImageStore.shared.cancelPrefetch()
                ImageStore.shared.purgeLargeMemoryCache()
            default:
                break
            }
        }
    }

    /// 三个标签：概览 / 设置 / 记录。iPhone 是系统底部标签栏，iPad 上系统把标签栏放在顶部。
    /// iPhone Duo 合上时外屏只有 466pt 宽，系统把标签栏排成右侧竖排的浮动栏、吃掉右边 84pt 安全区，
    /// 和系统自己的「设置」「照片」在外屏上一样。`defaultTabBarPlacement(.tabBar)`、`.sidebarAdaptable`、
    /// `.tabViewStyle(.tabBarOnly)` 都试过，在这个外屏上都不起作用，所以别再加回来。
    @ViewBuilder
    private func tabs(_ session: RemoteSession) -> some View {
        tabView(session)
            .id(session.macID)
            .overlay(alignment: .top) {
                NoticeBubble(text: session.coverDepth == 0 ? session.notice : nil)
                    .padding(.top, 8)
            }
            .alert("操作没有完成", isPresented: Binding(
                get: { session.actionError != nil && session.coverDepth == 0 },
                set: { if !$0 { session.actionError = nil } })
            ) {
                Button("好") {}
            } message: {
                Text(session.actionError ?? "")
            }
    }

    @ViewBuilder
    private func tabView(_ session: RemoteSession) -> some View {
        if #available(iOS 18.0, *) {
            TabView(selection: $tab) {
                Tab(RootTab.overview.title, systemImage: RootTab.overview.icon, value: RootTab.overview) {
                    overviewStack(session)
                }
                Tab(RootTab.settings.title, systemImage: RootTab.settings.icon, value: RootTab.settings) {
                    settingsStack(session)
                }
                Tab(RootTab.records.title, systemImage: RootTab.records.icon, value: RootTab.records) {
                    recordsStack(session)
                }
            }
        } else {
            TabView(selection: $tab) {
                overviewStack(session)
                    .tabItem { Label(RootTab.overview.title, systemImage: RootTab.overview.icon) }
                    .tag(RootTab.overview)
                settingsStack(session)
                    .tabItem { Label(RootTab.settings.title, systemImage: RootTab.settings.icon) }
                    .tag(RootTab.settings)
                recordsStack(session)
                    .tabItem { Label(RootTab.records.title, systemImage: RootTab.records.icon) }
                    .tag(RootTab.records)
            }
        }
    }

    private func overviewStack(_ session: RemoteSession) -> some View {
        NavigationStack {
            DashboardView(session: session, store: store)
                .macTitleMenu(session: session, store: store, discovery: discovery)
        }
        .environment(\.isTabActive, tab == .overview)
    }

    private func settingsStack(_ session: RemoteSession) -> some View {
        NavigationStack {
            #if DEBUG
            // 截图用：-demoLibraryPage / -demoQueuePage 直接打开对应的二级页
            if ProcessInfo.processInfo.arguments.contains("-demoLibraryPage") {
                LibraryDirsView(session: session)
            } else if ProcessInfo.processInfo.arguments.contains("-demoQueuePage") {
                QueuedActionsView(session: session)
            } else {
                SettingsPage(session: session)
            }
            #else
            SettingsPage(session: session)
            #endif
        }
        .environment(\.isTabActive, tab == .settings)
    }

    private func recordsStack(_ session: RemoteSession) -> some View {
        NavigationStack { RecordsPage(session: session) }
            .environment(\.isTabActive, tab == .records)
    }

    /// 选中的 Mac 变了或重新配对了：换一个连接。
    private func syncSession(force: Bool = false) {
        #if DEBUG
        if let mode = RemoteSession.demoMode {
            if session == nil { session = RemoteSession.demo(mode, store: store) }
            return
        }
        #endif
        guard let mac = store.selected else {
            ImageStore.shared.cancelPrefetch()
            session?.pause()
            session = nil
            return
        }
        if !force, session?.macID == mac.id { return }
        ImageStore.shared.cancelPrefetch()
        session?.pause()
        let s = RemoteSession(mac: mac, store: store)
        session = s
        s.start()
        deliverPendingWall()
    }

    private struct SessionKey: Equatable {
        let id: SavedMac.ID?
        let pairRevision: Int
    }

    private func deliverPendingWall() {
        guard let name = pendingWall, let session else { return }
        session.openRequest = name
        pendingWall = nil
    }
}

/// 点开通知时要切到哪个标签（换完 → 概览；签名到期 → 设置的「关于」）。通知的回调不保证在主线程、也不保证
/// RootView 已经显示，所以先记在这里，RootView 出现时（initial: true）再消费。
@Observable @MainActor
final class NotificationRouter {
    static let shared = NotificationRouter()
    var tab: RootTab?
}

/// 本地通知：换完了、签名快到期。权限在第一次从手机换一批时再问（不一上来就弹）。
@MainActor
enum Notifications {
    private static let delegate = ForegroundDelegate()

    static func setUp() {
        UNUserNotificationCenter.current().delegate = delegate
        Task {
            // 已经允许过才排签名到期提醒；没问过的等第一次换一批时问
            let s = await UNUserNotificationCenter.current().notificationSettings()
            if s.authorizationStatus == .authorized { SigningExpiry.scheduleReminder() }
        }
    }

    static func requestOnce() {
        Task {
            let center = UNUserNotificationCenter.current()
            guard await center.notificationSettings().authorizationStatus == .notDetermined else { return }
            if (try? await center.requestAuthorization(options: [.alert, .sound, .badge])) == true {
                SigningExpiry.scheduleReminder()
            }
        }
    }

    /// App 在前台时也显示通知横幅（签名到期提醒；换完的通知在前台本来就不发），
    /// 点开通知时按 userInfo 里的 target 切标签。
    private final class ForegroundDelegate: NSObject, UNUserNotificationCenterDelegate {
        func userNotificationCenter(_ center: UNUserNotificationCenter, willPresent notification: UNNotification) async -> UNNotificationPresentationOptions {
            [.banner, .sound]
        }

        func userNotificationCenter(_ center: UNUserNotificationCenter, didReceive response: UNNotificationResponse) async {
            let target = response.notification.request.content.userInfo["target"] as? String
            await MainActor.run {
                switch target {
                case "about":
                    // 签名到期：切到设置，并且选中「关于」那一栏
                    UserDefaults.standard.set("about", forKey: "settingsGroup")
                    NotificationRouter.shared.tab = .settings
                case "overview": NotificationRouter.shared.tab = .overview
                default: break
                }
            }
        }
    }
}

#if DEBUG
import WidgetKit

/// 演示页：各种尺寸的两种小组件摆在一起看排版（启动参数 -demoWidgets）。
struct WidgetDemo: View {
    var body: some View {
        let now = Date().timeIntervalSince1970
        let idle = RemoteState(
            version: "0.3.104", eyebrow: "", title: "已更换 300 张壁纸", running: false, stopping: false,
            steps: [], stage: nil, done: 0, total: 0, fraction: -1, label: nil, lastLine: nil, runDelete: false,
            rejected: 0, deleted: 0, deleteFailed: 0, blocked: nil, unmounted: 0, willDelete: false, deleteNote: nil,
            last: LastRun(at: now - 3600, status: "ok", error: nil, selected: 300, copied: 300, failed: 0, elapsed: 73,
                          brief: "重合 4% · 删 3 张", detail: nil),
            nextAuto: now + 5 * 3600, wallpapers: 300, wallsRev: nil, dest: "", sampleCount: 300, libraryDirs: 3)
        var running = idle
        running.running = true
        running.title = "正在更换壁纸…"
        running.fraction = 0.43
        running.label = "复制 128 / 300 张"
        let e1 = entry(idle, "风景-冰岛-0001.jpg")
        let e2 = entry(running, "风景-京都-0002.jpg")
        var off = entry(idle, "风景-挪威-0006.jpg")
        off.offlineSince = Date().addingTimeInterval(-1800)
        var named = entry(idle, "风景-大理-0014.jpg")
        named.showName = true
        return ScrollView([.horizontal, .vertical]) {
            VStack(alignment: .leading, spacing: 20) {
                HStack(alignment: .top, spacing: 20) {
                    VStack(alignment: .leading, spacing: 20) {
                        HStack(spacing: 20) {
                            tile(e1, .systemSmall, 170, 170)
                            tile(e2, .systemSmall, 170, 170)
                            tile(e1, .systemSmall, 170, 170, photo: true)
                        }
                        tile(off, .systemMedium, 364, 170)
                        tile(e2, .systemMedium, 364, 170)
                        tile(named, .systemMedium, 364, 170, photo: true)
                    }
                    tile(e1, .systemLarge, 364, 382)
                    tile(e1, .systemExtraLarge, 715, 382)
                }
                HStack(alignment: .top, spacing: 20) {
                    if #available(iOS 27.0, *) {
                        tile(e1, .systemExtraLargePortrait, 364, 760)
                        tile(named, .systemExtraLargePortrait, 364, 760, photo: true)
                    }
                    VStack(alignment: .leading, spacing: 20) {
                        tile(e1, .accessoryRectangular, 160, 72, lock: true)
                        tile(e2, .accessoryRectangular, 160, 72, lock: true)
                        tile(e1, .accessoryRectangular, 160, 72, photo: true, lock: true)
                        HStack(spacing: 20) {
                            tile(e1, .accessoryCircular, 72, 72, lock: true)
                            tile(e2, .accessoryCircular, 72, 72, lock: true)
                        }
                        tile(e1, .accessoryInline, 220, 24, lock: true)
                    }
                    .padding(20)
                    .background(Color.black, in: RoundedRectangle(cornerRadius: 22))
                }
            }
            .padding(30)
        }
        .background(Color.gray.opacity(0.3))
    }

    private func entry(_ s: RemoteState, _ name: String) -> Entry {
        let file = FileManager.default.temporaryDirectory.appending(path: "demo-\(name)")
        if !FileManager.default.fileExists(atPath: file.path) {
            try? ImageStore.demoImage(name, large: true)?.jpegData(compressionQuality: 0.8)?.write(to: file)
        }
        return Entry(mac: "演示 Mac", state: s, imageFile: file, wallName: name)
    }

    @ViewBuilder
    private func tile(_ e: Entry, _ f: WidgetFamily, _ w: CGFloat, _ h: CGFloat, photo: Bool = false, lock: Bool = false) -> some View {
        Group {
            if photo { PhotoView(entry: e, familyOverride: f) } else { StatusView(entry: e, familyOverride: f) }
        }
        .foregroundStyle(lock ? Color.white : Color.primary)
        .background(WidgetBackdrop(entry: e, dim: !photo, familyOverride: f))
        .frame(width: w, height: h)
        .clipShape(RoundedRectangle(cornerRadius: lock ? 0 : 22, style: .continuous))
    }
}
#endif
