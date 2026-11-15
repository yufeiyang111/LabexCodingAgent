package com.labex.config;

import static org.assertj.core.api.Assertions.assertThat;

import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import org.junit.jupiter.api.Test;

/**
 * 后端镜像的运行期依赖契约。
 *
 * <p>镜像缺 git 时构建、启动、健康检查全部通过，只有用户点开源码管理才抛
 * {@code Cannot run program "git"}——这类缺陷只能靠对 Dockerfile 的断言拦住。
 */
class BackendImageRuntimeDependenciesTest {

    private static final Path DOCKERFILE = Path.of("..", "deploy", "linux", "backend.Dockerfile");

    private String dockerfile() throws Exception {
        return Files.readString(DOCKERFILE, StandardCharsets.UTF_8).replace("\r\n", "\n");
    }

    @Test
    void runtimeImageInstallsGitWithoutRecommends() throws Exception {
        String content = dockerfile();

        assertThat(content).contains("apt-get install");
        assertThat(content).containsPattern("apt-get install -y --no-install-recommends git\\b|"
                + "apt-get install -y --no-install-recommends git\\s");
        assertThat(content).contains("rm -rf /var/lib/apt/lists/*");
    }

    @Test
    void runtimeImageProvidesWritableHomeForGit() throws Exception {
        String content = dockerfile();

        assertThat(content).as("git 在 HOME 缺失时向 stderr 打 warning，会被 GitCommandRunner 当成输出")
                .containsPattern("ENV HOME=/\\S+");
        assertThat(content).containsPattern("chown -R 1000:1000 /home/\\S+");
    }

    @Test
    void postDeployCheckVerifiesGitInsideTheContainer() throws Exception {
        String script = Files.readString(
                Path.of("..", "deploy", "linux", "post-deploy-check.sh"), StandardCharsets.UTF_8)
                .replace("\r\n", "\n");

        assertThat(script).contains("check_git_runtime");
        assertThat(script).contains("git-http-backend");
        assertThat(script).contains("check_static_resource\n  check_git_runtime");
    }
}
