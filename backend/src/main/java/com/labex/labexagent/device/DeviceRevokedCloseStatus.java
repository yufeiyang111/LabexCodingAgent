package com.labex.labexagent.device;

import org.springframework.web.socket.CloseStatus;

/**
 * 吊销设备时主动关闭连接用的状态码。
 *
 * <p>用 4000 段（应用自定义）而不是 1000（正常关闭）：daemon 侧要能区分
 * "服务端正常重启"和"这台设备被吊销了"。前者应当退避重连，后者必须清掉本地凭据
 * 并要求重新配对——混成同一个码会让被吊销的设备无限重连。
 *
 * <p>1008（policy violation）语义上贴切，但会让 daemon 难以区分"吊销"与
 * "协议版本不兼容"这类同样属于策略冲突的情况，所以另起一个专用码。
 */
public final class DeviceRevokedCloseStatus {

    /** 设备被吊销：daemon 必须清除本地凭据，不重连。 */
    public static final CloseStatus REVOKED = new CloseStatus(4401, "device revoked");

    /** 同一设备建立了新连接：daemon 可退避重连（通常是本地起了两个实例）。 */
    public static final CloseStatus SUPERSEDED = new CloseStatus(4409, "superseded by new connection");

    /** 协议版本不在兼容区间：daemon 应引导用户升级，不重连。 */
    public static final CloseStatus PROTOCOL_OUT_OF_RANGE = new CloseStatus(4426, "protocol out of range");

    private DeviceRevokedCloseStatus() {
    }

    /**
     * 把关闭码翻译成 daemon 的动作。
     *
     * <p>这个映射是跨端契约的一部分：daemon 只看数字，含义在这里定义一次。
     */
    public static String actionFor(int code) {
        return switch (code) {
            case 4401 -> "clear-credentials";
            case 4426 -> "upgrade-required";
            case 4409, 1001, 1012 -> "reconnect";
            default -> "reconnect";
        };
    }

    /** 构造一个带原因的关闭状态（内部用，避免调用方到处 new）。 */
    static CloseStatus revoked(String reason) {
        return reason == null || reason.isBlank() ? REVOKED : new CloseStatus(4401, truncate(reason));
    }

    private static String truncate(String reason) {
        // WebSocket 关闭原因是 UTF-8 字符串，长度上限 123 字节；
        // 中文按 3 字节算，留余量截到 40 字符。
        return reason.length() <= 40 ? reason : reason.substring(0, 40);
    }
}
