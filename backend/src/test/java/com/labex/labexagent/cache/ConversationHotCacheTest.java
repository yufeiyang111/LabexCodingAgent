package com.labex.labexagent.cache;

import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertSame;
import static org.mockito.ArgumentMatchers.any;
import static org.mockito.ArgumentMatchers.anyString;
import static org.mockito.Mockito.never;
import static org.mockito.Mockito.mock;
import static org.mockito.Mockito.timeout;
import static org.mockito.Mockito.verify;
import static org.mockito.Mockito.when;

import com.fasterxml.jackson.databind.ObjectMapper;
import com.labex.entity.AgentConversation;
import java.nio.charset.StandardCharsets;
import java.util.List;
import java.util.Map;
import org.mockito.ArgumentCaptor;
import org.junit.jupiter.api.Test;
import org.springframework.data.redis.core.StringRedisTemplate;
import org.springframework.data.redis.core.ValueOperations;

class ConversationHotCacheTest {
    @Test
    void missesLoadFromDatabaseAndWriteBackToRedis() {
        StringRedisTemplate redis = mock(StringRedisTemplate.class);
        ValueOperations<String, String> values = mock(ValueOperations.class);
        when(redis.opsForValue()).thenReturn(values);
        when(values.get(anyString())).thenReturn(null);
        ConversationCacheProperties properties = new ConversationCacheProperties();
        ConversationHotCache cache = new ConversationHotCache(redis,
                new ObjectMapper().findAndRegisterModules(), properties);
        List<AgentConversation> expected = List.of(new AgentConversation());

        List<AgentConversation> actual = cache.getConversationList(7, 3, () -> expected);

        assertSame(expected, actual);
        verify(values).set(anyString(), anyString(), any());
    }

    @Test
    void redisFailureFallsBackToDurableLoader() {
        StringRedisTemplate redis = mock(StringRedisTemplate.class);
        ValueOperations<String, String> values = mock(ValueOperations.class);
        when(redis.opsForValue()).thenReturn(values);
        when(values.get(anyString())).thenThrow(new IllegalStateException("redis down"));
        ConversationHotCache cache = new ConversationHotCache(redis,
                new ObjectMapper().findAndRegisterModules(), new ConversationCacheProperties());
        List<AgentConversation> expected = List.of(new AgentConversation());

        assertSame(expected, cache.getConversationList(7, 3, () -> expected));
        verify(redis, never()).delete(anyString());
        verify(values, never()).set(anyString(), anyString(), any());
    }

    @Test
    void listPayloadUsesUtf8ByteLimitAndSkipsOnlyOversizedWrites() {
        List<AgentConversation> expected = List.of(conversation("会话"));
        String serialized = serializedListValue(expected);
        int maxBytes = serialized.getBytes(StandardCharsets.UTF_8).length;

        StringRedisTemplate exactRedis = mockRedisReturningMiss();
        ConversationCacheProperties exactProperties = new ConversationCacheProperties();
        exactProperties.setListMaxValueBytes(maxBytes);
        ConversationHotCache exactCache = cache(exactRedis, exactProperties);
        exactCache.getConversationList(7, 3, () -> expected);

        @SuppressWarnings("unchecked")
        ArgumentCaptor<String> exactValue = ArgumentCaptor.forClass(String.class);
        verify(exactRedis.opsForValue()).set(anyString(), exactValue.capture(), any());
        assertEquals(maxBytes, exactValue.getValue().getBytes(StandardCharsets.UTF_8).length);
        assertTrue(maxBytes > exactValue.getValue().length(), "fixture must contain multi-byte UTF-8");

        StringRedisTemplate oversizedRedis = mockRedisReturningMiss();
        ConversationCacheProperties oversizedProperties = new ConversationCacheProperties();
        oversizedProperties.setListMaxValueBytes(maxBytes - 1);
        cache(oversizedRedis, oversizedProperties).getConversationList(7, 3, () -> expected);

        verify(oversizedRedis.opsForValue(), never()).set(anyString(), anyString(), any());
    }

    @Test
    void oversizedCachedListIsDeletedBeforeReloadingFromDurableSource() {
        List<AgentConversation> stale = List.of(conversation("过期列表"));
        String cachedValue = serializedListValue(stale);
        int maxBytes = cachedValue.getBytes(StandardCharsets.UTF_8).length - 1;
        StringRedisTemplate redis = mock(StringRedisTemplate.class);
        ValueOperations<String, String> values = mock(ValueOperations.class);
        when(redis.opsForValue()).thenReturn(values);
        when(values.get("labex:conversation:list:7:3")).thenReturn(cachedValue);
        ConversationCacheProperties properties = new ConversationCacheProperties();
        properties.setListMaxValueBytes(maxBytes);
        List<AgentConversation> fresh = List.of(conversation("新列表"));
        ConversationHotCache cache = cache(redis, properties);

        List<AgentConversation> actual = cache.getConversationList(7, 3, () -> fresh);

        assertSame(fresh, actual);
        verify(redis).delete("labex:conversation:list:7:3");
    }

    @Test
    void listWithoutTenantIdentityBypassesRedis() {
        StringRedisTemplate redis = mock(StringRedisTemplate.class);
        List<AgentConversation> expected = List.of(conversation("durable"));

        assertSame(expected, cache(redis, new ConversationCacheProperties())
                .getConversationList(null, 3, () -> expected));

        verify(redis, never()).opsForValue();
    }

    @Test
    void invalidationDeletesImmediatelyAndAgainForDoubleDelete() {
        StringRedisTemplate redis = mock(StringRedisTemplate.class);
        ConversationCacheProperties properties = new ConversationCacheProperties();
        properties.setDoubleDeleteDelayMs(0);
        ConversationHotCache cache = new ConversationHotCache(redis,
                new ObjectMapper().findAndRegisterModules(), properties);

        cache.invalidateProject(7, 3);

        verify(redis, timeout(1000).times(2)).delete("labex:conversation:list:7:3");
    }

    private static StringRedisTemplate mockRedisReturningMiss() {
        StringRedisTemplate redis = mock(StringRedisTemplate.class);
        ValueOperations<String, String> values = mock(ValueOperations.class);
        when(redis.opsForValue()).thenReturn(values);
        when(values.get(anyString())).thenReturn(null);
        return redis;
    }

    private static ConversationHotCache cache(StringRedisTemplate redis, ConversationCacheProperties properties) {
        return new ConversationHotCache(redis, new ObjectMapper().findAndRegisterModules(), properties);
    }

    private static AgentConversation conversation(String title) {
        AgentConversation conversation = new AgentConversation();
        conversation.setConversationId("conversation");
        conversation.setStudentId(7);
        conversation.setProjectId(3);
        conversation.setTitle(title);
        conversation.setStatus(1);
        return conversation;
    }

    private static String serializedListValue(List<AgentConversation> conversations) {
        try {
            ObjectMapper mapper = new ObjectMapper().findAndRegisterModules();
            String data = mapper.writeValueAsString(conversations);
            return mapper.writeValueAsString(Map.of("version", "conversation-hot-v1", "data", data));
        } catch (Exception failure) {
            throw new AssertionError(failure);
        }
    }
}
