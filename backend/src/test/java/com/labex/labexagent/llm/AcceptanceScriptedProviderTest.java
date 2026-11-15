package com.labex.labexagent.llm;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;

import com.labex.labexagent.runtime.CancellationToken;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicInteger;
import org.junit.jupiter.api.Test;
import org.springframework.context.annotation.Profile;

class AcceptanceScriptedProviderTest {

    private final AcceptanceScriptedProvider provider = new AcceptanceScriptedProvider();

    @Test
    void isOnlyAvailableUnderExplicitAcceptanceProfile() {
        Profile profile = AcceptanceScriptedProvider.class.getAnnotation(Profile.class);

        assertTrue(profile != null);
        assertEquals(List.of("acceptance & !prod"), List.of(profile.value()));
        assertEquals("acceptance_scripted", provider.getProviderId());
    }

    @Test
    void emitsSplitReasoningProtocolFixtureForBrowserBoundaryAcceptance() {
        List<String> reasoningChunks = stream("[acceptance:reasoning-boundary]").stream()
                .filter(chunk -> "thinking_delta".equals(chunk.type()))
                .map(LlmProvider.StreamChunk::content)
                .toList();

        assertEquals(List.of("\\", "<TH",
                "INK data-kind=\\\"hidden\\\"\\>Acceptance runtime scenario selected. \\</THINK",
                "ING\\>"), reasoningChunks);

        List<String> visibleChannelChunks = stream("[acceptance:reasoning-boundary]").stream()
                .filter(chunk -> "text_delta".equals(chunk.type()))
                .map(LlmProvider.StreamChunk::content)
                .toList();
        assertEquals("\\", visibleChannelChunks.get(0));
        assertEquals("<thi", visibleChannelChunks.get(1));
        assertTrue(visibleChannelChunks.get(2).contains("Private content-channel outer plan."));
        assertTrue(visibleChannelChunks.get(2).contains("Nested private plan."));
        assertEquals("ing\\>", visibleChannelChunks.get(3));
    }


    @Test
    void emitsDeterministicCacheTelemetryForBrowserAcceptance() {
        LlmProvider.StreamChunk done = stream("[acceptance:cache-telemetry]").stream()
                .filter(LlmProvider.StreamChunk::done)
                .findFirst()
                .orElseThrow();

        assertEquals(200, done.usage().get("prompt_tokens"));
        assertEquals(50, done.usage().get("cached_tokens"));
        assertEquals(10, done.usage().get("cache_write_tokens"));
        assertEquals(true, done.usage().get("cache_usage_reported"));
    }

    @Test
    void emitsAnExposedReadFileEnvelopeForStrictFallbackAcceptance() {
        List<LlmProvider.StreamChunk> first = stream("[acceptance:text-tool-fallback]");

        assertFalse(first.stream().anyMatch(chunk -> "tool_call".equals(chunk.type())));
        assertEquals("<tool_call>{\"name\":\"read_file\",\"arguments\":{\"path\":\".labex-acceptance-command-hold.cjs\"}}</tool_call>",
                text(first));
        assertTrue(first.stream().anyMatch(chunk -> "done".equals(chunk.type())));

        String completed = text(stream(
                "[acceptance:text-tool-fallback]",
                "[Tool read_file result]\nsetTimeout(() => {}, 40000)"));
        assertTrue(completed.contains("strict explicit text tool-call fallback executed `read_file`"));
    }

    @Test
    void emitsMalformedAndValidNativeCallsInOneDeterministicBatch() {
        List<LlmProvider.StreamChunk> first = stream("[acceptance:native-tool-input]");
        List<LlmProvider.StreamChunk> calls = first.stream()
                .filter(chunk -> "tool_call".equals(chunk.type()))
                .toList();

        assertEquals(2, calls.size());
        assertEquals("read_file", calls.get(0).toolName());
        assertEquals("acceptance-native-invalid", calls.get(0).toolCallId());
        assertEquals("{\"path\":", calls.get(0).toolArgs());
        assertEquals(0, calls.get(0).toolCallIndex());
        assertEquals("read_file", calls.get(1).toolName());
        assertEquals("acceptance-native-valid", calls.get(1).toolCallId());
        assertEquals("{\"path\":\".labex-acceptance-command-hold.cjs\"}", calls.get(1).toolArgs());
        assertEquals(1, calls.get(1).toolCallIndex());

        String completed = text(stream(
                "[acceptance:native-tool-input]",
                "[Tool read_file result]\nNative arguments rejected (invalid_json)",
                "[Tool read_file result]\nsetTimeout(() => {}, 40000)"));
        assertTrue(completed.contains("## Summary"));
    }

