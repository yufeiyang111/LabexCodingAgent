package com.labex.labexagent.git;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import com.labex.entity.StudentProject;
import com.labex.labexagent.workspace.WorkspaceLeaseService;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * 用户 git 提交的端到端行为：未提交改动、暂存、提交、历史、回滚。
 *
 * <p>回滚语义是本类重点：回滚必须新增一条 Revert 提交，让历史保持完整、回滚本身可撤销。
 */
class ProjectGitServiceTest {

    @TempDir
    Path workspace;

    private StudentProject project;
    private ProjectGitService service;
    private ProjectGitHistoryService history;

    @BeforeEach
    void setUp() {
        project = new StudentProject();
        project.setProjectId(91);
        project.setWorkspacePath(workspace.toString());
        GitCommandRunner git = new GitCommandRunner();
        ProjectGitRepository repository = new ProjectGitRepository(git);
        ProjectGitProperties properties = new ProjectGitProperties();
        service = new ProjectGitService(git, repository, properties, new WorkspaceLeaseService());
        history = new ProjectGitHistoryService(git, repository, properties);
    }

    @Test
    void reportsUnstagedAndStagedChangesSeparately() throws Exception {
        write("src/Main.java", "class Main {}\n");
        write("README.md", "# project\n");
        service.stage(project, List.of());
        service.commit(project, "initial");

        write("src/Main.java", "class Main { int value; }\n");
        write("src/Added.java", "class Added {}\n");
        service.stage(project, List.of("src/Main.java"));

        ProjectGitDtos.StatusView status = service.status(project);

        assertThat(status.initialized()).isTrue();
        assertThat(status.stagedCount()).isEqualTo(1);
        assertThat(status.unstagedCount()).isEqualTo(1);
        assertThat(status.entries())
                .anySatisfy(entry -> {
                    assertThat(entry.path()).isEqualTo("src/Main.java");
                    assertThat(entry.status()).isEqualTo("M");
                    assertThat(entry.staged()).isTrue();
                })
                .anySatisfy(entry -> {
                    assertThat(entry.path()).isEqualTo("src/Added.java");
                    assertThat(entry.status()).isEqualTo("??");
                    assertThat(entry.staged()).isFalse();
                });
    }

    @Test
    void commitHistoryIsNewestFirstAndPaged() throws Exception {
        write("a.txt", "one\n");
        service.stage(project, List.of());
        service.commit(project, "first");
        write("a.txt", "two\n");
        service.stage(project, List.of());
        service.commit(project, "second");

        ProjectGitDtos.CommitPage page = history.commits(project, null, 1);

        assertThat(page.commits()).hasSize(1);
        assertThat(page.commits().get(0).message()).isEqualTo("second");
        assertThat(page.nextBefore()).isEqualTo(page.commits().get(0).sha());

        ProjectGitDtos.CommitPage next = history.commits(project, page.nextBefore(), 1);
        assertThat(next.commits()).hasSize(1);
        assertThat(next.commits().get(0).message()).isEqualTo("first");
        assertThat(next.nextBefore()).isNull();
    }

    @Test
    void commitHistoryIsEmptyBeforeTheFirstCommit() throws Exception {
        write("src/Main.java", "class Main {}\n");
        // 首次打开源码管理面板就会走到 status：它建库，但没有提交。
        service.status(project);

        ProjectGitDtos.CommitPage page = history.commits(project, null, 10);

        assertThat(page.commits()).isEmpty();
        assertThat(page.nextBefore()).isNull();
    }

    @Test
    void commitDetailListsFilesWithLineCounts() throws Exception {
        write("src/Main.java", "class Main {}\n");
        service.stage(project, List.of());
        service.commit(project, "initial");
        write("src/Main.java", "class Main {}\nclass Extra {}\n");
        service.stage(project, List.of());
        ProjectGitDtos.CommitResult result = service.commit(project, "add Extra");

        ProjectGitDtos.CommitDetail detail = history.commitDetail(project, result.sha());

        assertThat(detail.commit().message()).isEqualTo("add Extra");
        assertThat(detail.files()).hasSize(1);
        assertThat(detail.files().get(0).path()).isEqualTo("src/Main.java");
        assertThat(detail.files().get(0).status()).isEqualTo("M");
        assertThat(detail.files().get(0).additions()).isEqualTo(1);
        assertThat(detail.files().get(0).deletions()).isZero();
    }

