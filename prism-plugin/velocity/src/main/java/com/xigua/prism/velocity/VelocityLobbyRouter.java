package com.xigua.prism.velocity;

import com.velocitypowered.api.event.Subscribe;
import com.velocitypowered.api.event.connection.DisconnectEvent;
import com.velocitypowered.api.event.connection.PluginMessageEvent;
import com.velocitypowered.api.event.player.KickedFromServerEvent;
import com.velocitypowered.api.event.player.PlayerChooseInitialServerEvent;
import com.velocitypowered.api.event.player.ServerPostConnectEvent;
import com.velocitypowered.api.proxy.Player;
import com.velocitypowered.api.proxy.ProxyServer;
import com.velocitypowered.api.proxy.ServerConnection;
import com.velocitypowered.api.proxy.messages.MinecraftChannelIdentifier;
import com.velocitypowered.api.proxy.server.RegisteredServer;
import com.xigua.prism.core.PrismLogger;
import net.kyori.adventure.text.Component;
import net.kyori.adventure.text.format.NamedTextColor;

import java.util.ArrayDeque;
import java.util.ArrayList;
import java.util.Comparator;
import java.util.Deque;
import java.util.List;
import java.util.Map;
import java.util.Optional;
import java.util.Set;
import java.util.UUID;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.TimeUnit;

/**
 * Routes players to the lobby with the fewest connected players. The player
 * chooses the initial server, and is moved back to a lobby when the current
 * server kicks them. Paper asks for the same route through the prism:hub
 * plugin message channel.
 */
final class VelocityLobbyRouter {
    static final MinecraftChannelIdentifier HUB_CHANNEL =
            MinecraftChannelIdentifier.create("prism", "hub");

    private static final int MAX_REDIRECTS = 5;
    private static final long REDIRECT_WINDOW_NANOS = TimeUnit.SECONDS.toNanos(60);

    private final ProxyServer proxy;
    private final VelocityBackendRegistry registry;
    private final PrismLogger logger;
    private final Map<UUID, Set<String>> tried = new ConcurrentHashMap<>();
    private final Map<UUID, Deque<Long>> redirects = new ConcurrentHashMap<>();

    VelocityLobbyRouter(ProxyServer proxy, VelocityBackendRegistry registry, PrismLogger logger) {
        this.proxy = proxy;
        this.registry = registry;
        this.logger = logger;
    }

    @Subscribe
    public void onChooseInitialServer(PlayerChooseInitialServerEvent event) {
        if (registry.lobbyServers().isEmpty()) {
            return;
        }
        Optional<RegisteredServer> current = event.getInitialServer();
        if (current.isPresent() && !isLobby(current.get().getServerInfo().getName())) {
            // Keep forced-host and other explicit entry routes.
            return;
        }
        RegisteredServer target = select(event.getPlayer(), null, true);
        if (target != null) {
            event.setInitialServer(target);
        }
    }

    @Subscribe
    public void onKickedFromServer(KickedFromServerEvent event) {
        if (registry.lobbyServers().isEmpty() || event.kickedDuringServerConnect()) {
            return;
        }
        Player player = event.getPlayer();
        if (!allowRedirect(player.getUniqueId())) {
            logger.warn("Lobby redirect limit reached for " + player.getUsername() + ".");
            return;
        }
        String kickedFrom = event.getServer().getServerInfo().getName();
        tried.computeIfAbsent(player.getUniqueId(), ignored -> ConcurrentHashMap.newKeySet()).add(kickedFrom);
        RegisteredServer target = select(player, kickedFrom, false);
        if (target == null) {
            logger.warn("No lobby available after " + player.getUsername() + " was kicked from " + kickedFrom + ".");
            return;
        }
        event.setResult(KickedFromServerEvent.RedirectPlayer.create(
                target, Component.text("正在前往主城 " + target.getServerInfo().getName() + " ...", NamedTextColor.YELLOW)
        ));
    }

    @Subscribe
    public void onServerPostConnect(ServerPostConnectEvent event) {
        tried.remove(event.getPlayer().getUniqueId());
    }

    @Subscribe
    public void onDisconnect(DisconnectEvent event) {
        UUID playerId = event.getPlayer().getUniqueId();
        tried.remove(playerId);
        redirects.remove(playerId);
    }

    @Subscribe
    public void onPluginMessage(PluginMessageEvent event) {
        if (!HUB_CHANNEL.equals(event.getIdentifier()) || !(event.getSource() instanceof ServerConnection connection)) {
            return;
        }
        event.setResult(PluginMessageEvent.ForwardResult.handled());
        Player player = connection.getPlayer();
        RegisteredServer target = select(player, connection.getServerInfo().getName(), true);
        if (target == null) {
            player.sendMessage(Component.text("没有可用的主城。", NamedTextColor.RED));
            return;
        }
        player.sendMessage(Component.text(
                "正在传送至主城 " + target.getServerInfo().getName() + " ...", NamedTextColor.YELLOW
        ));
        player.createConnectionRequest(target).connectWithIndication().thenAccept(success -> {
            if (!success) {
                player.sendMessage(Component.text("传送失败，请稍后再试。", NamedTextColor.RED));
            }
        });
    }

    private RegisteredServer select(Player player, String exclude, boolean allowRetry) {
        List<RegisteredServer> candidates = new ArrayList<>();
        for (String instanceId : registry.lobbyServers()) {
            if (exclude != null && exclude.equalsIgnoreCase(instanceId)) {
                continue;
            }
            proxy.getServer(instanceId).ifPresent(candidates::add);
        }
        if (candidates.isEmpty()) {
            return null;
        }
        Set<String> skipped = tried.get(player.getUniqueId());
        List<RegisteredServer> usable = new ArrayList<>(candidates.size());
        for (RegisteredServer server : candidates) {
            if (skipped == null || !skipped.contains(server.getServerInfo().getName())) {
                usable.add(server);
            }
        }
        if (usable.isEmpty()) {
            if (!allowRetry) {
                return null;
            }
            usable = candidates;
        }
        return usable.stream()
                .min(Comparator
                        .comparingInt((RegisteredServer server) -> server.getPlayersConnected().size())
                        .thenComparing(server -> server.getServerInfo().getName()))
                .orElse(null);
    }

    private boolean isLobby(String instanceId) {
        for (String lobby : registry.lobbyServers()) {
            if (lobby.equalsIgnoreCase(instanceId)) {
                return true;
            }
        }
        return false;
    }

    private boolean allowRedirect(UUID playerId) {
        Deque<Long> recent = redirects.computeIfAbsent(playerId, ignored -> new ArrayDeque<>());
        long now = System.nanoTime();
        synchronized (recent) {
            while (!recent.isEmpty() && now - recent.peekFirst() > REDIRECT_WINDOW_NANOS) {
                recent.pollFirst();
            }
            if (recent.size() >= MAX_REDIRECTS) {
                return false;
            }
            recent.addLast(now);
            return true;
        }
    }
}