    @Test
    void emitsACompleteWebSearchRequestThenAProviderObservationFinalReply() {
        List<LlmProvider.StreamChunk> first = stream("[acceptance:web-search]");

        LlmProvider.StreamChunk toolCall = first.stream()
                .filter(chunk -> "tool_call".equals(chunk.type()))
                .findFirst()
                .orElseThrow();
        assertEquals("web_search", toolCall.toolName());
        assertEquals("acceptance-web-search", toolCall.toolCallId());
        var arguments = com.google.gson.JsonParser.parseString(toolCall.toolArgs()).getAsJsonObject();
        assertEquals("LabexAgent Redis shared cache acceptance", arguments.get("query").getAsString());
        assertEquals(3, arguments.get("numResults").getAsInt());
        assertEquals("fallback", arguments.get("livecrawl").getAsString());
        assertEquals("auto", arguments.get("type").getAsString());
        assertEquals(4000, arguments.get("contextMaxCharacters").getAsInt());

        String completed = text(stream(
                "[acceptance:web-search]",
                "[Tool web_search result]\nprovider: exa\n1. Acceptance result"));
        assertTrue(completed.contains("production `web_search` tool"));
        assertTrue(completed.contains("shared cache path"));
    }

    @Test
    void emitsAStableNativeToolCallThenACompleteFinalReply() {
        List<LlmProvider.StreamChunk> first = stream("[acceptance:tool] 请检查项目根目录");

        LlmProvider.StreamChunk toolCall = first.stream()
                .filter(chunk -> "tool_call".equals(chunk.type()))
                .findFirst()
                .orElseThrow();
        assertEquals("list_files", toolCall.toolName());
        assertEquals("acceptance-tool-list", toolCall.toolCallId());
        assertEquals(0, toolCall.toolCallIndex());

        List<LlmProvider.StreamChunk> second = stream(
                "[acceptance:tool] 请检查项目根目录",
                "[Tool list_files result]\nREADME.md");
        String text = text(second);
        assertTrue(text.contains("## Summary"));
        assertTrue(text.contains("list_files"));
        assertTrue(second.stream().anyMatch(chunk -> "done".equals(chunk.type())));
    }

    @Test
    void emitsQuestionAndApprovalScenariosWithoutExecutingAnythingItself() {
        LlmProvider.StreamChunk question = stream("[acceptance:question] 询问继续方式").stream()
                .filter(chunk -> "tool_call".equals(chunk.type()))
                .findFirst()
                .orElseThrow();
        assertEquals("question", question.toolName());
        assertTrue(question.toolArgs().contains("继续真实验收"));

        List<LlmProvider.StreamChunk> approvalCalls = stream("[acceptance:approval] 验证一次性审批").stream()
                .filter(chunk -> "tool_call".equals(chunk.type()))
                .toList();
        assertEquals(1, approvalCalls.size());
        assertEquals("shell", approvalCalls.get(0).toolName());
        assertEquals("acceptance-command-approval-shell", approvalCalls.get(0).toolCallId());
        assertTrue(approvalCalls.get(0).toolArgs().contains(
                "rm -f .labex-acceptance-command-approval.marker"));
    }

    @Test
    void resumesApprovedCommandWithoutRequestingAnUnexposedCompanionTool() {
        List<LlmProvider.StreamChunk> resumed = stream(
                "[acceptance:approval] restart recovery",
                "[Tool shell result]\nstatus=completed\nexit=0");

        assertTrue(resumed.stream().noneMatch(chunk -> "tool_call".equals(chunk.type())));
        assertTrue(text(resumed).contains("one-time command approval decision was approved"));
    }

