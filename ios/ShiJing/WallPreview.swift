import SwiftUI
import UIKit

/// 大图预览：左右滑翻看壁纸文件夹里的全部图片（首尾相接，和桌面一样），双指缩放，
/// 底部缩略图条可以拖着快速找图，点顶部编号可以输入编号跳转。
/// 上下滑分两级（用户要求）：上滑一次显示文件名（顶栏和缩略图条都在），再上滑进入全屏（全部藏起来只剩图）；
/// 全屏下滑回到常态（顶栏和缩略图条回来），文件名开着时下滑也是回到常态，常态下滑（图跟着手指）才关闭预览。
/// 缩略图条不会在收文件名的时候莫名其妙消失。操作完停在原位置，看到的就是下一张。
///
/// 按钮照各设备的系统相册（v0.3.163，对着 Duo、iPad、iPhone 上的相册截图定的）：只有图标、不带文字。
/// 宽屏（Duo 内屏、iPad）放在顶部一排——左边关闭、撤销、编号，右边分享和整理操作；宽屏横放（Duo 内屏、
/// 外屏）时按钮收到右边一竖列，像相册横放那样。普通 iPhone 和 Duo 外屏放不下这一排，还是底部一排：
/// 左边分享、中间一块玻璃装三个整理操作、右边红色的删除。
///
/// 翻页是自己写的（只摆上一张、当前、下一张三页，跟着手指移动），不用 TabView(.page) / 分页 ScrollView：
/// 首尾循环、缩放后单指平移、往下拖关闭都要和翻页抢同一个拖动手势，放在一起判断方向最省事。
/// TabView 还会按扣掉安全区的宽度分页，iPhone Duo 内屏横放时侧边有传感器区，每页比屏幕窄（踩过）。
struct WallPreview: View {
    let session: RemoteSession
    @State var current: String
    @State var confirmDelete: Wallpaper?
    @State private var chrome = true
    /// 文件名（和原图路径）：上滑显示，下滑收起。关闭、分享和四个整理操作常驻，不用上滑
    @State var showsInfo = false
    /// 正在向下拖关闭（仅在状态切换瞬间改变，不随 60–120Hz 手势位移刷新顶栏/底栏/缩略图条）
    @State private var dismissing = false
    /// 当前这张图本地是否存有原图缓存（异步查询，避免在 body 热路径同步调 FileManager.fileExists）
    @State var hasCachedOriginal = false

    @State var screenMidX: CGFloat?
    /// 整页量到的尺寸（图片排版用）
    @State private var screenSize = CGSize.zero
    /// 窗口的大小：判断版式（宽屏 / 右边一列 / 是否横放）只认它，见 layoutSize
    @State private var windowSize = CGSize.zero
    /// 前置摄像头（被占用的那块玻璃）在页面里的位置：iPhone Duo 外屏竖放时在右上，横放时跟着设备转到左边或右边。
    /// 右边那一列按钮就放在这同一侧，和摄像头、状态栏对齐（`reservedRegions(kind: .occlusion)`，iOS 27.1 起）
    @State var cameraFrame: CGRect = CGRect(x: 0, y: 0, width: 0, height: 0)
    /// 右上角遮挡区（前置摄像头、状态栏、灵动岛里的实时活动）：
    /// - `bottom`：右半屏上半部分所有遮挡区的最低处（外屏竖放让开竖排状态栏，内屏竖放落到下方时也要让开）
    /// - `topWidth`：顶栏高度内遮挡区从屏右缘往左占的宽度（内屏竖放避让状态栏和灵动岛）
    struct TopRightOcclusion: Equatable {
        var bottom: CGFloat?
        var topWidth: CGFloat = 0
    }
    @State var topRightOcclusion = TopRightOcclusion()
    /// 顶栏下沿、底栏上沿（全局坐标）：竖屏完整显示时图片放在两者之间，不被底栏挡住
    @State var topBarBottom: CGFloat = 0
    /// 窗口的安全区：整页 `ignoresSafeArea` 铺满之后，页面里量到的安全区是 0，所以从窗口上取。
    /// 靠一层探针视图（`WindowMetrics`）在窗口布局完时报告——直接在 SwiftUI 的
    /// `onGeometryChange` 里读窗口 insets，转屏时读到的是转屏前那一份（SwiftUI 先布局、
    /// UIKit 后更新窗口 insets），横屏会一直用竖屏的 82pt（踩过）。
    @State var windowSafe = UIEdgeInsets.zero
    @State var bottomBarTop: CGFloat?
    @State var jumping = false
    /// 打开输编号提示框那一刻的版式尺寸（见 layoutSize）
    @State var jumpLayout = CGSize.zero
    @State var jumpText = ""
    @Environment(\.dismiss) var dismiss

