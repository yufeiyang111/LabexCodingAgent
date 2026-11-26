package com.labex.labexagent.sync;

import java.util.List;

/**
 * 一次同步下发的**内容**线格式：WSS 单帧、WSS 分片、HTTP 下载三条通道承载的都是这份字节。
 *
 * <p>为什么三条通道共用一个格式：分流只应改变"怎么传"，不应改变"传什么"。
 * 一旦按通道分叉出两种结构，daemon 就要维护两套解析，而两套解析的差异
 * 只会在某条通道的真实故障里暴露。
 *
 * <h2>游标不在本结构里</h2>
 *
 * <p>{@code nextCursor.tailUpdateTime} 的取值是"本次请求时刻 − 重叠窗口"，
 * 它<b>每次请求都在变</b>。把它放进被哈希、被物化的内容里，会让同一份内容
 * 在每次拉取时产出不同的字节，内容寻址因此完全失效——实测连点六次会产生
 * 六个 8.89 MB 的包，一秒都没复用上。
 *
 * <p>游标随响应信封一起返回（见 {@link SyncDeliveryService.Delivery}）：
 * daemon 在同一次 HTTP 响应里同时拿到包与游标，不存在原子性问题；
 * 而包本身只剩"要写哪些文件"，同一份内容恒定产出同一串字节。
 *
 * <p>字段名沿用 {@link AgentSyncFeed} 的既有契约（{@code relativePath}、
 * {@code beforeExisted}…），不在这里另起一套命名：B1 的客户端契约已经建立在
 * 这些名字上，重命名只会制造第三种叫法。
 */
public record SyncBatchPackage(String workspaceId,
                               Integer projectId,
                               long afterChangeSetId,
                               List<ChangeSet> changeSets,
                               List<FileEntry> changedFiles,
                               boolean hasMore,
                               boolean hasMoreChangedFiles) {

    /** 一个 change-set 及其当前全部文件。集合内文件必须整体应用。 */
    public record ChangeSet(long changeSetId, Long taskId, String status, String updateTime,
                            List<FileEntry> files) {
    }

    /**
     * 单个文件变更。
     *
     * <p>{@code beforeExisted}/{@code afterExisted} 由 changeType 推导，
     * 不从"内容是否为空串"猜——新增文件的 beforeContent 也是空串。
     */
    public record FileEntry(String changeId, long changeSetId, String relativePath, String changeType,
                            String status, boolean beforeExisted, boolean afterExisted,
                            boolean beforeTruncated, boolean afterTruncated,
                            String beforeContent, String afterContent, String updateTime) {
    }

    /** 由 B1 供给投影成内容包。游标被刻意排除，见类注释。 */
    public static SyncBatchPackage of(String workspaceId, Integer projectId, AgentSyncFeed feed) {
        List<ChangeSet> changeSets = feed.changeSets().stream()
                .map(changeSet -> new ChangeSet(
                        changeSet.changeSetId(),
                        changeSet.taskId(),
                        changeSet.status(),
                        changeSet.updateTime(),
                        changeSet.files().stream().map(SyncBatchPackage::fileOf).toList()))
                .toList();
        List<FileEntry> changedFiles = feed.changedFiles().stream().map(SyncBatchPackage::fileOf).toList();
        return new SyncBatchPackage(
                workspaceId,
                projectId,
                feed.nextCursor() == null || feed.nextCursor().afterChangeSetId() == null
                        ? 0L : feed.nextCursor().afterChangeSetId(),
                changeSets,
                changedFiles,
                feed.hasMore(),
                feed.hasMoreChangedFiles());
    }

    private static FileEntry fileOf(AgentSyncFeed.FileEntry entry) {
        return new FileEntry(entry.changeId(), entry.changeSetId(), entry.relativePath(),
                entry.changeType(), entry.status(), entry.beforeExisted(), entry.afterExisted(),
                entry.beforeTruncated(), entry.afterTruncated(), entry.beforeContent(),
                entry.afterContent(), entry.updateTime());
    }

    /** 包内文件总数，用于进度分母与"空包"判定。 */
    public int fileCount() {
        int total = 0;
        for (ChangeSet changeSet : changeSets) {
            total += changeSet.files().size();
        }
        return total + changedFiles.size();
    }
}
