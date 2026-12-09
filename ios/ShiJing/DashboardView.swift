import SwiftUI

/// 一台 Mac 的遥控面板（「概览」标签）：当前状态、换一批 / 停止、当前壁纸、上次运行、状态摘要。设置和记录在另外两个标签里。
/// 窄的时候一栏从上往下排；宽的时候（横屏、展开的大屏、iPad）分成左右两栏：左边操作，右边结果。
struct DashboardView: View {
    let session: RemoteSession
    let store: MacStore
    @State private var width: CGFloat = 0
    @State private var confirmDelete = false
    /// 宽屏两栏的列表要自己让开左右安全区
    @State private var safe = EdgeInsets()
    /// 正在查看的大图（概览里的缩略图、小组件点进来的，以及幻灯片里点整理跳转过来的都通过这里打开）。
    /// 放在这一层而不是缩略图网格里：转屏时宽窄两种排版换来换去，网格会被重建，状态放在里面预览就被关掉了。
    @State private var previewing: Wallpaper?
    /// 点击横幅进入的幻灯片模式起点
    @State private var slideshowStart: Wallpaper?
    /// 从幻灯片点「整理」退出后待打开的大图预览（在 onDismiss 里弹出，避免双 cover 冲突）
    @State private var pendingPreview: Wallpaper?
    /// 「全部壁纸」页；同理用状态推页面，不用放在分组标题里的 NavigationLink（转屏时它被重建，推出去的页面会被弹回来）
    @State private var showAll = false
    @Environment(\.isTabActive) private var tabActive
    @Environment(\.scenePhase) private var scenePhase

    /// 内容区宽于这个值时分两栏（按实际宽度判断，不按机型写死）
    private static let twoColumnWidth: CGFloat = 680

    var body: some View {
        content
            .onGeometryChange(for: CGFloat.self) { $0.size.width } action: { width = $0 }
            .navigationTitle(session.mac.name)
            .iOSInlineTitle()
            .fullScreenCoverCompat(item: $previewing) { w in
                WallPreview(session: session, startName: w.name)
            }
            .fullScreenCoverCompat(item: $slideshowStart, onDismiss: {
                if let w = pendingPreview {
                    pendingPreview = nil
                    previewing = w
                }
            }) { w in
                SlideshowView(session: session, startName: w.name) { target in
                    pendingPreview = target
                    slideshowStart = nil
                }
            }
            .navigationDestination(isPresented: $showAll) { AllWallpapersView(session: session) }
            // 小组件点进来：要看的那张（壁纸列表可能还没拉到，拉到了再打开）
            .onChange(of: session.openRequest, initial: true) { openRequested() }
            .onChange(of: session.walls) { openRequested() }
            #if DEBUG
            .onAppear {
                // 演示模式截图用：-demoPreview 直接打开第 3 张的大图，-demoSlideshow 直接进幻灯片，-demoAll 直接打开「全部壁纸」
                if ProcessInfo.processInfo.arguments.contains("-demoPreview"), session.walls.count > 2 {
                    previewing = session.walls[2]
                }
                if ProcessInfo.processInfo.arguments.contains("-demoSlideshow"), let first = session.hero ?? session.walls.first {
                    slideshowStart = first
                }
                if ProcessInfo.processInfo.arguments.contains("-demoAll") { showAll = true }
            }
            #endif
            // 「这次运行会删除不合格的原图」那个确认框挂在「换一批」按钮上（见 runButton）：
            // iPad、Duo 这种 regular 宽度上它是 popover，挂在整页上会飘到屏幕中间、离按钮很远。
            .sensoryFeedback(.success, trigger: session.dashboardSlice?.last?.at) { old, new in
                old != nil && new != nil && session.dashboardSlice?.last?.status == "ok"
            }
    }

