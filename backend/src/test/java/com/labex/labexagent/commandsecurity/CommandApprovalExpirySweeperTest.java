package com.labex.labexagent.commandsecurity;

import static org.mockito.ArgumentMatchers.any;
import static org.mockito.ArgumentMatchers.eq;
import static org.mockito.Mockito.mock;
import static org.mockito.Mockito.never;
import static org.mockito.Mockito.verify;
import static org.mockito.Mockito.when;

import com.baomidou.mybatisplus.core.conditions.Wrapper;
import com.labex.entity.CommandApproval;
import com.labex.labexagent.run.AgentRunTranscriptService;
import com.labex.mapper.CommandApprovalMapper;
import java.time.LocalDateTime;
import java.util.List;
import org.junit.jupiter.api.Test;

class CommandApprovalExpirySweeperTest {

    private CommandApproval expiredPending(String approvalId) {
        CommandApproval approval = new CommandApproval();
        approval.setApprovalId(approvalId);
        approval.setTaskId(71L);
        approval.setStatus("pending");
        approval.setDisplayCommand("mvn test");
        approval.setToolCallId("tool-71");
        approval.setExpiresTime(LocalDateTime.now().minusMinutes(5));
        return approval;
    }

    private CommandApprovalExpirySweeper sweeper(CommandApprovalMapper mapper,
                                                 CommandApprovalOrchestrator orchestrator,
                                                 CommandApprovalService approvals,
                                                 AgentRunTranscriptService transcript) {
        return new CommandApprovalExpirySweeper(mapper, orchestrator, approvals, transcript);
    }

    @Test
    void expiresOverduePendingApprovalsThroughTheSameResolutionPathAsARejection() {
        CommandApprovalMapper mapper = mock(CommandApprovalMapper.class);
        CommandApproval pending = expiredPending("approval-1");
        when(mapper.selectList(any(Wrapper.class))).thenReturn(List.of(pending));
        when(mapper.update(eq(null), any(Wrapper.class))).thenReturn(1);
        CommandApprovalOrchestrator orchestrator = mock(CommandApprovalOrchestrator.class);
        CommandApprovalExpirySweeper sweeper = sweeper(mapper, orchestrator,
                mock(CommandApprovalService.class), mock(AgentRunTranscriptService.class));

        sweeper.sweepExpiredApprovals();

        verify(mapper).update(eq(null), any(Wrapper.class));
        verify(orchestrator).resolveExpired(pending);
    }

    /**
     * 已经标成 expired 但任务仍停在 waiting_approval 的记录早于收尾路径存在，只靠 TTL 扫描
     * 永远碰不到，必须由存量核对补上同一条收尾。
     */
    @Test
    void reconcilesAlreadyExpiredApprovalsThatNeverResolvedTheirToolCall() {
        CommandApprovalService approvals = mock(CommandApprovalService.class);
        CommandApproval expired = expiredPending("approval-9");
        expired.setStatus("expired");
        when(approvals.findResolvedAgentApprovalsAwaitingResume(100)).thenReturn(List.of(expired));
        AgentRunTranscriptService transcript = mock(AgentRunTranscriptService.class);
        when(transcript.hasPersistedToolResult(71L, "tool-71")).thenReturn(false);
        CommandApprovalOrchestrator orchestrator = mock(CommandApprovalOrchestrator.class);
        CommandApprovalExpirySweeper sweeper = sweeper(mock(CommandApprovalMapper.class), orchestrator,
                approvals, transcript);

        sweeper.reconcileResolvedExpiries();

        verify(orchestrator).resolveExpired(expired);
    }

    @Test
    void reconciliationSkipsExpiriesThatAlreadyHaveADurableToolResult() {
        CommandApprovalService approvals = mock(CommandApprovalService.class);
        CommandApproval expired = expiredPending("approval-10");
        expired.setStatus("expired");
        when(approvals.findResolvedAgentApprovalsAwaitingResume(100)).thenReturn(List.of(expired));
        AgentRunTranscriptService transcript = mock(AgentRunTranscriptService.class);
        when(transcript.hasPersistedToolResult(71L, "tool-71")).thenReturn(true);
        CommandApprovalOrchestrator orchestrator = mock(CommandApprovalOrchestrator.class);
        CommandApprovalExpirySweeper sweeper = sweeper(mock(CommandApprovalMapper.class), orchestrator,
                approvals, transcript);

        sweeper.reconcileResolvedExpiries();

        verify(orchestrator, never()).resolveExpired(any());
    }

    @Test
    void skipsExpiryWhenTheConditionalUpdateStopsMatching() {
        CommandApprovalMapper mapper = mock(CommandApprovalMapper.class);
        CommandApproval pending = expiredPending("approval-2");
        when(mapper.selectList(any(Wrapper.class))).thenReturn(List.of(pending));
        when(mapper.update(eq(null), any(Wrapper.class))).thenReturn(0);
        CommandApprovalOrchestrator orchestrator = mock(CommandApprovalOrchestrator.class);
        CommandApprovalExpirySweeper sweeper = sweeper(mapper, orchestrator,
                mock(CommandApprovalService.class), mock(AgentRunTranscriptService.class));

        sweeper.sweepExpiredApprovals();

        verify(mapper).update(eq(null), any(Wrapper.class));
        verify(orchestrator, never()).resolveExpired(any());
    }

    @Test
    void doesNothingWhenNoOverduePendingApprovalsExist() {
        CommandApprovalMapper mapper = mock(CommandApprovalMapper.class);
        when(mapper.selectList(any(Wrapper.class))).thenReturn(List.of());
        CommandApprovalOrchestrator orchestrator = mock(CommandApprovalOrchestrator.class);
        CommandApprovalExpirySweeper sweeper = sweeper(mapper, orchestrator,
                mock(CommandApprovalService.class), mock(AgentRunTranscriptService.class));

        sweeper.sweepExpiredApprovals();

        verify(mapper, never()).update(eq(null), any(Wrapper.class));
        verify(orchestrator, never()).resolveExpired(any());
    }
}
