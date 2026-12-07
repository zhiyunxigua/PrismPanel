package com.xigua.prism.spigot;

import com.xigua.prism.core.LobbySettings;
import com.xigua.prism.core.PrismChannels;
import com.xigua.prism.core.PrismLogger;
import net.md_5.bungee.api.ChatMessageType;
import net.md_5.bungee.api.chat.TextComponent;
import org.bukkit.ChatColor;
import org.bukkit.Location;
import org.bukkit.entity.Player;
import org.bukkit.event.EventHandler;
import org.bukkit.event.EventPriority;
import org.bukkit.event.Listener;
import org.bukkit.event.entity.EntityDamageEvent;
import org.bukkit.event.entity.PlayerDeathEvent;
import org.bukkit.event.player.PlayerQuitEvent;
import org.bukkit.event.player.PlayerTeleportEvent;
import org.bukkit.plugin.java.JavaPlugin;
import org.bukkit.scheduler.BukkitTask;

import java.util.HashMap;
import java.util.Map;
import java.util.UUID;

/**
 * Implements /hub: a three second countdown that is cancelled by movement or
 * damage, followed by a request to the proxy. The cooldown starts when the
 * command is used so repeated cancelled attempts cannot be spammed.
 */
final class SpigotHubService implements Listener, AutoCloseable {
    private static final long COUNTDOWN_MILLIS = 3000L;
    private static final long COOLDOWN_MILLIS = 5000L;
    private static final double MOVE_THRESHOLD_SQUARED = 0.01D;

    private final JavaPlugin plugin;
    private final PrismLogger logger;
    private final LobbySettings settings;
    private final Map<UUID, Long> cooldownUntil = new HashMap<>();
    private final Map<UUID, Pending> pending = new HashMap<>();

    SpigotHubService(JavaPlugin plugin, PrismLogger logger) {
        this.plugin = plugin;
        this.logger = logger;
        this.settings = LobbySettings.fromSystem();
        plugin.getServer().getMessenger().registerOutgoingPluginChannel(plugin, PrismChannels.HUB);
        logger.info("Prism hub ready (lobby=" + settings.lobby()
                + ", known lobbies=" + settings.servers().size() + ").");
    }

    void request(Player player) {
        UUID playerId = player.getUniqueId();
        long now = System.currentTimeMillis();
        if (settings.lobby()) {
            player.sendMessage(ChatColor.YELLOW + "你已经在主城了。");
            return;
        }
        if (pending.containsKey(playerId)) {
            player.sendMessage(ChatColor.YELLOW + "回城倒计时进行中，请不要移动。");
            return;
        }
        Long until = cooldownUntil.get(playerId);
        if (until != null && now < until) {
            player.sendMessage(ChatColor.YELLOW + "回城冷却中，还需 "
                    + ((until - now + 999) / 1000) + " 秒。");
            return;
        }
        cooldownUntil.put(playerId, now + COOLDOWN_MILLIS);
        Pending current = new Pending(player.getLocation(), now + COUNTDOWN_MILLIS);
        pending.put(playerId, current);
        current.task = plugin.getServer().getScheduler()
                .runTaskTimer(plugin, () -> tick(player), 0L, 2L);
    }

    private void tick(Player player) {
        Pending current = pending.get(player.getUniqueId());
        if (current == null) {
            return;
        }
        if (!player.isOnline() || player.isDead()) {
            cancel(player, null);
            return;
        }
        Location location = player.getLocation();
        if (current.start.getWorld() != location.getWorld()
                || current.start.distanceSquared(location) > MOVE_THRESHOLD_SQUARED) {
            cancel(player, "移动已取消回城。");
            return;
        }
        long remaining = current.deadline - System.currentTimeMillis();
        if (remaining <= 0) {
            finish(player);
            return;
        }
        long seconds = (remaining + 999) / 1000;
        if (seconds != current.lastSecond) {
            current.lastSecond = seconds;
            actionBar(player, ChatColor.GOLD + "回城中 " + seconds + " 秒，请保持不动");
        }
    }

    private void finish(Player player) {
        Pending current = pending.remove(player.getUniqueId());
        if (current != null && current.task != null) {
            current.task.cancel();
        }
        actionBar(player, ChatColor.GREEN + "正在传送回主城...");
        player.sendPluginMessage(plugin, PrismChannels.HUB, new byte[0]);
    }

    private void cancel(Player player, String message) {
        Pending current = pending.remove(player.getUniqueId());
        if (current != null && current.task != null) {
            current.task.cancel();
        }
        if (message != null && player.isOnline()) {
            actionBar(player, ChatColor.RED + message);
            player.sendMessage(ChatColor.RED + message);
        }
    }

    private void actionBar(Player player, String message) {
        player.spigot().sendMessage(ChatMessageType.ACTION_BAR, TextComponent.fromLegacyText(message));
    }

    @EventHandler(priority = EventPriority.MONITOR, ignoreCancelled = true)
    public void onDamage(EntityDamageEvent event) {
        if (event.getEntity() instanceof Player player && pending.containsKey(player.getUniqueId())) {
            cancel(player, "受到伤害，回城已取消。");
        }
    }

    @EventHandler(priority = EventPriority.MONITOR, ignoreCancelled = true)
    public void onTeleport(PlayerTeleportEvent event) {
        if (pending.containsKey(event.getPlayer().getUniqueId())) {
            cancel(event.getPlayer(), "位置发生变化，回城已取消。");
        }
    }

    @EventHandler(priority = EventPriority.MONITOR)
    public void onQuit(PlayerQuitEvent event) {
        UUID playerId = event.getPlayer().getUniqueId();
        Pending current = pending.remove(playerId);
        if (current != null && current.task != null) {
            current.task.cancel();
        }
        cooldownUntil.remove(playerId);
    }

    @EventHandler(priority = EventPriority.MONITOR)
    public void onDeath(PlayerDeathEvent event) {
        cancel(event.getEntity(), "死亡，回城已取消。");
    }

    @Override
    public void close() {
        for (Pending current : pending.values()) {
            if (current.task != null) {
                current.task.cancel();
            }
        }
        pending.clear();
        cooldownUntil.clear();
        plugin.getServer().getMessenger().unregisterOutgoingPluginChannel(plugin, PrismChannels.HUB);
    }

    private static final class Pending {
        private final Location start;
        private final long deadline;
        private BukkitTask task;
        private long lastSecond = -1;

        private Pending(Location start, long deadline) {
            this.start = start.clone();
            this.deadline = deadline;
        }
    }
}
