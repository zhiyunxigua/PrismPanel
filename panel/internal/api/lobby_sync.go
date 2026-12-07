package api

import (
	"context"
	"sort"
	"time"
)

// reconcileLobbyCatalog aggregates the lobby instances of every node and pushes
// the list to each daemon. Instances read it from the environment on start.
func (s *Server) reconcileLobbyCatalog(ctx context.Context) {
	catalog, err := s.loadCatalog(ctx)
	if err != nil {
		s.logger.Error("load lobby catalog", "error", err)
		return
	}
	instances := s.mergeLobbyInstances(catalog)
	nodes, err := s.nodes.List(ctx)
	if err != nil {
		s.logger.Error("list lobby catalog nodes", "error", err)
		return
	}
	revision := time.Now().UnixNano()
	for _, node := range nodes {
		callCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		err := s.connections.Call(callCtx, node.ID, "lobby.catalog.replace", map[string]any{
			"revision":  revision,
			"instances": instances,
		}, nil)
		cancel()
		if err != nil {
			// Offline nodes are normal; the status callback pushes again on reconnect.
			continue
		}
	}
}

// mergeLobbyInstances keeps the last known lobby instances of an offline node so
// a temporary disconnect does not empty every instance's environment.
func (s *Server) mergeLobbyInstances(catalog []catalogNode) []string {
	s.lobbyMu.Lock()
	defer s.lobbyMu.Unlock()
	if s.lobbyCache == nil {
		s.lobbyCache = make(map[string][]string)
	}
	present := make(map[string]struct{}, len(catalog))
	result := make([]string, 0)
	for _, node := range catalog {
		present[node.ID] = struct{}{}
		if node.Err != nil {
			result = append(result, s.lobbyCache[node.ID]...)
			continue
		}
		instances := lobbyInstanceIDs(node)
		s.lobbyCache[node.ID] = instances
		result = append(result, instances...)
	}
	for nodeID := range s.lobbyCache {
		if _, exists := present[nodeID]; !exists {
			delete(s.lobbyCache, nodeID)
		}
	}
	sort.Strings(result)
	unique := result[:0]
	for _, instanceID := range result {
		if len(unique) == 0 || unique[len(unique)-1] != instanceID {
			unique = append(unique, instanceID)
		}
	}
	return unique
}

func lobbyInstanceIDs(node catalogNode) []string {
	if node.Err != nil {
		return nil
	}
	lobbies := make(map[string]struct{})
	for _, server := range node.Servers {
		if server.IsLobby {
			lobbies[server.ServerID] = struct{}{}
		}
	}
	if len(lobbies) == 0 {
		return nil
	}
	instances := make([]string, 0)
	for _, instance := range node.Instances {
		if _, exists := lobbies[instance.ServerID]; exists {
			instances = append(instances, instance.InstanceID)
		}
	}
	sort.Strings(instances)
	return instances
}
