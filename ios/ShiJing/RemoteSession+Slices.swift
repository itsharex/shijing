import Foundation

// MARK: - 细粒度状态切片（隔离运行期高频 SSE 进度推送）

extension RemoteSession {
    /// 设置页专用低频切片：剔除运行中的高频进度字段（done/total/fraction/label/lastLine/deleted 等），
    /// 避免换壁纸期间每次 SSE 进度推送都重建后台存活的设置 Tab。
    struct SettingsSlice: Equatable {
        var version: String
        var running: Bool
        var dest: String
        var sampleCount: Int
        var libraryDirs: Int
        var rotated: Int?
        var candidates: Int?
        var nextAuto: Double?
        var willDelete: Bool
        var settings: RemoteSettings?
        var dirs: [LibraryDir]?
        var pendingItems: [PendingItem]?
        var activeProfile: String?
        var activeProfileModified: Bool?
        var profiles: [ConfigProfile]?

        var nextAutoDate: Date? { nextAuto.flatMap { $0 > 0 ? Date(timeIntervalSince1970: $0) : nil } }
        var rotationText: String? { RemoteState.rotationText(rotated: rotated, candidates: candidates) }

        init(_ s: RemoteState) {
            version = s.version
            running = s.running
            dest = s.dest
            sampleCount = s.sampleCount
            libraryDirs = s.libraryDirs
            rotated = s.rotated
            candidates = s.candidates
            nextAuto = s.nextAuto
            willDelete = s.willDelete
            settings = s.settings
            dirs = s.dirs
            pendingItems = s.pendingItems
            activeProfile = s.activeProfile
            activeProfileModified = s.activeProfileModified
            profiles = s.profiles
        }
    }

    /// 概览页专用低频切片：剔除运行期高频进度字段（stage/done/total/fraction/label/lastLine/deleted 等），
    /// 换壁纸期间 SSE 推送进度时概览页网格、方案、上一轮对比和状态区均不重建。
    struct DashboardSlice: Equatable {
        var eyebrow: String
        var title: String
        var running: Bool
        var blocked: String?
        var unmounted: Int
        var willDelete: Bool
        var deleteNote: String?
        var last: LastRun?
        var nextAuto: Double?
        var wallpapers: Int
        var dest: String
        var sampleCount: Int
        var libraryDirs: Int
        var rotated: Int?
        var candidates: Int?
        var minPresets: [ResolutionPreset]?
        var activeProfile: String?
        var activeProfileModified: Bool?
        var profiles: [ConfigProfile]?

        var nextAutoDate: Date? { nextAuto.flatMap { $0 > 0 ? Date(timeIntervalSince1970: $0) : nil } }
        var rotationText: String? { RemoteState.rotationText(rotated: rotated, candidates: candidates) }

        init(_ s: RemoteState) {
            eyebrow = s.eyebrow
            title = s.title
            running = s.running
            blocked = s.blocked
            unmounted = s.unmounted
            willDelete = s.willDelete
            deleteNote = s.deleteNote
            last = s.last
            nextAuto = s.nextAuto
            wallpapers = s.wallpapers
            dest = s.dest
            sampleCount = s.settings?.sampleCount ?? s.sampleCount
            libraryDirs = s.libraryDirs
            rotated = s.rotated
            candidates = s.candidates
            minPresets = s.settings?.minPresets
            activeProfile = s.activeProfile
            activeProfileModified = s.activeProfileModified
            profiles = s.profiles
        }
    }

    /// 运行中高频进度切片：仅由顶部横幅卡片内的进度子视图与停止按钮观察。
    struct RunProgress: Equatable {
        var stopping: Bool
        var steps: [String]
        var stage: String?
        var fraction: Double
        var label: String?
        var lastLine: String?
        var runDelete: Bool
        var rejected: Int
        var deleted: Int
        var deleteFailed: Int

        init(_ s: RemoteState) {
            stopping = s.stopping
            steps = s.steps
            stage = s.stage
            fraction = s.fraction
            label = s.label
            lastLine = s.lastLine
            runDelete = s.runDelete
            rejected = s.rejected
            deleted = s.deleted
            deleteFailed = s.deleteFailed
        }
    }

    func syncStateSlices() {
        let nextHasState = state != nil
        if hasState != nextHasState { hasState = nextHasState }
        let nextHasSettings = state?.settings != nil
        if hasSettings != nextHasSettings { hasSettings = nextHasSettings }
        let nextRunning = state?.running == true
        if isRunning != nextRunning { isRunning = nextRunning }
        let nextUndo = state?.undoName
        if serverUndoName != nextUndo { serverUndoName = nextUndo }
        let nextPending = state?.pending ?? 0
        if pendingCount != nextPending { pendingCount = nextPending }
        let nextExcluded = state?.excluded ?? -1
        if excludedCount != nextExcluded { excludedCount = nextExcluded }
        let nextLastAt = state?.last?.at ?? 0
        if lastRunAt != nextLastAt { lastRunAt = nextLastAt }
        let nextSlice = state.map(SettingsSlice.init)
        if settingsSlice != nextSlice { settingsSlice = nextSlice }
        let nextDash = state.map(DashboardSlice.init)
        if dashboardSlice != nextDash { dashboardSlice = nextDash }
        let nextProg = state.flatMap { $0.running ? RunProgress($0) : nil }
        if runProgress != nextProg { runProgress = nextProg }
    }
}
