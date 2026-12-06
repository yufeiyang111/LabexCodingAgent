-- 为项目同步设置增加"显式目标设备"（FR-T-09：切换活跃设备需显式操作）。
-- 幂等执行：列已存在时跳过，不覆盖既有档位/降级状态。

DROP PROCEDURE IF EXISTS upgrade_sync_target_device_20261129;

DELIMITER //

CREATE PROCEDURE upgrade_sync_target_device_20261129()
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM information_schema.columns
        WHERE table_schema = DATABASE()
          AND table_name = 't_agent_project_sync_setting'
          AND column_name = 'target_device_id'
    ) THEN
        ALTER TABLE t_agent_project_sync_setting
            ADD COLUMN target_device_id VARCHAR(64) DEFAULT NULL
            COMMENT '用户显式指定的同步目标设备；NULL 表示自动解析';
    END IF;
END //

DELIMITER ;

CALL upgrade_sync_target_device_20261129();
DROP PROCEDURE IF EXISTS upgrade_sync_target_device_20261129;
