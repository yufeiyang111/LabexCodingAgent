package com.labex.labexagent.sync;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertNotEquals;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.time.Duration;
import org.junit.jupiter.api.Test;

/** 下载票据：签名、绑定、过期、用途隔离。 */
class SyncDownloadTicketServiceTest {

    private static final String SECRET = "test-secret-for-sync-download-tickets-64-bytes-minimum-xxxxxxxx";

    private SyncDownloadTicketService service() {
        return new SyncDownloadTicketService(new SyncTransportProperties(), SECRET);
    }

    private SyncPackageService.MaterializedPackage pkg(String hash) {
        return new SyncPackageService.MaterializedPackage(hash, hash, 1234L, null);
    }

    @Test
    void issuesTicketAndVerifiesWithSameDevice() {
        SyncDownloadTicketService service = service();
        SyncDownloadTicketService.IssuedTicket issued =
                service.issue("device-1", 42, pkg("a".repeat(64)), "https://host");

        assertEquals("a".repeat(64), issued.packageHash());
        assertEquals(1234L, issued.sizeBytes());
        assertTrue(issued.url().startsWith("https://host/api/sync/download/"));
        assertEquals(SyncDownloadTicketService.Verdict.OK,
                service.verify(issued.ticketId(), signatureOf(issued), "device-1"));
    }

    /** 换设备用同一个 URL 必须失败：票据绑定的是设备，不是"任何一个持票人"。 */
    @Test
    void rejectsTicketUsedByAnotherDevice() {
        SyncDownloadTicketService service = service();
        SyncDownloadTicketService.IssuedTicket issued =
                service.issue("device-1", 42, pkg("b".repeat(64)), "https://host");

        assertEquals(SyncDownloadTicketService.Verdict.DEVICE_MISMATCH,
                service.verify(issued.ticketId(), signatureOf(issued), "device-2"));
    }

    @Test
    void rejectsTamperedSignature() {
        SyncDownloadTicketService service = service();
        SyncDownloadTicketService.IssuedTicket issued =
                service.issue("device-1", 42, pkg("c".repeat(64)), "https://host");

        assertEquals(SyncDownloadTicketService.Verdict.SIGNATURE_MISMATCH,
                service.verify(issued.ticketId(), "not-the-signature", "device-1"));
    }

    @Test
    void rejectsUnknownAndMalformedTickets() {
        SyncDownloadTicketService service = service();
        assertEquals(SyncDownloadTicketService.Verdict.MALFORMED,
                service.verify("unknown", "sig", "device-1"));
        assertEquals(SyncDownloadTicketService.Verdict.MALFORMED,
                service.verify(null, "sig", "device-1"));
        assertEquals(SyncDownloadTicketService.Verdict.MALFORMED,
                service.verify("id", "", "device-1"));
    }

    @Test
    void rejectsExpiredTicket() throws Exception {
        SyncTransportProperties properties = new SyncTransportProperties();
        properties.setDownloadTicketTtl(Duration.ofMillis(1));
        SyncDownloadTicketService service = new SyncDownloadTicketService(properties, SECRET);
        SyncDownloadTicketService.IssuedTicket issued =
                service.issue("device-1", 42, pkg("d".repeat(64)), "https://host");
        Thread.sleep(20);

        assertEquals(SyncDownloadTicketService.Verdict.EXPIRED,
                service.verify(issued.ticketId(), signatureOf(issued), "device-1"));
    }

    /**
     * 与 design §3.3「一次性」的刻意偏离：同一张票在有效期内可多次读取，
     * 否则「按 Range 续传」（AC-T-02b）无法通过——每次续传都要重新申请票据，
     * 而断网期间恰好申请不到。这里把偏离固定下来，避免被"顺手改回一次性"。
     */
    @Test
    void ticketStaysValidWithinTtlSoRangeResumeWorks() {
        SyncDownloadTicketService service = service();
        SyncDownloadTicketService.IssuedTicket issued =
                service.issue("device-1", 42, pkg("e".repeat(64)), "https://host");

        for (int attempt = 0; attempt < 5; attempt++) {
            assertEquals(SyncDownloadTicketService.Verdict.OK,
                    service.verify(issued.ticketId(), signatureOf(issued), "device-1"),
                    "第 " + (attempt + 1) + " 段续传必须仍然可用");
        }
    }

    /**
     * 票据只在本服务实例内有效。单实例部署下这没有问题（重启后 daemon 收到 401
     * 并重新申请，与票据过期走同一条路径）；将来多实例部署必须先落库，
     * 否则请求落到另一个实例就会因"不认识这张票"而 401。
     */
    @Test
    void ticketIsUnknownToAnotherInstance() {
        SyncDownloadTicketService first = service();
        SyncDownloadTicketService second = service();
        SyncDownloadTicketService.IssuedTicket issued =
                first.issue("device-1", 42, pkg("f".repeat(64)), "https://host");

        assertEquals(SyncDownloadTicketService.Verdict.MALFORMED,
                second.verify(issued.ticketId(), signatureOf(issued), "device-1"));
    }

    @Test
    void ticketsAreIndependent() {
        SyncDownloadTicketService service = service();
        SyncDownloadTicketService.IssuedTicket first =
                service.issue("device-1", 42, pkg("1".repeat(64)), "https://host");
        SyncDownloadTicketService.IssuedTicket second =
                service.issue("device-1", 42, pkg("2".repeat(64)), "https://host");

        assertNotEquals(first.ticketId(), second.ticketId());
        assertEquals(SyncDownloadTicketService.Verdict.OK,
                service.verify(second.ticketId(), signatureOf(second), "device-1"));
    }

    @Test
    void purgeRemovesOnlyExpiredTickets() throws Exception {
        SyncTransportProperties properties = new SyncTransportProperties();
        properties.setDownloadTicketTtl(Duration.ofMillis(30));
        SyncDownloadTicketService service = new SyncDownloadTicketService(properties, SECRET);
        service.issue("device-1", 1, pkg("3".repeat(64)), "https://host");
        assertEquals(1, service.liveTicketCount());
        Thread.sleep(40);

        service.purgeExpired();
        assertEquals(0, service.liveTicketCount());
    }

    @Test
    void urlStripsTrailingSlashesFromBaseUrl() {
        SyncDownloadTicketService service = service();
        SyncDownloadTicketService.IssuedTicket issued =
                service.issue("device-1", 42, pkg("4".repeat(64)), "https://host///");
        assertTrue(issued.url().startsWith("https://host/api/sync/download/"),
                "多余的斜杠会产出 //api/sync/... 这种路径");
    }

    private String signatureOf(SyncDownloadTicketService.IssuedTicket issued) {
        int index = issued.url().indexOf("sig=");
        return issued.url().substring(index + 4);
    }
}
