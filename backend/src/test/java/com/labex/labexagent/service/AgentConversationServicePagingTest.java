package com.labex.labexagent.service;

import static org.junit.jupiter.api.Assertions.assertSame;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.mockito.ArgumentMatchers.any;
import static org.mockito.ArgumentMatchers.isNull;
import static org.mockito.Mockito.mock;
import static org.mockito.Mockito.verify;
import static org.mockito.Mockito.when;

import com.baomidou.mybatisplus.core.MybatisConfiguration;
import com.baomidou.mybatisplus.core.conditions.Wrapper;
import com.baomidou.mybatisplus.core.metadata.TableInfoHelper;
import com.fasterxml.jackson.databind.ObjectMapper;
import com.labex.entity.AgentConversation;
import com.labex.entity.AgentModelConfig;
import com.labex.entity.StudentProject;
import com.labex.labexagent.cache.ConversationCacheProperties;
import com.labex.labexagent.cache.ConversationHotCache;
import com.labex.mapper.AgentConversationMapper;
import com.labex.rag.config.RagConfig;
import java.time.Duration;
import java.util.List;
import java.util.Map;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.atomic.AtomicReference;
import org.apache.ibatis.builder.MapperBuilderAssistant;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.BeforeAll;
import org.junit.jupiter.api.Test;
import org.springframework.data.redis.core.StringRedisTemplate;
import org.springframework.data.redis.core.ValueOperations;
import org.mockito.ArgumentCaptor;

class AgentConversationServicePagingTest {
    private final List<ConversationHotCache> caches = new java.util.ArrayList<>();

    @AfterEach
    void closeCacheSchedulers() {
        caches.forEach(ConversationHotCache::close);
    }

    @BeforeAll
    static void initializeEntityMetadata() {
        if (TableInfoHelper.getTableInfo(AgentConversation.class) == null) {
            TableInfoHelper.initTableInfo(new MapperBuilderAssistant(new MybatisConfiguration(), ""), AgentConversation.class);
        }
    }

    @Test
    void delegatesHistoryPagingToTheDurableTaskProjector() {
        AgentConversationMapper conversations = mock(AgentConversationMapper.class);
        AgentConversationHistoryProjectionService history = mock(AgentConversationHistoryProjectionService.class);
        AgentConversationHistoryProjectionService.HistoryPage expected =
                new AgentConversationHistoryProjectionService.HistoryPage(
                        "durable-task-history-v1", "conversation", List.of(), true, 40L, false);
        when(history.page(7, 3, "conversation", 50L, 2)).thenReturn(expected);
        AgentConversationService service = new AgentConversationService(conversations, mock(RagConfig.class),
                null, mock(AgentConversationMemoryProjectionService.class), history);

        AgentConversationHistoryProjectionService.HistoryPage actual =
                service.messagePage(7, 3, "conversation", 50L, 2);

        assertSame(expected, actual);
        verify(history).page(7, 3, "conversation", 50L, 2);
    }

    @Test
    void listsConversationsUsingDeterministicServerOrdering() {
        AgentConversationMapper conversationMapper = mock(AgentConversationMapper.class);
        when(conversationMapper.selectList(any())).thenReturn(List.of());
        AgentConversationService service = new AgentConversationService(conversationMapper, mock(RagConfig.class),
                null, mock(AgentConversationMemoryProjectionService.class),
                mock(AgentConversationHistoryProjectionService.class));

        service.list(7, 3);

        @SuppressWarnings("unchecked")
        ArgumentCaptor<Wrapper<AgentConversation>> captor = ArgumentCaptor.forClass(Wrapper.class);
        verify(conversationMapper).selectList(captor.capture());
        String sql = captor.getValue().getSqlSegment().replaceAll("\\s+", " ").toLowerCase();
        assertTrue(sql.contains("order by update_time desc,create_time desc,conversation_id desc"), sql);
        assertTrue(sql.contains("mode") && (sql.contains("<>") || sql.contains("!=")), sql);
    }

