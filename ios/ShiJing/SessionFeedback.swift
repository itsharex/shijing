import Foundation
import Observation

/// 全局 UI 反馈状态：操作报错弹窗、顶部一闪而过的提示气泡与全屏浮层深度计数。
/// 从 `RemoteSession` 拆出为独立的可观察对象，隔离瞬态提示变更与网络/列表状态订阅。
@Observable @MainActor
final class SessionFeedback {
    /// 上一次操作失败的原因（界面上弹提示）
    var actionError: String?
    /// 一闪而过的提示（「已存到相册」），界面上显示两秒
    var notice: String?
    /// 当前叠在主标签之上的全屏页面数（大图预览 / 幻灯片）：用于决定全局报错弹窗和提示气泡由哪一层承接，避免被全屏层遮挡吞掉
    var coverDepth = 0

    /// 顶部提示气泡的自动隐藏延时任务（新提示到来时取消旧任务，防止被提前清掉）
    @ObservationIgnored private var noticeTask: Task<Void, Never>?

    func showNotice(_ text: String) {
        notice = text
        noticeTask?.cancel()
        noticeTask = Task { @MainActor [weak self] in
            try? await Task.sleep(for: .seconds(2))
            guard let self, !Task.isCancelled else { return }
            self.notice = nil
            self.noticeTask = nil
        }
    }
}
