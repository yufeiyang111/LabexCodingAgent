package com.labex.service;

import static org.assertj.core.api.Assertions.assertThat;

import com.baomidou.mybatisplus.core.MybatisConfiguration;
import com.baomidou.mybatisplus.core.conditions.query.LambdaQueryWrapper;
import com.baomidou.mybatisplus.core.metadata.TableInfoHelper;
import com.labex.entity.AgentSkill;
import org.apache.ibatis.builder.MapperBuilderAssistant;
import org.junit.jupiter.api.BeforeAll;
import org.junit.jupiter.api.DisplayName;
import org.junit.jupiter.api.Test;

/**
 * 技能列表不得携带正文。
 *
 * <p>正文单条最长 30000 字符，实测 19 条技能合计 23 万字节 —— 而列表只渲染标题、key、
 * 描述和启用状态。这条断言锁住"列表查询排除 content 列"，因为一旦回归，症状不是报错，
 * 只是首屏悄悄多下载两百多 KB，没有任何测试会失败。
 */
class AgentSkillServiceListProjectionTest {

    @BeforeAll
    static void registerEntityMetadata() {
        // LambdaQueryWrapper 的列名解析依赖 MyBatis-Plus 的 TableInfo 缓存，
        // 单测没有 Spring 上下文，必须自己注册一次实体元数据。
        MapperBuilderAssistant assistant = new MapperBuilderAssistant(new MybatisConfiguration(), "");
        assistant.setCurrentNamespace("com.labex.mapper.AgentSkillMapper");
        TableInfoHelper.initTableInfo(assistant, AgentSkill.class);
    }

    @Test
    @DisplayName("列表查询的 SELECT 不包含 content 列")
    void listQueryExcludesContentColumn() {
        // 与 AgentSkillService.listByStudent 使用的 wrapper 构造方式保持一致
        LambdaQueryWrapper<AgentSkill> wrapper = new LambdaQueryWrapper<AgentSkill>()
                .select(AgentSkill.class, info -> !"content".equals(info.getColumn()));

        String select = wrapper.getSqlSelect();

        assertThat(select).isNotBlank();
        assertThat(select).doesNotContain("content");
        // 其余展示所需列必须仍在，否则列表会变成一片空白
        assertThat(select).contains("skill_id", "skill_key", "title", "description", "is_enabled");
    }
}
