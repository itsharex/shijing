import XCTest
@testable import 拾景

@MainActor
final class RemoteSessionTests: XCTestCase {
    private var createdMacIDs: [UUID] = []

    override func tearDown() async throws {
        for id in createdMacIDs {
            RemoteSession.clearQueue(id)
            OfflineStore.shared.clear(id.uuidString)
        }
        await OfflineStore.shared.flushWrites()
        createdMacIDs.removeAll()
    }

    private func makeSession() -> RemoteSession {
        let mac = TestFixtures.makeMac()
        createdMacIDs.append(mac.id)
        let store = MacStore()
        return RemoteSession(mac: mac, store: store)
    }

    func testStateSlicesIsolateHighFrequencySSEProgress() {
        let session = makeSession()

        // 1. 初始空闲状态
        let idle = TestFixtures.makeState(running: false, undoName: "a.jpg", pending: 2, excluded: 5)
        session.state = idle
        XCTAssertTrue(session.hasState)
        XCTAssertTrue(session.hasSettings)
        XCTAssertFalse(session.isRunning)
        XCTAssertEqual(session.serverUndoName, "a.jpg")
        XCTAssertEqual(session.pendingCount, 2)
        XCTAssertEqual(session.excludedCount, 5)
        XCTAssertNil(session.runProgress)

        // 2. 开始运行：dashboardSlice 与 settingsSlice 更新为 running=true，runProgress 开始有值
        let tick1 = TestFixtures.makeState(
            running: true,
            stage: "filter",
            done: 10,
            total: 100,
            fraction: 0.1,
            label: "筛选中 10/100",
            lastLine: "跳过目录 A",
            rejected: 1,
            undoName: "a.jpg",
            pending: 2,
            excluded: 5
        )
        session.state = tick1
        let dashAtStart = session.dashboardSlice
        let settingsAtStart = session.settingsSlice
        XCTAssertTrue(session.isRunning)
        XCTAssertEqual(session.runProgress?.stage, "filter")
        XCTAssertEqual(session.runProgress?.fraction, 0.1)
        XCTAssertEqual(session.runProgress?.rejected, 1)

        // 3. 后续高频 SSE 进度推送：仅 runProgress 变化，dashboardSlice 与 settingsSlice 保持严格相等
        let tick2 = TestFixtures.makeState(
            running: true,
            stopping: true,
            stage: "copy",
            done: 75,
            total: 100,
            fraction: 0.75,
            label: "复制中 75/100",
            lastLine: "已复制 wall_075.jpg",
            deleted: 4,
            rejected: 9,
            undoName: "a.jpg",
            pending: 2,
            excluded: 5
        )
        session.state = tick2
        XCTAssertEqual(session.dashboardSlice, dashAtStart, "SSE 高频进度更新不应改变 DashboardSlice")
        XCTAssertEqual(session.settingsSlice, settingsAtStart, "SSE 高频进度更新不应改变 SettingsSlice")
        XCTAssertEqual(session.runProgress?.stage, "copy")
        XCTAssertEqual(session.runProgress?.fraction, 0.75)
        XCTAssertEqual(session.runProgress?.stopping, true)
        XCTAssertEqual(session.runProgress?.deleted, 4)

        // 4. 运行结束：runProgress 清空，lastRunAt 更新
        let finished = TestFixtures.makeState(
            running: false,
            undoName: nil,
            pending: 0,
            excluded: 5,
            last: LastRun(at: 1_765_000_000, status: "ok", error: nil, selected: 300, copied: 300, failed: 0, elapsed: 42.3, brief: "ok", detail: nil)
        )
        session.state = finished
        XCTAssertFalse(session.isRunning)
        XCTAssertNil(session.runProgress)
        XCTAssertNil(session.serverUndoName)
        XCTAssertEqual(session.lastRunAt, 1_765_000_000)
        XCTAssertNotEqual(session.dashboardSlice, dashAtStart)
    }

