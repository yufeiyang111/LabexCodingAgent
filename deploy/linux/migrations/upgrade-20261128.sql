-- 桌面端自动同步档位与失败降级状态持久化表（FR-T-04）。
-- 幂等执行：重复执行不报错、不覆盖既有项目配置。

DROP PROCEDURE IF EXISTS upgrade_sync_auto_tier_20261128;

DELIMITER //

CREATE PROCEDURE upgrade_sync_auto_tier_20261128()
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM information_schema.tables
        WHERE table_schema = DATABASE()
          AND table_name = 't_agent_project_sync_setting'
    ) THEN
        CREATE TABLE t_agent_project_sync_setting (
            project_id INT NOT NULL PRIMARY KEY,
            user_id INT NOT NULL,
            sync_tier VARCHAR(8) NOT NULL DEFAULT 'L1' COMMENT '同步档位：L1 手动 / L2 自动',
            consecutive_failures INT NOT NULL DEFAULT 0 COMMENT 'L2 自动同步连续失败次数',
            last_auto_sync_error VARCHAR(500) DEFAULT NULL COMMENT '降级原因或最近一次自动同步失败原因',
            downgraded_at DATETIME DEFAULT NULL COMMENT '自动降级回 L1 的时间',
            updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
            INDEX idx_sync_setting_user (user_id)
        ) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci
          COMMENT='项目桌面端自动同步档位与降级状态';
    END IF;
END //

DELIMITER ;

CALL upgrade_sync_auto_tier_20261128();
DROP PROCEDURE IF EXISTS upgrade_sync_auto_tier_20261128;
