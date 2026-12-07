package com.xigua.prism.core;

import org.junit.jupiter.api.Test;

import java.util.List;
import java.util.Map;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;

class LobbySettingsTest {
    @Test
    void parsesBootstrapEnvironment() {
        LobbySettings settings = LobbySettings.from(Map.of(
                "PRISM_IS_LOBBY", "true",
                "PRISM_LOBBY_SERVERS", " lobby_1, lobby_2, ,lobby_1 "
        ));
        assertTrue(settings.lobby());
        assertEquals(List.of("lobby_1", "lobby_2"), settings.servers());
    }

    @Test
    void toleratesMissingEnvironment() {
        LobbySettings settings = LobbySettings.from(Map.of());
        assertFalse(settings.lobby());
        assertTrue(settings.servers().isEmpty());
    }
}
