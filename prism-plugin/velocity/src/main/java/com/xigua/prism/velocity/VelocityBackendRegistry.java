package com.xigua.prism.velocity;

import com.velocitypowered.api.proxy.ProxyServer;
import com.velocitypowered.api.proxy.server.RegisteredServer;
import com.velocitypowered.api.proxy.server.ServerInfo;
import com.xigua.prism.core.BackendApplyResult;
import com.xigua.prism.core.BackendCatalog;
import com.xigua.prism.core.BackendServer;
import com.xigua.prism.core.PrismCommandException;
import com.xigua.prism.core.ProxyBackendRegistry;

import java.net.InetSocketAddress;
import java.util.ArrayList;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Set;

final class VelocityBackendRegistry implements ProxyBackendRegistry {
    private final ProxyServer proxy;
    private final Set<String> managedServerIds = new HashSet<>();
    private Map<String, String> currentCatalog = Map.of();
    private List<String> currentLobby = List.of();
    private long currentRevision = -1;

    VelocityBackendRegistry(ProxyServer proxy) {
        this.proxy = proxy;
    }

    @Override
    public synchronized BackendApplyResult replace(BackendCatalog catalog) {
        Map<String, String> desired = validate(catalog);
        List<String> lobby = validateLobby(catalog.lobby(), desired);
        if (catalog.revision() < currentRevision) {
            throw new PrismCommandException("STALE_REVISION", "backend catalog revision is stale");
        }
        if (catalog.revision() == currentRevision) {
            if (desired.equals(currentCatalog) && lobby.equals(currentLobby)) {
                return new BackendApplyResult(currentRevision, 0, 0);
            }
            throw new PrismCommandException("REVISION_CONFLICT", "backend catalog revision was reused");
        }

        int removed = 0;
        for (String existingId : Set.copyOf(managedServerIds)) {
            if (desired.containsKey(existingId)) {
                continue;
            }
            proxy.getServer(existingId).ifPresent(server -> proxy.unregisterServer(server.getServerInfo()));
            managedServerIds.remove(existingId);
            removed++;
        }

        int applied = 0;
        for (Map.Entry<String, String> entry : desired.entrySet()) {
            InetSocketAddress address = new BackendServer(entry.getKey(), entry.getValue()).socketAddress();
            RegisteredServer existing = proxy.getServer(entry.getKey()).orElse(null);
            if (existing != null && existing.getServerInfo().getAddress().equals(address)) {
                managedServerIds.add(entry.getKey());
                continue;
            }
            if (existing != null) {
                proxy.unregisterServer(existing.getServerInfo());
            }
            proxy.registerServer(new ServerInfo(entry.getKey(), address));
            managedServerIds.add(entry.getKey());
            applied++;
        }

        currentCatalog = Map.copyOf(desired);
        currentLobby = List.copyOf(lobby);
        currentRevision = catalog.revision();
        return new BackendApplyResult(currentRevision, applied, removed);
    }

    /** Lobby instance ids currently registered by Prism, in panel order. */
    synchronized List<String> lobbyServers() {
        return currentLobby;
    }

    private Map<String, String> validate(BackendCatalog catalog) {
        Map<String, String> result = new LinkedHashMap<>();
        for (BackendServer server : catalog.servers()) {
            if (result.putIfAbsent(server.id(), server.address()) != null) {
                throw new PrismCommandException("DUPLICATE_SERVER_ID", "duplicate backend server: " + server.id());
            }
            server.socketAddress();
        }
        return result;
    }

    private List<String> validateLobby(List<String> lobby, Map<String, String> servers) {
        if (lobby == null || lobby.isEmpty()) {
            return List.of();
        }
        List<String> result = new ArrayList<>(lobby.size());
        for (String instanceId : lobby) {
            if (instanceId == null || !servers.containsKey(instanceId)) {
                throw new PrismCommandException(
                        "INVALID_REQUEST", "lobby is not a registered backend: " + instanceId
                );
            }
            if (!result.contains(instanceId)) {
                result.add(instanceId);
            }
        }
        return result;
    }
}
