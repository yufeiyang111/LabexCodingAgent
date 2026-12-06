package com.labex.config;

import static org.assertj.core.api.Assertions.assertThat;

import java.lang.reflect.Constructor;
import java.util.ArrayList;
import java.util.List;
import org.junit.jupiter.api.Test;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.context.annotation.ClassPathScanningCandidateComponentProvider;
import org.springframework.core.type.filter.AnnotationTypeFilter;
import org.springframework.stereotype.Component;
import org.springframework.stereotype.Controller;
import org.springframework.stereotype.Repository;
import org.springframework.stereotype.Service;
import org.springframework.web.bind.annotation.RestController;

/**
 * Spring 无法为"多个构造器且没有 @Autowired"的 bean 选构造器，启动期直接抛
 * {@code No default constructor found}。本仓库没有 {@code @SpringBootTest}，
 * 这类错误只能等到真实启动才暴露，所以在编译期用同一套判据先拦住。
 *
 * <p>判据与 Spring 一致：单构造器、或任一构造器标了 {@code @Autowired}、
 * 或存在无参构造器，三者满足其一即可自动装配。
 */
class BeanConstructorWiringTest {

    private static final List<Class<? extends java.lang.annotation.Annotation>> BEAN_ANNOTATIONS = List.of(
            Component.class, Service.class, Repository.class, Controller.class, RestController.class);

    @Test
    void everyBeanHasASpringResolvableConstructor() throws Exception {
        ClassPathScanningCandidateComponentProvider scanner =
                new ClassPathScanningCandidateComponentProvider(false);
        for (var annotation : BEAN_ANNOTATIONS) {
            scanner.addIncludeFilter(new AnnotationTypeFilter(annotation));
        }

        List<String> unresolvable = new ArrayList<>();
        for (var candidate : scanner.findCandidateComponents("com.labex")) {
            Class<?> type = Class.forName(candidate.getBeanClassName());
            if (type.isInterface() || type.isAnnotation() || type.isEnum()) {
                continue;
            }
            Constructor<?>[] constructors = type.getDeclaredConstructors();
            if (constructors.length <= 1) {
                continue;
            }
            boolean annotated = false;
            boolean noArg = false;
            for (Constructor<?> constructor : constructors) {
                annotated |= constructor.isAnnotationPresent(Autowired.class);
                noArg |= constructor.getParameterCount() == 0;
            }
            if (!annotated && !noArg) {
                unresolvable.add(type.getName());
            }
        }

        assertThat(unresolvable)
                .as("这些 bean 有多个构造器但没有任何一个标 @Autowired，Spring 会在启动期报 No default constructor found")
                .isEmpty();
    }
}
