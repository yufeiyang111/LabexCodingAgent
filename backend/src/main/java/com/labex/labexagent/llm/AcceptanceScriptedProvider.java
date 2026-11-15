package com.labex.labexagent.llm;

import com.google.gson.JsonObject;
import com.labex.labexagent.runtime.CancellationToken;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.function.Consumer;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.context.annotation.Profile;
import org.springframework.stereotype.Component;

/**
 * 仅供本地真实链路验收使用的脚本化模型。
 *
 * <p>该 Provider 只有显式启用 acceptance 且未启用 prod 时才会注册。它不访问网络、不读取密钥，
 * 也不会绕过任何出站 URL 或工具权限策略；工具仍由正式 AgentLoopEngine 调度。</p>
 */
@Component
@Profile("acceptance & !prod")
public class AcceptanceScriptedProvider implements LlmProvider {
    private static final Logger log = LoggerFactory.getLogger(AcceptanceScriptedProvider.class);
    private static final String PROVIDER_ID = "acceptance_scripted";
    private static final Pattern ISOLATION_MARKER = Pattern.compile("\\[acceptance:isolation:([^]\\r\\n]+)]");
    private static final String COMPACTION_GLOB_PATTERN = "x".repeat(29_990) + ".acceptance";
    private static final String ENVIRONMENT_TEST_SCRIPT = """
            const fs = require('node:fs');
            const marker = '.acceptance-environment-recovered';
            if (!fs.existsSync(marker)) {
              fs.writeFileSync(marker, 'ready');
              console.error('failure_code=environment_blocked; simulated toolchain environment unavailable');
              process.exit(1);
            }
            console.log('environment restored');
            """;
    private static final String ENVIRONMENT_TEST_PACKAGE =
            "{\"name\":\"acceptance-environment\",\"scripts\":{\"test\":\"node acceptance-environment-test.cjs\"}}";
    private static final String COMPLETION_EVIDENCE_PACKAGE = """
            {"name":"acceptance-evidence","scripts":{"test":"node --test acceptance-evidence.test.cjs"}}
            """;
    private static final String COMPLETION_EVIDENCE_TEST = """
            const assert = require('node:assert/strict');
            const fs = require('node:fs');
            const test = require('node:test');

            test('the written acceptance manifest selects this test suite', () => {
              const manifest = JSON.parse(fs.readFileSync('package.json', 'utf8'));
              assert.equal(manifest.name, 'acceptance-evidence');
              assert.equal(manifest.scripts.test, 'node --test acceptance-evidence.test.cjs');
            });
            """;
    private static final String NETWORK_RETRY_POM = """
            <?xml version="1.0" encoding="UTF-8"?>
            <project xmlns="http://maven.apache.org/POM/4.0.0"
                     xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance"
                     xsi:schemaLocation="http://maven.apache.org/POM/4.0.0 https://maven.apache.org/xsd/maven-4.0.0.xsd">
              <modelVersion>4.0.0</modelVersion>
              <groupId>com.labex.acceptance</groupId>
              <artifactId>network-retry</artifactId>
              <version>1.0.0</version>
              <dependencyManagement>
                <dependencies>
                  <dependency>
                    <groupId>org.junit</groupId>
                    <artifactId>junit-bom</artifactId>
                    <version>5.10.2</version>
                    <type>pom</type>
                    <scope>import</scope>
                  </dependency>
                </dependencies>
              </dependencyManagement>
            </project>
            """;
    private static final Map<String, Object> USAGE = Map.of(
            "prompt_tokens", 64,
            "completion_tokens", 32,
            "total_tokens", 96);
    private static final Map<String, Object> CACHE_HIT_USAGE = Map.of(
            "prompt_tokens", 200,
            "completion_tokens", 20,
            "total_tokens", 220,
            "cached_tokens", 50,
            "cache_write_tokens", 10,
            "cache_usage_reported", true);

    @Override
    public String getProviderId() {
        return PROVIDER_ID;
    }

    @Override
    public String getProviderName() {
        return "Acceptance Scripted Provider";
    }

    @Override
    public boolean supportsStreaming() {
        return true;
    }

    @Override
    public boolean supportsToolCalling() {
        return true;
    }

