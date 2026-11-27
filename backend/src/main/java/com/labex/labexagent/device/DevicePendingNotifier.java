package com.labex.labexagent.device;

import java.util.List;

/**
 * 设备离线期间的待办通知队列（FR-T-05）。
 *
 * <p>接口放在 device 包、实现在 sync 包：通道需要在 {@code auth.hello_ack}
 * 里回答"你有几条待办"，并在连接就绪后把它们补发出去，但它不该知道
 * 待办的内容是同步通知还是别的什么。
 */
public interface DevicePendingNotifier {

    /** 通知触发来源：区分用户手动同步与 L2 自动同步（FR-T-04）。 */
    enum TriggerSource {
        MANUAL,
        AUTO
    }

    /** 单次通知投递/入队结果（避免 device 包反向依赖 sync 包中的内部记录类型）。 */
    record SyncNotifyDispatch(boolean delivered, boolean queued, int queueDepth, String reason) {
    }

    /** 该设备当前的有效待办条数，用于 {@code auth.hello_ack.pending_counts}。 */
    int pendingCount(String deviceId);

    /** 该设备当前待同步的 workspace 标识集合，用于 {@code auth.hello_ack.pending_workspace_ids}。 */
    default List<String> pendingWorkspaceIds(String deviceId) {
        return List.of();
    }

    /**
     * 把积压的通知发出去。在 hello_ack 之后调用：此刻连接已可写。
     *
     * <p>返回实际发出的条数，只用于日志。
     */
    int flush(String deviceId);

    /**
     * 投递或入队一次同步通知（默认空实现供轻量测试替身使用；生产由 {@code SyncNotifyService} 实现）。
     */
    default SyncNotifyDispatch dispatchSyncNotify(String deviceId, int projectId, String workspaceId,
                                                      long latestCursor, long changeSetCount) {
        return dispatchSyncNotify(deviceId, projectId, workspaceId, latestCursor, changeSetCount, TriggerSource.AUTO);
    }

    default SyncNotifyDispatch dispatchSyncNotify(String deviceId, int projectId, String workspaceId,
                                                      long latestCursor, long changeSetCount, TriggerSource source) {
        return new SyncNotifyDispatch(false, false, 0, "unsupported");
    }

    /**
     * 仅取消某项目在所有设备离线队列中的 L2 自动触发通知（FR-T-04 关闭 L2 时即时生效）。
     *
     * <p>不得误删用户在同项目上手动触发的离线同步请求。
     *
     * @return 被撤销自动触发的队列项数
     */
    default int cancelQueuedAutoForProject(int projectId) {
        return 0;
    }

    /** 兼容旧调用点：等价于仅取消自动触发队列。 */
    default int cancelQueuedForProject(int projectId) {
        return cancelQueuedAutoForProject(projectId);
    }
}