    @ViewBuilder private var content: some View {
        if case .unpaired = session.connection {
            ConnectionFallback(session: session) { store.remove(session.macID) }
        } else if let dash = session.dashboardSlice {
            if width >= Self.twoColumnWidth {
                wideLayout(dash)
            } else {
                List {
                    connectionSection
                    Section {
                        heroCard(dash, wide: false)
                            .listRowInsets(EdgeInsets())
                            .listRowBackground(Color.clear)
                    }
                    signingSection
                    pendingSection
                    wallsSection(rows: 3)
                    ProfilesSection(
                        session: session,
                        profiles: dash.profiles,
                        activeProfile: dash.activeProfile,
                        activeProfileModified: dash.activeProfileModified,
                        presets: dash.minPresets,
                        running: dash.running
                    )
                    lastRunSection(dash.last)
                    overviewSection(dash)
                }
            }
        } else {
            ConnectionFallback(session: session)
        }
    }

    // MARK: 宽屏

    /// 宽屏（横屏、展开的内屏、iPad）：顶部一张横跨整行的状态卡（左边状态、右边换一批 / 停止，不滚动），
    /// 下面两栏：左边当前壁纸（占得宽、多放几张），右边上次运行和设置。两栏之间、左右两边的留白和顶部卡片对齐。
    private func wideLayout(_ s: RemoteSession.DashboardSlice) -> some View {
        let gap = Self.wideGap
        return VStack(spacing: 0) {
            heroCard(s, wide: true)
                .padding(.horizontal, gap)
                .padding(.top, 8)
            HStack(alignment: .top, spacing: 0) {
                List {
                    connectionSection
                    signingSection
                    pendingSection
                    wallsSection(rows: 3)
                }
                // 列表的边距不算安全区（内屏横放时右边有传感器区），自己加上，和顶部卡片对齐
                .contentMargins(.leading, gap + safe.leading, for: .scrollContent)
                .contentMargins(.trailing, gap / 2, for: .scrollContent)
                .frame(maxWidth: .infinity)
                .layoutPriority(1)
                List {
                    ProfilesSection(
                        session: session,
                        profiles: s.profiles,
                        activeProfile: s.activeProfile,
                        activeProfileModified: s.activeProfileModified,
                        presets: s.minPresets,
                        running: s.running
                    )
                    lastRunSection(s.last)
                    overviewSection(s)
                }
                .contentMargins(.leading, gap / 2, for: .scrollContent)
                .contentMargins(.trailing, gap + safe.trailing, for: .scrollContent)
                .frame(width: max(300, width * 0.36) + safe.trailing)
            }
            .padding(.top, 12) // 和上面的横幅卡留一点距离（两栏的列表本身没有外面的上边距）
            .scrollContentBackground(.hidden)
            .ignoresSafeArea(.container, edges: .horizontal)
        }
        .background(Color.groupedBackground)
        .onGeometryChange(for: EdgeInsets.self) { $0.safeAreaInsets } action: { safe = $0 }
    }

    private static let wideGap: CGFloat = 20

    private func openRequested() {
        guard let name = session.openRequest else { return }
        guard let w = session.wall(named: name) else {
            if let queued = session.queued.first(where: { $0.name == name }) {
                session.openRequest = nil
                WidgetReload.all()
                session.showNotice(
                    queued.kind == .delete
                        ? "该壁纸已标记删除，可在「待处理操作」中查看"
                        : "该壁纸已标记待处理，可在「待处理操作」中查看"
                )
                return
            }
            // 列表已拉到但目标壁纸不在当前批次：清掉过期请求，避免以后某批恰巧同名时误弹
            if !session.walls.isEmpty || (session.state != nil && session.wallsRev != nil) {
                session.openRequest = nil
            }
            return
        }
        session.openRequest = nil
        showAll = false
        if slideshowStart != nil {
            pendingPreview = w
            slideshowStart = nil
        } else {
            previewing = w
        }
    }

