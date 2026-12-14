package com.labex.labexagent.execution;

import static org.assertj.core.api.Assertions.assertThat;

import com.labex.labexagent.runtime.CancellationToken;
import java.io.IOException;
import java.nio.file.AtomicMoveNotSupportedException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.StandardCopyOption;
import java.time.Duration;
import java.util.ArrayList;
import java.util.List;
import java.util.concurrent.Executors;
import java.util.concurrent.ScheduledExecutorService;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicBoolean;
import java.util.concurrent.atomic.AtomicInteger;
import java.util.concurrent.atomic.AtomicReference;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class LocalProcessExecutorTest {
    @TempDir
    Path tempDir;

    private final LocalProcessExecutor executor = new LocalProcessExecutor();

    @Test
    void drainsLargeOutputWhileProcessIsRunning() {
        AtomicInteger streamedCharacters = new AtomicInteger();
        ProcessExecutionRequest request = request(Duration.ofSeconds(10), 4096, "large", "250000");

        ProcessExecutionResult result = executor.execute(
                request,
                CancellationToken.none(),
                chunk -> streamedCharacters.addAndGet(chunk.length()));

        assertThat(result.status()).isEqualTo(ExecutionStatus.SUCCEEDED);
        assertThat(result.exitCode()).isZero();
        assertThat(result.output()).hasSize(4096);
        assertThat(result.truncated()).isTrue();
        assertThat(streamedCharacters.get()).isGreaterThanOrEqualTo(250000);
    }

    @Test
    void writesCompleteOutputToWorkspaceArtifactWhileReturningReadableHeadAndTail() throws Exception {
        Path artifactPath = tempDir.resolve(".labex-agent/artifacts/task-1/tool-1.log");
        ProcessExecutionRequest base = request(Duration.ofSeconds(10), 256, "large", "12000");
        ProcessExecutionRequest request = new ProcessExecutionRequest(
                base.command(), base.workingDirectory(), base.timeout(), base.maxOutputChars(),
                base.environment(), artifactPath);

        ProcessExecutionResult result = executor.execute(request);

        assertThat(result.status()).isEqualTo(ExecutionStatus.SUCCEEDED);
        assertThat(result.truncated()).isTrue();
        assertThat(result.output()).contains("[output truncated;").contains("total_chars=");
        assertThat(result.outputPath()).isEqualTo(artifactPath.toAbsolutePath().normalize().toString());
        assertThat(result.outputChars()).isGreaterThanOrEqualTo(12_000L);
        assertThat(Files.readString(artifactPath)).hasSize((int) result.outputChars());
    }

    @Test
    void reportsNonZeroExitAsFailed() {
        ProcessExecutionResult result = executor.execute(
                request(Duration.ofSeconds(5), 4096, "exit", "7"));

        assertThat(result.status()).isEqualTo(ExecutionStatus.FAILED);
        assertThat(result.exitCode()).isEqualTo(7);
    }

    @Test
    void terminatesProcessAfterTimeout() {
        ProcessExecutionResult result = executor.execute(
                request(Duration.ofMillis(200), 4096, "sleep", "10000"));

        assertThat(result.status()).isEqualTo(ExecutionStatus.TIMED_OUT);
        assertThat(result.exitCode()).isNull();
        assertThat(result.durationMs()).isLessThan(5000);
    }

    @Test
    void terminatesProcessWhenCancellationIsRequested() {
        AtomicBoolean cancelled = new AtomicBoolean();
        ScheduledExecutorService scheduler = Executors.newSingleThreadScheduledExecutor();
        scheduler.schedule(() -> cancelled.set(true), 150, TimeUnit.MILLISECONDS);

        try {
            ProcessExecutionResult result = executor.execute(
                    request(Duration.ofSeconds(10), 4096, "sleep", "10000"),
                    cancelled::get,
                    chunk -> { });

            assertThat(result.status()).isEqualTo(ExecutionStatus.CANCELLED);
            assertThat(result.exitCode()).isNull();
            assertThat(result.durationMs()).isLessThan(5000);
        } finally {
            scheduler.shutdownNow();
        }
    }

    @Test
    void terminatesDescendantProcessesWhenCancelled() throws Exception {
        Path childPidFile = tempDir.resolve("child.pid");
        AtomicBoolean cancelled = new AtomicBoolean();
        ScheduledExecutorService scheduler = Executors.newSingleThreadScheduledExecutor();
        scheduler.execute(() -> {
            long deadline = System.nanoTime() + TimeUnit.SECONDS.toNanos(15);
            while (System.nanoTime() < deadline) {
                try {
                    if (Files.exists(childPidFile) && !Files.readString(childPidFile).trim().isEmpty()) {
                        break;
                    }
                    Thread.sleep(25);
                } catch (InterruptedException e) {
                    Thread.currentThread().interrupt();
                    return;
                } catch (IOException ignored) {
                    // 文件可能正由子进程替换写入，下一轮重试。
                }
            }
            cancelled.set(true);
        });

        try {
            ProcessExecutionResult result = executor.execute(
                    request(Duration.ofSeconds(10), 4096, "spawn-child", childPidFile.toString()),
                    cancelled::get,
                    chunk -> { });

            assertThat(result.status()).isEqualTo(ExecutionStatus.CANCELLED);
            assertThat(childPidFile).exists();
            long childPid = Long.parseLong(Files.readString(childPidFile).trim());
            assertThat(waitUntilTerminated(childPid, Duration.ofSeconds(2))).isTrue();
        } finally {
            scheduler.shutdownNow();
        }
    }

    @Test
    void reportsVerifiableIdentityOnlyAfterTheProcessStarts() {
        AtomicReference<ProcessExecutionIdentity> observed = new AtomicReference<>();

        ProcessExecutionResult result = executor.execute(
                request(Duration.ofSeconds(5), 4096, "exit", "0"),
                CancellationToken.none(),
                chunk -> { },
                observed::set);

        assertThat(result.status()).isEqualTo(ExecutionStatus.SUCCEEDED);
        assertThat(observed.get()).isNotNull();
        assertThat(observed.get().ownerId()).isNotBlank();
        assertThat(observed.get().processId()).isPositive();
        assertThat(observed.get().processStartEpochMs()).isPositive();
        assertThat(observed.get().leaseExpiresEpochMs())
                .isGreaterThan(observed.get().processStartEpochMs());
    }

    @Test
    void terminatesTheRealProcessWhenIdentityPersistenceFails() throws Exception {
        AtomicReference<ProcessExecutionIdentity> observed = new AtomicReference<>();

        ProcessExecutionRequest fixtureRequest = request(Duration.ofSeconds(30), 4096, "sleep", "30000");
        ProcessExecutionRequest longRunningRequest = new ProcessExecutionRequest(
                fixtureRequest.command(), Path.of(System.getProperty("user.dir")),
                fixtureRequest.timeout(), fixtureRequest.maxOutputChars());
        ProcessExecutionResult result = executor.execute(
                longRunningRequest,
                CancellationToken.none(),
                chunk -> { },
                identity -> {
                    observed.set(identity);
                    throw new IllegalStateException("durable process identity unavailable");
                });

        assertThat(result.status()).isEqualTo(ExecutionStatus.INFRASTRUCTURE_ERROR);
        assertThat(observed.get()).isNotNull();
        assertThat(waitUntilTerminated(observed.get().processId(), Duration.ofSeconds(2))).isTrue();
    }

    private ProcessExecutionRequest request(Duration timeout, int maxOutputChars, String... fixtureArgs) {
        List<String> command = new ArrayList<>();
        command.add(javaExecutable());
        command.add("-cp");
        command.add(System.getProperty("surefire.test.class.path", System.getProperty("java.class.path")));
        command.add(ProcessFixture.class.getName());
        command.addAll(List.of(fixtureArgs));
        return new ProcessExecutionRequest(command, tempDir, timeout, maxOutputChars);
    }

    private String javaExecutable() {
        String executable = System.getProperty("os.name").toLowerCase().contains("win") ? "java.exe" : "java";
        return Path.of(System.getProperty("java.home"), "bin", executable).toString();
    }

    private boolean waitUntilTerminated(long pid, Duration timeout) throws InterruptedException {
        long deadline = System.nanoTime() + timeout.toNanos();
        while (System.nanoTime() < deadline) {
            if (ProcessHandle.of(pid).map(handle -> !handle.isAlive()).orElse(true)) {
                return true;
            }
            Thread.sleep(25);
        }
        return ProcessHandle.of(pid).map(handle -> !handle.isAlive()).orElse(true);
    }

    public static final class ProcessFixture {
        private ProcessFixture() {
        }

        public static void main(String[] args) throws Exception {
            switch (args[0]) {
                case "large" -> {
                    System.out.print("x".repeat(Integer.parseInt(args[1])));
                    System.out.flush();
                }
                case "exit" -> System.exit(Integer.parseInt(args[1]));
                case "sleep" -> Thread.sleep(Long.parseLong(args[1]));
                case "spawn-child" -> {
                    String executable = System.getProperty("os.name").toLowerCase().contains("win") ? "java.exe" : "java";
                    Process child = new ProcessBuilder(
                            Path.of(System.getProperty("java.home"), "bin", executable).toString(),
                            "-cp",
                            System.getProperty("java.class.path"),
                            ProcessFixture.class.getName(),
                            "sleep",
                            "10000")
                            .start();
                    Path target = Path.of(args[1]);
                    Path staging = target.resolveSibling(target.getFileName() + ".tmp");
                    Files.writeString(staging, Long.toString(child.pid()));
                    try {
                        Files.move(staging, target,
                                StandardCopyOption.REPLACE_EXISTING, StandardCopyOption.ATOMIC_MOVE);
                    } catch (AtomicMoveNotSupportedException fallback) {
                        Files.move(staging, target, StandardCopyOption.REPLACE_EXISTING);
                    }
                    Thread.sleep(10000);
                }
                default -> throw new IllegalArgumentException("Unknown fixture mode: " + args[0]);
            }
        }
    }
}
