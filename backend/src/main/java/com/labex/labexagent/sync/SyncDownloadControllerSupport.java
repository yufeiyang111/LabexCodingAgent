package com.labex.labexagent.sync;

import java.io.IOException;
import java.io.RandomAccessFile;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.stereotype.Service;

/**
 * 数据面下载：把一个已物化的包按 {@code Range} 写进响应（design §3.3）。
 *
 * <p>本类只管"从文件的哪个位置开始、写多少字节、回什么头"。鉴权、票据、
 * 路径解析都在调用方——把三者混在一起，会让"路径穿越"和"票据失效"
 * 这两类完全不同的错误共用一个 catch。
 *
 * <p><b>为什么自己解析 Range 而不依赖框架</b>：Spring MVC 自带的
 * {@code ResourceHttpRequestHandler} 只在返回 {@code Resource} 时生效，
 * 而这里要按"包是否过期"决定 404 还是 410，还要对越界区间给出明确语义
 * （{@code 416} 让 daemon 丢弃已下载内容）。框架行为能覆盖常见情况，
 * 但覆盖不了这两个决策点。
 */
@Service
public class SyncDownloadControllerSupport {

    private static final Logger log = LoggerFactory.getLogger(SyncDownloadControllerSupport.class);

    /** {@code bytes=start-} 或 {@code bytes=start-end}；不支持多区间（客户端只用单区间续传）。 */
    private static final Pattern RANGE_PATTERN = Pattern.compile("^bytes=(\\d+)-(\\d*)$");

    /** 一个已解析的区间。{@code endInclusive} 为 -1 表示"到文件末尾"。 */
    public record ByteRange(long start, long endInclusive) {
        long length(long fileSize) {
            long end = endInclusive < 0 ? fileSize - 1 : Math.min(endInclusive, fileSize - 1);
            return end - start + 1;
        }
    }

    /** 解析结果：{@code range == null && error == null} 表示没有 Range，应回整包。 */
    public record RangeParse(ByteRange range, String error) {
        static RangeParse whole() {
            return new RangeParse(null, null);
        }

        static RangeParse failed(String error) {
            return new RangeParse(null, error);
        }
    }

    /**
     * 解析 Range 头。
     *
     * <p>多区间（{@code bytes=0-99,200-299}）明确拒绝而不是"取第一段"：
     * 返回 {@code multipart/byteranges} 需要客户端按边界重新拼装，而 daemon 的
     * 续传永远只要一段。接受它会让服务端多一条从未被验证过的代码路径。
     */
    public RangeParse parseRange(String header, long fileSize) {
        if (header == null || header.isBlank()) {
            return RangeParse.whole();
        }
        if (header.indexOf(',') >= 0) {
            return RangeParse.failed("不支持多区间请求");
        }
        Matcher matcher = RANGE_PATTERN.matcher(header.trim());
        if (!matcher.matches()) {
            return RangeParse.failed("Range 头格式错误: " + header);
        }
        long start;
        try {
            start = Long.parseLong(matcher.group(1));
        } catch (NumberFormatException e) {
            return RangeParse.failed("Range 起始位置不是合法数字: " + header);
        }
        long end = -1;
        if (!matcher.group(2).isEmpty()) {
            try {
                end = Long.parseLong(matcher.group(2));
            } catch (NumberFormatException e) {
                return RangeParse.failed("Range 结束位置不是合法数字: " + header);
            }
        }
        if (start >= fileSize) {
            // 416 的语义是"你要的起点超过文件长度"，daemon 据此丢弃已下载内容从 0 重来。
            return RangeParse.failed("range-start-beyond-file");
        }
        if (end >= 0 && end < start) {
            return RangeParse.failed("Range 结束位置早于起始位置: " + header);
        }
        return new RangeParse(new ByteRange(start, end), null);
    }

    /**
     * 把区间内容写进输出流。
     *
     * <p>用 {@link RandomAccessFile#seek} 而不是 {@code InputStream.skip}：
     * skip 的返回值必须检查，而它在大偏移上可能少跳；随机读取是位点的确定性操作。
     */
    public void writeRange(Path file, ByteRange range, long fileSize, java.io.OutputStream out)
            throws IOException {
        long length = range.length(fileSize);
        try (RandomAccessFile input = new RandomAccessFile(file.toFile(), "r")) {
            input.seek(range.start());
            byte[] buffer = new byte[256 * 1024];
            long remaining = length;
            while (remaining > 0) {
                int want = (int) Math.min(buffer.length, remaining);
                int read = input.read(buffer, 0, want);
                if (read < 0) {
                    // 文件在读取期间被清理：只能中断连接让客户端重试，
                    // 不能靠 Content-Length 少发字节来"假装成功"。
                    log.warn("SYNC_PACKAGE_TRUNCATED path={} expectedRemaining={}", file, remaining);
                    throw new IOException("同步包在传输期间被截断");
                }
                out.write(buffer, 0, read);
                remaining -= read;
            }
        }
    }

    /** Content-Range 头，例如 {@code bytes 1024-2047/4096}。 */
    public String contentRangeHeader(ByteRange range, long fileSize) {
        long end = range.endInclusive() < 0 ? fileSize - 1 : Math.min(range.endInclusive(), fileSize - 1);
        return "bytes " + range.start() + "-" + end + "/" + fileSize;
    }

    /** 文件长度；不存在时返回 -1。 */
    public long sizeOf(Path file) {
        try {
            return Files.isRegularFile(file) ? Files.size(file) : -1;
        } catch (IOException e) {
            return -1;
        }
    }
}
