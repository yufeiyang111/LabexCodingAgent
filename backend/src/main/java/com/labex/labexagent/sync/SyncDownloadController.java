package com.labex.labexagent.sync;

import jakarta.servlet.http.HttpServletRequest;
import jakarta.servlet.http.HttpServletResponse;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.PathVariable;
import org.springframework.web.bind.annotation.RequestParam;
import org.springframework.web.bind.annotation.RestController;

/**
 * 数据面下载端点：{@code GET /sync/download/{ticketId}?sig=…}（design §3.3）。
 *
 * <p>它<b>不读用户 JWT</b>：调用方是 daemon 的 HTTP 客户端，鉴权完全由票据承担
 * （绑定设备 + 绑定包哈希 + 10 分钟有效）。这与 {@code /git/{id}.git} 的处理方式一致——
 * 那里也是用 URL 里的短期令牌替代 Authorization 头。
 *
 * <p>响应头是本端点最容易被写错的部分：
 * <ul>
 *   <li>{@code Accept-Ranges: bytes} 必须回，否则客户端不敢续传；</li>
 *   <li>206 必须带 {@code Content-Range}，daemon 用它确认服务端从正确位置继续；</li>
 *   <li>416 必须带 {@code Content-Range: bytes *}/{@code size}，这是规范要求的形状；</li>
 *   <li>{@code Cache-Control: no-store}：包里是用户代码，不能进任何共享缓存。</li>
 * </ul>
 */
@RestController
public class SyncDownloadController {

    private static final Logger log = LoggerFactory.getLogger(SyncDownloadController.class);

    private final SyncDownloadTicketService ticketService;
    private final SyncPackageService packageService;
    private final SyncDownloadControllerSupport support;

    public SyncDownloadController(SyncDownloadTicketService ticketService,
                                   SyncPackageService packageService,
                                   SyncDownloadControllerSupport support) {
        this.ticketService = ticketService;
        this.packageService = packageService;
        this.support = support;
    }

    @GetMapping("/sync/download/{ticketId}")
    public void download(@PathVariable String ticketId,
                         @RequestParam(value = "sig", required = false) String signature,
                         HttpServletRequest request, HttpServletResponse response) throws IOException {
        String deviceId = request.getHeader("X-Labex-Device-Id");
        SyncDownloadTicketService.Verdict verdict = ticketService.verify(ticketId, signature, deviceId);
        if (verdict != SyncDownloadTicketService.Verdict.OK) {
            // 401 而不是 403：daemon 收到 401/403 的动作相同（重新申请票据），
            // 但 401 更贴近"这次凭据不可用"的事实，也避免被当成"包不存在"。
            log.info("SYNC_DOWNLOAD_REJECTED ticketId={} verdict={}", ticketId, verdict);
            writeError(response, HttpServletResponse.SC_UNAUTHORIZED, verdict.name());
            return;
        }

        SyncDownloadTicketService.Ticket ticket = ticketService.requireTicket(ticketId);
        SyncPackageService.MaterializedPackage pkg = packageService.find(ticket.packageHash());
        long fileSize = pkg == null ? -1 : support.sizeOf(pkg.file());
        if (pkg == null || fileSize < 0) {
            // 410 而不是 404：包曾经存在但已过期清理，与"从来没存在"是两件事。
            // 前者 daemon 应重新触发同步，后者说明请求被构造错了。
            log.info("SYNC_DOWNLOAD_GONE ticketId={} packageId={}", ticketId, ticket.packageHash());
            writeError(response, HttpServletResponse.SC_GONE, "PACKAGE_EXPIRED");
            return;
        }

        response.setHeader("Accept-Ranges", "bytes");
        response.setHeader("Cache-Control", "no-store");
        response.setContentType("application/json;charset=UTF-8");
        response.setHeader("Content-Disposition", "attachment; filename=\"sync-batch.json\"");

        SyncDownloadControllerSupport.RangeParse parsed = support.parseRange(
                request.getHeader("Range"), fileSize);
        if (parsed.error() != null) {
            if ("range-start-beyond-file".equals(parsed.error())) {
                response.setHeader("Content-Range", "bytes */" + fileSize);
                response.setStatus(HttpServletResponse.SC_REQUESTED_RANGE_NOT_SATISFIABLE);
                return;
            }
            writeError(response, HttpServletResponse.SC_BAD_REQUEST, parsed.error());
            return;
        }

        if (parsed.range() == null) {
            response.setContentLengthLong(fileSize);
            response.setStatus(HttpServletResponse.SC_OK);
            try (var out = response.getOutputStream()) {
                support.writeRange(pkg.file(), new SyncDownloadControllerSupport.ByteRange(0, -1),
                        fileSize, out);
            }
            return;
        }

        long length = parsed.range().length(fileSize);
        response.setHeader("Content-Range", support.contentRangeHeader(parsed.range(), fileSize));
        response.setContentLengthLong(length);
        response.setStatus(HttpServletResponse.SC_PARTIAL_CONTENT);
        try (var out = response.getOutputStream()) {
            support.writeRange(pkg.file(), parsed.range(), fileSize, out);
        }
    }

    /**
     * 统一错误体。
     *
     * <p>不用 {@code Result}：这里不是前端消费的接口，daemon 只按状态码分流动作。
     * 返回一个极小的 JSON 让日志与排障能看懂原因，同时保证响应体不泄露包内容。
     */
    private void writeError(HttpServletResponse response, int status, String reason) throws IOException {
        response.setStatus(status);
        response.setContentType("application/json;charset=UTF-8");
        response.setHeader("Cache-Control", "no-store");
        String body = "{\"error\":\"" + reason.replace("\"", "") + "\"}";
        byte[] bytes = body.getBytes(StandardCharsets.UTF_8);
        response.setContentLength(bytes.length);
        response.getOutputStream().write(bytes);
    }
}
