package com.labex.labexagent.sync;

import com.labex.common.Result;
import jakarta.servlet.http.HttpServletRequest;
import java.util.Base64;
import java.util.LinkedHashMap;
import java.util.Map;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.PathVariable;
import org.springframework.web.bind.annotation.PostMapping;
import org.springframework.web.bind.annotation.RequestMapping;
import org.springframework.web.bind.annotation.RequestParam;
import org.springframework.web.bind.annotation.RestController;

/**
 * 同步下发的传输入口（FR-T-02a）：{@code POST /student/projects/{projectId}/sync/delivery}。
 *
 * <p>一次调用返回"这次要发什么、走哪条通道"。三条通道的响应形状不同，
 * 但都由同一份序列化字节派生：
 *
 * <ul>
 *   <li>{@code wss-single-frame}：{@code payload} 字段内联整包（base64）；</li>
 *   <li>{@code wss-chunked}：{@code chunks} 数组，每个元素就是一条 {@code sync.batch.chunk} 的 payload；</li>
 *   <li>{@code http-download}：{@code ticket} 给出签名 URL，daemon 自行 GET + {@code Range}。</li>
 * </ul>
 *
 * <p><b>为什么不叫 {@code /pull}</b>：协议 §4.3 里 {@code POST /sync/{workspaceId}/pull}
 * 是**网页触发**（只投递 {@code sync.notify}，不承载内容，见 {@code SyncTriggerController}）。
 * 本端点做的是"准备一次下发"，两者名字相近但语义相反——一个只发通知，
 * 一个把整包内容准备好。同名的后果是调用方分不清哪个是"点了按钮"、
 * 哪个是"要把数据搬下来"。
 *
 * <p><b>为什么 WSS 通道也从 REST 返回</b>：本端点是排障与降级路径。
 * 正常链路里 daemon 在设备通道上发 {@code sync.pull}，云端直接在同一连接内
 * 推 {@code sync.batch}/{@code sync.batch.chunk}；这条 REST 入口用同一份
 * {@code SyncDeliveryService} 产出同样的字节，便于在没有设备通道的环境里
 * 单独验证传输层，也用于设备通道不可用时的兜底。
 *
 * <p><b>设备标识</b>：HTTP 通道的票据要绑定设备。设备通道上的调用方已经认证过，
 * 走本 REST 入口时设备身份由 {@code X-Labex-Device-Id} 请求头给出——
 * JWT 决定"能看哪个项目"，请求头决定"票据绑给谁"。
 */
@RestController
@RequestMapping("/student/projects/{projectId}/sync")
public class SyncDeliveryController {

    private static final Logger log = LoggerFactory.getLogger(SyncDeliveryController.class);

    private final SyncDeliveryService deliveryService;
    private final SyncDownloadTicketService ticketService;
    private final SyncTransportProperties properties;

    public SyncDeliveryController(SyncDeliveryService deliveryService,
                                  SyncDownloadTicketService ticketService,
                                  SyncTransportProperties properties) {
        this.deliveryService = deliveryService;
        this.ticketService = ticketService;
        this.properties = properties;
    }

