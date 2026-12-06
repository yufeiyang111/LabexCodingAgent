package com.labex.labexagent.sync;

import com.baomidou.mybatisplus.core.conditions.query.QueryWrapper;
import com.baomidou.mybatisplus.core.conditions.update.LambdaUpdateWrapper;
import com.labex.entity.AgentChangeSet;
import com.labex.entity.AgentDevice;
import com.labex.entity.AgentDeviceSyncCursor;
import com.labex.entity.AgentProjectSyncSetting;
import com.labex.entity.StudentProject;
import com.labex.labexagent.device.AgentDeviceService;
import com.labex.labexagent.device.DeviceSessionRegistry;
import com.labex.mapper.AgentChangeSetMapper;
import com.labex.mapper.AgentDeviceSyncCursorMapper;
import com.labex.mapper.AgentProjectSyncSettingMapper;
import com.labex.service.StudentProjectService;
import java.time.LocalDateTime;
import java.util.Comparator;
import java.util.List;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.dao.DuplicateKeyException;
import org.springframework.stereotype.Service;

/**
 * workspace 与设备游标的唯一读写入口（FR-T-03、FR-T-09）。
 *
 * <p>这个类回答三个问题，而它们必须由同一处回答：
 * <ol>
 *   <li>{@code workspaceId} 是不是当前用户的？（越权判定）</li>
 *   <li>这个 workspace 该投给哪台设备？（活跃设备解析）</li>
 *   <li>这台设备同步到哪了？（游标，含云端最新游标）</li>
 * </ol>
 *
 * <h2>为什么活跃设备要从游标表里认</h2>
 *
 * <p>FR-T-09 要求"同一 workspace 仅一台活跃设备"。判断"哪台"不能靠设备列表的
 * 排列顺序——用户换一台机器同步一次之后，那台就该接管这个 workspace。
 * {@code t_agent_device_sync_cursor} 的每一行正是"这台设备同步过这个 workspace"，
 * 所以最近写入的那一行就是活跃设备，不需要另立一张绑定表。
 *
 * <p>从未同步过的 workspace 没有行，此时退化为：唯一 active 设备，
 * 或最近确认的那台。这个退化是必要的——第一次同步本来就没有历史可依。
 */
@Service
public class SyncWorkspaceService {

    private static final Logger log = LoggerFactory.getLogger(SyncWorkspaceService.class);

    /** 游标快照。{@code appliedCursor} 为 null 表示这台设备从未同步过这个 workspace。 */
    public record CursorState(String deviceId, Integer projectId, long appliedCursor,
                              LocalDateTime lastPullAt, LocalDateTime lastApplyAt,
                              int conflictCount, LocalDateTime updatedAt) {
    }

    private final StudentProjectService projectService;
    private final AgentDeviceService deviceService;
    private final AgentDeviceSyncCursorMapper cursorMapper;
    private final AgentChangeSetMapper changeSetMapper;
    private final DeviceSessionRegistry sessionRegistry;
    private final AgentProjectSyncSettingMapper settingMapper;

    public SyncWorkspaceService(StudentProjectService projectService,
                                AgentDeviceService deviceService,
                                AgentDeviceSyncCursorMapper cursorMapper,
                                AgentChangeSetMapper changeSetMapper,
                                DeviceSessionRegistry sessionRegistry) {
        this(projectService, deviceService, cursorMapper, changeSetMapper, sessionRegistry, null);
    }

    /**
     * @param settingMapper 项目级同步设置（含显式目标设备）。可为 null：纯解析场景
     *                      （测试、无设置上下文的调用）下退化为"未指定设备"。
     */
    @Autowired
    public SyncWorkspaceService(StudentProjectService projectService,
                                AgentDeviceService deviceService,
                                AgentDeviceSyncCursorMapper cursorMapper,
                                AgentChangeSetMapper changeSetMapper,
                                DeviceSessionRegistry sessionRegistry,
                                AgentProjectSyncSettingMapper settingMapper) {
        this.projectService = projectService;
        this.deviceService = deviceService;
        this.cursorMapper = cursorMapper;
        this.changeSetMapper = changeSetMapper;
        this.sessionRegistry = sessionRegistry;
        this.settingMapper = settingMapper;
    }