    @Test
    void drivesAnExactMavenNetworkRetryScenario() {
        LlmProvider.StreamChunk setup = stream("[acceptance:network-retry] verify live approval").stream()
                .filter(chunk -> "tool_call".equals(chunk.type()))
                .findFirst()
                .orElseThrow();
        assertEquals("write_file", setup.toolName());
        assertEquals("acceptance-network-retry-pom", setup.toolCallId());
        assertTrue(setup.toolArgs().contains("junit-bom"));

        LlmProvider.StreamChunk command = stream(
                "[acceptance:network-retry] verify live approval",
                "[Tool write_file result]\ncreated pom.xml").stream()
                .filter(chunk -> "tool_call".equals(chunk.type()))
                .findFirst()
                .orElseThrow();
        assertEquals("shell", command.toolName());
        assertEquals("acceptance-network-retry-shell", command.toolCallId());
        assertTrue(command.toolArgs().contains("mvn validate"));

        String completed = text(stream(
                "[acceptance:network-retry] verify live approval",
                "[Tool write_file result]\ncreated pom.xml",
                "[Tool shell result]\nstatus=completed"));
        assertTrue(completed.contains("server-owned exact network retry completed"));
    }

    @Test
    void recognizesDeferredStructuredToolResultWithoutLegacyTextWrapper() {
        List<Map<String, Object>> messages = new ArrayList<>();
        messages.add(Map.of("role", "user", "content", "[acceptance:network-retry] verify live approval"));
        messages.add(Map.of("role", "user", "content", "[Tool write_file result]\ncreated pom.xml"));
        messages.add(Map.of(
                "role", "tool",
                "tool_call_id", "acceptance-network-retry-shell",
                "name", "shell",
                "content", "status=completed\nexit=0"));
        List<LlmProvider.StreamChunk> chunks = new ArrayList<>();

        provider.chatStream("", messages, List.of(), config(), CancellationToken.none(), chunks::add);

        assertTrue(chunks.stream().noneMatch(chunk -> "tool_call".equals(chunk.type())));
        assertTrue(text(chunks).contains("server-owned exact network retry completed"));
    }

    @Test
    void emitsALongCommandWithoutCreatingAnUnverifiedWorkspaceEdit() {
        LlmProvider.StreamChunk command = stream("[acceptance:approval-cancel] prepare hold").stream()
                .filter(chunk -> "tool_call".equals(chunk.type()))
                .findFirst()
                .orElseThrow();

        assertEquals("shell", command.toolName());
        assertEquals("acceptance-approved-command-cancel-shell", command.toolCallId());
        assertTrue(command.toolArgs().contains(
                "rm -f .labex-acceptance-command-hold.marker && node .labex-acceptance-command-hold.cjs"));
        assertTrue(command.toolArgs().contains("timeout_seconds"));
    }

    @Test
    void emitsAStableMultiToolPermissionBatch() {
        List<LlmProvider.StreamChunk> chunks = stream("[acceptance:permission-batch] verify batch resume");
        List<LlmProvider.StreamChunk> calls = chunks.stream()
                .filter(chunk -> "tool_call".equals(chunk.type()))
                .toList();

        assertEquals(2, calls.size());
        assertEquals("read_file", calls.get(0).toolName());
        assertEquals("acceptance-permission-batch-read", calls.get(0).toolCallId());
        assertEquals(0, calls.get(0).toolCallIndex());
        assertEquals("list_files", calls.get(1).toolName());
        assertEquals("acceptance-permission-batch-list", calls.get(1).toolCallId());
        assertEquals(1, calls.get(1).toolCallIndex());
        assertTrue(chunks.stream().anyMatch(chunk -> "done".equals(chunk.type())));
    }

    @Test
    void recognizesTheDurableQuestionContinuationAsResolved() {
        List<LlmProvider.StreamChunk> resumed = stream(
                "[acceptance:question] question continuation",
                "Durable continuation context: Resolution status: answered");

        assertTrue(resumed.stream().noneMatch(chunk -> "tool_call".equals(chunk.type())));
        assertTrue(text(resumed).contains("durable user-question interaction resumed"));
    }

