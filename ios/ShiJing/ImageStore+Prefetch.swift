import Foundation

// MARK: - 后台缓存队列

extension ImageStore {
    /// 把这一批壁纸存到手机上：缩略图（网格立刻有得看）→ 横幅 → 整批 2732 宽的大图 →（开关开着）原图。
    /// 一个队列、一个上限，超了就不再往后存。换批、重新连上时调用；已经存下的会跳过。
    func prefetch(_ session: RemoteSession, force: Bool = false) {
        #if DEBUG
        if demo { return }
        #endif
        guard let client = try? session.client(), !session.walls.isEmpty else { return }
        let macID = session.macID.uuidString
        let wantOriginals = Self.originalsEnabled
        let batchKey = "\(macID)|\(session.wallsRev ?? "")|\(wantOriginals)|\(Self.cacheLimitBytes)"
        // 同一批次且设置未变且已完整存完时直接跳过，避免每次切回前台触发全盘目录扫描
        if !force, !prefetching, !prefetchPaused, completedPrefetchKey == batchKey {
            return
        }
        task?.cancel()
        gen += 1
        let g = gen
        completedPrefetchKey = nil
        prefetchPaused = false
        prefetchHitLimit = false
        let names = session.walls.map(\.name)
        let heroName = session.heroName
        // 进度按壁纸算：这一批多少张就是多少（缩略图、横幅很小，不算；大图和原图各自按该数量计数）
        prefetchTotal = names.count
        prefetchDone = 0
        prefetchOriginalDone = 0
        prefetching = true
        task = Task {
            // 先等还在跑的删缓存（含升级后清理根目录旧文件）做完，再量磁盘：
            // 不然「已用」会把马上要删的文件也算进去
            await waitForClear()
            if Task.isCancelled {
                if g == gen { prefetching = false }
                return
            }
            let prep = await Task.detached(priority: .utility) {
                (Self.totalDiskUsage(), Self.existingFileNames(for: macID))
            }.value
            if Task.isCancelled {
                if g == gen { prefetching = false }
                return
            }
            var used = prep.0
            let existing = prep.1
            var candidates: [(String, ImageKind)] = names.map { ($0, .thumb) }
            let effectiveHero = heroName.flatMap { $0.isEmpty ? nil : $0 }
            if let hero = effectiveHero ?? names.first { candidates.append((hero, .hero)) }
            // 概览横幅会轮播整批：其余每张也存一份横幅图（1600 宽，每张约 200–300 KB）。
            // 旧版桌面端没给 hero 时手机横幅用大图，不存这一档
            if let hero = effectiveHero {
                candidates.append(contentsOf: names.filter { $0 != hero }.map { ($0, .hero) })
            }
            candidates.append(contentsOf: names.map { ($0, .image) })
            if wantOriginals { candidates.append(contentsOf: names.map { ($0, .original) }) }

            // 先过滤已经在磁盘上的项，既省去无意义的并发任务，也避免已全部存完时误触发「已到上限」
            var queue: [(String, ImageKind)] = []
            var doneImage = 0
            var doneOriginal = 0
            let origPrefix = ImageKind.original.cachePrefix + "-"
            for (n, kind) in candidates {
                let s = Self.safeName(n)
                let fileName = "\(kind.cachePrefix)-\(s)"
                if existing.contains(fileName) || (kind == .image && existing.contains(origPrefix + s)) {
                    if kind == .image { doneImage += 1 }
                    if kind == .original { doneOriginal += 1 }
                    continue
                }
                queue.append((n, kind))
            }
            if g == gen {
                prefetchDone = doneImage
                prefetchOriginalDone = doneOriginal
            }
            guard !queue.isEmpty else {
                if g == gen {
                    completedPrefetchKey = batchKey
                    prefetching = false
                }
                return
            }
            if used >= Self.cacheLimitBytes {
                if g == gen {
                    prefetchHitLimit = true
                    prefetching = false
                }
                return
            }

            var next = 0
            var hitLimit = false
            var hadFailure = false
            await withTaskGroup(of: FetchResult.self) { group in
                // 同时最多 3 张，别把手机的网络和解码占满
                let workers = 3
                func addNext() -> Bool {
                    guard next < queue.count, !hitLimit else { return false }
                    let (n, kind) = queue[next]
                    next += 1
                    group.addTask { await Self.fetchOne(client, macID: macID, n, kind) }
                    return true
                }
                for _ in 0..<workers where addNext() {}
                while let res = await group.next() {
                    if let error = res.abortError {
                        // 连不上电脑或令牌已失效：这一轮先停（已经存下的留着），同步离线 / 未配对状态
                        group.cancelAll()
                        if g == gen {
                            prefetching = false
                            session.handleRequestError(error, showMessage: false)
                        }
                        return
                    }
                    if Task.isCancelled {
                        group.cancelAll()
                        if g == gen { prefetching = false }
                        return
                    }
                    if !res.succeeded {
                        // 单张下载/写盘失败：不计入已完成，也不把整批标成已完成，方便下次重连自动补齐
                        hadFailure = true
                    } else {
                        // 进度按壁纸算：大图、原图各数各的，缩略图和横幅不算
                        if g == gen {
                            if res.kind == .image { prefetchDone += 1 }
                            if res.kind == .original { prefetchOriginalDone += 1 }
                        }
                        used += res.bytes
                        if used >= Self.cacheLimitBytes, next < queue.count {
                            // 到了上限：手上这几张存完就停，后面的不存了
                            hitLimit = true
                            if g == gen { prefetchHitLimit = true }
                        }
                    }
                    _ = addNext()
                }
            }
            if g == gen, !Task.isCancelled {
                if !hitLimit && !hadFailure { completedPrefetchKey = batchKey }
                prefetching = false
            }
        }
    }