    @Override
    public ProviderCapabilities capabilities() {
        return new ProviderCapabilities(true, true, false, true, true);
    }

    @Override
    public Map<String, Object> chatWithTools(String sysPrompt, List<Map<String, Object>> messages,
                                              List<Map<String, Object>> tools, LlmConfig config) {
        return chatWithTools(sysPrompt, messages, tools, config, CancellationToken.none());
    }

    @Override
    public Map<String, Object> chatWithTools(String sysPrompt, List<Map<String, Object>> messages,
                                              List<Map<String, Object>> tools, LlmConfig config,
                                              CancellationToken cancellationToken) {
        CancellationToken token = cancellationToken == null ? CancellationToken.none() : cancellationToken;
        if (token.isCancellationRequested()) {
            return cancelledResponse();
        }
        String prompt = flatten(messages);
        if (isCompactionRequest(sysPrompt)) {
            if (prompt.contains("[acceptance:compaction-cancel]")) {
                holdCompactionRequest(token);
            }
            if (token.isCancellationRequested()) {
                return cancelledResponse();
            }
            String marker = prompt.contains("[acceptance:compaction]") ? " [acceptance:compaction]" : "";
            String summary = "Acceptance compaction preserved the active task, verified state, and next runtime action." + marker;
            String content = "{\"summary\":\"" + summary + "\","
                    + "\"facts\":[\"The scripted acceptance provider never accesses the network.\"],"
                    + "\"nextActions\":[\"Continue the active acceptance scenario from its durable checkpoint.\"],"
                    + "\"openRisks\":[],\"files\":[],"
                    + "\"verification\":[\"Compaction response passed the production structured-output parser.\"]}";
            return Map.of("type", "text", "content", content, "usage", USAGE);
        }
        return Map.of("type", "text", "content", finalReply(prompt), "usage", usageFor(prompt));
    }

    @Override
    public void chatStream(String sysPrompt, List<Map<String, Object>> messages,
                           List<Map<String, Object>> tools, LlmConfig config,
                           Consumer<StreamChunk> onChunk) {
        chatStream(sysPrompt, messages, tools, config, CancellationToken.none(), onChunk);
    }