    @Test
    void recognizesApprovedPermissionContinuationAsResolved() {
        List<LlmProvider.StreamChunk> resumed = stream(
                "[acceptance:permission] permission continuation",
                "Durable continuation context: Resolution status: approved");

        assertTrue(resumed.stream().noneMatch(chunk -> "tool_call".equals(chunk.type())));
        assertTrue(text(resumed).contains("tool permission decision resumed"));
    }

    @Test
    void keepsConversationMarkersIsolatedAndHonorsCancellation() {
        String first = text(stream("[acceptance:isolation:A-ONLY]"));
        String second = text(stream("[acceptance:isolation:B-ONLY]"));

        assertTrue(first.contains("A-ONLY"));
        assertFalse(first.contains("B-ONLY"));
        assertTrue(second.contains("B-ONLY"));
        assertFalse(second.contains("A-ONLY"));

        List<LlmProvider.StreamChunk> cancelled = new ArrayList<>();
        provider.chatStream("", List.of(Map.of("role", "user", "content", "[acceptance:tool]")),
                List.of(), config(), () -> true, cancelled::add);
        assertEquals(List.of("cancelled"), cancelled.stream().map(LlmProvider.StreamChunk::type).toList());
    }

    @Test
    void canSimulateAStreamThatClosesBeforeTheTerminalEvent() {
        List<LlmProvider.StreamChunk> chunks = stream("[acceptance:stream-break] truncated provider response");

        assertTrue(text(chunks).contains("Partial response before"));
        assertTrue(chunks.stream().noneMatch(chunk -> "done".equals(chunk.type())));
        assertTrue(chunks.stream().noneMatch(chunk -> "error".equals(chunk.type())));
    }

    @Test
    void emitsPermissionAndCompletionEvidenceScenariosDeterministically() {
        LlmProvider.StreamChunk permission = stream("[acceptance:permission] permission scenario").stream()
                .filter(chunk -> "tool_call".equals(chunk.type()))
                .findFirst()
                .orElseThrow();
        assertEquals("read_file", permission.toolName());
        assertTrue(permission.toolArgs().contains(".env"));

        List<LlmProvider.StreamChunk> edits = stream("[acceptance:evidence] evidence scenario").stream()
                .filter(chunk -> "tool_call".equals(chunk.type()))
                .toList();
        assertEquals(2, edits.size());
        assertTrue(edits.stream().allMatch(call -> "write_file".equals(call.toolName())));
        assertTrue(edits.stream().anyMatch(call -> call.toolArgs().contains("package.json")
                && call.toolArgs().contains("node --test acceptance-evidence.test.cjs")));
        assertTrue(edits.stream().anyMatch(call -> call.toolArgs().contains("acceptance-evidence.test.cjs")
                && call.toolArgs().contains("the written acceptance manifest selects this test suite")));

        LlmProvider.StreamChunk verification = stream(
                "[acceptance:evidence] evidence scenario",
                "[Tool write_file result]\ncreated acceptance-evidence.txt").stream()
                .filter(chunk -> "tool_call".equals(chunk.type()))
                .findFirst()
                .orElseThrow();
        assertEquals("read_file", verification.toolName());

        LlmProvider.StreamChunk verificationRun = stream(
                "[acceptance:evidence] evidence scenario",
                "[Tool write_file result]\ncreated package.json and acceptance-evidence.test.cjs",
                "[Tool read_file result]\n[read_file path=package.json sha256=abc]\n"
                        + "{\"name\":\"acceptance-evidence\",\"scripts\":{\"test\":\"node --test acceptance-evidence.test.cjs\"}}").stream()
                .filter(chunk -> "tool_call".equals(chunk.type()))
                .findFirst()
                .orElseThrow();
        assertEquals("shell", verificationRun.toolName());
        assertTrue(verificationRun.toolArgs().contains("\"command\":\"npm test\""));
        assertTrue(verificationRun.toolArgs().contains("\"timeout\":60000"));

        String completed = text(stream(
                "[acceptance:evidence] evidence scenario",
                "[Tool write_file result]\ncreated package.json and acceptance-evidence.test.cjs",
                "[Tool read_file result]\n[read_file path=package.json sha256=abc]\n"
                        + "{\"name\":\"acceptance-evidence\",\"scripts\":{\"test\":\"node --test acceptance-evidence.test.cjs\"}}",
                "[Tool shell result]\nexit=0\nstatus=succeeded\nverification_command=npm test"));
        assertTrue(completed.contains("successful npm test shell result"));
    }

