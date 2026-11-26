package com.labex.labexagent.sync;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.get;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.header;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.status;

import com.fasterxml.jackson.databind.ObjectMapper;
import java.nio.file.Files;
import java.nio.file.Path;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;
import org.springframework.test.web.servlet.MockMvc;
import org.springframework.test.web.servlet.MvcResult;
import org.springframework.test.web.servlet.setup.MockMvcBuilders;

/**
 * 数据面下载端点的 HTTP 契约：状态码、响应头、字节内容。
 *
 * <p>这些断言看着琐碎，但每一条都对应 daemon 的一个分支：
 * 没有 {@code Accept-Ranges} 客户端不敢续传；206 没有 {@code Content-Range}
 * 就无法确认服务端从正确位置继续；416 没有 {@code Content-Range: bytes *}/{@code size}
 * 就不是规范的 416；少了 {@code no-store} 用户代码会进共享缓存。
 */
class SyncDownloadControllerTest {

    private static final String SECRET = "test-secret-for-sync-download-controller-64-bytes-minimum";

    private SyncDownloadTicketService ticketService;
    private SyncPackageService packageService;
    private SyncDownloadController controller;
    private MockMvc mockMvc;

    @BeforeEach
    void setUp(@TempDir Path tempDir) {
        SyncTransportProperties properties = new SyncTransportProperties();
        properties.setPackageStorageDir(tempDir.toString());
        packageService = new SyncPackageService(properties, new ObjectMapper());
        ticketService = new SyncDownloadTicketService(properties, SECRET);
        controller = new SyncDownloadController(ticketService, packageService,
                new SyncDownloadControllerSupport());
        mockMvc = MockMvcBuilders.standaloneSetup(controller).build();
    }

    private record Fixture(String ticketId, String signature, byte[] payload) {
    }

    private Fixture prepare(byte[] payload) {
        SyncPackageService.MaterializedPackage pkg = packageService.materialize(payload);
        SyncDownloadTicketService.IssuedTicket issued =
                ticketService.issue("device-1", 42, pkg, "https://host");
        int index = issued.url().indexOf("sig=");
        return new Fixture(issued.ticketId(), issued.url().substring(index + 4), payload);
    }

    @Test
    void wholeFileRequestReturns200WithFullBody() throws Exception {
        Fixture fixture = prepare("{\"hello\":\"world\"}".getBytes());

        MvcResult result = mockMvc.perform(get("/sync/download/{id}", fixture.ticketId())
                        .param("sig", fixture.signature())
                        .header("X-Labex-Device-Id", "device-1"))
                .andExpect(status().isOk())
                .andExpect(header().string("Accept-Ranges", "bytes"))
                .andExpect(header().string("Cache-Control", "no-store"))
                .andReturn();

        assertEquals(new String(fixture.payload()),
                new String(result.getResponse().getContentAsByteArray(), java.nio.charset.StandardCharsets.UTF_8));
    }

    /** AC-T-02b 的服务端一半：分段请求必须回 206 + Content-Range，且只发该段字节。 */
    @Test
    void rangeRequestReturns206WithExactSlice() throws Exception {
        byte[] payload = new byte[5000];
        for (int i = 0; i < payload.length; i++) {
            payload[i] = (byte) ('a' + (i % 26));
        }
        Fixture fixture = prepare(payload);

        MvcResult result = mockMvc.perform(get("/sync/download/{id}", fixture.ticketId())
                        .param("sig", fixture.signature())
                        .header("X-Labex-Device-Id", "device-1")
                        .header("Range", "bytes=1000-1999"))
                .andExpect(status().isPartialContent())
                .andExpect(header().string("Content-Range", "bytes 1000-1999/5000"))
                .andExpect(header().string("Content-Length", "1000"))
                .andReturn();

        byte[] body = result.getResponse().getContentAsByteArray();
        assertEquals(1000, body.length);
        assertEquals(new String(payload, 1000, 1000, java.nio.charset.StandardCharsets.UTF_8),
                new String(body, java.nio.charset.StandardCharsets.UTF_8));
    }