    /// 顶部的横幅卡：背景轮播状态隔离在 `HeroCardContainer` 内，每 10 秒换图时不重建整个概览页和网格。
    private func heroCard(_ s: RemoteSession.DashboardSlice, wide: Bool) -> some View {
        let allowRotate = tabActive && scenePhase == .active && previewing == nil && slideshowStart == nil && !showAll && !s.running
        return HeroCardContainer(
            session: session,
            running: s.running,
            wide: wide,
            allowRotate: allowRotate,
            onOpenSlideshow: { slideshowStart = $0 },
            wideIdleContent: { hero in
                HStack(alignment: .bottom, spacing: 16) {
                    heroPanel(s, wide: false, button: false)
                        .padding(14)
                        .frame(maxWidth: 520, alignment: .leading)
                        .modifier(HeroGlass(hero: hero, shape: RoundedRectangle(cornerRadius: 14, style: .continuous)))
                    Spacer(minLength: 0)
                    if session.connection == .live {
                        runButton(s).frame(width: 220)
                    }
                }
            },
            stackedPanel: { hero in
                heroPanel(s, wide: wide)
                    .padding(wide ? 16 : 14)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .modifier(HeroGlass(hero: hero, shape: RoundedRectangle(cornerRadius: 0)))
            }
        )
    }

    /// 横幅卡上的信息块：有横幅图时是一块液态玻璃（iOS 26 起），没图时退回内容区底色
    private struct HeroGlass: ViewModifier {
        let hero: Wallpaper?
        let shape: RoundedRectangle

        @ViewBuilder
        func body(content: Content) -> some View {
            if hero == nil {
                content.background(Color.groupedCell, in: shape)
            } else {
                content.glassBackground(in: shape)
            }
        }
    }

    @ViewBuilder
    private func heroPanel(_ s: RemoteSession.DashboardSlice, wide: Bool, button: Bool = true) -> some View {
        let text = VStack(alignment: .leading, spacing: 4) {
            Text(s.eyebrow).font(.subheadline).foregroundStyle(.secondary)
            Text(s.title).font(.title2.bold()).lineLimit(2)
            if !s.running, let note = runNote(s) {
                Text(note).font(.footnote).foregroundStyle(.secondary).lineLimit(2)
            }
        }
        VStack(alignment: .leading, spacing: 12) {
            if wide {
                HStack(alignment: .center, spacing: 20) {
                    text.frame(maxWidth: .infinity, alignment: .leading)
                    if s.running {
                        StopRunButton(session: session).buttonStyle(.bordered).controlSize(.large)
                    } else if session.connection == .live {
                        runButton(s).frame(width: 220)
                    }
                }
            } else {
                text
                if !s.running && button && session.connection == .live { runButton(s) }
            }
            if s.running {
                HeroRunProgressView(session: session, wide: wide)
            }
        }
    }

    // MARK: 各个分组

    /// 已经拿到过状态、之后断开了：顶部提示一下，下面显示的是断开前的样子。
    /// 显示的是磁盘上的快照（这次打开还没连上过）时说明数据是什么时候的。
    @ViewBuilder private var connectionSection: some View {
        if case .offline(let msg) = session.connection, let hold = session.hold {
            Section {
                if let at = session.snapshotAt {
                    TimelineView(.periodic(from: .now, by: 30)) { ctx in
                        NoticeRow(icon: "wifi.slash",
                                  title: "离线模式 · \(Self.ago(at, now: ctx.date))同步",
                                  detail: msg + "只能查看已缓存的图片。" + queuedNote,
                                  color: .secondary)
                    }
                } else {
                    NoticeRow(icon: "wifi.slash",
                              title: "离线模式",
                              detail: msg + "只能查看已缓存的图片。" + queuedNote,
                              color: .secondary)
                }
                if hold == .manual {
                    Button("退出离线模式") { OfflineMode.shared.manual = false }
                }
            }
        } else if case .offline(let msg) = session.connection {
            Section {
                if let at = session.snapshotAt {
                    TimelineView(.periodic(from: .now, by: 30)) { ctx in
                        NoticeRow(icon: "wifi.exclamationmark", title: "离线 · \(Self.ago(at, now: ctx.date))同步",
                                  detail: "正在重新连接，只能查看已缓存的图片。" + queuedNote)
                    }
                } else {
                    NoticeRow(icon: "wifi.exclamationmark", title: "连接已断开，正在重新连接",
                              details: queuedNote.isEmpty ? [msg] : [msg, queuedNote])
                }
            }
        }
    }

