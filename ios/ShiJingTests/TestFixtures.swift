import Foundation
import UIKit
@testable import 拾景

enum TestFixtures {
    static func makeMac(
        id: UUID = UUID(),
        name: String = "测试 Mac",
        serverID: String? = "srv-test-1",
        serviceName: String? = "shijing-test",
        host: String = "127.0.0.1",
        port: Int = 18080
    ) -> SavedMac {
        SavedMac(id: id, name: name, serverID: serverID, serviceName: serviceName, host: host, port: port)
    }

    static func makeWall(
        _ name: String,
        source: String? = "/Volumes/Media0/风景/山脉/\(UUID().uuidString.prefix(4)).jpg",
        sampleOnly: Bool? = nil
    ) -> Wallpaper {
        Wallpaper(name: name, source: source, sampleOnly: sampleOnly)
    }

    static func makeState(
        running: Bool = false,
        stopping: Bool = false,
        stage: String? = nil,
        done: Int = 0,
        total: Int = 0,
        fraction: Double = -1,
        label: String? = nil,
        lastLine: String? = nil,
        deleted: Int = 0,
        rejected: Int = 0,
        undoName: String? = nil,
        pending: Int? = 0,
        excluded: Int? = 0,
        wallpapers: Int = 3,
        rotated: Int? = nil,
        candidates: Int? = nil,
        last: LastRun? = nil,
        profiles: [ConfigProfile]? = nil
    ) -> RemoteState {
        RemoteState(
            version: "0.4.53",
            eyebrow: running ? "正在更换壁纸" : "当前壁纸",
            title: running ? "正在更换壁纸…" : "已更换 \(wallpapers) 张壁纸",
            running: running,
            stopping: stopping,
            steps: ["filter", "scan", "copy", "refresh"],
            stage: stage,
            done: done,
            total: total,
            fraction: fraction,
            label: label,
            lastLine: lastLine,
            runDelete: false,
            rejected: rejected,
            deleted: deleted,
            deleteFailed: 0,
            blocked: nil,
            unmounted: 0,
            willDelete: false,
            deleteNote: nil,
            last: last,
            nextAuto: nil,
            wallpapers: wallpapers,
            wallsRev: "rev-1",
            dest: "~/Pictures/Wallpapers0",
            sampleCount: 300,
            libraryDirs: 2,
            rotated: rotated,
            candidates: candidates,
            settings: RemoteSettings(
                sampleCount: 300,
                autoRunHours: 0,
                autoOptions: [0, 6, 12, 24],
                deleteDuringFilter: false,
                preferUnseen: true,
                refreshWallpaper: true,
                balanceFirst: true,
                incremental: true,
                mode: "copy",
                minWidth: 3840,
                minHeight: 2160,
                minPresets: [
                    ResolutionPreset(label: "2K", w: 2560, h: 1440),
                    ResolutionPreset(label: "4K", w: 3840, h: 2160),
                ],
                archiveEnabled: false,
                archiveSubdir: nil,
                archiveDir: nil
            ),
            undoName: undoName,
            excluded: excluded,
            pending: pending,
            pendingItems: nil,
            dirs: nil,
            activeProfile: nil,
            activeProfileModified: false,
            profiles: profiles
        )
    }

    static func makeSolidPNG(width: Int = 32, height: Int = 20, color: UIColor = .systemOrange) -> Data {
        let renderer = UIGraphicsImageRenderer(size: CGSize(width: width, height: height))
        let img = renderer.image { ctx in
            color.setFill()
            ctx.fill(CGRect(x: 0, y: 0, width: width, height: height))
        }
        return img.pngData() ?? Data()
    }
}
