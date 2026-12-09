import XCTest
@testable import 拾景

@MainActor
final class PreviewAndLogicTests: XCTestCase {
    func testPreviewPageGeometry() {
        // 横屏 + 16:9 图（比例接近）优先铺满；超宽图（裁切超过 30%）改完整显示；竖屏一律完整显示
        XCTAssertTrue(PreviewPage.prefersFill(CGSize(width: 3840, height: 2160), in: CGSize(width: 951, height: 669)))
        XCTAssertFalse(PreviewPage.prefersFill(CGSize(width: 5120, height: 1440), in: CGSize(width: 951, height: 669)))
        XCTAssertFalse(PreviewPage.prefersFill(CGSize(width: 3840, height: 2160), in: CGSize(width: 402, height: 874)))
        XCTAssertFalse(PreviewPage.prefersFill(.zero, in: CGSize(width: 951, height: 669)))

        // box 在完整显示时扣掉上下安全区，且至少保留 1/3 高度；铺满时不扣
        let fullBox = PreviewPage.box(CGSize(width: 400, height: 900), fill: true, insets: (100, 120))
        XCTAssertEqual(fullBox, CGSize(width: 400, height: 900))
        let fitBox = PreviewPage.box(CGSize(width: 400, height: 900), fill: false, insets: (100, 120))
        XCTAssertEqual(fitBox, CGSize(width: 400, height: 680))
        let clampedBox = PreviewPage.box(CGSize(width: 400, height: 300), fill: false, insets: (150, 150))
        XCTAssertEqual(clampedBox.height, 100)

        // fitted 按比例缩放
        let fittedContain = PreviewPage.fitted(CGSize(width: 4000, height: 2000), in: CGSize(width: 400, height: 400), fill: false)
        XCTAssertEqual(fittedContain.width, 400, accuracy: 0.01)
        XCTAssertEqual(fittedContain.height, 200, accuracy: 0.01)

        let fittedFill = PreviewPage.fitted(CGSize(width: 4000, height: 2000), in: CGSize(width: 400, height: 400), fill: true)
        XCTAssertEqual(fittedFill.width, 800, accuracy: 0.01)
        XCTAssertEqual(fittedFill.height, 400, accuracy: 0.01)
    }

    func testFolderNameExtraction() {
        XCTAssertEqual(
            AllWallpapersView.folderName(of: TestFixtures.makeWall("1.jpg", source: "/Volumes/Media0/系列A/子目录B/1.jpg")),
            "系列A/子目录B"
        )
        XCTAssertEqual(
            AllWallpapersView.folderName(of: TestFixtures.makeWall("2.jpg", source: "/Volumes/Media0/A/B/C/D/2.jpg")),
            "C/D"
        )
        XCTAssertEqual(
            AllWallpapersView.folderName(of: TestFixtures.makeWall("3.jpg", source: "/Volumes/Media0/单层/3.jpg")),
            "单层"
        )
        XCTAssertNil(AllWallpapersView.folderName(of: TestFixtures.makeWall("4.jpg", source: nil)))
        XCTAssertNil(AllWallpapersView.folderName(of: TestFixtures.makeWall("5.jpg", source: "")))
    }

    func testWallActionAvailabilityAndEnablement() {
        let mac = TestFixtures.makeMac()
        let session = RemoteSession(mac: mac, store: MacStore())
        session.connection = .live
        session.state = TestFixtures.makeState(running: false)

        let normal = TestFixtures.makeWall("normal.jpg", source: "/Volumes/Media0/a/normal.jpg", sampleOnly: false)
        let sampleOnly = TestFixtures.makeWall("sample.jpg", source: "/Volumes/Media0/b/sample.jpg", sampleOnly: true)
        let legacy = TestFixtures.makeWall("legacy.jpg", source: nil, sampleOnly: nil)

        // 可用性
        XCTAssertTrue(WallActionKind.delete.isAvailable(for: normal))
        XCTAssertFalse(WallActionKind.delete.isAvailable(for: sampleOnly))
        XCTAssertTrue(WallActionKind.exclude.isAvailable(for: sampleOnly))
        XCTAssertFalse(WallActionKind.exclude.isAvailable(for: legacy))
        XCTAssertFalse(WallActionKind.delete.isAvailable(for: legacy))
        XCTAssertTrue(WallActionKind.remove.isAvailable(for: legacy))

        // 在线空闲 vs 在线运行中
        XCTAssertTrue(WallActionKind.remove.isEnabled(session, normal))
        session.state = TestFixtures.makeState(running: true)
        XCTAssertFalse(WallActionKind.remove.isEnabled(session, normal), "电脑换壁纸期间在线整理应禁用")

        // 离线时允许移出/不再选/删除入队；保存原图仅在已有本地原图缓存时启用
        session.connection = .offline("已断开")
        XCTAssertTrue(WallActionKind.remove.isEnabled(session, normal), "离线整理不受旧运行态阻塞")
        XCTAssertFalse(WallActionKind.save.isEnabled(session, normal, hasCachedOriginal: false))
        XCTAssertTrue(WallActionKind.save.isEnabled(session, normal, hasCachedOriginal: true))
    }

