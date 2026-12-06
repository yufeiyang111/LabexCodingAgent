package com.labex.labexagent.sync;

import static org.junit.jupiter.api.Assertions.assertTrue;

import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import org.junit.jupiter.api.Test;

/**
 * 验证 FR-T-09「显式目标设备」的迁移脚本与基线 schema.sql 保持幂等且结构对齐。
 *
 * <p>这条契约必须单独固定：列只加在迁移里而忘了 schema.sql，新部署环境就永远缺这一列；
 * 反之只改 schema.sql，已上线的库加不上——两种都会在生产表现为"设置保存失败"。
 */
class SyncTargetDeviceSchemaTest {

    @Test
    void migrationAddsTargetDeviceColumnIdempotentlyAndSchemaMatches() throws IOException {
        String migration = Files.readString(
                Path.of("..", "deploy", "linux", "migrations", "upgrade-20261129.sql"));
        String schema = Files.readString(Path.of("src", "main", "resources", "sql", "schema.sql"));

        assertTrue(migration.contains("information_schema.columns"),
                "加列必须先查 information_schema.columns，否则重复执行会报 Duplicate column");
        assertTrue(migration.contains("t_agent_project_sync_setting"));
        assertTrue(migration.contains("target_device_id"));
        assertTrue(migration.contains("ADD COLUMN target_device_id"),
                "迁移必须实际加列，而不是只打印一句话");

        assertTrue(schema.contains("target_device_id"),
                "schema.sql 必须同步定义 target_device_id，否则新库缺列");
    }
}