    @Test
    void openEndedRangeReturnsTailOfPackage() throws Exception {
        byte[] payload = "0123456789ABCDEF".getBytes();
        Fixture fixture = prepare(payload);

        MvcResult result = mockMvc.perform(get("/sync/download/{id}", fixture.ticketId())
                        .param("sig", fixture.signature())
                        .header("X-Labex-Device-Id", "device-1")
                        .header("Range", "bytes=10-"))
                .andExpect(status().isPartialContent())
                .andExpect(header().string("Content-Range", "bytes 10-15/16"))
                .andReturn();

        assertEquals("ABCDEF", result.getResponse().getContentAsString());
    }

    /** 416 必须带 {@code Content-Range: bytes *}/{@code size}，否则不符合规范。 */
    @Test
    void rangeBeyondFileReturns416WithContentRangeStar() throws Exception {
        Fixture fixture = prepare(new byte[100]);

        mockMvc.perform(get("/sync/download/{id}", fixture.ticketId())
                        .param("sig", fixture.signature())
                        .header("X-Labex-Device-Id", "device-1")
                        .header("Range", "bytes=100-"))
                .andExpect(status().isRequestedRangeNotSatisfiable())
                .andExpect(header().string("Content-Range", "bytes */100"));
    }

    @Test
    void missingSignatureIsUnauthorized() throws Exception {
        Fixture fixture = prepare(new byte[10]);
        mockMvc.perform(get("/sync/download/{id}", fixture.ticketId())
                        .header("X-Labex-Device-Id", "device-1"))
                .andExpect(status().isUnauthorized());
    }

    @Test
    void wrongDeviceIsUnauthorized() throws Exception {
        Fixture fixture = prepare(new byte[10]);
        mockMvc.perform(get("/sync/download/{id}", fixture.ticketId())
                        .param("sig", fixture.signature())
                        .header("X-Labex-Device-Id", "device-2"))
                .andExpect(status().isUnauthorized());
    }

    @Test
    void unknownTicketIsUnauthorized() throws Exception {
        mockMvc.perform(get("/sync/download/{id}", "0".repeat(32))
                        .param("sig", "whatever")
                        .header("X-Labex-Device-Id", "device-1"))
                .andExpect(status().isUnauthorized());
    }

    /**
     * 包过期清理后返回 410 而不是 404：前者表示"曾经存在，请重新触发同步"，
     * 后者表示"请求构造错了"。daemon 对这两者的处理不同。
     */
    @Test
    void expiredPackageReturns410(@TempDir Path otherDir) throws Exception {
        SyncTransportProperties properties = new SyncTransportProperties();
        properties.setPackageStorageDir(otherDir.toString());
        SyncPackageService isolatedPackages = new SyncPackageService(properties, new ObjectMapper());
        SyncDownloadTicketService isolatedTickets =
                new SyncDownloadTicketService(properties, SECRET);
        MockMvc isolated = MockMvcBuilders.standaloneSetup(new SyncDownloadController(
                isolatedTickets, isolatedPackages, new SyncDownloadControllerSupport())).build();

        SyncPackageService.MaterializedPackage pkg = isolatedPackages.materialize("gone".getBytes());
        SyncDownloadTicketService.IssuedTicket issued =
                isolatedTickets.issue("device-1", 42, pkg, "https://host");
        int index = issued.url().indexOf("sig=");
        String signature = issued.url().substring(index + 4);

        Files.delete(pkg.file());

        isolated.perform(get("/sync/download/{id}", issued.ticketId())
                        .param("sig", signature)
                        .header("X-Labex-Device-Id", "device-1"))
                .andExpect(status().isGone());
    }

    @Test
    void malformedRangeIsRejected() throws Exception {
        Fixture fixture = prepare(new byte[100]);
        mockMvc.perform(get("/sync/download/{id}", fixture.ticketId())
                        .param("sig", fixture.signature())
                        .header("X-Labex-Device-Id", "device-1")
                        .header("Range", "bytes=0-49,60-99"))
                .andExpect(status().isBadRequest());
        assertTrue(true);
    }
}