    /// 文件名开着还是收着：关预览时记住，下次打开还是上次的样子
    private static let infoOpenKey = "previewInfoOpen"

    init(session: RemoteSession, startName: String) {
        self.session = session
        _current = State(initialValue: startName)
        let remembered = UserDefaults.standard.bool(forKey: Self.infoOpenKey)
        _showsInfo = State(initialValue: remembered)
        #if DEBUG
        // 截图用：-demoInfo 打开时直接显示文件名，-demoFullscreen 直接进全屏
        if ProcessInfo.processInfo.arguments.contains("-demoInfo") {
            _showsInfo = State(initialValue: true)
        }
        if ProcessInfo.processInfo.arguments.contains("-demoFullscreen") {
            _chrome = State(initialValue: false)
        }
        #endif
    }

    var walls: [Wallpaper] { session.walls }
    var index: Int? { session.wallIndex(named: current) }
    var wall: Wallpaper? { index.map { walls[$0] } }

    /// 判断版式用的尺寸：窗口的大小，不是页面当场量到的 `screenSize`。
    /// Duo 内屏输编号跳转时要弹提示框、弹数字键盘，这期间 SwiftUI 量到的尺寸会变一下，
    /// 右边那一列按钮就跑到顶部一排去、删除按钮正好落在灵动岛上（v0.3.175 用户反馈）。
    /// 窗口大小只在转屏、窗口拉伸时变；还没探针读数时退回当场量到的尺寸。
    /// 输编号的提示框弹着的这段时间干脆按打开之前的尺寸算（`jumpLayout`）：
    /// 跳转只是换一张图，不该让按钮挪位置。
    var layoutSize: CGSize {
        if jumping, jumpLayout != .zero { return jumpLayout }
        return windowSize == .zero ? screenSize : windowSize
    }

    /// 宽屏（Duo 内屏、iPad）：按钮照系统相册放到顶部一排。普通 iPhone（402 宽）放不下
    /// 一排按钮加编号，还是底部一排。
    var wide: Bool { layoutSize.width >= 640 }

    /// 按钮列放右边还是左边（只有右边一竖列那几种版式才用得上）。
    /// 竖放固定在右边：Duo 外屏竖放时摄像头在右上角，时间和 Wi‑Fi 也竖着排在右上；
    /// 横放时位置随前置摄像头所在侧调整（Duo 外屏横放两个方向，摄像头分别位于左上、右下）。
    /// **算出来，不要存**：以前存成 `columnOnRight`、只在遮挡区变化时重算，横放转到竖放而遮挡区
    /// 报的还是同一块时，列会一直停在左边（v0.4.2 用户反馈外屏竖放偶尔跑到左边）。
    /// 遮挡区比半屏还宽（量错了）也不采信，保持在右边。
    var columnOnRight: Bool {
        let s = layoutSize
        if s == .zero || s.height >= s.width { return true }
        guard cameraFrame != .zero, cameraFrame.width < s.width / 2 else { return true }
        return cameraFrame.midX > s.width / 2
    }

    /// 右边一竖列（照系统相册）：Duo 内屏横放、外屏横放和竖放都是这样（外屏系统报的是 regular 尺寸类，
    /// 但系统相册在它上面照样用右侧一列）。只有高度够的宽屏才用顶部一排（iPad、Duo 内屏竖放），
    /// 所以按高度分：约 700 以下收成一列。按屏幕形状判断，不按机型。
    /// 宽度门槛取 420：真机 Duo 外屏量到 457×678、模拟器是 466×678，普通 iPhone 竖屏只有 402 宽
    /// 且高都 ≥ 700，420 两边都不卡（v0.3.165 踩过：先前写 460，真机差 3pt 落空，外屏还是底部一排）。
    var sideColumn: Bool {
        layoutSize.height < 700 && layoutSize.width >= 420
    }