    func testSlideshowLogicAndProfileSummary() {
        let all = ["a.jpg", "b.jpg", "c.jpg", "d.jpg"]
        let shuffled = SlideshowLogic.buildOrder(all: all, shuffle: true, keeping: "c.jpg")
        XCTAssertEqual(shuffled.first, "c.jpg")
        XCTAssertEqual(Set(shuffled), Set(all))

        XCTAssertEqual(SlideshowLogic.nextName(in: all, after: "d.jpg"), "a.jpg")
        XCTAssertEqual(SlideshowLogic.stepCandidates(in: all, current: "b.jpg", delta: 1), ["c.jpg", "d.jpg", "a.jpg"])
        XCTAssertEqual(SlideshowLogic.stepCandidates(in: all, current: "b.jpg", delta: -1), ["a.jpg", "d.jpg", "c.jpg"])
        // 随机播放列表必须自动过滤掉已不在当前有效列表中的壁纸（如离线标记删除）
        let remaining = ["a.jpg", "c.jpg", "d.jpg"]
        XCTAssertEqual(
            SlideshowLogic.activeList(all: remaining, shuffle: true, order: ["b.jpg", "d.jpg", "a.jpg", "c.jpg"]),
            ["d.jpg", "a.jpg", "c.jpg"]
        )
        // 起点已失效或单张列表时的回退候选顺序
        XCTAssertEqual(SlideshowLogic.fallbackCandidates(in: remaining, startingAt: "b.jpg"), ["a.jpg", "c.jpg", "d.jpg"])
        XCTAssertEqual(SlideshowLogic.fallbackCandidates(in: remaining, startingAt: "c.jpg"), ["c.jpg", "d.jpg", "a.jpg"])
        XCTAssertEqual(SlideshowLogic.fallbackCandidates(in: ["only.jpg"], startingAt: "deleted.jpg"), ["only.jpg"])
        XCTAssertEqual(SlideshowLogic.fallbackCandidates(in: [], startingAt: "a.jpg"), [])
        XCTAssertEqual(SlideshowLogic.nextInterval(after: 10), 20)
        XCTAssertEqual(SlideshowLogic.nextInterval(after: 60), 5)
        XCTAssertEqual(SlideshowLogic.intervalLabel(60), "1分")
        XCTAssertEqual(SlideshowLogic.displayTitle("sunset.4k.jpg"), "sunset.4k")
        XCTAssertEqual(SlideshowLogic.displayTitle(".hidden"), ".hidden")
        XCTAssertTrue(SlideshowLogic.shouldFill(fitMode: 0, isLandscape: true))
        XCTAssertFalse(SlideshowLogic.shouldFill(fitMode: 0, isLandscape: false))
        XCTAssertEqual(SlideshowLogic.toggledFitMode(currentlyFilled: true), 2)

        let presets = [ResolutionPreset(label: "4K", w: 3840, h: 2160)]
        let p4k = ConfigProfile(name: "日常", sampleCount: 300, minWidth: 3840, minHeight: 2160, libraryDirs: 3, mode: "copy", willDelete: false)
        let pCustom = ConfigProfile(name: "自定义", sampleCount: 100, minWidth: 2000, minHeight: 1200, libraryDirs: 1, mode: "copy", willDelete: true)
        XCTAssertEqual(p4k.summary(presets: presets), "3 个图库 · 300 张 · 4K")
        XCTAssertEqual(pCustom.summary(presets: presets), "1 个图库 · 100 张 · 2000×1200")
    }
}
