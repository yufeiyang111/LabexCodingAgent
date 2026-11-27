package com.labex.labexagent.sync;

import static org.junit.jupiter.api.Assertions.assertTrue;

import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import org.junit.jupiter.api.Test;

/** 验证 FR-T-04 设置表迁移脚本与基线 schema.sql 保持幂等且结构对齐。 */
class SyncAutoSettingSchemaTest {

    @Test
    void migrationScriptAndSchemaDefineProjectSyncSettingTableIdempotently() throws IOException {
        String migration = Files.readString(Path.of("..", "deploy", "linux", "migrations", "upgrade-20261128.sql"));
        String schema = Files.readString(Path.of("src", "main", "resources", "sql", "schema.sql"));

        assertTrue(migration.contains("information_schema.tables"));
        assertTrue(migration.contains("t_agent_project_sync_setting"));
        assertTrue(migration.contains("sync_tier"));
        assertTrue(migration.contains("consecutive_failures"));
        assertTrue(migration.contains("last_auto_sync_error"));
        assertTrue(migration.contains("downgraded_at"));

        Matcher table = Pattern.compile("CREATE TABLE IF NOT EXISTS t_agent_project_sync_setting\\b").matcher(schema);
        assertTrue(table.find(), "schema.sql 必须同步定义 t_agent_project_sync_setting");
    }
}