    func testWallIndexAndHeroResolution() {
        let session = makeSession()
        let w1 = TestFixtures.makeWall("a.jpg")
        let w2 = TestFixtures.makeWall("b.jpg")
        let w3 = TestFixtures.makeWall("c.jpg")
        session.walls = [w1, w2, w3]

        XCTAssertEqual(session.wallIndex(named: "a.jpg"), 0)
        XCTAssertEqual(session.wallIndex(named: "b.jpg"), 1)
        XCTAssertEqual(session.wallIndex(named: "c.jpg"), 2)
        XCTAssertNil(session.wallIndex(named: "missing.jpg"))
        XCTAssertEqual(session.wall(named: "b.jpg"), w2)

        // heroName 未设置时退回第一张；设置后精准命中
        XCTAssertEqual(session.hero, w1)
        session.heroName = "c.jpg"
        XCTAssertEqual(session.hero, w3)

        // 移除中间元素后索引表自动重建
        session.walls.remove(at: 1)
        XCTAssertNil(session.wallIndex(named: "b.jpg"))
        XCTAssertEqual(session.wallIndex(named: "c.jpg"), 1)
        XCTAssertEqual(session.hero, w3)

        // heroName 指向已移除壁纸时退回第一张
        session.heroName = "b.jpg"
        XCTAssertEqual(session.hero, w1)
    }

    func testOfflineQueueEnqueueCancelRestoreAndUndoName() {
        let session = makeSession()
        let w1 = TestFixtures.makeWall("01.jpg")
        let w2 = TestFixtures.makeWall("02.jpg")
        let w3 = TestFixtures.makeWall("03.jpg")
        session.walls = [w1, w2, w3]
        session.wallsRev = "rev-offline"
        session.state = TestFixtures.makeState(undoName: "from-mac.jpg")

        // 在线时 undoName 取自低频切片 serverUndoName
        session.connection = .live
        XCTAssertEqual(session.undoName, "from-mac.jpg")

        // 离线时记下移出与删除：从 walls 移除，undoName 取离线队列中最近一条 .remove
        session.connection = .offline("已断开")
        XCTAssertNil(session.undoName)

        session.enqueue(.remove, w2)
        XCTAssertEqual(session.walls.map(\.name), ["01.jpg", "03.jpg"])
        XCTAssertEqual(session.undoName, "02.jpg")
        XCTAssertEqual(session.queued.count, 1)

        session.enqueue(.delete, w3)
        XCTAssertEqual(session.walls.map(\.name), ["01.jpg"])
        XCTAssertEqual(session.queuedDeletes.count, 1)
        XCTAssertEqual(session.undoName, "02.jpg", "删除原图不应覆盖最近移出的 undoName")

        // 验证持久化写进了 UserDefaults
        let loaded = RemoteSession.loadQueue(session.macID.uuidString)
        XCTAssertEqual(loaded.count, 2)

        // 取消单条移出：恢复到记录的下标位置
        let removeAction = session.queued[0]
        session.cancelQueued(removeAction, announce: false)
        XCTAssertEqual(session.walls.map(\.name), ["01.jpg", "02.jpg"])
        XCTAssertNil(session.undoName)

        // 全部取消：剩余删除项也放回列表且持久化队列清空
        session.cancelAllQueued()
        XCTAssertTrue(session.queued.isEmpty)
        XCTAssertEqual(Set(session.walls.map(\.name)), Set(["01.jpg", "02.jpg", "03.jpg"]))
        XCTAssertTrue(RemoteSession.loadQueue(session.macID.uuidString).isEmpty)

        // 批量入队后一次全部取消：严格恢复原顺序
        session.walls = [w1, w2, w3]
        XCTAssertEqual(session.enqueueBatch(.exclude, [w2, w3]), 2)
        XCTAssertEqual(session.walls.map(\.name), ["01.jpg"])
        session.cancelAllQueued()
        XCTAssertEqual(session.walls.map(\.name), ["01.jpg", "02.jpg", "03.jpg"])
    }

