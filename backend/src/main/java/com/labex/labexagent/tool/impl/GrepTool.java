package com.labex.labexagent.tool.impl;

import com.google.gson.JsonObject;
import com.labex.labexagent.runtime.AgentContext;
import com.labex.labexagent.service.WorkspaceScanner;
import com.labex.labexagent.tool.AgentTool;
import com.labex.labexagent.tool.ToolDefinition;
import com.labex.labexagent.tool.ToolResult;
import com.labex.labexagent.tool.ToolSupport;
import com.labex.labexagent.workspace.SecureWorkspacePath;
import java.io.BufferedReader;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.LinkOption;
import java.nio.file.Path;
import java.nio.file.attribute.BasicFileAttributes;
import java.util.ArrayList;
import java.util.Locale;
import java.util.regex.Pattern;
import java.util.regex.PatternSyntaxException;
import org.springframework.stereotype.Component;

@Component
public class GrepTool implements AgentTool {
    private static final long MAX_FILE_BYTES = 300_000;
    private static final long MAX_TOTAL_BYTES = 8_000_000;
    private static final int MAX_SKIPPED_SAMPLES = 5;
    private final WorkspaceScanner workspaceScanner;

    public GrepTool(WorkspaceScanner workspaceScanner) {
        this.workspaceScanner = workspaceScanner;
    }

    public ToolDefinition definition() {
        return ToolDefinition.builder().name("grep")
                .description("Search code with a regular expression and return paths, line numbers, and brief context. Prefer it to broad read_file calls.")
                .stringProperty("pattern", "regex pattern", true)
                .stringProperty("path", "Optional workspace-relative file or directory path; defaults to the workspace root", false)
                .stringProperty("include", "Optional file suffix or glob fragment, for example .java, .vue, or Controller", false)
                .intProperty("max_results", "Maximum result count; default 50", false)
                .build();
    }

    public ToolResult execute(AgentContext context, JsonObject args) throws Exception {
        String patternText = ToolSupport.stringArgMulti(args, "", "pattern", "regex", "query");
        if (patternText.isBlank()) return ToolResult.failed("code=PATTERN_REQUIRED\npattern is required");

        Pattern pattern;
        try {
            pattern = Pattern.compile(patternText, Pattern.CASE_INSENSITIVE);
        } catch (PatternSyntaxException invalidPattern) {
            return ToolResult.failed("code=INVALID_REGEX\n"
                    + "message=" + ToolSupport.limit(invalidPattern.getDescription(), 240));
        }
        SecureWorkspacePath paths = ToolSupport.workspacePaths(context);
        Path searchRoot;
        try {
            searchRoot = resolveSearchRoot(context, args, paths);
        } catch (IllegalArgumentException invalidPath) {
            return invalidSearchPath(invalidPath);
        }

        String include = ToolSupport.stringArg(args, "include", "");
        int max = Math.min(200, Math.max(1, ToolSupport.intArg(args, "max_results", 50)));
        SearchState state = new SearchState();
        Path workspaceRoot = paths.workspaceRoot();

        WorkspaceScanner.ScanResult scan = null;
        if (Files.isDirectory(searchRoot, LinkOption.NOFOLLOW_LINKS)) {
            scan = workspaceScanner.scan(paths, searchRoot, WorkspaceScanner.INTERACTIVE_SEARCH_BUDGET,
                    context.getCancellationToken(), (file, attributes) -> collectMatches(file, attributes, searchRoot,
                            workspaceRoot, pattern, include, max, state));
        } else if (Files.isRegularFile(searchRoot, LinkOption.NOFOLLOW_LINKS)) {
            BasicFileAttributes attributes = Files.readAttributes(searchRoot, BasicFileAttributes.class,
                    LinkOption.NOFOLLOW_LINKS);
            collectMatches(searchRoot, attributes, searchRoot.getParent(), workspaceRoot, pattern, include, max, state);
        } else {
            return ToolResult.failed("code=SEARCH_PATH_UNSUPPORTED\n"
                    + "next_action=use a regular workspace file or directory");
        }

        StringBuilder content = new StringBuilder();
        // 有文件因体积被跳过时，单独一句 "No matches." 会被读成"确实不存在"；必须点名说明哪些文件没有搜。
        content.append(state.hits.isEmpty()
                ? (state.skippedOversizeCount == 0 ? "No matches." : "No matches in searched files.")
                : String.join("\n", state.hits));
        appendSkippedOversize(content, state);
        if (state.byteBudgetReached) {
            content.append("\n\nScan truncated: read byte budget reached (read_bytes=").append(state.bytesRead).append(").");
        } else if (scan != null && scan.truncated()) {
            content.append("\n\nScan truncated: ").append(scan.stopReason().name().toLowerCase(Locale.ROOT))
                    .append(" (visited=").append(scan.visitedEntries()).append(", candidates=").append(scan.candidateFiles())
                    .append(", skipped_directories=").append(scan.skippedDirectories())
                    .append(", elapsed_ms=").append(scan.elapsedMillis()).append(").");
        }
        return ToolResult.ok(content.toString());
    }