    @Test
    void listCachesPerStudentAndProjectAndRedisFailureFallsBackToMapper() {
        AgentConversationMapper conversations = mock(AgentConversationMapper.class);
        ConversationHotCache cache = cache(redis());
        AgentConversationService service = new AgentConversationService(conversations, mock(RagConfig.class),
                null, mock(AgentConversationMemoryProjectionService.class),
                mock(AgentConversationHistoryProjectionService.class), cache);
        List<AgentConversation> first = List.of(new AgentConversation());
        List<AgentConversation> secondScope = List.of(new AgentConversation());
        List<AgentConversation> thirdScope = List.of(new AgentConversation());
        when(conversations.selectList(any())).thenReturn(first, secondScope, thirdScope);

        assertEquals(first, service.list(7, 3));
        assertEquals(first, service.list(7, 3));
        assertEquals(secondScope, service.list(8, 3));
        assertEquals(thirdScope, service.list(7, 4));

        org.mockito.Mockito.verify(conversations, org.mockito.Mockito.times(3)).selectList(any());

        RedisFixture failingRedis = redis();
        when(failingRedis.operations.get(any(String.class))).thenThrow(new IllegalStateException("Redis unavailable"));
        ConversationHotCache failingCache = cache(failingRedis);
        AgentConversationMapper failingConversations = mock(AgentConversationMapper.class);
        AgentConversationService failOpenService = new AgentConversationService(failingConversations, mock(RagConfig.class),
                null, mock(AgentConversationMemoryProjectionService.class),
                mock(AgentConversationHistoryProjectionService.class), failingCache);
        List<AgentConversation> fallback = List.of(new AgentConversation());
        when(failingConversations.selectList(any())).thenReturn(fallback);

        assertSame(fallback, failOpenService.list(9, 3));
        verify(failingConversations).selectList(any());
    }

    @Test
    void missingStudentOrProjectIdentityBypassesListCache() {
        AgentConversationMapper conversations = mock(AgentConversationMapper.class);
        RedisFixture redis = redis();
        AgentConversationService service = new AgentConversationService(conversations, mock(RagConfig.class),
                null, mock(AgentConversationMemoryProjectionService.class),
                mock(AgentConversationHistoryProjectionService.class), cache(redis));
        List<AgentConversation> expected = List.of(new AgentConversation());
        when(conversations.selectList(any())).thenReturn(expected);

        assertSame(expected, service.list(null, 3));
        assertSame(expected, service.list(7, null));

        org.mockito.Mockito.verify(conversations, org.mockito.Mockito.times(2)).selectList(any());
        org.junit.jupiter.api.Assertions.assertTrue(redis.values.isEmpty());
    }

