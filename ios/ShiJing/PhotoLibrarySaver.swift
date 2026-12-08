import Foundation
import Photos

/// 负责把壁纸原图原样写入系统相册（不重新编码、保留原分辨率与 EXIF），
/// 隔离 `Photos` 权限申请、临时文件清理与相册写入细节，避免耦合进 `RemoteSession`。
enum PhotoLibrarySaver {
    enum SaveError: LocalizedError {
        case permissionDenied

        var errorDescription: String? {
            switch self {
            case .permissionDenied:
                return "没有存照片的权限：到「设置 › 隐私与安全性 › 照片 › 拾景」里允许「仅添加照片」。"
            }
        }
    }

    static func saveOriginal(
        name: String,
        cachedURL: URL?,
        download: () async throws -> URL
    ) async throws {
        let status = await PHPhotoLibrary.requestAuthorization(for: .addOnly)
        guard status == .authorized || status == .limited else {
            throw SaveError.permissionDenied
        }
        // 优先复用手机上已经缓存的原图；没有缓存时在线下载到临时子目录、用完删掉
        var temp: URL?
        let file: URL
        if let cachedURL {
            file = cachedURL
        } else {
            file = try await download()
            temp = file
        }
        defer {
            if let temp {
                try? FileManager.default.removeItem(at: temp.deletingLastPathComponent())
            }
        }
        try await PHPhotoLibrary.shared().performChanges {
            let opts = PHAssetResourceCreationOptions()
            opts.originalFilename = name
            PHAssetCreationRequest.forAsset().addResource(with: .photo, fileURL: file, options: opts)
        }
    }
}
