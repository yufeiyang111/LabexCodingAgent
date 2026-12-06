package com.labex.labexagent.sync;

import static org.mockito.ArgumentMatchers.any;
import static org.mockito.Mockito.mock;
import static org.mockito.Mockito.when;

import com.baomidou.mybatisplus.core.conditions.update.UpdateWrapper;
import com.labex.entity.AgentProjectSyncSetting;
import com.labex.mapper.AgentProjectSyncSettingMapper;
import java.time.LocalDateTime;
import java.util.Map;
import java.util.concurrent.ConcurrentHashMap;

/** 内存版 {@link AgentProjectSyncSettingMapper} 测试替身（支持 selectById / insert / UpdateWrapper）。 */
final class SyncSettingMapperStub {

    private SyncSettingMapperStub() {
    }

    static AgentProjectSyncSettingMapper create(int projectId) {
        Map<Integer, AgentProjectSyncSetting> table = new ConcurrentHashMap<>();
        AgentProjectSyncSettingMapper mapper = mock(AgentProjectSyncSettingMapper.class);
        when(mapper.selectById(any(Integer.class))).thenAnswer(inv -> copyOf(table.get(inv.getArgument(0))));
        when(mapper.insert(any(AgentProjectSyncSetting.class))).thenAnswer(inv -> {
            AgentProjectSyncSetting row = copyOf(inv.getArgument(0));
            table.put(row.getProjectId(), row);
            return 1;
        });
        when(mapper.update(any(), any())).thenAnswer(inv -> {
            UpdateWrapper<?> wrapper = inv.getArgument(1);
            AgentProjectSyncSetting current = table.get(projectId);
            if (current == null) {
                return 0;
            }
            applyWrapperSets(wrapper, current);
            return 1;
        });
        return mapper;
    }

    private static void applyWrapperSets(UpdateWrapper<?> wrapper, AgentProjectSyncSetting target) {
        String sqlSet = wrapper.getSqlSet();
        if (sqlSet == null) {
            return;
        }
        Map<String, Object> params = wrapper.getParamNameValuePairs();
        for (String clause : sqlSet.split(",")) {
            String[] pair = clause.trim().split("=", 2);
            if (pair.length != 2) {
                continue;
            }
            String col = pair[0].trim();
            String rhs = pair[1].trim();
            Object val = null;
            if (!"null".equalsIgnoreCase(rhs)) {
                int start = rhs.indexOf("ew.paramNameValuePairs.");
                if (start >= 0) {
                    String key = rhs.substring(start + "ew.paramNameValuePairs.".length(), rhs.length() - 1);
                    val = params.get(key);
                }
            }
            switch (col) {
                case "user_id" -> target.setUserId((Integer) val);
                case "sync_tier" -> target.setSyncTier((String) val);
                case "consecutive_failures" -> target.setConsecutiveFailures((Integer) val);
                case "last_auto_sync_error" -> target.setLastAutoSyncError((String) val);
                case "downgraded_at" -> target.setDowngradedAt((LocalDateTime) val);
                case "target_device_id" -> target.setTargetDeviceId((String) val);
                case "updated_at" -> target.setUpdatedAt((LocalDateTime) val);
                default -> {
                }
            }
        }
    }

    private static AgentProjectSyncSetting copyOf(AgentProjectSyncSetting src) {
        if (src == null) {
            return null;
        }
        AgentProjectSyncSetting copy = new AgentProjectSyncSetting();
        copy.setProjectId(src.getProjectId());
        copy.setUserId(src.getUserId());
        copy.setSyncTier(src.getSyncTier());
        copy.setConsecutiveFailures(src.getConsecutiveFailures());
        copy.setLastAutoSyncError(src.getLastAutoSyncError());
        copy.setDowngradedAt(src.getDowngradedAt());
        copy.setTargetDeviceId(src.getTargetDeviceId());
        copy.setUpdatedAt(src.getUpdatedAt());
        return copy;
    }
}