    /// 离线时记下的操作：连上电脑后会自动处理，只有删原图要本人确认。
    private var queuedNote: String {
        session.queued.isEmpty
            ? ""
            : "记下的 \(session.queued.count) 项操作会在连接电脑后处理，删除原图需要你确认。"
    }

    /// 「3 小时前」「刚刚」：快照有多旧。
    static func ago(_ at: Date, now: Date = Date()) -> String {
        let s = max(0, now.timeIntervalSince(at))
        switch s {
        case ..<90: return "刚刚"
        case ..<3600: return "\(max(1, Int(s / 60))) 分钟前"
        case ..<86400: return "\(Int(s / 3600)) 小时前"
        default: return "\(Int(s / 86400)) 天前"
        }
    }

    /// 「换一批」按钮下面的说明：点不了的原因、目录访问不了、会删原图。
    /// 连不上时不画那块点不动的按钮，这里换成一行「连上电脑后才能换一批」——在毛玻璃上显示，叠在图上会看不清。
    private func runNote(_ s: RemoteSession.DashboardSlice) -> String? {
        if session.offline { return "连接电脑后才能换一批。" }
        if let b = s.blocked { return b }
        if s.unmounted > 0 { return "上次检查有 \(s.unmounted) 个图库目录未连接，换壁纸前会重新检查。" }
        if s.willDelete { return "此操作会删除图库中的不合格原图，执行时可以选择仅模拟。" }
        return nil
    }

    private func runButton(_ s: RemoteSession.DashboardSlice) -> some View {
                Button {
                    if s.willDelete {
                        confirmDelete = true
                    } else {
                        Task { await session.run(deleteOriginals: false) }
                    }
                } label: {
                    // 文字和图标整体在按钮里居中；忙的时候换成转圈，按钮宽度不变
                    ZStack {
                        // 列表行会把按钮里的图标染成强调色，和按钮底色一样就看不见了（文字因此看着偏右），显式用白色
                        Label("换一批壁纸", systemImage: "shuffle")
                            .labelStyle(.titleAndIcon)
                            .font(.headline)
                            .foregroundStyle(.white)
                            .opacity(session.busy ? 0 : 1)
                        if session.busy { ProgressView() }
                    }
                    .frame(maxWidth: .infinity)
                    .padding(.vertical, 6)
                }
                .buttonStyle(.borderedProminent)
                .buttonBorderShape(.roundedRectangle(radius: 12))
                .controlSize(.large)
                .disabled(s.blocked != nil || session.busy || session.offline)
                // 确认框挂在按钮本身上：regular 宽度（iPad、Duo）上它是 popover，会从按钮旁边弹出来，
                // 挂在整页上会飘到屏幕中间（v0.3.170 用户反馈「离按钮很远」）。
                .confirmationDialog("这次运行会删除不合格的原图", isPresented: $confirmDelete, titleVisibility: .visible) {
                    Button("删除并换一批", role: .destructive) { Task { await session.run(deleteOriginals: true) } }
                    Button("只模拟筛选，不删除") { Task { await session.run(deleteOriginals: false) } }
                    Button("取消", role: .cancel) {}
                } message: {
                    Text(s.deleteNote ?? "")
                }
    }

