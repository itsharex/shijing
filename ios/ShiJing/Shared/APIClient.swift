import Foundation
import OSLog

enum APIError: LocalizedError {
    /// 令牌无效：没配对，或者在电脑上取消了配对
    case unauthorized(String)
    case server(status: Int, message: String)
    case badResponse

    var errorDescription: String? {
        switch self {
        case .unauthorized(let m): m
        case .server(_, let m): m
        case .badResponse: "电脑返回的内容无法解析，两边的拾景版本可能不一致"
        }
    }
}

/// 桌面端局域网接口（desktop/remote.go）的客户端。
struct APIClient: Sendable {
    let base: URL
    let token: String?

    init(address: MacAddress, token: String?) throws {
        guard let url = address.baseURL else { throw APIError.badResponse }
        base = url
        self.token = token
    }

    private static func makeSession(maxConnections: Int) -> URLSession {
        let cfg = URLSessionConfiguration.default
        cfg.timeoutIntervalForRequest = 30 // 事件流每 15 秒有一次保活，不会被这个超时打断
        cfg.waitsForConnectivity = false
        cfg.httpMaximumConnectionsPerHost = maxConnections
        // 图片自己有磁盘缓存（ImageStore 的 images/），系统的 HTTP 缓存再存一份纯属重复：
        // 默认容量几十 MB 级，几百张 2732 宽的图根本装不下，命中率低还把磁盘占着。
        // 小组件一直是这样关的，App 也一起关掉；旧的缓存由 ShiJingApp 启动时清一次。
        cfg.urlCache = nil
        cfg.requestCachePolicy = .reloadIgnoringLocalCacheData
        return URLSession(configuration: cfg)
    }

    /// 拆分为三条独立连接池，避免 HTTP/1.1 单主机 4 连接被 SSE + 3 路后台原图预取占满而饿死前台控制与看图。
    private static let controlSession = makeSession(maxConnections: 6)
    private static let imageSession = makeSession(maxConnections: 6)
    private static let prefetchSession = makeSession(maxConnections: 3)

    /// 每次解码新建一个：JSONDecoder 不是为并发使用设计的，而请求、事件流、
    /// 小组件会同时在解不同的响应（事件流在轮询循环里、图片在并发任务里）。
    /// 建一个只要几微秒，比共享一个实例安全。
    private static func makeDecoder() -> JSONDecoder {
        let d = JSONDecoder()
        d.keyDecodingStrategy = .convertFromSnakeCase
        return d
    }

    private func request(_ method: String, _ path: String, body: [String: Any]? = nil, timeout: TimeInterval = 15) -> URLRequest {
        var req = URLRequest(url: base.appending(path: path))
        req.httpMethod = method
        req.timeoutInterval = timeout
        if let token { req.setValue("Bearer \(token)", forHTTPHeaderField: "Authorization") }
        if let body {
            req.httpBody = try? JSONSerialization.data(withJSONObject: body)
            req.setValue("application/json", forHTTPHeaderField: "Content-Type")
        }
        return req
    }

    private static let logger = Logger(subsystem: "com.love1017best.shijing", category: "APIClient")

    private func send<T: Decodable>(_ req: URLRequest, as: T.Type) async throws -> T {
        let (data, resp) = try await Self.controlSession.data(for: req)
        try Self.check(resp, data: data)
        do {
            return try Self.makeDecoder().decode(T.self, from: data)
        } catch {
            Self.logger.error("解码失败 \(req.httpMethod ?? "GET", privacy: .public) \(req.url?.path ?? "", privacy: .public) -> \(String(describing: T.self), privacy: .public): \(String(describing: error), privacy: .public)")
            throw APIError.badResponse
        }
    }

    private static func check(_ resp: URLResponse, data: Data?) throws {
        guard let http = resp as? HTTPURLResponse else { throw APIError.badResponse }
        guard (200..<300).contains(http.statusCode) else {
            var msg = "电脑返回错误 \(http.statusCode)"
            if let data, let obj = try? JSONSerialization.jsonObject(with: data) as? [String: Any],
               let e = obj["error"] as? String {
                msg = e
            }
            if http.statusCode == 401 { throw APIError.unauthorized(msg) }
            throw APIError.server(status: http.statusCode, message: msg)
        }
    }

    // MARK: 接口

    func info(timeout: TimeInterval = 6) async throws -> ServerInfo {
        try await send(request("GET", "api/info", timeout: timeout), as: ServerInfo.self)
    }

    /// 请求配对：电脑上会弹出 6 位配对码。id 是这台设备的固定标识（两台都叫「iPhone」时靠它分开）。
    func pairStart(device: String, id: String? = nil) async throws {
        struct R: Decodable { var expiresIn: Int }
        var body: [String: Any] = ["device": device]
        if let id, !id.isEmpty { body["id"] = id }
        _ = try await send(request("POST", "api/pair/start", body: body), as: R.self)
    }

