package com.labex.labexagent.git;

import java.util.LinkedHashMap;
import java.util.Map;

/**
 * 一次提交的作者与提交者身份。
 *
 * <p>仓库本地配置里的 {@code user.name}/{@code user.email} 是兜底身份（{@code Labex Agent}），
 * 用于终端命令、Agent 工具以及回滚提交——这些路径没有「当前登录用户」这层上下文。
 * 面板提交则通过 {@code GIT_AUTHOR_*} / {@code GIT_COMMITTER_*} 环境变量覆盖，
 * 让提交图能区分「用户提交」与「系统生成」。
 *
 * <p>邮箱用 {@code <userId>@labex.local}：用户可能没有邮箱，而 git 需要一个可解析的地址；
 * 这个域名不会外发（clone 端点是只读的，也不做 push）。
 */
public record ProjectGitIdentity(String name, String email) {

    public ProjectGitIdentity {
        if (name == null || name.isBlank()) {
            throw new IllegalArgumentException("commit identity name is required");
        }
        if (email == null || email.isBlank()) {
            throw new IllegalArgumentException("commit identity email is required");
        }
        name = name.trim();
        email = email.trim();
    }

    /** 由用户资料构造：优先显示名，回落用户名；邮箱缺失时用本地占位地址。 */
    public static ProjectGitIdentity of(Integer userId, String displayName, String username, String email) {
        String name = firstNonBlank(displayName, username, userId == null ? null : "用户 " + userId);
        String address = firstNonBlank(email, userId == null ? null : userId + "@labex.local");
        return new ProjectGitIdentity(name, address);
    }

    /** git 读取的四个环境变量：author 决定「谁写的」，committer 决定「谁提交的」。 */
    public Map<String, String> environment() {
        Map<String, String> environment = new LinkedHashMap<>();
        environment.put("GIT_AUTHOR_NAME", name);
        environment.put("GIT_AUTHOR_EMAIL", email);
        environment.put("GIT_COMMITTER_NAME", name);
        environment.put("GIT_COMMITTER_EMAIL", email);
        return environment;
    }

    private static String firstNonBlank(String... values) {
        for (String value : values) {
            if (value != null && !value.isBlank()) {
                return value.trim();
            }
        }
        return null;
    }
}
