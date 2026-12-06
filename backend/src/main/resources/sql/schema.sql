CREATE TABLE IF NOT EXISTS t_user (
    user_id INT AUTO_INCREMENT PRIMARY KEY,
    username VARCHAR(64) NOT NULL,
    password_hash VARCHAR(255) NOT NULL,
    display_name VARCHAR(100) DEFAULT NULL,
    email VARCHAR(254) DEFAULT NULL,
    role VARCHAR(32) DEFAULT 'USER',
    status TINYINT DEFAULT 1,
    create_time DATETIME DEFAULT CURRENT_TIMESTAMP,
    update_time DATETIME DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
    UNIQUE KEY uk_user_username (username),
    UNIQUE KEY uk_user_email (email)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS t_user_oauth_binding (
    binding_id INT AUTO_INCREMENT PRIMARY KEY,
    user_id INT NOT NULL,
    provider VARCHAR(32) NOT NULL,
    subject VARCHAR(191) NOT NULL,
    provider_email VARCHAR(254) DEFAULT NULL,
    display_name VARCHAR(100) DEFAULT NULL,
    create_time DATETIME DEFAULT CURRENT_TIMESTAMP,
    update_time DATETIME DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
    UNIQUE KEY uk_user_oauth_provider_subject (provider, subject),
    UNIQUE KEY uk_user_oauth_user_provider (user_id, provider),
    INDEX idx_user_oauth_user (user_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS t_tutorial_document (
    document_id BIGINT AUTO_INCREMENT PRIMARY KEY,
    slug VARCHAR(160) NOT NULL,
    title VARCHAR(200) NOT NULL,
    summary VARCHAR(500) DEFAULT NULL,
    category VARCHAR(80) NOT NULL DEFAULT '快速开始',
    content_markdown LONGTEXT NOT NULL,
    sort_order INT NOT NULL DEFAULT 0,
    status TINYINT NOT NULL DEFAULT 0,
    create_time DATETIME DEFAULT CURRENT_TIMESTAMP,
    update_time DATETIME DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
    published_at DATETIME DEFAULT NULL,
    UNIQUE KEY uk_tutorial_document_slug (slug),
    INDEX idx_tutorial_document_status_order (status, sort_order, document_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
CREATE TABLE IF NOT EXISTS t_student_project (
    project_id INT AUTO_INCREMENT PRIMARY KEY,
    student_id INT NOT NULL,
    project_name VARCHAR(255) NOT NULL,
    original_file_name VARCHAR(500) DEFAULT NULL,
    archive_path VARCHAR(1000) DEFAULT NULL,
    workspace_path VARCHAR(1000) NOT NULL,
    structure_json LONGTEXT DEFAULT NULL,
    file_count INT DEFAULT 0,
    total_size BIGINT DEFAULT 0,
    status TINYINT DEFAULT 1,
    create_time DATETIME DEFAULT CURRENT_TIMESTAMP,
    update_time DATETIME DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
    INDEX idx_project_student (student_id, status)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS t_agent_model_config (
    config_id INT AUTO_INCREMENT PRIMARY KEY,
    student_id INT NOT NULL,
    config_name VARCHAR(100) NOT NULL DEFAULT 'Default',
    provider VARCHAR(50) NOT NULL DEFAULT 'openai_compatible',
    model_name VARCHAR(100) NOT NULL DEFAULT 'gpt-4o-mini',
    api_key VARCHAR(500) NOT NULL DEFAULT '',
    api_key_encrypted VARCHAR(2048) DEFAULT NULL,
    api_key_key_version VARCHAR(64) DEFAULT NULL,
    base_url VARCHAR(300) DEFAULT 'https://api.openai.com',
    max_tokens INT DEFAULT 8192,
    context_window_tokens INT,
    prompt_cache_key_enabled TINYINT NOT NULL DEFAULT 0,
    reasoning_effort VARCHAR(16) NOT NULL DEFAULT 'medium',
    request_options_json LONGTEXT DEFAULT NULL,
    image_input_enabled TINYINT NOT NULL DEFAULT 0,
    compaction_auto TINYINT NOT NULL DEFAULT 1,
    compaction_prune TINYINT NOT NULL DEFAULT 0,
    compaction_tail_turns INT NOT NULL DEFAULT 2,
    compaction_preserve_recent_tokens INT DEFAULT NULL,
    compaction_reserved_tokens INT DEFAULT NULL,
    compaction_model_config_id INT DEFAULT NULL,
    compaction_threshold_percent INT NOT NULL DEFAULT 90,
    temperature DOUBLE DEFAULT NULL,
    is_default TINYINT DEFAULT 0,
    status TINYINT DEFAULT 1,
    create_time DATETIME DEFAULT CURRENT_TIMESTAMP,
    update_time DATETIME DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
    INDEX idx_student_id (student_id),
    INDEX idx_student_default (student_id, is_default, status)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS t_agent_conversation (
    conversation_id VARCHAR(64) NOT NULL PRIMARY KEY,
    student_id INT NOT NULL,
    project_id INT NOT NULL,
    title VARCHAR(500) DEFAULT NULL,
    mode VARCHAR(32) DEFAULT 'agent',
    provider VARCHAR(64) DEFAULT NULL,
    model VARCHAR(128) DEFAULT NULL,
    runtime_profile VARCHAR(32) DEFAULT NULL,
    summary TEXT DEFAULT NULL,
    parent_conversation_id VARCHAR(64) DEFAULT NULL,
    forked_from_message_id BIGINT DEFAULT NULL,
    forked_from_task_id BIGINT DEFAULT NULL,
    compacted_at DATETIME DEFAULT NULL,
    history_projection_version VARCHAR(32) DEFAULT NULL,
    history_migrated_at DATETIME(3) DEFAULT NULL,
    next_message_sequence BIGINT NOT NULL DEFAULT 0,
    execution_owner VARCHAR(128) DEFAULT NULL,
    execution_epoch BIGINT NOT NULL DEFAULT 0,
    execution_lease_expires_at DATETIME(3) DEFAULT NULL,
    execution_heartbeat_at DATETIME(3) DEFAULT NULL,
    status INT DEFAULT 1,
    create_time DATETIME DEFAULT CURRENT_TIMESTAMP,
    update_time DATETIME DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
    INDEX idx_conv_student (student_id),
    INDEX idx_conv_project (project_id),
    INDEX idx_agent_conversation_parent (parent_conversation_id),
    INDEX idx_agent_conversation_fork_task (forked_from_task_id),
    INDEX idx_agent_conversation_execution_lease (execution_lease_expires_at),
    INDEX idx_conv_project_updated (student_id, project_id, status, update_time)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS t_agent_task (
    task_id BIGINT AUTO_INCREMENT PRIMARY KEY,
    conversation_id VARCHAR(64) NOT NULL,
    session_id VARCHAR(128) DEFAULT NULL,
    student_id INT NOT NULL,
    project_id INT NOT NULL,
    title VARCHAR(500) DEFAULT NULL,
    mode VARCHAR(32) DEFAULT 'agent',
    model_config_id INT DEFAULT NULL,
    runtime_profile VARCHAR(32) DEFAULT NULL,
    status VARCHAR(32) DEFAULT 'pending',
    current_step VARCHAR(500) DEFAULT NULL,
    summary TEXT DEFAULT NULL,
    run_version BIGINT NOT NULL DEFAULT 0,
    last_event_sequence BIGINT NOT NULL DEFAULT 0,
    request_payload LONGTEXT DEFAULT NULL,
    origin_message_id BIGINT DEFAULT NULL,
    parent_task_id BIGINT DEFAULT NULL,
    recovery_attempts INT NOT NULL DEFAULT 0,
    retry_attempts INT NOT NULL DEFAULT 0,
    next_retry_at DATETIME(3) DEFAULT NULL,
    execution_epoch BIGINT NOT NULL DEFAULT 0,
    execution_owner VARCHAR(128) DEFAULT NULL,
    execution_lease_expires_at DATETIME(3) DEFAULT NULL,
    execution_heartbeat_at DATETIME(3) DEFAULT NULL,
    -- background_* 四列是已移除的后台运行方案遗留；保留列以免破坏既有数据，应用不再读写。
    background_branch VARCHAR(160) DEFAULT NULL,
    background_worktree VARCHAR(2048) DEFAULT NULL,
    background_base_ref VARCHAR(128) DEFAULT NULL,
    background_cleanup_status VARCHAR(32) DEFAULT NULL,
    submitted_at DATETIME(3) DEFAULT NULL,
    started_at DATETIME(3) DEFAULT NULL,
    active_segment_started_at DATETIME(3) DEFAULT NULL,
    finished_at DATETIME(3) DEFAULT NULL,
    elapsed_ms BIGINT DEFAULT NULL,
    active_elapsed_ms BIGINT NOT NULL DEFAULT 0,
    create_time DATETIME DEFAULT CURRENT_TIMESTAMP,
    update_time DATETIME DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
    INDEX idx_task_conv (conversation_id),
    INDEX idx_task_student (student_id),
    INDEX idx_agent_task_student_status (student_id, status),
    INDEX idx_task_project (project_id),
    INDEX idx_task_retry_due (status, next_retry_at),
    INDEX idx_task_execution_lease (execution_lease_expires_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS t_agent_project_checkout_lease (
    checkout_key CHAR(64) NOT NULL PRIMARY KEY,
    project_id INT NOT NULL,
    workspace_path VARCHAR(2048) NOT NULL,
    task_id BIGINT NOT NULL,
    lease_owner VARCHAR(128) NOT NULL,
    lease_epoch BIGINT NOT NULL DEFAULT 1,
    lease_expires_at DATETIME(3) NOT NULL,
    heartbeat_at DATETIME(3) NOT NULL,
    create_time DATETIME DEFAULT CURRENT_TIMESTAMP,
    update_time DATETIME DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
    INDEX idx_agent_checkout_lease_expiry (lease_expires_at),
    INDEX idx_agent_checkout_lease_task (task_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS t_agent_message (
    message_id BIGINT AUTO_INCREMENT PRIMARY KEY,
    conversation_id VARCHAR(64) NOT NULL,
    student_id INT NOT NULL,
    project_id INT NOT NULL,
    event_type VARCHAR(32) DEFAULT NULL,
    role VARCHAR(32) DEFAULT NULL,
    content LONGTEXT DEFAULT NULL,
    event_data LONGTEXT DEFAULT NULL,
    create_time DATETIME DEFAULT CURRENT_TIMESTAMP,
    INDEX idx_msg_conv (conversation_id),
    INDEX idx_msg_student (student_id),
    INDEX idx_msg_conversation_history (conversation_id, student_id, project_id, message_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS t_agent_legacy_migration_gate (
    reader_key VARCHAR(64) NOT NULL PRIMARY KEY,
    target_removal_version VARCHAR(32) NOT NULL,
    observation_window_days INT NOT NULL DEFAULT 14,
    read_hit_count BIGINT NOT NULL DEFAULT 0,
    source_item_hit_count BIGINT NOT NULL DEFAULT 0,
    last_read_hit_at DATETIME(3) DEFAULT NULL,
    pending_source_count BIGINT NOT NULL DEFAULT 0,
    last_inventory_at DATETIME(3) DEFAULT NULL,
    zero_inventory_since DATETIME(3) DEFAULT NULL,
    create_time DATETIME(3) DEFAULT CURRENT_TIMESTAMP(3),
    update_time DATETIME(3) DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS t_agent_run_message (
    run_message_id BIGINT AUTO_INCREMENT PRIMARY KEY,
    task_id BIGINT NOT NULL,
    conversation_id VARCHAR(64) DEFAULT NULL,
    student_id INT NOT NULL,
    project_id INT NOT NULL,
    message_key VARCHAR(160) NOT NULL,
    sequence_number BIGINT DEFAULT NULL,
    parent_message_id BIGINT DEFAULT NULL,
    conversation_sequence BIGINT DEFAULT NULL,
    role VARCHAR(32) NOT NULL,
    status VARCHAR(32) NOT NULL DEFAULT 'streaming',
    content LONGTEXT DEFAULT NULL,
    metadata LONGTEXT DEFAULT NULL,
    create_time DATETIME(3) DEFAULT CURRENT_TIMESTAMP(3),
    update_time DATETIME(3) DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
    UNIQUE KEY uk_agent_run_message_task_key (task_id, message_key),
    UNIQUE KEY uk_agent_run_message_conversation_sequence (conversation_id, conversation_sequence),
    INDEX idx_agent_run_message_task_sequence (task_id, run_message_id),
    INDEX idx_agent_run_message_conversation (conversation_id, run_message_id),
    INDEX idx_agent_run_message_conversation_parent (conversation_id, parent_message_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS t_agent_run_part (
    part_id BIGINT AUTO_INCREMENT PRIMARY KEY,
    task_id BIGINT NOT NULL,
    conversation_id VARCHAR(64) DEFAULT NULL,
    message_id BIGINT DEFAULT NULL,
    tail_start_message_id BIGINT DEFAULT NULL,
    student_id INT NOT NULL,
    project_id INT NOT NULL,
    part_key VARCHAR(160) NOT NULL,
    sequence_number BIGINT DEFAULT NULL,
    part_type VARCHAR(32) NOT NULL,
    status VARCHAR(32) NOT NULL DEFAULT 'pending',
    tool_call_id VARCHAR(160) DEFAULT NULL,
    tool_name VARCHAR(128) DEFAULT NULL,
    input_json LONGTEXT DEFAULT NULL,
    output_text LONGTEXT DEFAULT NULL,
    metadata LONGTEXT DEFAULT NULL,
    create_time DATETIME(3) DEFAULT CURRENT_TIMESTAMP(3),
    update_time DATETIME(3) DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
    UNIQUE KEY uk_agent_run_part_task_key (task_id, part_key),
    INDEX idx_agent_run_part_task_sequence (task_id, part_id),
    INDEX idx_agent_run_part_conversation (conversation_id, part_id),
    INDEX idx_agent_run_part_tool_call (task_id, tool_call_id),
    INDEX idx_agent_run_part_message_sequence (message_id, sequence_number)
 ) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS t_agent_input_attachment (
    attachment_id VARCHAR(64) NOT NULL PRIMARY KEY,
    student_id INT NOT NULL,
    project_id INT NOT NULL,
    task_id BIGINT DEFAULT NULL,
    conversation_id VARCHAR(64) DEFAULT NULL,
    original_filename VARCHAR(512) NOT NULL,
    mime_type VARCHAR(64) NOT NULL,
    size_bytes BIGINT NOT NULL,
    sha256 CHAR(64) NOT NULL,
    storage_key VARCHAR(160) NOT NULL,
    status VARCHAR(32) NOT NULL DEFAULT 'pending',
    expires_at DATETIME(3) NOT NULL,
    create_time DATETIME(3) DEFAULT CURRENT_TIMESTAMP(3),
    update_time DATETIME(3) DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
    UNIQUE KEY uk_agent_input_attachment_storage (storage_key),
    INDEX idx_agent_input_attachment_owner (student_id, project_id, create_time),
    INDEX idx_agent_input_attachment_expiry (status, expires_at),
    INDEX idx_agent_input_attachment_task (task_id, status)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS t_agent_run_plan_item (
    plan_item_id BIGINT AUTO_INCREMENT PRIMARY KEY,
    task_id BIGINT NOT NULL,
    execution_epoch BIGINT NOT NULL,
    plan_revision BIGINT NOT NULL,
    position INT NOT NULL,
    title VARCHAR(512) NOT NULL,
    description LONGTEXT DEFAULT NULL,
    status VARCHAR(32) NOT NULL DEFAULT 'pending',
    create_time DATETIME(3) DEFAULT CURRENT_TIMESTAMP(3),
    update_time DATETIME(3) DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
    UNIQUE KEY uk_agent_run_plan_task_position (task_id, position),
    INDEX idx_agent_run_plan_task_status (task_id, status, position),
    INDEX idx_agent_run_plan_task_revision (task_id, plan_revision)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS t_agent_compaction_record (
    compaction_id BIGINT AUTO_INCREMENT PRIMARY KEY,
    task_id BIGINT NOT NULL,
    scope VARCHAR(24) NOT NULL DEFAULT 'task',
    conversation_id VARCHAR(64) DEFAULT NULL,
    student_id INT NOT NULL,
    project_id INT NOT NULL,
    execution_epoch BIGINT NOT NULL DEFAULT 0,
    compaction_epoch BIGINT NOT NULL,
    trigger_reason VARCHAR(64) DEFAULT NULL,
    status VARCHAR(32) NOT NULL DEFAULT 'running',
    previous_summary LONGTEXT DEFAULT NULL,
    summary LONGTEXT DEFAULT NULL,
    compacted_head LONGTEXT NOT NULL,
    retained_tail LONGTEXT NOT NULL,
    tail_start_index INT NOT NULL DEFAULT 0,
    retained_turns INT NOT NULL DEFAULT 0,
    source_max_sequence BIGINT NOT NULL DEFAULT -1,
    source_max_task_id BIGINT DEFAULT NULL,
    estimated_tokens_before INT NOT NULL DEFAULT 0,
    estimated_tokens_after INT DEFAULT NULL,
    model_window_tokens INT NOT NULL DEFAULT 0,
    reserved_output_tokens INT NOT NULL DEFAULT 0,
    failure_reason TEXT DEFAULT NULL,
    create_time DATETIME(3) DEFAULT CURRENT_TIMESTAMP(3),
    update_time DATETIME(3) DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
    UNIQUE KEY uk_agent_compaction_task_epoch (task_id, compaction_epoch),
    INDEX idx_agent_compaction_task_status (task_id, status, compaction_epoch),
    INDEX idx_agent_compaction_conversation (conversation_id, compaction_epoch),
    INDEX idx_agent_compaction_conversation_scope
        (conversation_id, student_id, project_id, scope, status, compaction_epoch)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
CREATE TABLE IF NOT EXISTS t_agent_change_set (
    change_set_id BIGINT AUTO_INCREMENT PRIMARY KEY,
    task_id BIGINT NOT NULL,
    conversation_id VARCHAR(64) NOT NULL,
    student_id INT NOT NULL,
    project_id INT NOT NULL,
    status VARCHAR(32) DEFAULT 'pending',
    change_count INT DEFAULT 0,
    summary TEXT DEFAULT NULL,
    create_time DATETIME DEFAULT CURRENT_TIMESTAMP,
    update_time DATETIME DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
    INDEX idx_cs_task (task_id),
    INDEX idx_cs_conv (conversation_id),
    INDEX idx_cs_project_set (student_id, project_id, change_set_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS t_agent_file_change (
    change_id VARCHAR(64) NOT NULL PRIMARY KEY,
    change_set_id BIGINT NOT NULL,
    task_id BIGINT NOT NULL,
    conversation_id VARCHAR(64) NOT NULL,
    student_id INT NOT NULL,
    project_id INT NOT NULL,
    relative_path VARCHAR(1000) NOT NULL,
    change_type VARCHAR(32) DEFAULT 'modify',
    before_hash VARCHAR(128) DEFAULT NULL,
    before_content LONGTEXT DEFAULT NULL,
    after_content LONGTEXT DEFAULT NULL,
    diff_text LONGTEXT DEFAULT NULL,
    snapshot_before_ref VARCHAR(64) DEFAULT NULL,
    snapshot_after_ref VARCHAR(64) DEFAULT NULL,
    snapshot_paths MEDIUMTEXT DEFAULT NULL,
    snapshot_status VARCHAR(32) DEFAULT NULL,
    status VARCHAR(32) DEFAULT 'pending',
    create_time DATETIME DEFAULT CURRENT_TIMESTAMP,
    update_time DATETIME DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
    applied_time DATETIME DEFAULT NULL,
    rejected_time DATETIME DEFAULT NULL,
    undone_time DATETIME DEFAULT NULL,
    INDEX idx_fc_cs (change_set_id),
    INDEX idx_fc_task (task_id),
    INDEX idx_fc_conv (conversation_id),
    INDEX idx_fc_project_update (student_id, project_id, update_time)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS t_agent_verification (
    verification_id BIGINT AUTO_INCREMENT PRIMARY KEY,
    task_id BIGINT NOT NULL,
    change_set_id BIGINT NOT NULL,
    student_id INT NOT NULL,
    project_id INT NOT NULL,
    command VARCHAR(2000) DEFAULT NULL,
    status VARCHAR(32) DEFAULT 'pending',
    exit_code INT DEFAULT NULL,
    output LONGTEXT DEFAULT NULL,
    create_time DATETIME DEFAULT CURRENT_TIMESTAMP,
    INDEX idx_ver_task (task_id),
    INDEX idx_ver_cs (change_set_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS t_agent_token_usage (
    id BIGINT AUTO_INCREMENT PRIMARY KEY,
    conversation_id VARCHAR(64) NOT NULL,
    session_id VARCHAR(128) DEFAULT NULL,
    task_id BIGINT DEFAULT NULL,
    execution_epoch BIGINT DEFAULT NULL,
    student_id INT NOT NULL,
    project_id INT NOT NULL,
    provider VARCHAR(64) DEFAULT NULL,
    model VARCHAR(128) DEFAULT NULL,
    prompt_tokens INT DEFAULT 0,
    completion_tokens INT DEFAULT 0,
    total_tokens INT DEFAULT 0,
    cached_tokens INT DEFAULT 0,
    cache_write_tokens INT DEFAULT 0,
    cache_hit_tokens INT DEFAULT 0,
    cache_miss_tokens INT DEFAULT 0,
    cache_status VARCHAR(24) NOT NULL DEFAULT 'not_reported',
    iteration INT DEFAULT 0,
    tool_name VARCHAR(64) DEFAULT NULL,
    create_time DATETIME DEFAULT CURRENT_TIMESTAMP,
    INDEX idx_token_conv (conversation_id),
    INDEX idx_token_student (student_id),
    INDEX idx_token_project (project_id),
    INDEX idx_token_session (session_id),
    INDEX idx_token_task_epoch (task_id, execution_epoch)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS t_agent_skill (
    skill_id INT AUTO_INCREMENT PRIMARY KEY,
    student_id INT NOT NULL,
    skill_key VARCHAR(80) NOT NULL,
    title VARCHAR(120) NOT NULL,
    description VARCHAR(500) DEFAULT NULL,
    content LONGTEXT NOT NULL,
    is_enabled TINYINT DEFAULT 1,
    status TINYINT DEFAULT 1,
    create_time DATETIME DEFAULT CURRENT_TIMESTAMP,
    update_time DATETIME DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
    UNIQUE KEY uk_agent_skill_student_key (student_id, skill_key),
    INDEX idx_agent_skill_student (student_id, status, is_enabled)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS t_agent_mcp_server (
    server_id INT AUTO_INCREMENT PRIMARY KEY,
    student_id INT NOT NULL,
    server_key VARCHAR(80) NOT NULL,
    server_name VARCHAR(120) NOT NULL,
    transport VARCHAR(32) DEFAULT 'http',
    endpoint VARCHAR(500) NOT NULL,
    auth_header VARCHAR(600) DEFAULT NULL,
    auth_header_encrypted VARCHAR(2048) DEFAULT NULL,
    auth_header_key_version VARCHAR(64) DEFAULT NULL,
    tools_json LONGTEXT DEFAULT NULL,
    is_enabled TINYINT DEFAULT 1,
    status TINYINT DEFAULT 1,
    create_time DATETIME DEFAULT CURRENT_TIMESTAMP,
    update_time DATETIME DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
    UNIQUE KEY uk_agent_mcp_student_key (student_id, server_key),
    INDEX idx_agent_mcp_student (student_id, status, is_enabled)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS t_agent_permission_approval (
    id BIGINT AUTO_INCREMENT PRIMARY KEY,
    project_id INT NOT NULL,
    permission VARCHAR(80) NOT NULL,
    pattern VARCHAR(1000) NOT NULL,
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    UNIQUE KEY uk_agent_permission_approval (project_id, permission, pattern(191))
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS t_agent_evaluation_run (
    evaluation_id BIGINT AUTO_INCREMENT PRIMARY KEY,
    corpus_version VARCHAR(64) NOT NULL,
    candidate VARCHAR(256) NOT NULL,
    total INT NOT NULL,
    passed INT NOT NULL,
    accepted_changes INT NOT NULL DEFAULT 0,
    cost_micros BIGINT NOT NULL DEFAULT 0,
    latency_millis BIGINT NOT NULL DEFAULT 0,
    safety_violations INT NOT NULL DEFAULT 0,
    human_corrections INT NOT NULL DEFAULT 0,
    create_time DATETIME DEFAULT CURRENT_TIMESTAMP,
    INDEX idx_agent_evaluation_candidate (corpus_version, candidate, create_time)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS t_agent_subagent_event (
    event_id BIGINT AUTO_INCREMENT PRIMARY KEY,
    subagent_id BIGINT NOT NULL,
    sequence_no BIGINT NOT NULL,
    event_type VARCHAR(64) NOT NULL,
    payload LONGTEXT DEFAULT NULL,
    create_time DATETIME DEFAULT CURRENT_TIMESTAMP,
    UNIQUE KEY uk_agent_subagent_event_sequence (subagent_id, sequence_no),
    INDEX idx_agent_subagent_event_replay (subagent_id, event_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS t_agent_subagent (
    subagent_id BIGINT AUTO_INCREMENT PRIMARY KEY,
    task_id BIGINT NOT NULL,
    parent_subagent_id BIGINT DEFAULT NULL,
    identity VARCHAR(128) NOT NULL,
    agent_type VARCHAR(16) NOT NULL DEFAULT 'general',
    instructions LONGTEXT NOT NULL,
    model_config_id INT DEFAULT NULL,
    status VARCHAR(32) NOT NULL DEFAULT 'queued',
    token_budget INT NOT NULL,
    tokens_used INT NOT NULL DEFAULT 0,
    permissions_json LONGTEXT DEFAULT NULL,
    tools_json LONGTEXT DEFAULT NULL,
    background TINYINT NOT NULL DEFAULT 0,
    summary TEXT DEFAULT NULL,
    parent_tool_call_id VARCHAR(160) DEFAULT NULL,
    child_task_id BIGINT DEFAULT NULL,
    spawn_depth INT NOT NULL DEFAULT 0,
    create_time DATETIME DEFAULT CURRENT_TIMESTAMP,
    update_time DATETIME DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
    INDEX idx_agent_subagent_task_status (task_id, status),
    INDEX idx_agent_subagent_parent (parent_subagent_id),
    INDEX idx_agent_subagent_child_task (child_task_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS t_agent_run_artifact (
    artifact_id BIGINT AUTO_INCREMENT PRIMARY KEY,
    task_id BIGINT NOT NULL,
    artifact_type VARCHAR(64) NOT NULL,
    artifact_path VARCHAR(2048) DEFAULT NULL,
    content LONGTEXT DEFAULT NULL,
    sha256 VARCHAR(64) DEFAULT NULL,
    create_time DATETIME DEFAULT CURRENT_TIMESTAMP,
    INDEX idx_agent_run_artifact_task (task_id, create_time)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS t_agent_preview_run (
    preview_id VARCHAR(64) NOT NULL PRIMARY KEY,
    student_id INT NOT NULL,
    project_id INT NOT NULL,
    task_id BIGINT DEFAULT NULL,
    status VARCHAR(32) NOT NULL DEFAULT 'starting',
    workdir VARCHAR(1024) NOT NULL DEFAULT '.',
    port INT NOT NULL,
    public_url VARCHAR(2048) DEFAULT NULL,
    process_id BIGINT DEFAULT NULL,
    process_host_id VARCHAR(64) DEFAULT NULL,
    owner_instance VARCHAR(160) DEFAULT NULL,
    worker_runtime VARCHAR(32) DEFAULT NULL,
    output_path VARCHAR(1024) DEFAULT NULL,
    last_http_status INT DEFAULT NULL,
    failure_code VARCHAR(64) DEFAULT NULL,
    started_at DATETIME(3) DEFAULT NULL,
    ready_at DATETIME(3) DEFAULT NULL,
    stopped_at DATETIME(3) DEFAULT NULL,
    create_time DATETIME DEFAULT CURRENT_TIMESTAMP,
    update_time DATETIME DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
    INDEX idx_agent_preview_owner (student_id, project_id, create_time),
    INDEX idx_agent_preview_task (task_id, create_time),
    INDEX idx_agent_preview_active_host (process_host_id, status)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
CREATE TABLE IF NOT EXISTS t_agent_run_event (
    event_id BIGINT AUTO_INCREMENT PRIMARY KEY,
    task_id BIGINT NOT NULL,
    student_id INT NOT NULL,
    project_id INT NOT NULL,
    sequence_number BIGINT NOT NULL,
    state VARCHAR(32) NOT NULL,
    event_type VARCHAR(80) NOT NULL,
    payload LONGTEXT DEFAULT NULL,
    idempotency_key VARCHAR(128) NOT NULL,
    create_time DATETIME DEFAULT CURRENT_TIMESTAMP,
    UNIQUE KEY uk_agent_run_event_sequence (task_id, sequence_number),
    UNIQUE KEY uk_agent_run_event_idempotency (task_id, idempotency_key),
    INDEX idx_agent_run_event_task_type (task_id, event_type),
    INDEX idx_agent_run_event_project (project_id, create_time)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS t_agent_run_outbox (
    outbox_id BIGINT AUTO_INCREMENT PRIMARY KEY,
    event_id BIGINT NOT NULL,
    task_id BIGINT NOT NULL,
    topic VARCHAR(80) NOT NULL,
    payload LONGTEXT NOT NULL,
    status VARCHAR(32) NOT NULL DEFAULT 'pending',
    attempts INT NOT NULL DEFAULT 0,
    available_time DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    published_time DATETIME DEFAULT NULL,
    create_time DATETIME DEFAULT CURRENT_TIMESTAMP,
    UNIQUE KEY uk_agent_run_outbox_event (event_id),
    INDEX idx_agent_run_outbox_pending (status, available_time)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS t_agent_run_interaction (
    interaction_id VARCHAR(64) NOT NULL PRIMARY KEY,
    task_id BIGINT NOT NULL,
    conversation_id VARCHAR(64) DEFAULT NULL,
    session_id VARCHAR(128) DEFAULT NULL,
    student_id INT NOT NULL,
    project_id INT NOT NULL,
    interaction_type VARCHAR(32) NOT NULL,
    status VARCHAR(32) NOT NULL DEFAULT 'waiting',
    request_payload LONGTEXT DEFAULT NULL,
    response_payload LONGTEXT DEFAULT NULL,
    idempotency_key VARCHAR(128) NOT NULL,
    expires_time DATETIME DEFAULT NULL,
    resume_claim_id VARCHAR(64) DEFAULT NULL,
    resume_claim_epoch BIGINT DEFAULT NULL,
    resume_claimed_at DATETIME(3) DEFAULT NULL,
    resume_consumed_at DATETIME(3) DEFAULT NULL,
    create_time DATETIME DEFAULT CURRENT_TIMESTAMP,
    update_time DATETIME DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
    UNIQUE KEY uk_agent_run_interaction_idempotency (task_id, idempotency_key),
    INDEX idx_agent_run_interaction_task_status (task_id, status),
    INDEX idx_agent_run_interaction_task_type (task_id, interaction_type),
    INDEX idx_agent_run_interaction_owner (student_id, project_id, status),
    INDEX idx_agent_run_interaction_resume_claim (task_id, resume_claim_id),
    INDEX idx_agent_run_interaction_resume_scan (student_id, project_id, status, resume_claimed_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS t_command_approval (
    approval_id VARCHAR(64) NOT NULL PRIMARY KEY,
    idempotency_key VARCHAR(128) NOT NULL,
    student_id INT NOT NULL,
    project_id INT NOT NULL,
    task_id BIGINT NOT NULL,
    conversation_id VARCHAR(64) DEFAULT NULL,
    session_id VARCHAR(128) DEFAULT NULL,
    source VARCHAR(64) NOT NULL,
    invocation_id VARCHAR(128) NOT NULL,
    tool_call_id VARCHAR(128) DEFAULT NULL,
    command_digest VARCHAR(64) NOT NULL,
    canonical_command LONGTEXT NOT NULL,
    display_command TEXT NOT NULL,
    working_directory VARCHAR(2048) NOT NULL,
    shell VARCHAR(64) NOT NULL,
    command_options LONGTEXT NOT NULL,
    classification VARCHAR(64) NOT NULL,
    policy_version VARCHAR(64) NOT NULL,
    status VARCHAR(32) NOT NULL DEFAULT 'pending',
    decision_idempotency_key VARCHAR(128) DEFAULT NULL,
    decision_time DATETIME DEFAULT NULL,
    decided_by_student_id INT DEFAULT NULL,
    expires_time DATETIME NOT NULL,
    consumed_time DATETIME DEFAULT NULL,
    create_time DATETIME DEFAULT CURRENT_TIMESTAMP,
    update_time DATETIME DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
    UNIQUE KEY uk_command_approval_owner_idempotency (student_id, project_id, idempotency_key),
    INDEX idx_command_approval_owner_status (student_id, project_id, status),
    INDEX idx_command_approval_task_status (task_id, status),
    INDEX idx_command_approval_expiry (status, expires_time),
    INDEX idx_command_approval_invocation (invocation_id, tool_call_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS t_command_audit_event (
    event_id BIGINT AUTO_INCREMENT PRIMARY KEY,
    approval_id VARCHAR(64) NOT NULL,
    student_id INT NOT NULL,
    project_id INT NOT NULL,
    task_id BIGINT NOT NULL,
    conversation_id VARCHAR(64) DEFAULT NULL,
    session_id VARCHAR(128) DEFAULT NULL,
    event_type VARCHAR(48) NOT NULL,
    source VARCHAR(64) NOT NULL,
    invocation_id VARCHAR(128) NOT NULL,
    tool_call_id VARCHAR(128) NOT NULL,
    command_digest VARCHAR(64) NOT NULL,
    classification VARCHAR(64) NOT NULL,
    policy_version VARCHAR(64) NOT NULL,
    decision VARCHAR(32) DEFAULT NULL,
    execution_status VARCHAR(32) DEFAULT NULL,
    exit_code INT DEFAULT NULL,
    duration_ms BIGINT DEFAULT NULL,
    process_host_id VARCHAR(64) DEFAULT NULL,
    process_owner VARCHAR(128) DEFAULT NULL,
    worker_runtime VARCHAR(32) DEFAULT NULL,
    worker_run_id VARCHAR(128) DEFAULT NULL,
    process_id BIGINT DEFAULT NULL,
    process_start_epoch_ms BIGINT DEFAULT NULL,
    process_lease_expires_epoch_ms BIGINT DEFAULT NULL,
    output_digest VARCHAR(64) DEFAULT NULL,
    output_size_bytes BIGINT DEFAULT NULL,
    idempotency_key VARCHAR(192) NOT NULL,
    create_time DATETIME DEFAULT CURRENT_TIMESTAMP,
    UNIQUE KEY uk_command_audit_approval_idempotency (approval_id, idempotency_key),
    INDEX idx_command_audit_task (task_id, event_id),
    INDEX idx_command_audit_owner (student_id, project_id, create_time),
    INDEX idx_command_audit_approval_type (approval_id, event_type)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS t_agent_project_config_revision (
    revision_id BIGINT AUTO_INCREMENT PRIMARY KEY,
    student_id INT NOT NULL,
    project_id INT NOT NULL,
    revision BIGINT NOT NULL,
    config_digest VARCHAR(64) NOT NULL,
    tree_reference VARCHAR(2048) DEFAULT NULL,
    schema_version VARCHAR(32) NOT NULL DEFAULT '1',
    normalized_config LONGTEXT NOT NULL,
    validation_status VARCHAR(32) DEFAULT NULL,
    source_actor VARCHAR(128) DEFAULT NULL,
    create_time DATETIME DEFAULT CURRENT_TIMESTAMP,
    update_time DATETIME DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
    UNIQUE KEY uk_agent_project_config_revision (project_id, revision),
    INDEX idx_agent_project_config_revision_owner (student_id, project_id, revision),
    INDEX idx_agent_project_config_revision_digest (project_id, config_digest)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS t_agent_run_config_snapshot (
    snapshot_id BIGINT AUTO_INCREMENT PRIMARY KEY,
    task_id BIGINT NOT NULL,
    execution_epoch BIGINT NOT NULL,
    project_id INT NOT NULL,
    project_config_revision BIGINT DEFAULT NULL,
    project_config_digest VARCHAR(64) DEFAULT NULL,
    effective_config_json LONGTEXT NOT NULL,
    effective_config_digest VARCHAR(64) NOT NULL,
    model_fingerprint VARCHAR(256) DEFAULT NULL,
    capability_digest VARCHAR(64) DEFAULT NULL,
    resource_digest VARCHAR(64) DEFAULT NULL,
    runtime_profile VARCHAR(64) DEFAULT NULL,
    network_policy_json LONGTEXT DEFAULT NULL,
    verification_policy_json LONGTEXT DEFAULT NULL,
    environment_operation_ref VARCHAR(64) DEFAULT NULL,
    secret_aliases_json LONGTEXT DEFAULT NULL,
    request_evidence_json LONGTEXT DEFAULT NULL,
    create_time DATETIME DEFAULT CURRENT_TIMESTAMP,
    update_time DATETIME DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
    UNIQUE KEY uk_agent_run_config_snapshot_epoch (task_id, execution_epoch),
    INDEX idx_agent_run_config_snapshot_task_project (task_id, project_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS t_agent_project_config_external_change (
    external_change_id BIGINT AUTO_INCREMENT PRIMARY KEY,
    student_id INT NOT NULL,
    project_id INT NOT NULL,
    base_revision BIGINT NOT NULL,
    observed_tree_digest VARCHAR(64) NOT NULL,
    changed_path_summary TEXT DEFAULT NULL,
    status VARCHAR(32) NOT NULL DEFAULT 'external_change_pending',
    proposal_id BIGINT DEFAULT NULL,
    detected_at DATETIME(3) DEFAULT NULL,
    create_time DATETIME DEFAULT CURRENT_TIMESTAMP,
    update_time DATETIME DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
    UNIQUE KEY uk_agent_external_change_pending (project_id, base_revision, observed_tree_digest, status),
    INDEX idx_agent_external_change_owner (student_id, project_id, status, detected_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS t_agent_project_config_proposal (
    proposal_id BIGINT AUTO_INCREMENT PRIMARY KEY,
    student_id INT NOT NULL,
    project_id INT NOT NULL,
    proposal_key VARCHAR(192) NOT NULL,
    base_revision BIGINT NOT NULL,
    candidate_config_digest VARCHAR(64) NOT NULL,
    patch_reference VARCHAR(2048) DEFAULT NULL,
    changed_path_summary TEXT DEFAULT NULL,
    reason VARCHAR(2048) DEFAULT NULL,
    origin_task_id BIGINT DEFAULT NULL,
    origin_execution_epoch BIGINT DEFAULT NULL,
    origin_tool_call_id VARCHAR(128) DEFAULT NULL,
    source VARCHAR(64) NOT NULL DEFAULT 'agent',
    creator VARCHAR(128) DEFAULT NULL,
    status VARCHAR(32) NOT NULL DEFAULT 'pending',
    expires_time DATETIME NOT NULL,
    decision_idempotency_key VARCHAR(128) DEFAULT NULL,
    decision_actor VARCHAR(128) DEFAULT NULL,
    decision_time DATETIME(3) DEFAULT NULL,
    applied_revision BIGINT DEFAULT NULL,
    create_time DATETIME DEFAULT CURRENT_TIMESTAMP,
    update_time DATETIME DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
    UNIQUE KEY uk_agent_project_config_proposal_key (project_id, proposal_key),
    UNIQUE KEY uk_agent_project_config_proposal_decision (project_id, decision_idempotency_key),
    INDEX idx_agent_project_config_proposal_owner (student_id, project_id, status, create_time),
    INDEX idx_agent_project_config_proposal_expiry (status, expires_time),
    CHECK (expires_time <= TIMESTAMPADD(MINUTE, 1, create_time))
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS t_agent_project_config_audit_event (
    event_id BIGINT AUTO_INCREMENT PRIMARY KEY,
    student_id INT NOT NULL,
    project_id INT NOT NULL,
    event_type VARCHAR(48) NOT NULL,
    actor VARCHAR(128) DEFAULT NULL,
    reason VARCHAR(2048) DEFAULT NULL,
    previous_status VARCHAR(32) DEFAULT NULL,
    next_status VARCHAR(32) DEFAULT NULL,
    before_digest VARCHAR(64) DEFAULT NULL,
    after_digest VARCHAR(64) DEFAULT NULL,
    changed_path_summary TEXT DEFAULT NULL,
    task_id BIGINT DEFAULT NULL,
    execution_epoch BIGINT DEFAULT NULL,
    idempotency_key VARCHAR(192) NOT NULL,
    create_time DATETIME DEFAULT CURRENT_TIMESTAMP,
    UNIQUE KEY uk_agent_project_config_audit_idempotency (project_id, idempotency_key),
    INDEX idx_agent_project_config_audit_owner (student_id, project_id, create_time),
    INDEX idx_agent_project_config_audit_proposal (project_id, event_type, create_time),
    INDEX idx_agent_project_config_audit_task (task_id, execution_epoch)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS t_agent_project_secret_binding (
    binding_id BIGINT AUTO_INCREMENT PRIMARY KEY,
    student_id INT NOT NULL,
    project_id INT NOT NULL,
    proposal_id BIGINT NOT NULL,
    field_id VARCHAR(128) NOT NULL,
    alias VARCHAR(128) NOT NULL,
    encrypted_value VARCHAR(2048) NOT NULL,
    key_version VARCHAR(64) NOT NULL,
    ttl_seconds INT NOT NULL,
    expires_at DATETIME(3) NOT NULL,
    idempotency_key VARCHAR(192) NOT NULL,
    configured TINYINT NOT NULL DEFAULT 1,
    create_time DATETIME DEFAULT CURRENT_TIMESTAMP,
    update_time DATETIME DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
    UNIQUE KEY uk_agent_project_secret_binding_key (project_id, idempotency_key),
    UNIQUE KEY uk_agent_project_secret_binding_alias (project_id, alias),
    INDEX idx_agent_project_secret_binding_owner (student_id, project_id, field_id),
    INDEX idx_agent_project_secret_binding_expiry (expires_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS t_access_log (
    id BIGINT AUTO_INCREMENT PRIMARY KEY,
    request_time DATETIME NOT NULL,
    path VARCHAR(255) NOT NULL,
    method VARCHAR(16) NOT NULL,
    status INT NOT NULL,
    duration_ms INT NOT NULL,
    ip VARCHAR(64) DEFAULT NULL,
    user_id INT DEFAULT NULL,
    user_agent VARCHAR(512) DEFAULT NULL,
    INDEX idx_access_log_time (request_time),
    INDEX idx_access_log_uid_time (user_id, request_time)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS t_access_stats (
    id BIGINT AUTO_INCREMENT PRIMARY KEY,
    stat_hour DATETIME NOT NULL,
    path VARCHAR(255) NOT NULL,
    pv INT NOT NULL DEFAULT 0,
    uv INT NOT NULL DEFAULT 0,
    error_count INT NOT NULL DEFAULT 0,
    avg_duration_ms DECIMAL(10, 2) NOT NULL DEFAULT 0,
    UNIQUE KEY uk_access_stats_hour_path (stat_hour, path),
    INDEX idx_access_stats_time (stat_hour)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS t_access_agg_marker (
    id BIGINT AUTO_INCREMENT PRIMARY KEY,
    hour_start DATETIME NOT NULL,
    create_time DATETIME DEFAULT CURRENT_TIMESTAMP,
    UNIQUE KEY uk_access_agg_marker_hour (hour_start)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS t_ops_metric_sample (
    id BIGINT AUTO_INCREMENT PRIMARY KEY,
    sample_time DATETIME(3) NOT NULL,
    cpu_percent DOUBLE DEFAULT NULL,
    memory_percent DOUBLE DEFAULT NULL,
    memory_used_bytes BIGINT DEFAULT NULL,
    disk_percent DOUBLE DEFAULT NULL,
    disk_used_bytes BIGINT DEFAULT NULL,
    heap_used_bytes BIGINT DEFAULT NULL,
    heap_max_bytes BIGINT DEFAULT NULL,
    system_load_average DOUBLE DEFAULT NULL,
    task_total INT NOT NULL DEFAULT 0,
    task_running INT NOT NULL DEFAULT 0,
    task_waiting INT NOT NULL DEFAULT 0,
    task_completed INT NOT NULL DEFAULT 0,
    task_failed INT NOT NULL DEFAULT 0,
    task_cancelled INT NOT NULL DEFAULT 0,
    token_prompt_total BIGINT NOT NULL DEFAULT 0,
    token_completion_total BIGINT NOT NULL DEFAULT 0,
    token_total BIGINT NOT NULL DEFAULT 0,
    create_time DATETIME DEFAULT CURRENT_TIMESTAMP,
    UNIQUE KEY uk_ops_metric_sample_time (sample_time)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;


CREATE TABLE IF NOT EXISTS t_ops_alert_rule (
    rule_id BIGINT AUTO_INCREMENT PRIMARY KEY,
    name VARCHAR(128) NOT NULL,
    metric_key VARCHAR(64) NOT NULL,
    operator VARCHAR(8) NOT NULL DEFAULT 'GT',
    threshold DOUBLE NOT NULL,
    duration_minutes INT NOT NULL DEFAULT 5,
    cooldown_minutes INT NOT NULL DEFAULT 30,
    severity VARCHAR(16) NOT NULL DEFAULT 'warning',
    enabled TINYINT NOT NULL DEFAULT 1,
    description VARCHAR(512) DEFAULT NULL,
    create_time DATETIME DEFAULT CURRENT_TIMESTAMP,
    update_time DATETIME DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
    UNIQUE KEY uk_ops_alert_rule_name (name)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS t_ops_alert (
    alert_id BIGINT AUTO_INCREMENT PRIMARY KEY,
    rule_id BIGINT NOT NULL,
    fingerprint VARCHAR(64) NOT NULL,
    status VARCHAR(16) NOT NULL DEFAULT 'FIRING',
    severity VARCHAR(16) NOT NULL,
    metric_key VARCHAR(64) NOT NULL,
    current_value DOUBLE DEFAULT NULL,
    threshold DOUBLE DEFAULT NULL,
    message VARCHAR(1024) DEFAULT NULL,
    first_firing_at DATETIME(3) DEFAULT NULL,
    last_firing_at DATETIME(3) DEFAULT NULL,
    acknowledged_at DATETIME(3) DEFAULT NULL,
    resolved_at DATETIME(3) DEFAULT NULL,
    silenced_at DATETIME(3) DEFAULT NULL,
    silenced_until DATETIME(3) DEFAULT NULL,
    acknowledged_by VARCHAR(160) DEFAULT NULL,
    resolved_by VARCHAR(160) DEFAULT NULL,
    -- 活跃去重的权威在 AlertDeduplicationService（应用层）；同一指纹允许多条历史
    -- RESOLVED 记录，因此这里只建普通索引，不能是含 status 的唯一键。
    create_time DATETIME DEFAULT CURRENT_TIMESTAMP,
    update_time DATETIME DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
    INDEX idx_ops_alert_rule_fingerprint_status (rule_id, fingerprint, status),
    INDEX idx_ops_alert_status (status, last_firing_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS t_ops_alert_notification (
    id BIGINT AUTO_INCREMENT PRIMARY KEY,
    alert_id BIGINT NOT NULL,
    rule_id BIGINT NOT NULL,
    channel VARCHAR(32) NOT NULL DEFAULT 'webhook',
    status VARCHAR(16) NOT NULL DEFAULT 'pending',
    attempt INT NOT NULL DEFAULT 0,
    payload VARCHAR(2048) DEFAULT NULL,
    error_message VARCHAR(512) DEFAULT NULL,
    next_retry_at DATETIME(3) DEFAULT NULL,
    create_time DATETIME DEFAULT CURRENT_TIMESTAMP,
    update_time DATETIME DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
    INDEX idx_ops_alert_notif_retry (status, next_retry_at),
    INDEX idx_ops_alert_notif_alert (alert_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS t_ops_event (
    event_id BIGINT AUTO_INCREMENT PRIMARY KEY,
    event_type VARCHAR(64) NOT NULL,
    severity VARCHAR(16) NOT NULL DEFAULT 'info',
    source VARCHAR(64) DEFAULT NULL,
    target_type VARCHAR(32) DEFAULT NULL,
    target_id VARCHAR(64) DEFAULT NULL,
    message VARCHAR(1024) DEFAULT NULL,
    detail TEXT DEFAULT NULL,
    operator VARCHAR(160) DEFAULT NULL,
    create_time DATETIME DEFAULT CURRENT_TIMESTAMP,
    INDEX idx_ops_event_type_time (event_type, create_time),
    INDEX idx_ops_event_target (target_type, target_id, create_time)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS t_ops_incident (
    incident_id BIGINT AUTO_INCREMENT PRIMARY KEY,
    title VARCHAR(256) NOT NULL,
    severity VARCHAR(16) NOT NULL DEFAULT 'warning',
    status VARCHAR(16) NOT NULL DEFAULT 'OPEN',
    source_alert_id BIGINT DEFAULT NULL,
    summary VARCHAR(2048) DEFAULT NULL,
    opened_at DATETIME(3) DEFAULT NULL,
    acknowledged_at DATETIME(3) DEFAULT NULL,
    resolved_at DATETIME(3) DEFAULT NULL,
    closed_at DATETIME(3) DEFAULT NULL,
    acknowledged_by VARCHAR(160) DEFAULT NULL,
    resolved_by VARCHAR(160) DEFAULT NULL,
    create_time DATETIME DEFAULT CURRENT_TIMESTAMP,
    update_time DATETIME DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
    INDEX idx_ops_incident_status (status, opened_at),
    INDEX idx_ops_incident_alert (source_alert_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS t_ops_operation (
    operation_id BIGINT AUTO_INCREMENT PRIMARY KEY,
    action_type VARCHAR(32) NOT NULL,
    target_type VARCHAR(32) NOT NULL,
    target_id VARCHAR(64) NOT NULL,
    status VARCHAR(16) NOT NULL DEFAULT 'REQUESTED',
    requested_by VARCHAR(160) DEFAULT NULL,
    source_ip VARCHAR(64) DEFAULT NULL,
    idempotency_key VARCHAR(128) NOT NULL,
    result VARCHAR(2048) DEFAULT NULL,
    failure_reason VARCHAR(1024) DEFAULT NULL,
    requested_at DATETIME(3) DEFAULT NULL,
    completed_at DATETIME(3) DEFAULT NULL,
    create_time DATETIME DEFAULT CURRENT_TIMESTAMP,
    UNIQUE KEY uk_ops_operation_idem (idempotency_key)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE IF NOT EXISTS t_ops_audit_log (
    audit_id BIGINT AUTO_INCREMENT PRIMARY KEY,
    operator_id VARCHAR(160) DEFAULT NULL,
    operator_role VARCHAR(32) DEFAULT NULL,
    source_ip VARCHAR(64) DEFAULT NULL,
    action_type VARCHAR(64) NOT NULL,
    target_type VARCHAR(32) DEFAULT NULL,
    target_id VARCHAR(64) DEFAULT NULL,
    reason VARCHAR(1024) DEFAULT NULL,
    before_state VARCHAR(2048) DEFAULT NULL,
    after_state VARCHAR(2048) DEFAULT NULL,
    result VARCHAR(16) NOT NULL DEFAULT 'SUCCESS',
    failure_reason VARCHAR(1024) DEFAULT NULL,
    create_time DATETIME DEFAULT CURRENT_TIMESTAMP,
    INDEX idx_ops_audit_action_time (action_type, create_time),
    INDEX idx_ops_audit_target (target_type, target_id),
    INDEX idx_ops_audit_operator (operator_id, create_time)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- ============================================================================
-- 云本混合 I7：桌面端同步的设备、配对码、连接会话、游标与下载票据
--
-- 设备表与《数据设计》§2.1 对齐；配对码与会话表是 §2.2 的落地形态。
-- 下载票据当前存内存（单实例部署），表结构先备好，多实例前启用落库。
-- ============================================================================

CREATE TABLE IF NOT EXISTS t_agent_device (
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
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='云本混合设备注册表';

CREATE TABLE IF NOT EXISTS t_agent_device_pair_code (
    id BIGINT AUTO_INCREMENT PRIMARY KEY,
    user_id INT NOT NULL,
    code_hash VARCHAR(128) NOT NULL COMMENT '配对码的 SHA-256（码本身 8 位、5 分钟、单次）',
    expires_at DATETIME NOT NULL,
    used_at DATETIME DEFAULT NULL COMMENT '消费时间；非空即不可再用',
    created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    INDEX idx_pair_user (user_id, used_at),
    INDEX idx_pair_expiry (expires_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='设备配对码（一次性握手用）';

CREATE TABLE IF NOT EXISTS t_agent_device_session (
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
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='设备连接会话（审计与强制下线）';

CREATE TABLE IF NOT EXISTS t_agent_device_sync_cursor (
    device_id VARCHAR(36) NOT NULL,
    project_id INT NOT NULL,
    applied_cursor BIGINT NOT NULL DEFAULT 0 COMMENT '该设备在该项目上已完整应用的最大 change_set_id',
    last_pull_at DATETIME DEFAULT NULL,
    last_apply_at DATETIME DEFAULT NULL,
    conflict_count INT NOT NULL DEFAULT 0 COMMENT '哈希冲突累计（UI 提示）',
    updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
    PRIMARY KEY (device_id, project_id),
    INDEX idx_device_cursor_project (project_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='设备已应用游标（barrier 判定）';

CREATE TABLE IF NOT EXISTS t_agent_device_download_ticket (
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
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='同步下载票据（多实例部署时启用落库）';

CREATE TABLE IF NOT EXISTS t_agent_project_sync_setting (
    project_id INT NOT NULL PRIMARY KEY,
    user_id INT NOT NULL,
    sync_tier VARCHAR(8) NOT NULL DEFAULT 'L1' COMMENT '同步档位：L1 手动 / L2 自动',
    consecutive_failures INT NOT NULL DEFAULT 0 COMMENT 'L2 自动同步连续失败次数',
    last_auto_sync_error VARCHAR(500) DEFAULT NULL COMMENT '降级原因或最近一次自动同步失败原因',
    downgraded_at DATETIME DEFAULT NULL COMMENT '自动降级回 L1 的时间',
    target_device_id VARCHAR(64) DEFAULT NULL COMMENT '用户显式指定的同步目标设备；NULL 表示自动解析',
    updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
    INDEX idx_sync_setting_user (user_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci COMMENT='项目桌面端自动同步档位与降级状态';


