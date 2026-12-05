import XCTest
@testable import 拾景

@MainActor
final class ImageStoreTests: XCTestCase {
    private var testMacIDs: [String] = []

    override func tearDown() async throws {
        for id in testMacIDs {
            ImageStore.shared.clear(macID: id)
        }
        await ImageStore.shared.waitForClear()
        testMacIDs.removeAll()
    }

    private func freshMacID() -> String {
        let id = "test-mac-" + UUID().uuidString
        testMacIDs.append(id)
        return id
    }

    func testDiskCacheWriteReadKeepOnlyAndUsage() {
        let macID = freshMacID()
        let imgA = TestFixtures.makeSolidPNG(width: 24, height: 16, color: .systemBlue)
        let imgB = TestFixtures.makeSolidPNG(width: 24, height: 16, color: .systemGreen)

        ImageStore.writeDisk(macID, "a.jpg", .thumb, imgA)
        ImageStore.writeDisk(macID, "a.jpg", .image, imgA)
        ImageStore.writeDisk(macID, "a.jpg", .original, imgA)
        ImageStore.writeDisk(macID, "b.jpg", .thumb, imgB)
        ImageStore.writeDisk(macID, "b.jpg", .hero, imgB)

        XCTAssertTrue(ImageStore.onDisk(macID, "a.jpg", .thumb))
        XCTAssertEqual(ImageStore.readDisk(macID, "a.jpg", .image), imgA)
        XCTAssertNotNil(ImageStore.cachedOriginal(macID: macID, name: "a.jpg"))
        XCTAssertNil(ImageStore.cachedOriginal(macID: macID, name: "b.jpg"))

        let usage = ImageStore.usage(macID: macID, names: ["a.jpg", "b.jpg"], cachedOtherBytes: 0)
        XCTAssertEqual(usage.data(.thumb).count, 2)
        XCTAssertEqual(usage.data(.thumb).inBatch, 2)
        XCTAssertEqual(usage.data(.hero).inBatch, 1)
        XCTAssertEqual(usage.data(.original).inBatch, 1)
        XCTAssertEqual(usage.viewable, 1, "仅 a.jpg 有大图或原图")
        XCTAssertEqual(usage.used, Int64(imgA.count * 3 + imgB.count * 2))

        // 换一批只保留 a.jpg：b.jpg 的缓存全部清理，a.jpg 保留
        ImageStore.keepOnly(macID: macID, names: ["a.jpg"])
        XCTAssertTrue(ImageStore.onDisk(macID, "a.jpg", .thumb))
        XCTAssertTrue(ImageStore.onDisk(macID, "a.jpg", .original))
        XCTAssertFalse(ImageStore.onDisk(macID, "b.jpg", .thumb))
        XCTAssertFalse(ImageStore.onDisk(macID, "b.jpg", .hero))
    }

    func testStopPrefetchTaskAndClearResetState() async {
        let macID = freshMacID()
        let data = TestFixtures.makeSolidPNG()
        ImageStore.writeDisk(macID, "only.jpg", .thumb, data)
        XCTAssertTrue(ImageStore.onDisk(macID, "only.jpg", .thumb))

        ImageStore.shared.pausePrefetch()
        XCTAssertFalse(ImageStore.shared.prefetching)
        XCTAssertTrue(ImageStore.shared.prefetchPaused)

        ImageStore.shared.clear(macID: macID)
        await ImageStore.shared.waitForClear()
        XCTAssertFalse(ImageStore.shared.prefetchPaused)
        XCTAssertFalse(ImageStore.onDisk(macID, "only.jpg", .thumb))
    }

    func testBlurredBackdropProducesValidImage() {
        let data = TestFixtures.makeSolidPNG(width: 80, height: 50, color: .systemPurple)
        guard let src = UIImage(data: data) else {
            return XCTFail("无法构造测试 UIImage")
        }
        let blurred = ImageStore.blurredBackdrop(from: src)
        XCTAssertNotNil(blurred)
        XCTAssertGreaterThan(blurred?.size.width ?? 0, 0)
        XCTAssertGreaterThan(blurred?.size.height ?? 0, 0)
    }
}
