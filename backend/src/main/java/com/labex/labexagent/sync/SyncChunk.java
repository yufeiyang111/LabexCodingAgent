package com.labex.labexagent.sync;

import com.fasterxml.jackson.annotation.JsonProperty;

/**
 * {@code sync.batch.chunk} 的线格式（协议 §4.3）。
 *
 * <p>{@code data} 是 base64：信封是 JSON 文本帧，二进制必须先编码。
 * 这一步的直接后果就是 4/3 膨胀，也是片长不能等于帧上限的原因。
 *
 * <p>{@code checksum} 是分片级校验和。它把失败的处理粒度降到一个分片：
 * 没有它，只在整包哈希失败后才发现问题，只能丢弃全部已收到的内容重下。
 *
 * <p><b>字段名是 snake_case</b>，与协议 §4.3 和 {@code shared/sync-transport-vectors.json}
 * 一致。Java record 默认输出 camelCase，所以每个分量都要显式声明：
 * 少了这一层，Go 侧的 {@code json:"workspace_id"} 会解出空串——而空串不会报错，
 * 只会让 batch_id 校验静默失效（S3 的 live-chunk-check 当时只看 seq/data/checksum，
 * 三个单词字段恰好能匹配，所以这个偏差没被发现）。
 */
public record SyncChunk(
        @JsonProperty("workspace_id") String workspaceId,
        @JsonProperty("batch_id") String batchId,
        @JsonProperty("seq") int seq,
        @JsonProperty("total") int total,
        @JsonProperty("data") String data,
        @JsonProperty("checksum") String checksum) {
}