    /// 当前壁纸：前几张缩略图，点开看大图、长按整理；「全部」进整个网格。
    @ViewBuilder private func wallsSection(rows: Int) -> some View {
        if !session.walls.isEmpty || session.undoName != nil {
            Section {
                WallGrid(session: session, rows: rows, onOpen: { previewing = $0 })
                    .listRowInsets(EdgeInsets(top: 10, leading: 10, bottom: 10, trailing: 10))
                UndoRemoveButton(session: session)
            } header: {
                // 「全部」放在缩略图上面：先看到入口再看到图
                HStack {
                    Text("当前壁纸")
                    Spacer()
                    Button {
                        showAll = true
                    } label: {
                        HStack(spacing: 2) {
                            Text("全部 \(session.walls.count) 张")
                            Image(systemName: "chevron.right").imageScale(.small)
                        }
                        .font(.subheadline)
                    }
                }
                .textCase(nil)
            }
        }
    }

    @ViewBuilder private func lastRunSection(_ last: LastRun?) -> some View {
        if let l = last {
            let style = lastStyle(l)
            Section("上一轮对比") {
                // 换上了几张、什么时候换的，横幅卡上已经写了；这里只列时间和对比出来的指标
                HStack(spacing: 8) {
                    Image(systemName: style.icon).foregroundStyle(style.color)
                    if l.at > 0 {
                        Text(l.date, format: .dateTime.month().day().hour().minute())
                            .font(.subheadline)
                    } else {
                        Text(style.text).font(.subheadline)
                    }
                    Spacer()
                    if l.status != "ok", l.at > 0 {
                        Text(style.text).font(.footnote).foregroundStyle(style.color)
                    }
                }
                if let e = l.error, l.status == "failed" {
                    Text(e).font(.callout).foregroundStyle(.red)
                }
                if let d = l.detail, !d.isEmpty {
                    Text(d).font(.callout).foregroundStyle(.secondary)
                }
                if l.failed > 0 {
                    LabeledContent("复制失败", value: "\(l.failed) 张")
                }
                LabeledContent("用时", value: Self.elapsedText(l.elapsed))
            }
        }
    }

    /// 「1 分 13 秒」这种格式（系统的时长格式随系统语言变化，固定为中文更稳妥）。
    static func elapsedText(_ seconds: Double) -> String {
        let s = Int(seconds.rounded())
        switch s {
        case ..<60: return "\(s) 秒"
        case ..<3600: return s % 60 == 0 ? "\(s / 60) 分钟" : "\(s / 60) 分 \(s % 60) 秒"
        default: return "\(s / 3600) 小时 \(s % 3600 / 60) 分"
        }
    }

    /// 「上一轮对比」那一行的图标、颜色和右侧说法：同一个 status 只在这里分一次。
    private func lastStyle(_ l: LastRun) -> (icon: String, color: Color, text: String) {
        switch l.status {
        case "ok": ("checkmark.circle.fill", .green, "")
        case "stopped": ("stop.circle.fill", .secondary, l.copied > 0 ? "中途停止，已更换 \(l.copied) 张" : "中途停止")
        default: ("exclamationmark.triangle.fill", .red, "未完成更换")
        }
    }

    private func overviewSection(_ s: RemoteSession.DashboardSlice) -> some View {
        StatusSection(slice: s)
    }

    /// 待删原图的两个去处，放在同一个分组里（以前是两块分开的，看着像同一件事说了两遍）：
    /// - 电脑上排队的：图库（NAS）没连上时删的，图库连上后电脑自己会删掉；
    /// - 这台手机记下的：离线时点的「删除原图」，连上后要本人再确认一次才会删。
    /// 一个是电脑的队列、一个是手机的队列，标题里写清楚，别让人以为是同一个。
    @ViewBuilder private var pendingSection: some View {
        let desk = session.pendingCount
        let mine = session.queuedDeletes.count
        if desk > 0 || mine > 0 {
            Section {
                if desk > 0 {
                    NavigationLink {
                        PendingQueueView(session: session)
                    } label: {
                        NoticeRow(icon: "clock", title: "电脑上排队 \(desk) 张",
                                  detail: session.offline
                                      ? "图库未连接时排队的待删原图，重连后由电脑自动删除，点击查看明细。"
                                      : "图库未连接时排队的待删原图，重连后由电脑自动删除，点击可逐条或全部取消。")
                    }
                }
                if mine > 0 {
                    let live = session.connection == .live
                    NavigationLink {
                        QueuedActionsView(session: session)
                    } label: {
                        NoticeRow(icon: "trash", title: "这台手机有 \(mine) 张待确认",
                                  detail: live ? "点开核对后确认删除，取消会把图片放回列表。"
                                               : "连接电脑后才能确认删除，当前可点击查看明细。",
                                  color: .red)
                    }
                }
            } header: {
                Text("删除原图")
            }
        }
    }

