package com.labex.labexagent.sync;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.mockito.ArgumentMatchers.any;
import static org.mockito.Mockito.mock;
import static org.mockito.Mockito.when;

import com.labex.entity.AgentDevice;
import com.labex.entity.AgentProjectSyncSetting;
import com.labex.entity.StudentProject;
import com.labex.labexagent.device.AgentDeviceService;
import com.labex.labexagent.device.DevicePendingNotifier;
import com.labex.labexagent.device.DeviceSessionRegistry;
import com.labex.mapper.AgentChangeSetMapper;
import com.labex.mapper.AgentDeviceSyncCursorMapper;
import com.labex.mapper.AgentProjectSyncSettingMapper;
import com.labex.service.StudentProjectService;
import java.util.List;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;

/**
 * FR-T-09「切换活跃设备需显式操作」：显式目标设备的设置、清除与校验。
 *
 * <p>这些用例只覆盖设置层语义；投递优先级由 {@link SyncWorkspaceServiceTest} 覆盖。
 */
class SyncTargetDeviceSettingTest {

    private AgentProjectSyncSettingMapper settingMapper;
    private AgentDeviceService deviceService;
    private SyncAutoTriggerService service;

    @BeforeEach
    void setUp() {
        settingMapper = SyncSettingMapperStub.create(42);
        deviceService = mock(AgentDeviceService.class);
        when(deviceService.listByUser(1)).thenReturn(List.of(activeDevice("dev-a"), activeDevice("dev-b")));

        StudentProjectService projectService = mock(StudentProjectService.class);
        StudentProject project = new StudentProject();
        project.setProjectId(42);
        project.setStudentId(1);
        when(projectService.getOwnedProject(any(), any())).thenReturn(project);

        SyncWorkspaceService workspaceService = new SyncWorkspaceService(
                projectService, deviceService,
                mock(AgentDeviceSyncCursorMapper.class),
                mock(AgentChangeSetMapper.class),
                mock(DeviceSessionRegistry.class),
                settingMapper);
        service = new SyncAutoTriggerService(settingMapper, workspaceService,
                mock(DevicePendingNotifier.class), null, new SyncTriggerProperties(), deviceService);
    }

    /** 指定设备后必须持久化，并能从设置快照读回。 */
    @Test
    void settingTargetDevicePersistsAndIsReadBack() {
        SyncAutoTriggerService.SettingSnapshot updated = service.updateTargetDevice(1, 42, "dev-b");
        assertEquals("dev-b", updated.targetDeviceId());
        assertEquals("dev-b", service.findSetting(42).targetDeviceId());
    }

    /** 传 null / 空串表示清除选择，回到自动解析。 */
    @Test
    void clearingTargetDeviceRemovesSelection() {
        service.updateTargetDevice(1, 42, "dev-b");
        SyncAutoTriggerService.SettingSnapshot cleared = service.updateTargetDevice(1, 42, "  ");
        assertNull(cleared.targetDeviceId());
        assertNull(service.findSetting(42).targetDeviceId());
    }

    /** 未确认 / 不属于本用户的设备不能设为目标，否则用户能选到别人的机器。 */
    @Test
    void rejectsDeviceThatIsNotActiveForUser() {
        assertThrows(IllegalArgumentException.class,
                () -> service.updateTargetDevice(1, 42, "dev-not-mine"));
    }

    /** 设备已吊销（不在 active 列表）同样拒绝。 */
    @Test
    void rejectsRevokedDevice() {
        AgentDevice revoked = activeDevice("dev-revoked");
        revoked.setStatus(AgentDeviceService.STATUS_REVOKED);
        when(deviceService.listByUser(1)).thenReturn(List.of(revoked));
        assertThrows(IllegalArgumentException.class,
                () -> service.updateTargetDevice(1, 42, "dev-revoked"));
    }

    /** 设置目标设备不得覆盖既有档位（L2 不能被降回 L1）。 */
    @Test
    void settingTargetDeviceKeepsExistingSyncTier() {
        service.updateSetting(1, 42, SyncAutoTriggerService.TIER_L2);
        SyncAutoTriggerService.SettingSnapshot updated = service.updateTargetDevice(1, 42, "dev-a");
        assertEquals(SyncAutoTriggerService.TIER_L2, updated.syncTier());
        assertEquals("dev-a", updated.targetDeviceId());
    }

    /** 首次只设设备（无设置行）时，档位按默认 L1 建档，不能出现 sync_tier 为空。 */
    @Test
    void settingTargetDeviceOnFreshProjectCreatesRowWithDefaultTier() {
        SyncAutoTriggerService.SettingSnapshot updated = service.updateTargetDevice(1, 42, "dev-a");
        assertEquals(SyncAutoTriggerService.TIER_L1, updated.syncTier());
        AgentProjectSyncSetting row = settingMapper.selectById(42);
        assertEquals(SyncAutoTriggerService.TIER_L1, row.getSyncTier());
    }

    private static AgentDevice activeDevice(String deviceId) {
        AgentDevice device = new AgentDevice();
        device.setDeviceId(deviceId);
        device.setUserId(1);
        device.setStatus(AgentDeviceService.STATUS_ACTIVE);
        return device;
    }
}