    @Override
    public void chatStream(String sysPrompt, List<Map<String, Object>> messages,
                           List<Map<String, Object>> tools, LlmConfig config,
                           CancellationToken cancellationToken, Consumer<StreamChunk> onChunk) {
        CancellationToken token = cancellationToken == null ? CancellationToken.none() : cancellationToken;
        if (token.isCancellationRequested()) {
            onChunk.accept(new StreamChunk("cancelled", "", null, null, null, true, null,
                    null, null, null));
            return;
        }

        String prompt = flatten(messages);
        if (isCompactionRequest(sysPrompt) && prompt.contains("[acceptance:compaction-cancel]")) {
            holdCompactionRequest(token);
            if (token.isCancellationRequested()) {
                onChunk.accept(new StreamChunk("cancelled", "Compaction cancelled", null, null, null, true,
                        null, null, null, null));
                return;
            }
        }
        StringBuilder messageSummary = new StringBuilder();
        if (messages != null) {
            for (Map<String, Object> message : messages) {
                if (message == null) {
                    continue;
                }
                Object content = message.get("content");
                String text = content == null ? "<null>" : String.valueOf(content);
                if (text.length() > 120) {
                    text = text.substring(0, 120) + "...";
                }
                messageSummary.append('[').append(message.getOrDefault("role", "?")).append("] ")
                        .append(text.replace('\n', ' ')).append(" | ");
            }
        }
        log.info("ACCEPTANCE_PROVIDER_STREAM model={} messageCount={} compactionMarker={} permissionBatchMarker={} interactionResolved={} listResult={} evidenceMarker={} messages={}",
                config == null ? "" : config.modelName(), messages == null ? 0 : messages.size(),
                prompt.contains("[acceptance:compaction]"), prompt.contains("[acceptance:permission-batch]"),
                hasResumedInteraction(prompt, "waiting_user"), prompt.contains("[Tool list_files result]"),
                prompt.contains("[acceptance:evidence]"), messageSummary);
        if (prompt.contains("[acceptance:reasoning-boundary]")) {
            onChunk.accept(new StreamChunk("thinking_delta", "\\",
                    null, null, null, false, null, null, null, null));
            onChunk.accept(new StreamChunk("thinking_delta", "<TH",
                    null, null, null, false, null, null, null, null));
            onChunk.accept(new StreamChunk("thinking_delta", "INK data-kind=\\\"hidden\\\"\\>Acceptance runtime scenario selected. \\</THINK",
                    null, null, null, false, null, null, null, null));
            onChunk.accept(new StreamChunk("thinking_delta", "ING\\>",
                    null, null, null, false, null, null, null, null));
        } else {
            onChunk.accept(new StreamChunk("thinking_delta", "Acceptance runtime scenario selected. ",
                    null, null, null, false, null, null, null, null));
        }

        if (prompt.contains("[acceptance:stream-break]")) {
            onChunk.accept(new StreamChunk("text_delta",
                    "Partial response before the scripted provider connection closes.",
                    null, null, null, false, null, null, null, null));
            return;
        }

        if (prompt.contains("[acceptance:text-tool-fallback]")
                && !prompt.contains("[Tool read_file result]")) {
            onChunk.accept(new StreamChunk("text_delta",
                    "<tool_call>{\"name\":\"read_file\",\"arguments\":{\"path\":\".labex-acceptance-command-hold.cjs\"}}</tool_call>",
                    null, null, null, false, null, null, null, null));
            onChunk.accept(new StreamChunk("done", "", null, null, null, true, usageFor(prompt),
                    null, null, null));
            return;
        }
        if (prompt.contains("[acceptance:native-tool-input]") && !prompt.contains("invalid_json")) {
            emitToolBatch(onChunk, List.of(
                    new ScriptedToolCall("read_file", "{\"path\":",
                            "acceptance-native-invalid"),
                    new ScriptedToolCall("read_file", "{\"path\":\".labex-acceptance-command-hold.cjs\"}",
                            "acceptance-native-valid")));
            return;
        }
        if (prompt.contains("[acceptance:tool]") && !prompt.contains("[Tool list_files result]")) {
            emitTool(onChunk, "list_files", "{\"path\":\"\"}", "acceptance-tool-list");
            return;
        }
        if (prompt.contains("[acceptance:web-search]")
                && !prompt.contains("[Tool web_search result]")) {
            emitTool(onChunk, "web_search",
                    "{\"query\":\"LabexAgent Redis shared cache acceptance\","
                            + "\"numResults\":3,\"livecrawl\":\"fallback\","
                            + "\"type\":\"auto\",\"contextMaxCharacters\":4000}",
                    "acceptance-web-search");
            return;
        }
        if (prompt.contains("[acceptance:durable-progress]")) {
            if (!prompt.contains("[Tool write_file result]")) {
                emitTool(onChunk, "write_file",
                        writeFileArguments("durable-progress.txt", "durable progress survives restart\n"),
                        "acceptance-durable-progress-write");
                return;
            }
            if (!hasResumedInteraction(prompt, "waiting_user")) {
                emitTool(onChunk, "question",
                        "{\"question\":\"Continue after rebuilding durable execution progress?\","
                                + "\"summary\":\"durable-progress-restart-wait\","
                                + "\"options\":[\"Continue durable progress\",\"Stop\"]}",
                        "acceptance-durable-progress-question");
                return;
            }
            if (hasDurableExecutionProgress(prompt)
                    && !prompt.contains("[Tool read_file result]")) {
                emitTool(onChunk, "read_file", "{\"file_path\":\"durable-progress.txt\"}",
                        "acceptance-durable-progress-read");
                return;
            }
        }
        boolean durablePlanScenario = prompt.contains("[acceptance:durable-plan]");
        boolean browserPlanScenario = prompt.contains("[acceptance:browser-plan]");
        if (durablePlanScenario || browserPlanScenario) {
            int planResults = countOccurrences(prompt, "[Tool todo_write result]");
            if (planResults == 0) {
                emitTool(onChunk, "todo_write",
                        "{\"todos\":\"- Inspect durable plan storage\\n- Finish durable plan recovery\"}",
                        durablePlanScenario ? "acceptance-durable-plan-create" : "acceptance-browser-plan-create");
                return;
            }
            if (durablePlanScenario && planResults == 1 && !hasResumedInteraction(prompt, "waiting_user")) {
                emitTool(onChunk, "question",
                        "{\"question\":\"Continue the durable plan after JVM restart?\","
                                + "\"summary\":\"durable-plan-restart-wait\","
                                + "\"options\":[\"Continue durable plan\",\"Stop\"]}",
                        "acceptance-durable-plan-question");
                return;
            }
            if (planResults == 1) {
                emitTool(onChunk, "todo_write",
                        "{\"todos\":\"- [x] Inspect durable plan storage\\n- Finish durable plan recovery\"}",
                        durablePlanScenario ? "acceptance-durable-plan-complete-1" : "acceptance-browser-plan-complete-1");
                return;
            }
            if (planResults == 2) {
                emitTool(onChunk, "todo_write",
                        "{\"todos\":\"- [x] Inspect durable plan storage\\n- [x] Finish durable plan recovery\"}",
                        durablePlanScenario ? "acceptance-durable-plan-complete-2" : "acceptance-browser-plan-complete-2");
                return;
            }
        }
        if (isCompactionScenario(prompt)
                && !hasResumedInteraction(prompt, "waiting_user")) {
            emitTool(onChunk, "question",
                    "{\"question\":\"是否继续长上下文压缩验收？\",\"summary\":\"等待压缩验收选择\","
                            + "\"options\":[\"继续压缩验收\",\"停止\"]}",
                    "acceptance-compaction-question");
            return;
        }
        if (isCompactionScenario(prompt)
                && !prompt.contains("[Tool glob result]")) {
            emitTool(onChunk, "glob",
                    "{\"pattern\":\"" + COMPACTION_GLOB_PATTERN + "\"}",
                    "acceptance-compaction-large-tool-call");
            return;
        }
        if (isCompactionScenario(prompt)
                && prompt.contains("[acceptance:compaction-restart]")
                && prompt.contains("[Tool glob result]")
                && !prompt.contains("[acceptance:compaction-restart-wait]")) {
            emitTool(onChunk, "question",
                    "{\"question\":\"Continue compaction recovery after the JVM restart?\","
                            + "\"summary\":\"[acceptance:compaction-restart-wait]\","
                            + "\"options\":[\"Continue after restart\",\"Stop\"]}",
                    "acceptance-compaction-restart-question");
            return;
        }
        if (prompt.contains("[acceptance:permission-batch]")
                && !hasResumedInteraction(prompt, "waiting_approval")) {
            emitToolBatch(onChunk, List.of(
                    new ScriptedToolCall("read_file", "{\"file_path\":\".env\"}",
                            "acceptance-permission-batch-read"),
                    new ScriptedToolCall("list_files", "{\"path\":\"\"}",
                            "acceptance-permission-batch-list")));
            return;
        }
        if (prompt.contains("[acceptance:permission]") && !hasResumedInteraction(prompt, "waiting_approval")) {
            emitTool(onChunk, "read_file", "{\"file_path\":\".env\"}",
                    "acceptance-permission-read-env");
            return;
        }
        if (prompt.contains("[acceptance:environment-wait]")
                && !prompt.contains("[Tool write_file result]")) {
            emitToolBatch(onChunk, List.of(
                    new ScriptedToolCall("write_file",
                            writeFileArguments("acceptance-environment/acceptance-environment-test.cjs", ENVIRONMENT_TEST_SCRIPT),
                            "acceptance-environment-script"),
                    new ScriptedToolCall("write_file",
                            writeFileArguments("acceptance-environment/package.json", ENVIRONMENT_TEST_PACKAGE),
                            "acceptance-environment-package")));
            return;
        }
        if (prompt.contains("[acceptance:environment-wait]")
                && countOccurrences(prompt, "[Tool run_tests result]") < 2) {
            emitTool(onChunk, "run_tests",
                    "{\"strategy\":\"test\",\"target_path\":\"acceptance-environment/package.json\"}",
                    countOccurrences(prompt, "[Tool run_tests result]") == 0
                            ? "acceptance-environment-first-test"
                            : "acceptance-environment-retry-test");
            return;
        }
        if (prompt.contains("[acceptance:network-retry]")
                && !prompt.contains("[Tool write_file result]")) {
            emitTool(onChunk, "write_file", writeFileArguments("pom.xml", NETWORK_RETRY_POM),
                    "acceptance-network-retry-pom");
            return;
        }
        if (prompt.contains("[acceptance:network-retry]")
                && !prompt.contains("[Tool shell result]")) {
            emitTool(onChunk, "shell",
                    "{\"command\":\"mvn validate\",\"timeout_seconds\":60}",
                    "acceptance-network-retry-shell");
            return;
        }
        if (prompt.contains("[acceptance:workspace-postcondition]")
                && !prompt.contains("[Tool write_file result]")) {
            emitTool(onChunk, "write_file",
                    "{\"file_path\":\"postcondition-acceptance.txt\",\"content\":\"server-observed-postcondition\\n\"}",
                    "acceptance-workspace-postcondition-write");
            return;
        }
        if (prompt.contains("[acceptance:evidence]") && !prompt.contains("[Tool write_file result]")) {
            emitToolBatch(onChunk, List.of(
                    new ScriptedToolCall("write_file",
                            writeFileArguments("package.json", COMPLETION_EVIDENCE_PACKAGE),
                            "acceptance-evidence-write"),
                    new ScriptedToolCall("write_file",
                            writeFileArguments("acceptance-evidence.test.cjs", COMPLETION_EVIDENCE_TEST),
                            "acceptance-evidence-test-file")));
            return;
        }
        if (prompt.contains("[acceptance:evidence]")
                && prompt.contains("[Tool write_file result]")
                && !prompt.contains("[Tool read_file result]")) {
            emitTool(onChunk, "read_file", "{\"file_path\":\"package.json\"}", "acceptance-evidence-read");
            return;
        }
        if (prompt.contains("[acceptance:evidence]")
                && prompt.contains("[Tool read_file result]")
                && prompt.contains("package.json")
                && !prompt.contains("[Tool shell result]")) {
            emitTool(onChunk, "shell",
                    "{\"command\":\"npm test\",\"timeout\":60000}",
                    "acceptance-evidence-test");
            return;
        }
        if (prompt.contains("[acceptance:question]") && !hasResumedInteraction(prompt, "waiting_user")) {
            emitTool(onChunk, "question",
                    "{\"question\":\"是否继续真实验收？\",\"summary\":\"等待验收选择\","
                            + "\"options\":[\"继续真实验收\",\"停止\"]}",
                    "acceptance-question");
            return;
        }
        if (prompt.contains("[acceptance:approval-cancel]")
                && !hasResumedInteraction(prompt, "waiting_approval")) {
            emitTool(onChunk, "shell",
                    "{\"command\":\"rm -f .labex-acceptance-command-hold.marker && node .labex-acceptance-command-hold.cjs\",\"timeout_seconds\":40}",
                    "acceptance-approved-command-cancel-shell");
            return;
        }
        if (prompt.contains("[acceptance:approval]") && !hasResumedInteraction(prompt, "waiting_approval")) {
            emitTool(onChunk, "shell",
                    "{\"command\":\"rm -f .labex-acceptance-command-approval.marker\",\"timeout_seconds\":10}",
                    "acceptance-command-approval-shell");
            return;
        }

        if (prompt.contains("[acceptance:checkout-hold]")) {
            holdCheckoutLease(token);
        }

        String finalText = finalReply(prompt);
        if (prompt.contains("[acceptance:reasoning-boundary]")) {
            onChunk.accept(new StreamChunk("text_delta", "\\", null, null, null, false, null,
                    null, null, null));
            onChunk.accept(new StreamChunk("text_delta", "<thi", null, null, null, false, null,
                    null, null, null));
            onChunk.accept(new StreamChunk("text_delta",
                    "nk data-channel=\\\"content\\\"\\>Private content-channel outer plan. "
                            + "<thinking>Nested private plan.</thinking> Private content-channel tail. \\</think",
                    null, null, null, false, null, null, null, null));
            onChunk.accept(new StreamChunk("text_delta", "ing\\>", null, null, null, false, null,
                    null, null, null));
        }
        onChunk.accept(new StreamChunk("text_delta", finalText, null, null, null, false, null,
                null, null, null));
        onChunk.accept(new StreamChunk("done", "", null, null, null, true, usageFor(prompt),
                null, null, null));
    }