    @Test
    void drivesEnvironmentFailureRetryAndFinalReplyWithoutCreatingANewObjective() {
        List<LlmProvider.StreamChunk> setup = stream("[acceptance:environment-wait] recover dependency environment");
        List<LlmProvider.StreamChunk> setupCalls = setup.stream()
                .filter(chunk -> "tool_call".equals(chunk.type()))
                .toList();
        assertEquals(2, setupCalls.size());
        assertTrue(setupCalls.stream().allMatch(chunk -> "write_file".equals(chunk.toolName())));
        assertTrue(setupCalls.stream().anyMatch(chunk -> chunk.toolArgs().contains(
                "acceptance-environment/acceptance-environment-test.cjs")));
        assertTrue(setupCalls.stream().anyMatch(chunk -> chunk.toolArgs().contains(
                "acceptance-environment/package.json")));

        LlmProvider.StreamChunk firstVerification = stream(
                "[acceptance:environment-wait] recover dependency environment",
                "[Tool write_file result]\ncreated fixtures").stream()
                .filter(chunk -> "tool_call".equals(chunk.type()))
                .findFirst().orElseThrow();
        assertEquals("run_tests", firstVerification.toolName());
        assertTrue(firstVerification.toolArgs().contains(
                "\"target_path\":\"acceptance-environment/package.json\""));

        LlmProvider.StreamChunk retriedVerification = stream(
                "[acceptance:environment-wait] recover dependency environment",
                "[Tool write_file result]\ncreated fixtures",
                "[Tool run_tests result]\nfailure_code=environment_blocked").stream()
                .filter(chunk -> "tool_call".equals(chunk.type()))
                .findFirst().orElseThrow();
        assertEquals("run_tests", retriedVerification.toolName());

        String completed = text(stream(
                "[acceptance:environment-wait] recover dependency environment",
                "[Tool write_file result]\ncreated fixtures",
                "[Tool run_tests result]\nfailure_code=environment_blocked",
                "[Tool run_tests result]\nenvironment restored"));
        assertTrue(completed.contains("environment recovery"));
    }

    @Test
    void emitsWorkspaceMutationForServerOwnedPostconditionAcceptance() {
        LlmProvider.StreamChunk edit = stream("[acceptance:workspace-postcondition] preserve server evidence").stream()
                .filter(chunk -> "tool_call".equals(chunk.type()))
                .findFirst().orElseThrow();
        assertEquals("write_file", edit.toolName());
        assertEquals("acceptance-workspace-postcondition-write", edit.toolCallId());
        assertTrue(edit.toolArgs().contains("postcondition-acceptance.txt"));

        String finalText = text(stream("[acceptance:workspace-postcondition] preserve server evidence",
                "[Tool write_file result]\nserver-observed workspace postcondition"));
        assertTrue(finalText.contains("server-observed postcondition hash and byte count"));
    }

    @Test
    void distinguishesApprovedAndRejectedCommandContinuations() {
        String approved = text(stream(
                "[acceptance:approval] evidence scenario?",
                "command approval decision: approved"));
        String rejected = text(stream(
                "[acceptance:approval] evidence scenario?",
                "command approval decision: rejected"));

        assertTrue(approved.contains("approved"));
        assertTrue(rejected.contains("rejected"));
    }

    @Test
    void recognizesFailedCommandApprovalContinuationAsResolved() {
        String resumed = text(stream(
                "[acceptance:approval] failed command continuation",
                "Durable continuation context: Resolution status: failed"));

        assertTrue(resumed.contains("rejected") || resumed.contains("approved"));
        assertFalse(resumed.isEmpty());
    }