    /// 侧列放不下常规尺寸时的小一号。门槛按「整列（含撤销）放不放得下」算：常规尺寸整列约 44×4 + 48 + 8×4 ≈ 316，
    /// 加上离边距的一点留白，屏幕高 380 以下的才需要缩（iPhone SE 横放 375）；Duo 外屏横放 466、
    /// iPhone 15 Pro 横放 402 都用常规寸（v0.3.166：以前按 520 分，Duo 外屏横放被当成小屏，按钮 38 比系统相册小一号）。
    var tightColumn: Bool { sideColumn && layoutSize.height < 380 }

    /// 横放、右边一竖列，屏幕小（Duo 外屏、普通手机横放）。这些形状下系统自己就不画状态栏，
    /// 我们也不显示。Duo 内屏横放例外（屏幕高 669）：系统相册在那里保留右上角那块状态栏
    /// （时间、电量、信号竖着排），按钮列从它下面开始排——所以不能一律藏掉。
    private var hideStatusBarInLandscape: Bool {
        sideColumn && layoutSize.width > layoutSize.height && layoutSize.height < 640
    }

    var body: some View {
        ZStack(alignment: .top) {
            PreviewCanvas(
                session: session,
                current: $current,
                chrome: $chrome,
                showsInfo: $showsInfo,
                dismissing: $dismissing,
                screenMidX: $screenMidX,
                screenSize: $screenSize,
                cameraFrame: $cameraFrame,
                topRightOcclusion: $topRightOcclusion,
                topBarBottom: topBarBottom,
                bottomBarTop: bottomBarTop,
                onDismiss: { dismiss() }
            )
            // 顶栏底栏浮在图上
            if chrome {
                // 顶栏、底栏、右边那一列都放进同一个 ZStack：overlay 给子视图的高度提案不一定等于整屏，
                // 侧列想贴顶时被压到中间偏下（v0.3.168 内屏横放踩过，改了 `.frame(alignment:)` 也不动）。
                ZStack(alignment: .top) {
                    VStack(spacing: 0) {
                        topBar
                        Spacer()
                        if let wall { bottomBar(wall) }
                    }
                    // 底部让开小横条（整页铺满了，安全区得自己留）
                    .padding(.bottom, max(24, windowSafe.bottom + 12))

                    // 宽屏横放：按钮照系统相册收到一竖列，放在前置摄像头那一侧（和状态栏对齐）
                    if sideColumn, let wall {
                        HStack(spacing: 0) {
                            if !columnOnRight {
                                sideButtons(wall)
                                Spacer(minLength: 0)
                            } else {
                                Spacer(minLength: 0)
                                sideButtons(wall)
                            }
                        }
                        .frame(maxHeight: .infinity)
                    }
                }
                .opacity(dismissing ? 0 : 1)
                .ignoresSafeArea(.keyboard) // 输入编号时底栏别被键盘顶上去
                .transition(.opacity)
            }
        }
        // 整页铺满：全屏页的内容区会被首页那条浮动标签栏挤窄 84pt（只有 382 宽），
        // 顶栏底栏跟着一起缩的话编号不在屏幕正中、按钮整排偏左
        .ignoresSafeArea()
        // 窗口的安全区和大小（转屏后会自己重报，见 WindowMetrics）
        .background(WindowMetrics { insets, size in
            if insets != windowSafe { windowSafe = insets }
            if size != windowSize { windowSize = size }
        }.allowsHitTesting(false))
        .overlay(alignment: .top) { NoticeBubble(text: session.notice).padding(.top, 60) }
        .presentationBackground(.clear)
        .preferredColorScheme(.dark)
        // 隐藏顶栏底栏时状态栏也藏掉；小屏横放（外屏、普通手机）也一样：系统本来就不显示，
        // 留着会压到右边那一列上。Duo 内屏横放不藏——系统相册在那里照样显示，列从它下面开始。
        .statusBarHiddenCompat(!chrome || dismissing || hideStatusBarInLandscape)
        // 删除确认不挂在这一层：iPad、Duo 这种 regular 宽度上确认框是 popover，挂整页会飘到屏幕中间，
        // 和按下那颗删除按钮差很远。改挂在每个版式的删除按钮上（见 topActions / sideButtons / actionRow）。
        .alert("操作没有完成", isPresented: Binding(
            get: { session.actionError != nil },
            set: { if !$0 { session.actionError = nil } })
        ) {
            Button("好") {}
        } message: {
            Text(session.actionError ?? "")
        }
        .alert("跳到第几张", isPresented: $jumping) {
            TextField("1–\(walls.count)", text: $jumpText).iOSKeyboard(.numberPad)
            Button("跳转") {
                if let n = Int(jumpText), (1...walls.count).contains(n) { go(to: walls[n - 1].name) }
            }
            Button("取消", role: .cancel) {}
        }
        .onChange(of: session.walls) { old, new in
            // 当前这张被移出了：停在原来的位置（就是下一张），删光了就关掉
            guard session.wall(named: current) == nil else { return }
            if new.isEmpty {
                dismiss()
                return
            }
            let oldIdx = old.firstIndex { $0.name == current } ?? 0
            go(to: new[min(oldIdx, new.count - 1)].name)
        }
        .sensoryFeedback(.success, trigger: session.walls.count) { old, new in new < old }
        // 关掉预览：记住操作列表是开着还是收着，下次打开还是这个样子
        .onDisappear {
            session.coverDepth = max(0, session.coverDepth - 1)
            UserDefaults.standard.set(showsInfo, forKey: Self.infoOpenKey)
        }
        .onAppear {
            session.coverDepth += 1
            demoOpenDialogs()
        }
        .task(id: "\(current)|\(session.offline)") {
            guard session.offline else {
                hasCachedOriginal = false
                return
            }
            let macID = session.macID.uuidString
            let name = current
            let exists = await Task.detached(priority: .userInitiated) {
                ImageStore.cachedOriginal(macID: macID, name: name) != nil
            }.value
            guard !Task.isCancelled, current == name else { return }
            hasCachedOriginal = exists
        }
    }

