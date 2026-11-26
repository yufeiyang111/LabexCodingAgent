package com.labex.labexagent.commandsecurity;

import com.baomidou.mybatisplus.core.conditions.query.QueryWrapper;
import com.baomidou.mybatisplus.core.conditions.update.UpdateWrapper;
import com.labex.entity.CommandApproval;
import com.labex.labexagent.run.AgentRunTranscriptService;
import com.labex.mapper.CommandApprovalMapper;
import java.time.LocalDateTime;
import java.util.List;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.scheduling.annotation.Scheduled;
import org.springframework.stereotype.Service;

/**
 * Periodically expires pending command approvals whose TTL has passed, so a task stuck in
 * waiting_approval is never left hanging forever when the user never decides.
 *
 * <p>过期必须走与拒绝相同的收尾路径：{@link CommandApprovalOrchestrator#resolveExpired} 会补写
 * 未执行命令的 tool result 再续跑任务。只把 approval 交给 resume scheduler 会让任务永久停在
 * waiting_approval——resume 的前置条件是 tool result 已持久化，而过期路径不产生它。
 *
 * <p>{@link #reconcileResolvedExpiries} 负责已经标成 expired 但任务仍在等待的存量：这类记录
 * 早于收尾路径存在，或产生于进程重启期间的漏扫，只靠 TTL 扫描永远不会再碰到它们。
 */
@Service
public class CommandApprovalExpirySweeper {
    private static final Logger log = LoggerFactory.getLogger(CommandApprovalExpirySweeper.class);
    private static final int BATCH_SIZE = 100;

    private final CommandApprovalMapper approvalMapper;
    private final CommandApprovalOrchestrator approvalOrchestrator;
    private final CommandApprovalService approvalService;
    private final AgentRunTranscriptService transcriptService;

    public CommandApprovalExpirySweeper(CommandApprovalMapper approvalMapper,
                                        CommandApprovalOrchestrator approvalOrchestrator,
                                        CommandApprovalService approvalService,
                                        AgentRunTranscriptService transcriptService) {
        this.approvalMapper = approvalMapper;
        this.approvalOrchestrator = approvalOrchestrator;
        this.approvalService = approvalService;
        this.transcriptService = transcriptService;
    }

    @Scheduled(fixedDelayString = "${labex-agent.command-approval.expiry-sweep-interval-ms:30000}")
    public void sweepExpiredApprovals() {
        List<CommandApproval> expired = approvalMapper.selectList(new QueryWrapper<CommandApproval>()
                .eq("status", "pending")
                .lt("expires_time", LocalDateTime.now())
                .orderByAsc("expires_time")
                .last("LIMIT " + BATCH_SIZE));
        if (expired == null || expired.isEmpty()) {
            return;
        }
        for (CommandApproval approval : expired) {
            expire(approval);
        }
    }

    @Scheduled(fixedDelayString = "${labex-agent.command-approval.expiry-sweep-interval-ms:30000}")
    public void reconcileResolvedExpiries() {
        if (approvalService == null || transcriptService == null) {
            return;
        }
        List<CommandApproval> resolved = approvalService.findResolvedAgentApprovalsAwaitingResume(BATCH_SIZE);
        if (resolved == null || resolved.isEmpty()) {
            return;
        }
        for (CommandApproval approval : resolved) {
            if (!"expired".equals(approval.getStatus())) {
                continue;
            }
            try {
                if (transcriptService.hasPersistedToolResult(approval.getTaskId(), approval.getToolCallId())) {
                    continue;
                }
                log.info("COMMAND_APPROVAL_EXPIRY_RECONCILED approvalId={} taskId={}",
                        approval.getApprovalId(), approval.getTaskId());
                approvalOrchestrator.resolveExpired(approval);
            } catch (RuntimeException failure) {
                log.warn("COMMAND_APPROVAL_EXPIRY_RECONCILE_FAILED approvalId={} taskId={} reason={}",
                        approval.getApprovalId(), approval.getTaskId(), failure.getMessage());
            }
        }
    }

    private void expire(CommandApproval approval) {
        if (approval == null || approval.getApprovalId() == null) {
            return;
        }
        try {
            LocalDateTime now = LocalDateTime.now();
            int updated = approvalMapper.update(null, new UpdateWrapper<CommandApproval>()
                    .eq("approval_id", approval.getApprovalId())
                    .eq("status", "pending")
                    .le("expires_time", now)
                    .set("status", "expired")
                    .set("update_time", now));
            if (updated != 1) {
                return;
            }
            approval.setStatus("expired");
            approval.setUpdateTime(now);
            log.info("COMMAND_APPROVAL_EXPIRED approvalId={} taskId={} displayCommand={}",
                    approval.getApprovalId(), approval.getTaskId(), approval.getDisplayCommand());
            approvalOrchestrator.resolveExpired(approval);
        } catch (RuntimeException failure) {
            log.warn("COMMAND_APPROVAL_EXPIRY_FAILED approvalId={} taskId={} reason={}",
                    approval.getApprovalId(), approval.getTaskId(), failure.getMessage());
        }
    }
}
