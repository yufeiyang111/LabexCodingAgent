package com.labex.config;

import org.springframework.context.annotation.Bean;
import org.springframework.context.annotation.Configuration;
import org.springframework.security.config.annotation.method.configuration.EnableMethodSecurity;
import org.springframework.security.config.annotation.web.builders.HttpSecurity;
import org.springframework.security.config.annotation.web.configuration.EnableWebSecurity;
import org.springframework.security.config.http.SessionCreationPolicy;
import org.springframework.security.crypto.bcrypt.BCryptPasswordEncoder;
import org.springframework.security.crypto.password.PasswordEncoder;
import org.springframework.security.web.SecurityFilterChain;
import org.springframework.security.web.authentication.UsernamePasswordAuthenticationFilter;
import org.springframework.web.cors.CorsConfiguration;
import org.springframework.web.cors.CorsConfigurationSource;
import org.springframework.web.cors.UrlBasedCorsConfigurationSource;

import com.labex.filter.JwtAuthenticationFilter;

import jakarta.servlet.DispatcherType;
import java.util.Arrays;
import java.util.List;
import org.springframework.beans.factory.annotation.Value;

/**
 * 安全配置类
 */
@Configuration
@EnableWebSecurity
@EnableMethodSecurity
public class SecurityConfig {

    private final JwtAuthenticationFilter jwtAuthenticationFilter;

    @Value("${labex-agent.cors.allowed-origins:}")
    private String configuredAllowedOrigins;

    public SecurityConfig(JwtAuthenticationFilter jwtAuthenticationFilter) {
        this.jwtAuthenticationFilter = jwtAuthenticationFilter;
    }

    @Bean
    public PasswordEncoder passwordEncoder() {
        return new BCryptPasswordEncoder();
    }

    @Bean
    public CorsConfigurationSource corsConfigurationSource() {
        CorsConfiguration configuration = new CorsConfiguration();
        List<String> explicitOrigins = explicitOrigins();
        if (explicitOrigins == null) {
            // 本地开发历史行为：全 origin + credentials。
            configuration.setAllowedOriginPatterns(Arrays.asList("*"));
        } else {
            // 生产：只允许显式配置的来源；ProductionStartupValidator 保证它们都是 HTTPS 域名。
            configuration.setAllowedOrigins(explicitOrigins);
        }
        configuration.setAllowedMethods(Arrays.asList("GET", "POST", "PUT", "DELETE", "OPTIONS"));
        configuration.setAllowedHeaders(Arrays.asList("*"));
        configuration.setAllowCredentials(true);
        configuration.setMaxAge(3600L);

        UrlBasedCorsConfigurationSource source = new UrlBasedCorsConfigurationSource();
        source.registerCorsConfiguration("/**", configuration);
        return source;
    }

    private List<String> explicitOrigins() {
        if (configuredAllowedOrigins == null || configuredAllowedOrigins.isBlank()) {
            return null;
        }
        List<String> origins = Arrays.stream(configuredAllowedOrigins.split(","))
                .map(String::trim)
                .filter(origin -> !origin.isBlank())
                .toList();
        return origins.isEmpty() ? null : origins;
    }

    @Bean
    public SecurityFilterChain filterChain(HttpSecurity http) throws Exception {
        http
                .csrf(csrf -> csrf.disable())
                .cors(cors -> cors.configurationSource(corsConfigurationSource()))
                .sessionManagement(session -> session
                        .sessionCreationPolicy(SessionCreationPolicy.STATELESS))
                .authorizeHttpRequests(auth -> auth
                        .dispatcherTypeMatchers(DispatcherType.ASYNC, DispatcherType.ERROR).permitAll()
                        .requestMatchers("/auth/**").permitAll()
                        .requestMatchers("/error").permitAll()
                        .requestMatchers("/preview/**").permitAll()
                        .requestMatchers("/ws/**").permitAll()
                        .requestMatchers("/ops/**").permitAll()
                        // git 客户端无法附加 JWT 头，clone 端点由 URL 里的短期只读令牌自证；
                        // 令牌校验在 ProjectGitHttpController 里，失败一律 401。
                        .requestMatchers("/git/**").permitAll()
                        // 同步数据面下载由 daemon 直接 GET，鉴权是 URL 里的短期票据
                        // （绑定设备 + 包哈希 + 10 分钟有效），校验在 SyncDownloadController。
                        .requestMatchers("/sync/download/**").permitAll()
                        // 设备注册由 daemon 调用，此时它还没有任何用户凭据——这正是它
                        // 用配对码换凭据的入口。其余 /devices/** 仍要求 JWT（设备管理页）。
                        .requestMatchers("/devices/register").permitAll()
                        // 教程是公开内容：控制器只返回已发布（listPublished / getPublished）的文档，
                        // 前端路由也声明为不需要登录，故此处一并放行，否则未登录访客会拿到 403。
                        .requestMatchers("/tutorials", "/tutorials/**").permitAll()
                        .anyRequest().authenticated())
                .addFilterBefore(jwtAuthenticationFilter, UsernamePasswordAuthenticationFilter.class);

        return http.build();
    }
}
