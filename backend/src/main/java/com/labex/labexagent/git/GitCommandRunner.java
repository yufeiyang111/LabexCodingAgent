package com.labex.labexagent.git;

import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.nio.charset.StandardCharsets;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicReference;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.stereotype.Service;

/**
 * 所有 git 子进程的唯一入口：超时、输出上限、环境隔离都在这里。
 *
 * <p>为什么集中：快照、用户暂存、clone 服务三条路径都要跑 git，各自拼 ProcessBuilder 会出现
 * 超时不一致、输出无上限、{@code GIT_INDEX_FILE} 忘记清理等问题。任何新代码都必须走这里，
 * 禁止再写第二份进程封装。
 *
 * <p>{@code core.*} 参数由调用方通过 {@code --git-dir}/{@code --work-tree} 指定仓库，
 * 本类不猜仓库位置。
 */
@Service
public class GitCommandRunner {
    private static final Logger log = LoggerFactory.getLogger(GitCommandRunner.class);
    /** 单次 git 输出上限：超过即截断，防止 `git log`/`git diff` 撑爆堆内存。 */
    public static final int MAX_OUTPUT = 120_000;
    /**
     * 逐条列出文件（{@code status --porcelain}、{@code diff-tree --name-status}）时单个条目的保守字符上界。
     *
     * <p>这些命令的输出长度由仓库里的文件数决定，固定的 {@link #MAX_OUTPUT} 会在 1000 个文件左右
     * 把列表切断——实测 1563 条改动共 17.6 万字符。调用方按条目上限换算输出上限，两者才不打架。
     */
    public static final int MAX_PORCELAIN_ENTRY_CHARS = 512;
    /** 截断标记。同步供给据此判定内容完整性，被截断的内容不能作为回退依据。 */
    public static final String TRUNCATION_MARKER = "\n...[truncated]";

    private static final List<String> REPOSITORY_OPTIONS = List.of(
            "-c", "core.longpaths=true",
            "-c", "core.symlinks=true",
            "-c", "core.autocrlf=false",
            "-c", "core.quotepath=false");

    public CommandResult run(Path workingDirectory, List<String> command, int timeoutSeconds) throws IOException, InterruptedException {
        return run(workingDirectory, command, timeoutSeconds, null);
    }

    /**
     * 执行一条 git 命令。
     *
     * @param indexFile 非 null 时通过 {@code GIT_INDEX_FILE} 指向独立索引；null 表示用仓库默认索引
     */
    public CommandResult run(Path workingDirectory, List<String> command, int timeoutSeconds, Path indexFile)
            throws IOException, InterruptedException {
        return execute(workingDirectory, command, timeoutSeconds, indexFile, Set.of(0), MAX_OUTPUT);
    }

    private CommandResult execute(Path workingDirectory, List<String> command, int timeoutSeconds, Path indexFile,
                                  Set<Integer> acceptedExitCodes) throws IOException, InterruptedException {
        return execute(workingDirectory, command, timeoutSeconds, indexFile, acceptedExitCodes, MAX_OUTPUT);
    }

    private CommandResult execute(Path workingDirectory, List<String> command, int timeoutSeconds, Path indexFile,
                                  Set<Integer> acceptedExitCodes, int maxOutputChars)
            throws IOException, InterruptedException {
        return execute(workingDirectory, command, timeoutSeconds, indexFile, acceptedExitCodes, maxOutputChars,
                Map.of());
    }

    private CommandResult execute(Path workingDirectory, List<String> command, int timeoutSeconds, Path indexFile,
                                  Set<Integer> acceptedExitCodes, int maxOutputChars,
                                  Map<String, String> extraEnvironment)
            throws IOException, InterruptedException {
        long startedNanos = System.nanoTime();
        String operation = gitOperation(command);
        log.info("GIT_COMMAND_START operation={} timeoutSeconds={} indexMode={}",
                operation, timeoutSeconds, indexFile == null ? "default" : "override");
        ProcessBuilder builder = new ProcessBuilder(command)
                .directory(workingDirectory.toFile())
                .redirectErrorStream(true);
        if (indexFile != null) {
            builder.environment().put("GIT_INDEX_FILE", indexFile.toString());
        }
        builder.environment().putAll(extraEnvironment);
        Process process = builder.start();
        OutputCollector collector = new OutputCollector(process.getInputStream(), maxOutputChars);
        Thread reader = new Thread(collector, "labex-git-output");
        reader.setDaemon(true);
        reader.start();
        boolean finished = process.waitFor(timeoutSeconds, TimeUnit.SECONDS);
        if (!finished) {
            process.destroyForcibly();
            process.waitFor(5, TimeUnit.SECONDS);
            reader.join(2_000);
            log.warn("GIT_COMMAND_TIMEOUT operation={} timeoutSeconds={} elapsedMs={} outputChars={}",
                    operation, timeoutSeconds, elapsedMs(startedNanos), collector.output().length());
            throw new IOException("git command timeout");
        }
        reader.join(2_000);
        if (reader.isAlive()) {
            throw new IOException("git command output reader did not finish");
        }
        if (collector.error() != null) {
            throw collector.error();
        }
        String output = collector.output();
        if (!acceptedExitCodes.contains(process.exitValue())) {
            log.warn("GIT_COMMAND_FAILED operation={} exitCode={} elapsedMs={} outputChars={} truncated={}",
                    operation, process.exitValue(), elapsedMs(startedNanos), output.length(), collector.truncated());
            throw new IOException(limit(output, 4000));
        }
        log.info("GIT_COMMAND_COMPLETE operation={} exitCode={} elapsedMs={} outputChars={} truncated={}",
                operation, process.exitValue(), elapsedMs(startedNanos), output.length(), collector.truncated());
        return new CommandResult(process.exitValue(), output, collector.truncated());
    }