    @Test
    void revertAddsANewCommitInsteadOfRewritingHistory() throws Exception {
        write("a.txt", "one\n");
        service.stage(project, List.of());
        String first = service.commit(project, "first").sha();
        write("a.txt", "two\n");
        service.stage(project, List.of());
        service.commit(project, "second");

        ProjectGitDtos.CommitResult reverted = service.revert(project, first);

        assertThat(Files.readString(workspace.resolve("a.txt"))).isEqualTo("one\n");
        assertThat(reverted.message()).isEqualTo("Revert \"first\"");
        ProjectGitDtos.CommitPage page = history.commits(project, null, 10);
        assertThat(page.commits()).hasSize(3);
        assertThat(page.commits().get(0).sha()).isEqualTo(reverted.sha());
        assertThat(page.commits().get(1).message()).isEqualTo("second");
        assertThat(page.commits().get(2).message()).isEqualTo("first");
    }

    @Test
    void revertRefusesWhenTheWorkspaceHasUncommittedChanges() throws Exception {
        write("a.txt", "one\n");
        service.stage(project, List.of());
        String first = service.commit(project, "first").sha();
        write("a.txt", "two\n");
        service.stage(project, List.of());
        service.commit(project, "second");
        write("a.txt", "work in progress\n");

        assertThatThrownBy(() -> service.revert(project, first))
                .isInstanceOf(ProjectGitService.ProjectGitException.class)
                .hasMessageContaining("未提交改动");
        assertThat(Files.readString(workspace.resolve("a.txt"))).isEqualTo("work in progress\n");
    }

    @Test
    void revertRefusesWhenAlreadyAtTheTargetCommit() throws Exception {
        write("a.txt", "one\n");
        service.stage(project, List.of());
        String first = service.commit(project, "first").sha();

        assertThatThrownBy(() -> service.revert(project, first))
                .isInstanceOf(ProjectGitService.ProjectGitException.class)
                .hasMessageContaining("无需回滚");
    }

    @Test
    void commitRefusesWithoutStagedChanges() throws Exception {
        write("a.txt", "one\n");

        assertThatThrownBy(() -> service.commit(project, "empty"))
                .isInstanceOf(ProjectGitService.ProjectGitException.class)
                .hasMessageContaining("没有已暂存的改动");
    }

    @Test
    void commitRefusesBlankMessage() {
        assertThatThrownBy(() -> service.commit(project, "   "))
                .isInstanceOf(ProjectGitService.ProjectGitException.class)
                .hasMessageContaining("提交信息不能为空");
    }

    @Test
    void statusListsFilesBeforeTheFirstCommit() throws Exception {
        write("src/Main.java", "class Main {}\n");

        ProjectGitDtos.StatusView status = service.status(project);

        assertThat(status.initialized()).isFalse();
        assertThat(status.entries()).extracting(ProjectGitDtos.StatusEntry::path).contains("src/Main.java");
        assertThat(status.entries()).allSatisfy(entry -> {
            assertThat(entry.status()).isEqualTo("??");
            assertThat(entry.staged()).isFalse();
        });
    }

    @Test
    void statusIgnoresPathsOutsideTheVersionControlScope() throws Exception {
        write("node_modules/pkg/index.js", "module.exports = 1;\n");
        write("src/Main.java", "class Main {}\n");

        ProjectGitDtos.StatusView status = service.status(project);

        assertThat(status.entries()).extracting(ProjectGitDtos.StatusEntry::path)
                .contains("src/Main.java")
                .doesNotContain("node_modules/pkg/index.js");
    }

    @Test
    void stageAcceptsMorePathsThanTheCommandLineLimit() throws Exception {
        // 300 条长路径的 pathspec 已超过 5 万字符：Windows 命令行上限 32767，
        // ProcessBuilder 在 create 阶段直接抛 CreateProcess error=206，git 根本没启动。
        List<String> paths = longPaths(300);

        service.stage(project, paths);

        assertThat(service.status(project).stagedCount()).isEqualTo(300);
    }