    private Map<String, Object> usageFor(String prompt) {
        return prompt != null && prompt.contains("[acceptance:cache-telemetry]") ? CACHE_HIT_USAGE : USAGE;
    }

    /** acceptance profile 内暂挂没有 token 的 compaction Provider 调用，供真实 interrupt 竞态验收。 */
    private void holdCompactionRequest(CancellationToken token) {
        long configured = Long.getLong("labex.acceptance.compaction.hold.ms", 4000L);
        long remaining = Math.max(0L, Math.min(15000L, configured));
        while (remaining > 0L && !token.isCancellationRequested()) {
            long slice = Math.min(100L, remaining);
            try {
                Thread.sleep(slice);
            } catch (InterruptedException interrupted) {
                Thread.currentThread().interrupt();
                return;
            }
            remaining -= slice;
        }
    }

    private Map<String, Object> cancelledResponse() {
        return Map.of("type", "cancelled", "message", "Provider request cancelled", "content", "");
    }

    private void holdCheckoutLease(CancellationToken token) {
        long configured = Long.getLong("labex.acceptance.hold.ms", 4000L);
        long remaining = Math.max(0L, Math.min(15000L, configured));
        while (remaining > 0L && !token.isCancellationRequested()) {
            long slice = Math.min(100L, remaining);
            try {
                Thread.sleep(slice);
            } catch (InterruptedException interrupted) {
                Thread.currentThread().interrupt();
                return;
            }
            remaining -= slice;
        }
    }

