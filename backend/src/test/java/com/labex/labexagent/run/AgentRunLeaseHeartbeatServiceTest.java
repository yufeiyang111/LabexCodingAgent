package com.labex.labexagent.run;

import static org.mockito.Mockito.doReturn;
import static org.mockito.Mockito.mock;
import static org.mockito.Mockito.never;
import static org.mockito.Mockito.times;
import static org.mockito.Mockito.verify;
import static org.mockito.Mockito.when;

import com.labex.labexagent.runtime.AgentCancellationRegistry;
import java.time.LocalDateTime;
import org.junit.jupiter.api.Test;
import org.springframework.dao.CannotAcquireLockException;
import org.springframework.transaction.CannotCreateTransactionException;
import org.springframework.transaction.TransactionSystemException;

class AgentRunLeaseHeartbeatServiceTest {
    @Test
    void transientDatabaseLockIsRetriedWithinTheSameHeartbeatTick() {
        AgentRunExecutionLeaseService leaseService = mock(AgentRunExecutionLeaseService.class);
        AgentCancellationRegistry cancellationRegistry = mock(AgentCancellationRegistry.class);
        AgentRunExecutionLeaseService.ExecutionLease lease = lease(91L);
        when(leaseService.renew(lease))
                .thenThrow(new CannotAcquireLockException("temporary lock"))
                .thenReturn(true);
        AgentRunLeaseHeartbeatService heartbeat = heartbeat(leaseService, cancellationRegistry);
        heartbeat.track(lease, "session-91");

        heartbeat.heartbeatScheduled();

        verify(leaseService, times(2)).renew(lease);
        verify(cancellationRegistry, never()).cancel("session-91");
    }

    @Test
    void transactionRollbackFailureIsRetriedWithinTheSameHeartbeatTick() {
        AgentRunExecutionLeaseService leaseService = mock(AgentRunExecutionLeaseService.class);
        AgentCancellationRegistry cancellationRegistry = mock(AgentCancellationRegistry.class);
        AgentRunExecutionLeaseService.ExecutionLease lease = lease(93L);
        when(leaseService.renew(lease))
                .thenThrow(new TransactionSystemException("rollback failed",
                        new CannotAcquireLockException("temporary lock")))
                .thenReturn(true);
        AgentRunLeaseHeartbeatService heartbeat = heartbeat(leaseService, cancellationRegistry);
        heartbeat.track(lease, "session-93");

        heartbeat.heartbeatScheduled();

        verify(leaseService, times(2)).renew(lease);
        verify(cancellationRegistry, never()).cancel("session-93");
    }

    @Test
    void connectionAcquisitionFailureWithoutSqlCauseIsRetriedInsteadOfDroppingTheLease() {
        AgentRunExecutionLeaseService leaseService = mock(AgentRunExecutionLeaseService.class);
        AgentCancellationRegistry cancellationRegistry = mock(AgentCancellationRegistry.class);
        AgentRunExecutionLeaseService.ExecutionLease lease = lease(95L);
        when(leaseService.renew(lease))
                .thenThrow(new CannotCreateTransactionException("Could not open JDBC Connection for transaction"))
                .thenReturn(true);
        AgentRunLeaseHeartbeatService heartbeat = heartbeat(leaseService, cancellationRegistry);
        heartbeat.track(lease, "session-95");

        heartbeat.heartbeatScheduled();

        verify(leaseService, times(2)).renew(lease);
        verify(cancellationRegistry, never()).cancel("session-95");
    }

    @Test
    void exhaustedTransientRetriesKeepTheLeaseTrackedForTheNextTick() {
        AgentRunExecutionLeaseService leaseService = mock(AgentRunExecutionLeaseService.class);
        AgentCancellationRegistry cancellationRegistry = mock(AgentCancellationRegistry.class);
        AgentRunExecutionLeaseService.ExecutionLease lease = lease(97L);
        when(leaseService.renew(lease))
                .thenThrow(new CannotAcquireLockException("temporary lock"));
        AgentRunLeaseHeartbeatService heartbeat = heartbeat(leaseService, cancellationRegistry);
        heartbeat.track(lease, "session-97");

        heartbeat.heartbeatScheduled();
        doReturn(true).when(leaseService).renew(lease);
        heartbeat.heartbeatScheduled();

        verify(leaseService, times(4)).renew(lease);
        verify(cancellationRegistry, never()).cancel("session-97");
    }

    @Test
    void rejectedRenewalDropsTheLeaseWithoutRetrying() {
        AgentRunExecutionLeaseService leaseService = mock(AgentRunExecutionLeaseService.class);
        AgentCancellationRegistry cancellationRegistry = mock(AgentCancellationRegistry.class);
        AgentRunExecutionLeaseService.ExecutionLease lease = lease(99L);
        when(leaseService.renew(lease)).thenReturn(false);
        AgentRunLeaseHeartbeatService heartbeat = heartbeat(leaseService, cancellationRegistry);
        heartbeat.track(lease, "session-99");

        heartbeat.heartbeatScheduled();

        verify(leaseService, times(1)).renew(lease);
        verify(cancellationRegistry).cancel("session-99");
    }

    @Test
    void nonTransientRenewalFailureDropsTheLeaseWithoutRetrying() {
        AgentRunExecutionLeaseService leaseService = mock(AgentRunExecutionLeaseService.class);
        AgentCancellationRegistry cancellationRegistry = mock(AgentCancellationRegistry.class);
        AgentRunExecutionLeaseService.ExecutionLease lease = lease(101L);
        when(leaseService.renew(lease)).thenThrow(new IllegalStateException("owner mismatch"));
        AgentRunLeaseHeartbeatService heartbeat = heartbeat(leaseService, cancellationRegistry);
        heartbeat.track(lease, "session-101");

        heartbeat.heartbeatScheduled();

        verify(leaseService, times(1)).renew(lease);
        verify(cancellationRegistry).cancel("session-101");
    }

    private static AgentRunExecutionLeaseService.ExecutionLease lease(long taskId) {
        return new AgentRunExecutionLeaseService.ExecutionLease(
                taskId, "owner", 4L, LocalDateTime.now().plusSeconds(30));
    }

    private static AgentRunLeaseHeartbeatService heartbeat(AgentRunExecutionLeaseService leaseService,
                                                            AgentCancellationRegistry cancellationRegistry) {
        return new AgentRunLeaseHeartbeatService(leaseService, cancellationRegistry, 3, 0L);
    }
}