    @Test
    void successfulConversationWritesInvalidateListButFailedWritesDoNot() {
        AgentConversationMapper conversations = mock(AgentConversationMapper.class);
        RedisFixture redis = redis();
        ConversationHotCache cache = cache(redis);
        AgentConversationService service = new AgentConversationService(conversations, mock(RagConfig.class),
                null, mock(AgentConversationMemoryProjectionService.class),
                mock(AgentConversationHistoryProjectionService.class), cache);
        StudentProject project = new StudentProject();
        project.setProjectId(3);
        AgentConversation existing = new AgentConversation();
        existing.setConversationId("existing");
        existing.setTitle("existing conversation");
        AtomicReference<List<AgentConversation>> rows = new AtomicReference<>(List.of(existing));
        when(conversations.selectList(any())).thenAnswer(invocation -> rows.get());
        when(conversations.insert(any(AgentConversation.class))).thenReturn(1);

        service.list(7, 3);
        assertTrue(redis.values.containsKey("labex:conversation:list:7:3"));
        when(conversations.insert(any(AgentConversation.class))).thenReturn(0);
        org.junit.jupiter.api.Assertions.assertThrows(IllegalStateException.class,
                () -> service.ensureConversation(7, project, null, "agent", "first message"));
        assertTrue(redis.values.containsKey("labex:conversation:list:7:3"));

        when(conversations.insert(any(AgentConversation.class))).thenReturn(1);
        AgentConversation created = service.ensureConversation(7, project, null, "agent", "new conversation");
        rows.set(List.of(created, existing));
        org.junit.jupiter.api.Assertions.assertFalse(redis.values.containsKey("labex:conversation:list:7:3"));
        List<AgentConversation> refreshed = service.list(7, 3);
        assertEquals(2, refreshed.size());
        assertTrue(refreshed.stream().anyMatch(item -> "new conversation".equals(item.getTitle())));

        AgentConversation conversation = new AgentConversation();
        conversation.setConversationId("conversation");
        conversation.setStudentId(7);
        conversation.setProjectId(3);
        conversation.setProvider("old-provider");
        conversation.setModel("old-model");
        when(conversations.selectOne(any())).thenReturn(conversation);
        when(conversations.updateById(any(AgentConversation.class))).thenReturn(0);
        AgentModelConfig modelConfig = new AgentModelConfig();
        modelConfig.setProvider("new-provider");
        modelConfig.setModelName("new-model");
        service.ensureConversation(7, project, "conversation", "agent", "continue", modelConfig);
        assertTrue(redis.values.containsKey("labex:conversation:list:7:3"));

        when(conversations.updateById(any(AgentConversation.class))).thenReturn(1);
        conversation.setProvider("old-provider");
        conversation.setModel("old-model");
        service.ensureConversation(7, project, "conversation", "agent", "continue", modelConfig);
        assertTrue(redis.values.isEmpty());

        service.list(7, 3);
        when(conversations.update(isNull(), any(Wrapper.class))).thenReturn(0);
        service.delete(7, 3, "conversation");
        assertTrue(redis.values.containsKey("labex:conversation:list:7:3"));

        when(conversations.update(isNull(), any(Wrapper.class))).thenReturn(1);
        service.delete(7, 3, "conversation");
        assertFalse(redis.values.containsKey("labex:conversation:list:7:3"));

        service.list(7, 3);
        AgentConversation activity = new AgentConversation();
        activity.setConversationId("conversation");
        activity.setStudentId(7);
        activity.setProjectId(3);
        service.touchActivity(activity);
        assertFalse(redis.values.containsKey("labex:conversation:list:7:3"));

        service.list(7, 3);
        service.markCompacted(activity);
        assertFalse(redis.values.containsKey("labex:conversation:list:7:3"));

        service.list(7, 3);
        when(conversations.selectOwnedForUpdate(7, 3, "source")).thenReturn(conversation);
        service.forkConversation(7, 3, "source", null, null);
        assertFalse(redis.values.containsKey("labex:conversation:list:7:3"));
    }

    private ConversationHotCache cache(RedisFixture store) {
        ConversationHotCache cache = new ConversationHotCache(store.redis,
                new ObjectMapper().findAndRegisterModules(), new ConversationCacheProperties());
        caches.add(cache);
        return cache;
    }

    private static RedisFixture redis() {
        StringRedisTemplate redis = mock(StringRedisTemplate.class);
        @SuppressWarnings("unchecked")
        ValueOperations<String, String> operations = mock(ValueOperations.class);
        Map<String, String> values = new ConcurrentHashMap<>();
        when(redis.opsForValue()).thenReturn(operations);
        when(operations.get(any(String.class))).thenAnswer(invocation -> values.get(invocation.getArgument(0)));
        org.mockito.Mockito.doAnswer(invocation -> {
                    values.put(invocation.getArgument(0), invocation.getArgument(1));
                    return null;
                }).when(operations).set(any(String.class), any(String.class), any(Duration.class));
        when(redis.delete(any(String.class))).thenAnswer(invocation -> values.remove(invocation.getArgument(0)) != null);
        return new RedisFixture(redis, operations, values);
    }

    private record RedisFixture(StringRedisTemplate redis, ValueOperations<String, String> operations,
                                Map<String, String> values) { }
}