    /// 输入配对码，成功时返回令牌、电脑名和本机标识。扫码配对时带上自己的设备名和标识（电脑那边的请求是它自己
    /// 发起的，不知道是哪台手机扫的）。
    func pairFinish(code: String, device: String? = nil, id: String? = nil) async throws -> (token: String, name: String, serverId: String?) {
        struct R: Decodable { var token: String; var name: String; var serverId: String? }
        var body: [String: Any] = ["code": code]
        if let device, !device.isEmpty { body["device"] = device }
        if let id, !id.isEmpty { body["id"] = id }
        let r = try await send(request("POST", "api/pair/finish", body: body), as: R.self)
        return (r.token, r.name, r.serverId)
    }

    func state(timeout: TimeInterval = 15) async throws -> RemoteState {
        try await send(request("GET", "api/state", timeout: timeout), as: RemoteState.self)
    }

    /// 换一批。deleteOriginals 为 false 时这次只模拟筛选。
    func run(deleteOriginals: Bool) async throws -> RemoteState {
        try await send(request("POST", "api/run", body: ["delete": deleteOriginals], timeout: 20), as: RemoteState.self)
    }

    func stop() async throws -> RemoteState {
        try await send(request("POST", "api/stop", body: [:]), as: RemoteState.self)
    }

    // MARK: 壁纸（第 2 期）

    func wallpapers(timeout: TimeInterval = 15) async throws -> WallpaperList {
        try await send(request("GET", "api/wallpapers", timeout: timeout), as: WallpaperList.self)
    }

    /// 一张壁纸的 JPEG：缩略图或大图。小组件会传一个更短的超时（见 TimelineMaker 的时间预算）。
    /// `prefetch` 为 true 时使用独立的后台预取连接池，不挤占前台看图和控制请求。
    func imageData(_ name: String, kind: ImageKind, timeout: TimeInterval? = nil, prefetch: Bool = false) async throws -> Data {
        let req = request("GET", "api/wallpapers/\(name)/\(kind.rawValue)", timeout: timeout ?? (kind.isLarge ? 30 : 15))
        let session = prefetch ? Self.prefetchSession : Self.imageSession
        let (data, resp) = try await session.data(for: req)
        try Self.check(resp, data: data)
        return data
    }

    /// 移出壁纸文件夹（原图不动）；exclude 时还让以后的采样跳过这张原图。
    func removeWallpaper(_ name: String, exclude: Bool) async throws -> RemoteState {
        try await send(request("POST", "api/wallpapers/\(name)/remove", body: ["exclude": exclude]), as: RemoteState.self)
    }

    /// 删除图库里的原图（不可撤销，记进删除记录），同时移出壁纸文件夹。
    func deleteOriginal(_ name: String) async throws -> RemoteState {
        try await send(request("POST", "api/wallpapers/\(name)/delete", body: [:]), as: RemoteState.self)
    }

    // MARK: 设置、日志、记录（第 3 期）

    /// 改常用设置：只传要改的字段（键名同 RemoteSettings 的蛇形命名）。
    func updateSettings(_ changes: [String: Any]) async throws -> RemoteState {
        try await send(request("POST", "api/settings", body: changes), as: RemoteState.self)
    }

    /// 切换配置方案（场景预设）；run 为 true 时切换后立即换一批，deleteOriginals 控制是否删除不合格原图。
    func switchProfile(_ name: String, run: Bool = false, deleteOriginals: Bool = false) async throws -> RemoteState {
        let body: [String: Any] = ["name": name, "run": run, "delete": deleteOriginals]
        return try await send(request("POST", "api/profiles/switch", body: body, timeout: run ? 20 : 15), as: RemoteState.self)
    }

    /// 电脑上的运行日志（最近 400 行）。
    func log() async throws -> [String] {
        struct R: Decodable { var lines: [String] }
        return try await send(request("GET", "api/log"), as: R.self).lines
    }

    /// 撤销最近一次移出（和电脑上 ⌘Z 是同一个撤销栈）。
    func undo() async throws -> RemoteState {
        try await send(request("POST", "api/undo", body: [:]), as: RemoteState.self)
    }

    private struct ExcludedR: Decodable { var items: [ExcludedItem] }

    func excluded() async throws -> [ExcludedItem] {
        try await send(request("GET", "api/excluded"), as: ExcludedR.self).items
    }

    /// 从「不再选」名单里拿掉：paths 为 nil 时全部恢复。返回剩下的名单。
    func restoreExcluded(_ paths: [String]?) async throws -> [ExcludedItem] {
        let body: [String: Any] = paths.map { ["paths": $0] } ?? ["all": true]
        return try await send(request("POST", "api/excluded/restore", body: body), as: ExcludedR.self).items
    }

    /// 加进「不再选」名单：手机离线时点的「不再选它」连上以后补上，不需要那张壁纸还在这一批里。
    func addExcluded(_ paths: [String]) async throws -> [ExcludedItem] {
        try await send(request("POST", "api/excluded/add", body: ["paths": paths]), as: ExcludedR.self).items
    }

