package com.labex.labexagent.tool.impl;

import com.google.gson.JsonObject;
import com.labex.labexagent.run.AgentRunExecutionLeaseService;
import com.labex.labexagent.run.AgentRunPlanService;
import com.labex.labexagent.run.ExecutionFence;
import com.labex.labexagent.runtime.AgentContext;
import com.labex.labexagent.tool.AgentTool;
import com.labex.labexagent.tool.ToolDefinition;
import com.labex.labexagent.tool.ToolResult;
import com.labex.labexagent.tool.ToolSupport;
import java.util.ArrayList;
import java.util.List;
import java.util.Locale;
import java.util.Set;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import org.springframework.stereotype.Component;

@Component
public class TodoWriteTool implements AgentTool {
    private static final int MAX_ITEMS = 30;
    private static final Pattern LIST_ITEM = Pattern.compile(
            "^\\s*(?:(?:[-*+])|(?:\\d+[.)]))\\s+(?:\\[([^\\]]*)\\]\\s*)?(.*?)\\s*$");
    private static final Pattern BARE_CHECKBOX = Pattern.compile("^\\s*\\[([^\\]]*)\\]\\s*(.*?)\\s*$");
    /** bullet/checkbox 之后的剩余状态符号：✅、🔄、[in progress]、已完成 等。 */
    private static final Pattern STATUS_PREFIX = Pattern.compile(
            "^(✅|☑|✓|✔|🔄|⏳|👉|⬜|\\[[^\\]]*\\]|已完成|进行中|当前|待办)\\s*[:：]?\\s*",
            Pattern.CASE_INSENSITIVE);

    private final AgentRunPlanService planService;

    public TodoWriteTool(AgentRunPlanService planService) {
        this.planService = planService;
    }

    @Override
    public ToolDefinition definition() {
        return ToolDefinition.builder()
                .name("todo_write")
                .description("Replace the current task durable short todo list with Markdown or plain text.")
                .stringProperty("todos", "Markdown or plain text todo list", true)
                .build();
    }

    @Override
    public ToolResult execute(AgentContext context, JsonObject args) {
        String todos = ToolSupport.stringArg(args, "todos", "");
        if (todos.isBlank()) {
            return ToolResult.failed("todos is required");
        }
        List<AgentRunPlanService.PlanDraft> drafts = parse(todos);
        if (drafts.isEmpty()) {
            return ToolResult.failed("todos must contain at least one non-empty item");
        }
        if (drafts.size() > MAX_ITEMS) {
            return ToolResult.failed("todos may contain at most " + MAX_ITEMS + " items");
        }
        ExecutionFence fence = requireActiveFence(context);
        AgentRunPlanService.Projection projection = planService.replace(
                fence, context.getTaskId(), context.getExecutionEpoch(), drafts, "todo_write");
        projection.applyTo(context);
        return ToolResult.ok("Current durable todo list:\n" + context.getPlanSummary());
    }

    /** 执行者必须携带其 lease 派生 fence 才能写计划；缺失时以 typed failure fail closed。 */
    private ExecutionFence requireActiveFence(AgentContext context) {
        ExecutionFence fence = context == null ? null : context.getExecutionFence();
        if (fence == null) {
            throw new AgentRunExecutionLeaseService.StaleExecutionFenceException(
                    AgentRunExecutionLeaseService.StaleExecutionFenceException.Reason.INVALID_FENCE);
        }
        return fence;
    }

    /**
     * 模型实际写出的状态标记远不止 [x]/[ ]：[completed]、[done]、[in progress]、✅、🔄 都常见。
     * 这里把括号内与前置符号归一为 completed 布尔，标题只剥掉 bullet 与状态标记本身，
     * 绝不吃掉标题开头的字母或数字（"2FA login" 不能变成 "FA login"）。
     */
    private List<AgentRunPlanService.PlanDraft> parse(String todos) {
        List<AgentRunPlanService.PlanDraft> drafts = new ArrayList<>();
        for (String rawLine : todos.split("\\R")) {
            String line = rawLine == null ? "" : rawLine.strip();
            if (line.isBlank() || line.startsWith("#")) continue;

            boolean completed = false;
            String title = line;
            Matcher listItem = LIST_ITEM.matcher(line);
            if (listItem.matches()) {
                completed = isCompletedMarker(listItem.group(1));
                title = listItem.group(2) == null ? "" : listItem.group(2);
            } else {
                Matcher checkbox = BARE_CHECKBOX.matcher(line);
                if (checkbox.matches()) {
                    completed = isCompletedMarker(checkbox.group(1));
                    title = checkbox.group(2) == null ? "" : checkbox.group(2);
                }
            }
            Matcher prefix = STATUS_PREFIX.matcher(title);
            if (prefix.find()) {
                completed = completed || isCompletedMarker(prefix.group(1));
                title = title.substring(prefix.end());
            }
            title = title.strip();
            if (title.isBlank()) {
                title = line.replaceAll("^[\\s#\\-*+0-9.)]+", "").strip();
            }

            if (!title.isBlank()) {
                drafts.add(new AgentRunPlanService.PlanDraft(title, "", completed));
                if (drafts.size() > MAX_ITEMS) return drafts;
            }
        }
        return List.copyOf(drafts);
    }

    /** 括号内或前置符号 → 是否已完成；空、pending、todo、in progress 等一律视为未完成。 */
    private static boolean isCompletedMarker(String marker) {
        if (marker == null) return false;
        String normalized = marker.strip().toLowerCase(Locale.ROOT)
                .replaceAll("[\\[\\]]", "").replaceAll("[_\\-]+", " ").replaceAll("\\s+", " ").strip();
        return COMPLETED_MARKERS.contains(normalized);
    }

    private static final Set<String> COMPLETED_MARKERS = Set.of(
            "x", "✓", "✔", "✅", "☑", "done", "completed", "complete", "finished", "ok", "yes", "true");
}
