package com.xigua.prism.spigot;

import org.bukkit.command.Command;
import org.bukkit.command.CommandExecutor;
import org.bukkit.command.CommandSender;
import org.bukkit.entity.Player;

final class SpigotHubCommand implements CommandExecutor {
    private final SpigotHubService service;

    SpigotHubCommand(SpigotHubService service) {
        this.service = service;
    }

    @Override
    public boolean onCommand(CommandSender sender, Command command, String label, String[] args) {
        if (!(sender instanceof Player player)) {
            sender.sendMessage("Only players can use this command.");
            return true;
        }
        service.request(player);
        return true;
    }
}