    /**
     * 针对指定仓库执行 git 命令：自动补上 {@code --git-dir} / {@code --work-tree} 与统一的
     * {@code core.*} 参数。工作目录设为 work tree，使相对 pathspec 解析符合直觉。
     */
    public CommandResult git(Path workTree, Path gitDir, int timeoutSeconds, List<String> args) throws IOException, InterruptedException {
        return git(workTree, gitDir, timeoutSeconds, args, null);
    }

    public CommandResult git(Path workTree, Path gitDir, int timeoutSeconds, List<String> args, Path indexFile)
            throws IOException, InterruptedException {
        return git(workTree, gitDir, timeoutSeconds, args, indexFile, Map.of());
    }

    /**
     * 带额外环境变量的仓库命令。
     *
     * <p>唯一的用途是 {@code GIT_AUTHOR_*} / {@code GIT_COMMITTER_*}：面板提交要记在真实用户名下，
     * 而仓库本地配置里的 {@code user.name} 只是终端与 Agent 提交的兜底身份。用环境变量而不是
     * {@code git config} 是因为后者会污染仓库配置本身，让「谁提交的」这件事在之后无从区分。
     */
    public CommandResult git(Path workTree, Path gitDir, int timeoutSeconds, List<String> args,
                             Path indexFile, Map<String, String> extraEnvironment)
            throws IOException, InterruptedException {
        return execute(workTree, gitCommand(workTree, gitDir, args), timeoutSeconds, indexFile, Set.of(0),
                MAX_OUTPUT, extraEnvironment);
    }

    /**
     * 针对指定仓库执行 {@code git diff --no-index}：比较两个路径而不是 HEAD 与工作区。
     *
     * <p>唯一差别是退出码：{@code --no-index} 在发现差异时返回 1，那是命令的正常结果，
     * 不是失败。只有 1 被额外接受，其余非零退出码照样抛异常。未跟踪文件在 HEAD 里没有条目，
     * 只能用这条路把它和空设备比较。
     */
    public CommandResult gitDiffNoIndex(Path workTree, Path gitDir, int timeoutSeconds, List<String> args)
            throws IOException, InterruptedException {
        return execute(workTree, gitCommand(workTree, gitDir, args), timeoutSeconds, null, Set.of(0, 1));
    }

    /**
     * 逐条列出文件（{@code status --porcelain}、{@code diff-tree --name-status}）时的输出预算。
     *
     * <p>这些命令的输出长度由仓库里的文件数决定，固定的 {@link #MAX_OUTPUT} 会在 1000 个文件左右
     * 把列表切断——实测 1563 条改动共 17.6 万字符。调用方给出条目上限，这里按
     * {@link #MAX_PORCELAIN_ENTRY_CHARS} 换算成字符上限，两者才不会互相打架。
     */
    public CommandResult gitListing(Path workTree, Path gitDir, int timeoutSeconds, List<String> args, int maxEntries)
            throws IOException, InterruptedException {
        long maxOutputChars = (long) maxEntries * MAX_PORCELAIN_ENTRY_CHARS;
        return execute(workTree, gitCommand(workTree, gitDir, args), timeoutSeconds, null, Set.of(0),
                (int) Math.min(Integer.MAX_VALUE, maxOutputChars));
    }

    private List<String> gitCommand(Path workTree, Path gitDir, List<String> args) {
        List<String> command = new ArrayList<>();
        command.add("git");
        command.addAll(REPOSITORY_OPTIONS);
        command.add("--git-dir");
        command.add(gitDir.toString());
        command.add("--work-tree");
        command.add(workTree.toString());
        command.addAll(args);
        return command;
    }

    public static String limit(String value, int max) {
        if (value == null || value.length() <= max) {
            return value == null ? "" : value;
        }
        return value.substring(0, max) + TRUNCATION_MARKER;
    }

    private static long elapsedMs(long startedNanos) {
        return TimeUnit.NANOSECONDS.toMillis(System.nanoTime() - startedNanos);
    }

    private String gitOperation(List<String> command) {
        for (String value : command) {
            if (List.of("add", "status", "commit", "rev-parse", "diff", "config", "init", "checkout", "reset",
                    "read-tree", "write-tree", "cat-file", "show", "ls-tree", "log", "for-each-ref",
                    "update-index", "symbolic-ref", "gc", "rev-list", "diff-tree").contains(value)) {
                return value;
            }
        }
        return command == null || command.isEmpty() ? "unknown" : command.get(0);
    }

    public record CommandResult(int exitCode, String output, boolean truncated) {
        public String trimmed() {
            return output == null ? "" : output.trim();
        }
    }

    private static final class OutputCollector implements Runnable {
        private final InputStream input;
        private final int limit;
        private final ByteArrayOutputStream output = new ByteArrayOutputStream();
        private final AtomicReference<IOException> error = new AtomicReference<>();
        private volatile boolean truncated;

        private OutputCollector(InputStream input, int limit) {
            this.input = input;
            this.limit = limit;
        }

        @Override
        public void run() {
            byte[] buffer = new byte[8_192];
            try (InputStream stream = input) {
                int read;
                while ((read = stream.read(buffer)) != -1) {
                    int remaining = limit - output.size();
                    if (remaining > 0) {
                        output.write(buffer, 0, Math.min(read, remaining));
                    }
                    if (read > remaining) {
                        truncated = true;
                    }
                }
            } catch (IOException e) {
                error.set(e);
            }
        }

        private String output() {
            return output.toString(StandardCharsets.UTF_8);
        }

        private IOException error() {
            return error.get();
        }

        private boolean truncated() {
            return truncated;
        }
    }
}