    @Test
    void statusListsEveryChangedFileBeyondTheOutputCap() throws Exception {
        // 固定 120k 字符的输出上限在 1000 个文件左右切断清单：面板只显示前 970 个，
        // 剩下的文件既看不见也勾不上。上限必须按条目数算。
        longPaths(700);

        ProjectGitDtos.StatusView status = service.status(project);

        assertThat(status.entries()).hasSize(700);
    }

    @Test
    void commitReportsEveryFileInALargeInitialCommit() throws Exception {
        // countFiles 曾经用 diff-tree 的完整清单，同样撞上 120k 上限，提交成功但提示的文件数偏少。
        longPaths(700);
        service.stage(project, List.of());

        ProjectGitDtos.CommitResult result = service.commit(project, "initial import");

        assertThat(result.fileCount()).isEqualTo(700);
        assertThat(history.commitDetail(project, result.sha()).files()).hasSize(700);
    }

    @Test
    void stageRejectsEscapingPaths() {
        assertThatThrownBy(() -> service.stage(project, List.of("../outside.txt")))
                .isInstanceOf(ProjectGitService.ProjectGitException.class)
                .hasMessageContaining("工作区相对路径");
    }

    /**
     * 面板提交必须记在当前用户名下：否则提交图里所有提交都叫「Labex Agent」，
     * 用户分不清哪条是自己提交的、哪条是回滚生成的。
     */
    @Test
    void panelCommitUsesTheSuppliedIdentity() throws Exception {
        write("a.txt", "one\n");
        service.stage(project, List.of());

        ProjectGitDtos.CommitResult result = service.commit(project, "my change",
                ProjectGitIdentity.of(7, "张三", "zhangsan", "zhangsan@example.com"));

        ProjectGitDtos.CommitPage page = history.commits(project, null, 5);
        assertThat(page.commits().get(0).sha()).isEqualTo(result.sha());
        assertThat(page.commits().get(0).authorName()).isEqualTo("张三");
    }

    /** 不传身份时走兜底身份，回滚提交走的也是这条路。 */
    @Test
    void commitWithoutIdentityFallsBackToTheRepositoryDefault() throws Exception {
        write("a.txt", "one\n");
        service.stage(project, List.of());

        service.commit(project, "fallback");

        assertThat(history.commits(project, null, 5).commits().get(0).authorName())
                .isEqualTo(ProjectGitRepository.COMMITTER_NAME);
    }

    /** 仓库不再持有 user.name/user.email，兜底身份只写在沙箱 HOME 的 gitconfig 里。 */
    @Test
    void repositoryConfigNoLongerPinsTheCommitterIdentity() throws Exception {
        service.status(project);

        Path config = workspace.resolve(".labex/git-snapshots/config");
        assertThat(Files.readString(config)).doesNotContain("[user]");
        assertThat(ProjectGitRepository.globalConfigFile(workspace)).exists();
    }

    /**
     * 用户在终端里设的全局身份必须生效，不能被仓库配置压掉。
     *
     * <p>用沙箱 HOME 作为 {@code GIT_CONFIG_GLOBAL}：开发机自己的 git 身份不参与这条断言。
     */
    @Test
    void terminalCommitUsesTheUserGlobalIdentity() throws Exception {
        service.status(project);
        Path fallbackConfig = ProjectGitRepository.globalConfigFile(workspace);
        Files.writeString(fallbackConfig,
                "[user]\n\tname = Li Si\n\temail = lisi@example.com\n", StandardCharsets.UTF_8);
        write("a.txt", "one\n");
        service.stage(project, List.of("a.txt"));

        ProcessBuilder commit = new ProcessBuilder("git", "commit", "-m", "terminal commit")
                .directory(workspace.toFile())
                .redirectErrorStream(true);
        commit.environment().put("GIT_CONFIG_GLOBAL", fallbackConfig.toString());
        assertThat(commit.start().waitFor()).isZero();

        assertThat(history.commits(project, null, 5).commits().get(0).authorName()).isEqualTo("Li Si");
    }

