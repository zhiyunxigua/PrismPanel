package com.xigua.prism.core;

import java.util.ArrayList;
import java.util.List;
import java.util.Map;

/**
 * Lobby bootstrap data injected by the daemon when an instance starts. The
 * proxy decides which lobby to use; the list is informational and lets the
 * server recognize that it is itself a lobby.
 */
public record LobbySettings(boolean lobby, List<String> servers) {
    public static LobbySettings fromSystem() {
        return from(System.getenv());
    }

    static LobbySettings from(Map<String, String> environment) {
        boolean lobby = Boolean.parseBoolean(trim(environment.get("PRISM_IS_LOBBY")));
        List<String> servers = new ArrayList<>();
        String raw = environment.get("PRISM_LOBBY_SERVERS");
        if (raw != null) {
            for (String value : raw.split(",")) {
                String instanceId = value.trim();
                if (instanceId.isEmpty() || instanceId.length() > 64 || servers.contains(instanceId)) {
                    continue;
                }
                servers.add(instanceId);
            }
        }
        return new LobbySettings(lobby, List.copyOf(servers));
    }

    private static String trim(String value) {
        return value == null ? "" : value.trim();
    }
}
