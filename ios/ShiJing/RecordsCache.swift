import Foundation

/// 管理记录页三份数据（运行日志、删除记录、不再选）的离线同步与删除记录 ETag 条件缓存，
/// 从 `RemoteSession` 中解耦，避免网络会话文件承担条件缓存和落盘细节。
@MainActor
final class RecordsCache {
    private var deletionsETag: String?
    private var cachedDeletions: DeletionList?

    /// 连上电脑时把记录页的三份数据各存一份到手机，断线时记录页显示的就是这一份。
    func refresh(macID: String, client: APIClient) async {
        let etag = deletionsETag
        async let log: [String]? = try? client.log()
        async let deletions: (list: DeletionList, etag: String?)?? = try? client.deletions(ifNoneMatch: etag)
        async let excluded: [ExcludedItem]? = try? client.excluded()
        if let v = await log { OfflineStore.shared.saveRecord(macID, .log, v) }
        if let res = await deletions, let (v, newETag) = res {
            deletionsETag = newETag
            cachedDeletions = v
            OfflineStore.shared.saveRecord(macID, .deletions, v)
        }
        if let v = await excluded { OfflineStore.shared.saveRecord(macID, .excluded, v) }
    }

    /// 拉取删除记录：命中服务端 ETag（304）时直接复用本地缓存，避免重复传整份日志。
    func fetchDeletions(macID: String, client: APIClient) async throws -> DeletionList {
        if let res = try await client.deletions(ifNoneMatch: deletionsETag) {
            deletionsETag = res.etag
            cachedDeletions = res.list
            OfflineStore.shared.saveRecord(macID, .deletions, res.list)
            return res.list
        }
        if let cached = cachedDeletions {
            return cached
        }
        if let disk: OfflineStore.Cached<DeletionList> = await OfflineStore.shared.loadRecord(macID, .deletions) {
            cachedDeletions = disk.value
            return disk.value
        }
        // ETag 命中但本地副本已不在，清掉 ETag 全量重拉一次
        deletionsETag = nil
        let res = try await client.deletions(ifNoneMatch: nil)
        guard let res else { return try await client.deletions() }
        deletionsETag = res.etag
        cachedDeletions = res.list
        OfflineStore.shared.saveRecord(macID, .deletions, res.list)
        return res.list
    }
}