    /**
     * 准备一次下发。
     *
     * <p>参数与 B1 的 {@code GET /agent/changes/feed} 完全一致，因为它是同一个
     * 数据源换了一种交付方式。两处都保留：{@code /changes/feed} 给浏览器直读
     * （小载荷、无需分片），本端点给 daemon（按大小分流）。
     */
    @PostMapping("/delivery")
    public Result<Map<String, Object>> delivery(@PathVariable Integer projectId,
                                            @RequestParam(value = "afterChangeSetId", required = false) Long afterChangeSetId,
                                            @RequestParam(value = "tailUpdateTime", required = false) String tailUpdateTime,
                                            @RequestParam(value = "tailChangeId", required = false) String tailChangeId,
                                            @RequestParam(value = "limit", required = false) Integer limit,
                                            HttpServletRequest request) {
        Integer studentId = studentIdOf(request);
        if (studentId == null) {
            return Result.error(-1007, "未登录");
        }
        try {
            SyncDeliveryService.Delivery delivery = deliveryService.prepare(
                    studentId, projectId, String.valueOf(projectId),
                    afterChangeSetId, tailUpdateTime, tailChangeId, limit);

            Map<String, Object> body = new LinkedHashMap<>();
            body.put("channel", delivery.channel().name().toLowerCase().replace('_', '-'));
            body.put("payloadBytes", delivery.payloadBytes());
            body.put("afterChangeSetId", delivery.afterChangeSetId());
            body.put("fileCount", delivery.fileCount());
            body.put("batchId", delivery.chunks().isEmpty() ? null
                    : delivery.chunks().get(0).batchId());
            // 游标在信封里而不在包里：它含"请求时刻 − 重叠窗口"，每次请求都不同，
            // 放进被哈希的内容会让内容寻址完全失效。
            Map<String, Object> cursor = new LinkedHashMap<>();
            cursor.put("afterChangeSetId", delivery.nextCursor().afterChangeSetId());
            cursor.put("tailUpdateTime", delivery.nextCursor().tailUpdateTime());
            cursor.put("tailChangeId", delivery.nextCursor().tailChangeId());
            body.put("nextCursor", cursor);

            switch (delivery.channel()) {
                case WSS_SINGLE_FRAME -> body.put("payload",
                        Base64.getEncoder().encodeToString(delivery.payload()));
                case WSS_CHUNKED -> body.put("chunks", delivery.chunks());
                case HTTP_DOWNLOAD -> {
                    String deviceId = deviceIdOf(request);
                    if (deviceId == null) {
                        return Result.error(-1, "HTTP 下载通道需要 X-Labex-Device-Id 请求头");
                    }
                    body.put("ticket", ticketService.issue(deviceId, projectId,
                            delivery.packageRef(), baseUrlOf(request)));
                }
            }
            return Result.success(body);
        } catch (Exception e) {
            log.info("SYNC_PULL_FAILED projectId={} reason={}", projectId, e.getMessage());
            return Result.error(e.getMessage() == null ? "同步下发准备失败" : e.getMessage());
        }
    }

    /** 当前生效的传输阈值，供 daemon 在排障时确认两端一致。 */
    @GetMapping("/transport-limits")
    public Result<Map<String, Object>> transportLimits(@PathVariable Integer projectId,
                                                       HttpServletRequest request) {
        if (studentIdOf(request) == null) {
            return Result.error(-1007, "未登录");
        }
        Map<String, Object> body = new LinkedHashMap<>();
        body.put("wssSingleFrameMaxBytes", properties.getWssSingleFrameMaxBytes());
        body.put("httpThresholdBytes", properties.getHttpThresholdBytes());
        body.put("chunkPayloadBytes", SyncChunkCodec.chunkPayloadBytes(properties.getWssSingleFrameMaxBytes()));
        body.put("downloadTicketTtlSeconds", properties.getDownloadTicketTtl().toSeconds());
        return Result.success(body);
    }

    /**
     * 取当前登录用户 id。
     *
     * <p>与既有 Controller 一致：{@code JwtAuthenticationFilter} 把 userId 写进
     * {@code Authentication.getName()}，历史命名沿用 {@code studentId}。
     */
    private Integer studentIdOf(HttpServletRequest request) {
        java.security.Principal principal = request.getUserPrincipal();
        if (principal == null) {
            return null;
        }
        try {
            return Integer.valueOf(principal.getName());
        } catch (NumberFormatException e) {
            return null;
        }
    }

    private String deviceIdOf(HttpServletRequest request) {
        String value = request.getHeader("X-Labex-Device-Id");
        if (value == null || value.isBlank()) {
            return null;
        }
        String trimmed = value.trim();
        return trimmed.length() > 64 ? trimmed.substring(0, 64) : trimmed;
    }

    /**
     * 构造对外可访问的根地址。
     *
     * <p>取自请求本身，而不是配置里的常量：同一套代码要在开发机（http://localhost:8080）、
     * 反向代理（https://host/api）和直连端口三种形态下都能签发可用的 URL。
     * 代理头优先，因为 daemon 看到的地址必须与它实际能连的地址一致。
     */
    private String baseUrlOf(HttpServletRequest request) {
        String forwardedProto = request.getHeader("X-Forwarded-Proto");
        String forwardedHost = request.getHeader("X-Forwarded-Host");
        String scheme = forwardedProto == null || forwardedProto.isBlank() ? request.getScheme() : forwardedProto;
        String host = forwardedHost == null || forwardedHost.isBlank()
                ? request.getHeader("Host") : forwardedHost;
        if (host == null || host.isBlank()) {
            host = request.getServerName() + ":" + request.getServerPort();
        }
        return scheme + "://" + host;
    }
}
