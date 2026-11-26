-- ==============================================================================
-- LabexAgent 增量迁移：I7 桌面端同步的设备、游标、下载票据与连接会话
--
-- 背景：
--   S3 传输层先建过一版 t_agent_device（缺 user_id / refresh_token_hash /
--   device_name / confirmed_at 等列），那一版没有写入方，与《数据设计》§2.1 不一致。
--   S4 设备通道要真正读写这张表，所以在此**删除并重建**——表里没有任何业务数据，
--   重建不影响任何功能；对已经执行过旧版脚本的库也能收敛到正确结构。
--
--   为什么不 ALTER 补列：旧版把 student_id 当归属列，新版按数据设计用 user_id；
--   两者语义相同但列名不同，ALTER 会留下一个永远为空的 student_id。
--
-- 影响：
--   新建 4 张表（设备 / 设备会话 / 已应用游标 / 下载票据）。
--   旧结构若存在则先 DROP，仅在**确认为旧版结构（无 user_id 列）**时执行。
--
-- 幂等性：
--   每一步都先查 information_schema；重复执行零破坏、零报错。
--
-- 对齐基线：
--   backend/src/main/resources/sql/schema.sql 同步这几张表的定义。
-- ==============================================================================

DROP PROCEDURE IF EXISTS upgrade_desktop_sync_transport_20261201;
DELIMITER //