    /// 取消电脑上排队的删除原图：path 为 nil 时全部取消。返回取消后的状态。
    func cancelPending(_ path: String?) async throws -> RemoteState {
        let body: [String: Any] = path.map { ["path": $0] } ?? ["all": true]
        return try await send(request("POST", "api/pending/cancel", body: body), as: RemoteState.self)
    }

    /// 让电脑重新检查每个图库目录能不能访问（结果随状态推过来）。
    func checkMounts() async throws -> RemoteState {
        try await send(request("POST", "api/mounts/check", body: [:]), as: RemoteState.self)
    }

    func deletions() async throws -> DeletionList {
        try await send(request("GET", "api/deletions"), as: DeletionList.self)
    }

    /// 条件获取删除记录：传入上次的 ETag，服务端日志未变时返回 304（结果为 nil）。
    func deletions(ifNoneMatch etag: String?) async throws -> (list: DeletionList, etag: String?)? {
        var req = request("GET", "api/deletions")
        if let etag, !etag.isEmpty {
            req.setValue(etag, forHTTPHeaderField: "If-None-Match")
        }
        let (data, resp) = try await Self.controlSession.data(for: req)
        if let http = resp as? HTTPURLResponse, http.statusCode == 304 {
            return nil
        }
        try Self.check(resp, data: data)
        do {
            let list = try Self.makeDecoder().decode(DeletionList.self, from: data)
            let newETag = (resp as? HTTPURLResponse)?.value(forHTTPHeaderField: "ETag")
            return (list, newETag)
        } catch {
            Self.logger.error("解码失败 GET api/deletions: \(String(describing: error), privacy: .public)")
            throw APIError.badResponse
        }
    }

    /// 下载壁纸的原文件到临时目录（文件名不变），分享 / 存相册用。
    /// 超时按「多久没收到数据」算（URLSession 的 request timeout 就是这个意思），
    /// 所以 30 秒够传几十 MB；连不上电脑时也只要等这么久，不用原来的 120 秒（点一下干等两分钟）。
    func downloadOriginal(_ name: String, prefetch: Bool = false) async throws -> URL {
        let req = request("GET", "api/wallpapers/\(name)/original", timeout: 30)
        let session = prefetch ? Self.prefetchSession : Self.imageSession
        let (tmp, resp) = try await session.download(for: req)
        // 只有文件很小（多半是错误响应的文字）时才读进内存——原图有几十 MB，不能整份读
        let attrs = try? FileManager.default.attributesOfItem(atPath: tmp.path)
        let size = (attrs?[.size] as? NSNumber)?.intValue ?? Int.max
        let body = size < 4096 ? (try? Data(contentsOf: tmp)) : nil
        do {
            try Self.check(resp, data: body)
        } catch {
            try? FileManager.default.removeItem(at: tmp) // 失败了别把临时文件留在磁盘上
            throw error
        }
        let dir = FileManager.default.temporaryDirectory
            .appending(path: "originals", directoryHint: .isDirectory)
            .appending(path: UUID().uuidString, directoryHint: .isDirectory)
        try FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
        let dst = dir.appending(path: name)
        try FileManager.default.moveItem(at: tmp, to: dst)
        return dst
    }

    /// 状态事件流（SSE）：连上先收到一次当前状态，之后状态变了就收到一次。
    func events() -> AsyncThrowingStream<RemoteState, Error> {
        let req = request("GET", "api/events", timeout: 30)
        return AsyncThrowingStream { continuation in
            let task = Task {
                do {
                    let (bytes, resp) = try await Self.controlSession.bytes(for: req)
                    if let http = resp as? HTTPURLResponse, !(200..<300).contains(http.statusCode) {
                        var errData = Data()
                        errData.reserveCapacity(512)
                        for try await b in bytes {
                            errData.append(b)
                            if errData.count >= 4096 { break }
                        }
                        Self.logger.error("SSE 连接失败 status=\(http.statusCode) body=\(String(decoding: errData, as: UTF8.self), privacy: .public)")
                        try Self.check(resp, data: errData)
                    } else {
                        try Self.check(resp, data: nil)
                    }
                    let decoder = Self.makeDecoder()
                    for try await line in bytes.lines {
                        guard line.hasPrefix("data: ") else { continue } // 「: ping」保活行
                        let json = Data(line.dropFirst(6).utf8)
                        do {
                            let s = try decoder.decode(RemoteState.self, from: json)
                            continuation.yield(s)
                        } catch {
                            Self.logger.error("SSE 状态帧解码失败: \(String(describing: error), privacy: .public)")
                            throw APIError.badResponse
                        }
                    }
                    continuation.finish()
                } catch {
                    continuation.finish(throwing: error)
                }
            }
            continuation.onTermination = { _ in task.cancel() }
        }
    }
}
