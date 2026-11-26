package com.labex.labexagent.device;

import com.baomidou.mybatisplus.core.conditions.query.LambdaQueryWrapper;
import com.baomidou.mybatisplus.core.conditions.update.LambdaUpdateWrapper;
import com.labex.entity.AgentDevicePairCode;
import com.labex.mapper.AgentDevicePairCodeMapper;
import java.time.LocalDateTime;
import java.util.List;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.stereotype.Service;
import org.springframework.transaction.annotation.Transactional;

/**
 * 配对码的签发与消费（规划 §4.7 次选流程）。
 *
 * <p>配对码是"把一台新设备注册到我的账号下"的唯一凭据，所以三件事必须同时成立：
 * <b>短期</b>（5 分钟）、<b>单次</b>（消费即作废）、<b>不落明文</b>（只存哈希）。
 * 少任何一条都会让"猜码"变成可行路径。
 *
 * <p>消费是一次条件更新：{@code UPDATE ... WHERE code_hash=? AND used_at IS NULL AND expires_at>?}。
 * 用"更新影响行数是否为 1"判定成功，而不是先查后改——两个 daemon 同时提交同一个码时，
 * 先查后改会让两台都通过。
 */
@Service
public class DevicePairCodeService {

    private static final Logger log = LoggerFactory.getLogger(DevicePairCodeService.class);

    /** 消费结果。{@link #OK} 之外的原因都要能告诉用户"下一步做什么"。 */
    public enum ConsumeResult {
        /** 消费成功。 */
        OK,
        /** 码不存在（或已被清理）。 */
        UNKNOWN,
        /** 已过期。 */
        EXPIRED,
        /** 已被使用。 */
        ALREADY_USED
    }

    /** 消费成功后拿到的归属用户。 */
    public record ConsumeOutcome(ConsumeResult result, Integer userId) {
    }

    private final AgentDevicePairCodeMapper mapper;
    private final AgentDeviceProperties properties;

    public DevicePairCodeService(AgentDevicePairCodeMapper mapper, AgentDeviceProperties properties) {
        this.mapper = mapper;
        this.properties = properties;
    }

    /**
     * 为一个用户签发配对码。返回明文（只在这一次出现）。
     *
     * <p>超出并发上限时先作废最旧的未使用码：用户换机器时不该被"先清理旧的"挡住，
     * 但也不能让码无限累积成可枚举空间。
     */
    @Transactional
    public String issue(Integer userId) {
        LocalDateTime now = LocalDateTime.now();
        List<AgentDevicePairCode> active = mapper.selectList(new LambdaQueryWrapper<AgentDevicePairCode>()
                .eq(AgentDevicePairCode::getUserId, userId)
                .isNull(AgentDevicePairCode::getUsedAt)
                .gt(AgentDevicePairCode::getExpiresAt, now)
                .orderByAsc(AgentDevicePairCode::getCreatedAt));
        int excess = active.size() - properties.getMaxActivePairCodes() + 1;
        for (int index = 0; index < excess && index < active.size(); index++) {
            // 用 used_at 标记作废而不是删除：审计上要能回答"这个码为什么失效了"。
            mapper.update(null, new LambdaUpdateWrapper<AgentDevicePairCode>()
                    .eq(AgentDevicePairCode::getId, active.get(index).getId())
                    .set(AgentDevicePairCode::getUsedAt, now));
        }

        String code = DeviceCredentials.newPairCode();
        AgentDevicePairCode row = new AgentDevicePairCode();
        row.setUserId(userId);
        row.setCodeHash(DeviceCredentials.digest(code));
        row.setExpiresAt(now.plus(properties.getPairCodeTtl()));
        row.setCreatedAt(now);
        mapper.insert(row);
        log.info("DEVICE_PAIR_CODE_ISSUED userId={} pairCodeId={} expiresAt={}",
                userId, row.getId(), row.getExpiresAt());
        return code;
    }

    /**
     * 消费一个配对码。
     *
     * <p>成功与否只看"条件更新影响了 1 行"。先查再改会让两个并发请求同时通过：
     * 两个 daemon 各自读到 {@code used_at IS NULL}，然后各自更新，都认为自己成功了。
     */
    @Transactional
    public ConsumeOutcome consume(String code) {
        if (code == null || code.isBlank()) {
            return new ConsumeOutcome(ConsumeResult.UNKNOWN, null);
        }
        String normalized = code.trim().toUpperCase().replace("-", "").replace(" ", "");
        String hash = DeviceCredentials.digest(normalized);
        LocalDateTime now = LocalDateTime.now();

        AgentDevicePairCode row = mapper.selectOne(new LambdaQueryWrapper<AgentDevicePairCode>()
                .eq(AgentDevicePairCode::getCodeHash, hash));
        if (row == null) {
            return new ConsumeOutcome(ConsumeResult.UNKNOWN, null);
        }
        if (row.getUsedAt() != null) {
            return new ConsumeOutcome(ConsumeResult.ALREADY_USED, null);
        }
        if (row.getExpiresAt().isBefore(now)) {
            return new ConsumeOutcome(ConsumeResult.EXPIRED, null);
        }

        int updated = mapper.update(null, new LambdaUpdateWrapper<AgentDevicePairCode>()
                .eq(AgentDevicePairCode::getId, row.getId())
                .isNull(AgentDevicePairCode::getUsedAt)
                .gt(AgentDevicePairCode::getExpiresAt, now)
                .set(AgentDevicePairCode::getUsedAt, now));
        if (updated != 1) {
            // 条件更新没命中：这一瞬间被别人消费了，或者刚刚过期。
            // 重新读一次只是为了给出准确原因，判定仍以更新结果为准。
            AgentDevicePairCode after = mapper.selectById(row.getId());
            ConsumeResult reason = after == null || after.getUsedAt() != null
                    ? ConsumeResult.ALREADY_USED : ConsumeResult.EXPIRED;
            return new ConsumeOutcome(reason, null);
        }
        log.info("DEVICE_PAIR_CODE_CONSUMED userId={} pairCodeId={}", row.getUserId(), row.getId());
        return new ConsumeOutcome(ConsumeResult.OK, row.getUserId());
    }

    /** 清理过期很久的配对码行。保留窗口是 TTL + 1 小时，够排障查一次。 */
    public int purgeStale() {
        LocalDateTime cutoff = LocalDateTime.now().minus(properties.pairCodeRetention());
        return mapper.delete(new LambdaQueryWrapper<AgentDevicePairCode>()
                .lt(AgentDevicePairCode::getCreatedAt, cutoff));
    }

    /** 配对码有效期（秒），供前端展示倒计时。 */
    public long ttlSeconds() {
        return properties.getPairCodeTtl().toSeconds();
    }
}
