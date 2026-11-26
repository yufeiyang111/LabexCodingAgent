package com.labex.labexagent.sync;

/**
 * 一次同步下发的通道选择（FR-T-02a）。
 *
 * <p>分流依据是**序列化后的总字节数**，与"首次还是增量"无关：
 * 新建项目可能只有 650 B，而批量重构一次能改上千文件。
 */
public enum SyncChannel {
    /** 未触及单消息上限，直接一帧发出。 */
    WSS_SINGLE_FRAME,
    /** 同一条 WSS 连接内分片，片数可控。 */
    WSS_CHUNKED,
    /** 独立 HTTP 下载，支持 Range 续传。 */
    HTTP_DOWNLOAD
}