    /**
     * 校验 workspace 归属。
     *
     * <p>{@code workspaceId} 当前就是 projectId（本仓库里 workspace 与 project 一一对应）。
     * 单独留这个入口而不是让 Controller 直接解析 int：越权判定只能有一处，
     * 散到三个 Controller 里迟早有一处只做了 parse 没做归属校验。
     */
    public int requireOwnedProject(Integer userId, String workspaceId) {
        if (userId == null) {
            throw new IllegalArgumentException("未登录");
        }
        int projectId;
        try {
            projectId = Integer.parseInt(workspaceId == null ? "" : workspaceId.trim());
        } catch (NumberFormatException e) {
            throw new IllegalArgumentException("workspace 标识不合法：" + workspaceId);
        }
        StudentProject project = projectService.getOwnedProject(userId, projectId);
        if (project == null) {
            throw new IllegalArgumentException("workspace 不存在或无权访问");
        }
        return projectId;
    }

    /**
     * 解析该 workspace 的目标设备（FR-T-09）。
     *
     * <p>优先级：
     * <ol>
     *   <li>在线且同步过这个 workspace 的 active 设备里最近的那台（"粘住"用户实际用的机器）；</li>
     *   <li>其它在线 active 设备（多台在线时取最近绑定的）；</li>
     *   <li>没有在线设备时：取**最近绑定**的 active 设备，走排队（FR-T-05）。</li>
     * </ol>
     *
     * <p><b>为什么"零在线"时不按游标行选</b>：游标行是"这台设备同步过这个项目"，
     * 它不会因为设备报废或换机而消失。按它选的话，一台早已不再使用的旧设备会
     * 永久占住这个 workspace——用户在新机器上点同步，通知投给旧机器、
     * 界面显示"已排队"，而没有任何线索指出"投给了另一台机器"。实测踩到过一次。
     *
     * <p>代价是：多设备都在线时，本轮规则会倾向"最近绑定的那台"，
     * 而不是用户在这个项目上一直用的那台——所以第 1 条把"有游标行的在线设备"
     * 排在前面。真正的显式切换属于设备管理 UI（D5），那时这里改成读用户选择。
     */
    public AgentDevice resolveTargetDevice(Integer userId, int projectId) {
        List<AgentDevice> active = deviceService.listByUser(userId).stream()
                .filter(device -> AgentDeviceService.STATUS_ACTIVE.equals(device.getStatus()))
                .toList();
        if (active.isEmpty()) {
            throw new IllegalArgumentException("没有已确认的设备。请先在网页「设备管理」确认添加一台设备");
        }

        // 用户显式选择优先于一切自动启发式（FR-T-09「切换活跃设备需显式操作」）。
        // 选择指向已吊销/未确认的设备时视为陈旧选择：忽略它并回落自动解析，
        // 否则用户会看到"同步到哪里都不对"且无法自愈。
        AgentDevice explicit = explicitTarget(projectId, active);
        if (explicit != null) {
            if (!isOnline(explicit.getDeviceId())) {
                // 按 FR-T-09：明确选定的设备离线时排队给它，不静默改投其它在线设备。
                log.info("SYNC_TARGET_DEVICE_EXPLICIT_OFFLINE_QUEUE projectId={} deviceId={}",
                        projectId, explicit.getDeviceId());
            }
            return explicit;
        }

        List<AgentDevice> online = active.stream()
                .filter(device -> sessionRegistry.isOnline(device.getDeviceId()))
                .toList();
        List<AgentDeviceSyncCursor> rows = cursorMapper.selectList(
                new QueryWrapper<AgentDeviceSyncCursor>().eq("project_id", projectId));

        AgentDevice sticky = latestOf(rows, online);
        if (sticky != null) {
            if (online.size() > 1) {
                log.info("SYNC_TARGET_DEVICE_STICKY projectId={} deviceId={} onlineCount={}",
                        projectId, sticky.getDeviceId(), online.size());
            }
            return sticky;
        }
        if (!online.isEmpty()) {
            AgentDevice chosen = online.get(0);
            if (online.size() > 1) {
                log.info("SYNC_TARGET_DEVICE_ONLINE_UNBOUND projectId={} deviceId={} onlineCount={} selection=implicit_newest_bound",
                        projectId, chosen.getDeviceId(), online.size());
            } else {
                log.info("SYNC_TARGET_DEVICE_ONLINE_UNBOUND projectId={} deviceId={} onlineCount={}",
                        projectId, chosen.getDeviceId(), online.size());
            }
            return chosen;
        }
        // 零在线：用户刚确认的那台最可能是"他现在想用的机器"。
        AgentDevice newest = active.get(0);
        log.info("SYNC_TARGET_DEVICE_OFFLINE_QUEUE projectId={} deviceId={} activeCount={}",
                projectId, newest.getDeviceId(), active.size());
        return newest;
    }

