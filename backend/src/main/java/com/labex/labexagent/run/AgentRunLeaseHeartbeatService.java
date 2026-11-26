package com.labex.labexagent.run;

import com.labex.labexagent.runtime.AgentCancellationRegistry;
import java.sql.SQLException;
import java.util.Map;
import java.util.concurrent.ConcurrentHashMap;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.dao.DataAccessException;
import org.springframework.dao.TransientDataAccessException;
import org.springframework.scheduling.annotation.Scheduled;
import org.springframework.stereotype.Service;
import org.springframework.transaction.CannotCreateTransactionException;
import org.springframework.transaction.TransactionSystemException;

/**
 * Renews active execution leases and cancels a local run if it loses its fencing token.
 *
 * <p>瞬态数据库故障只放弃"这一拍"，不放弃租约：续租在同一拍内有界重试，重试用尽后保留跟踪、
 * 交给下一拍。只有续租被权威拒绝（owner/epoch 不符或租约已过期）或出现不可恢复异常时，
 * 才取消本地执行。重试预算（次数 × 借连接等待 + 间隔）必须留在租约时长内，
 * 借连接等待由 application.yml 的 hikari.connection-timeout 约束。</p>
 */
@Service
public class AgentRunLeaseHeartbeatService {
    private static final Logger log = LoggerFactory.getLogger(AgentRunLeaseHeartbeatService.class);
    private final AgentRunExecutionLeaseService leaseService;
    private final AgentCancellationRegistry cancellationRegistry;
    private final Map<Long, TrackedLease> active = new ConcurrentHashMap<>();
    private final int transientRenewAttempts;
    private final long transientRetryPauseMs;

    @Autowired
    public AgentRunLeaseHeartbeatService(AgentRunExecutionLeaseService leaseService,
                                         AgentCancellationRegistry cancellationRegistry,
                                         @Value("${labex-agent.execution-heartbeat-retry-attempts:3}") int transientRenewAttempts,
                                         @Value("${labex-agent.execution-heartbeat-retry-pause-ms:1000}") long transientRetryPauseMs) {
        this.leaseService = leaseService;
        this.cancellationRegistry = cancellationRegistry;
        this.transientRenewAttempts = Math.max(1, transientRenewAttempts);
        this.transientRetryPauseMs = Math.max(0L, transientRetryPauseMs);
    }

    public void track(AgentRunExecutionLeaseService.ExecutionLease lease, String sessionId) {
        if (lease != null && sessionId != null && !sessionId.isBlank()) {
            active.put(lease.taskId(), new TrackedLease(lease, sessionId));
        }
    }

    public void untrack(AgentRunExecutionLeaseService.ExecutionLease lease) {
        if (lease != null) {
            active.remove(lease.taskId(), new TrackedLease(lease, ""));
            active.remove(lease.taskId());
        }
    }

    @Scheduled(fixedDelayString = "${labex-agent.execution-heartbeat-interval-ms:10000}")
    public void heartbeatScheduled() {
        for (TrackedLease tracked : active.values()) {
            if (!renewUntilDecided(tracked)) {
                continue;
            }
            if (active.remove(tracked.lease().taskId(), tracked)) {
                log.warn("Agent run lost execution lease taskId={} epoch={}",
                        tracked.lease().taskId(), tracked.lease().epoch());
                cancellationRegistry.cancel(tracked.sessionId());
            }
        }
    }

    /** @return true 表示租约已确定丢失（续租被拒或不可恢复异常），调用方必须本地取消。 */
    private boolean renewUntilDecided(TrackedLease tracked) {
        RuntimeException lastTransient = null;
        for (int attempt = 1; attempt <= transientRenewAttempts; attempt++) {
            if (attempt > 1 && !pause()) {
                return false;
            }
            try {
                return !leaseService.renew(tracked.lease());
            } catch (RuntimeException failure) {
                if (!isRetryableFailure(failure)) {
                    log.error("Agent run lease heartbeat failed unexpectedly taskId={} epoch={}",
                            tracked.lease().taskId(), tracked.lease().epoch(), failure);
                    return true;
                }
                lastTransient = failure;
                log.warn("Agent run lease heartbeat transient failure taskId={} epoch={} attempt={}/{} reason={}",
                        tracked.lease().taskId(), tracked.lease().epoch(), attempt, transientRenewAttempts,
                        failure.getMessage());
            }
        }
        log.warn("Agent run lease heartbeat will retry after transient database failure taskId={} epoch={} reason={}",
                tracked.lease().taskId(), tracked.lease().epoch(),
                lastTransient == null ? "" : lastTransient.getMessage());
        return false;
    }

    private boolean pause() {
        if (transientRetryPauseMs <= 0L) {
            return true;
        }
        try {
            Thread.sleep(transientRetryPauseMs);
            return true;
        } catch (InterruptedException interrupted) {
            Thread.currentThread().interrupt();
            return false;
        }
    }

    private boolean isRetryableFailure(Throwable failure) {
        Throwable current = failure;
        while (current != null) {
            if (current instanceof DataAccessException || current instanceof TransientDataAccessException
                    || current instanceof TransactionSystemException
                    || current instanceof CannotCreateTransactionException
                    || current instanceof SQLException) {
                return true;
            }
            current = current.getCause();
        }
        return false;
    }

    private record TrackedLease(AgentRunExecutionLeaseService.ExecutionLease lease, String sessionId) {
    }
}