    /// 免费签名快到期（剩不到 2 天）时顶部提醒重新安装。
    @ViewBuilder private var signingSection: some View {
        if SigningExpiry.isSoon, let text = SigningExpiry.text {
            Section {
                NoticeRow(icon: "clock.badge.exclamationmark",
                          title: SigningExpiry.isExpired ? "签名已经到期" : "签名\(text)",
                          detail: "免费签名 7 天到期，到期后拾景无法启动。在电脑上重新安装一次就能续上。")
            }
        }
    }
}

/// 独立的概览横幅容器：隔离 10 秒自动轮播的 `slideName` 状态，避免每次轮播重建整个概览页与壁纸网格。
private struct HeroCardContainer<WideContent: View, StackedContent: View>: View {
    let session: RemoteSession
    let running: Bool
    let wide: Bool
    let allowRotate: Bool
    let onOpenSlideshow: (Wallpaper) -> Void
    @ViewBuilder let wideIdleContent: (Wallpaper?) -> WideContent
    @ViewBuilder let stackedPanel: (Wallpaper?) -> StackedContent

    @State private var slideName: String?

    private var shownHero: Wallpaper? {
        if let slideName, let w = session.wall(named: slideName) { return w }
        return session.hero
    }

    private func heroKind(_ w: Wallpaper) -> ImageKind {
        session.heroName != nil ? .hero : .image
    }

    var body: some View {
        let hero = shownHero
        let canSlide = hero != nil && !running
        let shape = RoundedRectangle(cornerRadius: 20, style: .continuous)
        Group {
            if wide && !running {
                wideIdleContent(hero)
                    .padding(14)
                    .frame(maxWidth: .infinity, minHeight: 230, alignment: .bottom)
                    .background { heroBackground(hero, canSlide: canSlide) }
                    .overlay(alignment: .topTrailing) {
                        if canSlide { heroSlideshowBadge.padding(14) }
                    }
                    .clipShape(shape)
            } else {
                VStack(spacing: 0) {
                    Color.clear
                        .frame(height: wide ? 60 : (running ? 90 : 110))
                        .contentShape(Rectangle())
                        .onTapGesture { if canSlide, let hero { onOpenSlideshow(hero) } }
                        .accessibilityAddTraits(canSlide ? .isButton : [])
                        .accessibilityLabel(canSlide ? "进入幻灯片：\(hero?.name ?? "")" : "")
                    stackedPanel(hero)
                }
                .background { heroBackground(hero, canSlide: canSlide) }
                .overlay(alignment: .topTrailing) {
                    if canSlide { heroSlideshowBadge.padding(12) }
                }
                .clipShape(shape)
            }
        }
        .task(id: allowRotate) {
            guard allowRotate else { return }
            await rotateHero()
        }
        .onChange(of: session.wallsRev) { slideName = nil }
        .onChange(of: session.walls) {
            if let name = slideName, session.wall(named: name) == nil {
                slideName = nil
            }
        }
    }