    /** 候选设备里游标行最新的一台；没有历史时返回 null。 */
    private AgentDevice latestOf(List<AgentDeviceSyncCursor> rows, List<AgentDevice> candidates) {
        if (candidates.isEmpty()) {
            return null;
        }
        return rows.stream()
                .filter(row -> candidates.stream()
                        .anyMatch(device -> device.getDeviceId().equals(row.getDeviceId())))
                .max(Comparator.comparing(SyncWorkspaceService::rowWatermark))
                .flatMap(latest -> candidates.stream()
                        .filter(device -> device.getDeviceId().equals(latest.getDeviceId()))
                        .findFirst())
                .orElse(null);
    }

    /**
     * 读取用户为该 workspace 显式指定的目标设备；未指定或指向非 active 设备时返回 null。
     *
     * <p>设置行缺失（从未改过档位/设备）是正常状态，不是错误——第一次同步本来就没有选择。
     */
    private AgentDevice explicitTarget(int projectId, List<AgentDevice> active) {
        if (settingMapper == null) {
            return null;
        }
        AgentProjectSyncSetting row = settingMapper.selectById(projectId);
        if (row == null) {
            return null;
        }
        String targetDeviceId = row.getTargetDeviceId();
        if (targetDeviceId == null || targetDeviceId.isBlank()) {
            return null;
        }
        AgentDevice matched = active.stream()
                .filter(device -> targetDeviceId.equals(device.getDeviceId()))
                .findFirst()
                .orElse(null);
        if (matched == null) {
            log.info("SYNC_TARGET_DEVICE_EXPLICIT_STALE projectId={} staleDeviceId={}",
                    projectId, targetDeviceId);
        }
        return matched;
    }

    /** 该 workspace 云端最新游标（= 最大 change_set_id）。没有变更时为 0。 */
    public long latestCursor(Integer userId, int projectId) {
        List<Object> values = changeSetMapper.selectObjs(new QueryWrapper<AgentChangeSet>()
                .select("MAX(change_set_id)")
                .eq("student_id", userId)
                .eq("project_id", projectId));
        if (values.isEmpty() || values.get(0) == null) {
            return 0L;
        }
        return ((Number) values.get(0)).longValue();
    }

    /** 设备游标之后还有多少个 change-set。用于 {@code sync.notify.changeset_count}。 */
    public long countAfter(Integer userId, int projectId, long appliedCursor) {
        Long count = changeSetMapper.selectCount(new QueryWrapper<AgentChangeSet>()
                .eq("student_id", userId)
                .eq("project_id", projectId)
                .gt("change_set_id", Math.max(0L, appliedCursor)));
        return count == null ? 0L : count;
    }

    /** 某设备在某 workspace 上的游标；从未同步过时返回 null。 */
    public CursorState cursorOf(String deviceId, int projectId) {
        AgentDeviceSyncCursor row = selectRow(deviceId, projectId);
        if (row == null) {
            return null;
        }
        return new CursorState(row.getDeviceId(), row.getProjectId(),
                row.getAppliedCursor() == null ? 0L : row.getAppliedCursor(),
                row.getLastPullAt(), row.getLastApplyAt(),
                row.getConflictCount() == null ? 0 : row.getConflictCount(),
                row.getUpdatedAt());
    }

    /**
     * 记录"这台设备开始了这个 workspace 的同步"。
     *
     * <p>它同时承担"建立绑定"：第一次触发时行还不存在，必须先有行，
     * 下一次触发才能按 {@link #resolveTargetDevice} 认出同一台设备。
     */
    public void markPulled(String deviceId, int projectId) {
        LocalDateTime now = LocalDateTime.now();
        upsert(deviceId, projectId, wrapper -> wrapper.set(AgentDeviceSyncCursor::getLastPullAt, now)
                .set(AgentDeviceSyncCursor::getUpdatedAt, now), () -> {
            AgentDeviceSyncCursor row = new AgentDeviceSyncCursor();
            row.setDeviceId(deviceId);
            row.setProjectId(projectId);
            row.setAppliedCursor(0L);
            row.setConflictCount(0);
            row.setLastPullAt(now);
            row.setUpdatedAt(now);
            return row;
        });
    }

