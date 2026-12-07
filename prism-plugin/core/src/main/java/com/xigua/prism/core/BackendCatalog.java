package com.xigua.prism.core;

import java.util.List;

public record BackendCatalog(long revision, List<BackendServer> servers, List<String> lobby) {
    public BackendCatalog {
        if (revision < 0) {
            throw new IllegalArgumentException("revision must not be negative");
        }
        servers = List.copyOf(servers);
        lobby = lobby == null ? List.of() : List.copyOf(lobby);
    }
}