    private var heroSlideshowBadge: some View {
        HStack(spacing: 5) {
            Image(systemName: "play.fill")
                .font(.system(size: 9, weight: .semibold))
            Text("幻灯片")
                .font(.caption2.weight(.medium))
        }
        .foregroundStyle(.white.opacity(0.94))
        .padding(.horizontal, 10)
        .padding(.vertical, 5)
        .glassBackground(in: Capsule(), tint: .black.opacity(0.24))
        .allowsHitTesting(false)
    }

    @ViewBuilder
    private func heroBackground(_ hero: Wallpaper?, canSlide: Bool) -> some View {
        if let hero {
            WallImage(session: session, wall: hero, kind: heroKind(hero))
                .id(hero.name)
                .transition(.opacity)
                .contentShape(Rectangle())
                .onTapGesture { if canSlide { onOpenSlideshow(hero) } }
        } else {
            Color.groupedCell
        }
    }

    private func rotateHero() async {
        while !Task.isCancelled {
            try? await Task.sleep(for: .seconds(10))
            if Task.isCancelled { return }
            #if os(iOS)
            guard UIApplication.shared.applicationState == .active else { continue }
            #endif
            let walls = session.walls
            guard allowRotate, !ProcessInfo.processInfo.isLowPowerModeEnabled, walls.count > 1 else { continue }
            let start = shownHero.flatMap { session.wallIndex(named: $0.name) } ?? 0
            for step in 1...min(5, walls.count - 1) {
                let next = walls[(start + step) % walls.count]
                guard await ImageStore.shared.load(session, next.name, heroKind(next)) != nil else { continue }
                if Task.isCancelled { return }
                guard session.wall(named: next.name) != nil else { continue }
                withAnimation(.easeInOut(duration: 0.8)) {
                    slideName = next.name == session.hero?.name ? nil : next.name
                }
                break
            }
        }
    }
}

/// 运行中高频进度观察视图：把 SSE 推送的阶段、进度条、日志与删除计数隔离在这里，
/// 避免运行期间重建整个概览页（缩略图网格、方案列表、上一轮对比、状态区）。
private struct HeroRunProgressView: View {
    let session: RemoteSession
    let wide: Bool

    var body: some View {
        if let p = session.runProgress {
            StepsView(steps: p.steps, stage: p.stage)
            VStack(alignment: .leading, spacing: 8) {
                if p.fraction >= 0 {
                    ProgressView(value: p.fraction) {
                        progressLabel(p)
                    }
                } else {
                    ProgressView { progressLabel(p) }
                }
                if let line = p.lastLine, !line.isEmpty {
                    Text(line).font(.footnote).foregroundStyle(.secondary).lineLimit(2)
                }
            }
            if p.steps.contains(Step.filter.rawValue) {
                deleteRow(p).font(.subheadline)
            }
            if !wide {
                StopRunButton(session: session).buttonStyle(.bordered).frame(maxWidth: .infinity)
            }
        }
    }

    private func progressLabel(_ p: RemoteSession.RunProgress) -> some View {
        HStack {
            Text(p.label ?? "").font(.subheadline.bold())
            Spacer()
            if p.fraction >= 0 {
                Text(p.fraction, format: .percent.precision(.fractionLength(0)))
                    .font(.subheadline).foregroundStyle(.secondary).monospacedDigit()
            }
        }
    }

    private func deleteRow(_ p: RemoteSession.RunProgress) -> some View {
        let n = p.runDelete ? p.deleted : p.rejected
        let title = p.runDelete ? "已删除 \(n) 张不合格原图" : "发现 \(n) 张不合格（模拟运行，未删除）"
        return Label {
            VStack(alignment: .leading, spacing: 2) {
                Text(title)
                if p.deleteFailed > 0 {
                    Text("\(p.deleteFailed) 张删除失败，详情看电脑上的日志").font(.footnote).foregroundStyle(.red)
                }
            }
        } icon: {
            Image(systemName: p.runDelete ? "trash" : "eye")
                .foregroundStyle(n == 0 ? Color.secondary : (p.runDelete ? Color.red : Color.orange))
        }
    }
}