    func testOfflineStoreSnapshotAndRecordRoundTrip() async {
        let macID = UUID()
        createdMacIDs.append(macID)
        let id = macID.uuidString
        let snap = OfflineStore.Snapshot(
            state: TestFixtures.makeState(wallpapers: 2),
            walls: [TestFixtures.makeWall("x.jpg"), TestFixtures.makeWall("y.jpg")],
            hero: "y.jpg",
            wallsRev: "rev-42",
            at: Date(timeIntervalSince1970: 1_765_000_123)
        )

        OfflineStore.shared.save(id, snap)
        OfflineStore.shared.saveRecord(id, .excluded, [ExcludedItem(path: "/a/b.jpg", display: "~/a/b.jpg")])
        await OfflineStore.shared.flushWrites()

        let loaded = await OfflineStore.shared.loadAsync(id)
        XCTAssertEqual(loaded?.wallsRev, "rev-42")
        XCTAssertEqual(loaded?.hero, "y.jpg")
        XCTAssertEqual(loaded?.walls.map(\.name), ["x.jpg", "y.jpg"])

        let rec: OfflineStore.Cached<[ExcludedItem]>? = await OfflineStore.shared.loadRecord(id, .excluded)
        XCTAssertEqual(rec?.value.count, 1)
        XCTAssertEqual(rec?.value.first?.name, "b.jpg")

        OfflineStore.shared.clear(id)
        await OfflineStore.shared.flushWrites()

        let afterClear = await OfflineStore.shared.loadAsync(id)
        XCTAssertNil(afterClear)
        let recAfterClear: OfflineStore.Cached<[ExcludedItem]>? = await OfflineStore.shared.loadRecord(id, .excluded)
        XCTAssertNil(recAfterClear)
    }

    func testDashboardTimeAndElapsedFormatting() {
        let now = Date(timeIntervalSince1970: 1_765_100_000)
        XCTAssertEqual(DashboardView.ago(now.addingTimeInterval(-30), now: now), "刚刚")
        XCTAssertEqual(DashboardView.ago(now.addingTimeInterval(-180), now: now), "3 分钟前")
        XCTAssertEqual(DashboardView.ago(now.addingTimeInterval(-7200), now: now), "2 小时前")
        XCTAssertEqual(DashboardView.ago(now.addingTimeInterval(-172_800), now: now), "2 天前")

        XCTAssertEqual(DashboardView.elapsedText(45), "45 秒")
        XCTAssertEqual(DashboardView.elapsedText(120), "2 分钟")
        XCTAssertEqual(DashboardView.elapsedText(73), "1 分 13 秒")
        XCTAssertEqual(DashboardView.elapsedText(3900), "1 小时 5 分")

        // 整库轮换进度透传到概览与设置切片并格式化
        let session = makeSession()
        session.state = TestFixtures.makeState(rotated: 15034, candidates: 28305)
        XCTAssertEqual(session.dashboardSlice?.rotationText, "15,034 / 28,305 张（53%）")
        XCTAssertEqual(session.settingsSlice?.rotationText, "15,034 / 28,305 张（53%）")
        XCTAssertNil(RemoteState.rotationText(rotated: 0, candidates: 28305))
        XCTAssertNil(RemoteState.rotationText(rotated: nil, candidates: nil))
    }

    func testCoverDepthAndDiskWriteResult() async {
        let session = makeSession()
        XCTAssertEqual(session.coverDepth, 0)
        session.coverDepth += 1
        XCTAssertEqual(session.coverDepth, 1)

        let id = session.macID.uuidString
        XCTAssertTrue(ImageStore.writeDisk(id, "ok.jpg", .thumb, Data([0xFF, 0xD8, 0xFF])))
        XCTAssertTrue(ImageStore.onDisk(id, "ok.jpg", .thumb))
        // 空路径或非法路径返回 false，不能被当成缓存写入成功
        XCTAssertFalse(ImageStore.writeDisk(id, "", .thumb, Data([0x01])))
        ImageStore.shared.clear(macID: id)
        await ImageStore.shared.waitForClear()
    }

