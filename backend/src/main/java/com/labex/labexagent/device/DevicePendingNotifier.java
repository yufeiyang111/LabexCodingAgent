package com.labex.labexagent.device;

/**
 * 设备离线期间的待办通知队列（FR-T-05）。
 *
 * <p>接口放在 device 包、实现在 sync 包：通道需要在 {@code auth.hello_ack}
 * 里回答"你有几条待办"，并在连接就绪后把它们补发出去，但它不该知道
 * 待办的内容是同步通知还是别的什么。
 */
public interface DevicePendingNotifier {

    /** 该设备当前的待办条数，用于 {@code auth.hello_ack.pending_counts}。 */
    int pendingCount(String deviceId);

    /**
     * 把积压的通知发出去。在 hello_ack 之后调用：此刻连接已可写。
     *
     * <p>返回实际发出的条数，只用于日志。
     */
    int flush(String deviceId);
}