/// 运行中停止按钮：独立观察 `runProgress.stopping`，宽屏布局下也不会让外层概览页订阅高频进度。
private struct StopRunButton: View {
    let session: RemoteSession

    var body: some View {
        let stopping = session.runProgress?.stopping == true
        Button(role: .destructive) {
            Task { await session.stop() }
        } label: {
            Label(stopping ? "正在停止…" : "停止", systemImage: "stop.circle")
        }
        .disabled(stopping || session.busy || session.offline)
    }
}

/// 运行步骤：筛选 → 采样 → 复制 → 刷新，做完的打勾、正在做的高亮。
struct StepsView: View {
    let steps: [String]
    let stage: String?

    var body: some View {
        let steps = self.steps.compactMap(Step.init(rawValue:))
        let current = steps.firstIndex { $0.rawValue == stage } ?? 0
        ViewThatFits(in: .horizontal) {
            HStack(spacing: 6) { items(steps, current, showLines: true) }
            HStack(spacing: 10) { items(steps, current, showLines: false) }
        }
        .padding(.vertical, 4)
        .accessibilityElement(children: .ignore)
        .accessibilityLabel("第 \(current + 1) 步，共 \(steps.count) 步：\(steps.indices.contains(current) ? steps[current].title : "")")
    }

    @ViewBuilder
    private func items(_ steps: [Step], _ current: Int, showLines: Bool) -> some View {
        ForEach(Array(steps.enumerated()), id: \.offset) { i, step in
            if i > 0 && showLines {
                Capsule().fill(i <= current ? Color.accentColor : Color.secondary.opacity(0.3))
                    .frame(minWidth: 12, maxWidth: .infinity).frame(height: 2)
            }
            HStack(spacing: 4) {
                Image(systemName: i < current ? "checkmark.circle.fill" : (i == current ? "\(i + 1).circle.fill" : "\(i + 1).circle"))
                    .foregroundStyle(i <= current ? Color.accentColor : Color.secondary)
                Text(step.title)
                    .font(.subheadline.weight(i == current ? .semibold : .regular))
                    .foregroundStyle(i <= current ? .primary : .secondary)
                    .fixedSize()
            }
        }
    }
}

/// 工具栏上的连接状态标识：已连接时只显示紧凑小绿点；断开 / 重连 / 离线模式 / 配对失效时附带状态文字。
struct ConnectionBadge: View {
    let connection: RemoteSession.Connection
    /// 离线模式（手动或蜂窝网络）：没有在重连
    var held = false

    var body: some View {
        let look = ConnectionStatusLook(connection: connection, held: held)
        if look.isLive {
            Circle()
                .fill(look.color)
                .frame(width: 9, height: 9)
                .frame(width: 18, height: 18) // 正方形容器让 iOS 26/27 玻璃工具栏气泡保持正圆，旧版也有适度留白
                .accessibilityElement(children: .ignore)
                .accessibilityLabel("连接状态：\(look.text)")
        } else {
            Label {
                Text(look.text)
            } icon: {
                Circle().fill(look.color).frame(width: 8, height: 8)
            }
            .labelStyle(.titleAndIcon)
            .font(.footnote)
            .foregroundStyle(.secondary)
            .padding(.horizontal, 8) // 工具栏会给它包一层玻璃气泡，不留边距的话字贴着边
            .fixedSize()
            .accessibilityLabel("连接状态：\(look.text)")
        }
    }
}

extension Color {
    /// 分组列表的页面底色和卡片底色（宽屏顶部卡片要和下面的列表一致）。
    #if os(iOS)
    static let groupedBackground = Color(uiColor: .systemGroupedBackground)
    static let groupedCell = Color(uiColor: .secondarySystemGroupedBackground)
    #else
    static let groupedBackground = Color(nsColor: .windowBackgroundColor)
    static let groupedCell = Color(nsColor: .controlBackgroundColor)
    #endif
}