    /** 早期版本把兜底身份写进了仓库 local 配置，升级后要清掉，否则用户全局身份仍然被压。 */
    @Test
    void legacyCommitterIdentityIsClearedFromRepositoryConfig() throws Exception {
        service.status(project);
        Path gitDir = workspace.resolve(".labex/git-snapshots");
        new ProcessBuilder("git", "--git-dir", gitDir.toString(), "config", "--local",
                "user.name", ProjectGitRepository.COMMITTER_NAME).start().waitFor();
        // 让配置缓存失效：删掉 HEAD 后重新初始化
        Files.delete(gitDir.resolve("HEAD"));
        service.status(project);

        assertThat(Files.readString(gitDir.resolve("config"))).doesNotContain("user.name");
    }

    @Test
    void commitMessageWithQuotesAndColonsSurvivesIntact() throws Exception {
        // Windows 上 ProcessBuilder 对含内嵌双引号的 -m 参数转义不完整，
        // 会把 Revert "abc" 拆成多个 argv，git 把后半段当 pathspec 报错。
        write("a.txt", "one\n");
        service.stage(project, List.of());
        String message = "Revert \"Initial import: blog project sources\"";
        ProjectGitDtos.CommitResult result = service.commit(project, message);

        assertThat(result.message()).isEqualTo(message);
        assertThat(history.commits(project, null, 5).commits().get(0).message()).isEqualTo(message);
    }

    @Test
    void commitMessageWithMultipleLinesIsPreserved() throws Exception {
        write("a.txt", "one\n");
        service.stage(project, List.of());
        String message = "feat: add file\n\nBody line with \"quotes\" and: colons.";

        service.commit(project, message);

        assertThat(history.commits(project, null, 5).commits().get(0).message()).isEqualTo("feat: add file");
        ProjectGitDtos.CommitDetail detail = history.commitDetail(project,
                history.commits(project, null, 5).commits().get(0).sha());
        assertThat(detail.commit().message()).isEqualTo("feat: add file");
    }

    @Test
    void workingDiffShowsUncommittedChanges() throws Exception {
        write("a.txt", "one\n");
        service.stage(project, List.of());
        service.commit(project, "first");
        write("a.txt", "one\ntwo\n");

        String diff = history.workingDiff(project, "a.txt");

        assertThat(diff).contains("+two");
    }

    @Test
    void workingDiffShowsTheWholeFileBeforeTheFirstCommit() throws Exception {
        write("src/Main.java", "class Main {}\n");
        service.status(project);

        String diff = history.workingDiff(project, "src/Main.java");

        assertThat(diff).contains("new file mode").contains("+class Main {}");
    }

    @Test
    void workingDiffShowsUntrackedFileAsAddedAfterTheFirstCommit() throws Exception {
        write("a.txt", "one\n");
        service.stage(project, List.of());
        service.commit(project, "first");
        write("b.txt", "brand new\n");

        String diff = history.workingDiff(project, "b.txt");

        assertThat(diff).contains("new file mode").contains("+brand new");
    }

    @Test
    void workingDiffShowsBinaryFileAsASingleNotice() throws Exception {
        Files.write(workspace.resolve("data.bin"), new byte[] {0, 1, 2, 3, 0, 5});
        service.status(project);

        String diff = history.workingDiff(project, "data.bin");

        assertThat(diff).contains("Binary files").doesNotContain("GIT binary patch");
    }

    /**
     * 生成路径总长明显超过 32767 字符（也超过 120k 字符输出上限）的文件，
     * 模拟「一次全选提交上千个文件」。路径本身压到两级目录、文件名长，创建成本才够低。
     */
    private List<String> longPaths(int count) throws Exception {
        List<String> paths = new java.util.ArrayList<>();
        String filler = "x".repeat(150);
        for (int index = 0; index < count; index++) {
            String path = "src/ServiceComponentTest" + index + filler + ".java";
            write(path, "class C" + index + " {}\n");
            paths.add(path);
        }
        return paths;
    }
    private void write(String relativePath, String content) throws Exception {
        Path target = workspace.resolve(relativePath);
        Files.createDirectories(target.getParent());
        Files.writeString(target, content);
    }
}
