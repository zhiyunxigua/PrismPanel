package api

import (
	"errors"
	"testing"

	"PrismPanel/internal/store"
)

func TestResolveSelectedServersUsesNodeDefaultsAndOverrides(t *testing.T) {
	catalog := []catalogNode{{
		ID: "node-a",
		Servers: []catalogServer{
			{NodeID: "node-a", ServerID: "lobby", Platform: "paper"},
			{NodeID: "node-a", ServerID: "test", Platform: "paper"},
			{NodeID: "node-a", ServerID: "proxy", Platform: "velocity"},
		},
	}}
	rules := []store.TargetRule{
		{NodeID: "node-a", Enabled: true},
		{NodeID: "node-a", ServerID: "test", Enabled: false},
	}
	targets := resolveSelectedServers(catalog, rules, "spigot")
	if len(targets) != 1 || targets[0].ServerID != "lobby" {
		t.Fatalf("unexpected selected targets: %#v", targets)
	}
}

func TestResolveProxyBackendsRejectsCrossNodeIDConflict(t *testing.T) {
	catalog := []catalogNode{
		{
			ID: "node-a", BaseURL: "http://10.0.0.1:24444",
			Servers:   []catalogServer{{NodeID: "node-a", ServerID: "lobby", Platform: "paper"}},
			Instances: []catalogInstance{{NodeID: "node-a", InstanceID: "lobby_1", ServerID: "lobby", ConfiguredPort: 25565}},
		},
		{
			ID: "node-b", BaseURL: "http://10.0.0.2:24444",
			Servers:   []catalogServer{{NodeID: "node-b", ServerID: "lobby", Platform: "paper"}},
			Instances: []catalogInstance{{NodeID: "node-b", InstanceID: "lobby_1", ServerID: "lobby", ConfiguredPort: 25566}},
		},
	}
	rules := []store.TargetRule{{NodeID: "node-a", Enabled: true}, {NodeID: "node-b", Enabled: true}}
	if _, err := resolveProxyBackends(catalog, rules); err == nil {
		t.Fatal("expected duplicate instance id to be rejected")
	}
}

func TestResolveProxyBackendsUsesRuntimePort(t *testing.T) {
	runtimePort := 25570
	catalog := []catalogNode{{
		ID: "node-a", BaseURL: "http://10.0.0.1:24444",
		Servers: []catalogServer{{NodeID: "node-a", ServerID: "lobby", Platform: "paper"}},
		Instances: []catalogInstance{{
			NodeID: "node-a", InstanceID: "lobby", ServerID: "lobby",
			ConfiguredPort: 25565, RuntimePort: &runtimePort,
		}},
	}}
	backends, err := resolveProxyBackends(catalog, []store.TargetRule{{NodeID: "node-a", Enabled: true}})
	if err != nil {
		t.Fatal(err)
	}
	if len(backends) != 1 || backends[0]["address"] != "10.0.0.1:25570" {
		t.Fatalf("unexpected backends: %#v", backends)
	}
}

func TestResolveProxyBackendsRejectsPartialSnapshotForSelectedOfflineNode(t *testing.T) {
	catalog := []catalogNode{{
		ID: "node-a", BaseURL: "http://10.0.0.1:24444", Err: errors.New("offline"),
	}}
	_, err := resolveProxyBackends(catalog, []store.TargetRule{{NodeID: "node-a", Enabled: true}})
	if err == nil {
		t.Fatal("expected selected offline node to block synchronization")
	}
}

func TestResolveProxyCatalogOnlyIncludesRunningLobbies(t *testing.T) {
	catalog := []catalogNode{{
		ID: "node-a", BaseURL: "http://10.0.0.1:24444",
		Servers: []catalogServer{
			{NodeID: "node-a", ServerID: "lobby", Platform: "paper", IsLobby: true},
			{NodeID: "node-a", ServerID: "survival", Platform: "paper"},
		},
		Instances: []catalogInstance{
			{NodeID: "node-a", InstanceID: "lobby_1", ServerID: "lobby", State: "running", ConfiguredPort: 25565},
			{NodeID: "node-a", InstanceID: "lobby_2", ServerID: "lobby", State: "stopped", ConfiguredPort: 25566},
			{NodeID: "node-a", InstanceID: "survival", ServerID: "survival", State: "running", ConfiguredPort: 25567},
		},
	}}
	targets, err := resolveProxyCatalog(catalog, []store.TargetRule{{NodeID: "node-a", Enabled: true}})
	if err != nil {
		t.Fatal(err)
	}
	if len(targets.Servers) != 3 {
		t.Fatalf("expected all backends to stay registered, got %#v", targets.Servers)
	}
	if len(targets.Lobby) != 1 || targets.Lobby[0] != "lobby_1" {
		t.Fatalf("expected only the running lobby, got %#v", targets.Lobby)
	}
}

func TestLobbyInstanceIDsIncludeStoppedInstances(t *testing.T) {
	node := catalogNode{
		ID:      "node-a",
		Servers: []catalogServer{{NodeID: "node-a", ServerID: "lobby", IsLobby: true}},
		Instances: []catalogInstance{
			{NodeID: "node-a", InstanceID: "lobby_1", ServerID: "lobby", State: "running"},
			{NodeID: "node-a", InstanceID: "lobby_2", ServerID: "lobby", State: "stopped"},
		},
	}
	instances := lobbyInstanceIDs(node)
	if len(instances) != 2 || instances[0] != "lobby_1" || instances[1] != "lobby_2" {
		t.Fatalf("expected every lobby instance in the environment list, got %#v", instances)
	}
}

func TestMergeLobbyInstancesKeepsOfflineNodeCache(t *testing.T) {
	server := &Server{lobbyCache: map[string][]string{"node-b": {"lobby_b"}}}
	catalog := []catalogNode{
		{
			ID:      "node-a",
			Servers: []catalogServer{{NodeID: "node-a", ServerID: "lobby", IsLobby: true}},
			Instances: []catalogInstance{
				{NodeID: "node-a", InstanceID: "lobby_a", ServerID: "lobby"},
			},
		},
		{ID: "node-b", Err: errors.New("offline")},
	}
	instances := server.mergeLobbyInstances(catalog)
	if len(instances) != 2 || instances[0] != "lobby_a" || instances[1] != "lobby_b" {
		t.Fatalf("expected the offline node cache to be retained, got %#v", instances)
	}
}
