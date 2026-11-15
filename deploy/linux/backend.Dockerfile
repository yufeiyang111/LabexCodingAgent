# 后端运行镜像只接收已经构建好的 JAR，避免在 2GB 服务器上现场编译。
# Worker 通过本机 Docker CLI 创建一次性隔离容器，因此只复制 CLI，不复制 daemon。
FROM docker:29-cli AS docker-cli

FROM eclipse-temurin:17-jre

# git 是运行期依赖，不是构建工具：项目版本库（status/stage/commit/log/diff）、Agent 改动快照、
# background run worktree，以及 clone 用的 git-http-backend，全部通过子进程调用它。
# 基础镜像不带 git，缺了它构建照样成功，只有用户点开源码管理时才抛 Cannot run program "git"。
RUN apt-get update \
    && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends git \
    && rm -rf /var/lib/apt/lists/*

RUN if ! id -u 1000 >/dev/null 2>&1; then \
        useradd --system --uid 1000 --create-home --shell /usr/sbin/nologin labex; \
    fi \
    && mkdir -p /home/labex \
    && chown -R 1000:1000 /home/labex

WORKDIR /app
COPY --from=docker-cli /usr/local/bin/docker /usr/local/bin/docker
COPY *.jar /app/labex-agent.jar

RUN chown -R 1000:1000 /app
USER 1000:1000

# git 在 HOME 为空时会向 stderr 打 warning，而 GitCommandRunner 把 stderr 并入 stdout 解析，
# 那条 warning 会被当成 porcelain 条目。给一个固定且可写的 HOME。
ENV HOME=/home/labex
ENV JAVA_TOOL_OPTIONS="-XX:MaxRAMPercentage=65 -XX:InitialRAMPercentage=20 -Djava.io.tmpdir=/tmp"

EXPOSE 8080
ENTRYPOINT ["java", "-jar", "/app/labex-agent.jar"]