    func testMacRelocatorNetworkFailureFiltering() {
        XCTAssertFalse(MacRelocator.isNetworkFailure(CancellationError()))
        XCTAssertFalse(MacRelocator.isNetworkFailure(URLError(.cancelled)))
        XCTAssertFalse(MacRelocator.isNetworkFailure(URLError(.notConnectedToInternet)))
        XCTAssertFalse(MacRelocator.isNetworkFailure(APIError.server(status: 500, message: "err")))
        XCTAssertTrue(MacRelocator.isNetworkFailure(URLError(.cannotConnectToHost)))
        XCTAssertTrue(MacRelocator.isNetworkFailure(URLError(.timedOut)))
    }

    func testHiddenWallsSyncAndSnapshotRestoreFilterQueuedDeletes() {
        var memStore: [String: Data] = [:]
        HiddenWalls.storage = HiddenWalls.Storage(
            read: { memStore[$0] },
            write: { memStore[$1] = $0 },
            delete: { memStore.removeValue(forKey: $0) }
        )
        defer { HiddenWalls.storage = .keychain }

        let session = makeSession()
        let key = session.macID.uuidString
        let w1 = TestFixtures.makeWall("keep.jpg")
        let w2 = TestFixtures.makeWall("marked-delete.jpg")
        let w3 = TestFixtures.makeWall("marked-remove.jpg")

        // 1. HiddenWalls 基础读写与幂等变更检测
        XCTAssertTrue(HiddenWalls.load(macKey: key).isEmpty)
        XCTAssertTrue(HiddenWalls.save(["a.jpg", "b.jpg"], macKey: key))
        XCTAssertFalse(HiddenWalls.save(["b.jpg", "a.jpg"], macKey: key), "集合内容未变时不应重复写入")
        XCTAssertEqual(HiddenWalls.load(macKey: key), ["a.jpg", "b.jpg"])
        XCTAssertTrue(HiddenWalls.save([], macKey: key))
        XCTAssertTrue(HiddenWalls.load(macKey: key).isEmpty)

        // 2. 离线标记删除/移出同步到共享钥匙串，取消后移除
        session.connection = .offline("离线")
        session.walls = [w1, w2, w3]
        session.enqueue(.delete, w2)
        XCTAssertEqual(HiddenWalls.load(macKey: key), ["marked-delete.jpg"])
        session.enqueue(.remove, w3)
        XCTAssertEqual(HiddenWalls.load(macKey: key), ["marked-delete.jpg", "marked-remove.jpg"])

        // 3. 冷启动恢复磁盘快照时，即使快照仍含旧条目，也必须滤除离线队列中已标记的壁纸
        let fresh = RemoteSession(mac: session.mac, store: MacStore())
        let staleSnap = OfflineStore.Snapshot(
            state: TestFixtures.makeState(wallpapers: 3),
            walls: [w1, w2, w3],
            hero: w2.name,
            wallsRev: "rev-1",
            at: Date()
        )
        fresh.restore(staleSnap)
        XCTAssertEqual(fresh.walls.map(\.name), ["keep.jpg"])
        XCTAssertEqual(fresh.hero?.name, "keep.jpg", "原横幅已被标记删除时应自动回退到剩余有效壁纸")

        // 4. 取消全部离线操作后清空共享隐藏名单
        session.cancelAllQueued()
        XCTAssertTrue(HiddenWalls.load(macKey: key).isEmpty)

        // 5. 移除 Mac（clearQueue）一并清掉共享隐藏名单
        session.enqueue(.delete, w2)
        XCTAssertEqual(HiddenWalls.load(macKey: key), ["marked-delete.jpg"])
        RemoteSession.clearQueue(session.macID)
        XCTAssertTrue(HiddenWalls.load(macKey: key).isEmpty)
    }
}