    private String writeFileArguments(String filePath, String content) {
        JsonObject arguments = new JsonObject();
        arguments.addProperty("file_path", filePath);
        arguments.addProperty("content", content);
        return arguments.toString();
    }

    private int countOccurrences(String value, String marker) {
        if (value == null || value.isEmpty() || marker == null || marker.isEmpty()) return 0;
        int count = 0;
        int offset = 0;
        while ((offset = value.indexOf(marker, offset)) >= 0) {
            count++;
            offset += marker.length();
        }
        return count;
    }

    private void emitTool(Consumer<StreamChunk> onChunk, String name, String arguments, String id) {
        emitToolBatch(onChunk, List.of(new ScriptedToolCall(name, arguments, id)));
    }

    private void emitToolBatch(Consumer<StreamChunk> onChunk, List<ScriptedToolCall> calls) {
        for (int index = 0; index < calls.size(); index++) {
            ScriptedToolCall call = calls.get(index);
            onChunk.accept(new StreamChunk("tool_call", "", call.name(), call.arguments(), null, false, USAGE,
                    call.id(), index, null));
        }
        onChunk.accept(new StreamChunk("done", "", null, null, null, true, USAGE,
                null, null, null));
    }

    private boolean hasResumedInteraction(String prompt, String checkpointState) {
        String lower = prompt.toLowerCase(Locale.ROOT);
        return lower.contains(checkpointState)
                || hasDurableInteractionToolResult(lower)
                || lower.contains("interaction resumed")
                || lower.contains("user answered")
                || lower.contains("approval granted")
                || lower.contains("approval rejected")
                || lower.contains("command approval was rejected")
                || lower.contains("command approval was expired")
                || lower.contains("command approval decision")
                || (lower.contains("[acceptance:approval") && lower.contains("[tool shell result]"))
                || lower.contains("resolution status: answered")
                || lower.contains("resolution status: approved")
                || lower.contains("resolution status: rejected")
                || lower.contains("resolution status: cancelled")
                || lower.contains("resolution status: failed")
                || lower.contains("persisted user response is ready");
    }