    /// 中止当前预取任务并递增代数，防止旧任务在收尾瞬间把 `completedPrefetchKey` 写脏。
    func stopPrefetchTask() {
        task?.cancel()
        task = nil
        gen &+= 1
        prefetching = false
    }

    /// 暂停后台缓存（设置页）。再点「补齐」会重新排队，已经存下的会跳过。
    func pausePrefetch() {
        stopPrefetchTask()
        completedPrefetchKey = nil
        prefetchPaused = true
    }

    /// 等还在跑的「清除」做完：删文件是后台任务，量磁盘之前不等它，
    /// 数出来的还是删之前的大小（设置页点完「清除」看着像没清掉）。
    func waitForClear() async {
        while let clear = clearTask {
            let g = clearGen
            await clear.value
            if clearGen == g {
                clearTask = nil
                break
            }
        }
    }

    /// 进入离线模式或切换 Mac：停掉这一轮缓存。和「暂停」不同，退出离线模式、重新连上后会自动接着补。
    func cancelPrefetch() {
        stopPrefetchTask()
        prefetchHitLimit = false
    }

    /// 换了一批：先停掉下载中的任务（别让属于上一批的图写进来），由调用方接着 `keepOnly`。
    func stopForNewBatch() {
        stopPrefetchTask()
        completedPrefetchKey = nil
    }

    /// 下载一张存到磁盘；已经有了就不动。返回写下的字节数，以及需要中止本轮缓存的错误
    /// （连不上电脑或 401 未配对：调用方据此停掉这一轮，别把后面几百张各等一次超时或静默吃 401）。
    private nonisolated static func shouldAbortPrefetch(_ error: Error) -> Bool {
        if case APIError.unauthorized = error { return true }
        return RemoteSession.isNetworkFailure(error)
    }

    private struct FetchResult: Sendable {
        let kind: ImageKind
        let bytes: Int64
        let succeeded: Bool
        let abortError: Error?
    }

    private nonisolated static func fetchOne(_ client: APIClient, macID: String, _ name: String,
                                             _ kind: ImageKind) async -> FetchResult {
        // 只 stat 不读整张图：补齐几百张时每张都按几十万字节读一遍纯属白读
        if onDisk(macID, name, kind) { return FetchResult(kind: kind, bytes: 0, succeeded: true, abortError: nil) }
        if kind == .image, cachedOriginal(macID: macID, name: name) != nil {
            return FetchResult(kind: kind, bytes: 0, succeeded: true, abortError: nil) // 有原图能本地缩，不用再下
        }
        if kind == .original {
            let tmp: URL
            do {
                tmp = try await client.downloadOriginal(name, prefetch: true)
            } catch {
                return FetchResult(kind: kind, bytes: 0, succeeded: false, abortError: shouldAbortPrefetch(error) ? error : nil)
            }
            defer { try? FileManager.default.removeItem(at: tmp.deletingLastPathComponent()) }
            if Task.isCancelled { return FetchResult(kind: kind, bytes: 0, succeeded: false, abortError: nil) }
            guard let f = diskFile(macID, name, .original) else {
                return FetchResult(kind: kind, bytes: 0, succeeded: false, abortError: nil)
            }
            let fm = FileManager.default
            try? fm.createDirectory(at: f.deletingLastPathComponent(), withIntermediateDirectories: true)
            if fm.fileExists(atPath: f.path) { try? fm.removeItem(at: f) }
            guard (try? fm.moveItem(at: tmp, to: f)) != nil else {
                return FetchResult(kind: kind, bytes: 0, succeeded: false, abortError: nil)
            }
            let bytes = Int64((try? f.resourceValues(forKeys: [.fileSizeKey]).fileSize) ?? 0)
            return FetchResult(kind: kind, bytes: bytes, succeeded: true, abortError: nil)
        }
        let data: Data
        do {
            data = try await client.imageData(name, kind: kind, prefetch: true)
        } catch {
            return FetchResult(kind: kind, bytes: 0, succeeded: false, abortError: shouldAbortPrefetch(error) ? error : nil)
        }
        if Task.isCancelled { return FetchResult(kind: kind, bytes: 0, succeeded: false, abortError: nil) }
        guard writeDisk(macID, name, kind, data) else {
            return FetchResult(kind: kind, bytes: 0, succeeded: false, abortError: nil)
        }
        return FetchResult(kind: kind, bytes: Int64(data.count), succeeded: true, abortError: nil)
    }
}
