package com.labex.labexagent.run;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.util.ArrayList;
import java.util.List;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicBoolean;
import org.junit.jupiter.api.Test;

class SubagentDispatchThrottleTest {

    @Test
    void queuesDispatchesBeyondTheParallelLimitUntilAnEarlierChildFinishes() throws Exception {
        AgentSubagentProperties properties = new AgentSubagentProperties();
        properties.setMaxParallel(2);
        SubagentDispatchThrottle throttle = new SubagentDispatchThrottle(properties);

        throttle.acquire(71L, "child-1");
        throttle.acquire(71L, "child-2");

        List<String> order = new ArrayList<>();
        CountDownLatch started = new CountDownLatch(1);
        Thread third = new Thread(() -> {
            started.countDown();
            throttle.acquire(71L, "child-3");
            synchronized (order) {
                order.add("child-3");
            }
        });
        third.setDaemon(true);
        third.start();
        assertTrue(started.await(5, TimeUnit.SECONDS));
        Thread.sleep(100);
        assertTrue(third.isAlive(), "the third dispatch must queue while both slots are taken");

        throttle.release(71L);
        third.join(5_000);
        assertEquals(List.of("child-3"), order);
    }

    @Test
    void interruptedWaitersFailFastAndLaterSlotsStillWork() throws Exception {
        AgentSubagentProperties properties = new AgentSubagentProperties();
        properties.setMaxParallel(1);
        SubagentDispatchThrottle throttle = new SubagentDispatchThrottle(properties);
        throttle.acquire(71L, "child-1");

        AtomicBoolean interrupted = new AtomicBoolean();
        Thread waiter = new Thread(() -> {
            assertThrows(IllegalStateException.class, () -> throttle.acquire(71L, "child-2"));
            interrupted.set(Thread.currentThread().isInterrupted());
        });
        waiter.setDaemon(true);
        waiter.start();
        Thread.sleep(100);
        waiter.interrupt();
        waiter.join(5_000);
        assertFalse(waiter.isAlive(), "interrupted waiter must finish");
        assertTrue(interrupted.get(), "interrupted flag must remain set after fail-fast acquire");

        throttle.release(71L);
        // 被打断的等待不占槽：释放一个后下一次派发立即可行。
        throttle.acquire(71L, "child-3");
    }

    @Test
    void acquisitionFailureBeforeRowCreationReleasesTheSlotImmediately() {
        AgentSubagentProperties properties = new AgentSubagentProperties();
        properties.setMaxParallel(1);
        SubagentDispatchThrottle throttle = new SubagentDispatchThrottle(properties);
        throttle.acquire(71L, "child-1");

        Thread waiter = new Thread(() -> {
            Thread.currentThread().interrupt();
            assertThrows(IllegalStateException.class, () -> throttle.acquire(71L, "child-2"));
        });
        waiter.setDaemon(true);
        waiter.start();
        assertDoesNotWait(waiter);
        throttle.release(71L);
        throttle.acquire(71L, "child-3");
    }

    private static void assertDoesNotWait(Thread thread) {
        try {
            thread.join(5_000);
        } catch (InterruptedException interrupted) {
            Thread.currentThread().interrupt();
        }
        org.junit.jupiter.api.Assertions.assertFalse(thread.isAlive(), "waiter must finish");
    }
}