    private boolean hasDurableInteractionToolResult(String lowerPrompt) {
        if (!lowerPrompt.contains("\"interactiontype\":")) {
            return false;
        }
        return lowerPrompt.contains("\"status\":\"approved\"")
                || lowerPrompt.contains("\"status\":\"rejected\"")
                || lowerPrompt.contains("\"status\":\"answered\"")
                || lowerPrompt.contains("\"status\":\"cancelled\"")
                || lowerPrompt.contains("\"status\":\"expired\"")
                || lowerPrompt.contains("\"status\":\"timed_out\"");
    }

    private boolean hasDurableExecutionProgress(String prompt) {
        return prompt.contains("[Tool write_file result]")
                && prompt.contains("durable-progress.txt")
                && hasResumedInteraction(prompt, "waiting_user");
    }

    private boolean isCompactionScenario(String prompt) {
        return prompt.contains("[acceptance:compaction]");
    }

    private boolean isCompactionRequest(String systemPrompt) {
        String normalized = systemPrompt == null ? "" : systemPrompt.toLowerCase(Locale.ROOT);
        return normalized.contains("context compaction agent")
                || normalized.contains("context compaction component")
                || normalized.contains("nextactions") && normalized.contains("openrisks");
    }

    private String finalReply(String prompt) {
        Matcher marker = ISOLATION_MARKER.matcher(prompt);
        String isolation = marker.find() ? marker.group(1).trim() : "none";
        if (isCompactionScenario(prompt)) {
            return "## Summary\n**Completed**\n- The durable compaction epoch was applied before the final provider turn.\n"
                    + "**Verification**\n- The latest summary, retained tail, and post-boundary transcript remained protocol-valid.\n"
                    + "**Risk**\n- The large native tool arguments are acceptance-profile only.";
        }
        if (prompt.contains("[acceptance:checkout-hold]")) {
            return "## Summary\n**Completed**\n- The acceptance run held and released the project checkout lease.\n"
                    + "**Verification**\n- A concurrent task can observe the durable workspace-wait state.\n"
                    + "**Risk**\n- The hold duration is bounded and acceptance-profile only.";
        }
        if (prompt.contains("[acceptance:cache-telemetry]")) {
            return "## Summary\n**Completed**\n- Prompt cache telemetry was emitted by the acceptance provider.\n"
                    + "**Verification**\n- The durable token usage event reports 50 cached tokens from 200 prompt tokens.\n"
                    + "**Risk**\n- These deterministic usage values are acceptance-profile only.";
        }
        if (prompt.contains("[acceptance:text-tool-fallback]")) {
            return "## Summary\n**Completed**\n- The strict explicit text tool-call fallback executed `read_file`.\n"
                    + "**Verification**\n- Ordinary prose remains non-executable; this acceptance-only envelope passed tool selection and schema validation.\n"
                    + "**Risk**\n- Native structured tool calls remain the preferred production protocol.";
        }
        if (prompt.contains("[acceptance:web-search]")) {
            return "## Summary\n**Completed**\n- The production `web_search` tool executed through the configured provider and shared cache path.\n"
                    + "**Verification**\n- Native tool identity, cache-backed provider output, durable tool observation, and final completion were preserved.\n"
                    + "**Risk**\n- This deterministic search result is available only under the non-production acceptance profile.";
        }
        if (prompt.contains("[acceptance:tool]")) {
            return "## Summary\n**Completed**\n- The production Agent loop executed `list_files` and returned its result.\n"
                    + "**Verification**\n- Native tool-call identity, tool observation, token usage, and final SSE completion were preserved.\n"
                    + "**Risk**\n- This response is generated only by the non-production acceptance profile.";
        }

        if (prompt.contains("[acceptance:durable-progress]")) {
            return "## Summary\n**Completed**\n- Durable execution progress survived JVM restart without a workspace checkpoint.\n"
                    + "**Verification**\n- The Provider observed reconstructed Tool Part state and verified the written file by SHA-backed read_file.\n"
                    + "**Risk**\n- This deterministic restart flow runs only under the acceptance profile.";
        }
        if (prompt.contains("[acceptance:durable-plan]") || prompt.contains("[acceptance:browser-plan]")) {
            return "## Summary\n**Completed**\n- The durable task plan survived its persistence boundary and all items completed.\n"
                    + "**Verification**\n- Ordered revisions and PLAN_UPDATE events remained replayable after restart or browser refresh.\n"
                    + "**Risk**\n- This deterministic plan flow runs only under the acceptance profile.";
        }
        if (prompt.contains("[acceptance:question]")) {
            return "## Summary\n**Completed**\n- The durable user-question interaction resumed the same task after a reply.\n"
                    + "**Verification**\n- The checkpoint state changed from waiting_user and the final SSE reply completed without creating another task.\n"
                    + "**Risk**\n- The scripted provider is available only outside the production profile.";
        }
        if (prompt.contains("[acceptance:network-retry]")) {
            return "## Summary\n**Completed**\n- The server-owned exact network retry completed the original Maven command without creating a new task.\n"
                    + "**Verification**\n- The live network approval, original toolCallId, and durable command result stayed on one task and conversation.\n"
                    + "**Risk**\n- The dependency download is confined to the disposable acceptance workspace cache.";
        }
        if (prompt.contains("[acceptance:approval]")) {
            String decision = prompt.toLowerCase(Locale.ROOT).contains("rejected") ? "rejected" : "approved";
            return "## Summary\n**Completed**\n- The one-time command approval decision was " + decision
                    + " and resumed the original task and conversation.\n"
                    + "**Verification**\n- Approval ownership stayed bound to its request and the Agent emitted a final structured result.\n"
                    + "**Risk**\n- The disposable acceptance project may contain a failed git command observation by design.";
        }
        if (prompt.contains("[acceptance:permission-batch]")) {
            return "## Summary\n**Completed**\n- The multi-tool permission batch resumed the original task.\n"
                    + "**Verification**\n- The approved call and skipped companion call both produced durable Provider tool results in their original order.\n"
                    + "**Risk**\n- This deterministic batch is available only in the acceptance profile.";
        }
        if (prompt.contains("[acceptance:permission]")) {
            return "## Summary\n**Completed**\n- The tool permission decision resumed the original task.\n"
                    + "**Verification**\n- The acceptance run reached a final reply after the .env read decision.\n"
                    + "**Risk**\n- The acceptance provider never reads credentials itself.";
        }
        if (prompt.contains("[acceptance:environment-wait]")) {
            return "## Summary\n**Completed**\n- The environment recovery resumed the original task after the same verification command succeeded.\n"
                    + "**Verification**\n- The first deterministic run reported a dependency-resolution blocker and the resumed run passed without creating a new task.\n"
                    + "**Risk**\n- The dependency failure is an acceptance-only local fixture and does not access the network.";
        }
        if (prompt.contains("[acceptance:evidence]")) {
            return "## Summary\n**Completed**\n- The edit and completion evidence scenario finished.\n"
                    + "**Verification**\n- A write_file observation and successful npm test shell result produced durable completion evidence.\n"
                    + "**Risk**\n- The package file belongs only to the disposable acceptance project.";
        }
        if (prompt.contains("[acceptance:workspace-postcondition]")) {
            return "## Summary\n**Completed**\n- The acceptance file was written to the isolated workspace.\n"
                    + "**Verification**\n- Durable workspace evidence recorded the server-observed postcondition hash and byte count.\n"
                    + "**Risk**\n- The write and its evidence are confined to the disposable acceptance project.";
        }
        return "## Summary\n**Completed**\n- Conversation isolation marker: `" + isolation + "`.\n"
                + "**Verification**\n- The reply was derived only from messages supplied to this provider invocation; no shared mutable session state exists.\n"
                + "**Risk**\n- This is an acceptance-only deterministic response and does not validate an external model service.";
    }

    private record ScriptedToolCall(String name, String arguments, String id) {
    }

    private String flatten(List<Map<String, Object>> messages) {
        if (messages == null || messages.isEmpty()) {
            return "";
        }
        StringBuilder out = new StringBuilder();
        for (Map<String, Object> message : messages) {
            if (message == null) {
                continue;
            }
            Object content = message.get("content");
            if (content != null) {
                String text = String.valueOf(content);
                if ("tool".equalsIgnoreCase(String.valueOf(message.get("role")))
                        && !text.startsWith("[Tool ")) {
                    String toolName = String.valueOf(message.getOrDefault("name", "")).trim();
                    if (!toolName.isBlank()) {
                        out.append("[Tool ").append(toolName).append(" result]\n");
                    }
                }
                out.append(text).append('\n');
            }
        }
        return out.toString();
    }
}