    /**
     * 记录设备已应用的游标（{@code sync.applied}）。
     *
     * <p>游标只增不减：重复投递旧值（重连重发）不得让进度倒退，
     * 否则网页会显示"已经同步完的内容又变回待同步"。
     */
    public void recordApplied(String deviceId, int projectId, long appliedCursor, int conflicts) {
        LocalDateTime now = LocalDateTime.now();
        upsert(deviceId, projectId, wrapper -> wrapper
                .set(AgentDeviceSyncCursor::getLastApplyAt, now)
                .set(AgentDeviceSyncCursor::getUpdatedAt, now)
                .setSql("applied_cursor = GREATEST(applied_cursor, " + Math.max(0L, appliedCursor) + ")")
                .setSql("conflict_count = conflict_count + " + Math.max(0, conflicts)), () -> {
            AgentDeviceSyncCursor row = new AgentDeviceSyncCursor();
            row.setDeviceId(deviceId);
            row.setProjectId(projectId);
            row.setAppliedCursor(Math.max(0L, appliedCursor));
            row.setConflictCount(Math.max(0, conflicts));
            row.setLastApplyAt(now);
            row.setUpdatedAt(now);
            return row;
        });
    }

    /** 设备是否在线。放在这里是为了让状态端点只依赖本服务，不必再注入连接表。 */
    public boolean isOnline(String deviceId) {
        return sessionRegistry.isOnline(deviceId);
    }

    /** 按 deviceId 查设备。业务消息处理要用它拿到归属用户。 */
    public AgentDevice findDevice(String deviceId) {
        return deviceService.findByDeviceId(deviceId);
    }

    private AgentDeviceSyncCursor selectRow(String deviceId, int projectId) {
        if (deviceId == null || deviceId.isBlank()) {
            return null;
        }
        return cursorMapper.selectOne(new QueryWrapper<AgentDeviceSyncCursor>()
                .eq("device_id", deviceId)
                .eq("project_id", projectId));
    }

    /**
     * 先更新、无行则插入、插入撞主键再更新。
     *
     * <p>不用 {@code INSERT ... ON DUPLICATE KEY UPDATE}：MyBatis-Plus 的
     * {@code BaseMapper} 没有该方法，为它写一个 XML 语句会让这张表的写入
     * 出现两套 SQL（一套注解、一套补丁），而这张表的语义只有"累加"这一点。
     */
    private void upsert(String deviceId, int projectId,
                        java.util.function.UnaryOperator<LambdaUpdateWrapper<AgentDeviceSyncCursor>> updates,
                        java.util.function.Supplier<AgentDeviceSyncCursor> factory) {
        if (updateRow(deviceId, projectId, updates) > 0) {
            return;
        }
        try {
            cursorMapper.insert(factory.get());
        } catch (DuplicateKeyException raced) {
            // 并发触发同一 workspace：另一条路径刚插入，补一次更新即可。
            updateRow(deviceId, projectId, updates);
        }
    }

    private int updateRow(String deviceId, int projectId,
                          java.util.function.UnaryOperator<LambdaUpdateWrapper<AgentDeviceSyncCursor>> updates) {
        LambdaUpdateWrapper<AgentDeviceSyncCursor> wrapper = new LambdaUpdateWrapper<AgentDeviceSyncCursor>()
                .eq(AgentDeviceSyncCursor::getDeviceId, deviceId)
                .eq(AgentDeviceSyncCursor::getProjectId, projectId);
        return cursorMapper.update(null, updates.apply(wrapper));
    }

    private static LocalDateTime rowWatermark(AgentDeviceSyncCursor row) {
        LocalDateTime apply = row.getLastApplyAt();
        LocalDateTime pull = row.getLastPullAt();
        if (apply == null) {
            return pull == null ? LocalDateTime.MIN : pull;
        }
        if (pull == null) {
            return apply;
        }
        return apply.isAfter(pull) ? apply : pull;
    }
}