    @Test
    void recognizesDurableCommandApprovalToolResultWithoutSyntheticContinuationText() {
        List<LlmProvider.StreamChunk> chunks = stream(
                "[acceptance:approval] durable rejection",
                "[Tool shell result]\nCommand approval was rejected");

        assertTrue(chunks.stream().noneMatch(chunk -> "tool_call".equals(chunk.type())));
        assertTrue(text(chunks).contains("rejected"));
    }


    @Test
    void recognizesStructuredPermissionApprovalToolResultWithoutSyntheticContinuationText() {
        List<LlmProvider.StreamChunk> chunks = stream(
                "[acceptance:permission-batch] durable approval",
                "[Tool read_file result]\n{\"interactionType\":\"permission\",\"status\":\"approved\"}",
                "[Tool list_files result]\n{\"status\":\"skipped\",\"reason\":\"not_executed_after_interaction_pause\"}");

        assertTrue(chunks.stream().noneMatch(chunk -> "tool_call".equals(chunk.type())));
        assertTrue(text(chunks).contains("multi-tool permission batch"));
    }

    @Test
    void supportsABoundedCheckoutHoldScenario() {
        String previous = System.getProperty("labex.acceptance.hold.ms");
        System.setProperty("labex.acceptance.hold.ms", "1");
        try {
            String reply = text(stream("[acceptance:checkout-hold]"));
            assertTrue(reply.contains("checkout lease"));
        } finally {
            if (previous == null) {
                System.clearProperty("labex.acceptance.hold.ms");
            } else {
                System.setProperty("labex.acceptance.hold.ms", previous);
            }
        }
    }

    @Test
    void supportsABoundedCompactionProviderHoldForInterruptAcceptance() {
        String previous = System.getProperty("labex.acceptance.compaction.hold.ms");
        System.setProperty("labex.acceptance.compaction.hold.ms", "1");
        try {
            Map<String, Object> response = provider.chatWithTools(
                    "You are a context compaction component. You have no tools and must never claim to have executed code.",
                    List.of(Map.of("role", "user",
                            "content", "[acceptance:compaction] [acceptance:compaction-cancel]")),
                    List.of(), config());
            assertEquals("text", response.get("type"));
            assertTrue(String.valueOf(response.get("content")).contains("Acceptance compaction preserved"));
        } finally {
            if (previous == null) {
                System.clearProperty("labex.acceptance.compaction.hold.ms");
            } else {
                System.setProperty("labex.acceptance.compaction.hold.ms", previous);
            }
        }
    }

    @Test
    void cancellationTokenReleasesTheBoundedCompactionHold() {
        String previous = System.getProperty("labex.acceptance.compaction.hold.ms");
        System.setProperty("labex.acceptance.compaction.hold.ms", "12000");
        AtomicInteger checks = new AtomicInteger();
        CancellationToken token = () -> checks.incrementAndGet() >= 3;
        try {
            long started = System.nanoTime();
            Map<String, Object> response = provider.chatWithTools(
                    "You are a context compaction component. You have no tools and must never claim to have executed code.",
                    List.of(Map.of("role", "user",
                            "content", "[acceptance:compaction] [acceptance:compaction-cancel]")),
                    List.of(), config(), token);
            long elapsedMillis = TimeUnit.NANOSECONDS.toMillis(System.nanoTime() - started);

            assertEquals("cancelled", response.get("type"));
            assertTrue(elapsedMillis < 1_000L, "Cancellation-aware hold took " + elapsedMillis + "ms");
        } finally {
            if (previous == null) {
                System.clearProperty("labex.acceptance.compaction.hold.ms");
            } else {
                System.setProperty("labex.acceptance.compaction.hold.ms", previous);
            }
        }
    }

