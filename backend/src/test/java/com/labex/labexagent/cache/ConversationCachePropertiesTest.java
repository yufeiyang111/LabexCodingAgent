package com.labex.labexagent.cache;

import static org.assertj.core.api.Assertions.assertThat;

import java.nio.file.Path;
import org.junit.jupiter.api.Test;
import org.springframework.boot.context.properties.bind.Binder;
import org.springframework.boot.context.properties.EnableConfigurationProperties;
import org.springframework.boot.test.context.runner.ApplicationContextRunner;
import org.springframework.context.annotation.Configuration;
import org.springframework.context.annotation.Import;
import org.springframework.core.env.StandardEnvironment;
import org.springframework.core.io.FileSystemResource;
import org.springframework.boot.env.YamlPropertySourceLoader;
import com.fasterxml.jackson.databind.ObjectMapper;
import com.labex.labexagent.service.AgentConversationForkBoundaryService;
import com.labex.labexagent.service.AgentConversationHistoryProjectionService;
import com.labex.labexagent.service.AgentConversationMemoryProjectionService;
import com.labex.labexagent.service.AgentConversationService;
import com.labex.labexagent.runtime.profile.AgentRuntimeProfileProperties;
import com.labex.mapper.AgentConversationMapper;
import com.labex.rag.config.RagConfig;
import org.springframework.data.redis.core.StringRedisTemplate;
import static org.mockito.Mockito.mock;

class ConversationCachePropertiesTest {
    @Test
    void bindsListValueByteLimitFromApplicationYaml() throws Exception {
        StandardEnvironment environment = new StandardEnvironment();
        for (var source : new YamlPropertySourceLoader().load("application",
                new FileSystemResource(Path.of("src/main/resources/application.yml")))) {
            environment.getPropertySources().addFirst(source);
        }

        ConversationCacheProperties properties = Binder.get(environment)
                .bind("labex-agent.conversation-cache", ConversationCacheProperties.class)
                .get();

        assertThat(properties.getListMaxValueBytes()).isEqualTo(262144);
    }

    @Test
    void rejectsNonPositiveListValueByteLimit() {
        new ApplicationContextRunner()
                .withUserConfiguration(CachePropertiesTestConfiguration.class)
                .withPropertyValues("labex-agent.conversation-cache.list-max-value-bytes=0")
                .run(context -> assertThat(context).hasFailed());
    }

    @Test
    void wiresConversationCacheWithoutOpeningRedisConnection() {
        new ApplicationContextRunner()
                .withUserConfiguration(ConversationCacheConfiguration.class, ConversationHotCacheWiring.class)
                .withBean(StringRedisTemplate.class, () -> mock(StringRedisTemplate.class))
                .withBean(ObjectMapper.class, ObjectMapper::new)
                .withBean(AgentConversationMapper.class, () -> mock(AgentConversationMapper.class))
                .withBean(RagConfig.class, () -> mock(RagConfig.class))
                .withBean(AgentConversationForkBoundaryService.class,
                        () -> mock(AgentConversationForkBoundaryService.class))
                .withBean(AgentConversationMemoryProjectionService.class,
                        () -> mock(AgentConversationMemoryProjectionService.class))
                .withBean(AgentConversationHistoryProjectionService.class,
                        () -> mock(AgentConversationHistoryProjectionService.class))
                .withBean(AgentRuntimeProfileProperties.class,
                        () -> mock(AgentRuntimeProfileProperties.class))
                .run(context -> {
                    assertThat(context).hasNotFailed();
                    assertThat(context).hasSingleBean(ConversationHotCache.class);
                    assertThat(context).hasSingleBean(ConversationCacheProperties.class);
                    assertThat(context).hasSingleBean(AgentConversationService.class);
                });
    }

    @Configuration
    @EnableConfigurationProperties(ConversationCacheProperties.class)
    static class CachePropertiesTestConfiguration {
    }

    @Configuration
    @Import({ConversationHotCache.class, AgentConversationService.class})
    static class ConversationHotCacheWiring {
    }
}