    /// 截图用：模拟器里点不动按钮，用启动参数直接把删除确认框弹出来，看它弹在哪
    private func demoOpenDialogs() {
        #if DEBUG
        if ProcessInfo.processInfo.arguments.contains("-demoConfirmDelete") {
            DispatchQueue.main.asyncAfter(deadline: .now() + 2) { confirmDelete = wall }
        }
        #endif
    }

    func go(to name: String) {
        current = name
    }
}

/// 大图预览的独立手势画布：把 60–120Hz 拖动/缩放/平移状态与静态预模糊背景隔离在子视图里，
/// 手势过程中不触发外层顶栏、底栏、缩略图条和按钮重算。
private struct PreviewCanvas: View {
    let session: RemoteSession
    @Binding var current: String
    @Binding var chrome: Bool
    @Binding var showsInfo: Bool
    @Binding var dismissing: Bool
    @Binding var screenMidX: CGFloat?
    @Binding var screenSize: CGSize
    @Binding var cameraFrame: CGRect
    @Binding var topRightOcclusion: WallPreview.TopRightOcclusion
    let topBarBottom: CGFloat
    let bottomBarTop: CGFloat?
    let onDismiss: () -> Void

    private enum Axis { case page, dismiss, levels, pan, ignore }
    @State private var axis: Axis?
    @State private var dragX: CGFloat = 0
    @State private var dragY: CGFloat = 0
    @State private var scale: CGFloat = 1
    @State private var baseScale: CGFloat = 1
    @State private var offset: CGSize = .zero
    @State private var baseOffset: CGSize = .zero
    @State private var pinching = false
    @State private var panStart: CGSize?
    @State private var flipped = false
    @State private var dismissed = false
    @State private var pageGen = 0
    @State private var canvasSize: CGSize = .zero
    /// 系统打断手势（锁屏、下拉通知/控制中心、切后台）时 SwiftUI 不会调用 `.onEnded`，
    /// 但一定会把 `@GestureState` 复位为 false，借此检测并恢复被中断的拖动/缩放。
    @GestureState private var isDragging = false
    @GestureState private var isPinching = false
    /// 后台预模糊好的低分辨率氛围背景图，避免手势帧上实时执行全屏 `.blur(radius: 40)`
    @State private var backdrop: PlatformImage?
    @Environment(\.scenePhase) private var scenePhase

    private static let pageGap: CGFloat = 16
    private static let dismissDistance: CGFloat = 120
    private static let pageDistance: CGFloat = 80
    private static let maxScale: CGFloat = 5
    private static let panelDistance: CGFloat = 40

    private var walls: [Wallpaper] { session.walls }
    private var index: Int? { session.wallIndex(named: current) }
    private var wall: Wallpaper? { index.map { walls[$0] } }
    private var dragProgress: CGFloat { min(max(dragY, 0) / 400, 1) }
    private var zoomed: Bool { scale > 1.01 }