CREATE PROCEDURE upgrade_desktop_sync_transport_20261201()
BEGIN
    -- 旧版 t_agent_device（S3 预览结构，无 user_id）必须先删：列语义不同，ALTER 补不回来。
    IF EXISTS (
        SELECT 1 FROM information_schema.tables
        WHERE table_schema = DATABASE()
          AND table_name = 't_agent_device'
    ) AND NOT EXISTS (
        SELECT 1 FROM information_schema.columns
        WHERE table_schema = DATABASE()
          AND table_name = 't_agent_device'
          AND column_name = 'user_id'
    ) THEN
        DROP TABLE t_agent_device;
    END IF;

    IF NOT EXISTS (
        SELECT 1 FROM information_schema.tables
        WHERE table_schema = DATABASE()
          AND table_name = 't_agent_device'
    ) THEN
        CREATE TABLE t_agent_device (
            id BIGINT AUTO_INCREMENT PRIMARY KEY,
            device_id VARCHAR(36) NOT NULL COMMENT '对外标识（ULID/uuid）',
            user_id INT NOT NULL COMMENT '归属用户（与 t_user.user_id 同型）',
            device_name VARCHAR(128) DEFAULT NULL COMMENT '用户可改备注名，默认主机名',
            os VARCHAR(16) NOT NULL COMMENT 'windows / linux / darwin',
            os_version VARCHAR(64) DEFAULT NULL,
            hostname VARCHAR(128) DEFAULT NULL,
            pubkey_fingerprint VARCHAR(128) NOT NULL COMMENT '设备公钥指纹（绑定时上传）',
            refresh_token_hash VARCHAR(128) NOT NULL COMMENT 'refresh token 仅存哈希',
            status VARCHAR(16) NOT NULL DEFAULT 'pending' COMMENT 'pending / active / revoked',
            daemon_version VARCHAR(32) DEFAULT NULL COMMENT '最近握手自报版本',
            last_seen_at DATETIME DEFAULT NULL COMMENT '心跳更新；离线判定依据',
            bound_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
            confirmed_at DATETIME DEFAULT NULL COMMENT 'Web 确认添加时间',
            revoked_at DATETIME DEFAULT NULL,
            revoke_reason VARCHAR(255) DEFAULT NULL,
            UNIQUE KEY uk_device_id (device_id),
            INDEX idx_device_user (user_id, status),
            INDEX idx_device_last_seen (last_seen_at)
        ) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci
          COMMENT='云本混合设备注册表';
    END IF;

    -- 配对码：Web 生成、daemon 消费。存哈希而不是明文——明文一旦落库，
    -- 任何能读这张表的人都拿到了"注册一台设备"的能力。
    IF NOT EXISTS (
        SELECT 1 FROM information_schema.tables
        WHERE table_schema = DATABASE()
          AND table_name = 't_agent_device_pair_code'
    ) THEN
        CREATE TABLE t_agent_device_pair_code (
            id BIGINT AUTO_INCREMENT PRIMARY KEY,
            user_id INT NOT NULL,
            code_hash VARCHAR(128) NOT NULL COMMENT '配对码的 SHA-256（码本身 8 位、5 分钟、单次）',
            expires_at DATETIME NOT NULL,
            used_at DATETIME DEFAULT NULL COMMENT '消费时间；非空即不可再用',
            created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
            INDEX idx_pair_user (user_id, used_at),
            INDEX idx_pair_expiry (expires_at)
        ) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci
          COMMENT='设备配对码（一次性握手用）';
    END IF;

    IF NOT EXISTS (
        SELECT 1 FROM information_schema.tables
        WHERE table_schema = DATABASE()
          AND table_name = 't_agent_device_session'
    ) THEN
        CREATE TABLE t_agent_device_session (
            id BIGINT AUTO_INCREMENT PRIMARY KEY,
            session_ticket_hash VARCHAR(128) NOT NULL COMMENT 'session ticket 仅存哈希',
            device_id VARCHAR(36) NOT NULL,
            issued_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
            expires_at DATETIME NOT NULL,
            closed_at DATETIME DEFAULT NULL,
            close_reason VARCHAR(32) DEFAULT NULL COMMENT 'disconnect / revoked / expired / superseded',
            client_ip VARCHAR(64) DEFAULT NULL COMMENT '审计用',
            UNIQUE KEY uk_dsession_ticket (session_ticket_hash),
            INDEX idx_dsession_device (device_id, issued_at)
        ) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci
          COMMENT='设备连接会话（审计与强制下线）';
    END IF;

    -- 旧版游标表用 project_id INT 且没有 last_pull_at；结构与新设计兼容（只多不少），
    -- 但缺列时补上，避免 S4 的 barrier 判定读不到时间戳。
    IF NOT EXISTS (
        SELECT 1 FROM information_schema.tables
        WHERE table_schema = DATABASE()
          AND table_name = 't_agent_device_sync_cursor'
    ) THEN
        CREATE TABLE t_agent_device_sync_cursor (
            device_id VARCHAR(36) NOT NULL,
            project_id INT NOT NULL,
            applied_cursor BIGINT NOT NULL DEFAULT 0 COMMENT '该设备在该项目上已完整应用的最大 change_set_id',
            last_pull_at DATETIME DEFAULT NULL,
            last_apply_at DATETIME DEFAULT NULL,
            conflict_count INT NOT NULL DEFAULT 0 COMMENT '哈希冲突累计（UI 提示）',
            updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
            PRIMARY KEY (device_id, project_id),
            INDEX idx_device_cursor_project (project_id)
        ) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci
          COMMENT='设备已应用游标（barrier 判定）';
    ELSE
        IF NOT EXISTS (
            SELECT 1 FROM information_schema.columns
            WHERE table_schema = DATABASE()
              AND table_name = 't_agent_device_sync_cursor'
              AND column_name = 'last_pull_at'
        ) THEN
            ALTER TABLE t_agent_device_sync_cursor ADD COLUMN last_pull_at DATETIME DEFAULT NULL;
        END IF;
        IF NOT EXISTS (
            SELECT 1 FROM information_schema.columns
            WHERE table_schema = DATABASE()
              AND table_name = 't_agent_device_sync_cursor'
              AND column_name = 'last_apply_at'
        ) THEN
            ALTER TABLE t_agent_device_sync_cursor ADD COLUMN last_apply_at DATETIME DEFAULT NULL;
        END IF;
        IF NOT EXISTS (
            SELECT 1 FROM information_schema.columns
            WHERE table_schema = DATABASE()
              AND table_name = 't_agent_device_sync_cursor'
              AND column_name = 'conflict_count'
        ) THEN
            ALTER TABLE t_agent_device_sync_cursor ADD COLUMN conflict_count INT NOT NULL DEFAULT 0;
        END IF;
    END IF;

    IF NOT EXISTS (
        SELECT 1 FROM information_schema.tables
        WHERE table_schema = DATABASE()
          AND table_name = 't_agent_device_download_ticket'
    ) THEN
        CREATE TABLE t_agent_device_download_ticket (
            ticket_id VARCHAR(36) NOT NULL,
            device_id VARCHAR(36) NOT NULL,
            project_id INT NOT NULL,
            package_hash VARCHAR(64) NOT NULL COMMENT '绑定到具体包，换包不可用',
            size_bytes BIGINT NOT NULL DEFAULT 0,
            expires_at DATETIME NOT NULL,
            used_at DATETIME DEFAULT NULL COMMENT '首次成功响应时间；当前不算作失效依据',
            created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
            PRIMARY KEY (ticket_id),
            INDEX idx_ticket_expiry (expires_at),
            INDEX idx_ticket_device (device_id, project_id)
        ) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci
          COMMENT='同步下载票据（多实例部署时启用落库）';
    END IF;
END //

DELIMITER ;

CALL upgrade_desktop_sync_transport_20261201();
DROP PROCEDURE IF EXISTS upgrade_desktop_sync_transport_20261201;
