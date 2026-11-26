package com.labex.labexagent.device;

import com.fasterxml.jackson.databind.JsonNode;

/**
 * 设备通道上"业务消息"的处理口。
 *
 * <p>通道本身只懂三件事：握手、心跳、把消息交给懂它的人。
 * 同步（{@code sync.pull} / {@code sync.applied}）属于另一个域，
 * 所以通过这个接口挂进来——而不是让 {@link DeviceChannelHandler} 直接引用同步服务。
 *
 * <p>为什么方向是 device ← 业务：{@code DeviceMessageSender} 已经把
 * "给某台设备发一条消息"抽出来了，业务包依赖它；若通道反过来再依赖业务包，
 * 两个包就会互相引用，Spring 启动时出现构造器循环依赖。
 */
public interface DeviceMessageListener {

    /** 是否处理该类型的消息。多个监听器声明同一类型时，第一个匹配者生效。 */
    boolean supports(String type);

    /**
     * 处理一条消息。
     *
     * <p>抛异常会被通道记日志并回一条 {@code error}，不会断开连接：
     * 业务消息出错（例如游标非法）不该让设备掉线，否则用户看到的是"设备一直重连"。
     */
    void onMessage(String deviceId, String type, JsonNode payload) throws Exception;
}
