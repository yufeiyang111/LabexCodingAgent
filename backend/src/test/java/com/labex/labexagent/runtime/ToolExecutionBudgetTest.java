package com.labex.labexagent.runtime;

import static org.junit.jupiter.api.Assertions.assertEquals;

import com.google.gson.JsonObject;
import org.junit.jupiter.api.Test;

class ToolExecutionBudgetTest {

    @Test
    void usesShortBudgetForReadOnlyToolsAndLongerBudgetForRemoteTools() {
        assertEquals(30_000L, ToolExecutionBudget.timeoutMs("read_file", new JsonObject()));
        assertEquals(90_000L, ToolExecutionBudget.timeoutMs("mcp_call", new JsonObject()));
    }

    @Test
    void givesSubagentDelegationItsOwnLongRunningWatchdog() {
        assertEquals(900_000L, ToolExecutionBudget.timeoutMs("task", new JsonObject(), 900_000L));
        assertEquals(120_000L, ToolExecutionBudget.timeoutMs("subagent", new JsonObject(), 120_000L));
    }

    @Test
    void lspWatchdogOutlivesTheWorstCaseLanguageServerStartPlusRequest() {
        // 冷启动 90s + 请求 6s 是 lsp 调用的最坏路径；watchdog 若不比它晚，启动失败就永远显示成"工具超时"。
        assertEquals(101_000L, ToolExecutionBudget.timeoutMs("lsp", new JsonObject(), 900_000L, 96_000L));
        assertEquals(101_000L, ToolExecutionBudget.timeoutMs("lsp_symbols", new JsonObject(), 900_000L, 96_000L));
        assertEquals(90_000L, ToolExecutionBudget.timeoutMs("mcp_call", new JsonObject(), 900_000L, 96_000L));
        // 没有语言服务器超时信息（测试切片）时保持原有保守值。
        assertEquals(90_000L, ToolExecutionBudget.timeoutMs("lsp", new JsonObject(), 900_000L, 0L));
    }

    @Test
    void derivesBuildSizedBudgetsForMavenAndNodeShellCommands() {
        JsonObject maven = new JsonObject();
        maven.addProperty("command", "mvn -q test");
        assertEquals(305_000L, ToolExecutionBudget.timeoutMs("shell", maven));

        JsonObject npm = new JsonObject();
        npm.addProperty("command", "cd frontend&&npm install");
        assertEquals(245_000L, ToolExecutionBudget.timeoutMs("shell", npm));
    }

    @Test
    void honorsExplicitCommandTimeoutButKeepsItsSmallWatchdogMarginBounded() {
        JsonObject args = new JsonObject();
        args.addProperty("timeout_seconds", 120);
        assertEquals(125_000L, ToolExecutionBudget.timeoutMs("shell", args));

        args.addProperty("timeout_seconds", 900);
        assertEquals(605_000L, ToolExecutionBudget.timeoutMs("run_tests", args));

        JsonObject millisecondArgs = new JsonObject();
        millisecondArgs.addProperty("timeout", 1_234);
        assertEquals(6_234L, ToolExecutionBudget.timeoutMs("shell", millisecondArgs));
    }
}