    @Test
    void streamingCompactionCancellationReleasesTheAcceptanceHold() {
        String previous = System.getProperty("labex.acceptance.compaction.hold.ms");
        System.setProperty("labex.acceptance.compaction.hold.ms", "12000");
        AtomicInteger checks = new AtomicInteger();
        CancellationToken token = () -> checks.incrementAndGet() >= 3;
        List<LlmProvider.StreamChunk> chunks = new ArrayList<>();
        try {
            long started = System.nanoTime();
            provider.chatStream(
                    "You are a context compaction component. You have no tools and must never claim to have executed code.",
                    List.of(Map.of("role", "user",
                            "content", "[acceptance:compaction] [acceptance:compaction-cancel]")),
                    List.of(), config(), token, chunks::add);
            long elapsedMillis = TimeUnit.NANOSECONDS.toMillis(System.nanoTime() - started);

            assertTrue(chunks.stream().anyMatch(chunk -> "cancelled".equals(chunk.type())));
            assertTrue(chunks.stream().noneMatch(chunk -> "text_delta".equals(chunk.type())));
            assertTrue(elapsedMillis < 1_000L, "Streaming cancellation-aware hold took " + elapsedMillis + "ms");
        } finally {
            if (previous == null) {
                System.clearProperty("labex.acceptance.compaction.hold.ms");
            } else {
                System.setProperty("labex.acceptance.compaction.hold.ms", previous);
            }
        }
    }

    @Test
    void rebuildsDurableExecutionProgressBeforeContinuingAfterRestart() {
        LlmProvider.StreamChunk write = stream("[acceptance:durable-progress] restart progress").stream()
                .filter(chunk -> "tool_call".equals(chunk.type()))
                .findFirst().orElseThrow();
        assertEquals("write_file", write.toolName());
        assertEquals("acceptance-durable-progress-write", write.toolCallId());

        LlmProvider.StreamChunk question = stream(
                "[acceptance:durable-progress] restart progress",
                "[Tool write_file result]\nWritten file durable-progress.txt").stream()
                .filter(chunk -> "tool_call".equals(chunk.type()))
                .findFirst().orElseThrow();
        assertEquals("question", question.toolName());

        String resolvedInteraction = "{\"interactionType\":\"question\","
                + "\"status\":\"answered\",\"request\":{\"question\":\"Continue durable progress\"}}";
        LlmProvider.StreamChunk read = stream(
                "[acceptance:durable-progress] restart progress",
                "[Tool write_file result]\nWritten file durable-progress.txt",
                "Resolution status: answered",
                resolvedInteraction).stream()
                .filter(chunk -> "tool_call".equals(chunk.type()))
                .findFirst().orElseThrow();
        assertEquals("read_file", read.toolName());
        assertEquals("acceptance-durable-progress-read", read.toolCallId());

        String finalText = text(stream(
                "[acceptance:durable-progress] restart progress",
                "[Tool write_file result]\nWritten file durable-progress.txt",
                "Resolution status: answered",
                resolvedInteraction,
                "[Tool read_file result]\n[read_file path=durable-progress.txt sha256=abc]"));
        assertTrue(finalText.contains("Durable execution progress survived JVM restart"));
    }

    @Test
    void drivesTheNativeDurablePlanThroughQuestionRestartAndTwoUpdates() {
        LlmProvider.StreamChunk create = stream("[acceptance:durable-plan] restart plan").stream()
                .filter(chunk -> "tool_call".equals(chunk.type()))
                .findFirst().orElseThrow();
        assertEquals("todo_write", create.toolName());
        assertTrue(create.toolArgs().contains("Inspect durable plan storage"));

        LlmProvider.StreamChunk question = stream(
                "[acceptance:durable-plan] restart plan",
                "[Tool todo_write result]\ncreated").stream()
                .filter(chunk -> "tool_call".equals(chunk.type()))
                .findFirst().orElseThrow();
        assertEquals("question", question.toolName());

        LlmProvider.StreamChunk firstUpdate = stream(
                "[acceptance:durable-plan] restart plan",
                "[Tool todo_write result]\ncreated",
                "Resolution status: answered").stream()
                .filter(chunk -> "tool_call".equals(chunk.type()))
                .findFirst().orElseThrow();
        assertEquals("todo_write", firstUpdate.toolName());
        assertTrue(firstUpdate.toolArgs().contains("[x] Inspect durable plan storage"));
        assertTrue(firstUpdate.toolArgs().contains("Finish durable plan recovery"));

        LlmProvider.StreamChunk secondUpdate = stream(
                "[acceptance:durable-plan] restart plan",
                "Resolution status: answered",
                "[Tool todo_write result]\ncreated",
                "[Tool todo_write result]\ncompleted one").stream()
                .filter(chunk -> "tool_call".equals(chunk.type()))
                .findFirst().orElseThrow();
        assertEquals("todo_write", secondUpdate.toolName());
        assertTrue(secondUpdate.toolArgs().contains("[x] Inspect durable plan storage"));
        assertTrue(secondUpdate.toolArgs().contains("[x] Finish durable plan recovery"));

        String finalText = text(stream(
                "[acceptance:durable-plan] restart plan",
                "Resolution status: answered",
                "[Tool todo_write result]\ncreated",
                "[Tool todo_write result]\ncompleted one",
                "[Tool todo_write result]\ncompleted two"));
        assertTrue(finalText.contains("durable task plan survived"));
    }