    private void appendSkippedOversize(StringBuilder content, SearchState state) {
        if (state.skippedOversizeCount == 0) return;
        content.append("\n\nSkipped ").append(state.skippedOversizeCount)
                .append(state.skippedOversizeCount == 1 ? " file" : " files")
                .append(" larger than ").append(MAX_FILE_BYTES).append(" bytes (not searched): ")
                .append(String.join(", ", state.skippedOversizeSamples));
        int unlisted = state.skippedOversizeCount - state.skippedOversizeSamples.size();
        if (unlisted > 0) content.append(", and ").append(unlisted).append(" more");
        content.append(". Narrow `path` to a specific file or search it with read_file.");
    }

    private Path resolveSearchRoot(AgentContext context, JsonObject args, SecureWorkspacePath paths) {
        String requestedPath = ToolSupport.stringArg(args, "path", "").trim();
        if (requestedPath.isBlank()) {
            return paths.workspaceRoot();
        }
        return ToolSupport.resolve(context, requestedPath);
    }

    private ToolResult invalidSearchPath(IllegalArgumentException exception) {
        String message = exception.getMessage() == null ? "invalid search path" : exception.getMessage();
        if ("path does not exist".equals(message)) {
            return ToolResult.failed("code=SEARCH_PATH_NOT_FOUND\n"
                    + "next_action=use list_files or glob to locate a workspace path before retrying");
        }
        return ToolResult.failed("code=SEARCH_PATH_INVALID\nmessage=" + ToolSupport.limit(message, 240));
    }

    private boolean collectMatches(Path file, BasicFileAttributes attributes, Path scopeRoot, Path workspaceRoot,
                                   Pattern pattern, String include, int max, SearchState state) {
        if (state.hits.size() >= max || state.byteBudgetReached) {
            return state.hits.size() < max;
        }
        // include 过滤只看路径，先于体积与二进制探测：被排除的文件连打开都不必打开。
        String scopedRelative = relative(scopeRoot, file);
        if (!include.isBlank() && !scopedRelative.contains(include)) {
            return true;
        }
        if (attributes.size() > MAX_FILE_BYTES) {
            state.skippedOversizeCount++;
            if (state.skippedOversizeSamples.size() < MAX_SKIPPED_SAMPLES) {
                state.skippedOversizeSamples.add(relative(workspaceRoot, file));
            }
            return true;
        }
        if (isLikelyBinary(file)) {
            return true;
        }
        if (state.bytesRead + attributes.size() > MAX_TOTAL_BYTES) {
            state.byteBudgetReached = true;
            return false;
        }
        state.bytesRead += attributes.size();
        String relative = relative(workspaceRoot, file);
        try (BufferedReader reader = Files.newBufferedReader(file, StandardCharsets.UTF_8)) {
            String line;
            int lineNumber = 0;
            while ((line = reader.readLine()) != null && state.hits.size() < max) {
                lineNumber++;
                if (pattern.matcher(line).find()) {
                    state.hits.add(relative + ":" + lineNumber + ": " + ToolSupport.limit(line.trim(), 240));
                }
            }
        } catch (Exception ignored) {
            // 不可读或非 UTF-8 文件不是 grep 候选，继续扫描其他安全文件。
        }
        return state.hits.size() < max;
    }

    private String relative(Path root, Path file) {
        if (root == null || file == null) {
            return "";
        }
        Path normalizedRoot = root.toAbsolutePath().normalize();
        Path normalizedFile = file.toAbsolutePath().normalize();
        if (normalizedRoot.equals(normalizedFile)) {
            Path name = normalizedFile.getFileName();
            return name == null ? "" : name.toString().replace('\\', '/');
        }
        return normalizedRoot.relativize(normalizedFile).toString().replace('\\', '/');
    }

    private boolean isLikelyBinary(Path file) {
        try (var input = Files.newInputStream(file)) {
            byte[] bytes = input.readNBytes(8192);
            for (byte value : bytes) {
                if (value == 0) return true;
            }
            return false;
        } catch (Exception ignored) {
            return true;
        }
    }

    /** 单次 grep 的累计状态；collectMatches 在扫描回调里就地更新。 */
    private static final class SearchState {
        private final ArrayList<String> hits = new ArrayList<>();
        private final ArrayList<String> skippedOversizeSamples = new ArrayList<>();
        private int skippedOversizeCount;
        private long bytesRead;
        private boolean byteBudgetReached;
    }
}