    var body: some View {
        GeometryReader { geo in
            let size = geo.size
            ZStack {
                Color.black
                if let backdrop {
                    Image(platformImage: backdrop)
                        .resizable()
                        .scaledToFill()
                        .frame(width: size.width, height: size.height)
                        .overlay(Color.black.opacity(0.45))
                        .clipped()
                        .opacity(1 - dragProgress)
                } else {
                    Color.black.opacity(1 - dragProgress * 0.85)
                }
                pages(size)
                    .scaleEffect(1 - dragProgress * 0.25)
                    .offset(y: max(dragY, 0))
            }
            .frame(width: size.width, height: size.height)
            .onGeometryChange(for: CGFloat.self) { $0.frame(in: .global).midX } action: {
                if $0 != screenMidX { screenMidX = $0 }
            }
            .onGeometryChange(for: CGSize.self) { $0.size } action: {
                if $0 != canvasSize { canvasSize = $0 }
                if $0 != screenSize { screenSize = $0 }
            }
            .onGeometryChange(for: CGRect.self) { proxy in
                if #available(iOS 27.1, *) {
                    let size = proxy.size
                    let regions = proxy.reservedRegions(kind: .occlusion)
                    let edges = regions.map(\.frame).filter {
                        !$0.isEmpty && $0.width < size.width / 2
                            && abs($0.midX - size.width / 2) > size.width * 0.2
                    }
                    return edges.max { abs($0.midX - size.width / 2) < abs($1.midX - size.width / 2) } ?? .zero
                }
                return .zero
            } action: { f in
                if f != cameraFrame { cameraFrame = f }
            }
            .onGeometryChange(for: WallPreview.TopRightOcclusion.self) { proxy in
                if #available(iOS 27.1, *) {
                    let size = proxy.size
                    let regions = proxy.reservedRegions(kind: .occlusion).map(\.frame).filter {
                        !$0.isEmpty && $0.maxX > size.width / 2 && $0.minY < size.height / 2
                            && $0.width < size.width * 0.85
                    }
                    let bottom = regions.filter { $0.midX > size.width / 2 }.map(\.maxY).max()
                    let topMinX = regions.filter { $0.minY < 100 }.map(\.minX).min()
                    let topWidth = topMinX.map { max(0, size.width - $0) } ?? 0
                    return WallPreview.TopRightOcclusion(bottom: bottom, topWidth: topWidth)
                }
                return WallPreview.TopRightOcclusion()
            } action: { o in
                if o != topRightOcclusion { topRightOcclusion = o }
            }
            .contentShape(Rectangle())
            .gesture(
                ExclusiveGesture(
                    TapGesture(count: 2).onEnded { doubleTap() },
                    TapGesture().onEnded {
                        withAnimation(.easeOut(duration: 0.2)) { chrome.toggle() }
                    }
                )
            )
            .simultaneousGesture(dragGesture(size))
            .simultaneousGesture(magnifyGesture(size))
        }
        .onChange(of: current) { _, _ in
            pageGen &+= 1
            resetZoom()
            flipped = false
        }
        .onChange(of: isDragging) { was, active in
            // 正常松手时 `.onEnded` 已把 axis 清为 nil；若仍非 nil 说明手势被系统取消（锁屏、下拉系统栏等）
            if was, !active, axis != nil {
                cancelInFlightGestures(animated: true)
            }
        }
        .onChange(of: isPinching) { was, active in
            if was, !active, pinching {
                cancelInFlightGestures(animated: true)
            }
        }
        .onChange(of: scenePhase) { _, phase in
            // 锁屏 / 进后台或刚解锁回前台时立刻清理残留的拖动/缩放/下拉关闭态，避免解锁后卡在半缩偏移画面且隐藏顶底栏
            if phase != .active || axis != nil || dismissing || dragY != 0 || pinching {
                cancelInFlightGestures(animated: false)
            }
        }
        // `.fullScreenCover` 内部的 `@Environment(\.scenePhase)` 在部分 iOS 版本上可能滞后或漏报，
        // 同时监听 UIKit 生命周期通知确保锁屏、拉下系统栏与解锁回前台一定及时复位。
        .onReceive(NotificationCenter.default.publisher(for: UIApplication.willResignActiveNotification)) { _ in
            cancelInFlightGestures(animated: false)
        }
        .onReceive(NotificationCenter.default.publisher(for: UIApplication.didBecomeActiveNotification)) { _ in
            if axis != nil || dismissing || dragX != 0 || dragY != 0 || pinching {
                cancelInFlightGestures(animated: false)
            }
        }
        .task(id: current) {
            let name = current
            let store = ImageStore.shared
            let thumb: PlatformImage?
            if let img = store.cached(session, name, .thumb) {
                thumb = img
            } else {
                thumb = await store.load(session, name, .thumb)
            }
            guard !Task.isCancelled, current == name else { return }
            guard let thumb else {
                backdrop = nil
                return
            }
            let blurred = await Task.detached(priority: .userInitiated) {
                ImageStore.blurredBackdrop(from: thumb)
            }.value
            guard !Task.isCancelled, current == name else { return }
            backdrop = blurred ?? thumb
        }
    }

    @ViewBuilder
    private func pages(_ size: CGSize) -> some View {
        let n = walls.count
        if let i = index {
            let slots: [Int] = n == 1 ? [0] : n == 2 ? [0, dragX <= 0 ? 1 : -1] : [-1, 0, 1]
            let pages = slots.map { PageSlot(d: $0, w: walls[(i + $0 + n) % n]) }
            let hideNeighbors = dismissing || dragY > 0
            ZStack {
                ForEach(pages) { p in
                    let d = p.d
                    PreviewPage(session: session, wall: p.w, size: size,
                                fitInsets: fitInsets(size),
                                flipped: d == 0 && flipped,
                                scale: d == 0 ? scale : 1,
                                offset: d == 0 ? offset : .zero)
                        .offset(x: CGFloat(d) * (size.width + Self.pageGap) + dragX)
                        .opacity(d == 0 || !hideNeighbors ? 1 : 0)
                }
            }
        }
    }

    private func fitInsets(_ size: CGSize) -> (top: CGFloat, bottom: CGFloat) {
        guard chrome, let b = bottomBarTop, !dismissing else { return (0, 0) }
        return (topBarBottom, max(0, size.height - b))
    }

    private func step(_ d: Int) {
        guard let i = index, !walls.isEmpty else { return }
        let n = walls.count
        current = walls[(i + d + n) % n].name
        resetZoom()
        flipped = false
    }

    private func resetZoom() {
        scale = 1
        baseScale = 1
        offset = .zero
        baseOffset = .zero
    }

    private func doubleTap() {
        withAnimation(.spring(duration: 0.3)) {
            if zoomed {
                resetZoom()
            } else {
                flipped.toggle()
            }
        }
    }

    private func setAxis(_ next: Axis?) {
        axis = next
        let isDismiss = next == .dismiss
        if dismissing != isDismiss { dismissing = isDismiss }
    }

    private func cancelInFlightGestures(animated: Bool) {
        guard !dismissed else { return }
        pageGen &+= 1
        let needsReset = axis != nil || dismissing || dragX != 0 || dragY != 0 || pinching || panStart != nil
        guard needsReset else { return }
        setAxis(nil)
        pinching = false
        panStart = nil
        let reset = {
            dragX = 0
            dragY = 0
            if scale < 1.05 {
                resetZoom()
            } else {
                scale = min(scale, Self.maxScale)
                offset = canvasSize == .zero ? .zero : clamped(offset, canvasSize)
                baseScale = scale
                baseOffset = offset
            }
        }
        if animated {
            withAnimation(.spring(duration: 0.28)) { reset() }
        } else {
            var t = Transaction()
            t.disablesAnimations = true
            withTransaction(t) { reset() }
        }
    }

    private var appIsActive: Bool {
        scenePhase == .active && UIApplication.shared.applicationState == .active
    }

    private func dragGesture(_ size: CGSize) -> some Gesture {
        DragGesture(minimumDistance: 8)
            .updating($isDragging) { _, active, _ in active = true }
            .onChanged { v in
                // 锁屏/解锁过渡态或系统浮层接管期间忽略残余触摸，防止误入下拉关闭态
                guard appIsActive else { return }
                let t = v.translation
                if axis == nil {
                    pageGen &+= 1
                    if zoomed || pinching {
                        setAxis(.pan)
                    } else if abs(t.width) > abs(t.height) {
                        setAxis(.page)
                    } else if t.height < 0 {
                        setAxis(chrome && !showsInfo ? .levels : .ignore)
                    } else if chrome && !showsInfo {
                        setAxis(.dismiss)
                    } else {
                        setAxis(.levels)
                    }
                }
                switch axis {
                case .page:
                    dragX = t.width
                case .dismiss:
                    dragY = t.height
                case .pan:
                    guard !pinching else { return }
                    if panStart == nil {
                        panStart = t
                        baseOffset = offset
                    }
                    let s = panStart ?? .zero
                    offset = CGSize(width: baseOffset.width + t.width - s.width,
                                    height: baseOffset.height + t.height - s.height)
                default:
                    break
                }
            }
            .onEnded { v in
                let ended = axis
                setAxis(nil)
                panStart = nil
                switch ended {
                case .page:
                    finishPage(v, size)
                case .dismiss:
                    if v.translation.height > Self.dismissDistance || v.predictedEndTranslation.height > Self.dismissDistance * 3 {
                        dismissed = true
                        setAxis(.dismiss)
                        onDismiss()
                    } else {
                        withAnimation(.spring(duration: 0.3)) { dragY = 0 }
                    }
                case .levels:
                    let h = v.translation.height, p = v.predictedEndTranslation.height
                    let up = h < -Self.panelDistance || p < -Self.panelDistance * 3
                    let down = h > Self.panelDistance || p > Self.panelDistance * 3
                    withAnimation(.spring(duration: 0.35)) {
                        if up, chrome, !showsInfo {
                            showsInfo = true
                        } else if down {
                            if showsInfo {
                                showsInfo = false
                            } else {
                                chrome = true
                            }
                        }
                    }
                case .pan:
                    guard !pinching else { return }
                    withAnimation(.spring(duration: 0.3)) { offset = clamped(offset, size) }
                    baseOffset = clamped(offset, size)
                default:
                    break
                }
            }
    }

    private func finishPage(_ v: DragGesture.Value, _ size: CGSize) {
        let w = size.width
        let moved = v.translation.width
        let flung = v.predictedEndTranslation.width
        let need = min(w * 0.2, Self.pageDistance)
        let fling = min(w * 0.6, Self.pageDistance * 3)
        var d = 0
        if walls.count > 1 {
            if moved < -need || flung < -fling { d = 1 }
            if moved > need || flung > fling { d = -1 }
        }
        guard d != 0 else {
            withAnimation(.spring(duration: 0.3)) { dragX = 0 }
            return
        }
        pageGen &+= 1
        let gen = pageGen
        withAnimation(.easeOut(duration: 0.2)) {
            dragX = -CGFloat(d) * (w + Self.pageGap)
        } completion: {
            guard pageGen == gen else { return }
            var t = Transaction()
            t.disablesAnimations = true
            withTransaction(t) {
                step(d)
                dragX = 0
            }
        }
    }

    private func magnifyGesture(_ size: CGSize) -> some Gesture {
        MagnifyGesture()
            .updating($isPinching) { _, active, _ in active = true }
            .onChanged { v in
                guard appIsActive else { return }
                if !pinching {
                    pinching = true
                    if axis == .page { withAnimation(.spring(duration: 0.2)) { dragX = 0 } }
                    setAxis(.pan)
                    baseOffset = offset
                    baseScale = scale
                }
                let s = min(max(baseScale * v.magnification, 0.8), Self.maxScale * 1.2)
                let k = s / baseScale
                let p = CGPoint(x: v.startLocation.x - size.width / 2, y: v.startLocation.y - size.height / 2)
                scale = s
                offset = CGSize(width: baseOffset.width * k + p.x * (1 - k),
                                height: baseOffset.height * k + p.y * (1 - k))
                panStart = nil
            }
            .onEnded { _ in
                pinching = false
                setAxis(nil)
                withAnimation(.spring(duration: 0.3)) {
                    if scale < 1.05 {
                        resetZoom()
                    } else {
                        scale = min(scale, Self.maxScale)
                        offset = clamped(offset, size)
                    }
                }
                baseScale = scale
                baseOffset = offset
            }
    }

    private func clamped(_ o: CGSize, _ size: CGSize) -> CGSize {
        guard let wall, let img = PreviewPage.image(session, wall) else { return .zero }
        let fill = PreviewPage.prefersFill(img.size, in: size) != flipped
        let base = PreviewPage.fitted(img.size, in: PreviewPage.box(size, fill: fill, insets: fitInsets(size)), fill: fill)
        let mx = max(0, (base.width * scale - size.width) / 2)
        let my = max(0, (base.height * scale - size.height) / 2)
        return CGSize(width: min(max(o.width, -mx), mx), height: min(max(o.height, -my), my))
    }
}