    @Test
    void drivesAQuestionThenLargeExposedGlobCallForDurableCompactionAcceptance() {
        LlmProvider.StreamChunk question = stream("[acceptance:compaction] long context scenario").stream()
                .filter(chunk -> "tool_call".equals(chunk.type()))
                .findFirst().orElseThrow();
        assertEquals("question", question.toolName());

        LlmProvider.StreamChunk largeCall = stream(
                "[acceptance:compaction] long context scenario",
                "Durable continuation context: Resolution status: answered").stream()
                .filter(chunk -> "tool_call".equals(chunk.type()))
                .findFirst().orElseThrow();
        assertEquals("glob", largeCall.toolName());
        assertTrue(largeCall.toolArgs().length() > 20_000);
        var largeArguments = com.google.gson.JsonParser.parseString(largeCall.toolArgs()).getAsJsonObject();
        assertEquals(1, largeArguments.size());
        assertTrue(largeArguments.has("pattern"));
        assertTrue(largeArguments.get("pattern").getAsString().length() > 20_000);
        assertTrue(largeArguments.get("pattern").getAsString().endsWith(".acceptance"));

        String completed = text(stream(
                "<conversation-checkpoint>[acceptance:compaction] durable summary</conversation-checkpoint>",
                "Durable continuation context: Resolution status: answered",
                "[Tool glob result]\nNo files matched."));
        assertTrue(completed.contains("durable compaction epoch"));
    }

    @Test
    void exposesASecondQuestionAfterTheCompactionToolResultForRestartRecovery() {
        LlmProvider.StreamChunk checkpointQuestion = stream(
                "[acceptance:compaction] [acceptance:compaction-restart] long context scenario",
                "Resolution status: answered",
                "[Tool glob result]\nNo files matched.").stream()
                .filter(chunk -> "tool_call".equals(chunk.type()))
                .findFirst().orElseThrow();

        assertEquals("question", checkpointQuestion.toolName());
        assertEquals("acceptance-compaction-restart-question", checkpointQuestion.toolCallId());

        List<LlmProvider.StreamChunk> resumed = stream(
                "[acceptance:compaction] [acceptance:compaction-restart] long context scenario",
                "[Tool glob result]\nNo files matched.",
                "Original interaction payload: [acceptance:compaction-restart-wait]",
                "Resolution status: answered");
        assertTrue(resumed.stream().noneMatch(chunk -> "tool_call".equals(chunk.type())));
        assertTrue(text(resumed).contains("durable compaction epoch"));
    }

    private List<LlmProvider.StreamChunk> stream(String... contents) {
        List<Map<String, Object>> messages = new ArrayList<>();
        for (String content : contents) {
            messages.add(Map.of("role", "user", "content", content));
        }
        List<LlmProvider.StreamChunk> chunks = new ArrayList<>();
        provider.chatStream("", messages, List.of(), config(), CancellationToken.none(), chunks::add);
        return chunks;
    }

    private LlmProvider.LlmConfig config() {
        return new LlmProvider.LlmConfig("acceptance-only", "acceptance://scripted", "acceptance-scripted", 4096, 0.0);
    }

    private String text(List<LlmProvider.StreamChunk> chunks) {
        return chunks.stream()
                .filter(chunk -> "text_delta".equals(chunk.type()))
                .map(LlmProvider.StreamChunk::content)
                .reduce("", String::concat);
    }
}
