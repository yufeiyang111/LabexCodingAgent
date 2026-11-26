package com.labex.config;

import com.labex.labexagent.device.DeviceChannelHandler;
import com.labex.labexagent.terminal.TerminalHandshakeInterceptor;
import com.labex.labexagent.terminal.TerminalWebSocketHandler;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.List;
import org.springframework.context.annotation.Configuration;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.web.socket.config.annotation.EnableWebSocket;
import org.springframework.web.socket.config.annotation.WebSocketConfigurer;
import org.springframework.web.socket.config.annotation.WebSocketHandlerRegistry;

@Configuration
@EnableWebSocket
public class WebSocketConfig implements WebSocketConfigurer {

    private final TerminalWebSocketHandler terminalHandler;
    private final TerminalHandshakeInterceptor handshakeInterceptor;
    private final DeviceChannelHandler deviceChannelHandler;
    private final String[] allowedOriginPatterns;

    public WebSocketConfig(
            TerminalWebSocketHandler terminalHandler,
            TerminalHandshakeInterceptor handshakeInterceptor,
            DeviceChannelHandler deviceChannelHandler,
            @Value("${labex-agent.websocket.allowed-origins:http://localhost:3000,http://127.0.0.1:3000}") String allowedOrigins) {
        this.terminalHandler = terminalHandler;
        this.handshakeInterceptor = handshakeInterceptor;
        this.deviceChannelHandler = deviceChannelHandler;
        this.allowedOriginPatterns = resolveAllowedOriginPatterns(allowedOrigins);
    }

    private static String[] resolveAllowedOriginPatterns(String allowedOrigins) {
        List<String> patterns = new ArrayList<>();
        if (allowedOrigins != null && !allowedOrigins.isBlank()) {
            Arrays.stream(allowedOrigins.split(","))
                    .map(String::trim)
                    .filter(origin -> !origin.isBlank())
                    .forEach(patterns::add);
        }
        // 允许开发环境下常见的 Origin 模式，兼容不同端口的开发服务器与代理
        if (!patterns.contains("http://localhost:*")) patterns.add("http://localhost:*");
        if (!patterns.contains("http://127.0.0.1:*")) patterns.add("http://127.0.0.1:*");
        if (!patterns.contains("http://localhost:3000")) patterns.add("http://localhost:3000");
        if (!patterns.contains("http://127.0.0.1:3000")) patterns.add("http://127.0.0.1:3000");
        return patterns.toArray(String[]::new);
    }

    @Override
    public void registerWebSocketHandlers(WebSocketHandlerRegistry registry) {
        registry.addHandler(terminalHandler, "/ws/terminal")
                .addInterceptors(handshakeInterceptor)
                .setAllowedOriginPatterns(allowedOriginPatterns);
        // 设备通道：daemon 主动连接的出站长连接。
        //
        // 这里**不加**握手拦截器也不校验 Origin：调用方是 Go 程序，不是浏览器，
        // 没有 Origin 头，凭据在连接建立后的 auth.hello 里交换（见 DeviceChannelHandler
        // 的类注释：refresh token 不能放进 URL，会落进代理访问日志）。
        // 鉴权失败会返回 auth.error 并以 4401 关闭，不会进入稳态。
        registry.addHandler(deviceChannelHandler, "/ws/device")
                .setAllowedOriginPatterns("*");
    }
}
